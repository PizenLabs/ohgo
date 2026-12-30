//go:build cgo

package ast

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCheckSyntaxJavaScriptWithTreeSitter(t *testing.T) {
	root := t.TempDir()
	validPath := filepath.Join(root, "game.js")
	valid := `(() => {
  const re = /[}\]{}]/g;
  const label = ` + "`tick \\`}\\\\`" + `;
  if (label.includes("}")) {
    return;
  }
})();
`
	if err := os.WriteFile(validPath, []byte(valid), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := CheckSyntax(validPath); !got.Supported || !got.Valid || got.Adapter == "" {
		t.Fatalf("valid JS result = %+v, want supported valid tree-sitter parse", got)
	}

	invalidPath := filepath.Join(root, "broken.js")
	if err := os.WriteFile(invalidPath, []byte("(() => {\n  function boot() {\n    console.log(1);\n  }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := CheckSyntax(invalidPath)
	if !got.Supported || got.Valid || len(got.Issues) == 0 {
		t.Fatalf("invalid JS result = %+v, want supported invalid with issue", got)
	}
	if got.Issues[0].Line == 0 {
		t.Fatalf("invalid JS issue = %+v, want located parse issue", got.Issues[0])
	}
}

func TestCheckSyntaxTypeScriptWithTreeSitter(t *testing.T) {
	root := t.TempDir()
	validPath := filepath.Join(root, "types.ts")
	if err := os.WriteFile(validPath, []byte("type Score = number;\nconst value: Score = 1;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := CheckSyntax(validPath); !got.Supported || !got.Valid {
		t.Fatalf("valid TS result = %+v, want supported valid", got)
	}
	invalidPath := filepath.Join(root, "broken.ts")
	if err := os.WriteFile(invalidPath, []byte("function broken(: number {\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := CheckSyntax(invalidPath)
	if !got.Supported || got.Valid || len(got.Issues) == 0 {
		t.Fatalf("invalid TS result = %+v, want supported invalid", got)
	}
}
