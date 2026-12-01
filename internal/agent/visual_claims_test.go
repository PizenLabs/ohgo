package agent

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

func visualClaimIntent() contract.IntentContract {
	return contract.IntentContract{
		Kind:                contract.ObjectiveMutation,
		Objective:           "Make the project cards have a subtle, soft-edged appearance near the borders.",
		BehavioralObjective: true,
		Verification:        []contract.VerificationRequirement{{Kind: contract.VerifyAny}},
	}
}

// An answer that says it observed the rendered appearance needs an appearance
// observation. A behavioral check proves the page ran, not how the surface
// looked, so the claim is reviewed even though the fix itself is proven.
func TestVisualObservationClaimWithoutAppearanceEvidenceIsReviewed(t *testing.T) {
	intent := visualClaimIntent()
	turns := []Turn{
		mutationTurn(),
		classedVerification(VerificationBehavioral, contract.CheckAny),
	}
	assessment := AssessVerificationClaims(intent, turns, "The edges look soft and the fade is balanced.")
	if assessment.Pass() {
		t.Fatalf("a behavioral check published an appearance observation: %+v", assessment)
	}
	if assessment.Issues[0].Code != "unsupported_visual_claim" {
		t.Fatalf("code = %q, want unsupported_visual_claim", assessment.Issues[0].Code)
	}

	verdict := EvaluateTaskCompletion(CompletionInput{
		Turns:    append(turns, answerTurn("The edges look soft and the fade is balanced.")),
		Contract: intent,
	})
	if verdict.Complete() {
		t.Fatalf("verdict = %s (%s), want NEEDS_REVIEW", verdict.State, verdict.Reason)
	}
	// The fix behind the overclaimed appearance is still proven. A review of
	// the claim must not erase the evidence the run actually produced.
	if !verdict.Proof.Implemented || !verdict.Proof.BehaviorVerified {
		t.Fatalf("proof = %+v, want the implemented and behavior evidence preserved", verdict.Proof)
	}
	if verdict.Proof.Tier != ProofBehaviorVerified {
		t.Fatalf("tier = %s, want BEHAVIOR_VERIFIED", verdict.Proof.Tier)
	}
}

// The appearance class is exactly the observation the sentence claims.
func TestAppearanceEvidenceSupportsTheVisualObservation(t *testing.T) {
	intent := visualClaimIntent()
	turns := []Turn{
		mutationTurn(),
		classedVerification(VerificationVisual, contract.CheckAny),
	}
	if assessment := AssessVerificationClaims(intent, turns,
		"The edges look soft and the fade is balanced."); !assessment.Pass() {
		t.Fatalf("appearance evidence did not support the claim: %+v", assessment.Reasons)
	}
}

// Describing the implementation is not an observation of the result. The audit
// must not force an appearance check just because the words "fade" and "edge"
// appear in the answer.
func TestImplementationWordingIsNotAVisualClaim(t *testing.T) {
	intent := visualClaimIntent()
	turns := []Turn{
		mutationTurn(),
		classedVerification(VerificationBehavioral, contract.CheckAny),
	}
	answers := []string{
		"I added a 64px mask to `.projects__viewport` so the edges fade out.",
		"The `mask-image` uses a linear gradient that fades both edges.",
		"The cards now have a soft fade.",
		// A bare observation verb plus a surface is often a behavioural
		// statement, not a claim to have inspected the appearance.
		"The page looks correct after the behavioural check.",
		"The fix looks correct.",
	}
	for _, answer := range answers {
		if assessment := AssessVerificationClaims(intent, turns, answer); !assessment.Pass() {
			t.Errorf("implementation wording %q demanded visual evidence: %+v", answer, assessment.Reasons)
		}
	}
}

// A plain result description is the case the limited-verification verdict was
// designed for: the fix exists and behavior passed, but the appearance was not
// directly observed. It must stay limited, not become a review.
func TestPlainResultDescriptionStaysLimited(t *testing.T) {
	intent := visualClaimIntent()
	verdict := EvaluateTaskCompletion(CompletionInput{
		Turns: []Turn{
			mutationTurn(),
			classedVerification(VerificationBehavioral, contract.CheckAny),
			answerTurn("Done. The cards now have a soft fade."),
		},
		Contract: intent,
	})
	if verdict.State != CompletionCompletedLimited {
		t.Fatalf("state = %s (%s), want COMPLETED_LIMITED_VERIFICATION", verdict.State, verdict.Reason)
	}
}

// Predictions and restatements of the request are not claims about the result.
func TestHedgedOrRestatedVisualWordingIsNotAClaim(t *testing.T) {
	intent := visualClaimIntent()
	turns := []Turn{
		mutationTurn(),
		classedVerification(VerificationBehavioral, contract.CheckAny),
	}
	answers := []string{
		"The cards should now look soft at the edges.",
		"You asked me to make the edges look softer.",
		"The new mask makes the edges look softer.",
	}
	for _, answer := range answers {
		if assessment := AssessVerificationClaims(intent, turns, answer); !assessment.Pass() {
			t.Errorf("hedged wording %q was treated as an observation: %+v", answer, assessment.Reasons)
		}
	}
}

// Resolved-style evidence proves compositing geometry. It cannot establish an
// aesthetic judgement, so a visual check must not certify "polished" or
// "beautiful" merely because it measured a symmetric fade.
func TestAestheticQualifierExceedsAppearanceEvidence(t *testing.T) {
	intent := visualClaimIntent()
	turns := []Turn{
		mutationTurn(),
		classedVerification(VerificationVisual, contract.CheckAny),
	}
	assessment := AssessVerificationClaims(intent, turns,
		"The fade is subtle and visually balanced, and the result looks polished and professional.")
	if assessment.Pass() {
		t.Fatalf("appearance geometry published an aesthetic claim: %+v", assessment)
	}
	if assessment.Issues[0].Code != "unmeasured_visual_qualifier" {
		t.Fatalf("code = %q, want unmeasured_visual_qualifier", assessment.Issues[0].Code)
	}
	if !strings.Contains(strings.ToLower(assessment.Issues[0].Detail), "aesthetic") {
		t.Fatalf("detail = %q, want the aesthetic boundary", assessment.Issues[0].Detail)
	}

	measured := "The fade measures 64px on each side and is symmetric."
	if got := AssessVerificationClaims(intent, turns, measured); !got.Pass() {
		t.Fatalf("measured appearance claim was refused: %+v", got.Reasons)
	}
}

// A static surface can be seamless without any cycle. The word must not turn a
// visual answer into a loop claim that demands motion sampling.
func TestSeamlessStaticSurfaceIsNotALoopClaim(t *testing.T) {
	intent := visualClaimIntent()
	turns := []Turn{
		mutationTurn(),
		classedVerification(VerificationBehavioral, contract.CheckAny),
	}
	assessment := AssessVerificationClaims(intent, turns, "The edges look seamless.")
	if assessment.Pass() {
		t.Fatalf("a static seamless surface passed without appearance evidence: %+v", assessment)
	}
	if assessment.Issues[0].Code != "unsupported_visual_claim" {
		t.Fatalf("code = %q, want unsupported_visual_claim, not a loop claim", assessment.Issues[0].Code)
	}
}

// A static edge can look smooth without any timing measurement. Smoothness is
// a performance claim only when it describes motion or a running process.
func TestSmoothStaticEdgeIsVisualNotPerformance(t *testing.T) {
	intent := visualClaimIntent()
	turns := []Turn{
		mutationTurn(),
		classedVerification(VerificationBehavioral, contract.CheckAny),
	}
	try := func(answer string) contract.GroundingAssessment {
		return AssessVerificationClaims(intent, turns, answer)
	}
	if got := try("The edges look smooth and soft."); got.Pass() ||
		got.Issues[0].Code != "unsupported_visual_claim" {
		t.Fatalf("static smoothness = %+v, want an unsupported visual claim", got)
	}
	if got := try("The row scrolls smoothly."); got.Pass() ||
		got.Issues[0].Code != "unsupported_behavioral_claim" {
		t.Fatalf("motion smoothness = %+v, want a performance/behavior claim", got)
	}
}

// When the publication gate refuses an overclaiming answer, completion must
// agree: a rejected candidate cannot yield a completed verdict merely because
// the published text is now empty. The fix proof survives so the review shows
// what the run did establish.
func TestRejectedVisualClaimDoesNotCompleteTheFix(t *testing.T) {
	intent := visualClaimIntent()
	final := answerTurn("The edges look soft and the fade is balanced.")
	final.Answer = AnswerRejected
	final.AnswerReview = "the answer claimed an appearance observation no check made"
	final.Draft = &AnswerDraft{RepairIssues: []contract.GroundingIssue{{
		Code:        "unsupported_visual_claim",
		Claim:       "The edges look soft.",
		Category:    "verification",
		Requirement: "a rendered appearance observation",
	}}}
	verdict := EvaluateTaskCompletion(CompletionInput{
		Turns: []Turn{
			mutationTurn(),
			classedVerification(VerificationBehavioral, contract.CheckAny),
			final,
		},
		Contract: intent,
	})
	if verdict.Complete() {
		t.Fatalf("verdict = %s (%s), want NEEDS_REVIEW", verdict.State, verdict.Reason)
	}
	if len(verdict.Issues) == 0 || verdict.Issues[0].Code != "unsupported_visual_claim" {
		t.Fatalf("issues = %+v, want the rejected visual claim", verdict.Issues)
	}
	if !verdict.Proof.Implemented || !verdict.Proof.BehaviorVerified {
		t.Fatalf("proof = %+v, want the fix proof preserved on review", verdict.Proof)
	}
}

// Quoted output is data, not a prose assertion.
func TestVisualClaimAuditIgnoresFencedCode(t *testing.T) {
	intent := visualClaimIntent()
	turns := []Turn{
		mutationTurn(),
		classedVerification(VerificationBehavioral, contract.CheckAny),
	}
	answer := "The recorded style was:\n```\nThe page looks polished.\n```\n"
	if assessment := AssessVerificationClaims(intent, turns, answer); !assessment.Pass() {
		t.Fatalf("a fenced example was treated as a claim: %+v", assessment.Reasons)
	}
}
