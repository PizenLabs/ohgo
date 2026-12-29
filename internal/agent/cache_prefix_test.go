package agent

import (
	"context"
	"testing"

	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

func testPrefixLoop(t *testing.T) *Loop {
	t.Helper()
	loop, err := New(Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content:    []ai.ContentBlock{ai.TextContent{Text: "done"}},
				StopReason: ai.StopEndTurn,
			}), nil
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return loop
}

// A same-session edit/retry/branch replaces an assistant message at an
// existing position. Positional prefix restoration must not silently put the
// old assistant text back on the wire.
func TestFreezePrefixDoesNotOverwriteMutatedAssistantWithinSession(t *testing.T) {
	loop := testPrefixLoop(t)
	user := ai.UserMessage{Content: []ai.ContentBlock{ai.TextContent{Text: "question"}}}
	first := ai.AssistantMessage{Content: []ai.ContentBlock{ai.TextContent{Text: "first answer"}}}
	edited := ai.AssistantMessage{Content: []ai.ContentBlock{ai.TextContent{Text: "edited answer"}}}

	loop.freezePrefix([]ai.Message{user, first}, nil, nil, nil)
	outgoing := []ai.Message{user, edited}
	shape := loop.freezePrefix(outgoing, nil, nil, nil)

	got, ok := outgoing[1].(ai.AssistantMessage)
	if !ok || got.Text() != "edited answer" {
		t.Fatalf("mutated assistant was overwritten: %#v", outgoing[1])
	}
	if shape.Rewrites != 0 {
		t.Fatalf("mutated assistant counted as projector rewrite: %+v", shape)
	}
	if !shape.Rewound {
		t.Fatalf("same-session assistant divergence was not reported as a new baseline: %+v", shape)
	}
}

// Projection elision of a tool result is the one permitted rewrite; the loop
// still restores the bytes first sent so provider caching survives.
func TestFreezePrefixStillRestoresProjectedToolResult(t *testing.T) {
	loop := testPrefixLoop(t)
	user := ai.UserMessage{Content: []ai.ContentBlock{ai.TextContent{Text: "question"}}}
	assistant := ai.AssistantMessage{
		Content:    []ai.ContentBlock{ai.ToolCall{ID: "call-1", Name: "read", Arguments: map[string]any{"path": "a.go"}}},
		StopReason: ai.StopToolUse,
	}
	raw := ai.ToolResultMessage{ToolCallID: "call-1", ToolName: "read", Content: []ai.ContentBlock{ai.TextContent{Text: "raw result"}}}
	elided := ai.ToolResultMessage{ToolCallID: "call-1", ToolName: "read", Content: []ai.ContentBlock{ai.TextContent{Text: "elided result"}}}

	loop.freezePrefix([]ai.Message{user, assistant, raw}, nil, nil, nil)
	outgoing := []ai.Message{user, assistant, elided}
	shape := loop.freezePrefix(outgoing, nil, nil, map[string]bool{"call-1": true})

	got, ok := outgoing[2].(ai.ToolResultMessage)
	if !ok || got.Text() != "raw result" {
		t.Fatalf("projected tool result was not restored: %#v", outgoing[2])
	}
	if shape.Rewrites != 1 || shape.Rewound {
		t.Fatalf("shape = %+v, want one suppressed rewrite without rewind", shape)
	}

	// Without a projector-declared elision, the same position is a mutated
	// result (retry/rewrite) and must not be overwritten.
	loop2 := testPrefixLoop(t)
	loop2.freezePrefix([]ai.Message{user, assistant, raw}, nil, nil, nil)
	mutated := ai.ToolResultMessage{ToolCallID: "call-1", ToolName: "read", Content: []ai.ContentBlock{ai.TextContent{Text: "new result"}}}
	outgoing2 := []ai.Message{user, assistant, mutated}
	shape = loop2.freezePrefix(outgoing2, nil, nil, nil)
	got, ok = outgoing2[2].(ai.ToolResultMessage)
	if !ok || got.Text() != "new result" {
		t.Fatalf("mutated tool result was overwritten: %#v", outgoing2[2])
	}
	if shape.Rewrites != 0 || !shape.Rewound {
		t.Fatalf("shape = %+v, want new baseline without restore", shape)
	}
}
