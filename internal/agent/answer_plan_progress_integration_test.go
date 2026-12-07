package agent_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/cognition"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	exectools "github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// A refusal names the missing observation, so the model may need a bounded
// sequence of resubmissions before the publication review takes over. The
// runtime must not let its generic no-progress breaker close that sequence:
// the observed failure read the survey, refused a line-count claim, re-read the
// same file, refused the same claim again, and was parked as progress_stalled
// before the plan's own attempt window could end.
func TestInformationalRunSurvivesRepeatedPlanRefusals(t *testing.T) {
	intent := contract.IntentContract{
		Kind:      contract.ObjectiveInformational,
		Objective: "summarize this project",
	}
	facts := cognition.RepositoryFacts{Go: true}
	shape := cognition.BuildShape(intent, cognition.ShapeParams{Authority: "ask", Facts: facts})
	projector := cognition.NewProjector(shape, cognition.NewEvidenceState(), facts)

	script := []ai.AssistantMessage{
		{Content: overviewCall("turn-1"), StopReason: ai.StopToolUse},
		planRefusalMessage("plan-1"),
		planToolCallMessage(ai.ToolCall{ID: "reuse-1", Name: "read", Arguments: map[string]any{"path": "README.md"}}),
		planRefusalMessage("plan-2"),
		planToolCallMessage(ai.ToolCall{ID: "reuse-2", Name: "read", Arguments: map[string]any{"path": "main.go"}}),
		planRefusalMessage("plan-3"),
		planToolCallMessage(ai.ToolCall{ID: "reuse-3", Name: "read", Arguments: map[string]any{"path": "go.mod"}}),
		planAnswerMessage("The project is a small Go coding agent."),
	}
	var requests atomic.Int64
	var reports []agent.ProjectionReport
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			index := int(requests.Add(1)) - 1
			if index >= len(script) {
				t.Fatalf("provider request %d exceeded the script", index+1)
			}
			return ai.NewCompletedStream(script[index]), nil
		},
		Tools: []agent.Tool{
			evidenceReadTool{},
			evidenceListTool{},
			exectools.NewPrepareAnswerTool(),
		},
		Project:                   projector.Project,
		Authorize:                 allowRead{},
		MaxTurns:                  12,
		AnswerPlanRequest:         "Call prepare_answer before writing the answer.",
		AnswerPlanEvidenceRequest: "Read the missing evidence or narrow the refused claim.",
		CompletionReviewRequest:   "Runtime completion review: {{reason}}.",
		OnProjection: func(report agent.ProjectionReport) {
			reports = append(reports, report)
		},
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

	turns, err := loop.Run(context.Background(), []agent.Message{
		agent.UserMessage{Text: shape.Objective},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	for index, report := range reports {
		if report.Terminal || strings.Contains(report.StopReason, "no meaningful task progress") {
			t.Fatalf("projection %d parked the run during the plan preflight: %s", index, report.StopReason)
		}
	}
	if requests.Load() != int64(len(script)) {
		t.Fatalf("provider requests = %d, want %d", requests.Load(), len(script))
	}
	if len(turns) == 0 || turns[len(turns)-1].Answer != agent.AnswerCommitted {
		t.Fatalf("the run did not publish after the plan window: %+v", turns)
	}
}
