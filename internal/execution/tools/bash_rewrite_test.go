package tools

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
)

// A failed inline rewrite is an attempted change even though no file changed.
// Without the attempt signal it looks like an ordinary failed probe, so the
// control plane cannot bound a model that keeps retrying broken heredocs.
func TestFailedOpaqueRewriteIsAMutationAttemptAndSuggestsEdit(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is not available")
	}
	root := t.TempDir()
	path := filepath.Join(root, "styles.css")
	if err := os.WriteFile(path, []byte(".a{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	command := `python3 - <<'PY'
p = 'styles.css'
s = open(p).read()
assert s.count('.missing') == 1
s = s.replace('.missing', '.present')
open(p, 'w').write(s)
PY`
	if !CommandMayRewriteWorkspace(command, root) {
		t.Fatal("the inline rewrite was not classified as a probable workspace write")
	}
	if CommandMayRewriteWorkspace("python3 - <<'PY'\nprint(open('x').read())\nPY", root) {
		t.Fatal("a read-only heredoc was classified as a workspace rewrite")
	}
	result := NewBashTool(root).Execute(agent.Context{Ctx: context.Background()}, map[string]any{"command": command})
	if !result.IsError {
		t.Fatalf("the failed rewrite was not an error: %+v", result)
	}
	if !result.MutationAttempt {
		t.Fatalf("failed rewrite did not record a mutation attempt: %+v", result)
	}
	for _, want := range []string{"[rewrite hint]", "Prefer the edit tool", "do not rerun the same script"} {
		if !strings.Contains(result.Text, want) {
			t.Fatalf("result = %q, want %q", result.Text, want)
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != ".a{}\n" {
		t.Fatalf("the failed script changed the file: %q", data)
	}
}
