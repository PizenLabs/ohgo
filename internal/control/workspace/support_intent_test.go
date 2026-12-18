package workspace

import "testing"

// "Support <feature>" is a mutation request, not an informational question.
// Because it names no target or behavioural check, the contract must record
// that acceptance gap explicitly instead of silently classifying the work as
// READ or letting a completed change self-certify an invented scope.
func TestSupportFeatureRequestIsMutationWithExplicitAcceptanceGap(t *testing.T) {
	const request = "support search function"
	if got := Classify(request); got != IntentExecute {
		t.Fatalf("Classify(%q) = %s, want execute", request, got)
	}
	if !RequestsMutation(request) {
		t.Fatalf("RequestsMutation(%q) = false, want true", request)
	}
	intent := BuildIntentContract(request)
	if intent.Kind != ObjectiveMutation {
		t.Fatalf("contract kind = %s, want mutation", intent.Kind)
	}
	if !intent.Ambiguous || len(intent.Issues) == 0 {
		t.Fatalf("contract = %+v, want ambiguous with the missing acceptance issue", intent)
	}
}
