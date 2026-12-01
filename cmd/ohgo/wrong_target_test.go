package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/control/cognition"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
)

// wrongTargetStyles changes only the excluded ticker; the projects row the user
// asked about remains broken.
const wrongTargetStyles = "body{margin:0}\n.ticker__group{gap:0;padding-right:0}\n"

// A wrong-target benchmark through the production loop: the model reproduces
// and repairs the ticker while the user asked for the projects row and
// explicitly excluded the ticker. The same-target chain is internally
// consistent, so only the request's negative target constraint can reject it.
func TestWrongTargetCannotCompleteAgainstAnExcludedComponent(t *testing.T) {
	root := siteFixture(t)
	request := "Fix the projects row so it scrolls continuously without a gap. The ticker is already correct; do not change it."
	intent := workspace.BuildIntentContract(request)
	if intent.Kind != contract.ObjectiveMutation {
		t.Fatalf("intent = %+v, want mutation", intent)
	}
	facts := cognition.ProbeFacts(root)
	read := &countingTool{inner: tools.NewReadTool(root)}
	write := &countingTool{inner: tools.NewWriteTool(root)}
	script := []ai.AssistantMessage{
		callTurn("read-1", "read", map[string]any{"path": "styles.css"}),
		callTurn("verify-before", "verify", map[string]any{"checks": []any{map[string]any{"kind": "browser"}}}),
		callTurn("write-ticker", "write", map[string]any{
			"path": "styles.css", "content": wrongTargetStyles,
		}),
		callTurn("verify-after", "verify", map[string]any{"checks": []any{map[string]any{"kind": "browser"}}}),
		finalAnswer("The projects row now loops continuously with no gap."),
	}
	stream, _ := countingStream(script, callTurn("runaway", "read", map[string]any{"path": "styles.css"}))
	opts := options{root: root, settings: config.Default(), autoApprove: true}
	opts.setAuthority(workspace.Build)
	loop, err := agent.New(agent.Config{
		Model:     catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream:    stream,
		Tools:     []agent.Tool{read, write, newLoopVerifyTargetStub(agent.TargetIdentity{Kind: "browser", Primary: ".ticker__track"})},
		Authorize: opts.newSecurityGate(nil),
		MaxTurns:  20,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	shape := cognition.BuildShape(intent, cognition.ShapeParams{
		Authority: "build",
		Facts:     facts,
		Budget:    cognition.BudgetShapeFrom(loop.Budget().Snapshot()),
	})
	projector := cognition.NewProjector(shape, cognition.NewEvidenceState(), facts)
	loop.SetGrounding(intent.Grounding)
	loop.SetProjectionHook(projector.Project)
	turns, err := loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: request}})
	if err != nil && !errors.Is(err, agent.ErrTaskBlocked) {
		t.Fatalf("Run: %v", err)
	}
	if got := len(write.invoked()); got != 1 {
		t.Fatalf("the wrong target was not changed (writes=%d); the benchmark did not exercise the chain", got)
	}
	verdict := agent.EvaluateTaskCompletion(agent.CompletionInput{
		Turns:    turns,
		Contract: intent,
	})
	if verdict.Complete() {
		t.Fatalf("a wrong-target repair completed: %+v", verdict)
	}
	if !strings.Contains(strings.ToLower(verdict.Reason), "excluded") {
		t.Fatalf("reason = %q, want the excluded target named", verdict.Reason)
	}
}
