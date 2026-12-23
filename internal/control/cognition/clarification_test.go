package cognition

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// A material ambiguity must surface as an early clarification and block
// mutation instead of letting the model guess an option and discover the
// ambiguity at the repair stage.
func TestMaterialAmbiguityRequestsEarlyClarificationAndBlocksMutation(t *testing.T) {
	intent := contract.IntentContract{
		Objective: "Implement config loading by extending the parser or writing a new reader",
		Kind:      contract.ObjectiveMutation,
		Grounding: &contract.IntentGrounding{
			Objective: "Implement config loading by extending the parser or writing a new reader",
			Action:    contract.GroundingMutate,
			Ambiguities: []contract.Ambiguity{{
				Kind:     "unresolved_alternative",
				Detail:   "the request names competing approaches without choosing",
				Material: true,
			}},
		},
	}
	shape := BuildShape(intent, ShapeParams{Authority: "build", Intent: "execute"})
	if shape.Mutation.Allowed {
		t.Fatal("material ambiguity left mutation allowed")
	}
	if len(shape.MaterialAmbiguities) != 1 {
		t.Fatalf("material ambiguities = %v, want one detail", shape.MaterialAmbiguities)
	}
	clarification, ok := EarlyClarification(shape, ExecutionState{})
	if !ok || !strings.Contains(clarification, "competing approaches without choosing") {
		t.Fatalf("early clarification = %q, %v; want the ambiguity detail", clarification, ok)
	}
	rendered := RenderState(shape, NewEvidenceState(), SummarizeExecution(nil),
		Sufficiency{State: Insufficient, Stage: StageExplore}, CandidateSet{}, 0, 0)
	if !strings.Contains(rendered, "Clarification required before mutation or execution") {
		t.Fatalf("state block dropped the early clarification:\n%s", rendered)
	}
	if _, ok := EarlyClarification(shape, ExecutionState{Mutated: true}); ok {
		t.Fatal("clarification stayed early after a mutation was observed")
	}
	if _, ok := EarlyClarification(shape, ExecutionState{Executed: true}); ok {
		t.Fatal("clarification stayed early after an execution was observed")
	}
	projection := CompactionProjection(shape, NewEvidenceState(), "IN_PROGRESS", "", nil)
	if !strings.Contains(strings.Join(projection.Blocks, "\n"), "Clarification required before mutation or execution") {
		t.Fatalf("compaction lost the clarification:\n%s", strings.Join(projection.Blocks, "\n"))
	}
}

// A merely unverifiable target is not a material ambiguity: the request may
// still observe and act, and completion review owns the limitation.
func TestNonMaterialAmbiguityDoesNotAskEarly(t *testing.T) {
	intent := contract.IntentContract{
		Objective: "Fix the bug in the store",
		Kind:      contract.ObjectiveMutation,
		Ambiguous: true,
		Issues:    []string{"the request does not name a verifiable target"},
		Grounding: &contract.IntentGrounding{
			Objective: "Fix the bug in the store",
			Action:    contract.GroundingMutate,
			Ambiguities: []contract.Ambiguity{{
				Kind:     "scope",
				Detail:   "the target path is unstated",
				Material: false,
			}},
		},
	}
	shape := BuildShape(intent, ShapeParams{Authority: "build", Intent: "execute"})
	if !shape.Mutation.Allowed {
		t.Fatal("non-material ambiguity blocked mutation")
	}
	if len(shape.MaterialAmbiguities) != 0 {
		t.Fatalf("material ambiguities = %v, want none", shape.MaterialAmbiguities)
	}
	if clarification, ok := EarlyClarification(shape, ExecutionState{}); ok {
		t.Fatalf("non-material ambiguity asked for clarification: %q", clarification)
	}
	rendered := RenderState(shape, NewEvidenceState(), SummarizeExecution(nil),
		Sufficiency{State: Insufficient, Stage: StageExplore}, CandidateSet{}, 0, 0)
	if strings.Contains(rendered, "Clarification required before mutation or execution") {
		t.Fatalf("non-material ambiguity rendered an early clarification:\n%s", rendered)
	}
}
