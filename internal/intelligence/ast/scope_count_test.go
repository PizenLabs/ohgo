package ast

import (
	"context"
	"testing"
)

// The snapshot header and the packages view must count the same identities.
// Go packages come from the module graph and every other language comes from
// the record aggregates; counting only the graph made the header disagree with
// the view by one per non-Go package.
func TestSnapshotPackageCountIncludesNonGoPackages(t *testing.T) {
	root := graphFixture(t, map[string]string{
		"a/a.go":       "package a\n\nfunc A() {}\n",
		"tool/tool.py": "x = 1\n",
	})
	idx := mustIndex(t, root)

	// A parsed non-Go record is what the packages view aggregates. Parse state
	// is forced so the test does not depend on a tree-sitter adapter in the
	// build under test.
	idx.mu.Lock()
	rec := idx.files["tool/tool.py"]
	rec.parsed = true
	rec.partial = false
	rec.err = nil
	rec.language = string(LanguagePython)
	rec.packageName = "tool"
	idx.files["tool/tool.py"] = rec
	info := idx.infoLocked()
	aggregates := len(idx.languagePackagesLocked(PackageQuery{}, "", false))
	idx.mu.Unlock()

	if aggregates != 1 {
		t.Fatalf("language package aggregates = %d, want 1", aggregates)
	}
	if info.Packages != 2 {
		t.Fatalf("snapshot packages = %d, want 1 Go package + 1 Python package", info.Packages)
	}
}

// prunableScope models a repository scope that knows an ignored directory still
// holds tracked content: membership says excluded, the walk must descend.
type prunableScope struct {
	root string
}

func (s prunableScope) Ignored(rel string, isDir bool) bool { return rel == s.root }

func (s prunableScope) Prunable(rel string) bool { return false }

func (s prunableScope) Fingerprint() string { return "prunable-scope-v1" }

// A committed entrypoint beneath a directory a rule names stays in the
// snapshot. Pruning on the directory-level rule alone made the source tree
// PARTIAL and the entrypoint read as excluded even though git tracks it.
func TestScopePrunerKeepsTrackedContentUnderAnIgnoredDirectory(t *testing.T) {
	root := graphFixture(t, map[string]string{
		"cmd/lea/main.go": "package main\n\nfunc main() {}\n",
	})
	idx, err := NewIndexWithOptions(root, IndexOptions{Scope: prunableScope{root: "cmd/lea"}})
	if err != nil {
		t.Fatalf("NewIndexWithOptions: %v", err)
	}
	files, err := idx.Files(context.Background(), FileQuery{})
	if err != nil {
		t.Fatalf("Files: %v", err)
	}
	found := false
	for _, file := range files.Files {
		if file.Path == "cmd/lea/main.go" {
			found = true
		}
	}
	if !found {
		t.Fatalf("tracked entrypoint missing from the inventory: %+v", files.Files)
	}
	info := idx.Info()
	if len(info.ExcludedRoots) != 0 {
		t.Fatalf("tracked directory reported as excluded: %+v", info.ExcludedRoots)
	}
	if !info.ScopeComplete {
		t.Error("scope reported incomplete although the tracked directory was descended")
	}
}
