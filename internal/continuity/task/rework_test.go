package task

import (
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
)

func contractRequires(requirements []contract.VerificationRequirement, want contract.Observation) bool {
	for _, requirement := range requirements {
		if requirement.Observation.Covers(want) {
			return true
		}
	}
	return false
}

// A rework boundary and the observation it strengthens the contract with are
// durable. A restart must not resurrect the superseded change as completion
// evidence, and the repaired work must still be checked against the behavior
// the user named.
func TestRecordReworkSurvivesRestart(t *testing.T) {
	root := t.TempDir()
	controller := NewController(NewStore(root), nil)
	role := workspace.Build
	controller.SetRoleSource(func() workspace.Workspace { return role })
	started, err := controller.Begin(workspace.BuildIntentContract("Edit note.txt to say hello"), nil)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	controller.ObserveTurns([]agent.Turn{
		{Results: []agent.ToolOutcome{{
			ToolName: "write",
			Result: agent.Result{
				Text: "wrote note.txt", Mutates: true,
				AffectedPaths: []string{"note.txt"},
				Details:       map[string]any{"path": "note.txt"},
			},
		}}},
		{Results: []agent.ToolOutcome{{
			ToolName: "verify",
			Result: agent.Result{
				Text: "verification: PASS", Executes: true, Finished: true, Verifies: true,
				Verification: &agent.VerificationEvidence{
					Command: "test -f note.txt", Check: contract.CheckAny,
					Class: agent.VerificationStatic,
				},
			},
		}}},
	})
	if _, err := controller.NeedsReview("the answer was withheld for review"); err != nil {
		t.Fatalf("NeedsReview: %v", err)
	}
	if !controller.HasCurrentChange() {
		t.Fatal("the seeded change is not current")
	}
	const correction = "however, it is still asymmetrical, please help me adjust the layout"
	if _, err := controller.RecordRework(correction); err != nil {
		t.Fatalf("RecordRework: %v", err)
	}
	if controller.HasCurrentChange() {
		t.Fatal("the rework did not supersede the earlier change")
	}
	if evidence := controller.Evidence(); evidence == nil || evidence.Rework == nil {
		t.Fatal("the rework boundary was not recorded")
	}

	restored := NewController(NewStore(root), nil)
	restored.SetRoleSource(func() workspace.Workspace { return role })
	if _, _, err := restored.Restore(); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	current, ok := restored.Current()
	if !ok || current.ID != started.ID {
		t.Fatalf("restored task = %+v ok=%v, want %s", current, ok, started.ID)
	}
	if restored.HasCurrentChange() {
		t.Fatal("the restored task resurrected the superseded change")
	}
	evidence := restored.Evidence()
	if evidence == nil || evidence.Rework == nil {
		t.Fatal("the restored evidence lost the rework boundary")
	}
	if evidence.Rework.Claim != correction {
		t.Fatalf("rework claim = %q, want the correction", evidence.Rework.Claim)
	}
	if current.Contract == nil || !contractRequires(current.Contract.Verification, contract.ObserveBehavioral) {
		t.Fatalf("restored contract = %+v, want the behavioral observation", current.Contract)
	}
}
