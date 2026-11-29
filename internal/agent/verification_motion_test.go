package agent

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

func motionClaimIntent() contract.IntentContract {
	return contract.IntentContract{
		Kind:                contract.ObjectiveMutation,
		Objective:           "Make the project row loop continuously",
		BehavioralObjective: true,
		Verification:        []contract.VerificationRequirement{{Kind: contract.VerifyAny}},
	}
}

// A continuity claim needs a measured seam. A behavioral snapshot and a
// movement sample each establish something real, but neither can show that the
// loop closes; only the loop class can.
func TestLoopClaimRequiresMeasuredCycle(t *testing.T) {
	intent := motionClaimIntent()
	answer := "The projects row now loops continuously with no gap."
	for _, class := range []VerificationClass{VerificationBehavioral, VerificationMotion} {
		turns := []Turn{mutationTurn(), classedVerification(class, contract.CheckAny)}
		if assessment := AssessVerificationClaims(intent, turns, answer); assessment.Pass() {
			t.Fatalf("%s evidence published a continuity claim: %+v", class, assessment)
		}
	}
	turns := []Turn{
		mutationTurn(),
		classedVerification(VerificationBehavioral, contract.CheckAny),
		classedVerification(VerificationLoop, contract.CheckAny),
	}
	if assessment := AssessVerificationClaims(intent, turns, answer); !assessment.Pass() {
		t.Fatalf("a measured cycle did not support the claim: %+v", assessment.Reasons)
	}
}

// Movement needs a sampled timeline, not a rendered snapshot. A loop sample is
// stronger and also supports it.
func TestMotionClaimRequiresSampledTimeline(t *testing.T) {
	intent := motionClaimIntent()
	answer := "The cards slide across the row."
	turns := []Turn{mutationTurn(), classedVerification(VerificationBehavioral, contract.CheckAny)}
	if assessment := AssessVerificationClaims(intent, turns, answer); assessment.Pass() {
		t.Fatalf("a snapshot published a motion claim: %+v", assessment)
	}
	turns = []Turn{mutationTurn(), classedVerification(VerificationMotion, contract.CheckAny)}
	if assessment := AssessVerificationClaims(intent, turns, answer); !assessment.Pass() {
		t.Fatalf("a motion sample did not support the claim: %+v", assessment.Reasons)
	}
}

// A loop sample proves continuity, not speed. Performance wording must still be
// refused, so the two claim classes cannot be collapsed into one another.
func TestPerformanceClaimNeedsItsOwnMeasurement(t *testing.T) {
	intent := motionClaimIntent()
	turns := []Turn{mutationTurn(), classedVerification(VerificationLoop, contract.CheckAny)}
	assessment := AssessVerificationClaims(intent, turns, "The row loops smoothly with no lag.")
	if assessment.Pass() {
		t.Fatalf("a loop sample published a performance claim: %+v", assessment)
	}
	if !strings.Contains(strings.ToLower(assessment.Reasons[0]), "performance") {
		t.Fatalf("reason = %q, want the performance boundary", assessment.Reasons)
	}
}

// The reported failure mode: a correct loop fix and a passing measurement of
// the cycle must publish. Before the loop class existed, this exact answer was
// withdrawn and the task ended as review.
func TestVerifiedLoopAnswerCompletes(t *testing.T) {
	intent := motionClaimIntent()
	turns := []Turn{
		mutationTurn(),
		classedVerification(VerificationLoop, contract.CheckAny),
		answerTurn("The projects row now loops continuously with no gap."),
	}
	verdict := EvaluateTaskCompletion(CompletionInput{Turns: turns, Contract: intent})
	if !verdict.Complete() {
		t.Fatalf("a measured loop did not complete: state=%s reason=%s", verdict.State, verdict.Reason)
	}
}

// The runtime-state exception covers "the service is running", not a quality
// adjective attached to it. "Running smoothly" is a performance claim, and a
// live process does not measure it.
func TestRuntimeStateExceptionDoesNotCoverPerformance(t *testing.T) {
	intent := motionClaimIntent()
	turns := []Turn{
		mutationTurn(),
		{Results: []ToolOutcome{toolOutcome("verify", Result{
			Text:         "verification: PASS",
			Executes:     true,
			Finished:     true,
			Verifies:     true,
			Verification: &VerificationEvidence{Class: VerificationBehavioral},
			Runtime:      &RuntimeEvidence{Command: "npm run dev", URL: "http://127.0.0.1:3000", PID: 1, Checks: 1},
		})}},
	}
	assessment := AssessVerificationClaims(intent, turns, "The page is running smoothly.")
	if assessment.Pass() {
		t.Fatalf("a live process published a performance claim: %+v", assessment)
	}
}
