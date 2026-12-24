package task

import (
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
)

// A verified active transaction is a real observed change for the durable task
// even though the host file is not written yet. The task must record the
// staged path and the same-outcome check so completion does not close as "no
// observed change".
func TestStagedTransactionChangeSatisfiesDurableCompletion(t *testing.T) {
	controller := NewController(NewStore(t.TempDir()), nil)
	role := workspace.Build
	controller.SetRoleSource(func() workspace.Workspace { return role })
	target := contract.Target{Kind: contract.TargetPath, Value: "staged.go"}
	intent := contract.IntentContract{
		Objective: "Add staged.go and verify it.",
		Kind:      contract.ObjectiveMutation,
		Targets:   []contract.Target{target},
		ExpectedChanges: []contract.ExpectedChange{{
			Target: target, Operation: contract.ChangeCreate,
		}},
		MutationScope: contract.MutationScope{
			Kind: contract.MutationScopePaths, Files: []string{"staged.go"},
		},
	}
	if _, err := controller.Begin(intent, nil); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	controller.ObserveTurns([]agent.Turn{{Results: []agent.ToolOutcome{{
		CallID: "call-staged", ToolName: "bash",
		Args: map[string]any{"command": "printf 'package x\\n' > staged.go && go test ./..."},
		Result: agent.Result{
			Text:     "go test passed; changes held in active transaction tx-1",
			Executes: true, Finished: true, Verifies: true,
			Verification: &agent.VerificationEvidence{
				Command: "go test ./...", Check: contract.CheckTest,
			},
			StagedChanges: []agent.StagedChange{{
				Path: "staged.go", Op: "add", TransactionID: "tx-1",
			}},
			Details: map[string]any{"command": "printf 'package x\\n' > staged.go && go test ./...", "exitCode": 0},
		},
	}}}})
	if _, err := controller.Sync(); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	completed, err := controller.CompleteWithEvidence(CompletionEvidence{Complete: true, Answered: true})
	if err != nil {
		t.Fatalf("CompleteWithEvidence rejected a verified staged change: %v", err)
	}
	if completed.Status != StatusCompleted {
		t.Fatalf("status = %s, want COMPLETED", completed.Status)
	}
	proof, ok := completed.CompletionProof()
	if !ok || !proof.Observed {
		t.Fatalf("completion proof = %+v, ok=%v; want observed staged change", proof, ok)
	}
}
