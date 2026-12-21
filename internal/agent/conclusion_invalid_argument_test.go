package agent_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
)

// A forced conclusion window must survive a malformed or non-FINAL conclude
// invocation. The runtime rejects that invocation as correction feedback,
// keeps conclude offered, and lets the next request submit FINAL instead of
// closing the window and trapping the run in a post-closure repair loop.
func TestForcedConclusionInvalidArgumentKeepsTheWindowOpen(t *testing.T) {
	conclude := tools.NewConcludeTool()
	concludeCall := func(id, status string) ai.AssistantMessage {
		return ai.AssistantMessage{
			Content: []ai.ContentBlock{ai.ToolCall{
				ID: id, Name: "conclude",
				Arguments: map[string]any{
					"verdict": "BUG", "status": status, "evidence": "test evidence",
				},
			}},
			StopReason: ai.StopToolUse,
		}
	}
	script := []ai.AssistantMessage{
		concludeCall("conclude-1", "IN_PROGRESS"),
		concludeCall("conclude-2", "FINAL"),
		{
			Content:    []ai.ContentBlock{ai.TextContent{Text: "The verdict is BUG; the evidence is recorded."}},
			StopReason: ai.StopEndTurn,
		},
	}
	var (
		mu       sync.Mutex
		requests []ai.Request
		index    int
	)
	streamFn := func(ctx context.Context, req ai.Request) (*ai.Stream, error) {
		mu.Lock()
		requests = append(requests, req)
		position := index
		index++
		mu.Unlock()
		if position >= len(script) {
			return nil, nil
		}
		return ai.NewCompletedStream(script[position]), nil
	}
	loop, err := agent.New(agent.Config{
		Model:    catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream:   streamFn,
		Tools:    []agent.Tool{conclude},
		MaxTurns: 8,
		Project: func(req agent.ProjectionRequest) agent.ProjectionResult {
			var offered []agent.Tool
			for _, tool := range req.Tools {
				if tool.Name() == "conclude" {
					offered = append(offered, tool)
				}
			}
			if len(offered) == 0 {
				return agent.ProjectionResult{Tools: []agent.Tool{}}
			}
			return agent.ProjectionResult{
				Tools:      offered,
				ToolChoice: ai.ToolChoice{Type: "tool", ToolName: "conclude"},
				Report: agent.ProjectionReport{
					Stage:       "explore",
					Sufficiency: "INSUFFICIENT",
					Missing:     []string{"investigation_conclusion"},
				},
			}
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	turns, err := loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: "investigate dangerous bugs"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(turns) < 3 {
		t.Fatalf("turns = %d, want invalid conclude, corrected FINAL, and answer", len(turns))
	}
	first := turns[0].Results
	if len(first) != 1 || !first[0].Result.IsError ||
		first[0].Result.FailureClass != agent.ToolFailureInvalidArgument ||
		!strings.Contains(first[0].Result.Text, "status FINAL") {
		t.Fatalf("first conclude outcome = %+v, want recoverable invalid_argument naming status FINAL", first)
	}
	second := turns[1].Results
	if len(second) != 1 || second[0].Result.IsError {
		t.Fatalf("second conclude outcome = %+v, want a recorded FINAL verdict", second)
	}
	recorded, _ := second[0].Result.Details.(map[string]any)
	if recorded["status"] != "FINAL" {
		t.Fatalf("recorded details = %#v, want FINAL", recorded)
	}
	mu.Lock()
	reqs := append([]ai.Request(nil), requests...)
	mu.Unlock()
	if len(reqs) < 3 {
		t.Fatalf("requests = %d, want forced conclude, correction, answer", len(reqs))
	}
	for i := range 2 {
		if reqs[i].ToolChoice.Type != "tool" || reqs[i].ToolChoice.ToolName != "conclude" {
			t.Fatalf("request %d tool choice = %+v, want forced conclude", i+1, reqs[i].ToolChoice)
		}
		if len(reqs[i].Tools) != 1 || reqs[i].Tools[0].Name != "conclude" {
			t.Fatalf("request %d tools = %+v, want conclude still offered", i+1, reqs[i].Tools)
		}
	}
	last := turns[len(turns)-1]
	if last.Answer != agent.AnswerCommitted || !strings.Contains(last.Assistant.Text(), "verdict is BUG") {
		t.Fatalf("final turn = %s %q, want the committed answer", last.Answer, last.Assistant.Text())
	}
}
