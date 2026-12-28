package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/continuity/session"
	"github.com/PizenLabs/ohgo/internal/control/cognition"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/prompt"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// A pending transaction with staged changes warns before a new turn or /new
// resets the pointer. The default highlight is the non-destructive detach
// choice, and no /new continuation runs before the warning is answered.
func TestAgentTxGuardBeforeNewTurnAndSession(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	p.state.Apply(TerminalResized{Width: 140, Height: 40})
	pending := true
	var resolved []string
	resets := 0
	p.SetAgentTxGuardHooks(AgentTxGuardHooks{
		Pending: func() (AgentTxGuardInfo, bool) {
			if !pending {
				return AgentTxGuardInfo{}, false
			}
			return AgentTxGuardInfo{TxID: "tx-9", ChangedFiles: 2}, true
		},
		Resolve: func(txID, action string) (string, error) {
			resolved = append(resolved, txID+":"+action)
			pending = false
			return "agent-tx: transaction " + txID + " left pending", nil
		},
		Reset: func() { resets++ },
	})

	cmd := p.startTurnWithPolicy("Explain this project", "", false)
	if cmd != nil {
		t.Fatal("turn started despite a pending staged transaction")
	}
	guard := p.state.AgentTxGuard
	if guard == nil {
		t.Fatal("pending transaction did not open the guard")
	}
	if guard.TxID != "tx-9" || guard.ChangedFiles != 2 || guard.SelectedAction() != AgentTxGuardDetach {
		t.Fatalf("guard = %+v action=%q, want tx-9/2 staged files with detach default", guard, guard.SelectedAction())
	}
	out := ansi.Strip(Render(p.state))
	for _, want := range []string{"tx-9", "2 staged files", "Commit first (tx commit)", "Abort transaction (tx abort)", "Continue detached"} {
		if !strings.Contains(out, want) {
			t.Fatalf("guard card missing %q:\n%s", want, out)
		}
	}

	keyPress(p, tea.KeyMsg{Type: tea.KeyEnter})
	if p.state.AgentTxGuard != nil {
		t.Fatal("Enter did not close the guard")
	}
	if len(resolved) != 1 || resolved[0] != "tx-9:detach" {
		t.Fatalf("resolved = %v, want detach", resolved)
	}

	// /new defers creation until the warning is answered, then resets the
	// active transaction pointer at the new task boundary.
	pending = true
	created := 0
	p.sessionActions = SessionActions{
		New: func() (*session.Session, OpenedSession, error) {
			created++
			return &session.Session{ID: 9, Title: "fresh"}, OpenedSession{}, nil
		},
	}
	p.createNewSession("fresh")
	if p.state.AgentTxGuard == nil {
		t.Fatal("/new did not open the pending transaction guard")
	}
	if created != 0 || resets != 0 {
		t.Fatalf("new session ran before guard resolution: created=%d resets=%d", created, resets)
	}
	keyPress(p, tea.KeyMsg{Type: tea.KeyUp})
	keyPress(p, tea.KeyMsg{Type: tea.KeyUp})
	if got := p.state.AgentTxGuard.SelectedAction(); got != AgentTxGuardCommit {
		t.Fatalf("selected action = %q, want commit after two up moves", got)
	}
	keyPress(p, tea.KeyMsg{Type: tea.KeyEnter})
	if p.state.AgentTxGuard != nil {
		t.Fatal("guard stayed open after commit choice")
	}
	if len(resolved) != 2 || resolved[1] != "tx-9:commit" {
		t.Fatalf("resolved = %v, want commit", resolved)
	}
	if created != 1 || resets != 1 {
		t.Fatalf("new session continuation created=%d resets=%d, want 1/1", created, resets)
	}
}

// The auto policy resolves once per run and publishes the choice in the
// status/footer projection.
func TestAgentTxRunChoiceSurfacedInStatusAndFooter(t *testing.T) {
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content:    []ai.ContentBlock{ai.TextContent{Text: "Done."}},
				StopReason: ai.StopEndTurn,
			}), nil
		},
		Tools: []agent.Tool{&idleTool{}},
		Project: func(agent.ProjectionRequest) agent.ProjectionResult {
			return agent.ProjectionResult{
				Tools:  []agent.Tool{},
				Report: agent.ProjectionReport{Conversational: true, Stage: "answer"},
			}
		},
		ChatSystem: prompt.ChatBlocks(),
		MaxTurns:   4,
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	p := NewProgram(loop, "p/m", 200_000)
	defer p.catalogCancel()
	p.state.Apply(TerminalResized{Width: 140, Height: 40})
	p.task.Ephemeral = func(contract.IntentContract, string, cognition.RepositoryFacts) bool { return true }
	p.task.Current = func() (TaskResume, bool) { return TaskResume{}, false }
	p.task.Begin = func(contract.IntentContract, *agent.TargetSnapshot) TaskProjection {
		return TaskProjection{ID: "should-not-exist"}
	}

	const label = "agent-tx: off (single-file edit)"
	calls := 0
	var gotIntent workspace.IntentContract
	p.SetAgentTxRunStartHandler(func(intent workspace.IntentContract, authority string) string {
		calls++
		gotIntent = intent
		return label
	})

	done := make(chan struct{})
	go func() { defer close(done); p.runTurn("Fix the typo in README.md") }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("runTurn hung")
	}
	if calls != 1 {
		t.Fatalf("run selector called %d times, want once", calls)
	}
	if gotIntent.Objective != "Fix the typo in README.md" {
		t.Fatalf("selector intent = %q", gotIntent.Objective)
	}
	for {
		select {
		case e := <-p.events:
			p.state.Apply(e)
		default:
			if p.state.AgentTxRun != label {
				t.Fatalf("state agent-tx run choice = %q, want %q", p.state.AgentTxRun, label)
			}
			left, right := statusZones(p.state)
			if !strings.Contains(left+" "+right, label) {
				t.Fatalf("status bar = %q/%q, want run choice", left, right)
			}
			footer := &TurnFooter{Kind: FooterVerified, Detail: "1 tool call", AgentTx: label}
			if got := footerText(footer); !strings.Contains(got, label) {
				t.Fatalf("footer text = %q, want run choice %q", got, label)
			}
			return
		}
	}
}

// The pending shadow badge is its own counter with a typechange total. It does
// not force the resting phase to needs_review and renders in header, status,
// live status, and footer surfaces.
func TestAgentTxPendingBadgeIsDistinctFromReview(t *testing.T) {
	forceTrueColor(t)
	s := New()
	s.Apply(TerminalResized{Width: 160, Height: 40})
	s.Apply(AgentTxPendingUpdated{
		TxID: "tx-20261228-05", ChangedFiles: 4, TypeChanges: 4,
		TypeChangePaths: []string{"crates/gry-core/assets/nomic/a.json"},
	})
	if got := DeriveRuntime(s); got == RuntimeReview {
		t.Fatalf("runtime = %s, pending tx alone was reported as needs review", got)
	}
	left, right := statusZones(s)
	const badge = "tx pending (4 files, 4 typechanges)"
	if !strings.Contains(left+" "+right, badge) {
		t.Fatalf("status bar = %q/%q, want %q", left, right, badge)
	}
	live := ansi.Strip(liveStatusLine(s, PaletteFor(s.Theme), ComputeLayout(s)))
	if !strings.Contains(live, badge) {
		t.Fatalf("live status = %q, want %q", live, badge)
	}
	frame := ansi.Strip(Render(s))
	header := strings.Split(frame, "\n")[0]
	if !strings.Contains(header, badge) {
		t.Fatalf("header = %q, want %q", header, badge)
	}
	if strings.Contains(strings.ToLower(header), "needs review") {
		t.Fatalf("header conflated pending tx with needs review: %q", header)
	}

	review := &TurnFooter{
		Kind:      FooterReview,
		Headline:  "Paused — required check did not pass",
		Detail:    "required check did not pass: go test ./...",
		PendingTx: badge,
	}
	rows := strings.Join(footerLines(review, 120), "\n")
	if !strings.Contains(rows, badge) {
		t.Fatalf("review footer rows lost the distinct pending badge:\n%s", rows)
	}
	if !strings.Contains(rows, "required check did not pass") {
		t.Fatalf("review footer rows lost the review reason:\n%s", rows)
	}
	verified := &TurnFooter{Kind: FooterVerified, Detail: "1 file changed · all checks clean", PendingTx: badge}
	if got := footerText(verified); !strings.Contains(got, badge) {
		t.Fatalf("verified footer = %q, want distinct pending badge", got)
	}
}

// A typechange pending transaction warns with the exact paths and the
// discard/restore remediation before the guard resolves the action.
func TestAgentTxGuardNamesTypeChangeRemediation(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	p.state.Apply(TerminalResized{Width: 160, Height: 40})
	p.SetAgentTxGuardHooks(AgentTxGuardHooks{
		Pending: func() (AgentTxGuardInfo, bool) {
			return AgentTxGuardInfo{
				TxID: "tx-20261228-05", ChangedFiles: 4, TypeChanges: 4,
				TypeChangePaths: []string{"crates/gry-core/assets/nomic/a.json"},
			}, true
		},
		Resolve: func(string, string) (string, error) { return "", nil },
	})
	if !p.openAgentTxGuard() {
		t.Fatal("typechange pending transaction did not open the guard")
	}
	guard := p.state.AgentTxGuard
	if guard == nil || guard.TypeChanges != 4 {
		t.Fatalf("guard = %+v, want TypeChanges=4", guard)
	}
	out := ansi.Strip(Render(p.state))
	for _, want := range []string{
		"tx-20261228-05", "4 staged files", "4 typechanges",
		"crates/gry-core/assets/nomic/a.json",
		"Discard or restore", "the symlinks before commit", "tx abort tx-20261228-05",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("guard card missing %q:\n%s", want, out)
		}
	}
}

// An active pending transaction owns the canonical badge. The resolved per-run
// "agent-tx: shadow" label must not render beside it in any surface.
func TestPendingTxSuppressesRedundantAgentTxRunChoice(t *testing.T) {
	forceTrueColor(t)
	s := New()
	s.Apply(TerminalResized{Width: 160, Height: 40})
	const runLabel = "agent-tx: shadow (multi-file change)"
	const badge = "tx pending (3 files, 0 typechanges)"
	s.Apply(AgentTxRunSelected{Status: runLabel})
	s.Apply(AgentTxPendingUpdated{TxID: "tx-20261228-08", ChangedFiles: 3, TypeChanges: 0})

	if got := s.AgentTxRun; got != runLabel {
		t.Fatalf("state lost the run choice: %q", got)
	}
	left, right := statusZones(s)
	status := ansi.Strip(left + " " + right)
	if !strings.Contains(status, badge) {
		t.Fatalf("status bar = %q, want canonical pending badge", status)
	}
	if strings.Contains(status, runLabel) || strings.Contains(status, "agent-tx: shadow") {
		t.Fatalf("status bar duplicated transaction state: %q", status)
	}
	live := ansi.Strip(liveStatusLine(s, PaletteFor(s.Theme), ComputeLayout(s)))
	if !strings.Contains(live, badge) || strings.Contains(live, "agent-tx: shadow") {
		t.Fatalf("live status duplicated or lost transaction state: %q", live)
	}
	frame := ansi.Strip(Render(s))
	header := strings.Split(frame, "\n")[0]
	if !strings.Contains(header, badge) || strings.Contains(header, "agent-tx: shadow") {
		t.Fatalf("header transaction state = %q, want only canonical badge", header)
	}

	footer := &TurnFooter{
		Kind:      FooterReview,
		Headline:  "Blocked — environment defect outside the staged change",
		Detail:    "BLOCKED_ENV: staged in tx",
		PendingTx: badge,
		AgentTx:   runLabel,
	}
	rows := strings.Join(footerLines(footer, 140), "\n")
	if !strings.Contains(rows, badge) {
		t.Fatalf("footer lost canonical pending badge:\n%s", rows)
	}
	if strings.Contains(rows, "agent-tx: shadow") {
		t.Fatalf("footer duplicated transaction state:\n%s", rows)
	}
	if got := footerText(footer); strings.Contains(got, "agent-tx: shadow") {
		t.Fatalf("review footer text duplicated transaction state: %q", got)
	}
	verified := &TurnFooter{Kind: FooterVerified, Detail: "1 file changed", PendingTx: badge, AgentTx: runLabel}
	if got := footerText(verified); !strings.Contains(got, badge) || strings.Contains(got, "agent-tx: shadow") {
		t.Fatalf("verified footer text duplicated transaction state: %q", got)
	}
}
