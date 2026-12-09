package agent

import (
	"context"
	"testing"

	"github.com/PizenLabs/ohgo/internal/provider/catalog"
)

// TestUnclassifiedToolErrorIsARejectedInvocation proves the execution seam's
// default: a tool that ran and returned an error without a class has rejected
// this invocation, not reported a broken capability. The class is
// request-level, so the failure ledger refuses the identical bytes while a
// corrected invocation stays eligible.
func TestUnclassifiedToolErrorIsARejectedInvocation(t *testing.T) {
	tool := newScriptedTool("read", "offset 1935031 is past the end of \"index.html\"")
	tool.result.IsError = true
	loop, err := New(Config{
		Model:  catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream: finiteToolStream("read", 1),
		Tools:  []Tool{tool},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "go"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(turns) == 0 || len(turns[0].Results) != 1 {
		t.Fatalf("turns = %+v, want one executed call", turns)
	}
	outcome := turns[0].Results[0]
	if outcome.Result.FailureClass != ToolFailureInvocationRejected {
		t.Fatalf("class = %q, want the request-level default", outcome.Result.FailureClass)
	}
	if !outcome.Result.Rejected() {
		t.Fatal("the default class was not request-level; completion would treat it as pending failure")
	}
}

// TestClassifiedToolErrorIsPreserved proves the default never overwrites a
// producer's classification: a capability that knows the fault is transport or
// execution must keep that class.
func TestClassifiedToolErrorIsPreserved(t *testing.T) {
	tool := newScriptedTool("read", "transport failed")
	tool.result.IsError = true
	tool.result.FailureClass = ToolFailureTimeout
	tool.result.FailureRetryable = true
	loop, err := New(Config{
		Model:  catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream: finiteToolStream("read", 1),
		Tools:  []Tool{tool},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "go"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := turns[0].Results[0].Result.FailureClass; got != ToolFailureTimeout {
		t.Fatalf("class = %q, want the producer's timeout class", got)
	}
}
