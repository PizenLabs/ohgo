package agent_test

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
)

// The unmeasurable quality is not a loophole for a claim it was measured. An
// answer that presents smoothness or timing as verified still fails the claim
// audit, so the relaxation is limited to an honest limitation.
func TestClaimedMeasurementOfAnUnmeasurableQualityStillNeedsReview(t *testing.T) {
	intent := workspace.BuildIntentContract("Fix the scroll so it does not lag.")
	verdict := agent.EvaluateTaskCompletion(agent.CompletionInput{
		Turns: modalityTurns(agent.VerificationLoop,
			"The row now loops continuously and scrolls smoothly with no lag."),
		Contract: intent,
	})
	if verdict.Complete() {
		t.Fatalf("an unmeasured performance claim completed: %+v", verdict)
	}
	if !strings.Contains(strings.ToLower(verdict.Reason), "performance") &&
		!strings.Contains(strings.ToLower(verdict.Reason), "timing") {
		t.Fatalf("reason = %q, want the unsupported performance claim named", verdict.Reason)
	}
}

// A modality the request names is mandatory. A passing static check cannot
// stand in for the loop observation the objective requires, so the turn still
// stops at the evidence boundary that another check could close.
func TestMissingRequiredObservationStillNeedsReview(t *testing.T) {
	intent := workspace.BuildIntentContract(
		"Change the projects row so it scrolls continuously in a closed loop.")
	if len(intent.Verification) != 1 || intent.Verification[0].Observation != contract.ObserveLoop {
		t.Fatalf("fixture contract = %+v, want one loop requirement", intent.Verification)
	}
	turns := []agent.Turn{
		{Results: []agent.ToolOutcome{{
			ToolName: "edit",
			Result: agent.Result{
				Text:          "edited",
				Mutates:       true,
				AffectedPaths: []string{"styles.css"},
			},
		}}},
		{Results: []agent.ToolOutcome{{
			ToolName: "verify",
			Result: agent.Result{
				Text:     "verification: PASS; go test ./...",
				Executes: true,
				Finished: true,
				Verifies: true,
				Verification: &agent.VerificationEvidence{
					Command: "go test ./...",
					Check:   "test",
					Class:   agent.VerificationTest,
				},
			},
		}}},
		answer("Updated the projects row animation."),
	}
	input := agent.CompletionInput{Turns: turns, Contract: intent}

	verdict := agent.EvaluateTaskCompletion(input)
	if verdict.Complete() {
		t.Fatalf("a static check satisfied the requested loop observation: %+v", verdict)
	}
	if !strings.Contains(strings.ToLower(verdict.Reason), "loop") {
		t.Fatalf("reason = %q, want the missing loop observation named", verdict.Reason)
	}
	if classified := agent.ClassifyRunOutcome(nil, input, false); classified.Verdict != agent.RunNeedsReview {
		t.Fatalf("verdict = %s, want NEEDS_REVIEW", classified.Verdict)
	}
}
