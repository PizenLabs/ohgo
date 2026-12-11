package agent

import (
	"context"
	"testing"

	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
)

// A terminal conclusion recorded while the evidence contract is open grants
// one corrective turn. The bound is the point: without it a model that keeps
// surveying after FINAL runs to the turn budget while the verdict it already
// recorded sits unused, which is what the log showed.
func TestDeferredConclusionClosesTheSurfaceAfterOneCorrectiveTurn(t *testing.T) {
	conclude := newScriptedTool("conclude", "conclusion: ANSWERED\nstatus: FINAL")
	conclude.result.Details = map[string]any{"status": "FINAL"}
	read := newScriptedTool("read", "file contents")
	call := func(id, name string) ai.AssistantMessage {
		return reuseCallMessage(ai.ToolCall{ID: id, Name: name})
	}
	streamFn, requests := scriptedStream(
		call("conclude-1", "conclude"),
		call("read-1", "read"),
		call("read-2", "read"),
		reuseAnswerMessage("done"),
	)
	loop, err := New(Config{
		Model:         catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream:        streamFn,
		Tools:         []Tool{conclude, read},
		AnswerRequest: "answer from the evidence already observed",
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	loop.SetEvidenceGap(func() string { return "missing: repository_survey" })
	defer loop.SetEvidenceGap(nil)

	if _, err := loop.Run(context.Background(), []Message{UserMessage{Text: "investigate"}}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := len(read.invoked()); got != 1 {
		t.Fatalf("read executions = %d, want only the corrective turn", got)
	}
	reqs := requests()
	if len(reqs) < 3 {
		t.Fatalf("requests = %d, want the conclusion, the correction, and the answer", len(reqs))
	}
	if len(reqs[2].Tools) != 0 {
		t.Fatalf("the request after the corrective turn still offered %d tools", len(reqs[2].Tools))
	}
}
