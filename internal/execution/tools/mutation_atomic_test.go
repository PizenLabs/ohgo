package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
)

func testCtx() agent.Context { return agent.Context{Ctx: context.Background()} }

func TestEditRefusesSyntaxDriftAndKeepsFileIntact(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "app.js")
	before := "function boot() {\n  run();\n}\nboot();\n"
	if err := os.WriteFile(path, []byte(before), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	tool := NewEditTool(root)
	result := tool.Execute(testCtx(), map[string]any{
		"path":       "app.js",
		"old_string": before,
		"new_string": "function boot() {\n  run();\nboot();\n",
	})
	if !result.IsError {
		t.Fatalf("edit accepted a replacement that dropped the closing brace: %+v", result)
	}
	if !strings.Contains(result.Text, "structurally invalid") {
		t.Fatalf("error = %q, want a syntax-drift refusal", result.Text)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read target: %v", err)
	}
	if string(after) != before {
		t.Fatalf("file changed despite syntax refusal:\n%s", after)
	}
}

func TestWriteRefusesUnbalancedNewSourceFile(t *testing.T) {
	root := t.TempDir()
	result := NewWriteTool(root).Execute(testCtx(), map[string]any{
		"path":    "broken.js",
		"content": "(() => {\n  console.log(1);\n",
	})
	if !result.IsError || !strings.Contains(result.Text, "structurally invalid") {
		t.Fatalf("write result = %+v, want syntax-drift refusal", result)
	}
	if _, err := os.Stat(filepath.Join(root, "broken.js")); !os.IsNotExist(err) {
		t.Fatalf("broken.js exists after refusal: %v", err)
	}
}

func TestEditAndWriteUseAtomicVerifiedReplacement(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "app.js")
	if err := os.WriteFile(path, []byte("const value = 1;\n"), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	editResult := NewEditTool(root).Execute(testCtx(), map[string]any{
		"path":       "app.js",
		"old_string": "const value = 1;",
		"new_string": "const value = 2;",
	})
	if editResult.IsError {
		t.Fatalf("valid edit failed: %+v", editResult)
	}
	details, ok := editResult.Details.(map[string]any)
	if !ok {
		t.Fatalf("edit details = %#v", editResult.Details)
	}
	if details["source_hash"] == "" || details["result_hash"] == "" {
		t.Fatalf("edit details missing content hashes: %+v", details)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat target: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o, want the original 600 preserved", info.Mode().Perm())
	}

	writeResult := NewWriteTool(root).Execute(testCtx(), map[string]any{
		"path":    "app.js",
		"content": "const value = 3;\n",
	})
	if writeResult.IsError {
		t.Fatalf("valid write failed: %+v", writeResult)
	}
	wd, ok := writeResult.Details.(map[string]any)
	if !ok || wd["result_hash"] == "" {
		t.Fatalf("write details missing result hash: %#v", writeResult.Details)
	}
}

func TestAtomicReplaceRejectsStaleSourceHash(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "note.txt")
	if err := os.WriteFile(path, []byte("changed on disk\n"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	if _, err := atomicReplaceVerified(path, []byte("stale read\n"), true, []byte("replacement\n"), 0o644); err == nil {
		t.Fatal("atomic replacement accepted a stale source hash")
	} else if !strings.Contains(err.Error(), "source changed on disk") {
		t.Fatalf("error = %q, want source drift", err)
	}
	got, readErr := os.ReadFile(path)
	if readErr != nil || string(got) != "changed on disk\n" {
		t.Fatalf("file was modified after stale-source rejection: %q (err=%v)", got, readErr)
	}
}

func TestAtomicRemoveRejectsStaleSourceHash(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "note.txt")
	if err := os.WriteFile(path, []byte("live\n"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	if _, err := atomicRemoveVerified(path, []byte("stale\n")); err == nil {
		t.Fatal("delete accepted a stale source hash")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("file was removed despite stale-source rejection: %v", err)
	}
	if _, err := atomicRemoveVerified(path, []byte("live\n")); err != nil {
		t.Fatalf("delete with current source hash failed: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("file still exists after verified delete: %v", err)
	}
}
