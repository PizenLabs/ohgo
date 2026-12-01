package agent

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

func visualMutationIntent(objective string) contract.IntentContract {
	return contract.IntentContract{Objective: objective, Kind: contract.ObjectiveMutation, BehavioralObjective: true}
}

func visualMutationTurns(class VerificationClass) []Turn {
	verification := &VerificationEvidence{Command: "verify", Class: class}
	return []Turn{
		{Results: []ToolOutcome{toolOutcome("edit", Result{Text: "edited", Mutates: true})}},
		{Results: []ToolOutcome{toolOutcome("verify", Result{
			Text:         "verification: PASS",
			Verifies:     true,
			Verification: verification,
		})}},
		answerTurn("Done."),
	}
}

// A visual request that was implemented and behaviorally verified is a valid
// fix with a partial proof, not a failed fix. The verdict is a completion with
// a stated limitation; the proof names the missing appearance observation.
func TestVisualAppearanceWithoutVisualEvidenceIsLimitedNotReview(t *testing.T) {
	intent := visualMutationIntent("Make the project cards have a subtle, soft-edged appearance near the borders.")
	verdict := EvaluateTaskCompletion(CompletionInput{
		Turns:    visualMutationTurns(VerificationBehavioral),
		Contract: intent,
	})
	if !verdict.Complete() {
		t.Fatalf("verdict = %s (%s), want a limited completion", verdict.State, verdict.Reason)
	}
	if verdict.State != CompletionCompletedLimited {
		t.Fatalf("state = %s, want COMPLETED_LIMITED_VERIFICATION", verdict.State)
	}
	if !strings.Contains(verdict.Limitation, "visual appearance") {
		t.Fatalf("limitation = %q, want it to name the missing appearance observation", verdict.Limitation)
	}
	proof := verdict.Proof
	if !proof.Implemented || !proof.BehaviorVerified {
		t.Fatalf("proof = %+v, want implementation and behavior proven", proof)
	}
	if proof.VisualVerified || !proof.VisualMissing() {
		t.Fatalf("proof = %+v, want visual appearance recorded as missing", proof)
	}
	if proof.Tier != ProofBehaviorVerified {
		t.Fatalf("tier = %s, want BEHAVIOR_VERIFIED", proof.Tier)
	}
}

// When the user asks for the appearance itself to be verified, a behavioral
// check is not the requested observation. That is a review boundary, not a
// limitation, because the user made visual proof mandatory.
func TestExplicitVisualRequirementWithoutVisualEvidenceNeedsReview(t *testing.T) {
	intent := visualMutationIntent("Make the edge soft, then verify the appearance visually.")
	intent.Verification = []contract.VerificationRequirement{{
		Kind:        contract.VerifyAny,
		Observation: contract.ObserveVisual,
	}}
	verdict := EvaluateTaskCompletion(CompletionInput{
		Turns:    visualMutationTurns(VerificationBehavioral),
		Contract: intent,
	})
	if verdict.Complete() {
		t.Fatalf("verdict = %s (%s), want NEEDS_REVIEW", verdict.State, verdict.Reason)
	}
	if !strings.Contains(strings.ToLower(verdict.Reason), "visual") {
		t.Fatalf("reason = %q, want it to name the visual observation", verdict.Reason)
	}
	if !verdict.Proof.Implemented || !verdict.Proof.BehaviorVerified {
		t.Fatalf("proof = %+v, want the implemented and behavior evidence preserved on review", verdict.Proof)
	}
	if verdict.Proof.VisualVerified || !verdict.Proof.VisualMissing() {
		t.Fatalf("proof = %+v, want visual appearance recorded as missing", verdict.Proof)
	}
}

// A visual observation is the evidence the advisory appearance request was
// looking for. When it exists, the proof is complete and the tier is
// VISUAL_VERIFIED.
func TestVisualEvidenceCompletesTheAppearanceRequest(t *testing.T) {
	intent := visualMutationIntent("Make the project cards have a subtle, soft-edged appearance near the borders.")
	verdict := EvaluateTaskCompletion(CompletionInput{
		Turns:    visualMutationTurns(VerificationVisual),
		Contract: intent,
	})
	if !verdict.Complete() || verdict.State != CompletionComplete {
		t.Fatalf("verdict = %s (%s), want COMPLETE", verdict.State, verdict.Reason)
	}
	proof := verdict.Proof
	if !proof.VisualVerified || proof.VisualMissing() {
		t.Fatalf("proof = %+v, want visual evidence", proof)
	}
	if proof.Tier != ProofVisualVerified {
		t.Fatalf("tier = %s, want VISUAL_VERIFIED", proof.Tier)
	}
}

// A non-visual change keeps its full proof: the appearance limitation must not
// leak into every mutation that happens to touch a stylesheet.
func TestNonVisualMutationKeepsItsBehaviorProof(t *testing.T) {
	intent := visualMutationIntent("Fix the failing tests.")
	verdict := EvaluateTaskCompletion(CompletionInput{
		Turns:    visualMutationTurns(VerificationTest),
		Contract: intent,
	})
	if verdict.State != CompletionComplete {
		t.Fatalf("state = %s (%s), want COMPLETE", verdict.State, verdict.Reason)
	}
	if verdict.Proof.VisualMissing() {
		t.Fatalf("proof = %+v, want no visual limitation", verdict.Proof)
	}
}

// The limited-verification state is only for "the result exists and the
// requested observation is unavailable". An observed failing check is a
// contradiction, so it must stay a review and never borrow that softer state.
func TestFailedBehaviorCheckIsReviewNotLimited(t *testing.T) {
	intent := visualMutationIntent("Make the project cards have a subtle, soft-edged appearance near the borders.")
	verdict := EvaluateTaskCompletion(CompletionInput{
		Turns:    []Turn{mutationTurn(), checkFailedTurn()},
		Contract: intent,
	})
	if verdict.State != CompletionNeedsReview {
		t.Fatalf("state = %s (%s), want NEEDS_REVIEW", verdict.State, verdict.Reason)
	}
	if verdict.Limitation != "" {
		t.Fatalf("limitation = %q, want no limited-verification state", verdict.Limitation)
	}
}

// An informational objective's proof is its answer lifecycle, not a change
// tier. Mixing the two would let "the answer was published" look like the
// strongest possible implementation evidence.
func TestInformationalProofIsPublished(t *testing.T) {
	intent := contract.IntentContract{Objective: "Explain this project.", Kind: contract.ObjectiveInformational}
	final := answerTurn("This is a Go project.")
	final.Answer = AnswerCommitted
	verdict := EvaluateTaskCompletion(CompletionInput{Turns: []Turn{final}, Contract: intent})
	if !verdict.Complete() {
		t.Fatalf("verdict = %s (%s), want COMPLETE", verdict.State, verdict.Reason)
	}
	if !verdict.Proof.Published || verdict.Proof.Answer != AnswerCommitted {
		t.Fatalf("proof = %+v, want a committed published answer", verdict.Proof)
	}
	if verdict.Proof.Tier != ProofNone {
		t.Fatalf("tier = %s, want NONE for an informational objective", verdict.Proof.Tier)
	}
}
