package task

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
)

// A run that cannot establish verification records both the lifecycle
// boundary and the semantic outcome. The task stays resumable, the conclusion
// survives a restart, and a later resume clears it because it is no longer the
// current state.
func TestReviewUnresolvedPersistsAndClearsOnResume(t *testing.T) {
	store := NewStore(t.TempDir())
	controller := NewController(store, nil)
	begun, err := controller.Begin(testIntent("fix the parser"), nil)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}

	conclusion := agent.RunConclusion{
		Status:  agent.ConclusionUnresolved,
		Reason:  agent.ConclusionVerificationNotEstablished,
		Summary: "the requested verification was not established in 8 verification turns",
	}
	review, err := controller.ReviewUnresolved("verification window closed", conclusion)
	if err != nil {
		t.Fatalf("ReviewUnresolved: %v", err)
	}
	if review.Status != StatusNeedsReview {
		t.Fatalf("status = %s, want NEEDS_REVIEW", review.Status)
	}
	if review.Status.IsTerminal() {
		t.Fatal("an unresolved review became terminal")
	}
	if review.Conclusion == nil {
		t.Fatal("the unresolved review recorded no conclusion")
	}
	if review.Conclusion.Status != agent.ConclusionUnresolved ||
		review.Conclusion.Reason != agent.ConclusionVerificationNotEstablished {
		t.Fatalf("conclusion = %+v, want UNRESOLVED / verification_not_established", review.Conclusion)
	}
	if review.Conclusion.At.IsZero() {
		t.Fatal("the durable conclusion has no timestamp")
	}
	if review.ReviewReason != "verification window closed" {
		t.Fatalf("review reason = %q", review.ReviewReason)
	}

	restored, found, err := NewController(store, nil).Restore()
	if err != nil || !found {
		t.Fatalf("Restore: found=%v err=%v", found, err)
	}
	if restored.Conclusion == nil ||
		restored.Conclusion.Reason != agent.ConclusionVerificationNotEstablished {
		t.Fatalf("conclusion did not survive the checkpoint: %+v", restored.Conclusion)
	}
	if summary := strings.TrimSpace(restored.Conclusion.Summary); summary == "" {
		t.Fatal("the restored conclusion lost its explanation")
	}

	// Resuming resolves the review boundary: the terminal outcome describes a
	// run that is over, not the task's current state.
	resumed, err := NewController(store, nil).Begin(testIntent("fix the parser"), nil)
	if err != nil {
		t.Fatalf("Begin resume: %v", err)
	}
	if resumed.ID != begun.ID {
		t.Fatalf("resume created a new task: %q -> %q", begun.ID, resumed.ID)
	}
	if resumed.Status != StatusRunning {
		t.Fatalf("resumed status = %s, want RUNNING", resumed.Status)
	}
	if resumed.Conclusion != nil {
		t.Fatalf("resume kept a stale conclusion: %+v", resumed.Conclusion)
	}
}

// A BLOCKED_ENV conclusion is a distinct resumable lifecycle position, not a
// failed-edit review, and it survives a checkpoint until resume clears it.
func TestReviewBlockedEnvironmentPersistsDistinctStatus(t *testing.T) {
	store := NewStore(t.TempDir())
	controller := NewController(store, nil)
	if _, err := controller.Begin(testIntent("update the version metadata"), nil); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	blocked, err := controller.ReviewUnresolved("environment blocker outside the staged change", agent.RunConclusion{
		Status:  agent.ConclusionBlockedEnvironment,
		Reason:  agent.ConclusionEnvironmentBlocked,
		Summary: "BLOCKED_ENV: staged in tx, ready for commit pending env fix (tx-20261228-08).",
	})
	if err != nil {
		t.Fatalf("ReviewUnresolved: %v", err)
	}
	if blocked.Status != StatusBlockedEnvironment {
		t.Fatalf("status = %s, want BLOCKED_ENV", blocked.Status)
	}
	if blocked.Status.IsTerminal() || !IsResumable(blocked.Status) {
		t.Fatalf("BLOCKED_ENV terminal/resumable mismatch: terminal=%v", blocked.Status.IsTerminal())
	}
	if got := blocked.ObjectiveState(); got != ObjectiveBlockedEnvironment {
		t.Fatalf("objective state = %s, want BLOCKED_ENV", got)
	}
	if blocked.Conclusion == nil || blocked.Conclusion.Status != agent.ConclusionBlockedEnvironment {
		t.Fatalf("conclusion = %+v, want BLOCKED_ENV", blocked.Conclusion)
	}
	restored, found, err := NewController(store, nil).Restore()
	if err != nil || !found {
		t.Fatalf("Restore: found=%v err=%v", found, err)
	}
	if restored.Status != StatusBlockedEnvironment ||
		restored.Conclusion == nil || restored.Conclusion.Reason != agent.ConclusionEnvironmentBlocked {
		t.Fatalf("restored = %+v, want BLOCKED_ENV conclusion", restored)
	}
	resumed, err := NewController(store, nil).Begin(testIntent("update the version metadata"), nil)
	if err != nil {
		t.Fatalf("Begin resume: %v", err)
	}
	if resumed.Status != StatusRunning || resumed.Conclusion != nil {
		t.Fatalf("resumed = %s conclusion=%+v, want RUNNING without stale conclusion", resumed.Status, resumed.Conclusion)
	}
}

// A plain review must not inherit a previous terminal conclusion: the two
// outcomes are different, and a resume that still needs evidence is not an
// UNRESOLVED verdict.
func TestNeedsReviewClearsAStaleConclusion(t *testing.T) {
	controller := NewController(NewStore(t.TempDir()), nil)
	if _, err := controller.Begin(testIntent("fix the parser"), nil); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if _, err := controller.ReviewUnresolved("verification window closed", agent.RunConclusion{
		Status: agent.ConclusionUnresolved,
		Reason: agent.ConclusionVerificationNotEstablished,
	}); err != nil {
		t.Fatalf("ReviewUnresolved: %v", err)
	}
	review, err := controller.NeedsReview("answer needs a narrower claim")
	if err != nil {
		t.Fatalf("NeedsReview: %v", err)
	}
	if review.Conclusion != nil {
		t.Fatalf("plain review inherited a conclusion: %+v", review.Conclusion)
	}
}

// A conclusion without the durable vocabulary is refused before the lifecycle
// moves, so a failed write cannot leave an unvalidatable checkpoint behind.
func TestReviewUnresolvedRejectsAnInvalidConclusion(t *testing.T) {
	controller := NewController(NewStore(t.TempDir()), nil)
	if _, err := controller.Begin(testIntent("fix the parser"), nil); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if _, err := controller.ReviewUnresolved("verification window closed", agent.RunConclusion{
		Status: agent.ConclusionUnresolved,
	}); err == nil {
		t.Fatal("a conclusion without a reason was accepted")
	}
	current, ok := controller.Current()
	if !ok || current.Status != StatusRunning || current.Conclusion != nil {
		t.Fatalf("a refused conclusion changed the task: %+v", current)
	}
}

// The pause handoff recorded with a review conclusion survives a restart and
// is projected into the task view, so an operator can read what was verified,
// why proof is missing, and how to resume.
func TestReviewUnresolvedPersistsPauseHandoff(t *testing.T) {
	store := NewStore(t.TempDir())
	controller := NewController(store, nil)
	if _, err := controller.Begin(testIntent("fix the parser"), nil); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	handoff := agent.PauseHandoff{
		VerifiedArtifacts:     []string{"game.js", "1 check passed"},
		MissingProofReason:    agent.PauseCauseFlake,
		MinimalResumeSelector: "/task resume 47dffc8c",
	}
	review, err := controller.ReviewUnresolved("verification window closed", agent.RunConclusion{
		Status:  agent.ConclusionUnresolved,
		Reason:  agent.ConclusionVerificationNotEstablished,
		Summary: "the requested verification was not established.",
		Pause:   &handoff,
	})
	if err != nil {
		t.Fatalf("ReviewUnresolved: %v", err)
	}
	if review.Status != StatusNeedsReview {
		t.Fatalf("status = %s, want NEEDS_REVIEW", review.Status)
	}
	restored, found, err := NewController(store, nil).Restore()
	if err != nil || !found {
		t.Fatalf("Restore: found=%v err=%v", found, err)
	}
	if restored.Conclusion == nil || restored.Conclusion.Pause == nil {
		t.Fatalf("pause handoff did not survive the checkpoint: %+v", restored.Conclusion)
	}
	if got := restored.Conclusion.Pause; got.MissingProofReason != agent.PauseCauseFlake ||
		got.MinimalResumeSelector != "/task resume 47dffc8c" {
		t.Fatalf("pause handoff = %+v", got)
	}
	viewed := strings.Join(ContextFor(restored, workspace.Ask, ""), "\n")
	for _, want := range []string{"Pause handoff", "Proof gap: flake", "Resume: /task resume 47dffc8c"} {
		if !strings.Contains(viewed, want) {
			t.Fatalf("task view lost %q:\n%s", want, viewed)
		}
	}
}
