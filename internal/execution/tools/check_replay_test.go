package tools

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

func TestCheckToolReplaysSameScopedPlanWithoutRerunning(t *testing.T) {
	root := structureFixture(t, map[string]string{
		"pkg/a.go":      "package pkg\n\nfunc A() {}\n",
		"pkg/a_test.go": "package pkg\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) { A() }\n",
	})
	tool := NewCheckTool(NewStructuralSource(root))
	var runs atomic.Int64
	tool.run = func(context.Context, checkCommand, time.Duration) checkExecution {
		runs.Add(1)
		return checkExecution{exitCode: 0, output: "=== RUN   TestA\n--- PASS: TestA (0.00s)\nPASS\nok  \texample.com/app/pkg\t0.01s\n"}
	}
	call := func(id string) ai.AssistantMessage {
		return ai.AssistantMessage{
			Content: []ai.ContentBlock{ai.ToolCall{
				ID: id, Name: "check",
				Arguments: map[string]any{"mode": "run", "checks": []any{"test"}, "path": "."},
			}},
			StopReason: ai.StopToolUse,
		}
	}
	answer := ai.AssistantMessage{
		Content:    []ai.ContentBlock{ai.TextContent{Text: "done"}},
		StopReason: ai.StopEndTurn,
	}
	script := []ai.AssistantMessage{call("check-1"), call("check-2"), answer}
	index := 0
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			if index >= len(script) {
				t.Fatal("provider request exceeded the scripted turn count")
			}
			message := script[index]
			index++
			return ai.NewCompletedStream(message), nil
		},
		Tools:    []agent.Tool{tool},
		Approve:  func(ai.ToolCall, agent.Approval) (bool, string) { return true, "" },
		MaxTurns: 6,
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	turns, err := loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: "verify"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := runs.Load(); got != 1 {
		t.Fatalf("check command ran %d times, want the identical scoped plan replayed", got)
	}
	if len(turns) < 2 || len(turns[1].Results) != 1 {
		t.Fatalf("turns = %+v, want the second check outcome", turns)
	}
	if got := turns[1].Results[0].Result.Text; !strings.Contains(got, "already passed") {
		t.Fatalf("second check result = %q, want the replayed plan", got)
	}
}
