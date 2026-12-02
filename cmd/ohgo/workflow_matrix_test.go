package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/continuity/ledger"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
)

// TestLongTaskLedgerHoldsThirtyActions is the deterministic long-task check:
// thirty real tool calls cross the production gate and every one leaves a
// joinable decision/result pair. It is not a model-quality benchmark, but it
// bounds the runtime path that a live long-task run depends on.
func TestLongTaskLedgerHoldsThirtyActions(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 30; i++ {
		path := filepath.Join(root, fmt.Sprintf("file-%02d.txt", i))
		if err := os.WriteFile(path, []byte(fmt.Sprintf("contents %d\n", i)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	messages := make([]ai.AssistantMessage, 0, 31)
	for i := 0; i < 30; i++ {
		messages = append(messages, ai.AssistantMessage{
			Content: []ai.ContentBlock{ai.ToolCall{
				ID:        fmt.Sprintf("read-%02d", i),
				Name:      "read",
				Arguments: map[string]any{"path": fmt.Sprintf("file-%02d.txt", i)},
			}},
			StopReason: ai.StopToolUse,
		})
	}
	messages = append(messages, ai.AssistantMessage{
		Content:    []ai.ContentBlock{ai.TextContent{Text: "read all files"}},
		StopReason: ai.StopEndTurn,
	})

	opts := options{root: root, settings: config.Default()}
	opts.setAuthority(workspace.Ask)
	gate := opts.newSecurityGate(nil)
	store, err := ledger.Open(filepath.Join(root, ".ohgo", ledger.FileName))
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}
	gate.SetLedger(store)

	loop, err := agent.New(agent.Config{
		Model:     catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream:    scriptedCompletionStream(messages...),
		Tools:     []agent.Tool{tools.NewReadTool(root)},
		Authorize: gate,
		MaxTurns:  40,
		OnTurn:    gate.RecordTurn,
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	turns, err := loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: "read the files"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(turns) < 30 {
		t.Fatalf("turns = %d, want the full long-task sequence", len(turns))
	}
	records, err := store.Read(0)
	if err != nil {
		t.Fatalf("read ledger: %v", err)
	}
	decisions, results := 0, 0
	for _, record := range records {
		switch record.Stage {
		case ledger.StageDecision:
			decisions++
		case ledger.StageResult:
			results++
		}
	}
	if decisions != 30 || results != 30 {
		t.Fatalf("ledger decisions=%d results=%d, want 30/30", decisions, results)
	}
}
