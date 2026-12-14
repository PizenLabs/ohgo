package agent

import (
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

func interactionIntent() contract.IntentContract {
	return contract.IntentContract{
		Kind:      contract.ObjectiveMutation,
		Objective: "redesign the site and verify that the controls behave correctly",
		Targets:   []contract.Target{{Kind: contract.TargetPath, Value: "index.html"}},
		MutationScope: contract.MutationScope{
			Kind: contract.MutationScopeWorkspace,
		},
		Verification: []contract.VerificationRequirement{{
			Kind:        contract.VerifyAny,
			Observation: contract.ObserveInteraction,
		}},
	}
}

func proofTurn(modality string) Turn {
	return Turn{Results: []ToolOutcome{{
		ToolName: "verify",
		Result: Result{
			Text:     "verification: PASS",
			Executes: true,
			Finished: true,
			Verifies: true,
			Verification: &VerificationEvidence{
				Command: "browser_live assert",
				Check:   contract.CheckAny,
				Class:   VerificationBehavioral,
				Target:  TargetIdentity{Kind: "browser", Primary: "#nav-toggle", Modality: modality},
			},
		},
	}}}
}

// Geometry and appearance checks prove what the page looks like, never that a
// control performed its transition. A contract that requires interaction must
// not accept them, or a redesign completes while the menu was never clicked.
func TestInteractionRequirementRejectsRenderingOnlyProof(t *testing.T) {
	intent := interactionIntent()
	rendering := scanCompletionEvidence([]Turn{mutationTurn(), proofTurn("geometry")}, true, true)
	if got := AssessBehavior(intent, nil, rendering, nil); got.Satisfied {
		t.Fatalf("geometry-only proof satisfied an interaction requirement: %+v", got)
	}
	interaction := scanCompletionEvidence([]Turn{mutationTurn(), proofTurn("interaction")}, true, true)
	if got := AssessBehavior(intent, nil, interaction, nil); !got.Satisfied {
		t.Fatalf("a real state transition did not satisfy the interaction requirement: %+v", got)
	}
}
