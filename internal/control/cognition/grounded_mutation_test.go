package cognition

import (
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// An execution directive that names a mutating transaction control action is
// grounded for mutation: its shape permits the host change in BUILD without
// turning the completion objective into a mutation objective.
func TestGroundedExecutionMutationShapeAllowsMutation(t *testing.T) {
	intent := contract.IntentContract{
		Objective: "Call bash with `tx commit tx-1` and run go test ./... on the host.",
		Kind:      contract.ObjectiveExecution,
		Grounding: &contract.IntentGrounding{
			MutationIntent: true,
			Action:         contract.GroundingMutate,
			Actions:        []contract.GroundingAction{contract.GroundingExecute, contract.GroundingMutate},
		},
	}
	build := BuildShape(intent, ShapeParams{Authority: "build"})
	if !build.Mutation.Allowed {
		t.Fatal("grounded execution mutation was read-only in BUILD")
	}
	ask := BuildShape(intent, ShapeParams{Authority: "ask"})
	if ask.Mutation.Allowed {
		t.Fatal("grounded execution mutation was allowed under ASK authority")
	}

	suff := EvaluateSufficiency(build, NewEvidenceState(), ExecutionState{
		Mutated:          true,
		Executed:         true,
		FirstMutation:    1,
		LastMutation:     1,
		LastVerification: 2,
		LastExecution:    2,
	}, false)
	if suff.Kind == BlockUnauthorizedMutation {
		t.Fatalf("grounded mutation was rejected as unauthorized: %+v", suff)
	}
}
