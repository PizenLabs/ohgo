package agent

import (
	"context"
	"sync"
	"testing"

	"github.com/PizenLabs/ohgo/internal/jsonschema"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// scriptedPlanTool is a plan owner with no dependency on the execution tools
// package, which would import this package back.
type scriptedPlanTool struct {
	mu    sync.Mutex
	items []string
	calls int
}

func (t *scriptedPlanTool) Name() string        { return "todo" }
func (t *scriptedPlanTool) Description() string { return "model working plan" }
func (t *scriptedPlanTool) Parameters() *jsonschema.Schema {
	return jsonschema.MustCompile([]byte(`{"type":"object"}`))
}
func (t *scriptedPlanTool) Approval() Approval            { return Approval{Tier: TierRead} }
func (t *scriptedPlanTool) Exclusive(map[string]any) bool { return true }
func (t *scriptedPlanTool) ActionClasses() []ActionClass {
	return []ActionClass{ActionPlan}
}

func (t *scriptedPlanTool) OpenPlanItems() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.items...)
}

func (t *scriptedPlanTool) Execute(Context, map[string]any) Result {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.calls++
	t.items = nil
	return Result{Text: "Todo: 1/1 done"}
}

// A model-authored plan is guidance, not evidence. Leaving an item open must
// not withhold a supported answer: the runtime's evidence contract, not the
// todo list, decides publication. This is the regression for a run that
// created todos, answered, and then stalled because the plan was never
// reconciled.
func TestOpenPlanDoesNotGateTheAnswer(t *testing.T) {
	plan := &scriptedPlanTool{items: []string{"check the tests"}}
	stream := &reviewStream{responses: []ai.AssistantMessage{
		reviewAnswer("The project indexes a repository into a graph."),
	}}
	loop := newReviewLoop(t, stream.fn(), plan, reviewIntent(), testReviewDirective)
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "what is this project?"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(turns) != 1 {
		t.Fatalf("turns = %d, want the answer committed without a continuation", len(turns))
	}
	if turns[0].Answer != AnswerCommitted {
		t.Fatalf("answer = %s, want committed with an open plan", turns[0].Answer)
	}
	if turns[0].AnswerReview != "" {
		t.Fatalf("open plan was reported as an answer defect: %q", turns[0].AnswerReview)
	}
	if plan.calls != 0 {
		t.Fatalf("plan calls = %d, want no forced bookkeeping", plan.calls)
	}
	if len(stream.requests) != 1 {
		t.Fatalf("requests = %d, want one answer request", len(stream.requests))
	}
}

// The open plan must not enlarge or consume the correction allowance either.
// The allowance belongs to evidence repair; plan size is not evidence.
func TestOpenPlanDoesNotChangeCorrectionBudget(t *testing.T) {
	plan := &scriptedPlanTool{items: []string{"trace the pipeline", "check the tests", "read the entrypoint"}}
	loop, err := New(Config{
		Model:               ai.Model{ID: "m", Provider: "p"},
		Stream:              (&reviewStream{}).fn(),
		Tools:               []Tool{plan},
		Grounding:           reviewIntent().Grounding,
		CorrectionToolCalls: 2,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if got := loop.correctionToolBudget(); got != 2 {
		t.Fatalf("correction budget = %d, want the explicit host bound 2", got)
	}

	loop, err = New(Config{
		Model:     ai.Model{ID: "m", Provider: "p"},
		Stream:    (&reviewStream{}).fn(),
		Tools:     []Tool{plan},
		Grounding: reviewIntent().Grounding,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if got := loop.correctionToolBudget(); got != DefaultCorrectionToolCalls {
		t.Fatalf("default correction budget = %d, want %d independent of open plan size", got, DefaultCorrectionToolCalls)
	}
}

// lastRuntimeState returns the final runtime-state message of a request.
func lastRuntimeState(t *testing.T, req ai.Request) string {
	t.Helper()
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if state, ok := req.Messages[i].(ai.RuntimeStateMessage); ok {
			return state.Text
		}
	}
	return ""
}
