package task

import (
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// Token usage belongs to the task that spent it, not to the session ledger.
// Starting a second task must not inherit the first task's tokens, and the
// per-task ledger must survive a checkpoint round trip.
func TestTaskUsageIsPerTaskAndPersists(t *testing.T) {
	root := t.TempDir()
	controller := NewController(NewStore(root), nil)
	first, err := controller.Begin(testIntent("investigate the first component"), nil)
	if err != nil {
		t.Fatalf("Begin first: %v", err)
	}
	controller.ObserveTurns([]agent.Turn{
		{Assistant: ai.AssistantMessage{Usage: ai.Usage{Input: 100, Output: 20, Total: 120}}},
		{Assistant: ai.AssistantMessage{Usage: ai.Usage{Input: 50, Output: 10, Total: 60}}},
	})
	current, ok := controller.Current()
	if !ok || current.Usage.Input != 150 || current.Usage.Output != 30 || current.Usage.Turns != 2 {
		t.Fatalf("first task usage = %+v (active=%v), want 150/30 over 2 turns", current.Usage, ok)
	}
	if _, err := controller.NeedsReview("investigation review"); err != nil {
		t.Fatalf("NeedsReview: %v", err)
	}
	snap, err := NewStore(root).Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if snap.Progress.Usage.Input != 150 || snap.Progress.Usage.Output != 30 {
		t.Fatalf("checkpoint usage = %+v, want 150/30", snap.Progress.Usage)
	}

	restored := NewController(NewStore(root), nil)
	if _, found, err := restored.Restore(); err != nil || !found {
		t.Fatalf("Restore: found=%v err=%v", found, err)
	}
	resumable, err := restored.ListResumable()
	if err != nil {
		t.Fatalf("ListResumable: %v", err)
	}
	var recovered *Task
	for i := range resumable {
		if resumable[i].ID == first.ID {
			recovered = &resumable[i]
			break
		}
	}
	if recovered == nil || recovered.Usage.Input != 150 || recovered.Usage.Output != 30 {
		t.Fatalf("restored task usage = %+v (found=%v), want 150/30", recovered, recovered != nil)
	}

	if _, _, err := restored.Detach(); err != nil {
		t.Fatalf("Detach: %v", err)
	}
	second, err := restored.Begin(testIntent("investigate the second component"), nil)
	if err != nil {
		t.Fatalf("Begin second: %v", err)
	}
	restored.ObserveTurns([]agent.Turn{
		{Assistant: ai.AssistantMessage{Usage: ai.Usage{Input: 70, Output: 5, Total: 75}}},
	})
	second, ok = restored.Current()
	if !ok || second.ID == first.ID {
		t.Fatalf("second task = %+v (active=%v), want a distinct task", second, ok)
	}
	if second.Usage.Input != 70 || second.Usage.Output != 5 || second.Usage.Turns != 1 {
		t.Fatalf("second task usage = %+v, want 70/5 over 1 turn (not session-cumulative)", second.Usage)
	}
}
