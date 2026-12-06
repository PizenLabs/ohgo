package task

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/workspace"
)

func TestMarkUndoneClosesAnArchivedReview(t *testing.T) {
	root := t.TempDir()
	controller := NewController(NewStore(root), nil)
	started, err := controller.Begin(workspace.BuildIntentContract("change the theme and verify it"), nil)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if _, err := controller.NeedsReview("the change was not verified"); err != nil {
		t.Fatalf("NeedsReview: %v", err)
	}
	if _, _, err := controller.Detach(); err != nil {
		t.Fatalf("Detach: %v", err)
	}

	undone, err := controller.MarkUndone(started.ID, "workspace changes undone")
	if err != nil {
		t.Fatalf("MarkUndone: %v", err)
	}
	if undone.Status != StatusUndone {
		t.Fatalf("status = %s, want UNDONE", undone.Status)
	}
	if undone.ObjectiveState() != ObjectiveUndone {
		t.Fatalf("objective = %s, want UNDONE", undone.ObjectiveState())
	}
	if undone.ReviewReason != "" || undone.ReviewIssues != nil || undone.Conclusion != nil {
		t.Fatalf("stale review facts survived undo: %+v", undone)
	}
	resumable, err := controller.ListResumable()
	if err != nil {
		t.Fatalf("ListResumable: %v", err)
	}
	for _, candidate := range resumable {
		if candidate.ID == started.ID {
			t.Fatal("an undone task remained resumable")
		}
	}

	// A fresh controller sees the same terminal state and cannot resume it.
	reopened := NewController(NewStore(root), nil)
	if _, _, err := reopened.Restore(); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	archived, err := reopened.ArchivedTasks()
	if err != nil {
		t.Fatalf("ArchivedTasks: %v", err)
	}
	found := false
	for _, candidate := range archived {
		if candidate.ID != started.ID {
			continue
		}
		found = true
		if candidate.Status != StatusUndone || candidate.ObjectiveState() != ObjectiveUndone {
			t.Fatalf("archived task = %s/%s, want UNDONE/UNDONE", candidate.Status, candidate.ObjectiveState())
		}
	}
	if !found {
		t.Fatal("the archived task disappeared")
	}
	if _, err := reopened.ResumeTask(started.ID); err == nil || !strings.Contains(err.Error(), "no resumable task") {
		t.Fatalf("ResumeTask on UNDONE = %v, want no resumable task", err)
	}
}

func TestMarkUndoneClearsACompletedClaim(t *testing.T) {
	controller := NewController(NewStore(t.TempDir()), nil)
	started, err := controller.Begin(workspace.BuildIntentContract("change the theme"), nil)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if _, err := controller.Complete(); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	undone, err := controller.MarkUndone(started.ID, "workspace changes undone")
	if err != nil {
		t.Fatalf("MarkUndone: %v", err)
	}
	if undone.Status != StatusUndone || undone.Completion != nil {
		t.Fatalf("completed task after undo = %s completion=%v", undone.Status, undone.Completion)
	}
}
