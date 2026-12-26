package agent

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
)

func readCall(id string) ai.AssistantMessage {
	return toolCallMessage(ai.ToolCall{ID: id, Name: "read", Arguments: map[string]any{"value": "a.go"}})
}

// Replayed observations do not move the evidence frontier. Three consecutive
// turns of reused results close the action surface and force the final answer
// instead of letting a model repeat the same call until the turn grant ends.
func TestReusedToolTurnsCloseSurfaceAfterNoProgress(t *testing.T) {
	tool := newScriptedTool("read", "file contents")
	var mu sync.Mutex
	offered := make([][]string, 0, 5)
	messages := make([]ai.AssistantMessage, 0, 14)
	for i := 1; i <= 13; i++ {
		messages = append(messages, readCall(fmt.Sprintf("read-%d", i)))
	}
	messages = append(messages, textMessage("done from the observed file."))
	streamFn, _ := scriptedStream(messages...)
	base := streamFn
	streamFn = func(ctx context.Context, req ai.Request) (*ai.Stream, error) {
		names := make([]string, 0, len(req.Tools))
		for _, spec := range req.Tools {
			names = append(names, spec.Name)
		}
		mu.Lock()
		offered = append(offered, names)
		mu.Unlock()
		return base(ctx, req)
	}
	loop, err := New(Config{
		Model:             catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream:            streamFn,
		Tools:             []Tool{tool},
		MaxTurns:          20,
		NoProgressRequest: "stop repeating; answer or change strategy",
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "read the file"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := len(tool.invoked()); got != 1 {
		t.Fatalf("read executions = %d, want the initial observation only", got)
	}
	if len(turns) != 14 {
		t.Fatalf("turns = %d, want thirteen tool turns plus the forced answer", len(turns))
	}
	if len(offered) != 14 {
		t.Fatalf("provider requests = %d, want 14", len(offered))
	}
	if len(offered[1]) == 0 {
		t.Fatal("the first reused observation closed the surface too early")
	}
	if len(offered[13]) != 0 {
		t.Fatalf("tools offered after no-progress threshold = %v, want none", offered[13])
	}
	for i := 1; i <= 12; i++ {
		if !turns[i].Results[0].Result.Reused {
			t.Fatalf("turn %d result was not the reused observation: %+v", i, turns[i].Results[0].Result)
		}
	}
}
