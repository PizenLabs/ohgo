package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestAutonomyCommandReportsAndSwitchesPolicy(t *testing.T) {
	// The contract: /autonomy is a policy surface. Status is honest, a known
	// mode is applied, and an unknown mode is refused without a change.
	p := NewProgram(nil, "test", 0)
	mode := "manual"
	p.SetAutonomyHooks(AutonomyHooks{
		Mode: func() string { return mode },
		SetMode: func(name string) (string, error) {
			if name != "adaptive" && name != "manual" {
				return "", errUnknownMode{name}
			}
			mode = name
			return mode, nil
		},
	})

	p.autonomyCommand(nil)
	if got := lastNotice(p); !strings.Contains(got, "autonomy: manual") {
		t.Fatalf("status = %q", got)
	}

	p.autonomyCommand([]string{"adaptive"})
	if mode != "adaptive" {
		t.Fatalf("mode = %q, want adaptive", mode)
	}
	if got := lastNotice(p); !strings.Contains(got, "autonomy: adaptive") {
		t.Fatalf("toggle notice = %q", got)
	}

	p.autonomyCommand([]string{"hardened"})
	if mode != "adaptive" {
		t.Fatalf("an unknown mode changed the policy to %q", mode)
	}
	if got := lastNotice(p); !strings.Contains(got, "unknown mode") {
		t.Fatalf("refusal = %q", got)
	}
}

func TestAutonomyCandidatesAreAdvisoryOutput(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	p.SetAutonomyHooks(AutonomyHooks{
		Candidates: func() ([]PolicyCandidate, error) {
			return []PolicyCandidate{{
				Tool:      "bash",
				Class:     "verify",
				Approvals: 7,
				Failures:  0,
				Recommend: "review for automatic execution",
			}}, nil
		},
	})
	p.autonomyCommand([]string{"candidates"})
	got := lastNotice(p)
	if !strings.Contains(got, "advisory, never authority") || !strings.Contains(got, "bash") {
		t.Fatalf("candidates = %q", got)
	}
}

func TestActivityCommandBoundsAndRendersRows(t *testing.T) {
	// Activity is an inspectable audit surface: it honours a bound, refuses a
	// non-positive one, and never renders an empty record as data.
	p := NewProgram(nil, "test", 0)
	asked := 0
	p.SetAutonomyHooks(AutonomyHooks{
		Records: func(_ string, _ bool, limit int) ([]ActionRecord, error) {
			asked = limit
			return []ActionRecord{{
				At: "10:21:03", Tool: "bash", Class: "verify", Risk: "MEDIUM",
				Scope: "workspace", Outcome: "AUTO", Autonomy: "adaptive",
				Verified: true, Detail: "go test ./...",
			}}, nil
		},
	})

	p.activityCommand([]string{"500"})
	if asked != 200 {
		t.Fatalf("limit = %d, want the 200-row cap", asked)
	}
	got := lastNotice(p)
	for _, want := range []string{"go test ./...", "bash", "AUTO", "verified", "adaptive"} {
		if !strings.Contains(got, want) {
			t.Fatalf("activity row missing %q: %q", want, got)
		}
	}
	if strings.Contains(got, "DECISION") || strings.Contains(got, "RESULT") {
		t.Fatalf("activity leaked internal stages: %q", got)
	}

	p.activityCommand([]string{"0"})
	if got := lastNotice(p); !strings.Contains(got, "usage: /activity") {
		t.Fatalf("non-positive limit = %q", got)
	}
}

func TestActivityCommandSurfacesLedgerWriteFailure(t *testing.T) {
	// A broken audit trail must stay diagnosable: the rows still render, and
	// the failure appears as one bounded line rather than being swallowed.
	p := NewProgram(nil, "test", 0)
	p.SetAutonomyHooks(AutonomyHooks{
		Records: func(string, bool, int) ([]ActionRecord, error) { return nil, nil },
		Health:  func() string { return "ledger: 2 write failure(s) after 1 recorded action(s)" },
	})
	p.activityCommand(nil)
	got := lastNotice(p)
	if !strings.Contains(got, "no actions recorded yet") || !strings.Contains(got, "2 write failure") {
		t.Fatalf("activity health = %q", got)
	}
}

func TestConsolidatedCommandSurface(t *testing.T) {
	// One user-facing discovery surface: /activity is visible, while the
	// subsystem-flavoured commands remain runnable compatibility aliases but
	// stay out of autocomplete and help.
	for _, name := range []string{"activity", "settings", "permissions"} {
		spec, ok := LookupCommand(name)
		if !ok {
			t.Fatalf("/%s is not registered", name)
		}
		if spec.Hidden {
			t.Fatalf("/%s is unexpectedly hidden", name)
		}
	}
	for _, name := range []string{"autonomy", "ledger", "learn", "experience"} {
		spec, ok := LookupCommand(name)
		if !ok {
			t.Fatalf("/%s compatibility alias was removed", name)
		}
		if !spec.Hidden {
			t.Fatalf("/%s is still in the primary command surface", name)
		}
	}
	for _, suggestion := range SlashSuggestions("/") {
		switch suggestion.Name {
		case "autonomy", "ledger", "learn", "experience":
			t.Fatalf("hidden command /%s reached autocomplete", suggestion.Name)
		}
	}
}

func TestShiftTabTogglesAutonomyWithoutTouchingAuthority(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	p.state.Apply(WorkspaceUpdated{Workspace: "BUILD", HasWorkspace: true})
	mode := "manual"
	p.SetAutonomyHooks(AutonomyHooks{
		Mode: func() string { return mode },
		SetMode: func(name string) (string, error) {
			mode = name
			return name, nil
		},
	})
	p.PublishAutonomy(mode)

	keyPress(p, tea.KeyMsg{Type: tea.KeyShiftTab})
	if mode != "adaptive" {
		t.Fatalf("mode = %q, want adaptive", mode)
	}
	if p.state.Status.Workspace != "BUILD" {
		t.Fatalf("authority moved to %q", p.state.Status.Workspace)
	}
	if p.state.Status.Autonomy != "adaptive" {
		t.Fatalf("status autonomy = %q", p.state.Status.Autonomy)
	}

	keyPress(p, tea.KeyMsg{Type: tea.KeyShiftTab})
	if mode != "manual" {
		t.Fatalf("mode = %q, want manual", mode)
	}
	if p.state.Status.Workspace != "BUILD" {
		t.Fatalf("authority moved on the return toggle: %q", p.state.Status.Workspace)
	}
}

// errUnknownMode is a local test error so the handler's error path is exercised
// without importing the policy package into the presentation test.
type errUnknownMode struct{ name string }

func (e errUnknownMode) Error() string { return "unknown mode " + e.name }

func TestLearnCommandIsNonBlockingAndTruthful(t *testing.T) {
	// /learn repeats an advisory reflection. When there is no meaningful
	// signal it says so rather than inventing one.
	p := NewProgram(nil, "test", 0)
	p.SetAutonomyHooks(AutonomyHooks{
		Learning: func() (string, bool) { return "", false },
	})
	p.learningCommand()
	if got := lastNotice(p); !strings.Contains(got, "no meaningful learning checkpoint") {
		t.Fatalf("quiet reflection = %q", got)
	}

	p.SetAutonomyHooks(AutonomyHooks{
		Learning: func() (string, bool) {
			return "learning checkpoint (non-blocking)\n2 decisions · 1 denied", true
		},
	})
	p.learningCommand()
	if got := lastNotice(p); !strings.Contains(got, "non-blocking") {
		t.Fatalf("reflection = %q", got)
	}
}

func TestLearnRemainsAutomaticAndHidden(t *testing.T) {
	// The capability is automatic post-task reflection; the command is only a
	// compatibility alias and must not return to discovery.
	if spec, ok := LookupCommand("learn"); !ok || !spec.Hidden {
		t.Fatal("/learn leaked back into the primary command surface")
	}
}

func TestAdaptiveAutonomyIsVisibleInStatusBar(t *testing.T) {
	var s State
	if strings.Contains(statusLineFor(projectStatusBar(s)), "adaptive") {
		t.Fatal("manual autonomy invented a status badge")
	}
	s.Apply(AutonomyUpdated{Mode: "adaptive"})
	line := statusLineFor(projectStatusBar(s))
	if !strings.Contains(line, "adaptive") {
		t.Fatalf("adaptive autonomy missing from the status bar: %q", line)
	}
	s.Apply(AutonomyUpdated{Mode: "manual"})
	if strings.Contains(statusLineFor(projectStatusBar(s)), "adaptive") {
		t.Fatal("the adaptive badge survived the return to manual")
	}
}

func TestActivityDefaultsToCurrentTaskAndAllIsExplicit(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	var gotTask string
	var gotAll bool
	p.SetAutonomyHooks(AutonomyHooks{
		TaskID: func() string { return "task-now" },
		Records: func(taskID string, all bool, _ int) ([]ActionRecord, error) {
			gotTask, gotAll = taskID, all
			return nil, nil
		},
	})
	p.activityCommand(nil)
	if gotTask != "task-now" || gotAll {
		t.Fatalf("default read = task %q all=%v, want the current task only", gotTask, gotAll)
	}
	if got := lastNotice(p); !strings.Contains(got, "current task") {
		t.Fatalf("empty current-task message = %q", got)
	}
	p.activityCommand([]string{"--all", "5"})
	if gotTask != "" || !gotAll {
		t.Fatalf("--all read = task %q all=%v, want project history", gotTask, gotAll)
	}
	p.activityCommand([]string{"bogus"})
	if got := lastNotice(p); !strings.Contains(got, "usage: /activity") {
		t.Fatalf("bad argument = %q", got)
	}
}
