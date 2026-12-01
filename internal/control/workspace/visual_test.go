package workspace

import (
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

func hasVisualRequirement(intent contract.IntentContract) bool {
	for _, requirement := range intent.Verification {
		if requirement.Observation == contract.ObserveVisual {
			return true
		}
	}
	return false
}

// A visual appearance request is advice about the proof, not a hard gate. The
// contract keeps the normal verification requirement; the completion evaluator
// records that appearance was not observed instead of refusing a valid change.
func TestVisualAppearanceDoesNotBecomeARequiredObservation(t *testing.T) {
	for _, objective := range []string{
		"Make the project cards have a subtle, soft-edged appearance near the borders.",
		"I would like the project display areas on both sides to have a subtle, soft-edged appearance near the borders.",
	} {
		intent := BuildIntentContract(objective)
		if intent.Kind != contract.ObjectiveMutation {
			t.Fatalf("kind = %s, want mutation for %q", intent.Kind, objective)
		}
		if !intent.BehavioralObjective || intent.Ambiguous {
			t.Fatalf("contract = ambiguous:%v behavioral:%v, want a targetless visual oracle", intent.Ambiguous, intent.BehavioralObjective)
		}
		if hasVisualRequirement(intent) {
			t.Fatalf("verification = %+v, want no required visual observation", intent.Verification)
		}
		if !contract.VisualAppearanceObjective(intent.Objective) {
			t.Fatalf("the visual objective %q was not recognized", objective)
		}
	}
}

// Explicit visual verification is a different request: the user asked for the
// appearance itself to be checked, so a behavior-only check cannot complete it.
func TestExplicitVisualVerificationBecomesARequiredObservation(t *testing.T) {
	intent := BuildIntentContract("Make the edge soft, then verify the appearance visually.")
	if !hasVisualRequirement(intent) {
		t.Fatalf("verification = %+v, want a required visual observation", intent.Verification)
	}
}

// A checkpoint written before the visual class existed is reconciled from its
// persisted objective. The repair can only add the obligation the user stated.
func TestReconcileObservationAddsAnExplicitVisualRequirement(t *testing.T) {
	intent := IntentContract{
		Objective: "Make the edge soft, then verify the appearance visually.",
		Kind:      contract.ObjectiveMutation,
	}
	reconciled, changed := ReconcileObservation(intent)
	if !changed || !hasVisualRequirement(reconciled) {
		t.Fatalf("reconciled = %+v changed=%v, want a visual requirement", reconciled.Verification, changed)
	}
}

// A checkpoint written before visual objectives existed records the targetless
// mutation as ambiguous. The persisted objective names the visual oracle, so
// the repair clears that stale ambiguity without widening anything.
func TestReconcileObservationRepairsAnAmbiguousVisualContract(t *testing.T) {
	const issue = "the request does not name a verifiable target or behavioural check"
	intent := IntentContract{
		Objective: "Make the project cards have a subtle, soft-edged appearance near the borders.",
		Kind:      contract.ObjectiveMutation,
		Ambiguous: true,
		Issues:    []string{issue},
	}
	reconciled, changed := ReconcileObservation(intent)
	if !changed {
		t.Fatal("the visual contract was not repaired")
	}
	if reconciled.Ambiguous || !reconciled.BehavioralObjective {
		t.Fatalf("reconciled = ambiguous:%v behavioral:%v, want a visual oracle", reconciled.Ambiguous, reconciled.BehavioralObjective)
	}
	for _, remaining := range reconciled.Issues {
		if remaining == issue {
			t.Fatal("the stale ambiguity issue survived reconciliation")
		}
	}
}

// Reconciling a pre-visual checkpoint must produce the same contract a fresh
// build does. Otherwise a resumed task would be refused as a conflicting
// objective before the repair could be applied.
func TestReconciledVisualContractMatchesAFreshBuild(t *testing.T) {
	cases := []string{
		"Make the project cards have a subtle, soft-edged appearance near the borders.",
		"Make the edge soft, then verify the appearance visually.",
		"Fix the carousel so it loops continuously, then verify the appearance visually.",
	}
	for _, objective := range cases {
		fresh := BuildIntentContract(objective)
		stale := fresh
		stale.BehavioralObjective = false
		stale.Ambiguous = true
		stale.Verification = append([]contract.VerificationRequirement(nil), fresh.Verification...)
		for index := range stale.Verification {
			if stale.Verification[index].Observation == contract.ObserveVisual {
				stale.Verification[index].Observation = ""
			}
		}
		repaired, _ := ReconcileObservation(stale)
		if !contractsEqual(repaired, fresh) {
			t.Fatalf("reconciled %q = %+v, want %+v", objective, repaired, fresh)
		}
	}
}

// contractsEqual compares the fields reconciliation is allowed to touch.
func contractsEqual(a, b IntentContract) bool {
	return a.Kind == b.Kind &&
		a.BehavioralObjective == b.BehavioralObjective &&
		a.Ambiguous == b.Ambiguous &&
		len(a.Verification) == len(b.Verification) &&
		func() bool {
			for index := range a.Verification {
				if a.Verification[index] != b.Verification[index] {
					return false
				}
			}
			return true
		}()
}

// A motion request is not an appearance request just because it is visual in
// the colloquial sense. The observation classes stay separate.
func TestMotionRequestDoesNotAcquireAVisualRequirement(t *testing.T) {
	intent := BuildIntentContract("Fix the carousel so it loops continuously.")
	if hasVisualRequirement(intent) {
		t.Fatalf("verification = %+v, want no visual observation", intent.Verification)
	}
	if contract.VisualAppearanceObjective(intent.Objective) {
		t.Fatal("a loop request was classified as an appearance request")
	}
}
