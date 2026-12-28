package agent

import (
	"context"
	"testing"

	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

type runStateProbeTool struct {
	stubTool
	resets int
}

func (t *runStateProbeTool) ResetRunState() { t.resets++ }

// A delegated child that inherits the parent's tool instances must not clear
// shared run-scoped state at Run start. In production that state is the active
// workspace transaction pointer; clearing it let a child direct edit land on
// the host while the parent's shadow transaction was still open.
func TestSubagentInheritedToolsPreserveRunState(t *testing.T) {
	probe := &runStateProbeTool{stubTool: stubTool{name: "read"}}
	parent := Config{
		Model:  ai.Model{ID: "m", Provider: "p", ContextWindow: 100_000},
		Stream: aiTextStream("delegated answer"),
		Tools:  []Tool{probe},
	}
	if _, err := RunSubagent(context.Background(), parent, SubagentSpec{
		Task:   "inspect the change",
		System: []ai.SystemPromptBlock{{Text: "child"}},
	}); err != nil {
		t.Fatalf("RunSubagent: %v", err)
	}
	if probe.resets != 0 {
		t.Fatalf("inherited child reset shared run state %d time(s), want 0", probe.resets)
	}

	loop, err := New(parent)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := loop.Run(context.Background(), []Message{UserMessage{Text: "inspect the change"}}); err != nil {
		t.Fatalf("top-level Run: %v", err)
	}
	if probe.resets != 1 {
		t.Fatalf("top-level run reset state %d time(s), want 1", probe.resets)
	}
}
