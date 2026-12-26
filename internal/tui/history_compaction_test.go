package tui

import (
	"context"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/jsonschema"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

type largeObservationTool struct{ text string }

func (t *largeObservationTool) Name() string        { return "read" }
func (t *largeObservationTool) Description() string { return "test read" }
func (t *largeObservationTool) Parameters() *jsonschema.Schema {
	return jsonschema.MustCompile([]byte(`{"type":"object","properties":{"value":{"type":"string"}}}`))
}
func (t *largeObservationTool) Approval() agent.Approval      { return agent.Approval{Tier: agent.TierRead} }
func (t *largeObservationTool) Exclusive(map[string]any) bool { return false }
func (t *largeObservationTool) Execute(agent.Context, map[string]any) agent.Result {
	return agent.Result{Text: t.text}
}

// The full-screen host shares the prompt-boundary compaction contract with the
// plain REPL: a follow-up prompt does not replay an earlier raw tool payload.
func TestTUICompactsPriorToolResultsBetweenPrompts(t *testing.T) {
	large := strings.Repeat("tool output line\n", 200)
	stream := &recordingStream{script: []ai.AssistantMessage{
		{Content: []ai.ContentBlock{ai.ToolCall{ID: "read-1", Name: "read", Arguments: map[string]any{"value": "x"}}}, StopReason: ai.StopToolUse},
		{Content: []ai.ContentBlock{ai.TextContent{Text: "first answer"}}, StopReason: ai.StopEndTurn},
		{Content: []ai.ContentBlock{ai.TextContent{Text: "second answer"}}, StopReason: ai.StopEndTurn},
	}}
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p", ContextWindow: 128000},
		Stream: func(ctx context.Context, req ai.Request) (*ai.Stream, error) {
			stream.record(req)
			return ai.NewCompletedStream(stream.next()), nil
		},
		Tools: []agent.Tool{&largeObservationTool{text: large}},
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	program := NewProgram(loop, t.TempDir(), 0)
	program.runTurn("read big")
	if stream.count() < 2 {
		t.Fatalf("first prompt requests = %d, want the tool turn and its answer", stream.count())
	}
	program.runTurn("what did it say?")

	messages := stream.messagesAt(stream.count() - 1)
	var parts []string
	for _, message := range messages {
		switch typed := message.(type) {
		case ai.UserMessage:
			parts = append(parts, typed.Text())
		case ai.AssistantMessage:
			parts = append(parts, typed.Text())
		case ai.ToolResultMessage:
			parts = append(parts, typed.Text())
		case ai.RuntimeStateMessage:
			parts = append(parts, typed.Text)
		}
	}
	joined := strings.Join(parts, "\n")
	if !strings.Contains(joined, "[prior tool result compacted:") {
		t.Fatalf("second prompt did not carry the compacted observation: %s", joined)
	}
	if strings.Count(joined, "tool output line") > 20 {
		t.Fatalf("second prompt replayed the raw tool payload: count=%d", strings.Count(joined, "tool output line"))
	}
}
