package cognition

import (
	"os"
	"path/filepath"
	"testing"
)

// TestProbeFactsSharedProbeKeepsLanguageEligibility guards the consolidation
// of marker detection into internal/project: a package.json repository must
// still be eligible for the TypeScript/JavaScript surface, and a Python source
// without a manifest must still establish Python.
func TestProbeFactsSharedProbeKeepsLanguageEligibility(t *testing.T) {
	pkgRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(pkgRoot, "package.json"),
		[]byte(`{"name":"widget"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	facts := ProbeFacts(pkgRoot)
	if !facts.HasLanguage("javascript") || !facts.HasLanguage("typescript") {
		t.Errorf("package.json facts = %+v, want JavaScript and TypeScript eligible", facts)
	}

	pyRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(pyRoot, "script.py"),
		[]byte("print('hi')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	py := ProbeFacts(pyRoot)
	if !py.Python {
		t.Fatalf("Python source without a manifest was not detected: %+v", py)
	}
}
