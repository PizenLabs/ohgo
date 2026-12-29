package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/continuity/recovery"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// Two consecutive invalid_mutation failures on the same target produce a
// verifiable recovery snapshot through the real loop, real edit tool, and real
// recovery store.
func TestMutationRetryFailureCheckpointsRecoverableSnapshot(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "game.js")
	original := "function boot() {\n  run();\n}\nboot();\n"
	if err := os.WriteFile(target, []byte(original), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	store, err := recovery.Open(filepath.Join(t.TempDir(), "recovery.db"))
	if err != nil {
		t.Fatalf("recovery.Open: %v", err)
	}
	defer func() { _ = store.Close() }()
	scope, err := recovery.NewScope(11, root)
	if err != nil {
		t.Fatalf("NewScope: %v", err)
	}
	controller, err := store.Controller(scope)
	if err != nil {
		t.Fatalf("Controller: %v", err)
	}

	badEdit := ai.AssistantMessage{
		Content: []ai.ContentBlock{ai.ToolCall{
			ID: "edit-bad", Name: "edit",
			Arguments: map[string]any{
				"path":       "game.js",
				"old_string": "function missing() {}",
				"new_string": "function present() {}",
			},
		}},
		StopReason: ai.StopToolUse,
	}
	var requests int
	loop, err := agent.New(agent.Config{
		Model:    ai.Model{ID: "weak", Provider: "openrouter"},
		Tools:    []agent.Tool{tools.NewEditTool(root)},
		MaxTurns: 6,
		Journal:  controller,
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			requests++
			if requests <= 2 {
				return ai.NewCompletedStream(badEdit), nil
			}
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content:    []ai.ContentBlock{ai.TextContent{Text: "the anchor could not be found"}},
				StopReason: ai.StopEndTurn,
			}), nil
		},
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	_, _ = loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: "fix game.js"}})

	snapshots, err := store.MutationSnapshots(scope, 10)
	if err != nil {
		t.Fatalf("MutationSnapshots: %v", err)
	}
	if len(snapshots) != 1 {
		t.Fatalf("mutation snapshots = %+v, want one after two same-target failures", snapshots)
	}
	snap := snapshots[0]
	if !strings.Contains(snap.Target, "game.js") || snap.Failures != agent.MutationFailureSnapshotThreshold {
		t.Fatalf("snapshot metadata = %+v", snap)
	}
	if _, err := store.VerifyMutationSnapshot(scope, snap.ID); err != nil {
		t.Fatalf("VerifyMutationSnapshot: %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != original {
		t.Fatalf("file changed after refused edits: %q (err=%v)", got, err)
	}
}
