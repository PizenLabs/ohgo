//go:build !cgo

package tools

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestSourceSyntaxFallbackIsOptInWithoutCgo(t *testing.T) {
	root := t.TempDir()
	writeSyntaxFile(t, root, "game.js", "(() => {\n  const broken = ;\n})();\n")
	broken := filepath.Join(root, "game.js")
	options := SourceSyntaxOptions{
		LookPath: func(name string) (string, error) {
			if name == "node" {
				return "/fake/node", nil
			}
			return "", errors.New("missing")
		},
		Run: func(context.Context, string, []string, string) ExternalSyntaxRun {
			return ExternalSyntaxRun{
				Started: true, ExitCode: 1,
				Output: broken + ":2\nSyntaxError: Unexpected token ';'",
			}
		},
	}
	if issues := CheckSourceSyntaxWithOptions(root, []string{"game.js"}, options); len(issues) != 0 {
		t.Fatalf("issues without opt-in = %+v, want none without tree-sitter", issues)
	}
	options.ExternalJSFallback = true
	issues := CheckSourceSyntaxWithOptions(root, []string{"game.js"}, options)
	if len(issues) != 1 || issues[0].Parser != "node --check" || issues[0].Path != "game.js" {
		t.Fatalf("opt-in issues = %+v, want node fallback rejection", issues)
	}
}
