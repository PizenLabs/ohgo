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

// A dispatched browser act only proves input was sent. The same objective must
// stay unverified until an assertion observes the resulting state, then close
// on that interaction proof. This is the search-clear loop in miniature: the
// runtime neither accepts the act as verification nor demands another survey
// after the real assert has passed.
func TestDispatchedActAloneDoesNotCompleteInteractionObjective(t *testing.T) {
	intent := interactionIntent()
	// The recorded search task named no path target; the contract's success
	// condition is the interaction itself.
	intent.Targets = nil
	intent.BehavioralObjective = true
	act := Turn{Results: []ToolOutcome{{
		ToolName: "browser_live",
		Result: Result{
			Text: "act click on #search-clear dispatched (before text=\"old\"; after text=\"old\"). Dispatch is not proof the transition happened: assert the expected state.",
			Details: map[string]any{
				"operation": "act", "action": "click", "selector": "#search-clear", "dispatched": true,
			},
		},
	}}}
	answer := answerTurn("Search filters the posts live and clear restores them.")
	before := EvaluateTaskCompletion(CompletionInput{
		Turns:    []Turn{mutationTurn(), act, answer},
		Contract: intent,
	})
	if before.Complete() {
		t.Fatalf("a dispatched act alone completed an interaction objective: %+v", before)
	}
	after := EvaluateTaskCompletion(CompletionInput{
		Turns:    []Turn{mutationTurn(), act, proofTurn("interaction"), answer},
		Contract: intent,
	})
	if !after.Complete() {
		t.Fatalf("a passing interaction assertion did not close the same objective: %+v", after)
	}
}

// A declared scripted interaction assertion (Playwright/Node/shell exiting
// non-zero on failure) is labeled by Kind "script" and satisfies the same
// interaction requirement as the browser tool's own post-act assertion.
// A script target without the interaction modality still does not qualify.
func TestScriptedInteractionProofSatisfiesInteractionRequirement(t *testing.T) {
	intent := interactionIntent()
	scriptTarget := func(modality string) Turn {
		return Turn{Results: []ToolOutcome{{
			ToolName: "verify",
			Result: Result{
				Text:     "verification: PASS",
				Executes: true,
				Finished: true,
				Verifies: true,
				Verification: &VerificationEvidence{
					Command: "node verify.mjs",
					Check:   contract.CheckAny,
					Class:   VerificationBehavioral,
					Target:  TargetIdentity{Kind: "script", Primary: "/", Modality: modality},
				},
			},
		}}}
	}
	interaction := scanCompletionEvidence([]Turn{mutationTurn(), scriptTarget("interaction")}, true, true)
	if got := AssessBehavior(intent, nil, interaction, nil); !got.Satisfied {
		t.Fatalf("scripted interaction proof did not satisfy the interaction requirement: %+v", got)
	}
	plain := scanCompletionEvidence([]Turn{mutationTurn(), scriptTarget("state")}, true, true)
	if got := AssessBehavior(intent, nil, plain, nil); got.Satisfied {
		t.Fatalf("script proof without the interaction modality satisfied interaction: %+v", got)
	}
}
