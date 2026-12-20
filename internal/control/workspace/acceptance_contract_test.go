package workspace

import (
	"testing"
)

// A concrete link addition is well-defined without a file target or an
// explicit behavioural check: the acceptance contract is that the changed
// source includes the exact link, followed by a successful check. Treating it
// as ambiguous forced the model to ask the user to invent an acceptance scope.
func TestLinkAdditionInfersMinimalAcceptanceContract(t *testing.T) {
	const request = "add discord with link: https://discord.gg/7T9tG2RF9"
	intent := BuildIntentContract(request)
	if intent.Kind != ObjectiveMutation {
		t.Fatalf("kind = %s, want mutation", intent.Kind)
	}
	if intent.Ambiguous {
		t.Fatalf("contract = %+v, want an inferred acceptance contract instead of ambiguity", intent)
	}
	if !intent.BehavioralObjective {
		t.Fatal("an inferred acceptance contract must carry the objective's oracle")
	}
	if len(intent.Targets) != 0 {
		t.Fatalf("targets = %+v, want no invented file target", intent.Targets)
	}
	if len(intent.Acceptance) != 1 {
		t.Fatalf("acceptance = %+v, want one inferred link requirement", intent.Acceptance)
	}
	want := AcceptanceRequirement{
		Kind:  AcceptanceContains,
		Value: "https://discord.gg/7T9tG2RF9",
		Label: "discord",
	}
	if intent.Acceptance[0] != want {
		t.Fatalf("acceptance[0] = %+v, want %+v", intent.Acceptance[0], want)
	}
	if len(intent.Verification) == 0 {
		t.Fatal("the inferred contract dropped the post-change verification requirement")
	}
}

// Sentence punctuation is part of the request's prose, not the link value. A
// trailing period must not become part of the literal completion searches for.
func TestInferredLinkValueExcludesSentencePunctuation(t *testing.T) {
	intent := BuildIntentContract("Add the Discord link at https://discord.gg/7T9tG2RF9.")
	if intent.Ambiguous || len(intent.Acceptance) != 1 {
		t.Fatalf("contract = %+v, want one inferred link requirement", intent)
	}
	if got := intent.Acceptance[0].Value; got != "https://discord.gg/7T9tG2RF9" {
		t.Fatalf("link value = %q, want the URL without the sentence period", got)
	}
	if got := intent.Acceptance[0].Label; got != "discord" {
		t.Fatalf("link label = %q, want discord", got)
	}
}

// Two concrete links do not name one accepted artifact: which link is the
// result is ambiguous, so the contract stays open for clarification instead of
// inferring a requirement the request did not choose.
func TestCompetingLinkValuesKeepClarificationBoundary(t *testing.T) {
	intent := BuildIntentContract("add social links: https://a.example/one and https://b.example/two")
	if !intent.Ambiguous {
		t.Fatalf("contract = %+v, want ambiguity for two distinct links", intent)
	}
	if len(intent.Acceptance) != 0 {
		t.Fatalf("acceptance = %+v, want no inferred requirement from competing links", intent.Acceptance)
	}
}

// Competing locations the request itself names are a real clarification
// boundary, not a default contract: the user must choose where the link goes.
func TestCompetingLinkLocationsKeepClarificationBoundary(t *testing.T) {
	const request = "add discord link https://discord.gg/7T9tG2RF9 either in the footer area or in the header area"
	if _, _, ok := splitAlternatives(request); !ok {
		t.Fatal("fixture must exercise named alternatives")
	}
	intent := BuildIntentContract(request)
	if !intent.Ambiguous {
		t.Fatalf("contract = %+v, want ambiguity for competing locations", intent)
	}
	if len(intent.Acceptance) != 0 {
		t.Fatalf("acceptance = %+v, want no inferred contract while locations compete", intent.Acceptance)
	}
}

// A request with no concrete artifact keeps the explicit acceptance gap. The
// inference must not turn a vague feature request into a self-certifying
// contract.
func TestVagueFeatureRequestStillRequiresClarification(t *testing.T) {
	intent := BuildIntentContract("support search function")
	if !intent.Ambiguous || len(intent.Acceptance) != 0 {
		t.Fatalf("contract = %+v, want the existing clarification boundary", intent)
	}
}

// A URL that is only a source reference (no link/URL artifact the user wants
// to add) must not become an acceptance contract; over-inference would guess
// that the referenced page is the result.
func TestURLObservationReferenceDoesNotInferAcceptance(t *testing.T) {
	intent := BuildIntentContract("fix the bug mentioned at https://example.com/issue/12")
	if !intent.Ambiguous || len(intent.Acceptance) != 0 {
		t.Fatalf("contract = %+v, want ambiguity when the URL is only a reference", intent)
	}
}
