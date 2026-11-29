package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// "update gitignore" names .gitignore even without the leading dot. A real
// edit and a successful check must therefore be a completed mutation, not an
// ambiguous request whose only verdict is NEEDS_REVIEW.
func TestBareGitignoreMutationCompletesAfterCheck(t *testing.T) {
	root := phase4Fixture(t, true)
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte(".ohgo/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	toolSet := append(phase4ToolSet(root), tools.NewVerifyTool(root))
	resolver := structuralResolver(toolSet)
	request := "update gitignore in this project"
	intent := workspace.BuildIntentContract(request)
	if intent.Kind != workspace.ObjectiveMutation || intent.Ambiguous {
		t.Fatalf("contract = %+v, want a bounded mutation", intent)
	}
	snapshot := agent.CaptureTargets(root, intent, resolver)

	loop, _ := phase4LoopWith(t, root, toolSet, scriptedCompletionStream(
		completionReadCall(".gitignore"),
		completionEditCall(".gitignore", ".ohgo/\n", ".ohgo/\n.DS_Store\n"),
		ai.AssistantMessage{
			Content: []ai.ContentBlock{ai.ToolCall{
				ID:   "verify-call",
				Name: "verify",
				Arguments: map[string]any{"checks": []any{map[string]any{
					"kind":    "command",
					"name":    "gitignore contains the macOS rule",
					"command": "grep -q DS_Store .gitignore",
				}}},
			}},
			StopReason: ai.StopToolUse,
		},
		stopMessage(),
	))
	turns, err := loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: request}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	verdict := agent.EvaluateTaskCompletion(agent.CompletionInput{
		Turns: turns, Contract: intent, Snapshot: snapshot, Resolver: resolver, Root: root,
	})
	if !verdict.Complete() {
		t.Fatalf("a verified .gitignore edit was not complete: %s (%s)", verdict.State, verdict.Reason)
	}
}
