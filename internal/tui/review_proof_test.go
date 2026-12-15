package tui

import (
	"context"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// motionIntent is the objective the recorded color/motion sessions carried.
func motionIntent() contract.IntentContract {
	return contract.IntentContract{
		Objective:           "Change the main color to yellow and add some smooth motion effects.",
		Kind:                contract.ObjectiveMutation,
		BehavioralObjective: true,
		Verification:        []contract.VerificationRequirement{{Kind: contract.VerifyAny}},
	}
}

// rejectedMotionTurns is session #1673's evidence: a native edit, a passing
// motion check, and a final answer the publication gate refused for claiming
// timing behavior no check measured.
func rejectedMotionTurns() []agent.Turn {
	return []agent.Turn{
		{Results: []agent.ToolOutcome{{
			ToolName: "edit",
			Result: agent.Result{
				Text: "edited", Mutates: true, AffectedPaths: []string{"styles.css"},
				Details: map[string]any{"path": "styles.css", "diff": "@@ -1 +1 @@\n-old\n+new\n"},
			},
		}}},
		{Results: []agent.ToolOutcome{{
			ToolName: "verify",
			Result: agent.Result{
				Text: "verification: PASS", Executes: true, Finished: true, Verifies: true,
				Verification: &agent.VerificationEvidence{
					Command: "verify", Check: contract.CheckAny, Class: agent.VerificationMotion,
				},
			},
		}}},
		{
			Assistant: ai.AssistantMessage{
				Content:    []ai.ContentBlock{ai.TextContent{Text: "The change also lengthened the reveal transitions."}},
				StopReason: ai.StopEndTurn,
			},
			Answer:       agent.AnswerRejected,
			AnswerReview: "the answer claimed timing behavior no check measured",
		},
	}
}

func TestTaskOutcomeCarriesTheWorkProofOnAnAnswerReview(t *testing.T) {
	out := classifyTaskOutcomeForAuthority(nil, rejectedMotionTurns(), motionIntent(), nil, nil,
		"", false, agent.EvidenceProvenance{}, agent.MutationProvenance{}, "build", projectionLimit{})
	if out.Action != taskActionReview {
		t.Fatalf("action = %v, want a review; reason=%q", out.Action, out.Reason)
	}
	if !out.Proof.Implemented || !out.Proof.BehaviorVerified || out.Proof.Answer != agent.AnswerRejected {
		t.Fatalf("proof = %+v, want implemented+verified work with a rejected answer", out.Proof)
	}
}

// The terminal footer must not let the answer refusal erase the verified work.
func TestReviewFooterNamesVerifiedWorkWhenTheAnswerIsRejected(t *testing.T) {
	footer := turnFooterForOutcome(taskActionReview,
		"the answer was not published: the answer claimed timing behavior no check measured",
		"", nil, rejectedMotionTurns(), "build",
		agent.Proof{
			Tier:             agent.ProofBehaviorVerified,
			Implemented:      true,
			BehaviorVerified: true,
			Answer:           agent.AnswerRejected,
		})
	if footer == nil || footer.Kind != FooterReview {
		t.Fatalf("footer = %+v, want a review footer", footer)
	}
	if !strings.Contains(footer.Detail, "verified work") {
		t.Fatalf("footer = %q, want the verified work named", footer.Detail)
	}
	if !strings.Contains(footer.Detail, "not published") {
		t.Fatalf("footer = %q, want the answer refusal named", footer.Detail)
	}
}

// An unresolved work review must not borrow the verified label. The same
// lifecycle state is truthful only when the proof says so.
func TestReviewFooterDoesNotInventVerifiedWork(t *testing.T) {
	footer := turnFooterForOutcome(taskActionReview,
		"the repository change was not observed", "", nil, nil, "build",
		agent.Proof{Tier: agent.ProofNone, Answer: agent.AnswerRejected})
	if footer == nil || strings.Contains(footer.Detail, "verified") {
		t.Fatalf("footer = %+v, want no verified claim without proof", footer)
	}
}

func TestTaskStatusPresentsWorkSeparatelyFromTheReviewReason(t *testing.T) {
	text := taskStatusText(TaskResume{
		Status:       "NEEDS_REVIEW",
		Objective:    "Change the palette",
		ReviewReason: "the answer was not published: timing claim unsupported",
		WorkSummary:  "verified work — a successful check followed the change; the answer was not published",
	}, false)
	if !strings.Contains(text, "needs review:") || !strings.Contains(text, "work: verified work") {
		t.Fatalf("status = %q, want the review reason and the verified work", text)
	}
}

func reviewProgram(t *testing.T) *Program {
	t.Helper()
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content:    []ai.ContentBlock{ai.TextContent{Text: "done"}},
				StopReason: ai.StopEndTurn,
			}), nil
		},
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	return NewProgram(loop, "m", 0)
}

// The review transition must use the proof-aware hook for a rejected answer;
// a lifecycle review without that proof keeps the plain review writer.
func TestReviewBoundaryUsesTheProofHookOnlyForARejectedAnswer(t *testing.T) {
	p := reviewProgram(t)
	var (
		proofCalled bool
		plainCalled bool
		got         agent.Proof
	)
	p.SetTaskHooks(TaskHooks{
		NeedsReview: func(string, []contract.GroundingIssue) TaskProjection {
			plainCalled = true
			return TaskProjection{ID: "t1", Status: "NEEDS_REVIEW"}
		},
		NeedsReviewWithProof: func(_ string, _ []contract.GroundingIssue, proof agent.Proof) TaskProjection {
			proofCalled = true
			got = proof
			return TaskProjection{ID: "t1", Status: "NEEDS_REVIEW"}
		},
	})
	proof := agent.Proof{
		Tier: agent.ProofBehaviorVerified, Implemented: true, BehaviorVerified: true, Answer: agent.AnswerRejected,
	}
	if !p.publishReviewBoundary(0, "the answer was not published", nil, nil, proof) {
		t.Fatal("the review boundary reported no transition")
	}
	if !proofCalled || plainCalled {
		t.Fatalf("proof hook=%v plain hook=%v, want only the proof hook", proofCalled, plainCalled)
	}
	if got.Tier != agent.ProofBehaviorVerified || got.Answer != agent.AnswerRejected {
		t.Fatalf("proof = %+v, want the rejected-answer work proof", got)
	}

	plainCalled, proofCalled = false, false
	p.publishReviewBoundary(0, "the repository change was not observed", nil, nil, agent.Proof{Tier: agent.ProofNone})
	if !plainCalled || proofCalled {
		t.Fatalf("proof hook=%v plain hook=%v, want only the plain hook", proofCalled, plainCalled)
	}
}
