package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
)

// A terminal conclusion is single-shot: after it opens the answer boundary,
// conclude leaves the surface even when a review correction reopens evidence
// tools, and a stale repeat call is refused instead of recording the verdict
// again.
func TestFinalConclusionIsWithdrawnAndRepeatRefused(t *testing.T) {
	conclude := newScriptedTool("conclude", "conclusion: ANSWERED\nstatus: FINAL")
	conclude.result.Details = map[string]any{"status": "FINAL", "verdict": "ANSWERED"}
	read := newScriptedTool("read", "file contents")
	call := func(id, name string) ai.AssistantMessage {
		return reuseCallMessage(ai.ToolCall{ID: id, Name: name})
	}
	streamFn, recorded := scriptedStream(
		call("conclude-1", "conclude"),
		reuseAnswerMessage("draft answer"),
		call("conclude-2", "conclude"),
		reuseAnswerMessage("final answer"),
	)
	reviews := 0
	loop, err := New(Config{
		Model:                   catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream:                  streamFn,
		Tools:                   []Tool{conclude, read},
		MaxTurns:                8,
		CompletionReviewRequest: "Runtime completion review: {{reason}}",
		Project: func(req ProjectionRequest) ProjectionResult {
			return ProjectionResult{Tools: req.Tools}
		},
		AnswerReview: func(turns []Turn, answer string) string {
			reviews++
			if reviews == 1 {
				return "the answer needs one correction"
			}
			return ""
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "investigate"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := len(conclude.invoked()); got != 1 {
		t.Fatalf("conclude executions = %d, want the single FINAL record", got)
	}
	requests := recorded()
	if len(requests) < 4 {
		t.Fatalf("requests = %d, want conclusion, answer, correction, answer", len(requests))
	}
	for index, request := range requests {
		if index == 0 {
			continue
		}
		for _, spec := range request.Tools {
			if spec.Name == "conclude" {
				t.Fatalf("request %d still offered conclude after FINAL", index)
			}
		}
	}
	correction := requests[2]
	if len(correction.Tools) == 0 || correction.Tools[0].Name != "read" {
		t.Fatalf("correction tools = %+v, want the evidence surface without conclude", correction.Tools)
	}
	var stale *ToolOutcome
	for i := range turns {
		for j := range turns[i].Results {
			outcome := &turns[i].Results[j]
			if outcome.ToolName == "conclude" && outcome.CallID == "conclude-2" {
				stale = outcome
			}
		}
	}
	if stale == nil {
		t.Fatal("the stale conclude call was not recorded")
	}
	if !stale.Result.IsError || !strings.Contains(stale.Result.Text, "already recorded") {
		t.Fatalf("stale conclude outcome = %+v, want a refusal naming the recorded verdict", stale.Result)
	}
	last := turns[len(turns)-1]
	if last.Answer != AnswerCommitted || last.Assistant.Text() != "final answer" {
		t.Fatalf("final turn = %s %q, want the committed answer", last.Answer, last.Assistant.Text())
	}
}
