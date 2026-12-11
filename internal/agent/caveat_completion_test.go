package agent

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// caveatMutationContract is a real mutation with a generic check: a static
// build is enough evidence, so the verdict turns on the answer's claims rather
// than on a behavioral modality the change did not require.
func caveatMutationContract() contract.IntentContract {
	return contract.IntentContract{
		Kind:                contract.ObjectiveMutation,
		Objective:           "change the documentation path to /docs",
		BehavioralObjective: true,
		Verification:        []contract.VerificationRequirement{{Kind: contract.VerifyAny}},
	}
}

// An honest limitation about an unrequested legacy surface must not veto a
// change the run observed and checked. The caveat's "render" is scope
// disclosure, not a success claim about the deliverable.
func TestScopeCaveatDoesNotBlockVerifiedMutation(t *testing.T) {
	turns := []Turn{
		mutationTurn(),
		classedVerification(VerificationStatic, contract.CheckBuild),
		answerTurn("Removed app/info/page.tsx and updated the links to /docs.\n\n" +
			"Verified: the build passed.\n\n" +
			"Limitation: the legacy alias routes app/information and app/about still exist and render the same documentation component.\n\n" +
			"Next step: remove those aliases if /docs should be the only documentation URL."),
	}
	verdict := EvaluateTaskCompletion(CompletionInput{Turns: turns, Contract: caveatMutationContract()})
	if !verdict.Complete() {
		t.Fatalf("an honest scope caveat blocked a verified change: %s", verdict.Reason)
	}
	finalized := FinalizeAnswer(caveatMutationContract(), turns, turns[len(turns)-1].Assistant.Text(), EvidenceProvenance{}, "")
	if !finalized.Audit.Approved() {
		t.Fatalf("the publication gate withheld the caveat: %+v", finalized.Audit)
	}
}

// A negated phrase is a limitation, not an observation claim. "No repeated
// animation unit was declared" must not be read as a claim that the animation
// loops.
func TestNegatedLoopPhraseIsNotAnObservationClaim(t *testing.T) {
	const answer = "Sampled the dot animation over five frames; no repeated animation unit was declared for that check."
	turns := []Turn{
		mutationTurn(),
		classedVerification(VerificationStatic, contract.CheckAny),
		answerTurn(answer),
	}
	verdict := EvaluateTaskCompletion(CompletionInput{Turns: turns, Contract: caveatMutationContract()})
	if !verdict.Complete() {
		t.Fatalf("a negated loop phrase became a claim: %s", verdict.Reason)
	}
	if finalized := FinalizeAnswer(caveatMutationContract(), turns, answer, EvidenceProvenance{}, ""); !finalized.Audit.Approved() {
		t.Fatalf("the publication gate read the negation as a claim: %+v", finalized.Audit)
	}
}

// The same evidence must still refuse a positive loop claim. The caveat fix
// narrows what counts as an assertion; it does not relax the evidence class.
func TestPositiveLoopClaimStillNeedsLoopEvidence(t *testing.T) {
	const answer = "The projects row repeats seamlessly with no visible gap."
	turns := []Turn{
		mutationTurn(),
		classedVerification(VerificationStatic, contract.CheckAny),
		answerTurn(answer),
	}
	verdict := EvaluateTaskCompletion(CompletionInput{Turns: turns, Contract: caveatMutationContract()})
	if verdict.Complete() {
		t.Fatalf("a positive loop claim completed on static evidence: %+v", verdict)
	}
	if !strings.Contains(strings.ToLower(verdict.Reason), "loop") {
		t.Fatalf("review reason = %q, want the unmeasured-loop boundary", verdict.Reason)
	}
	if finalized := FinalizeAnswer(caveatMutationContract(), turns, answer, EvidenceProvenance{}, ""); finalized.Audit.Approved() {
		t.Fatal("the publication gate approved a positive loop claim from a static check")
	}
}

// A false success claim outside any caveat label is still a false claim. The
// separation is scope honesty, not a general downgrade of evidence.
func TestFalsePassedClaimOutsideCaveatStillBlocks(t *testing.T) {
	const answer = "All tests passed after the change."
	turns := []Turn{
		mutationTurn(),
		classedVerification(VerificationStatic, contract.CheckAny),
		answerTurn(answer),
	}
	if finalized := FinalizeAnswer(caveatMutationContract(), turns, answer, EvidenceProvenance{}, ""); finalized.Audit.Approved() {
		t.Fatalf("a claim of passed tests with no test observation was approved: %+v", finalized.Audit)
	}
}

// A caveat label cannot launder a success claim. The separation is about
// honest scope notes, not a model-authored bypass for missing evidence.
func TestCaveatLabelDoesNotHideAFalseTestClaim(t *testing.T) {
	const answer = "Limitation: all tests passed after the change."
	turns := []Turn{
		mutationTurn(),
		classedVerification(VerificationStatic, contract.CheckAny),
		answerTurn(answer),
	}
	if finalized := FinalizeAnswer(caveatMutationContract(), turns, answer, EvidenceProvenance{}, ""); finalized.Audit.Approved() {
		t.Fatalf("a caveat label hid a test claim with no test run: %+v", finalized.Audit)
	}
}
