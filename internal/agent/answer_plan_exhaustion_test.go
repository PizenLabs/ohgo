package agent_test

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	exectools "github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// The pre-prose plan is a bounded preflight. Once its attempt window is spent,
// the plan tool must leave the surface so a refused control observation cannot
// keep resetting the run: the ordinary publication review owns the answer from
// that point. Re-offering it let a host without a projector spend the rest of
// its turn grant resubmitting the same refused plan.
func TestPlanToolIsWithdrawnAfterItsAttemptWindow(t *testing.T) {
	script := []ai.AssistantMessage{
		planRefusalMessage("plan-1"),
		planToolCallMessage(ai.ToolCall{ID: "read-1", Name: "read", Arguments: map[string]any{"path": "README.md"}}),
		planRefusalMessage("plan-2"),
		planToolCallMessage(ai.ToolCall{ID: "read-2", Name: "read", Arguments: map[string]any{"path": "main.go"}}),
		planRefusalMessage("plan-3"),
		planToolCallMessage(ai.ToolCall{ID: "read-3", Name: "read", Arguments: map[string]any{"path": "go.mod"}}),
		planAnswerMessage("done"),
	}
	var requests atomic.Int64
	planOffered := map[int]bool{}
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(_ context.Context, req ai.Request) (*ai.Stream, error) {
			index := int(requests.Add(1)) - 1
			if index >= len(script) {
				t.Fatalf("provider request %d exceeded the script", index+1)
			}
			for _, tool := range req.Tools {
				if tool.Name == agent.AnswerPlanToolName {
					planOffered[index] = true
				}
			}
			return ai.NewCompletedStream(script[index]), nil
		},
		Tools: []agent.Tool{
			evidenceReadTool{},
			exectools.NewPrepareAnswerTool(),
		},
		Authorize:                 allowRead{},
		MaxTurns:                  12,
		AnswerPlanRequest:         "Call prepare_answer before writing the answer.",
		AnswerPlanEvidenceRequest: "Read the missing evidence.",
		CompletionReviewRequest:   "Runtime completion review: {{reason}}.",
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	loop.SetAnswerPlanReview(func([]agent.Turn, agent.AnswerPlan) []contract.GroundingIssue {
		return []contract.GroundingIssue{{
			Code:        "unsupported_line_count",
			Detail:      "the run never measured a line count",
			Claim:       "The project has about 368 lines.",
			Category:    "line_count",
			Requirement: "an observed line count",
			Action:      "read the file or remove the count",
		}}
	})
	loop.SetAnswerReview(func([]agent.Turn, string) string { return "" })

	turns, err := loop.Run(context.Background(), []agent.Message{
		agent.UserMessage{Text: "summarize this project"},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if requests.Load() != int64(len(script)) {
		t.Fatalf("provider requests = %d, want %d", requests.Load(), len(script))
	}
	if !planOffered[0] {
		t.Fatal("the first request did not offer the plan tool")
	}
	// Requests 0, 2, and 4 are the three audited attempts; the evidence
	// requests between them withhold the plan by design.
	for _, index := range []int{5, 6} {
		if planOffered[index] {
			t.Fatalf("request %d offered the plan tool after the attempt window was spent", index+1)
		}
	}
	if len(turns) == 0 || turns[len(turns)-1].Answer != agent.AnswerCommitted {
		t.Fatalf("the run did not fall back to the publication review: %+v", turns)
	}
}

func planRefusalMessage(id string) ai.AssistantMessage {
	return ai.AssistantMessage{
		Content: []ai.ContentBlock{ai.ToolCall{
			ID:   id,
			Name: agent.AnswerPlanToolName,
			Arguments: map[string]any{
				"claims": []any{"The project has about 368 lines."},
			},
		}},
		StopReason: ai.StopToolUse,
	}
}

func planToolCallMessage(call ai.ToolCall) ai.AssistantMessage {
	return ai.AssistantMessage{
		Content:    []ai.ContentBlock{call},
		StopReason: ai.StopToolUse,
	}
}

func planAnswerMessage(text string) ai.AssistantMessage {
	return ai.AssistantMessage{
		Content:    []ai.ContentBlock{ai.TextContent{Text: text}},
		StopReason: ai.StopEndTurn,
	}
}
