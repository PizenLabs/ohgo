package agent

import (
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

func TestTemporalEvidenceRequiresBoundedSettledWindow(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	valid := &TemporalEvidence{
		StartedAt: start, EndedAt: start.Add(120 * time.Millisecond),
		TimeoutMS: 500, Polls: 3, Settled: true,
	}
	if !valid.Valid() {
		t.Fatal("bounded settled temporal evidence was rejected")
	}
	cases := map[string]TemporalEvidence{
		"no window":   {},
		"no timeout":  {StartedAt: start, EndedAt: start.Add(time.Millisecond), Polls: 1, Settled: true},
		"no polls":    {StartedAt: start, EndedAt: start.Add(time.Millisecond), TimeoutMS: 500, Settled: true},
		"unsettled":   {StartedAt: start, EndedAt: start.Add(time.Millisecond), TimeoutMS: 500, Polls: 1},
		"over budget": {StartedAt: start, EndedAt: start.Add(600 * time.Millisecond), TimeoutMS: 500, Polls: 1, Settled: true},
		"reversed":    {StartedAt: start.Add(time.Second), EndedAt: start, TimeoutMS: 500, Polls: 1, Settled: true},
	}
	for name, evidence := range cases {
		if evidence.Valid() {
			t.Errorf("%s: invalid temporal evidence was accepted: %+v", name, evidence)
		}
	}
}

func TestTierSatisfactionUsesEvidenceFieldsNotLabels(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	temporal := &TemporalEvidence{StartedAt: start, EndedAt: start.Add(20 * time.Millisecond), TimeoutMS: 500, Polls: 2, Settled: true}
	negative := &AdversarialEvidence{Kind: contract.AdversarialSecrets, Passed: true}

	// Invariant accepts ordinary evidence and also a valid settled/negative
	// check, because both are stable facts once complete.
	if !(&VerificationEvidence{}).SatisfiesTier(contract.TierInvariant, "") {
		t.Error("ordinary verification did not satisfy the invariant tier")
	}
	if (&VerificationEvidence{Tier: contract.TierInvariant}).SatisfiesTier(contract.TierTemporal, "") {
		t.Error("a tier label without bounded evidence satisfied the temporal tier")
	}
	if !(&VerificationEvidence{Temporal: temporal}).SatisfiesTier(contract.TierTemporal, "") {
		t.Error("bounded temporal evidence did not satisfy the temporal tier")
	}
	if (&VerificationEvidence{Temporal: &TemporalEvidence{}}).SatisfiesTier(contract.TierInvariant, "") {
		t.Error("an invalid temporal claim satisfied the invariant tier")
	}
	if !(&VerificationEvidence{Adversarial: negative}).SatisfiesTier(contract.TierAdversarial, contract.AdversarialSecrets) {
		t.Error("passed secret negative evidence did not satisfy the adversarial secret tier")
	}
	if (&VerificationEvidence{Adversarial: negative}).SatisfiesTier(contract.TierAdversarial, contract.AdversarialScope) {
		t.Error("a secret negative check satisfied a different adversarial kind")
	}
	if (&VerificationEvidence{Adversarial: &AdversarialEvidence{Kind: contract.AdversarialSecrets}}).SatisfiesTier(contract.TierAdversarial, contract.AdversarialSecrets) {
		t.Error("an unpassed adversarial check satisfied the tier")
	}
}

func tierVerificationTurn(verification *VerificationEvidence) Turn {
	return Turn{Results: []ToolOutcome{{
		ToolName: "verify",
		Result: Result{
			Text: "verification: PASS", Executes: true, Finished: true, Verifies: true,
			Verification: verification,
		},
	}}}
}

func tierMutationIntent(verification ...contract.VerificationRequirement) contract.IntentContract {
	return contract.IntentContract{
		Kind:      contract.ObjectiveMutation,
		Objective: "update the feature",
		MutationScope: contract.MutationScope{
			Kind: contract.MutationScopeWorkspace,
		},
		Verification: verification,
	}
}

func TestTemporalRequirementRejectsADiscreteAssertion(t *testing.T) {
	intent := tierMutationIntent(contract.VerificationRequirement{Kind: contract.VerifyAny, Tier: contract.TierTemporal})
	discrete := scanCompletionEvidence([]Turn{
		mutationTurn(),
		tierVerificationTurn(&VerificationEvidence{Class: VerificationBehavioral}),
	}, true, true)
	if got := AssessBehavior(intent, nil, discrete, nil); got.Satisfied {
		t.Fatalf("a discrete assertion satisfied a temporal requirement: %+v", got)
	}

	start := time.Now().UTC()
	temporal := scanCompletionEvidence([]Turn{
		mutationTurn(),
		tierVerificationTurn(&VerificationEvidence{
			Class: VerificationBehavioral,
			Temporal: &TemporalEvidence{
				StartedAt: start, EndedAt: start.Add(120 * time.Millisecond),
				TimeoutMS: 500, Polls: 3, Settled: true,
			},
		}),
	}, true, true)
	if got := AssessBehavior(intent, nil, temporal, nil); !got.Satisfied {
		t.Fatalf("bounded temporal evidence did not satisfy the temporal requirement: %+v", got)
	}
}

func TestAdversarialRequirementRequiresNegativeEvidence(t *testing.T) {
	intent := tierMutationIntent(contract.VerificationRequirement{
		Kind: contract.VerifyAny, Tier: contract.TierAdversarial, Adversarial: contract.AdversarialSecrets,
	})
	positive := scanCompletionEvidence([]Turn{
		mutationTurn(),
		tierVerificationTurn(&VerificationEvidence{Class: VerificationBehavioral}),
	}, true, true)
	if got := AssessBehavior(intent, nil, positive, nil); got.Satisfied {
		t.Fatalf("a positive check satisfied an adversarial secret requirement: %+v", got)
	}
	negative := scanCompletionEvidence([]Turn{
		mutationTurn(),
		tierVerificationTurn(&VerificationEvidence{
			Class: VerificationBehavioral,
			Adversarial: &AdversarialEvidence{
				Kind: contract.AdversarialSecrets, Passed: true, Detail: "text_not_contains SECRET",
			},
		}),
	}, true, true)
	if got := AssessBehavior(intent, nil, negative, nil); !got.Satisfied {
		t.Fatalf("passed adversarial evidence did not satisfy the secret requirement: %+v", got)
	}
}

func TestScopeCreepAdversarialTierUsesObservedMutationPaths(t *testing.T) {
	intent := contract.IntentContract{
		Kind:      contract.ObjectiveMutation,
		Objective: "change only allowed.go",
		MutationScope: contract.MutationScope{
			Kind:  contract.MutationScopePaths,
			Files: []string{"allowed.go"},
		},
		Verification: []contract.VerificationRequirement{
			{Kind: contract.VerifyAny},
			{Kind: contract.VerifyAny, Tier: contract.TierAdversarial, Adversarial: contract.AdversarialScope},
		},
	}
	inScopeOutcome := Turn{Results: []ToolOutcome{toolOutcome("edit", Result{
		Text: "edited allowed.go", Mutates: true, AffectedPaths: []string{"allowed.go"},
	})}}
	inScope := scanCompletionEvidence([]Turn{
		inScopeOutcome,
		tierVerificationTurn(&VerificationEvidence{Class: VerificationTest, Check: contract.CheckTest}),
	}, true, true)
	if got := AssessBehavior(intent, nil, inScope, nil); !got.Satisfied {
		t.Fatalf("in-scope change failed adversarial scope requirement: %+v", got)
	}
	outOfScopeOutcome := Turn{Results: []ToolOutcome{toolOutcome("edit", Result{
		Text: "edited other.go", Mutates: true, AffectedPaths: []string{"other.go"},
	})}}
	outOfScope := scanCompletionEvidence([]Turn{
		outOfScopeOutcome,
		tierVerificationTurn(&VerificationEvidence{Class: VerificationTest, Check: contract.CheckTest}),
	}, true, true)
	if got := AssessBehavior(intent, nil, outOfScope, nil); got.Satisfied {
		t.Fatalf("out-of-scope change satisfied adversarial scope requirement: %+v", got)
	}
}

func TestTransactionAdversarialTierSeparatesHostAndTransactionMutations(t *testing.T) {
	intent := tierMutationIntent(
		contract.VerificationRequirement{Kind: contract.VerifyAny},
		contract.VerificationRequirement{
			Kind: contract.VerifyAny, Tier: contract.TierAdversarial, Adversarial: contract.AdversarialTransaction,
		},
	)
	host := scanCompletionEvidence([]Turn{
		mutationTurn(),
		tierVerificationTurn(&VerificationEvidence{Class: VerificationTest, Check: contract.CheckTest}),
	}, true, true)
	if got := AssessBehavior(intent, nil, host, nil); got.Satisfied {
		t.Fatalf("host mutation outside a transaction satisfied the transaction tier: %+v", got)
	}
	txCommit := Turn{Results: []ToolOutcome{toolOutcome("bash", Result{
		Text: "committed", Mutates: true, AffectedPaths: []string{"index.html"},
		TransactionID: "tx-1", TransactionOutcome: TransactionApplied,
	})}}
	transacted := scanCompletionEvidence([]Turn{
		txCommit,
		tierVerificationTurn(&VerificationEvidence{Class: VerificationTest, Check: contract.CheckTest}),
	}, true, true)
	if got := AssessBehavior(intent, nil, transacted, nil); !got.Satisfied {
		t.Fatalf("transaction-bound mutation failed adversarial transaction tier: %+v", got)
	}
}
