package tui

import (
	"path/filepath"
	"testing"

	"github.com/PizenLabs/ohgo/internal/continuity/session"
)

// A session's task binding is a boundary fact in that session's append-only
// log. Adopting /new and resuming a task in the new session must detach the
// previous session at its own prefix and bind the task only in the new stream.
func TestSessionTaskBindingFactsFollowSessionBoundaries(t *testing.T) {
	store, err := session.Open(filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatalf("session.Open: %v", err)
	}
	defer func() { _ = store.Close() }()

	first, err := store.CreateWith(session.CreateOptions{Cwd: t.TempDir(), Model: "p/m"})
	if err != nil {
		t.Fatalf("CreateWith first: %v", err)
	}
	second, err := store.CreateWith(session.CreateOptions{Cwd: t.TempDir(), Model: "p/m"})
	if err != nil {
		t.Fatalf("CreateWith second: %v", err)
	}
	p := NewProgram(nil, "test", 0)
	p.SetSessionActions(SessionActions{
		BindTask: func(id int64, taskID string) error {
			_, err := store.BindTask(id, taskID)
			return err
		},
		DetachTask: func(id int64) error {
			_, err := store.DetachTask(id)
			return err
		},
	})

	p.adoptSession(&first, OpenedSession{})
	p.recordTaskBinding("task-a")
	got, err := store.Get(first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.TaskID != "task-a" || got.TaskEpoch != 1 {
		t.Fatalf("first session binding = (%q,%d), want task-a epoch 1", got.TaskID, got.TaskEpoch)
	}
	firstFactCount := len(mustFacts(t, store, first.ID))

	// /new adopts the second session: the first session's binding is detached
	// as its own fact, and the fresh session starts empty.
	p.adoptSession(&second, OpenedSession{})
	gotFirst, err := store.Get(first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotFirst.TaskID != "" || gotFirst.TaskEpoch != 2 {
		t.Fatalf("first session after /new binding = (%q,%d), want detached epoch 2", gotFirst.TaskID, gotFirst.TaskEpoch)
	}
	gotSecond, err := store.Get(second.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotSecond.TaskID != "" {
		t.Fatalf("new session inherited a task binding: %q", gotSecond.TaskID)
	}

	// /task resume in the new session binds the task there only; the prior
	// session's prefix and binding state are untouched.
	p.recordTaskBinding("task-b")
	gotSecond, err = store.Get(second.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotSecond.TaskID != "task-b" || gotSecond.TaskEpoch != 1 {
		t.Fatalf("new session binding = (%q,%d), want task-b epoch 1", gotSecond.TaskID, gotSecond.TaskEpoch)
	}
	if firstAfter := mustFacts(t, store, first.ID); len(firstAfter) != firstFactCount+1 {
		t.Fatalf("first session facts = %d, want %d (only its own detach)", len(firstAfter), firstFactCount+1)
	}

	p.ClearTask()
	gotSecond, err = store.Get(second.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotSecond.TaskID != "" || gotSecond.TaskEpoch != 2 {
		t.Fatalf("cleared session binding = (%q,%d), want detached epoch 2", gotSecond.TaskID, gotSecond.TaskEpoch)
	}
	if _, report, err := store.Reconcile(first.ID); err != nil || report.Repaired {
		t.Fatalf("first session reconcile = %+v, err %v; want clean", report, err)
	}
	if _, report, err := store.Reconcile(second.ID); err != nil || report.Repaired {
		t.Fatalf("second session reconcile = %+v, err %v; want clean", report, err)
	}
}

func mustFacts(t *testing.T, store *session.Store, id int64) []session.Fact {
	t.Helper()
	facts, err := store.Facts(id)
	if err != nil {
		t.Fatalf("Facts(%d): %v", id, err)
	}
	return facts
}
