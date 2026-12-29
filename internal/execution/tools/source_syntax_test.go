package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeSyntaxFile(t *testing.T, root, rel, body string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCheckSourceSyntaxReportsGoAndJSONWithParsers(t *testing.T) {
	root := t.TempDir()
	writeSyntaxFile(t, root, "valid.go", "package sample\n\nfunc Value() int { return 1 }\n")
	writeSyntaxFile(t, root, "broken.go", "package sample\n\nfunc Broken( {\n")
	writeSyntaxFile(t, root, "broken.json", "{\n  \"name\": \"range\",\n  \"layers\": [1, 2,\n")
	writeSyntaxFile(t, root, "notes.txt", "{ broken")

	issues := CheckSourceSyntax(root, []string{
		"valid.go", "broken.go", "broken.json", "notes.txt", "missing.go", "../outside.go",
	})
	if len(issues) != 2 {
		t.Fatalf("issues = %+v, want broken.go and broken.json only", issues)
	}
	if issues[0].Path != "broken.go" || issues[0].Parser != "go" ||
		!strings.Contains(issues[0].Detail, "at ") {
		t.Fatalf("Go issue = %+v, want path/parser/location", issues[0])
	}
	if issues[1].Path != "broken.json" || issues[1].Parser != "encoding/json" ||
		!strings.Contains(issues[1].Detail, "at ") {
		t.Fatalf("JSON issue = %+v, want path/parser/location", issues[1])
	}
}
