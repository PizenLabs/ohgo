package commit

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// compactFixture builds the fragmented tree /commit -a must preserve by
// default and --compact must coalesce: two independent source changes plus
// many single-file documentation and configuration changes in two directories.
func compactFixture(t *testing.T) string {
	t.Helper()
	repo := newTestRepo(t)
	initialCommit(t, repo, "base.txt", "base\n")
	initialCommit(t, repo, "internal/leftpkg/left.go", "package leftpkg\n")
	initialCommit(t, repo, "internal/rightpkg/right.go", "package rightpkg\n")
	writeTestFile(t, repo, "internal/leftpkg/left.go", "package leftpkg\n\nfunc Left() {}\n")
	writeTestFile(t, repo, "internal/rightpkg/right.go", "package rightpkg\n\nfunc Right() {}\n")

	for i := 1; i <= 20; i++ {
		writeTestFile(t, repo, fmt.Sprintf("src/data/posts/note-%02d.md", i),
			fmt.Sprintf("# note %02d\n", i))
	}
	for i, name := range []string{"cfg-one", "cfg-two", "cfg-three", "cfg-four"} {
		writeTestFile(t, repo, "config/"+name+".conf", fmt.Sprintf("key = %d\n", i))
	}
	writeTestFile(t, repo, ".ohgo/internal-state", "local\n")
	return repo
}

// groupedPaths flattens every committable group path in a plan.
func groupedPaths(plan *Plan) []string {
	var paths []string
	for _, group := range plan.Groups {
		for _, file := range group.Files {
			paths = append(paths, file.Path)
		}
	}
	sort.Strings(paths)
	return paths
}

// TestCompactCoalescesFragmentsWithoutWideningThePlan proves the default plan
// keeps atomic splits and the compact plan merges only fragmentation, with the
// same files and the same exclusions.
func TestCompactCoalescesFragmentsWithoutWideningThePlan(t *testing.T) {
	repo := compactFixture(t)

	atomic, err := (&Service{Root: repo}).Plan(context.Background())
	if err != nil {
		t.Fatalf("default Plan: %v", err)
	}
	compact, err := (&Service{Root: repo, Compact: true}).Plan(context.Background())
	if err != nil {
		t.Fatalf("compact Plan: %v", err)
	}
	if !compact.Compact {
		t.Error("compact plan did not record the coalescing mode")
	}
	if len(compact.Groups) >= len(atomic.Groups) {
		t.Fatalf("groups = %d compact vs %d atomic, want fewer coalesced steps",
			len(compact.Groups), len(atomic.Groups))
	}
	if got, want := groupedPaths(compact), groupedPaths(atomic); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("compact paths differ from atomic paths:\ncompact=%v\natomic=%v", got, want)
	}

	// The twenty posts are one review step, not twenty.
	posts, cfg := -1, -1
	for i, group := range compact.Groups {
		for _, file := range group.Files {
			if strings.HasPrefix(file.Path, "src/data/posts/") {
				posts = i
			}
			if strings.HasPrefix(file.Path, "config/") {
				cfg = i
			}
		}
	}
	if posts < 0 || len(compact.Groups[posts].Files) != 20 {
		t.Fatalf("posts group = %+v, want all 20 posts coalesced",
			compact.Groups[posts])
	}
	if cfg < 0 || len(compact.Groups[cfg].Files) != 4 {
		t.Fatalf("config group = %+v, want all 4 configs coalesced",
			compact.Groups[cfg])
	}

	// .ohgo state is never committable, in either mode.
	for _, plan := range []*Plan{atomic, compact} {
		if err := plan.validateAccounting(); err != nil {
			t.Errorf("accounting: %v", err)
		}
		if containsPath(plan.Internal, ".ohgo/internal-state") == false {
			t.Error(".ohgo state disappeared from the internal projection")
		}
		for _, group := range plan.Groups {
			for _, file := range group.Files {
				if strings.HasPrefix(file.Path, ".ohgo/") {
					t.Errorf("internal path %q entered a commit group", file.Path)
				}
			}
		}
	}

	// A later group proposal must reproduce the coalesced key and path set;
	// otherwise the plan would be reported stale for its own first step.
	group := compact.Groups[posts]
	snapshot, err := buildSnapshot(context.Background(), discoverRepo(t, repo), snapshotRequest{
		Selection:       SelectionGroup,
		GroupKey:        group.Key,
		ExpectedPaths:   groupPaths(group),
		PlanFingerprint: compact.Fingerprint,
		Compact:         true,
	})
	if err != nil {
		t.Fatalf("coalesced group snapshot: %v", err)
	}
	if len(snapshot.Scope) != 20 {
		t.Errorf("coalesced proposal scope = %d files, want 20", len(snapshot.Scope))
	}
}

// TestCompactIntentCoalescesAGlobalRemovalAcrossDirectories proves the second
// coalescing rule: one uniform cross-cutting operation in support material
// becomes one review step even when the files live in different directories.
func TestCompactIntentCoalescesAGlobalRemovalAcrossDirectories(t *testing.T) {
	repo := newTestRepo(t)
	initialCommit(t, repo, "base.txt", "base\n")
	initialCommit(t, repo, "internal/leftpkg/left.go", "package leftpkg\n")
	initialCommit(t, repo, "internal/rightpkg/right.go", "package rightpkg\n")
	writeTestFile(t, repo, "internal/leftpkg/left.go", "package leftpkg\n\nfunc Left() {}\n")
	writeTestFile(t, repo, "internal/rightpkg/right.go", "package rightpkg\n\nfunc Right() {}\n")
	for i, dir := range []string{"docs/a", "docs/b", "assets/a", "assets/b"} {
		initialCommit(t, repo, dir+"/logo.md", fmt.Sprintf("# image %d\n", i))
	}
	for _, dir := range []string{"docs/a", "docs/b", "assets/a", "assets/b"} {
		if err := os.Remove(filepath.Join(repo, dir, "logo.md")); err != nil {
			t.Fatalf("remove %s: %v", dir, err)
		}
	}

	atomic, err := (&Service{Root: repo}).Plan(context.Background())
	if err != nil {
		t.Fatalf("default Plan: %v", err)
	}
	compact, err := (&Service{Root: repo, Compact: true}).Plan(context.Background())
	if err != nil {
		t.Fatalf("compact Plan: %v", err)
	}
	if len(compact.Groups) >= len(atomic.Groups) {
		t.Fatalf("groups = %d compact vs %d atomic, want the cross-directory removal coalesced",
			len(compact.Groups), len(atomic.Groups))
	}
	removed := 0
	for _, group := range compact.Groups {
		for _, file := range group.Files {
			if strings.HasSuffix(file.Path, "/logo.md") {
				removed++
			}
		}
	}
	if removed != 4 {
		t.Errorf("coalesced removal paths = %d, want all 4 preserved", removed)
	}
	if got, want := groupedPaths(compact), groupedPaths(atomic); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("compact removal paths differ from atomic paths:\ncompact=%v\natomic=%v", got, want)
	}
}
