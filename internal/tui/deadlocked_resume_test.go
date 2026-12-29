package tui

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
)

func deadlockedReviewTask(id string) TaskResume {
	return TaskResume{
		ID:          id,
		Status:      "NEEDS_REVIEW",
		Objective:   "fix the game loop",
		Role:        "build",
		HasContract: true,
		Contract:    contract.IntentContract{Objective: "fix the game loop", Kind: contract.ObjectiveMutation},
		Conclusion: &agent.RunConclusion{
			Status:          agent.ConclusionUnresolved,
			Reason:          agent.ConclusionToolSurfaceClosed,
			SurfaceClosedBy: "projection.answer_boundary",
			Summary:         "the action surface was closed by projection.answer_boundary; the model did not answer",
		},
	}
}

// A bare continuation must not silently re-enter a task parked at a closed
// action boundary; the operator has to choose /task resume to clear and
// re-arm it. A correction remains attached because it is new intent.
func TestContinueDoesNotReenterDeadlockedReview(t *testing.T) {
	deadlocked := deadlockedReviewTask("task-deadlocked")
	if !deadlockedBoundary(deadlocked) {
		t.Fatal("closed answer boundary was not classified as deadlocked")
	}
	verification := TaskResume{
		ID: "task-verify", Status: "NEEDS_REVIEW", Objective: "verify the fix",
		Conclusion: &agent.RunConclusion{
			Status: agent.ConclusionUnresolved, Reason: agent.ConclusionVerificationNotEstablished,
		},
	}
	if deadlockedBoundary(verification) {
		t.Fatal("verification review was misclassified as a deadlocked closed boundary")
	}

	p := &Program{}
	p.task.Current = func() (TaskResume, bool) { return deadlocked, true }
	p.lastParkedTaskID = deadlocked.ID
	p.task.ListResumable = func() []TaskResume { return []TaskResume{deadlocked} }
	p.task.ResumeTask = func(string) TaskProjection { return TaskProjection{} }

	if got, _, owned := p.taskContinuationFor("continue", "build"); owned {
		t.Fatalf("continue re-entered the deadlocked task %q", got.ID)
	}
	if got, decision, owned := p.taskContinuationFor("fix it", "build"); !owned || got.ID != deadlocked.ID || decision != "TASK_FOLLOW_UP" {
		t.Fatalf("correction = %q/%q/owned=%v, want the deadlocked task via TASK_FOLLOW_UP", got.ID, decision, owned)
	}
	// A verification review still resumes through continue: only a closed
	// boundary needs the explicit /task resume decision.
	pv := &Program{}
	pv.task.Current = func() (TaskResume, bool) { return verification, true }
	pv.lastParkedTaskID = verification.ID
	pv.task.ListResumable = func() []TaskResume { return []TaskResume{verification} }
	pv.task.ResumeTask = func(string) TaskProjection { return TaskProjection{} }
	if got, decision, owned := pv.taskContinuationFor("continue", "build"); !owned || got.ID != verification.ID || decision != "EXPLICIT_RESUME" {
		t.Fatalf("verification continue = %q/%q/owned=%v, want EXPLICIT_RESUME", got.ID, decision, owned)
	}
}

func TestContinueOnDeadlockedParkedTaskNamesExplicitResume(t *testing.T) {
	deadlocked := deadlockedReviewTask("task-deadlocked")
	program := NewProgram(nil, "test", 0)
	resumed := 0
	program.task.Current = func() (TaskResume, bool) { return deadlocked, true }
	program.task.ListResumable = func() []TaskResume { return []TaskResume{deadlocked} }
	program.task.ResumeTask = func(string) TaskProjection {
		resumed++
		return TaskProjection{ID: deadlocked.ID, Status: "RUNNING", Objective: deadlocked.Objective}
	}
	program.lastParkedTaskID = deadlocked.ID

	program.executeTurn("continue", "", 1, false)
	drainProgram(program)
	if resumed != 0 {
		t.Fatalf("continue resumed the deadlocked task %d time(s), want 0", resumed)
	}
	found := false
	wantResume := "/task resume " + shortTaskID(deadlocked.ID)
	for _, entry := range program.state.Entries {
		if entry.Kind == EntryNotice && strings.Contains(entry.Notice, wantResume) {
			found = true
		}
	}
	if !found {
		t.Fatalf("continue refusal did not name /task resume:\n%+v", program.state.Entries)
	}

	// Explicit /task resume is the operator decision that re-attaches it.
	program.chooseTask(PickerItem{Value: deadlocked.ID})
	if resumed != 1 {
		t.Fatalf("explicit resume calls = %d, want 1", resumed)
	}
}
