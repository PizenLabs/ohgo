package agent_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	exectools "github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/prompt"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// A final answer that strengthens a documented claim is a wording mismatch
// against the accepted plan, not a missing observation. The model gets one
// answer-only revision with no tool surface, instead of spending the evidence
// allowance or going straight to review.
func TestAcceptedPlanWordingMismatchGetsAnAnswerOnlyRevision(t *testing.T) {
	script := []ai.AssistantMessage{
		{Content: []ai.ContentBlock{ai.ToolCall{
			ID:   "plan-1",
			Name: agent.AnswerPlanToolName,
			Arguments: map[string]any{
				"claims": []any{"According to the README, the project uses SQLite for storage."},
			},
		}}, StopReason: ai.StopToolUse},
		{Content: []ai.ContentBlock{ai.TextContent{Text: "The project uses SQLite."}}, StopReason: ai.StopEndTurn},
		{Content: []ai.ContentBlock{ai.TextContent{Text: "According to the README, the project uses SQLite for storage."}}, StopReason: ai.StopEndTurn},
	}
	var (
		requests     atomic.Int64
		revision     ai.Request
		haveRevision bool
	)
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(_ context.Context, req ai.Request) (*ai.Stream, error) {
			index := int(requests.Add(1)) - 1
			if index >= len(script) {
				t.Fatalf("provider request %d exceeded the script", index+1)
			}
			if index == 2 {
				revision = req
				haveRevision = true
			}
			return ai.NewCompletedStream(script[index]), nil
		},
		Tools: []agent.Tool{
			evidenceReadTool{},
			exectools.NewPrepareAnswerTool(),
		},
		Authorize:                  allowRead{},
		MaxTurns:                   6,
		CorrectionToolCalls:        3,
		AnswerPlanRequest:          "Call prepare_answer before writing the answer.",
		AnswerPlanLedgerRequest:    "Accepted plan ledger:\n{{claims}}",
		ConformanceRevisionRequest: prompt.ConformanceRevisionRequest,
		Project: func(agent.ProjectionRequest) agent.ProjectionResult {
			return agent.ProjectionResult{Report: agent.ProjectionReport{
				AnswerEligible: true,
				Stage:          "answer",
			}}
		},
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	loop.SetAnswerPlanReview(func([]agent.Turn, agent.AnswerPlan) []contract.GroundingIssue { return nil })

	turns, err := loop.Run(context.Background(), []agent.Message{
		agent.UserMessage{Text: "what does this project use?"},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := requests.Load(); got != 3 {
		t.Fatalf("provider requests = %d, want plan, draft, revision (3)", got)
	}
	if !haveRevision {
		t.Fatal("no revision request was made")
	}
	if len(revision.Tools) != 0 {
		t.Fatalf("revision request offered %d tools, want none", len(revision.Tools))
	}
	state := ""
	for _, message := range revision.Messages {
		if block, ok := message.(ai.RuntimeStateMessage); ok {
			state += block.Text + "\n"
		}
	}
	for _, want := range []string{"no tool is available", "According to the README"} {
		if !strings.Contains(state, want) {
			t.Fatalf("revision directive missing %q:\n%s", want, state)
		}
	}
	if len(turns) != 3 || turns[1].Answer != agent.AnswerSuperseded {
		t.Fatalf("draft disposition = %+v, want the strengthened draft superseded", turns[1].Answer)
	}
	if turns[2].Answer != agent.AnswerCommitted {
		t.Fatalf("revised answer = %s, want committed", turns[2].Answer)
	}
}
