package tools

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestExternalSyntaxFallbackWithAvailableRealParsers(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not installed")
	}
	root := t.TempDir()
	writeSyntaxFile(t, root, "good.js", "(() => {\n  boot();\n})();\n")
	writeSyntaxFile(t, root, "bad.js", "(() => {\n  function boot() {\n    console.log(1);\n  }\n")
	options := SourceSyntaxOptions{ExternalJSFallback: true}
	issues := externalSyntaxIssues(root, []finalSyntaxFile{
		{rel: "good.js", abs: filepath.Join(root, "good.js"), ext: ".js"},
		{rel: "bad.js", abs: filepath.Join(root, "bad.js"), ext: ".js"},
	}, options)
	if len(issues) != 1 || issues[0].Path != "bad.js" || issues[0].Parser != "node --check" ||
		!strings.Contains(issues[0].Detail, "SyntaxError") {
		t.Fatalf("node fallback issues = %+v, want bad.js syntax error", issues)
	}

	if _, err := exec.LookPath("tsc"); err != nil {
		t.Skip("tsc is not installed")
	}
	writeSyntaxFile(t, root, "tsconfig.json", `{"compilerOptions":{"strict":true,"noEmit":true}}`)
	writeSyntaxFile(t, root, "good.ts", "const value: number = 1;\n")
	writeSyntaxFile(t, root, "bad.ts", "const value: number = ;\n")
	tsIssues := externalSyntaxIssues(root, []finalSyntaxFile{
		{rel: "good.ts", abs: filepath.Join(root, "good.ts"), ext: ".ts"},
		{rel: "bad.ts", abs: filepath.Join(root, "bad.ts"), ext: ".ts"},
	}, options)
	if len(tsIssues) != 1 || tsIssues[0].Path != "bad.ts" || tsIssues[0].Parser != "tsc --noEmit" ||
		!strings.Contains(tsIssues[0].Detail, "TS") {
		t.Fatalf("tsc fallback issues = %+v, want bad.ts typescript error", tsIssues)
	}
}
