//go:build cgo

package tools

import (
	"context"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

func TestCheckSourceSyntaxReportsJavaScript(t *testing.T) {
	root := t.TempDir()
	writeSyntaxFile(t, root, "game.js", "(() => {\n  const re = /[}]/g;\n  console.log(re);\n})();\n")
	writeSyntaxFile(t, root, "broken.js", "(() => {\n  function boot() {\n    console.log(1);\n  }\n")
	issues := CheckSourceSyntax(root, []string{"game.js", "broken.js"})
	if len(issues) != 1 {
		t.Fatalf("issues = %+v, want only broken.js", issues)
	}
	if issues[0].Path != "broken.js" || !strings.Contains(issues[0].Parser, "javascript") ||
		!strings.Contains(issues[0].Detail, "at ") {
		t.Fatalf("JS issue = %+v, want tree-sitter path/location", issues[0])
	}
}

func TestBuiltInParserWinsOverExternalFallback(t *testing.T) {
	root := t.TempDir()
	writeSyntaxFile(t, root, "broken.js", "(() => {\n  const value = ;\n})();\n")
	issues := CheckSourceSyntaxWithOptions(root, []string{"broken.js"}, SourceSyntaxOptions{
		ExternalJSFallback: true,
		LookPath: func(string) (string, error) {
			t.Fatal("external lookup ran while tree-sitter was available")
			return "", nil
		},
		Run: func(context.Context, string, []string, string) ExternalSyntaxRun {
			t.Fatal("external parser ran while tree-sitter was available")
			return ExternalSyntaxRun{}
		},
	})
	if len(issues) != 1 || !strings.Contains(issues[0].Parser, "javascript") {
		t.Fatalf("issues = %+v, want built-in tree-sitter rejection", issues)
	}
}

// A gamee-style HTML/CSS/JS final state is checked by the real parser only at
// completion. Valid JS settles; a missing closing IIFE produces a concrete
// parser-backed review reason instead of a silent completion.
func TestParserBackedFinalVerificationOnGameeSource(t *testing.T) {
	root := t.TempDir()
	writeSyntaxFile(t, root, "index.html", "<!doctype html><canvas id=\"range\"></canvas>\n")
	writeSyntaxFile(t, root, "styles.css", "body { margin: 0; }\n")
	writeSyntaxFile(t, root, "game.js", "(() => {\n  function boot() { return 1; }\n  boot();\n})();\n")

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
	input := agent.CompletionInput{
		Turns: turns, Contract: intent, Root: root, SourceSyntax: CheckSourceSyntax,
	}
	if verdict := agent.EvaluateTaskCompletion(input); !verdict.Complete() {
		t.Fatalf("valid gamee source did not complete: %s (%s)", verdict.State, verdict.Reason)
	}

	writeSyntaxFile(t, root, "game.js", "(() => {\n  function boot() {\n    console.log(1);\n  }\n")
	rejected := agent.EvaluateTaskCompletion(input)
	if rejected.Complete() {
		t.Fatal("syntax-broken gamee source completed")
	}
	for _, want := range []string{"parser-backed final verification rejected changed source", "game.js"} {
		if !strings.Contains(rejected.Reason, want) {
			t.Fatalf("reason = %q, want %q", rejected.Reason, want)
		}
	}
}
