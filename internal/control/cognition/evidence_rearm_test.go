package cognition

import (
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
)

// An explicit resume must re-arm the evidence surface: stale requirements,
// terminal conclusion records, environment blockers, and failure refusals are
// control state from the previous run, while repository observations remain.
func TestRearmAfterResumeClearsControlBoundaryAndKeepsObservations(t *testing.T) {
	state := NewEvidenceState()
	state.Requirements = []Requirement{{Key: "verification:behavioral"}}
	state.EnvironmentBlocker = &EnvironmentBlocker{Check: "go test ./..."}
	state.VerificationGap = "no supported check"
	state.Items = []EvidenceItem{
		{ID: "conclusion:terminal", Status: StatusKnown, Retention: RetentionDiagnostic, Summary: "UNRESOLVED"},
		{ID: "file:README.md", Status: StatusKnown, Retention: RetentionStructural, Summary: "read README.md"},
	}
	state.Failures = []FailureRecord{{
		Signature: "edit\x00path:README.md",
		Tool:      "edit",
		Class:     agent.ToolFailureInvocationRejected,
		Failures:  1,
		Refusals:  2,
		Summary:   "old_string not found",
	}}

	state.RearmAfterResume()

	if len(state.Requirements) != 0 {
		t.Fatalf("requirements survived resume: %+v", state.Requirements)
	}
	if state.EnvironmentBlocker != nil || state.VerificationGap != "" {
		t.Fatalf("transient boundary state survived resume: blocker=%+v gap=%q", state.EnvironmentBlocker, state.VerificationGap)
	}
	if state.FailureState().Blocking != nil || len(state.FailureState().Refusals) != 0 {
		t.Fatalf("failure refusals survived resume: %+v", state.FailureState())
	}
	if _, ok := state.Find("conclusion:terminal"); ok {
		t.Fatal("stale terminal conclusion survived resume")
	}
	if _, ok := state.Find("file:README.md"); !ok {
		t.Fatal("repository observation was dropped on resume")
	}
}
