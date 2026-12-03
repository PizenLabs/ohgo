package agent_test

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// A conversational projection is a view of one request. The loop swaps the
// minimal chat prompt in, keeps the coding prompt for later requests, withholds
// the tool block, and omits reasoning: hidden thinking on a one-sentence reply
// buys output tokens and latency without work to reason about.
func TestConversationalProjectionUsesChatPromptAndNoReasoning(t *testing.T) {
	var requests atomic.Int64
	var got ai.Request
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(_ context.Context, req ai.Request) (*ai.Stream, error) {
			requests.Add(1)
			got = req
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content:    []ai.ContentBlock{ai.TextContent{Text: "Hello."}},
				StopReason: ai.StopEndTurn,
			}), nil
		},
		Tools: []agent.Tool{evidenceReadTool{}},
		Project: func(agent.ProjectionRequest) agent.ProjectionResult {
			return agent.ProjectionResult{
				Tools:  []agent.Tool{},
				Report: agent.ProjectionReport{Conversational: true, Stage: "answer"},
			}
		},
		ChatSystem:      []ai.SystemPromptBlock{{Text: "chat prompt", Cache: true}},
		Reasoning:       true,
		ReasoningEffort: "high",
		Authorize:       allowRead{},
		MaxTurns:        4,
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}

	turns, err := loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: "hello"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("provider requests = %d, want the conversation answered in one", got)
	}
	if len(got.Tools) != 0 {
		t.Fatalf("request offered %d tools, want none", len(got.Tools))
	}
	if len(got.System) != 1 || got.System[0].Text != "chat prompt" {
		t.Fatalf("system blocks = %+v, want the chat prompt", got.System)
	}
	if got.Reasoning || got.ReasoningEffort != "" {
		t.Fatalf("reasoning = %v/%q, want disabled", got.Reasoning, got.ReasoningEffort)
	}
	if len(turns) != 1 || turns[0].Answer != agent.AnswerCommitted {
		t.Fatalf("turns = %+v, want one committed answer", turns)
	}
}
