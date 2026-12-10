package ignore

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// A nested repository's own rules govern its contents; the enclosing
// repository's rules stop at the boundary. Without this, a root "vendor/" or
// "backend/" rule hides an entire nested project from structural discovery.
func TestIgnoredFromScopesRulesToNestedProject(t *testing.T) {
	matcher := NewRules()
	matcher.Append("", "backend/\n*.log\n")
	matcher.Append("backend", "*.tmp\n!keep.tmp\n")

	if matcher.IgnoredFrom("backend", "backend", true) {
		t.Error("the nested project root was excluded by the enclosing rule")
	}
	if !matcher.IgnoredFrom("backend", "backend/drop.tmp", false) {
		t.Error("the nested project's own rule did not apply")
	}
	if matcher.IgnoredFrom("backend", "backend/keep.tmp", false) {
		t.Error("the nested project's negation did not apply")
	}
	if matcher.IgnoredFrom("backend", "backend/drop.log", false) {
		t.Error("the enclosing repository's rule leaked into the nested project")
	}
	if !matcher.IgnoredFrom("", "backend/drop.log", false) {
		t.Error("the enclosing rule stopped applying outside the nested boundary")
	}
}

// Match returns the decisive source line so a structural snapshot can explain
// its file-count drop instead of presenting it as an unexplained absence.
func TestMatchReportsTheDecisiveRule(t *testing.T) {
	matcher := NewRules()
	matcher.Append("", "# comment\n*.log\n")
	excluded, reason := matcher.Match("a.log", false)
	if !excluded {
		t.Fatal("a.log was not excluded")
	}
	if reason != ".gitignore:2: *.log" {
		t.Errorf("reason = %q, want .gitignore:2: *.log", reason)
	}
	if excluded, reason := matcher.Match("a.go", false); excluded || reason != "" {
		t.Errorf("Match(a.go) = %v %q, want included with no reason", excluded, reason)
	}
}

// A file beneath an ignored directory is outside the boundary even when no
// rule names the file. A walk prunes the directory, but a caller holding the
// path directly (a captured entry, a changed path) must get the same answer.
func TestExcludedIncludesAncestorDirectories(t *testing.T) {
	matcher := NewRules()
	matcher.Append("", "assets/\n")

	if !matcher.Excluded("assets/logo.png", false) {
		t.Error("a file under an ignored directory was not excluded")
	}
	if !matcher.Excluded("assets", true) {
		t.Error("the ignored directory itself was not excluded")
	}
	if matcher.Excluded("src/assets.go", false) {
		t.Error("an unrelated path was excluded")
	}
}

// MatchExcluded names the ancestor rule that a walk would have pruned. A bare
// boolean cannot tell a targeted-path skip from an empty result.
func TestMatchExcludedNamesTheAncestorRule(t *testing.T) {
	matcher := NewRules()
	matcher.Append("", "assets/\n")

	excluded, reason := matcher.MatchExcluded("assets/img/logo.png", false)
	if !excluded {
		t.Fatal("a file under an ignored directory was not excluded")
	}
	if reason != ".gitignore:1: assets/" {
		t.Errorf("reason = %q, want the ignored ancestor's rule", reason)
	}
	if excluded, reason := matcher.MatchExcluded("src/assets.go", false); excluded || reason != "" {
		t.Errorf("MatchExcluded(src/assets.go) = %v %q, want included with no reason", excluded, reason)
	}
}

// Git applies ignore rules only to untracked paths. A bare rule for a binary
// (the usual "lea" line) matches a same-named source directory, so without the
// tracked exemption a committed cmd/lea/main.go disappears from repository
// scope and the project's entrypoint reads as excluded.
func TestTrackedFileStaysInScopeUnderADirectoryRule(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not available")
	}
	root := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(rel, content string) {
		t.Helper()
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runGit("init", "-q")
	write(".gitignore", "lea\n")
	write("cmd/lea/main.go", "package main\n\nfunc main() {}\n")
	runGit("add", ".gitignore")
	// The rule ignores the directory, so only a forced add tracks the file.
	runGit("add", "-f", "cmd/lea/main.go")

	matcher := New(root, true)
	if !matcher.Ignored("cmd/lea", true) {
		t.Error("the directory rule no longer matches the directory name itself")
	}
	if matcher.Prunable("cmd/lea") {
		t.Error("a directory holding tracked content was pruned from the walk")
	}
	if excluded, reason := matcher.Match("cmd/lea/main.go", false); excluded {
		t.Errorf("tracked entrypoint excluded by %q", reason)
	}
	if matcher.Excluded("cmd/lea/main.go", false) {
		t.Error("tracked entrypoint excluded through its ignored ancestor")
	}
	// The exemption is per tracked path: an untracked sibling stays ignored.
	if !matcher.Ignored("cmd/lea/extra.go", false) {
		t.Error("untracked sibling under the ignored directory was included")
	}
}

// A tree without git metadata keeps the historical rule-only answer.
func TestMatcherWithoutGitMetadataUsesRulesOnly(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("build/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	matcher := New(root, true)
	if !matcher.Prunable("build") {
		t.Error("a plain ignored directory was not prunable")
	}
}
