package task

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
)

// A review that refused the answer must keep the verified work it found. The
// lifecycle stays NEEDS_REVIEW (no completion claim), while the durable proof
// lets a resume and the terminal projection say the fix itself was checked.
func TestReviewWithProofSurvivesResume(t *testing.T) {
	store := NewStore(t.TempDir())
	controller := NewController(store, nil)
	if _, err := controller.Begin(testIntent("change the palette and add motion"), nil); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	proof := agent.Proof{
		Tier:             agent.ProofBehaviorVerified,
		Implemented:      true,
		BehaviorVerified: true,
		Answer:           agent.AnswerRejected,
	}
	review, err := controller.ReviewWithProof("the answer claimed timing behavior no check measured", proof)
	if err != nil {
		t.Fatalf("ReviewWithProof: %v", err)
	}
	if review.Status != StatusNeedsReview {
		t.Fatalf("status = %s, want NEEDS_REVIEW; a review never claims completion", review.Status)
	}
	summary := review.ReviewWorkSummary()
	if !strings.Contains(summary, "verified work") || !strings.Contains(summary, "answer was not published") {
		t.Fatalf("work summary = %q, want verified work and the unpublished answer", summary)
	}

	// The proof is durable: a restart must not turn the verified work into an
	// unchecked review.
	reopened := NewController(store, nil)
	restored, found, err := reopened.Restore()
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if !found {
		t.Fatal("review checkpoint not found")
	}
	if got := restored.ReviewWorkSummary(); got != summary {
		t.Fatalf("restored work summary = %q, want %q", got, summary)
	}
	if restored.ReviewReason == "" || restored.ReviewProof == nil {
		t.Fatalf("review boundary = %+v, want reason and proof preserved", restored)
	}
}

// The newest review owns the proof. A later lifecycle review without work
// evidence must clear the earlier answer refusal's proof rather than inherit a
// verified label it did not establish.
func TestPlainReviewClearsAPriorWorkProof(t *testing.T) {
	controller := NewController(NewStore(t.TempDir()), nil)
	if _, err := controller.Begin(testIntent("change the palette"), nil); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if _, err := controller.ReviewWithProof("the answer was not published", agent.Proof{
		Tier: agent.ProofBehaviorVerified, Implemented: true, BehaviorVerified: true, Answer: agent.AnswerRejected,
	}); err != nil {
		t.Fatalf("ReviewWithProof: %v", err)
	}
	cleared, err := controller.NeedsReview("the repository change was not observed")
	if err != nil {
		t.Fatalf("NeedsReview: %v", err)
	}
	if cleared.ReviewWorkSummary() != "" || cleared.ReviewProof != nil {
		t.Fatalf("review proof survived a proof-less review: %+v", cleared.ReviewProof)
	}
}

// A persisted proof with an unknown tier is refused instead of being treated
// as evidence.
func TestValidateRejectsAnUnknownReviewProofTier(t *testing.T) {
	task := Task{
		ID:     "task-1",
		Status: StatusNeedsReview,
		ReviewProof: &agent.Proof{
			Tier: "MADE_UP", Answer: agent.AnswerRejected,
		},
	}
	if err := task.Validate(); err == nil {
		t.Fatal("an unknown review proof tier validated")
	}
}
