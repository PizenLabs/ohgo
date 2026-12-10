package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// mutationScriptedTool models a real mutating capability for the loop tests:
// its declared action class and its result both say "this changed the
// workspace", which is what the mutation continuation and completion read.
type mutationScriptedTool struct {
	*scriptedTool
}

func (t *mutationScriptedTool) ActionClasses() []ActionClass {
	return []ActionClass{ActionMutate}
}

func newMutationScriptedTool(name, text string) *mutationScriptedTool {
	return &mutationScriptedTool{scriptedTool: newScriptedTool(name, text)}
}

func mutationToolConfig(t *testing.T, tools []Tool, stream ai.StreamFn) *Loop {
	t.Helper()
	loop, err := New(Config{
		Model:                       ai.Model{ID: "m", Provider: "p"},
		Stream:                      stream,
		Tools:                       tools,
		MaxTurns:                    8,
		MutationContinuationRequest: "emit the concrete change now",
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	loop.SetGrounding(&contract.IntentGrounding{
		MutationIntent: true,
		Action:         contract.GroundingMutate,
		Actions:        []contract.GroundingAction{contract.GroundingMutate},
	})
	return loop
}

// A mutation request that is answered with a plan and no action must not end
// at the evidence boundary. The loop withholds the plan and asks once for the
// concrete change; the eventual edit is the turn's real evidence.
func TestMutationPlanProseGetsOneConcreteContinuation(t *testing.T) {
	read := newScriptedTool("read", "package tools\n")
	edit := newMutationScriptedTool("edit", "edited")
	edit.result = Result{Text: "edited", Mutates: true, AffectedPaths: []string{"tools/grep.go"}}
	stream, requests := scriptedStream(
		toolCallMessage(ai.ToolCall{ID: "read-1", Name: "read", Arguments: map[string]any{"path": "tools/grep.go"}}),
		textMessage("The plan: I will change the target and then verify it."),
		toolCallMessage(ai.ToolCall{ID: "edit-1", Name: "edit", Arguments: map[string]any{"path": "tools/grep.go"}}),
		textMessage("Changed the target."),
	)
	loop := mutationToolConfig(t, []Tool{read, edit}, stream)

	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "Fix GrepTool in tools/grep.go"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := len(edit.invoked()); got != 1 {
		t.Fatalf("edit invocations = %d, want the concrete change after the plan", got)
	}
	if len(turns) != 4 {
		t.Fatalf("turns = %d, want read, withheld plan, edit, answer", len(turns))
	}
	if turns[1].Answer != AnswerNarration {
		t.Fatalf("plan disposition = %v, want narration (withheld)", turns[1].Answer)
	}
	if got := len(requests()); got != 4 {
		t.Fatalf("requests = %d, want one bounded continuation after the plan", got)
	}
}

// The correction is bounded. A second plan is not another model turn: the
// ordinary completion review owns the still-missing change.
func TestMutationPlanContinuationIsBounded(t *testing.T) {
	read := newScriptedTool("read", "package tools\n")
	edit := newMutationScriptedTool("edit", "edited")
	stream, requests := scriptedStream(
		toolCallMessage(ai.ToolCall{ID: "read-1", Name: "read", Arguments: map[string]any{"path": "tools/grep.go"}}),
		textMessage("The plan: I will change the target and then verify it."),
		textMessage("The design is mapped out for the target change."),
	)
	loop := mutationToolConfig(t, []Tool{read, edit}, stream)

	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "Fix GrepTool in tools/grep.go"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := len(edit.invoked()); got != 0 {
		t.Fatalf("edit invocations = %d, want none from prose", got)
	}
	if got := len(requests()); got != 3 {
		t.Fatalf("requests = %d, want the plan, its one continuation, and the bounded stop", got)
	}
	if len(turns) != 3 {
		t.Fatalf("turns = %d, want both prose turns retained for completion", len(turns))
	}
}

// A read-only surface cannot perform the requested mutation, so the
// continuation must not spend a request asking for an edit that authority
// withholds.
func TestMutationContinuationSkipsReadOnlySurface(t *testing.T) {
	read := newScriptedTool("read", "package tools\n")
	stream, requests := scriptedStream(textMessage("The plan: change the target later."))
	loop := mutationToolConfig(t, []Tool{read}, stream)

	if _, err := loop.Run(context.Background(), []Message{UserMessage{Text: "Fix GrepTool in tools/grep.go"}}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := len(requests()); got != 1 {
		t.Fatalf("requests = %d, want no continuation for a read-only surface", got)
	}
}

// The directive travels on the runtime suffix, not in the conversation. It is
// read by the model for that request only and never persisted as a user turn.
func TestMutationContinuationDirectiveIsRuntimeOnly(t *testing.T) {
	read := newScriptedTool("read", "package tools\n")
	edit := newMutationScriptedTool("edit", "edited")
	edit.result = Result{Text: "edited", Mutates: true}
	stream, requests := scriptedStream(
		toolCallMessage(ai.ToolCall{ID: "read-1", Name: "read", Arguments: map[string]any{"path": "tools/grep.go"}}),
		textMessage("The plan: change the target."),
		toolCallMessage(ai.ToolCall{ID: "edit-1", Name: "edit", Arguments: map[string]any{"path": "tools/grep.go"}}),
		textMessage("Changed the target."),
	)
	loop := mutationToolConfig(t, []Tool{read, edit}, stream)

	if _, err := loop.Run(context.Background(), []Message{UserMessage{Text: "Fix GrepTool in tools/grep.go"}}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	reqs := requests()
	if len(reqs) < 3 {
		t.Fatalf("requests = %d, want the continuation request", len(reqs))
	}
	continuation := reqs[2]
	found := false
	for _, message := range continuation.Messages {
		if state, ok := message.(ai.RuntimeStateMessage); ok &&
			strings.Contains(state.Text, "emit the concrete change now") {
			found = true
		}
	}
	if !found {
		t.Fatal("the mutation continuation directive did not ride the runtime suffix")
	}
}
