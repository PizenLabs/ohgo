package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/PizenLabs/ohgo/internal/startup"
)

// The live reader must see the commit the startup snapshot predates: after a
// commit the dirty counts clear and the summary names the clean tree.
func TestGitStatusReaderReflectsCommit(t *testing.T) {
	if !startup.GitAvailable() {
		t.Skip("git is unavailable")
	}
	root := commitTestRepo(t)
	if err := os.WriteFile(filepath.Join(root, "base.txt"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "hana.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	read := gitStatusReader(root)
	dirty := read()
	if !dirty.Known || dirty.Branch == "" {
		t.Fatalf("dirty status = %+v, want a measured branch", dirty)
	}
	if dirty.Modified != 1 || dirty.Untracked != 1 || dirty.Staged != 0 {
		t.Fatalf("dirty counts = %+v, want 1 modified and 1 untracked", dirty)
	}

	runGit(t, root, "add", "-A")
	runGit(t, root, "commit", "-qm", "commit changes")

	clean := read()
	if !clean.Known || clean.Status != "clean" || clean.Branch != dirty.Branch {
		t.Fatalf("clean status = %+v, want the same branch reported clean", clean)
	}
	if clean.Staged != 0 || clean.Modified != 0 || clean.Untracked != 0 {
		t.Fatalf("clean counts = %+v, want no changes after the commit", clean)
	}
}
