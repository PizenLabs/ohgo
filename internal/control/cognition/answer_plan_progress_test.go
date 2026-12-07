package cognition

import (
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// planRefusalTurn is one completed control turn in which the pre-prose claim
// audit refused the model's plan. The loop records the refusal as an error
// carrying the answer-plan failure class; it adds no repository fact.
func planRefusalTurn(callID string) agent.Turn {
	return agent.Turn{Results: []agent.ToolOutcome{{
		CallID:   callID,
		ToolName: agent.AnswerPlanToolName,
		Args:     map[string]any{"claims": []any{"The project has about 368 lines."}},
		Result: agent.Result{
			Text:         "answer plan refused: the run never measured a line count",
			IsError:      true,
			FailureClass: agent.ToolFailureAnswerPlan,
			Details: agent.AnswerPlanResult{
				Reviewed: true,
				Accepted: false,
			},
		},
	}}}
}

// A refused answer plan is the publication protocol's explicit blocker: it
// names the missing observation and the permitted repair. It must advance the
// task boundary so the generic no-progress breaker cannot preempt the plan's
// own bounded attempt window. Without this, a model that resubmits a corrected
// claim after two refusals was parked as progress_stalled while it still had
// an attempt and the ordinary publication review left.
func TestRefusedAnswerPlanDoesNotTripTheNoProgressBreaker(t *testing.T) {
	shape := broadShape(RepositoryFacts{Go: true})
	state := NewEvidenceState()
	boundaryEvidence(state, shape)
	projector := NewProjector(shape, state, RepositoryFacts{Go: true})
	tools := []agent.Tool{
		testTool{name: agent.AnswerPlanToolName, tier: agent.TierRead},
		testTool{name: "read", tier: agent.TierRead},
	}
	project := func(turns []agent.Turn) agent.ProjectionResult {
		return projector.Project(agent.ProjectionRequest{
			Turns:         turns,
			Tools:         tools,
			PlanGateArmed: true,
			System:        []ai.SystemPromptBlock{{Text: "base"}},
		})
	}

	var turns []agent.Turn
	projected := project(turns)
	if projected.Report.Stage != string(StageAnswer) {
		t.Fatalf("fixture stage = %q, want answer: %s", projected.Report.Stage, projected.Report.StopReason)
	}

	for attempt := range MaxConsecutiveNoProgress + 2 {
		turns = append(turns, planRefusalTurn("plan-"+itoa(attempt)))
		projected = project(turns)
		if projected.Report.Terminal {
			t.Fatalf("refused plan %d parked the task: %s", attempt+1, projected.Report.StopReason)
		}
		if projected.Report.Progress == "stalled" || projected.Report.NoProgressTurns != 0 {
			t.Fatalf("refused plan %d was counted as a stalled survey: %s/%d",
				attempt+1, projected.Report.Progress, projected.Report.NoProgressTurns)
		}
	}
}
