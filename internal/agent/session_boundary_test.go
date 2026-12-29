package agent_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	exectools "github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/jsonschema"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

type countingReadTool struct {
	mu    sync.Mutex
	calls int
}

func (t *countingReadTool) Name() string        { return "read" }
func (t *countingReadTool) Description() string { return "read a file" }
func (t *countingReadTool) Parameters() *jsonschema.Schema {
	return jsonschema.MustCompile([]byte(`{"type":"object","properties":{"value":{"type":"string"}}}`))
}
func (t *countingReadTool) Approval() agent.Approval      { return agent.Approval{Tier: agent.TierRead} }
func (t *countingReadTool) Exclusive(map[string]any) bool { return false }
func (t *countingReadTool) Execute(agent.Context, map[string]any) agent.Result {
	t.mu.Lock()
	t.calls++
	t.mu.Unlock()
	return agent.Result{Text: "file contents"}
}
func (t *countingReadTool) count() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.calls
}

// scriptedAgentStream serves one assistant message per provider request.
func scriptedAgentStream(messages ...ai.AssistantMessage) ai.StreamFn {
	index := 0
	return func(context.Context, ai.Request) (*ai.Stream, error) {
		if index >= len(messages) {
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content:    []ai.ContentBlock{ai.TextContent{Text: "done"}},
				StopReason: ai.StopEndTurn,
			}), nil
		}
		message := messages[index]
		index++
		return ai.NewCompletedStream(message), nil
	}
}

// requestUserText returns the concatenated text of the user messages in one
// provider request.
func requestUserText(req ai.Request) string {
	var sb strings.Builder
	for _, message := range req.Messages {
		if user, ok := message.(ai.UserMessage); ok {
			sb.WriteString(user.Text())
		}
	}
	return sb.String()
}

// A /new session in an existing process must build the same first request as
// a cold-start process. Before this contract, the loop's append-only prefix
// baseline from the previous session restored the old first user message
// ("hi") over the new prompt at the same index.
func TestNewSessionFirstRequestMatchesColdStart(t *testing.T) {
	const prompt = "check this project and analyze what this project is about?"

	var warmRequests, coldRequests []ai.Request
	warmStream := scriptedAgentStream(
		ai.AssistantMessage{Content: []ai.ContentBlock{ai.TextContent{Text: "Hi."}}, StopReason: ai.StopEndTurn},
		ai.AssistantMessage{Content: []ai.ContentBlock{ai.TextContent{Text: "Warm analysis."}}, StopReason: ai.StopEndTurn},
	)
	warm := func(ctx context.Context, req ai.Request) (*ai.Stream, error) {
		warmRequests = append(warmRequests, req)
		return warmStream(ctx, req)
	}
	loop, err := agent.New(agent.Config{Model: ai.Model{ID: "m", Provider: "p"}, Stream: warm})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	loop.SetSessionID("session-1")
	if _, err := loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: "hi"}}); err != nil {
		t.Fatalf("greeting run: %v", err)
	}
	loop.SetSessionID("session-2")
	if _, err := loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: prompt}}); err != nil {
		t.Fatalf("new-session run: %v", err)
	}

	coldStream := scriptedAgentStream(
		ai.AssistantMessage{Content: []ai.ContentBlock{ai.TextContent{Text: "Cold analysis."}}, StopReason: ai.StopEndTurn},
	)
	cold := func(ctx context.Context, req ai.Request) (*ai.Stream, error) {
		coldRequests = append(coldRequests, req)
		return coldStream(ctx, req)
	}
	fresh, err := agent.New(agent.Config{Model: ai.Model{ID: "m", Provider: "p"}, Stream: cold})
	if err != nil {
		t.Fatalf("agent.New fresh: %v", err)
	}
	fresh.SetSessionID("session-2")
	if _, err := fresh.Run(context.Background(), []agent.Message{agent.UserMessage{Text: prompt}}); err != nil {
		t.Fatalf("fresh run: %v", err)
	}

	if len(warmRequests) < 2 || len(coldRequests) < 1 {
		t.Fatalf("requests warm=%d cold=%d, want the greeting, new-session, and fresh requests", len(warmRequests), len(coldRequests))
	}
	warmFirst := warmRequests[1]
	coldFirst := coldRequests[0]
	if got := requestUserText(warmFirst); got != prompt {
		t.Fatalf("new-session request user text = %q, want the new prompt %q", got, prompt)
	}
	if got := requestUserText(coldFirst); got != prompt {
		t.Fatalf("cold-start request user text = %q, want %q", got, prompt)
	}
	if len(warmFirst.Messages) != len(coldFirst.Messages) {
		t.Fatalf("new-session messages = %d, cold-start = %d, want identical shape",
			len(warmFirst.Messages), len(coldFirst.Messages))
	}
	if coldFirst.SessionID != warmFirst.SessionID {
		t.Fatalf("session id warm=%q cold=%q, want the new session identity on both",
			warmFirst.SessionID, coldFirst.SessionID)
	}
}

// Observations are reusable within one run, not across runs: a new Run must
// execute the same read again even when the previous run's turn index is
// lower than the reuse point.
func TestObservationCacheDoesNotCrossRuns(t *testing.T) {
	read := &countingReadTool{}
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: scriptedAgentStream(
			ai.AssistantMessage{Content: []ai.ContentBlock{ai.ToolCall{ID: "read-1", Name: "read", Arguments: map[string]any{"value": "a.go"}}}, StopReason: ai.StopToolUse},
			ai.AssistantMessage{Content: []ai.ContentBlock{ai.TextContent{Text: "first done"}}, StopReason: ai.StopEndTurn},
			ai.AssistantMessage{Content: []ai.ContentBlock{ai.ToolCall{ID: "read-2", Name: "read", Arguments: map[string]any{"value": "b.go"}}}, StopReason: ai.StopToolUse},
			ai.AssistantMessage{Content: []ai.ContentBlock{ai.ToolCall{ID: "read-3", Name: "read", Arguments: map[string]any{"value": "a.go"}}}, StopReason: ai.StopToolUse},
			ai.AssistantMessage{Content: []ai.ContentBlock{ai.TextContent{Text: "second done"}}, StopReason: ai.StopEndTurn},
		),
		Tools: []agent.Tool{read},
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	if _, err := loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: "inspect first"}}); err != nil {
		t.Fatalf("first run: %v", err)
	}
	if _, err := loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: "inspect second"}}); err != nil {
		t.Fatalf("second run: %v", err)
	}
	if got := read.count(); got != 3 {
		t.Fatalf("read invocations = %d, want 3 (a.go, b.go, a.go); a cross-run observation was reused", got)
	}
}

// A blocked run whose final request had a closed surface records the deciding
// gate, so the host can distinguish a runtime gate from a model that ignored
// an offer to correct its invocation.
func TestAcceptedPlanClosureRecordsDecidingGate(t *testing.T) {
	var reports []agent.ProjectionReport
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: scriptedAgentStream(
			ai.AssistantMessage{Content: []ai.ContentBlock{ai.ToolCall{
				ID: "plan-1", Name: agent.AnswerPlanToolName,
				Arguments: map[string]any{"claims": []any{"README.md exists."}},
			}}, StopReason: ai.StopToolUse},
			ai.AssistantMessage{Content: []ai.ContentBlock{ai.ToolCall{ID: "read-1", Name: "read", Arguments: map[string]any{"path": "README.md"}}}, StopReason: ai.StopToolUse},
			ai.AssistantMessage{Content: []ai.ContentBlock{ai.ToolCall{ID: "read-2", Name: "read", Arguments: map[string]any{"path": "README.md"}}}, StopReason: ai.StopToolUse},
			ai.AssistantMessage{Content: []ai.ContentBlock{ai.ToolCall{ID: "read-3", Name: "read", Arguments: map[string]any{"path": "README.md"}}}, StopReason: ai.StopToolUse},
		),
		Tools:         []agent.Tool{evidenceReadTool{}, exectools.NewPrepareAnswerTool()},
		Authorize:     allowRead{},
		MaxTurns:      8,
		AnswerRequest: "Write the final answer from the evidence already observed.",
		Project: func(req agent.ProjectionRequest) agent.ProjectionResult {
			return agent.ProjectionResult{
				Tools: req.Tools,
				Report: agent.ProjectionReport{
					Applied:        true,
					AnswerEligible: true,
					Stage:          "answer",
				},
			}
		},
		OnProjection: func(report agent.ProjectionReport) { reports = append(reports, report) },
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	loop.SetAnswerPlanReview(func([]agent.Turn, agent.AnswerPlan) []contract.GroundingIssue { return nil })
	defer loop.SetAnswerPlanReview(nil)

	_, err = loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: "explain the README"}})
	if !errors.Is(err, agent.ErrTaskBlocked) {
		t.Fatalf("run error = %v, want ErrTaskBlocked", err)
	}
	if !strings.Contains(err.Error(), "gate.answer_plan_accepted") {
		t.Fatalf("blocked reason = %q, want the accepted-plan gate named", err.Error())
	}
	if strings.Contains(err.Error(), "did not submit a corrected action") {
		t.Fatalf("intentional plan closure was mislabeled as an invocation-repair failure: %q", err.Error())
	}
	closure := loop.LastSurfaceClosure()
	if closure.By != "gate.answer_plan_accepted" {
		t.Fatalf("surface closure = %+v, want the accepted-plan gate", closure)
	}
	if !strings.Contains(closure.Reason, "answer plan was accepted") {
		t.Fatalf("closure reason = %q, want the gate's explanation", closure.Reason)
	}
	if len(reports) == 0 {
		t.Fatal("no projection report was recorded")
	}
	if got := reports[len(reports)-1].SurfaceClosedBy; got != "gate.answer_plan_accepted" {
		t.Fatalf("last report surface closure = %q, want gate.answer_plan_accepted", got)
	}
}
