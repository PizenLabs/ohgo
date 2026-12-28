package task

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
)

// A vague mutation request records a non-blocking task-creation advisory at
// Begin, persists it across a checkpoint, and clears it when a verified
// in-scope change completes the task.
func TestTaskSpecAdvisoryPersistsAndClearsOnVerifiedCompletion(t *testing.T) {
	root := t.TempDir()
	store := NewStore(root)
	controller := NewController(store, nil)
	controller.SetRoleSource(func() workspace.Workspace { return workspace.Build })
	intent := workspace.BuildIntentContract("Update the code to be more robust.")
	if intent.Kind != contract.ObjectiveMutation || !intent.Ambiguous {
		t.Fatalf("intent = %+v, want an ambiguous mutation contract", intent)
	}
	begun, err := controller.Begin(intent, nil)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if !strings.Contains(begun.SpecAdvisory, "verifiable target") {
		t.Fatalf("spec advisory = %q, want the missing acceptance criteria hint", begun.SpecAdvisory)
	}

	restored, found, err := NewController(store, nil).Restore()
	if err != nil || !found {
		t.Fatalf("Restore = found:%v err:%v", found, err)
	}
	if restored.SpecAdvisory != begun.SpecAdvisory {
		t.Fatalf("restored spec advisory = %q, want %q", restored.SpecAdvisory, begun.SpecAdvisory)
	}

	controller.ObserveTurns([]agent.Turn{{Results: []agent.ToolOutcome{
		{
			ToolName: "edit",
			Result: agent.Result{
				Text: "edited", Mutates: true,
				Details: map[string]any{"path": "note.txt"},
			},
		},
		{
			ToolName: "bash",
			Result: agent.Result{
				Text: "ok", Verifies: true,
				Verification: &agent.VerificationEvidence{
					Command: "go test ./...", Check: contract.CheckAny,
					Scopes: []agent.VerificationScope{{All: true}},
				},
			},
		},
	}}})
	completed, err := controller.CompleteWithEvidence(CompletionEvidence{Complete: true, Answered: true})
	if err != nil {
		t.Fatalf("CompleteWithEvidence: %v", err)
	}
	if completed.Status != StatusCompleted {
		t.Fatalf("status = %s, want COMPLETED", completed.Status)
	}
	if completed.SpecAdvisory != "" {
		t.Fatalf("completed task retained spec advisory %q", completed.SpecAdvisory)
	}
}

// A checkpoint written before the optional spec advisory field existed still
// loads with the rest of its task state intact.
func TestLegacyCheckpointWithoutSpecAdvisoryLoads(t *testing.T) {
	store := NewStore(t.TempDir())
	legacy := Task{
		ID:        "legacy-task",
		Status:    StatusPaused,
		Objective: "explain the project",
		Contract: &contract.IntentContract{
			Objective: "explain the project",
			Kind:      contract.ObjectiveInformational,
		},
		UpdatedAt: time.Now().UTC(),
	}
	if err := store.Save(legacy); err != nil {
		t.Fatalf("Save: %v", err)
	}
	data, err := os.ReadFile(store.ProgressPath())
	if err != nil {
		t.Fatalf("read checkpoint: %v", err)
	}
	if strings.Contains(string(data), "specAdvisory") {
		t.Fatalf("legacy checkpoint unexpectedly carried specAdvisory: %s", data)
	}
	restored, found, err := NewController(store, nil).Restore()
	if err != nil || !found {
		t.Fatalf("Restore = found:%v err:%v", found, err)
	}
	if restored.ID != legacy.ID || restored.Status != StatusPaused || restored.SpecAdvisory != "" {
		t.Fatalf("restored = %+v, want legacy task intact with no advisory", restored)
	}
}
