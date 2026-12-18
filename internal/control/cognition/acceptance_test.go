package cognition

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
)

func interactionMutationShape() TaskShape {
	shape := BuildShape(contract.IntentContract{
		Kind:      contract.ObjectiveMutation,
		Objective: "support search on the site",
		Verification: []contract.VerificationRequirement{{
			Kind:        contract.VerifyAny,
			Observation: contract.ObserveInteraction,
		}},
	}, ShapeParams{Authority: "build"})
	// This fixture isolates the post-change acceptance proof from the
	// pre-action repository survey performed by the full run.
	shape.RepositoryScope = false
	shape.RequiredKnowledge = nil
	return shape
}

func criterionByKey(criteria []ProofCriterion, key string) (ProofCriterion, bool) {
	for _, criterion := range criteria {
		if criterion.Key == key {
			return criterion, true
		}
	}
	return ProofCriterion{}, false
}

// Existing evidence must map to the acceptance criterion it satisfies and the
// remaining proof must name the exact missing observation. A dispatched
// browser interaction is not verification: only the assertion after it closes
// the interaction criterion, and a wrong-modality check must not close it.
func TestAcceptanceLedgerMapsInteractionEvidenceToTheRemainingAssertion(t *testing.T) {
	shape := interactionMutationShape()
	evidence := NewEvidenceState()
	execution := ExecutionState{
		LastMutation:     -1,
		FirstMutation:    -1,
		LastVerification: -1,
		LastExecution:    -1,
	}

	ledger := AcceptanceLedger(shape, execution, evidence)
	interaction, ok := criterionByKey(ledger, "verification:interaction")
	if !ok {
		t.Fatalf("ledger has no interaction criterion: %+v", ledger)
	}
	if interaction.Status != ProofPending || !strings.Contains(interaction.Next, "browser_live") {
		t.Fatalf("interaction criterion before any evidence = %+v, want pending browser proof", interaction)
	}

	execution.Mutated = true
	execution.LastMutation = 2
	execution.MutatedPaths = []string{"index.html", "js/search.js"}
	evidence.Items = append(evidence.Items, EvidenceItem{
		ID:     "browser:act:click:#search-clear",
		Status: StatusKnown,
		Seq:    3,
	})
	ledger = AcceptanceLedger(shape, execution, evidence)
	change, ok := criterionByKey(ledger, "mutation_observed")
	if !ok || change.Status != ProofSatisfied || !strings.Contains(change.Evidence, "js/search.js") {
		t.Fatalf("mutation criterion = %+v, want satisfied with changed paths", change)
	}
	interaction, _ = criterionByKey(ledger, "verification:interaction")
	if interaction.Status != ProofPending ||
		!strings.Contains(interaction.Next, "browser_live assert") ||
		!strings.Contains(interaction.Next, "#search-clear") {
		t.Fatalf("pending interaction criterion = %+v, want the exact assert now", interaction)
	}

	// A geometry observation on the same selector does not prove a control
	// transitioned state; the interaction criterion must stay pending.
	execution.Verifications = []VerificationRecord{{
		Position: 4,
		Check:    contract.CheckAny,
		Class:    agent.VerificationVisual,
		Target: agent.TargetIdentity{
			Kind: "browser", Primary: "#search-input", Modality: "geometry",
		},
	}}
	ledger = AcceptanceLedger(shape, execution, evidence)
	interaction, _ = criterionByKey(ledger, "verification:interaction")
	if interaction.Status != ProofPending {
		t.Fatalf("geometry proof satisfied the interaction criterion: %+v", interaction)
	}

	// The interaction assertion after the dispatched click is the proof that
	// closes the criterion.
	execution.Verifications = append(execution.Verifications, VerificationRecord{
		Position: 5,
		Check:    contract.CheckAny,
		Class:    agent.VerificationBehavioral,
		Target: agent.TargetIdentity{
			Kind: "browser", Primary: "#search-input", Modality: "interaction",
		},
	})
	ledger = AcceptanceLedger(shape, execution, evidence)
	interaction, _ = criterionByKey(ledger, "verification:interaction")
	if interaction.Status != ProofSatisfied ||
		!strings.Contains(interaction.Evidence, "#search-input") ||
		!strings.Contains(interaction.Evidence, "interaction") {
		t.Fatalf("interaction criterion after passing assert = %+v, want satisfied with target evidence", interaction)
	}
}

// A passing behavioral check must not resolve an ambiguous acceptance
// contract: the request never named what completion means, so the runtime
// asks the human instead of inventing a scope and self-certifying it.
func TestAcceptanceLedgerKeepsAmbiguousContractPendingAfterEvidence(t *testing.T) {
	shape := BuildShape(workspace.BuildIntentContract("support search function"), ShapeParams{Authority: "build"})
	if shape.Kind != contract.ObjectiveMutation || !shape.ContractAmbiguous {
		t.Fatalf("shape = kind %s ambiguous %v, want an ambiguous mutation request", shape.Kind, shape.ContractAmbiguous)
	}
	execution := ExecutionState{
		Mutated:          true,
		LastMutation:     2,
		FirstMutation:    2,
		LastVerification: 3,
		LastExecution:    3,
		Verifications: []VerificationRecord{{
			Position: 3,
			Check:    contract.CheckAny,
			Class:    agent.VerificationBehavioral,
			Target:   agent.TargetIdentity{Kind: "browser", Primary: "#search-input", Modality: "interaction"},
		}},
	}
	ledger := AcceptanceLedger(shape, execution, NewEvidenceState())
	criterion, ok := criterionByKey(ledger, "acceptance_contract")
	if !ok {
		t.Fatalf("ambiguous contract missing its acceptance criterion: %+v", ledger)
	}
	if criterion.Status != ProofPending || !strings.Contains(criterion.Next, "ask the user") {
		t.Fatalf("ambiguous acceptance criterion = %+v, want pending human clarification", criterion)
	}
}

// The runtime state must show the acceptance ledger and the exact assertion a
// pending browser interaction still owes, so the next turn finishes the proof
// instead of narrating another survey.
func TestRuntimeStateNamesThePendingBrowserAssertion(t *testing.T) {
	shape := interactionMutationShape()
	evidence := NewEvidenceState()
	evidence.Items = append(evidence.Items, EvidenceItem{
		ID:     "browser:act:click:#search-clear",
		Status: StatusKnown,
		Seq:    3,
	})
	execution := ExecutionState{
		Mutated:          true,
		LastMutation:     2,
		FirstMutation:    2,
		LastVerification: -1,
		LastExecution:    -1,
	}
	suff := EvaluateSufficiency(shape, evidence, execution, false)
	if !strings.Contains(strings.Join(suff.Next, " "), "browser_live assert") {
		t.Fatalf("sufficiency next = %v, want the pending browser assertion", suff.Next)
	}
	text := RenderState(shape, evidence, execution, suff, CandidateSet{}, 0, 0)
	for _, want := range []string{
		"Acceptance criteria (proof ledger):",
		"- [x] a repository change matching the request is observed",
		"- [ ] a passing interaction observation follows the last change",
		"browser_live assert on the state changed by click #search-clear",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("state block missing %q:\n%s", want, text)
		}
	}
}
