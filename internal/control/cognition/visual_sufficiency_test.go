package cognition

import (
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// A behavioral check cannot satisfy an appearance requirement. The frontier
// must keep asking for the visual class instead of letting the strongest
// generic observation close the boundary.
func TestUnsatisfiedObservationRequiresAppearance(t *testing.T) {
	shape := TaskShape{
		Kind: contract.ObjectiveMutation,
		Verification: []contract.VerificationRequirement{{
			Observation: contract.ObserveVisual,
		}},
	}
	behavioral := ExecutionState{
		LastMutation: 0,
		Verifications: []VerificationRecord{{
			Position: 1, Class: agent.VerificationBehavioral,
		}},
	}
	if got, missing := unsatisfiedObservation(shape, behavioral); !missing || got != contract.ObserveVisual {
		t.Fatalf("unsatisfiedObservation = %s/%v, want VISUAL/missing", got, missing)
	}
	visual := ExecutionState{
		LastMutation: 0,
		Verifications: []VerificationRecord{{
			Position: 1, Class: agent.VerificationVisual,
		}},
	}
	if got, missing := unsatisfiedObservation(shape, visual); missing {
		t.Fatalf("unsatisfiedObservation = %s/%v, want satisfied", got, missing)
	}
}

// Appearance and motion are independent: a motion check does not satisfy the
// appearance requirement, and a later appearance check does not erase the
// motion requirement.
func TestUnsatisfiedObservationKeepsIndependentModalities(t *testing.T) {
	shape := TaskShape{
		Kind: contract.ObjectiveMutation,
		Verification: []contract.VerificationRequirement{
			{Observation: contract.ObserveMotion},
			{Observation: contract.ObserveVisual},
		},
	}
	motionOnly := ExecutionState{
		LastMutation: 0,
		Verifications: []VerificationRecord{{
			Position: 1, Class: agent.VerificationMotion,
		}},
	}
	if got, missing := unsatisfiedObservation(shape, motionOnly); !missing || got != contract.ObserveVisual {
		t.Fatalf("motion-only = %s/%v, want VISUAL/missing", got, missing)
	}
	both := ExecutionState{
		LastMutation: 0,
		Verifications: []VerificationRecord{
			{Position: 1, Class: agent.VerificationMotion},
			{Position: 2, Class: agent.VerificationVisual},
		},
	}
	if got, missing := unsatisfiedObservation(shape, both); missing {
		t.Fatalf("both = %s/%v, want satisfied", got, missing)
	}
}
