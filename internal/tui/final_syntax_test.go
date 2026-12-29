package tui

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

func TestProgramSourceSyntaxHookReachesTaskOutcome(t *testing.T) {
	root := t.TempDir()
	calls := 0
	p := NewProgram(nil, "test", 0, WithSourceSyntax(func(root string, paths []string) []agent.SourceSyntaxIssue {
		calls++
		if len(paths) != 1 || paths[0] != "game.js" {
			t.Fatalf("syntax paths = %v, want [game.js]", paths)
		}
		return []agent.SourceSyntaxIssue{{
			Path: "game.js", Parser: "tree-sitter-javascript",
			Detail: "missing syntax element at 4:1",
		}}
	}))
	intent := contract.IntentContract{
		Kind:                contract.ObjectiveMutation,
		Objective:           "create a complete target shooting game",
		BehavioralObjective: true,
		Verification:        []contract.VerificationRequirement{{Kind: contract.VerifyAny}},
		MutationScope:       contract.MutationScope{Kind: contract.MutationScopeWorkspace},
	}
	turns := []agent.Turn{
		{Results: []agent.ToolOutcome{{ToolName: "write",
			Args: map[string]any{"path": "game.js"},
			Result: agent.Result{
				Text: "wrote", Mutates: true, AffectedPaths: []string{"game.js"},
				Details: map[string]any{"path": "game.js"},
			}}}},
		{Results: []agent.ToolOutcome{{ToolName: "verify",
			Result: agent.Result{
				Text: "verification: PASS", Executes: true, Finished: true, Verifies: true,
				Verification: &agent.VerificationEvidence{
					Command: "node --check game.js", Check: contract.CheckAny,
					Class: agent.VerificationBehavioral,
				},
			}}}},
		{Assistant: ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.TextContent{Text: "Created the game."}},
			StopReason: ai.StopEndTurn,
		}},
	}
	out := classifyTaskOutcomeWithSourceSyntax(nil, turns, intent,
		&agent.TargetSnapshot{Root: root}, nil, "", false,
		agent.EvidenceProvenance{}, agent.MutationProvenance{}, "", projectionLimit{}, p.sourceSyntax)
	if calls != 1 {
		t.Fatalf("source syntax calls = %d, want 1", calls)
	}
	if out.Action != taskActionReview {
		t.Fatalf("action = %v, want review", out.Action)
	}
	for _, want := range []string{"parser-backed final verification", "game.js", "tree-sitter-javascript"} {
		if !strings.Contains(out.Reason, want) {
			t.Fatalf("reason = %q, want %q", out.Reason, want)
		}
	}
}

func TestFooterCountsNodeCheckAsCheckAttempt(t *testing.T) {
	if !isCheckCommand("node --check game.js") {
		t.Fatal("node --check was not recognized as a check command")
	}
	if isCheckCommand("node server.js") {
		t.Fatal("a plain node server run was misclassified as a check")
	}
}
