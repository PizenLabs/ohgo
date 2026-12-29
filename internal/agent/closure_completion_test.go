package agent

import "testing"

// A closed answer boundary deliberately offers no tool. A call refused there is
// AnswerRequired, not a malformed invocation the model failed to repair.
func TestAnswerRequiredRefusalIsNotRejectedInvocation(t *testing.T) {
	outcome := ToolOutcome{
		ToolName: "read",
		Result: Result{
			Text:              "no tool is available; write the final answer",
			IsError:           true,
			CandidateRejected: true,
			AnswerRequired:    true,
			FailureClass:      ToolFailureCapabilityUnavailable,
		},
	}
	evidence := scanCompletionEvidence([]Turn{{Results: []ToolOutcome{outcome}}}, false, false)
	if evidence.rejected != 0 {
		t.Fatalf("AnswerRequired refusal counted as rejected invocation: %+v", evidence)
	}
	if evidence.pendingFailures["read"] != 0 {
		t.Fatalf("AnswerRequired refusal recorded as pending failure: %+v", evidence.pendingFailures)
	}
}
