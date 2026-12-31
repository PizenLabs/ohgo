package cognition

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
)

func TestTemporalEvidenceRoundTripsThroughEvidenceStateAndExecution(t *testing.T) {
	state := NewEvidenceState()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	verification := &agent.VerificationEvidence{
		Command: "browser_live assert", Check: contract.CheckAny,
		Class: agent.VerificationBehavioral, Tier: contract.TierTemporal,
		Temporal: &agent.TemporalEvidence{
			StartedAt: start, EndedAt: start.Add(120 * time.Millisecond),
			TimeoutMS: 500, Polls: 3, Settled: true, From: "missing", To: "true",
		},
	}
	state.ObserveOutcome(agent.ToolOutcome{
		ToolName: "verify", CallID: "c1",
		Result: agent.Result{Text: "verification: PASS", Verifies: true, Verification: verification},
	})
	execution := ExecutionFromEvidence(state)
	requirement := contract.VerificationRequirement{Kind: contract.VerifyAny, Tier: contract.TierTemporal}
	if _, ok := matchingVerification(execution, requirement, 0); !ok {
		t.Fatalf("persisted temporal evidence did not match the temporal requirement: %+v", execution.Verifications)
	}
	// A settled temporal check does not satisfy an adversarial requirement.
	secretRequirement := contract.VerificationRequirement{
		Kind: contract.VerifyAny, Tier: contract.TierAdversarial, Adversarial: contract.AdversarialSecrets,
	}
	if _, ok := matchingVerification(execution, secretRequirement, 0); ok {
		t.Fatal("temporal evidence matched an adversarial secret requirement")
	}

	// The tier evidence survives serialization and Clone does not alias it.
	encoded, err := json.Marshal(state)
	if err != nil {
		t.Fatalf("marshal evidence state: %v", err)
	}
	var decoded EvidenceState
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("unmarshal evidence state: %v", err)
	}
	cloned := state.Clone()
	for i := range cloned.Items {
		if cloned.Items[i].Source.Temporal != nil {
			cloned.Items[i].Source.Temporal.Polls = 99
		}
	}
	for i := range state.Items {
		if state.Items[i].Source.Temporal != nil && state.Items[i].Source.Temporal.Polls != 3 {
			t.Fatalf("Clone aliased temporal evidence: %+v", state.Items[i].Source.Temporal)
		}
	}
	if replayed := ExecutionFromEvidence(&decoded); len(replayed.Verifications) == 0 ||
		replayed.Verifications[0].Temporal == nil || !replayed.Verifications[0].Temporal.Valid() {
		t.Fatalf("temporal evidence was lost through JSON: %+v", replayed.Verifications)
	}
}

func TestUnsatisfiedTierRequirementRequiresTemporalEvidence(t *testing.T) {
	shape := TaskShape{
		Kind: contract.ObjectiveMutation,
		Verification: []contract.VerificationRequirement{{
			Kind: contract.VerifyAny, Tier: contract.TierTemporal,
		}},
	}
	execution := ExecutionState{Mutated: true, LastMutation: 1}
	if _, missing := unsatisfiedTierRequirement(shape, execution); !missing {
		t.Fatal("a mutation with no temporal evidence was reported sufficient")
	}
	start := time.Now().UTC()
	execution.Verifications = []VerificationRecord{{
		Position: 2, Check: contract.CheckAny, Class: agent.VerificationBehavioral,
		Temporal: &agent.TemporalEvidence{
			StartedAt: start, EndedAt: start.Add(50 * time.Millisecond),
			TimeoutMS: 500, Polls: 2, Settled: true,
		},
	}}
	if _, missing := unsatisfiedTierRequirement(shape, execution); missing {
		t.Fatal("bounded temporal verification did not close the temporal tier")
	}
}

func TestSyntheticAdversarialScopeAndTransactionTiers(t *testing.T) {
	scopeShape := TaskShape{
		Kind: contract.ObjectiveMutation,
		Mutation: MutationScope{
			Explicit: true,
			Paths:    []string{"allowed.go"},
		},
		Verification: []contract.VerificationRequirement{{
			Kind: contract.VerifyAny, Tier: contract.TierAdversarial, Adversarial: contract.AdversarialScope,
		}},
	}
	if _, ok := syntheticAdversarialRequirement(scopeShape.Verification[0], scopeShape, ExecutionState{Mutated: true, MutatedPaths: []string{"allowed.go"}}); !ok {
		t.Fatal("in-scope mutation did not satisfy the adversarial scope tier")
	}
	if _, ok := syntheticAdversarialRequirement(scopeShape.Verification[0], scopeShape, ExecutionState{Mutated: true, MutatedPaths: []string{"other.go"}}); ok {
		t.Fatal("out-of-scope mutation satisfied the adversarial scope tier")
	}

	txShape := TaskShape{
		Kind: contract.ObjectiveMutation,
		Verification: []contract.VerificationRequirement{{
			Kind: contract.VerifyAny, Tier: contract.TierAdversarial, Adversarial: contract.AdversarialTransaction,
		}},
	}
	if _, ok := syntheticAdversarialRequirement(txShape.Verification[0], txShape, ExecutionState{UntransactedMutation: true}); ok {
		t.Fatal("an untransacted mutation satisfied the adversarial transaction tier")
	}
	if _, ok := syntheticAdversarialRequirement(txShape.Verification[0], txShape, ExecutionState{}); !ok {
		t.Fatal("a transaction-bound mutation failed the adversarial transaction tier")
	}
}
