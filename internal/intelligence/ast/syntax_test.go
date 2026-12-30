package ast

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckSyntaxGoUsesGoParser(t *testing.T) {
	root := t.TempDir()
	validPath := filepath.Join(root, "valid.go")
	if err := os.WriteFile(validPath, []byte("package sample\n\nfunc Value() int { return 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := CheckSyntax(validPath); !got.Supported || !got.Valid || got.Adapter != "go" {
		t.Fatalf("valid Go result = %+v, want supported valid go", got)
	}

	invalidPath := filepath.Join(root, "invalid.go")
	if err := os.WriteFile(invalidPath, []byte("package sample\n\nfunc Broken( {\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := CheckSyntax(invalidPath)
	if !got.Supported || got.Valid || got.Adapter != "go" {
		t.Fatalf("invalid Go result = %+v, want supported invalid go", got)
	}
	if len(got.Issues) == 0 || got.Issues[0].Line == 0 {
		t.Fatalf("invalid Go issues = %+v, want a located parser error", got.Issues)
	}
}

func TestCheckSyntaxJSONUsesEncodingJSON(t *testing.T) {
	root := t.TempDir()
	validPath := filepath.Join(root, "valid.json")
	if err := os.WriteFile(validPath, []byte(`{"name":"range","layers":[1,2,3]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := CheckSyntax(validPath); !got.Supported || !got.Valid || got.Adapter != "encoding/json" {
		t.Fatalf("valid JSON result = %+v, want supported valid encoding/json", got)
	}

	invalidPath := filepath.Join(root, "invalid.json")
	if err := os.WriteFile(invalidPath, []byte("{\n  \"name\": \"range\",\n  \"layers\": [1, 2,\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := CheckSyntax(invalidPath)
	if !got.Supported || got.Valid || len(got.Issues) == 0 {
		t.Fatalf("invalid JSON result = %+v, want supported invalid with issue", got)
	}
	if got.Issues[0].Line != 3 {
		t.Fatalf("invalid JSON issue = %+v, want line 3", got.Issues[0])
	}
}

func TestCheckSyntaxSkipsUnsupportedAndOversizedFiles(t *testing.T) {
	root := t.TempDir()
	textPath := filepath.Join(root, "notes.txt")
	if err := os.WriteFile(textPath, []byte("{ broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := CheckSyntax(textPath); got.Supported {
		t.Fatalf("text result = %+v, want unsupported", got)
	}

	hugePath := filepath.Join(root, "huge.go")
	if err := os.WriteFile(hugePath, []byte(strings.Repeat("x", MaxSyntaxCheckBytes+1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := CheckSyntax(hugePath); got.Supported {
		t.Fatalf("oversized Go result = %+v, want skipped", got)
	}
	if got := CheckSyntax(filepath.Join(root, "missing.go")); got.Supported {
		t.Fatalf("missing Go result = %+v, want skipped", got)
	}
}
