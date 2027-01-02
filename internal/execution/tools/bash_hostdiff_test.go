package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
)

// A host heredoc write runs outside agent-tx. The result still carries a
// unified diff so the transcript can render a coloured mutation card instead
// of an unhighlighted heredoc dump.
func TestBashHostHeredocWriteEmitsUnifiedDiff(t *testing.T) {
	root := t.TempDir()
	command := "cat > game.js << 'JS'\nconst score = 1\nconsole.log(score)\nJS"
	result := NewBashTool(root).Execute(agent.Context{Ctx: context.Background()}, map[string]any{"command": command})
	if result.IsError {
		t.Fatalf("heredoc write failed: %s", result.Text)
	}
	details, ok := result.Details.(map[string]any)
	if !ok {
		t.Fatalf("details = %#v, want a map", result.Details)
	}
	if got := details["path"]; got != "game.js" {
		t.Fatalf("path = %v, want game.js", got)
	}
	if got := details["operation"]; got != "CREATE" {
		t.Fatalf("operation = %v, want CREATE", got)
	}
	diffText, _ := details["diff"].(string)
	for _, want := range []string{
		"diff --git a/game.js b/game.js",
		"--- a/game.js",
		"+++ b/game.js",
		"+const score = 1",
	} {
		if !strings.Contains(diffText, want) {
			t.Fatalf("diff missing %q:\n%s", want, diffText)
		}
	}
}

// Overwriting an existing host file reports both sides of the change, so the
// diff renderer can tint deletions and additions.
func TestBashHostRedirectReportsModifiedFileDiff(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "style.css")
	if err := os.WriteFile(path, []byte("body { color: red; }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	result := NewBashTool(root).Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"command": "printf 'body { color: blue; }\\n' > style.css",
	})
	if result.IsError {
		t.Fatalf("redirect write failed: %s", result.Text)
	}
	details, _ := result.Details.(map[string]any)
	diffText, _ := details["diff"].(string)
	for _, want := range []string{"-body { color: red; }", "+body { color: blue; }"} {
		if !strings.Contains(diffText, want) {
			t.Fatalf("diff missing %q:\n%s", want, diffText)
		}
	}
	if got := details["operation"]; got != "MODIFY" {
		t.Fatalf("operation = %v, want MODIFY", got)
	}
}
