package tui

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/continuity/task"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
)

// A short follow-up with a trailing urgency word still refers to the paused
// task's own result. It must attach, not start a new objective that the
// completion contract immediately has to reject.
func TestTrailingDirectiveFollowUpAttachesToPausedTask(t *testing.T) {
	for _, text := range []string{"fix it now", "do it please", "continue right now", "fix it"} {
		current := TaskResume{
			ID:          "task-1",
			Status:      string(task.StatusPaused),
			HasContract: true,
			Contract: contract.IntentContract{
				Kind:      contract.ObjectiveMutation,
				Objective: "change the documentation path to /docs",
			},
		}
		decision, owned := taskTurnDecision(current, text, "build", workspace.BuildIntentContract(text))
		if !owned {
			t.Fatalf("%q did not attach to the paused task", text)
		}
		switch decision {
		case "TASK_FOLLOW_UP", "EXPLICIT_RESUME":
		default:
			t.Fatalf("%q decision = %q, want a continuation", text, decision)
		}
	}
}

// Several paused tasks leave a bare continuation without an unambiguous
// referent. The user gets the explicit resume choices instead of a stub task
// that fails target validation.
func TestAmbiguousContinuationOffersExplicitResumeChoices(t *testing.T) {
	p := &Program{}
	p.task.ListResumable = func() []TaskResume {
		return []TaskResume{
			{
				ID: "task-aaaa1111", Status: string(task.StatusNeedsReview), HasContract: true,
				Contract: contract.IntentContract{Kind: contract.ObjectiveMutation, Objective: "redesign the docs page"},
			},
			{
				ID: "task-bbbb2222", Status: string(task.StatusPaused), HasContract: true,
				Contract: contract.IntentContract{Kind: contract.ObjectiveMutation, Objective: "change the info path"},
			},
		}
	}
	notice := p.ambiguousResumeNotice("fix it", "build")
	if notice == "" {
		t.Fatal("two matching paused tasks produced no resume confirmation")
	}
	for _, want := range []string{"2 resumable tasks", "/task resume task-aaa", "/task resume task-bbb"} {
		if !strings.Contains(notice, want) {
			t.Fatalf("notice = %q, want %q", notice, want)
		}
	}
}

// A single matching task is the ordinary weak-match selection. The notice must
// stay out of the way so the continuation binds instead of asking.
func TestSingleContinuationCandidateNeedsNoConfirmation(t *testing.T) {
	p := &Program{}
	p.task.ListResumable = func() []TaskResume {
		return []TaskResume{{
			ID: "task-aaaa1111", Status: string(task.StatusPaused), HasContract: true,
			Contract: contract.IntentContract{Kind: contract.ObjectiveMutation, Objective: "redesign the docs page"},
		}}
	}
	if notice := p.ambiguousResumeNotice("fix it", "build"); notice != "" {
		t.Fatalf("a single candidate asked for a choice: %q", notice)
	}
}

// Starting a new task clears the previous task's live binding before its
// replacement lands, so the header's review badge cannot describe work the
// session no longer owns.
func TestNewTaskClearDropsThePreviousReviewBinding(t *testing.T) {
	s := New()
	s.Apply(TaskProjected{Projection: TaskProjection{
		ID: "old", Status: string(task.StatusNeedsReview), Objective: "redesign the docs",
		Items: []TaskItem{{State: taskStateActive, Label: "implement"}},
	}})
	if got := DeriveRuntime(s); got != RuntimeReview {
		t.Fatalf("runtime before clear = %s, want review", got)
	}
	s.Apply(TaskCleared{})
	if got := DeriveRuntime(s); got != RuntimeIdle {
		t.Fatalf("runtime after clear = %s, want idle", got)
	}
	if task := latestTaskProjection(&s); task != nil {
		t.Fatalf("clear kept the stale projection: %+v", task)
	}
	s.Apply(TaskProjected{Projection: TaskProjection{
		ID: "new", Status: string(task.StatusRunning), Objective: "change the info path",
		Items: []TaskItem{{State: taskStateActive, Label: "change"}},
	}})
	task := latestTaskProjection(&s)
	if task == nil || task.ID != "new" {
		t.Fatalf("new task binding = %+v, want the new identity", task)
	}
	if got := DeriveRuntime(s); got != RuntimeIdle {
		t.Fatalf("runtime after new task = %s, want idle", got)
	}
}
