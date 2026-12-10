package agent

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// replayVerifyTool is a verification capability that reports a stable plan
// identity and counts executions. It is the seam the loop uses to avoid paying
// a second service lifecycle for an identical passing plan.
type replayVerifyTool struct {
	*scriptedTool
	executions atomic.Int32
}

func newReplayVerifyTool() *replayVerifyTool {
	tool := &replayVerifyTool{scriptedTool: newScriptedTool("verify", "verification: PASS")}
	tool.result = Result{
		Text:         "verification: PASS; the target answered the check",
		Executes:     true,
		Finished:     true,
		Verifies:     true,
		Verification: &VerificationEvidence{Command: "verify", Check: contract.CheckAny, Class: VerificationBehavioral},
	}
	return tool
}

func (t *replayVerifyTool) ActionClasses() []ActionClass { return []ActionClass{ActionExecute} }

func (t *replayVerifyTool) Exclusive(map[string]any) bool { return true }

func (t *replayVerifyTool) VerificationSignature(args map[string]any) (string, bool) {
	return CallSignature(t.Name(), args), true
}

func (t *replayVerifyTool) Execute(ctx Context, args map[string]any) Result {
	t.executions.Add(1)
	return t.scriptedTool.Execute(ctx, args)
}

func verifyReplayCall(id, plan string) ai.ToolCall {
	return ai.ToolCall{
		ID:   id,
		Name: "verify",
		Arguments: map[string]any{
			"checks": []any{map[string]any{"kind": "http", "url": "http://127.0.0.1:3000/" + plan}},
		},
	}
}

func replayLoop(t *testing.T, tools []Tool, stream ai.StreamFn) *Loop {
	t.Helper()
	loop, err := New(Config{
		Model:    ai.Model{ID: "m", Provider: "p"},
		Stream:   stream,
		Tools:    tools,
		MaxTurns: 8,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return loop
}

// An identical verification plan that already passed at the same workspace
// state must not run again. The replay is a reused observation, not new
// evidence, and the model is told to conclude from the recorded pass.
func TestIdenticalPassingVerificationPlanIsReplayed(t *testing.T) {
	edit := newMutationScriptedTool("edit", "edited")
	edit.result = Result{Text: "edited", Mutates: true}
	verify := newReplayVerifyTool()
	stream, _ := scriptedStream(
		toolCallMessage(ai.ToolCall{ID: "edit-1", Name: "edit", Arguments: map[string]any{"path": "app/page.tsx"}}),
		toolCallMessage(verifyReplayCall("verify-1", "home")),
		toolCallMessage(verifyReplayCall("verify-2", "home")),
		textMessage("The change is verified."),
	)
	loop := replayLoop(t, []Tool{edit, verify}, stream)

	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "Change the home route and verify it."}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := verify.executions.Load(); got != 1 {
		t.Fatalf("verify executions = %d, want the passing plan reused", got)
	}
	if len(turns) != 4 {
		t.Fatalf("turns = %d, want edit, pass, replay, answer", len(turns))
	}
	replay := turns[2].Results[0].Result
	if !replay.Reused {
		t.Fatalf("replay result = %+v, want the reused observation marker", replay)
	}
	if replay.Verifies {
		t.Fatal("a replayed result was counted as fresh verification evidence")
	}
	if !strings.Contains(replay.Text, "already passed") {
		t.Fatalf("replay text = %q, want the already-verified status", replay.Text)
	}
}

// A different plan observes different assertions, so it still runs; the
// deduplication is exact-plan only.
func TestDifferentVerificationPlanStillRuns(t *testing.T) {
	edit := newMutationScriptedTool("edit", "edited")
	edit.result = Result{Text: "edited", Mutates: true}
	verify := newReplayVerifyTool()
	stream, _ := scriptedStream(
		toolCallMessage(ai.ToolCall{ID: "edit-1", Name: "edit", Arguments: map[string]any{"path": "app/page.tsx"}}),
		toolCallMessage(verifyReplayCall("verify-1", "home")),
		toolCallMessage(verifyReplayCall("verify-2", "about")),
		textMessage("Both routes are verified."),
	)
	loop := replayLoop(t, []Tool{edit, verify}, stream)

	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "Verify both routes."}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := verify.executions.Load(); got != 2 {
		t.Fatalf("verify executions = %d, want the changed plan to run", got)
	}
	if len(turns) != 4 || turns[2].Results[0].Result.Reused {
		t.Fatalf("second plan = %+v, want a fresh execution", turns)
	}
}

// A repository change after the pass retires the record: the check now
// describes an older tree, so the same plan must run again.
func TestVerificationPlanRerunsAfterAWorkspaceChange(t *testing.T) {
	edit := newMutationScriptedTool("edit", "edited")
	edit.result = Result{Text: "edited", Mutates: true}
	verify := newReplayVerifyTool()
	stream, _ := scriptedStream(
		toolCallMessage(ai.ToolCall{ID: "edit-1", Name: "edit", Arguments: map[string]any{"path": "app/page.tsx"}}),
		toolCallMessage(verifyReplayCall("verify-1", "home")),
		toolCallMessage(ai.ToolCall{ID: "edit-2", Name: "edit", Arguments: map[string]any{"path": "app/about/page.tsx"}}),
		toolCallMessage(verifyReplayCall("verify-2", "home")),
		textMessage("The routes are verified."),
	)
	loop := replayLoop(t, []Tool{edit, verify}, stream)

	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "Change both routes and verify them."}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := verify.executions.Load(); got != 2 {
		t.Fatalf("verify executions = %d, want a re-run after the change", got)
	}
	if len(turns) != 5 {
		t.Fatalf("turns = %d, want edit, pass, edit, re-run, answer", len(turns))
	}
}
