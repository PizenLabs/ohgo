package tools

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestExternalSyntaxFallbackNodeUsesOptInCommand(t *testing.T) {
	root := t.TempDir()
	writeSyntaxFile(t, root, "game.js", "(() => {\n  const broken = ;\n})();\n")
	file := finalSyntaxFile{
		rel: "game.js",
		abs: filepath.Join(root, "game.js"),
		ext: ".js",
	}
	var calls [][]string
	options := SourceSyntaxOptions{
		ExternalJSFallback: true,
		LookPath: func(name string) (string, error) {
			if name != "node" {
				return "", errors.New("not found")
			}
			return "/fake/node", nil
		},
		Run: func(_ context.Context, binary string, args []string, dir string) ExternalSyntaxRun {
			calls = append(calls, append([]string{binary, dir}, args...))
			return ExternalSyntaxRun{
				Started: true, ExitCode: 1,
				Output: filepath.Join(root, "game.js") + ":2\nSyntaxError: Unexpected token ';'\n    at checkSyntax",
			}
		},
	}
	issues := externalSyntaxIssues(root, []finalSyntaxFile{file}, options)
	if len(calls) != 1 || calls[0][0] != "/fake/node" || calls[0][2] != "--check" || calls[0][3] != file.abs {
		t.Fatalf("node calls = %v, want one --check invocation", calls)
	}
	if len(issues) != 1 {
		t.Fatalf("issues = %+v, want one node rejection", issues)
	}
	issue := issues[0]
	if issue.Path != "game.js" || issue.Parser != "node --check" ||
		!strings.Contains(issue.Detail, "SyntaxError: Unexpected token ';'") ||
		!strings.Contains(issue.Detail, "at 2") {
		t.Fatalf("node issue = %+v", issue)
	}
}

func TestExternalSyntaxFallbackTypeScriptFiltersChangedFiles(t *testing.T) {
	root := t.TempDir()
	writeSyntaxFile(t, root, "tsconfig.json", `{"compilerOptions":{"strict":true,"noEmit":true}}`)
	writeSyntaxFile(t, root, "src/bad.ts", "const value: number = ;\n")
	writeSyntaxFile(t, root, "src/good.ts", "const value: number = 1;\n")
	writeSyntaxFile(t, root, "src/other.ts", "const other = 1;\n")
	configPath := filepath.Join(root, "tsconfig.json")
	bad := finalSyntaxFile{rel: "src/bad.ts", abs: filepath.Join(root, "src/bad.ts"), ext: ".ts"}
	good := finalSyntaxFile{rel: "src/good.ts", abs: filepath.Join(root, "src/good.ts"), ext: ".ts"}

	var calls [][]string
	options := SourceSyntaxOptions{
		ExternalJSFallback: true,
		LookPath: func(name string) (string, error) {
			if name != "tsc" {
				return "", errors.New("not found")
			}
			return "/fake/tsc", nil
		},
		Run: func(_ context.Context, binary string, args []string, dir string) ExternalSyntaxRun {
			calls = append(calls, append([]string{binary, dir}, args...))
			return ExternalSyntaxRun{
				Started: true, ExitCode: 2,
				Output: strings.Join([]string{
					`src/other.ts(1,1): error TS2304: unrelated pre-existing error`,
					`src/bad.ts(1,22): error TS1109: Expression expected.`,
					`src/bad.ts(1,23): error TS1128: Declaration or statement expected.`,
				}, "\n"),
			}
		},
	}
	issues := checkTypeScriptSyntax(root, "/fake/tsc", []finalSyntaxFile{bad, good}, options)
	if len(calls) != 1 {
		t.Fatalf("tsc calls = %d, want one grouped project run", len(calls))
	}
	if calls[0][2] != "--noEmit" || !containsSyntaxString(calls[0], "-p") || !containsSyntaxString(calls[0], configPath) {
		t.Fatalf("tsc args = %v, want --noEmit -p %s", calls[0], configPath)
	}
	if len(issues) != 1 || issues[0].Path != "src/bad.ts" || issues[0].Parser != "tsc --noEmit" {
		t.Fatalf("tsc issues = %+v, want only changed bad.ts", issues)
	}
	if !strings.Contains(issues[0].Detail, "Expression expected") ||
		!strings.Contains(issues[0].Detail, "(+1 more)") {
		t.Fatalf("tsc detail = %q, want first diagnostic and count", issues[0].Detail)
	}
}

func TestExternalSyntaxFallbackSkipsMissingBinaries(t *testing.T) {
	root := t.TempDir()
	writeSyntaxFile(t, root, "game.js", "const broken = ;\n")
	file := finalSyntaxFile{rel: "game.js", abs: filepath.Join(root, "game.js"), ext: ".js"}
	options := SourceSyntaxOptions{
		ExternalJSFallback: true,
		LookPath:           func(string) (string, error) { return "", errors.New("missing") },
		Run: func(context.Context, string, []string, string) ExternalSyntaxRun {
			t.Fatal("runner called for a missing binary")
			return ExternalSyntaxRun{}
		},
	}
	if issues := externalSyntaxIssues(root, []finalSyntaxFile{file}, options); len(issues) != 0 {
		t.Fatalf("issues = %+v, want skipped missing binary", issues)
	}
}

func containsSyntaxString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
