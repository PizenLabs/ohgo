package agent

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

func TestCompletionAppliesParserBackedFinalSourceCheck(t *testing.T) {
	root := t.TempDir()
	writeSourceFile(t, root, "game.js", "(() => {\n  boot();\n})();\n")
	turns := []Turn{
		changedSourceTurn("game.js"),
		classedVerification(VerificationBehavioral, contract.CheckAny),
		answerTurn("Created game.js."),
	}
	base := CompletionInput{Turns: turns, Contract: sourceInvariantContract(), Root: root}
	if clean := EvaluateTaskCompletion(base); !clean.Complete() {
		t.Fatalf("completion without a parser issue = %s, want complete: %s", clean.State, clean.Reason)
	}

	var gotRoot string
	var gotPaths []string
	base.SourceSyntax = func(root string, paths []string) []SourceSyntaxIssue {
		gotRoot = root
		gotPaths = append([]string(nil), paths...)
		return []SourceSyntaxIssue{{
			Path: "game.js", Parser: "tree-sitter-javascript",
			Detail: "missing syntax element at 4:1",
		}}
	}
	rejected := EvaluateTaskCompletion(base)
	if rejected.Complete() {
		t.Fatalf("completion = %s, want review for a parser rejection", rejected.State)
	}
	for _, want := range []string{
		"parser-backed final verification rejected changed source",
		"game.js", "tree-sitter-javascript", "missing syntax element at 4:1",
	} {
		if !strings.Contains(rejected.Reason, want) {
			t.Fatalf("reason = %q, want %q", rejected.Reason, want)
		}
	}
	if gotRoot != root {
		t.Fatalf("checker root = %q, want %q", gotRoot, root)
	}
	if len(gotPaths) != 1 || gotPaths[0] != "game.js" {
		t.Fatalf("checker paths = %v, want [game.js]", gotPaths)
	}
}

func TestCompletionBoundsParserBackedSyntaxReasons(t *testing.T) {
	root := t.TempDir()
	writeSourceFile(t, root, "a.js", "const a = 1;\n")
	turns := []Turn{
		changedSourceTurn("a.js"),
		classedVerification(VerificationBehavioral, contract.CheckAny),
		answerTurn("Updated a.js."),
	}
	issues := make([]SourceSyntaxIssue, 0, 7)
	for _, name := range []string{"g.js", "f.js", "e.js", "d.js", "c.js", "b.js", "a.js"} {
		issues = append(issues, SourceSyntaxIssue{Path: name, Parser: "p", Detail: "syntax error"})
	}
	verdict := EvaluateTaskCompletion(CompletionInput{
		Turns: turns, Contract: sourceInvariantContract(), Root: root,
		SourceSyntax: func(string, []string) []SourceSyntaxIssue { return issues },
	})
	if verdict.Complete() {
		t.Fatal("parser rejections completed")
	}
	if !strings.Contains(verdict.Reason, "a.js: p: syntax error") ||
		!strings.Contains(verdict.Reason, "(+2 more)") {
		t.Fatalf("reason = %q, want sorted bounded issues", verdict.Reason)
	}
}
