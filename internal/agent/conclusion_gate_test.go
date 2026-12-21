package agent_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// A terminal conclusion is a model observation, not proof. When the control
// plane still reports an unmet requirement, forcing prose produced an answer
// the evidence evaluator then withheld, and the model was never told which
// observation was missing. The first FINAL conclusion must instead leave the
// evidence surface open for one corrective turn.
func TestFinalConclusionDefersToOpenEvidenceGap(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "index.html"),
		[]byte("<!doctype html>\n<html><body>web test</body></html>\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	const gap = "runtime evidence was not sufficient for the objective (INSUFFICIENT) at stage explore; missing: repository_survey"
	var requests atomic.Int64
	script := []ai.AssistantMessage{
		{
			Content: []ai.ContentBlock{ai.ToolCall{
				ID: "conclude-1", Name: "conclude",
				Arguments: map[string]any{
					"verdict":  "ANSWERED",
					"status":   "FINAL",
					"evidence": "index.html describes a static web test page.",
				},
			}},
			StopReason: ai.StopToolUse,
		},
		{
			Content:    []ai.ContentBlock{toolCall("read-1", "read", map[string]any{"path": "index.html"})},
			StopReason: ai.StopToolUse,
		},
		{Content: []ai.ContentBlock{ai.TextContent{Text: "The project is a static web test page."}}},
	}
	loop, err := agent.New(agent.Config{
		Model:    ai.Model{ID: "m", Provider: "p"},
		Tools:    []agent.Tool{tools.NewConcludeTool(), tools.NewReadTool(root)},
		MaxTurns: 6,
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			index := int(requests.Add(1)) - 1
			if index >= len(script) {
				t.Fatalf("provider request %d exceeded the script", index+1)
			}
			if script[index].StopReason == "" {
				script[index].StopReason = ai.StopEndTurn
			}
			return ai.NewCompletedStream(script[index]), nil
		},
		Authorize: allowRead{},
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	loop.SetEvidenceGap(func() string { return gap })
	defer loop.SetEvidenceGap(nil)

	turns, runErr := loop.Run(context.Background(), []agent.Message{
		agent.UserMessage{Text: "investigate this project and analyze what this project is about?"},
	})
	if runErr != nil && !errors.Is(runErr, agent.ErrTaskBlocked) {
		t.Fatalf("Run: %v", runErr)
	}
	if requests.Load() < 3 {
		t.Fatalf("requests = %d, want the corrective read turn to happen", requests.Load())
	}
	if len(turns) < 2 {
		t.Fatalf("turns = %d, want the conclusion and the correction", len(turns))
	}
	conclusion := findOutcome(turns, "conclude", "conclude-1")
	if conclusion == nil {
		t.Fatal("the conclusion was not executed")
	}
	for _, want := range []string{"answer boundary is still closed", "repository_survey"} {
		if !strings.Contains(conclusion.Result.Text, want) {
			t.Errorf("conclude result = %q, want it to contain %q", conclusion.Result.Text, want)
		}
	}
	read := findOutcome(turns, "read", "read-1")
	if read == nil {
		t.Fatal("the corrective read never ran; the answer boundary was forced over an open contract")
	}
	if read.Result.IsError {
		t.Fatalf("corrective read failed: %s", read.Result.Text)
	}
	if !strings.Contains(read.Result.Text, "web test") {
		t.Errorf("read result = %q, want the file content", read.Result.Text)
	}
}

// A FINAL conclusion whose only pre-observation gap is the conclusion itself
// has satisfied that gap by the time the loop checks it. It must open the
// answer boundary immediately instead of spending a corrective turn and a
// small turn grant on a stale evidence review.
func TestFinalConclusionOnlyGapOpensAnswerImmediately(t *testing.T) {
	const gap = "runtime evidence was not sufficient for the objective (INSUFFICIENT) at stage explore; missing: investigation_conclusion"
	var requests atomic.Int64
	script := []ai.AssistantMessage{
		{
			Content: []ai.ContentBlock{ai.ToolCall{
				ID: "conclude-1", Name: "conclude",
				Arguments: map[string]any{
					"verdict":  "UNRESOLVED",
					"status":   "FINAL",
					"evidence": "src/proxy.go was read and the probe ran.",
				},
			}},
			StopReason: ai.StopToolUse,
		},
		{Content: []ai.ContentBlock{ai.TextContent{Text: "src/proxy.go is the observed target."}}, StopReason: ai.StopEndTurn},
	}
	loop, err := agent.New(agent.Config{
		Model:    ai.Model{ID: "m", Provider: "p"},
		Tools:    []agent.Tool{tools.NewConcludeTool()},
		MaxTurns: 4,
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			index := int(requests.Add(1)) - 1
			if index >= len(script) {
				t.Fatalf("provider request %d exceeded the script; the stale gap was not cleared", index+1)
			}
			return ai.NewCompletedStream(script[index]), nil
		},
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	loop.SetEvidenceGap(func() string { return gap })
	defer loop.SetEvidenceGap(nil)

	turns, runErr := loop.Run(context.Background(), []agent.Message{
		agent.UserMessage{Text: "Investigate src/proxy.go for dangerous bugs."},
	})
	if runErr != nil {
		t.Fatalf("Run: %v", runErr)
	}
	if got := requests.Load(); got != 2 {
		t.Fatalf("requests = %d, want conclusion and answer (no stale corrective turn)", got)
	}
	if len(turns) == 0 {
		t.Fatal("no turns recorded")
	}
}

func findOutcome(turns []agent.Turn, tool, callID string) *agent.ToolOutcome {
	for i := range turns {
		for j := range turns[i].Results {
			outcome := &turns[i].Results[j]
			if outcome.ToolName == tool && (callID == "" || outcome.CallID == callID) {
				return outcome
			}
		}
	}
	return nil
}
