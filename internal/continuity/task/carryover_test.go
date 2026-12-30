package task

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
)

func conclusionTurn(verdict, evidence string) agent.Turn {
	return agent.Turn{Results: []agent.ToolOutcome{{
		CallID: "conclude-1", ToolName: "conclude",
		Args: map[string]any{"verdict": verdict, "status": "FINAL", "evidence": evidence},
		Result: agent.Result{
			Text: "conclusion: " + verdict,
			Details: map[string]any{
				"verdict": verdict, "status": "FINAL", "evidence": evidence,
			},
		},
	}}}
}

func completedInvestigationController(t *testing.T, root string, verdict, findings string) (*Controller, func(workspace.Workspace)) {
	t.Helper()
	role := workspace.Fuzz
	controller := NewController(NewStore(root), nil)
	controller.SetRoleSource(func() workspace.Workspace { return role })
	object := "investigate the project for hidden bugs and propose improvements"
	if _, err := controller.Begin(workspace.BuildIntentContract(object), nil); err != nil {
		t.Fatalf("Begin investigation: %v", err)
	}
	controller.ObserveTurns([]agent.Turn{conclusionTurn(verdict, findings)})
	if _, err := controller.CompleteWithEvidence(CompletionEvidence{
		Complete: true, Answered: true, VerificationLimitation: "static investigation answer",
	}); err != nil {
		t.Fatalf("CompleteWithEvidence: %v", err)
	}
	if current, ok := controller.Current(); !ok || current.Status != StatusCompleted {
		t.Fatalf("investigation current = %+v, want COMPLETED", current)
	}
	return controller, func(next workspace.Workspace) { role = next }
}

// A completed FUZZ BUG investigation carries its recorded finding into the
// immediate BUILD follow-up. The new task keeps its own identity and ledger,
// and the finding survives a checkpoint restore.
func TestCompletedFuzzBugCarriesFindingsIntoBuildFollowUp(t *testing.T) {
	root := t.TempDir()
	findings := "BUG 1 (high) — pointer reel never resets; BUG 2 (high) — tension never reaches the line limit"
	controller, setRole := completedInvestigationController(t, root, "BUG", findings)
	source, ok := controller.Current()
	if !ok {
		t.Fatal("investigation task was not current")
	}
	if _, _, err := controller.Detach(); err != nil {
		t.Fatalf("Detach: %v", err)
	}
	setRole(workspace.Build)
	intent := workspace.BuildIntentContract("ok, fix it")
	created, err := controller.Begin(intent, nil)
	if err != nil {
		t.Fatalf("Begin follow-up: %v", err)
	}
	if created.ID == source.ID {
		t.Fatal("the BUILD follow-up reused the completed investigation task")
	}
	if created.Context.Carryover == nil {
		t.Fatalf("carryover = nil, want the FUZZ finding; context=%+v", created.Context)
	}
	carried := created.Context.Carryover
	if carried.FromTaskID != source.ID || carried.Verdict != contract.VerdictBug ||
		!strings.Contains(carried.Findings, "pointer reel never resets") {
		t.Fatalf("carryover = %+v, want source finding", carried)
	}
	brief := strings.Join(ContextFor(created, workspace.Build, ""), "\n")
	if !strings.Contains(brief, "Carried FUZZ findings") ||
		!strings.Contains(brief, "pointer reel never resets") ||
		!strings.Contains(brief, "tension never reaches the line limit") {
		t.Fatalf("BUILD briefing lost carried findings:\n%s", brief)
	}
	if strings.Contains(strings.Join(ContextFor(created, workspace.Fuzz, ""), "\n"), "Carried FUZZ findings") {
		t.Fatal("FUZZ briefing exposed the BUILD carryover")
	}
	if len(created.Timeline) < 2 || created.Timeline[0].Kind != TimelineCreated ||
		created.Timeline[1].Kind != TimelineCheckpoint ||
		!strings.Contains(created.Timeline[1].Summary, "carried FUZZ findings") {
		t.Fatalf("timeline = %+v, want created before carried checkpoint", created.Timeline)
	}

	restoredController := NewController(NewStore(root), nil)
	restoredController.SetRoleSource(func() workspace.Workspace { return workspace.Build })
	restored, found, err := restoredController.Restore()
	if err != nil || !found {
		t.Fatalf("Restore = found:%v err:%v", found, err)
	}
	if restored.Context.Carryover == nil ||
		!strings.Contains(restored.Context.Carryover.Findings, "pointer reel never resets") {
		t.Fatalf("restored carryover = %+v, want persisted finding", restored.Context.Carryover)
	}
}

func TestCarryoverRequiresBugVerdictAndDeicticFollowUp(t *testing.T) {
	t.Run("safe verdict does not carry", func(t *testing.T) {
		controller, setRole := completedInvestigationController(t, t.TempDir(), "SAFE", "no defect observed")
		if _, _, err := controller.Detach(); err != nil {
			t.Fatalf("Detach: %v", err)
		}
		setRole(workspace.Build)
		created, err := controller.Begin(workspace.BuildIntentContract("ok, fix it"), nil)
		if err != nil {
			t.Fatalf("Begin follow-up: %v", err)
		}
		if created.Context.Carryover != nil {
			t.Fatalf("carryover from SAFE = %+v, want none", created.Context.Carryover)
		}
	})
	t.Run("unrelated prompt does not carry", func(t *testing.T) {
		controller, setRole := completedInvestigationController(t, t.TempDir(), "BUG", "BUG 1 — broken")
		if _, _, err := controller.Detach(); err != nil {
			t.Fatalf("Detach: %v", err)
		}
		setRole(workspace.Build)
		created, err := controller.Begin(workspace.BuildIntentContract("write a README for the project"), nil)
		if err != nil {
			t.Fatalf("Begin unrelated: %v", err)
		}
		if created.Context.Carryover != nil {
			t.Fatalf("carryover leaked into unrelated task = %+v", created.Context.Carryover)
		}
	})
}
