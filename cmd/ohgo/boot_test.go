package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/project"
	"github.com/PizenLabs/ohgo/internal/startup"
)

// TestInitProjectCreatesIdentityWithoutPrompt is the CI bootstrap contract:
// the explicit flag records the same defaults the interactive gate suggests
// and makes the next `run` resolvable. A regression would leave CI stuck on
// the initialization gate with no non-interactive path.
func TestInitProjectCreatesIdentityWithoutPrompt(t *testing.T) {
	root := t.TempDir()

	id, err := initProject(root, config.Settings{})
	if err != nil {
		t.Fatalf("initProject: %v", err)
	}
	d := startup.Discover(root)
	if !d.ProjectFound || !d.Project.Complete() {
		t.Fatalf("project not complete after init: %+v", d.Project)
	}
	if d.Project.ID != id {
		t.Fatalf("id = %q, want %q", d.Project.ID, id)
	}
	if d.Project.Name != filepath.Base(root) {
		t.Fatalf("name = %q, want the directory name %q", d.Project.Name, filepath.Base(root))
	}
	if !d.OhgoIgnored {
		t.Fatal(".ohgo/ was not added to .gitignore")
	}

	// Re-running the explicit init must not mint a new identity.
	again, err := initProject(root, config.Settings{})
	if err != nil {
		t.Fatalf("second initProject: %v", err)
	}
	if again != id {
		t.Fatalf("second init changed the id: %q -> %q", id, again)
	}
}

// TestBootProjectIsReadOnly pins the one-shot contract: resolving the project
// identity for a command that cannot show the initialization gate must never
// create .ohgo/. An uninitialized project is reported, not initialized.
func TestBootProjectIsReadOnly(t *testing.T) {
	root := t.TempDir()

	if _, err := bootProject(root); err == nil {
		t.Fatal("bootProject succeeded for an uninitialized directory")
	}
	if _, err := os.Stat(filepath.Join(root, project.DirName)); !os.IsNotExist(err) {
		t.Errorf("bootProject created .ohgo: %v", err)
	}
}

// TestBootProjectLoadsInitialized is the fast path: an initialized project
// resolves its stable id and nothing is recreated.
func TestBootProjectLoadsInitialized(t *testing.T) {
	root := t.TempDir()
	created, err := project.Ensure(root)
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	before, err := os.ReadFile(project.Path(root))
	if err != nil {
		t.Fatal(err)
	}

	id, err := bootProject(root)
	if err != nil {
		t.Fatalf("bootProject: %v", err)
	}
	if id != created.ID {
		t.Errorf("id = %q, want the stable %q", id, created.ID)
	}
	after, err := os.ReadFile(project.Path(root))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Errorf("project.yml rewritten:\nbefore %q\nafter  %q", before, after)
	}
}

// TestRunCommandRefusesUninitializedProject is the end-to-end guard for the
// reported defect: `ohgo run` in a fresh directory must fail with a clear
// instruction rather than silently creating .ohgo/.
func TestRunCommandRefusesUninitializedProject(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("OHGO_HISTORY_FILE", "")
	root := t.TempDir()

	cmd := rootCmd()
	cmd.SetArgs([]string{"run", "--dir", root, "--no-tools", "hello"})
	err := cmd.Execute()
	if err == nil {
		t.Fatal("ohgo run succeeded on an uninitialized project")
	}
	if !strings.Contains(err.Error(), "not initialized") {
		t.Errorf("error = %q, want it to name the uninitialized project", err)
	}
	if _, statErr := os.Stat(filepath.Join(root, project.DirName)); !os.IsNotExist(statErr) {
		t.Errorf("ohgo run created .ohgo: %v", statErr)
	}
}

// In a Git repository, initProject must keep the runtime ignore rule out of
// the tracked .gitignore: appending it there dirtied a clean checkout before
// the first turn and left a stale mutation in the run evidence.
func TestInitProjectDoesNotDirtyGitignoreInGitRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Skipf("git init: %v %s", err, out)
	}
	original := "*.log\n"
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := initProject(root, config.Settings{}); err != nil {
		t.Fatalf("initProject: %v", err)
	}
	after, err := os.ReadFile(filepath.Join(root, ".gitignore"))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != original {
		t.Fatalf(".gitignore mutated:\n%s", after)
	}
	exclude, err := os.ReadFile(filepath.Join(root, ".git", "info", "exclude"))
	if err != nil {
		t.Fatalf("read local exclude: %v", err)
	}
	if !strings.Contains(string(exclude), ".ohgo/") {
		t.Fatalf(".git/info/exclude = %q, want .ohgo/ rule", exclude)
	}
	if d := startup.Discover(root); !d.OhgoIgnored {
		t.Fatal("discovery did not report .ohgo/ ignored through local exclude")
	}
}
