package cognition

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
)

// A motion check needs a selector, and the run may already have enumerated the
// animated components. The recorded run received the generic instruction,
// listed twenty candidates, and never built the check; naming one candidate
// removes the guess. A requirement that is satisfied by a page/text check must
// not be narrowed to a selector-specific plan.
func TestNextEvidenceNamesAnEnumeratedCandidateForASelectorCheck(t *testing.T) {
	execution := ExecutionState{Candidates: []agent.TargetCandidate{
		{ID: "target-1", Selector: ".projects__track", Role: "animated row"},
	}}
	for _, key := range []string{"verification:motion", "verification:coverage", "verification:loop", "verification:visual"} {
		got := nextEvidenceFor(execution, key)
		if !strings.Contains(got, ".projects__track") {
			t.Fatalf("%s guidance did not name the enumerated candidate: %q", key, got)
		}
	}
	if got := nextEvidenceFor(execution, "verification:behavioral"); strings.Contains(got, ".projects__track") {
		t.Fatalf("a behavioral requirement was narrowed to a selector check: %q", got)
	}
	if got := nextEvidenceFor(ExecutionState{}, "verification:motion"); strings.Contains(got, "an enumerated candidate is") {
		t.Fatalf("guidance named a candidate the run never enumerated: %q", got)
	}
}
