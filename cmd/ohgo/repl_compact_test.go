package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// A plain-REPL /compact must reconstruct from durable task state, not silently
// fall back to a semantic summary while a durable checkpoint is available.
func TestReplCompactUsesDurableTaskProjection(t *testing.T) {
	root := t.TempDir()
	host := newHeadlessTaskHost(root, nil, func() workspace.Workspace { return workspace.Build })
	objective := "Implement shift-space support in src/tui"
	intent := contract.IntentContract{
		Objective: objective,
		Kind:      contract.ObjectiveMutation,
		Targets:   []contract.Target{{Kind: contract.TargetPath, Value: "src/tui/tui.go"}},
	}
	if _, err := host.controller.Begin(intent, nil); err != nil {
		t.Fatalf("task begin: %v", err)
	}
	if blocks := host.controller.Context(); len(blocks) == 0 {
		t.Fatal("task controller produced no durable blocks for compaction")
	}

	var history []agent.Message
	for i := range 30 {
		id := fmt.Sprintf("c%d", i)
		history = append(history, agent.UserMessage{Text: strings.Repeat("explore ", 400)})
		history = append(history, agent.AssistantMessage{Message: ai.AssistantMessage{
			Content: []ai.ContentBlock{ai.ToolCall{ID: id, Name: "read", Arguments: map[string]any{"path": "src/tui/tui.go"}}},
		}})
		history = append(history, agent.ToolResultMessage{
			ToolCallID: id, ToolName: "read",
			Content: ai.TextBlocks(strings.Repeat("source line\n", 200)),
		})
	}

	h := &harness{
		root:      root,
		model:     ai.Model{Provider: "test", ID: "test", ContextWindow: 32768},
		workspace: "BUILD",
		tasks:     host,
	}
	var out strings.Builder
	if err := repl(h, &out, strings.NewReader("/compact\n/quit\n"), history); err != nil {
		t.Fatalf("repl: %v", err)
	}
	text := out.String()
	for _, want := range []string{
		"Context compacted",
		"Task state preserved",
		"Conversation context rebuilt from task state",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("compact output missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "reduced continuity") ||
		strings.Contains(text, "semantic summary was used") {
		t.Fatalf("plain REPL compact degraded despite durable task state:\n%s", text)
	}

	data, err := os.ReadFile(filepath.Join(root, ".ohgo", "task.md"))
	if err != nil {
		t.Fatalf("task.md lost after compaction: %v", err)
	}
	if !strings.Contains(string(data), objective) {
		t.Fatalf("task.md lost the objective after compaction:\n%s", data)
	}
	if _, err := os.Stat(filepath.Join(root, ".ohgo", "progress.json")); err != nil {
		t.Fatalf("progress.json lost after compaction: %v", err)
	}
}
