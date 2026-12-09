package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// The context percentage must use the window the runtime is actually bound
// by. A local provider raises num_ctx after the constructor captured its
// initial window; a live run then showed 107% although the server had already
// been told a larger allocation.
func TestContextPercentUsesTheLiveAllocation(t *testing.T) {
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p", ContextWindow: 20000},
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			return ai.NewCompletedStream(ai.AssistantMessage{}), nil
		},
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	p := NewProgram(loop, "p/m", 16384)
	if got := p.windowTokens(); got != 20000 {
		t.Fatalf("window = %d, want the loop's allocation", got)
	}
	p.state.Apply(ContextUpdated{Used: 17000, Window: p.windowTokens()})
	if pct := livePercent(p.state); pct != 85 {
		t.Fatalf("percent = %d, want 85 of the live window", pct)
	}
	fallback := NewProgram(nil, "p/m", 16384)
	if got := fallback.windowTokens(); got != 16384 {
		t.Fatalf("fallback window = %d, want the constructor value", got)
	}
}

// The footer's spend must distinguish three states the ledger knows apart: a
// verified free model, a priced model, and an unknown price. A zero price is
// only free when the schedule says so.
func TestSessionUsageTextRepresentsPricingStates(t *testing.T) {
	free := &agent.UsageLog{}
	free.SetPricing(ai.Cost{}, true)
	if got := sessionUsageText(free, 0, 0); got != "(free)" {
		t.Errorf("free model = %q, want free even before a measured token", got)
	}

	unknown := &agent.UsageLog{}
	if got := sessionUsageText(unknown, 1_000, 500); got != "" {
		t.Errorf("unknown price = %q, want absent, not a fabricated zero", got)
	}

	paid := &agent.UsageLog{}
	paid.SetPricing(ai.Cost{Input: 3, Output: 15}, true)
	if got := sessionUsageText(paid, 1_000_000, 0); got != "(3.00$)" {
		t.Errorf("paid model = %q, want the measured spend", got)
	}
	if got := sessionUsageText(paid, 0, 0); got != "" {
		t.Errorf("paid model without measured tokens = %q, want absent", got)
	}

	cheap := &agent.UsageLog{}
	cheap.SetPricing(ai.Cost{Input: 0.3}, true)
	if got := sessionUsageText(cheap, 1_000, 0); got != "(0.0003$)" {
		t.Errorf("sub-cent spend = %q, want four decimals rather than a rounded zero", got)
	}
}

// unboundedFooter is the full projection row with no width budget: it asserts
// which facts and hints exist, independent of what a given width fits.
func unboundedFooter(s State) string {
	return statusLineFor(projectStatusBar(s))
}

// A fresh session shows the shortcut bar and no token counters: there is
// nothing measured to report, so reporting "↑0 / ↓0" would be a lie.
func TestSessionBarHiddenOnFreshSession(t *testing.T) {
	s := New()
	s.Status.Model = "p/m"
	s.Apply(TerminalResized{Width: 100, Height: 24})

	out := Render(s)
	if strings.Contains(out, "in: ") || strings.Contains(out, "out: ") {
		t.Fatalf("fresh session showed token counters:\n%s", out)
	}
	if strings.Contains(out, "↑") || strings.Contains(out, "↓") {
		t.Fatalf("fresh session showed measured telemetry:\n%s", out)
	}
	if !strings.Contains(out, "? help") || !strings.Contains(out, "^p settings") {
		t.Fatalf("fresh session lost the shortcut bar:\n%s", out)
	}
	if got := unboundedFooter(s); got != "? help · ^p settings" {
		t.Errorf("fresh helper row = %q, want the shortcut bar", got)
	}
}

// The first executed prompt flips the helper row to measured telemetry, and
// every segment reflects exactly what the runtime reported. Single-canvas:
// left metrics (↑in · ↓out) plus right shortcuts (? help) in two zones.
func TestSessionTelemetryVisibleAfterFirstRun(t *testing.T) {
	s := New()
	s.Status.Model = "p/m"
	s.Apply(TerminalResized{Width: 100, Height: 24})
	s.Apply(UserSubmitted{Text: "go"})
	s.Apply(AssistantDone{})
	s.Apply(SessionMetricsUpdated{Input: 1200, Output: 340, Elapsed: 3 * time.Second})

	row := unboundedFooter(s)
	for _, want := range []string{"↑1.2k", "↓340", "? help"} {
		if !strings.Contains(row, want) {
			t.Errorf("telemetry row = %q, want %q", row, want)
		}
	}
	for _, stale := range []string{"in: ", "out: ", "enter send", "^p settings"} {
		if strings.Contains(row, stale) {
			t.Errorf("telemetry row = %q, want no stale %q (left/right split)", row, stale)
		}
	}
	if out := Render(s); !strings.Contains(out, "↑1.2k") {
		t.Fatalf("rendered frame lost the token counter:\n%s", out)
	}
}

// /clear resets progressive disclosure: the counters disappear and the clean
// shortcut state returns.
func TestSessionBarClearedWithTranscript(t *testing.T) {
	s := New()
	s.Status.Model = "p/m"
	s.Apply(TerminalResized{Width: 100, Height: 24})
	s.Apply(UserSubmitted{Text: "go"})
	s.Apply(AssistantDone{})
	s.Apply(SessionMetricsUpdated{Input: 1200, Output: 340, Elapsed: 8 * time.Second})

	s.Apply(Cleared{})
	if s.SessionActive || s.SessionIn != 0 || s.SessionOut != 0 || s.SessionElapsed != 0 {
		t.Fatalf("clear left telemetry behind: active=%v in=%d out=%d elapsed=%s",
			s.SessionActive, s.SessionIn, s.SessionOut, s.SessionElapsed)
	}
	if row := unboundedFooter(s); strings.Contains(row, "in: ") || strings.Contains(row, "out: ") {
		t.Errorf("cleared session still shows counters: %q", row)
	}
}

// An active session with no measured usage stays quiet rather than inventing
// a zero: unknown is absent, not "0 in / 0 out".
func TestSessionTelemetryOmitsUnmeasuredCounters(t *testing.T) {
	s := New()
	s.Apply(UserSubmitted{Text: "go"})
	s.Apply(AssistantDone{})
	if got := sessionTelemetry(s); got != "" {
		t.Errorf("unmeasured telemetry = %q, want empty", got)
	}
}

// The fresh shortcut bar's ^p must be true. On a session with nothing to
// recall it opens the settings palette; once a prompt exists the left shows
// telemetry, the right narrows to "? help", and ^p goes back to history
// recall.
func TestCtrlPOpensSettingsOnlyOnAFreshSession(t *testing.T) {
	fresh := NewProgram(nil, "test", 0)
	keyPress(fresh, tea.KeyMsg{Type: tea.KeyCtrlP})
	if fresh.state.HelpModal == nil {
		t.Fatalf("^p on a fresh session opened %+v, want the command & help center", fresh.state.HelpModal)
	}

	used := NewProgram(nil, "test", 0)
	used.state.Apply(UserSubmitted{Text: "earlier"})
	used.state.Apply(AssistantDone{})
	used.state.Apply(InputChanged{Text: ""})
	keyPress(used, tea.KeyMsg{Type: tea.KeyCtrlP})
	if used.state.HelpModal != nil {
		t.Error("^p hijacked history recall on an active session")
	}
	if used.state.Input != "earlier" {
		t.Errorf("input = %q, want the recalled history", used.state.Input)
	}
}

func TestFormatTokensCompacts(t *testing.T) {
	cases := []struct {
		in   int
		want string
	}{
		{0, "0"},
		{999, "999"},
		{1000, "1k"},
		{1200, "1.2k"},
		{1_500_000, "1.5M"},
	}
	for _, c := range cases {
		if got := formatTokens(c.in); got != c.want {
			t.Errorf("formatTokens(%d) = %q, want %q", c.in, got, c.want)
		}
	}
}

// The footer is two zones: left metrics/context, right shortcuts pinned to
// the far edge. A wide frame pads between them; a narrow frame keeps the
// measured telemetry over shortcuts rather than wrapping to a second row.
func TestSessionBarSplitsTelemetryAndShortcuts(t *testing.T) {
	left, right := "↑1.2k · ↓340", "? help · ^p settings"
	row := sessionBarRow(left, right, 60)
	if !strings.HasPrefix(row, left) || !strings.HasSuffix(row, right) {
		t.Fatalf("split row = %q, want left leading and right trailing", row)
	}
	if got := CellWidth(row); got != 60 {
		t.Errorf("split row is %d cells, want exactly the 60-cell frame", got)
	}
	narrow := sessionBarRow(left, right, 20)
	if got := CellWidth(narrow); got > 20 {
		t.Fatalf("narrow row is %d cells, want no overflow: %q", got, narrow)
	}
	if !strings.Contains(narrow, "↑1.2k") {
		t.Errorf("narrow row = %q, want measured telemetry to survive the trim", narrow)
	}
	if got := sessionBarRow(left, right, 0); got != left+" · "+right {
		t.Errorf("unbounded row = %q, want the joined zones", got)
	}
}

// Fresh shows minimal path-only left with full shortcuts; active reveals full
// telemetry and narrows the right so ^p never promises settings when it
// recalls history. Either way the left never invents zeros.
func TestHintZonesKeepCtrlPTruthful(t *testing.T) {
	fresh := New()
	fresh.Apply(WorkspaceUpdated{Cwd: "/work/proj", HasCwd: true, GitBranch: "main", HasGit: true})
	left, right := statusZones(fresh)
	if right != "? help · ^p settings" || !strings.Contains(right, "^p settings") {
		t.Errorf("fresh right = %q, want the full shortcut bar", right)
	}
	if left == "" || !strings.Contains(left, "proj") {
		t.Errorf("fresh left = %q, want minimal path info", left)
	}

	active := New()
	active.Apply(UserSubmitted{Text: "go"})
	active.Apply(AssistantDone{})
	active.Apply(SessionMetricsUpdated{Input: 500, Output: 100})
	active.Apply(WorkspaceUpdated{Cwd: "/work/proj", HasCwd: true, HasGit: false})
	left, right = statusZones(active)
	if !strings.Contains(left, "↑500") || !strings.Contains(left, "↓100") {
		t.Errorf("active left = %q, want measured ↑/↓ telemetry", left)
	}
	if strings.Contains(right, "^p settings") {
		t.Errorf("active right = %q, want no ^p promise once history exists", right)
	}
	if !strings.Contains(right, "? help") {
		t.Errorf("active right = %q, want the help shortcut kept", right)
	}
}

// A split-pane minimum width keeps measured tokens and cost over the help
// shortcut: at 40 columns the footer must still name what the session spent,
// not just how to ask for help.
func TestNarrowFooterKeepsTokensOverHelp(t *testing.T) {
	left := "↑1.6k · ↓127 (0%) · $0.02 · #44 · …/test-web1:main"
	right := "? help"
	row := sessionBarRow(left, right, 39)
	if got := CellWidth(row); got > 39 {
		t.Fatalf("narrow row is %d cells, want no overflow: %q", got, row)
	}
	if !strings.Contains(row, "↑1.6k") || !strings.Contains(row, "↓127") {
		t.Errorf("narrow row = %q, want the token counts kept", row)
	}
	if !strings.Contains(row, "$0.02") {
		t.Errorf("narrow row = %q, want the cost kept over the shortcut", row)
	}

	s := New()
	s.Status.Model = "p/m"
	s.Apply(UserSubmitted{Text: "go"})
	s.Apply(AssistantDone{})
	s.Apply(SessionMetricsUpdated{Input: 1600, Output: 127})
	s.Apply(WorkspaceUpdated{
		Cwd: "/tmp/web-test4/test-web1", HasCwd: true,
		Session: "#44", HasSession: true,
		UsageText: "$0.02", HasUsage: true,
		GitBranch: "main", HasGit: true,
	})
	s.Apply(TerminalResized{Width: 40, Height: 24})
	out := Render(s)
	footer := lastLine(out)
	if !strings.Contains(footer, "↑1.6k") || !strings.Contains(footer, "↓127") {
		t.Errorf("40-col footer = %q, want token counts visible at minimum size", footer)
	}
	if !strings.Contains(footer, "$0.02") {
		t.Errorf("40-col footer = %q, want cost visible at minimum size", footer)
	}
	if got := CellWidth(footer); got > 40 {
		t.Errorf("40-col footer is %d cells, want one row: %q", got, footer)
	}
}

func lastLine(out string) string {
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) == 0 {
		return ""
	}
	return lines[len(lines)-1]
}

// The compact worktree state names only measured, non-zero buckets: staged
// as "+", modified as "!", untracked as "?". Unknown or clean stays absent
// rather than inventing zeros or a fabricated "clean".
func TestGitCompactStatusSkipsZeroAndUnknown(t *testing.T) {
	if got := gitCompactStatus(Status{GitKnown: false, GitModified: 6}); got != "" {
		t.Errorf("unknown gitCompactStatus = %q, want absent", got)
	}
	if got := gitCompactStatus(Status{GitKnown: true}); got != "" {
		t.Errorf("clean gitCompactStatus = %q, want absent", got)
	}
	if got := gitCompactStatus(Status{GitKnown: true, GitModified: 6, GitUntracked: 1}); got != "!6 ?1" {
		t.Errorf("gitCompactStatus = %q, want %q", got, "!6 ?1")
	}
	if got := gitCompactStatus(Status{GitKnown: true, GitStaged: 2, GitUntracked: 3}); got != "+2 ?3" {
		t.Errorf("gitCompactStatus = %q, want %q", got, "+2 ?3")
	}
}

// The path orientation carries the compact dirty state, so the footer names
// the worktree in one chunk: "proj:main !6 ?1".
func TestFooterPathBranchCarriesGitStatus(t *testing.T) {
	s := New()
	s.Status.Cwd = "/work/proj"
	s.Status.GitBranch = "main"
	s.Status.GitKnown = true
	s.Status.GitModified = 6
	s.Status.GitUntracked = 1
	got := sessionPathBranch(s)
	if !strings.Contains(got, "main") || !strings.Contains(got, "!6 ?1") {
		t.Errorf("sessionPathBranch = %q, want branch plus %q", got, "!6 ?1")
	}
}

// The busy footer keeps the worktree state while the session marker stays
// parked until the turn ends.
func TestBusyFooterShowsGitWithoutSessionMarker(t *testing.T) {
	s := New()
	s.Status.Cwd = "/work/proj"
	s.Status.GitBranch = "main"
	s.Status.GitKnown = true
	s.Status.GitModified = 6
	s.Status.GitUntracked = 1
	s.Status.Session = "#9"
	s.Apply(UserSubmitted{Text: "go"})

	row := composerHintBar(s, 120)
	if !strings.Contains(row, "!6 ?1") {
		t.Errorf("busy hint bar = %q, want compact git status while streaming", row)
	}
	if strings.Contains(row, "#9") {
		t.Errorf("busy hint bar = %q, want no session marker while busy", row)
	}
}

// The busy footer is two zones: the turn timer and measured telemetry own the
// left, and the contextual action rail pins to the far edge. Only the keys that
// work right now appear; a draft is what makes the queue and newline chords
// relevant, so an empty composer advertises cancel alone.
func TestBusyFooterPinsActionKeysToTheFarEdge(t *testing.T) {
	s := New()
	s.Status.Model = "p/m"
	s.Apply(TerminalResized{Width: 120, Height: 30})
	s.Apply(UserSubmitted{Text: "go"})
	s.Apply(SessionMetricsUpdated{Input: 1200, Output: 340})

	const rail = "esc cancel"
	rows := map[string]string{
		"plain":  ansi.Strip(composerHintBar(s, 120)),
		"framed": ansi.Strip(composerHintRow(s, forcedPalette(), 120)),
	}
	for name, row := range rows {
		if got := CellWidth(row); got != 120 {
			t.Fatalf("%s footer row is %d cells, want the full 120-cell frame: %q", name, got, row)
		}
		if !strings.HasSuffix(row, rail) {
			t.Fatalf("%s footer row = %q, want the action keys pinned at the far edge", name, row)
		}
		head := strings.TrimSpace(strings.TrimSuffix(row, rail))
		if !strings.HasPrefix(head, "⏱") || !strings.Contains(head, "↑1.2k") {
			t.Fatalf("%s footer head = %q, want the turn timer and metrics at the left", name, head)
		}
		if strings.Contains(head, "· esc cancel") || strings.Contains(head, "enter queue") {
			t.Fatalf("%s footer head = %q, want the keys out of the metric sentence", name, head)
		}
	}
}

// The zones render one focus tier apart: measured telemetry uses the secondary
// role so it stays legible, while the action keys drop to faint so the footer
// stops competing with the timeline. A single style for the whole row erased
// that distinction.
func TestHintZoneRendersOneFocusTierBelowTelemetry(t *testing.T) {
	s := New()
	s.Status.Model = "p/m"
	s.Apply(TerminalResized{Width: 120, Height: 30})
	s.Apply(UserSubmitted{Text: "go"})
	s.Apply(SessionMetricsUpdated{Input: 1200, Output: 340})

	pal := forcedPalette()
	left, right := statusZones(s)
	if right == "" || left == "" {
		t.Fatalf("busy zones = (%q, %q), want both populated", left, right)
	}
	row := composerHintRow(s, pal, 120)
	secondaryAt := strings.Index(row, pal.Secondary.Render(left))
	faintAt := strings.Index(row, pal.Faint.Render(right))
	if secondaryAt < 0 {
		t.Fatalf("telemetry is not in the secondary tier: %q", row)
	}
	if faintAt < 0 {
		t.Fatalf("action keys are not in the faint tier: %q", row)
	}
	if faintAt < secondaryAt {
		t.Fatalf("footer = %q, want the metrics ahead of the faint keys", row)
	}
	if strings.Contains(row, pal.Secondary.Render(right)) {
		t.Fatalf("footer = %q, want the keys held back from the readable tier", row)
	}
}

// A resumed session has no measured context. The footer must hide the
// percentage rather than render 0%, and a later measured update must restore
// it.
func TestResumedContextIsUnknownUntilMeasured(t *testing.T) {
	s := New()
	s.Status.ContextWindow = 1000
	s.Apply(UsageUnknown{})
	if got := livePercent(s); got != -1 {
		t.Fatalf("resumed context percent = %d, want unknown (-1)", got)
	}
	if got := statusContextLine(StatusView{ContextWindow: 1000, ContextKnown: false, UsageUnknown: true}); !strings.Contains(got, "unavailable after restart") {
		t.Fatalf("resumed status context line = %q, want unavailable", got)
	}
	if got := statusContextLine(StatusView{ContextWindow: 1000, ContextKnown: false}); !strings.Contains(got, "not measured yet") {
		t.Fatalf("fresh status context line = %q, want not measured yet", got)
	}
	s.Apply(ContextUpdated{Used: 400, Window: 1000})
	if got := livePercent(s); got != 40 {
		t.Fatalf("measured context percent = %d, want 40", got)
	}
}

// Compaction replaces the transcript but not the session boundary: a resumed
// session's unknown prior usage must survive it. Only /new clears the unknown
// marker because only /new starts a session with no prior history.
func TestUsageUnknownSurvivesHistoryReplacementAndClearsOnNewSession(t *testing.T) {
	s := New()
	s.UsageUnknown = true
	s.Apply(HistoryReplaced{Entries: []Entry{{Kind: EntryUser, UserText: "summarised"}}})
	if !s.UsageUnknown {
		t.Fatal("compaction-style history replacement cleared prior-usage unknown")
	}
	s.Apply(Cleared{})
	if s.UsageUnknown {
		t.Fatal("a cleared session inherited prior-usage unknown")
	}
	s.UsageUnknown = true
	s.Apply(UsageKnown{})
	if s.UsageUnknown {
		t.Fatal("a genuinely new session inherited prior-usage unknown")
	}
}
