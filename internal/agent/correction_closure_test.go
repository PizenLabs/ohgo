package agent_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/jsonschema"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// countedRepairEdit counts the actions that cross the execution boundary so
// the test can distinguish a closed repair window from one that merely
// narrates a closure. It is an action, not an observation: observations do not
// spend the repair allowance.
type countedRepairEdit struct {
	calls *atomic.Int64
}

func (tool countedRepairEdit) Name() string        { return "edit" }
func (tool countedRepairEdit) Description() string { return "edit fixture" }
func (tool countedRepairEdit) Parameters() *jsonschema.Schema {
	return jsonschema.MustCompile([]byte(`{"type":"object"}`))
}
func (tool countedRepairEdit) Approval() agent.Approval      { return agent.Approval{Tier: agent.TierWrite} }
func (tool countedRepairEdit) Exclusive(map[string]any) bool { return false }
func (tool countedRepairEdit) Execute(agent.Context, map[string]any) agent.Result {
	tool.calls.Add(1)
	return agent.Result{Text: "edited", Mutates: true, AffectedPaths: []string{"README.md"}}
}

// A projector that has spent the repair allowance closes the action surface.
// The loop must honour that closure instead of restoring tools because the
// turn is still classified as a correction. Otherwise a model that ignores the
// closed-window notice gets more evidence than the lifecycle authorized, which
// is the failure mode in the observed investigation transcript.
func TestSpentRepairWindowDoesNotReopenTheToolSurface(t *testing.T) {
	var calls atomic.Int64
	edit := countedRepairEdit{calls: &calls}
	var toolCounts []int

	script := []ai.AssistantMessage{
		{Content: []ai.ContentBlock{ai.TextContent{Text: "Unsupported claim."}}, StopReason: ai.StopEndTurn},
		{Content: []ai.ContentBlock{ai.ToolCall{
			ID: "repair-edit", Name: "edit", Arguments: map[string]any{"path": "README.md"},
		}}, StopReason: ai.StopToolUse},
		{Content: []ai.ContentBlock{
			ai.TextContent{Text: "Supported final answer."},
			ai.ToolCall{ID: "stale-edit", Name: "edit", Arguments: map[string]any{"path": "go.mod"}},
		}, StopReason: ai.StopToolUse},
		{Content: []ai.ContentBlock{ai.TextContent{Text: "Supported final answer."}}, StopReason: ai.StopEndTurn},
	}

	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(_ context.Context, req ai.Request) (*ai.Stream, error) {
			toolCounts = append(toolCounts, len(req.Tools))
			index := len(toolCounts) - 1
			if index >= len(script) {
				t.Fatalf("provider request %d exceeded the script", index+1)
			}
			return ai.NewCompletedStream(script[index]), nil
		},
		Tools:                   []agent.Tool{edit},
		MaxTurns:                8,
		CorrectionToolCalls:     1,
		Approve:                 func(ai.ToolCall, agent.Approval) (bool, string) { return true, "" },
		CompletionReviewRequest: "Repair the answer: {{reason}}",
		AnswerReview: func(_ []agent.Turn, answer string) string {
			if strings.Contains(answer, "Unsupported") {
				return "the answer contains an unsupported claim"
			}
			return ""
		},
		Project: func(req agent.ProjectionRequest) agent.ProjectionResult {
			if req.Correcting && req.CorrectionBudget == 0 {
				return agent.ProjectionResult{
					Tools:   []agent.Tool{},
					Runtime: []string{"The repair window is closed."},
					Report: agent.ProjectionReport{
						AnswerEligible: true,
						Stage:          "answer",
					},
				}
			}
			return agent.ProjectionResult{Tools: []agent.Tool{edit}}
		},
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}

	turns, runErr := loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: "analyze this project"}})
	if runErr != nil {
		t.Fatalf("Run: %v", runErr)
	}
	if len(toolCounts) != 3 {
		t.Fatalf("model requests = %d, want candidate, one repair read, final answer (3)", len(toolCounts))
	}
	if got := toolCounts[2]; got != 0 {
		t.Fatalf("closed-window request offered %d tools, want 0", got)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("executed actions = %d, want only the call admitted before the window closed", got)
	}
	if len(turns) != 3 || turns[2].Answer != agent.AnswerCommitted {
		t.Fatalf("turns = %+v, want the final answer committed after the stale call was dropped", turns)
	}
}
