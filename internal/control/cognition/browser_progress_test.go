package cognition

import (
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
)

func browserTurn(id, operation, url, text string) agent.Turn {
	return agent.Turn{Results: []agent.ToolOutcome{{
		CallID:   id,
		ToolName: "browser_live",
		Args:     map[string]any{"operation": operation, "url": url},
		Result: agent.Result{
			Text: text,
			Details: map[string]any{
				"operation": operation,
				"url":       url,
			},
		},
	}}}
}

// A rendered-page observation is evidence the projector can use. Treating it
// as an unknown diagnostic made a run that opened and observed a real page
// accumulate zero novelty and get parked as stalled before it could interact.
func TestBrowserObservationIsNovelEvidence(t *testing.T) {
	state := NewEvidenceState()
	shape := TaskShape{}
	first := browserTurn("b1", "open", "http://127.0.0.1:8734/", "title: Portfolio")
	if observed, novel := state.ObserveTurns(shape, []agent.Turn{first}); observed != 1 || novel != 1 {
		t.Fatalf("first browser observation = observed:%d novel:%d, want 1/1", observed, novel)
	}
	// Re-observing the same page is a fact but not a new one.
	same := browserTurn("b2", "open", "http://127.0.0.1:8734/", "title: Portfolio")
	if observed, novel := state.ObserveTurns(shape, []agent.Turn{first, same}); observed != 1 || novel != 0 {
		t.Fatalf("repeated browser observation = observed:%d novel:%d, want 1/0", observed, novel)
	}
	// A post-interaction state differs, so it is new evidence.
	changed := browserTurn("b3", "open", "http://127.0.0.1:8734/", "title: Portfolio\nmenu: open")
	if observed, novel := state.ObserveTurns(shape, []agent.Turn{first, same, changed}); observed != 1 || novel != 1 {
		t.Fatalf("changed browser observation = observed:%d novel:%d, want 1/1", observed, novel)
	}
}

// A dispatched interaction is progress; an identical repeated assertion
// failure is the one browser outcome that cannot change the next decision.
func TestBrowserInteractionProgressClassifiesOutcomes(t *testing.T) {
	act := agent.ToolOutcome{ToolName: "browser_live", Result: agent.Result{
		Text:    "act click on #nav-toggle dispatched",
		Details: map[string]any{"operation": "act"},
	}}
	if !browserInteractionProgress(act) {
		t.Fatal("a dispatched interaction did not count as progress")
	}
	firstFailure := agent.ToolOutcome{ToolName: "browser_live", Result: agent.Result{
		Text:    "ASSERT FAIL",
		IsError: true,
		Details: map[string]any{"operation": "assert"},
	}}
	if !browserInteractionProgress(firstFailure) {
		t.Fatal("a first assertion failure did not count as new evidence")
	}
	repeated := agent.ToolOutcome{ToolName: "browser_live", Result: agent.Result{
		Text:    "ASSERT FAIL",
		IsError: true,
		Details: map[string]any{"operation": "assert", "repeat": 2},
	}}
	if browserInteractionProgress(repeated) {
		t.Fatal("an identical repeated failure kept the run alive")
	}
}

// A geometry check after the change is not an interaction observation. The
// sufficiency frontier must keep asking for the state transition instead of
// closing the verification stage on layout evidence.
func TestGeometryCheckDoesNotSatisfyInteractionObservation(t *testing.T) {
	shape := TaskShape{
		Kind: contract.ObjectiveMutation,
		Verification: []contract.VerificationRequirement{{
			Kind:        contract.VerifyAny,
			Observation: contract.ObserveInteraction,
		}},
	}
	rendered := ExecutionState{
		Mutated:      true,
		LastMutation: 1,
		Verifications: []VerificationRecord{{
			Position: 2,
			Class:    agent.VerificationBehavioral,
			Target:   agent.TargetIdentity{Kind: "browser", Primary: "#nav-toggle", Modality: "geometry"},
		}},
	}
	if required, missing := unsatisfiedObservation(shape, rendered); !missing || required != contract.ObserveInteraction {
		t.Fatalf("geometry satisfied interaction: required=%q missing=%v", required, missing)
	}
	interacted := rendered
	interacted.Verifications = []VerificationRecord{{
		Position: 2,
		Class:    agent.VerificationBehavioral,
		Target:   agent.TargetIdentity{Kind: "browser", Primary: "#nav-toggle", Modality: "interaction"},
	}}
	if required, missing := unsatisfiedObservation(shape, interacted); missing {
		t.Fatalf("a real transition left %q missing", required)
	}
}
