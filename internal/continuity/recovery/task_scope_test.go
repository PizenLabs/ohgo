package recovery

import (
	"context"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
)

// editTask publishes one edit under a durable task identity.
func (h *testHarness) editTask(taskID string, fn func()) {
	h.t.Helper()
	txn, err := h.ctrl.BeginEdit(context.Background(), agent.EditBoundary{TaskID: taskID, Tools: []string{"write"}})
	if err != nil {
		h.t.Fatalf("begin task edit: %v", err)
	}
	fn()
	h.commit(txn)
}

// A task may span several mutating runs. Undo and redo move the whole task
// boundary, not just its last edit, while keeping the next task independent.
func TestUndoRedoMovesOneTaskBoundaryAtATime(t *testing.T) {
	h := newHarness(t, 1)
	h.write("a.go", "v0\n")
	h.write("b.go", "b0\n")

	h.editTask("task-1", func() { h.write("a.go", "v1\n") })
	h.editTask("task-1", func() { h.write("a.go", "v2\n") })
	h.editTask("task-2", func() { h.write("b.go", "b2\n") })

	result := h.ctrl.Undo(context.Background())
	if !result.Verified() {
		t.Fatalf("undo task 2: %s %s", result.State, result.Reason)
	}
	if result.TaskID != "task-2" {
		t.Fatalf("undo task = %q, want task-2", result.TaskID)
	}
	if got := h.read("b.go"); got != "b0\n" {
		t.Fatalf("task 2 undo left b.go = %q", got)
	}
	if got := h.read("a.go"); got != "v2\n" {
		t.Fatalf("task 2 undo touched task 1: %q", got)
	}

	result = h.ctrl.Undo(context.Background())
	if !result.Verified() {
		t.Fatalf("undo task 1: %s %s", result.State, result.Reason)
	}
	if result.TaskID != "task-1" {
		t.Fatalf("undo task = %q, want task-1", result.TaskID)
	}
	if got := h.read("a.go"); got != "v0\n" {
		t.Fatalf("task 1 undo left a.go = %q, want both edits reverted", got)
	}
	if got := h.read("b.go"); got != "b0\n" {
		t.Fatalf("task 1 undo touched task 2: %q", got)
	}

	result = h.ctrl.Redo(context.Background())
	if !result.Verified() || result.TaskID != "task-1" {
		t.Fatalf("redo task 1 = %s %s task=%q", result.State, result.Reason, result.TaskID)
	}
	if got := h.read("a.go"); got != "v2\n" {
		t.Fatalf("task 1 redo = %q, want the task's final value", got)
	}
	result = h.ctrl.Redo(context.Background())
	if !result.Verified() || result.TaskID != "task-2" {
		t.Fatalf("redo task 2 = %s %s task=%q", result.State, result.Reason, result.TaskID)
	}
	if got := h.read("b.go"); got != "b2\n" {
		t.Fatalf("task 2 redo = %q", got)
	}
}

// A manual edit after the task's final state must block the whole-task undo.
func TestTaskUndoBlocksOnManualWorkspaceChange(t *testing.T) {
	h := newHarness(t, 1)
	h.write("a.go", "base\n")
	h.editTask("task-1", func() { h.write("a.go", "agent\n") })
	h.write("user.txt", "mine\n")

	result := h.ctrl.Undo(context.Background())
	if result.State != StateBlocked {
		t.Fatalf("state = %s, want BLOCKED", result.State)
	}
	if result.TaskID != "task-1" {
		t.Fatalf("blocked task = %q, want task-1", result.TaskID)
	}
	if got := h.read("a.go"); got != "agent\n" {
		t.Fatalf("undo overwrote the agent state despite blocking: %q", got)
	}
	if got := h.read("user.txt"); got != "mine\n" {
		t.Fatalf("user change was touched: %q", got)
	}
}
