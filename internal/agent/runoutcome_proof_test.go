package agent

import (
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// motionContract is the request the recorded color/motion sessions carried: a
// repository change whose behaviour must be verified.
func motionContract() contract.IntentContract {
	return contract.IntentContract{
		Objective:           "Change the main color to yellow and add some smooth motion effects.",
		Kind:                contract.ObjectiveMutation,
		BehavioralObjective: true,
		Verification:        []contract.VerificationRequirement{{Kind: contract.VerifyAny}},
	}
}

// rejectedMotionAnswer is the terminal candidate session #1673 produced: the
// implementation and its motion check succeeded, but the prose claimed timing
// behaviour no check measured, so the publication gate refused it.
func rejectedMotionAnswer() Turn {
	final := answerTurn("The change also lengthened the reveal transitions so the fade feels smoother.")
	final.Answer = AnswerRejected
	final.AnswerReview = "the answer claimed a timing observation no check made"
	final.Draft = &AnswerDraft{RepairIssues: []contract.GroundingIssue{{
		Code:        "unsupported_behavioral_claim",
		Claim:       "lengthened the reveal transitions",
		Category:    "verification",
		Requirement: "a timing or performance observation",
	}}}
	return final
}

// A rejected answer is not a rejected fix. The classification must carry the
// work proof so a host can say "verified work, answer not published" instead
// of reporting the whole run as unchecked.
func TestClassifyRunKeepsVerifiedWorkWhenTheAnswerIsRejected(t *testing.T) {
	turns := []Turn{
		mutationTurn(),
		classedVerification(VerificationMotion, contract.CheckAny),
		rejectedMotionAnswer(),
	}
	classified := ClassifyRunOutcome(nil, CompletionInput{Turns: turns, Contract: motionContract()}, false)
	if classified.Verdict != RunNeedsReview {
		t.Fatalf("verdict = %s, want NEEDS_REVIEW for an unpublished answer", classified.Verdict)
	}
	if !classified.Proof.Implemented || !classified.Proof.BehaviorVerified {
		t.Fatalf("proof = %+v, want the implemented and verified work preserved", classified.Proof)
	}
	if classified.Proof.Tier != ProofBehaviorVerified {
		t.Fatalf("tier = %s, want %s", classified.Proof.Tier, ProofBehaviorVerified)
	}
	if classified.Proof.Answer != AnswerRejected || classified.Proof.Published {
		t.Fatalf("answer = %s published=%v, want a rejected, unpublished answer",
			classified.Proof.Answer, classified.Proof.Published)
	}
}

// The opaque-interpreter path session #1670 used is implementation evidence
// when the journal observed it, even though no native edit tool ran. The
// runtime must not depend on the model's writer choice.
func TestClassifyRunAcceptsAnObservedShellMutationAsImplementation(t *testing.T) {
	opaque := Turn{Results: []ToolOutcome{{
		ToolName: "bash",
		Args:     map[string]any{"command": "python3 - <<'PY'\nfrom pathlib import Path\nPath('styles.css').write_text('body{}')\nPY"},
		Result: Result{
			Text: "done", Executes: true, Finished: true, Mutates: true,
			AffectedPaths: []string{"styles.css"},
			Details: map[string]any{
				"command": "python3 - <<'PY'",
				"path":    "styles.css",
				"diff":    "@@ -1 +1 @@\n-old\n+new\n",
			},
		},
	}}}
	classified := ClassifyRunOutcome(nil, CompletionInput{
		Turns:    []Turn{opaque, classedVerification(VerificationMotion, contract.CheckAny), answerTurn("Changed the palette and checked the motion.")},
		Contract: motionContract(),
	}, false)
	if classified.Verdict == RunNeedsReview {
		t.Fatalf("observed shell mutation stayed unreviewed: %s", classified.Reason)
	}
	if !classified.Proof.Implemented || !classified.Proof.BehaviorVerified {
		t.Fatalf("proof = %+v, want implementation and verification", classified.Proof)
	}
}

// A plain lifecycle review has no work proof. The zero value must not let a
// host render an invented verified label.
func TestClassifyRunReviewWithoutWorkHasNoProof(t *testing.T) {
	classified := ClassifyRunOutcome(ErrTaskBlocked, CompletionInput{Turns: []Turn{{}}}, false)
	if classified.Proof.Implemented || classified.Proof.BehaviorVerified || classified.Proof.Tier != "" {
		t.Fatalf("proof = %+v, want no work proof for a lifecycle stop", classified.Proof)
	}
}
