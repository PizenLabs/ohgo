package tui

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/continuity/session"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// /settings is the discoverable control for the task rail. Toggling it takes
// effect immediately and persists through the host seam without closing the
// surface, so the user can see the consequence of the choice.
func TestSettingsCommandTogglesTaskRailAndPersists(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	p.state.Apply(TerminalResized{Width: 140, Height: 40})
	p.state.Apply(TaskProjected{Projection: TaskProjection{
		ID: "t1", Status: "RUNNING", Objective: "ship the parser",
		Items: []TaskItem{{State: taskStateActive, Label: "run the suite"}},
	}})
	if !ComputeWorkspaceLayout(p.state).Sidebar {
		t.Fatal("the rail did not appear for an open task with a todo plan")
	}

	var persisted []bool
	p.SetTaskRailChangedHandler(func(enabled bool) { persisted = append(persisted, enabled) })
	p.runCommand(Command{Name: "settings", Raw: "/settings"})
	if p.state.SettingsModal == nil {
		t.Fatal("/settings did not open the preferences surface")
	}
	if ComputeWorkspaceLayout(p.state).Sidebar {
		t.Fatal("the rail stayed beside the modal it configures")
	}

	out := ansi.Strip(Render(p.state))
	for _, want := range []string{"SETTINGS", "INTERFACE", "Task rail", "[on]"} {
		if !strings.Contains(out, want) {
			t.Errorf("settings surface missing %q:\n%s", want, out)
		}
	}

	keyPress(p, tea.KeyMsg{Type: tea.KeySpace})
	if !p.state.TaskRailDisabled {
		t.Fatal("space did not disable the task rail")
	}
	if len(persisted) != 1 || persisted[0] {
		t.Fatalf("persisted = %v, want one disabled value", persisted)
	}
	if out := ansi.Strip(Render(p.state)); !strings.Contains(out, "[off]") {
		t.Fatalf("settings surface did not reflect the disabled state:\n%s", out)
	}

	keyPress(p, tea.KeyMsg{Type: tea.KeyEsc})
	if p.state.SettingsModal != nil {
		t.Fatal("esc did not close the settings surface")
	}
	if ComputeWorkspaceLayout(p.state).Sidebar {
		t.Fatal("the rail reappeared after being disabled")
	}
	if out := ansi.Strip(Render(p.state)); !strings.Contains(out, "ship the parser") {
		t.Fatalf("the task vanished from the transcript after disabling the rail:\n%s", out)
	}
}

// The final syntax row is the /settings control for
// finalSyntax.externalJSFallback. Startup applies the saved value without
// writing back, and toggling persists through the host seam immediately.
func TestSettingsFinalSyntaxFallbackTogglesAndPersists(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	var persisted []bool
	p.SetFinalSyntaxFallbackChangedHandler(func(enabled bool) {
		persisted = append(persisted, enabled)
	})
	p.SetFinalSyntaxFallback(true)
	if len(persisted) != 0 {
		t.Fatalf("startup preference wrote back %d times", len(persisted))
	}
	p.state.Apply(SettingsOpened{})
	if p.state.SettingsModal == nil || !p.state.SettingsModal.FinalSyntaxFallback {
		t.Fatalf("settings snapshot = %+v, want fallback on", p.state.SettingsModal)
	}
	out := ansi.Strip(RenderSettingsModal(*p.state.SettingsModal, true, DarkPalette(), 74, 0))
	for _, want := range []string{
		settingsSectionVerification, settingsFinalSyntaxLabel, "[on]",
		"finalSyntax.externalJSFallback",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("settings surface missing %q:\n%s", want, out)
		}
	}

	p.state.SettingsModal.Cursor = settingsRowFinalSyntax
	keyPress(p, tea.KeyMsg{Type: tea.KeySpace})
	if p.state.FinalSyntaxExternalJSFallback || p.state.SettingsModal.FinalSyntaxFallback {
		t.Fatal("space did not disable the JS/TS fallback")
	}
	if len(persisted) != 1 || persisted[0] {
		t.Fatalf("persisted = %v, want one disabled value", persisted)
	}
	if out := ansi.Strip(Render(p.state)); !strings.Contains(out, "[off]") {
		t.Fatalf("settings surface did not reflect the disabled fallback:\n%s", out)
	}
}

// The settings modal keeps the shared modal geometry: every rendered line
// stays inside the requested width, and the row states its value as a word.
func TestSettingsModalFitsWidthAndStatesValue(t *testing.T) {
	for _, width := range []int{44, 74} {
		out := RenderSettingsModal(SettingsState{}, true, DarkPalette(), width, 16)
		plain := ansi.Strip(out)
		for _, line := range strings.Split(plain, "\n") {
			if got := CellWidth(line); got > width {
				t.Fatalf("width %d: line %q = %d cells", width, line, got)
			}
		}
		for _, want := range []string{"SETTINGS", "INTERFACE", "Task rail", "[on]"} {
			if !strings.Contains(plain, want) {
				t.Errorf("width %d: settings surface missing %q:\n%s", width, want, plain)
			}
		}
	}
}

// The settings dialog keeps a uniform inner margin, a reserved focus gutter,
// blank lines before every section, and one-line descriptions at the standard
// modal width.
func TestSettingsModalLayoutAndHierarchy(t *testing.T) {
	pal := DarkPalette()
	view := SettingsState{
		Cursor:         settingsRowSuggestion,
		SuggestionMode: config.SuggestionAuto,
	}
	out := RenderSettingsModal(view, true, pal, 74, 0)
	plain := ansi.Strip(out)
	lines := strings.Split(plain, "\n")
	if len(lines) < 3 {
		t.Fatalf("settings modal rendered %d lines:\n%s", len(lines), plain)
	}

	// Every body and footer line keeps at least two cells of inner padding on
	// both sides; the footer rule's inset rule is the only exception.
	for _, line := range lines[1 : len(lines)-1] {
		if strings.Contains(line, "──") {
			continue
		}
		if !strings.HasPrefix(line, "│  ") || !strings.HasSuffix(line, "  │") {
			t.Errorf("line lacks horizontal padding: %q", line)
		}
	}

	inner := make([]string, 0, len(lines))
	for _, line := range lines[1 : len(lines)-1] {
		inner = append(inner, strings.TrimSpace(strings.Trim(line, "│")))
	}
	headers := []string{settingsSectionInterface, settingsSectionAutonomy, settingsSectionVerification, settingsSectionExperience, settingsSectionCleanup}
	for _, header := range headers {
		idx := -1
		for i, line := range inner {
			if line == header {
				idx = i
				break
			}
		}
		if idx < 0 {
			t.Fatalf("section header %q missing:\n%s", header, plain)
		}
		if idx > 0 && inner[idx-1] != "" {
			t.Errorf("section header %q is not preceded by a blank line:\n%s", header, plain)
		}
	}

	labelCol := func(line, label string) int {
		at := strings.Index(line, label)
		if at < 0 {
			return -1
		}
		return CellWidth(line[:at])
	}
	var railLine, suggestionLine string
	for _, line := range lines {
		if strings.Contains(line, settingsTaskRailLabel) {
			railLine = line
		}
		if strings.Contains(line, settingsSuggestionLabel) {
			suggestionLine = line
		}
	}
	if railLine == "" || suggestionLine == "" {
		t.Fatalf("settings rows missing:\n%s", plain)
	}
	railCol, suggestionCol := labelCol(railLine, settingsTaskRailLabel), labelCol(suggestionLine, settingsSuggestionLabel)
	if railCol != suggestionCol {
		t.Fatalf("label columns differ: %d vs %d", railCol, suggestionCol)
	}
	if !strings.Contains(suggestionLine, "│  "+settingsActiveMarker) {
		t.Errorf("focused row missing the reserved gutter marker: %q", suggestionLine)
	}
	if !strings.Contains(railLine, "│    "+settingsTaskRailLabel) {
		t.Errorf("inactive row label is not gutter-aligned: %q", railLine)
	}

	// Focus moves without shifting the labels.
	view.Cursor = settingsRowTaskRail
	plain = ansi.Strip(RenderSettingsModal(view, true, pal, 74, 0))
	for _, line := range strings.Split(plain, "\n") {
		if strings.Contains(line, settingsTaskRailLabel) {
			if labelCol(line, settingsTaskRailLabel) != railCol {
				t.Fatalf("task rail label moved on focus: %q", line)
			}
			if !strings.Contains(line, "│  "+settingsActiveMarker) {
				t.Errorf("focused row missing the reserved gutter marker: %q", line)
			}
		}
	}

	// Lessons note stays on one clean line at the standard modal width.
	view.Cursor = settingsRowExperience
	plain = ansi.Strip(RenderSettingsModal(view, true, pal, 74, 0))
	noteLines := 0
	for _, line := range strings.Split(plain, "\n") {
		if strings.Contains(line, settingsExperienceNote) {
			noteLines++
		}
	}
	if noteLines != 1 {
		t.Fatalf("lessons note rendered on %d lines, want one:\n%s", noteLines, plain)
	}

	// Focused row carries the surface highlight; state values use the
	// on=green, auto=teal/cyan, off/disabled/action=muted hierarchy.
	out = RenderSettingsModal(view, true, pal, 74, 0)
	for _, want := range []string{
		pal.ToolDone.Render("[on]"),
		pal.Cyan.Render("[auto]"),
		pal.Muted.Render("[off]"),
		pal.Muted.Render("[disabled]"),
		pal.Muted.Render("[press Enter]"),
	} {
		if !strings.Contains(out, want) {
			t.Errorf("settings hierarchy missing style %q:\n%s", want, out)
		}
	}
	bg := pal.UserBG.GetBackground()
	if marker := pal.Selected.Background(bg).Render(settingsActiveMarker); !strings.Contains(out, "  "+marker) {
		t.Errorf("focused row missing highlighted marker: %q", marker)
	}
	if label := pal.Choice.Bold(true).Background(bg).Render(settingsExperienceLabel); !strings.Contains(out, label) {
		t.Errorf("focused row label missing crisp highlight: %q", label)
	}

	// Footer hints survive at the standard width.
	for _, want := range []string{
		"↑↓ move · enter / space toggle / run · ←→ adjust · Esc / q close",
	} {
		if !strings.Contains(plain, want) {
			t.Errorf("settings footer missing %q:\n%s", want, plain)
		}
	}
}

// The settings row is a truthful projection of the preference: an explicit
// startup value is applied without calling the persistence handler, and the
// toggle can re-enable a previously disabled rail.
func TestTaskRailPreferenceAppliesWithoutWritingBack(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	p.state.Apply(TerminalResized{Width: 140, Height: 40})
	var writes int
	p.SetTaskRailChangedHandler(func(bool) { writes++ })
	p.SetTaskRailEnabled(false)
	if !p.state.TaskRailDisabled {
		t.Fatal("startup preference was not applied")
	}
	if writes != 0 {
		t.Fatalf("startup preference wrote back %d times", writes)
	}
	p.state.Apply(TaskProjected{Projection: TaskProjection{
		ID: "t1", Status: "RUNNING", Objective: "ship the parser",
		Items: []TaskItem{{State: taskStateActive, Label: "run the suite"}},
	}})
	if ComputeWorkspaceLayout(p.state).Sidebar {
		t.Fatal("a disabled preference still opened the rail")
	}

	p.state.Apply(SettingsOpened{})
	keyPress(p, tea.KeyMsg{Type: tea.KeySpace})
	if p.state.TaskRailDisabled {
		t.Fatal("space did not re-enable the task rail")
	}
	if writes != 1 {
		t.Fatalf("toggle wrote %d times, want once", writes)
	}
	p.state.Apply(SettingsClosed{})
	if !ComputeWorkspaceLayout(p.state).Sidebar {
		t.Fatal("the rail did not return after re-enabling the preference")
	}
}

// The cleanup section exposes the durable retention controls and proves the
// manual pass is executed with the value currently on screen.
func TestSettingsCleanupSectionPrunesManually(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	p.AttachSession(nil, &session.Session{ID: 77}, nil)
	p.SetCleanupSettings(false, DefaultKeepRecentSessions)
	var savedAuto []bool
	var savedKeep []int
	p.SetCleanupChangedHandler(func(auto bool, keep int) {
		savedAuto = append(savedAuto, auto)
		savedKeep = append(savedKeep, keep)
	})
	var ranWith int
	var ranActive int64
	p.SetCleanupRunner(func(keep int, active int64) (int, error) {
		ranWith = keep
		ranActive = active
		return 3, nil
	})
	p.state.Apply(SettingsOpened{})

	out := ansi.Strip(RenderSettingsModal(*p.state.SettingsModal, true, DarkPalette(), 74, 30))
	for _, want := range []string{"CLEANUP", "Auto-Prune Sessions", "[off]", "Keep Recent Max", "[10]", "Run Manual Clean", "[press Enter]"} {
		if !strings.Contains(out, want) {
			t.Errorf("settings cleanup section missing %q:\n%s", want, out)
		}
	}

	// Auto-prune toggles through Enter/Space on its own row.
	p.state.SettingsModal.Cursor = settingsRowAutoPrune
	keyPress(p, tea.KeyMsg{Type: tea.KeySpace})
	if !p.state.AutoPruneEnabled {
		t.Fatal("space did not enable auto-prune")
	}
	if len(savedAuto) != 1 || !savedAuto[0] {
		t.Fatalf("saved auto-prune = %v, want one enabled value", savedAuto)
	}

	// Keep Recent Max adjusts with the numeric keys.
	p.state.SettingsModal.Cursor = settingsRowKeepRecent
	keyPress(p, tea.KeyMsg{Type: tea.KeyRight})
	if p.state.KeepRecentMax != DefaultKeepRecentSessions+1 {
		t.Fatalf("keep recent = %d, want %d", p.state.KeepRecentMax, DefaultKeepRecentSessions+1)
	}
	if len(savedKeep) == 0 || savedKeep[len(savedKeep)-1] != DefaultKeepRecentSessions+1 {
		t.Fatalf("saved keep = %v, want the adjusted value persisted", savedKeep)
	}

	// Run Manual Clean uses the adjusted value.
	p.state.SettingsModal.Cursor = settingsRowManualClean
	keyPress(p, tea.KeyMsg{Type: tea.KeyEnter})
	if ranWith != DefaultKeepRecentSessions+1 {
		t.Fatalf("manual clean ran with keep=%d, want %d", ranWith, DefaultKeepRecentSessions+1)
	}
	if ranActive != 77 {
		t.Fatalf("manual clean active session = %d, want the live session 77", ranActive)
	}
	if !strings.Contains(p.state.SettingsModal.Notice, "pruned 3") {
		t.Fatalf("notice = %q, want the measured prune count", p.state.SettingsModal.Notice)
	}
}

// A malformed numeric value from a host never turns into "keep zero": the
// retained set always has at least one recent session.
func TestSettingsKeepRecentHasSafeFloor(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	p.SetCleanupSettings(false, 0)
	if p.state.KeepRecentMax != DefaultKeepRecentSessions {
		t.Fatalf("keep recent = %d, want the default", p.state.KeepRecentMax)
	}
	p.state.Apply(SettingsOpened{})
	p.state.SettingsModal.Cursor = settingsRowKeepRecent
	for i := 0; i < 20; i++ {
		keyPress(p, tea.KeyMsg{Type: tea.KeyLeft})
	}
	if p.state.KeepRecentMax != 1 {
		t.Fatalf("keep recent = %d, want the floor of 1", p.state.KeepRecentMax)
	}
}

// The command registry is the discovery source, so /settings must be there for
// the slash palette and help center to teach it.
func TestSettingsCommandIsRegistered(t *testing.T) {
	for _, spec := range Commands {
		if spec.Name == "settings" {
			if spec.Category != CommandGroupControl {
				t.Fatalf("settings category = %q, want control", spec.Category)
			}
			return
		}
	}
	t.Fatal("/settings is missing from the command registry")
}

// Settings owns configuration for autonomy and exposes the user-facing
// projection of learned experience. Activity stays separate: selecting it
// closes settings and opens the read-only record.
func TestSettingsExposesAutonomyExperienceAndActivity(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	p.state.Apply(TerminalResized{Width: 140, Height: 48})
	mode := "manual"
	p.SetAutonomyHooks(AutonomyHooks{
		Mode: func() string { return mode },
		SetMode: func(name string) (string, error) {
			mode = name
			return name, nil
		},
		Records: func(string, bool, int) ([]ActionRecord, error) {
			return []ActionRecord{{At: "10:00:00", Tool: "bash", Class: "verify", Outcome: "AUTO", Autonomy: "adaptive", Verified: true}}, nil
		},
	})
	p.SetExperienceHooks(ExperienceHooks{
		List: func() []ExperienceView {
			return []ExperienceView{
				{ID: "experience:promoted", Status: "promoted", Statement: "prefer the shorter sufficient observation sequence"},
				{ID: "experience:candidate", Status: "candidate", Statement: "speculative advice", Observations: 1},
				{ID: "experience:rejected", Status: "rejected", Statement: "contradicted advice", Contradictions: 4},
			}
		},
	})

	p.runCommand(Command{Name: "settings", Raw: "/settings"})
	out := ansi.Strip(RenderSettingsModal(*p.state.SettingsModal, true, DarkPalette(), 74, 40))
	for _, want := range []string{"AUTONOMY", "Mode", "[manual]", "EXPERIENCE", "Lessons", "1 useful · 1 review"} {
		if !strings.Contains(out, want) {
			t.Fatalf("settings surface missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "obs=") || strings.Contains(out, "speculative advice") {
		t.Fatalf("settings leaked raw experience detail:\n%s", out)
	}

	p.state.SettingsModal.Cursor = settingsRowAutonomy
	keyPress(p, tea.KeyMsg{Type: tea.KeySpace})
	if mode != "adaptive" {
		t.Fatalf("settings did not change autonomy: %q", mode)
	}
	if p.state.SettingsModal.Autonomy != "adaptive" {
		t.Fatalf("settings snapshot = %q", p.state.SettingsModal.Autonomy)
	}

	p.state.SettingsModal.Cursor = settingsRowExperience
	keyPress(p, tea.KeyMsg{Type: tea.KeyEnter})
	notice := p.state.SettingsModal.Notice
	if !strings.Contains(notice, "prefer the shorter sufficient observation sequence") {
		t.Fatalf("experience detail = %q", notice)
	}
	if strings.Contains(notice, "speculative advice") || strings.Contains(notice, "contradicted advice") {
		t.Fatalf("unvalidated experience surfaced as advice: %q", notice)
	}

}

// /settings exposes agent-tx as one optional execution-boundary row. The row
// cycles disabled -> auto -> enabled -> disabled through the host seam,
// refuses while an active transaction owns the workspace, and never overrides
// an environment variable.
func TestSettingsAgentTxRowCyclesPolicyAndTransactionLock(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	p.state.Apply(TerminalResized{Width: 140, Height: 40})
	policy, status, locked := "disabled", "disabled", false
	p.SetAgentTxPolicyStateProvider(func() (string, string, bool) { return policy, status, locked })
	var changes []string
	p.SetAgentTxPolicyChangedHandler(func(next string) (string, string, bool, error) {
		changes = append(changes, next)
		policy = next
		status = next
		return policy, status, locked, nil
	})
	p.runCommand(Command{Name: "settings", Raw: "/settings"})
	if p.state.SettingsModal == nil {
		t.Fatal("/settings did not open")
	}
	out := ansi.Strip(Render(p.state))
	for _, want := range []string{"Agent-TX", "[disabled]"} {
		if !strings.Contains(out, want) {
			t.Fatalf("settings missing %q:\n%s", want, out)
		}
	}

	p.state.SettingsModal.Cursor = settingsRowAgentTx
	keyPress(p, tea.KeyMsg{Type: tea.KeySpace})
	if len(changes) != 1 || changes[0] != "auto" {
		t.Fatalf("policy changes = %v, want auto", changes)
	}
	if out := ansi.Strip(Render(p.state)); !strings.Contains(out, "[auto]") || !strings.Contains(out, "multi-file") {
		t.Fatalf("row did not show the auto policy and note:\n%s", out)
	}
	keyPress(p, tea.KeyMsg{Type: tea.KeySpace})
	if len(changes) != 2 || changes[1] != "enabled" {
		t.Fatalf("policy changes = %v, want enabled after auto", changes)
	}
	if out := ansi.Strip(Render(p.state)); !strings.Contains(out, "[enabled]") {
		t.Fatalf("row did not show the enabled policy:\n%s", out)
	}
	keyPress(p, tea.KeyMsg{Type: tea.KeySpace})
	if len(changes) != 3 || changes[2] != "disabled" {
		t.Fatalf("policy changes = %v, want disabled after enabled", changes)
	}
	if out := ansi.Strip(Render(p.state)); !strings.Contains(out, "[disabled]") {
		t.Fatalf("row did not show the disabled policy:\n%s", out)
	}

	// Fallback keeps the stored policy visible and explains the native shell.
	policy, status, locked = "enabled", "fallback", false
	p.state.Apply(SettingsOpened{})
	p.refreshSettingsSnapshot()
	out = ansi.Strip(Render(p.state))
	for _, want := range []string{"[enabled]", "native shell"} {
		if !strings.Contains(out, want) {
			t.Fatalf("fallback render missing %q:\n%s", want, out)
		}
	}

	// An active transaction disables the toggle and leaves the handler alone.
	policy, status, locked = "enabled", "enabled", true
	p.state.Apply(SettingsOpened{})
	p.refreshSettingsSnapshot()
	p.state.SettingsModal.Cursor = settingsRowAgentTx
	keyPress(p, tea.KeyMsg{Type: tea.KeySpace})
	if len(changes) != 3 {
		t.Fatalf("locked toggle called the handler: %v", changes)
	}
	if p.state.SettingsModal.Notice == "" || !strings.Contains(p.state.SettingsModal.Notice, "active transaction") {
		t.Fatalf("locked notice = %q, want active transaction refusal", p.state.SettingsModal.Notice)
	}

	// An environment override keeps the policy visible and refuses toggling.
	policy, status, locked = "auto", "env override", false
	p.state.Apply(SettingsOpened{})
	p.refreshSettingsSnapshot()
	p.state.SettingsModal.Cursor = settingsRowAgentTx
	keyPress(p, tea.KeyMsg{Type: tea.KeySpace})
	if len(changes) != 3 {
		t.Fatalf("env override called the handler: %v", changes)
	}
	if out := ansi.Strip(Render(p.state)); !strings.Contains(out, "[auto]") {
		t.Fatalf("row did not keep the stored policy under env override:\n%s", out)
	}
}
