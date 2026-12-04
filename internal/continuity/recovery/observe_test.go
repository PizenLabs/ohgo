package recovery

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
)

// An opaque execution's edit is attributed per batch: the first observation
// reports it with a diff, a second observation of an unchanged workspace
// reports nothing, and a later edit reports only its own delta.
func TestObserveAttributesOpaqueEditsAndAdvancesItsBaseline(t *testing.T) {
	h := newHarness(t, 1)
	h.write("styles.css", "--accent: #c9f75b;\nbody { color: white; }\n")
	txn := h.begin("bash")
	observer, ok := txn.(agent.WorkspaceObserver)
	if !ok {
		t.Fatal("the recovery transaction must observe the workspace")
	}

	h.write("styles.css", "--accent: #facc15;\nbody { color: white; }\n")
	first, err := observer.Observe(context.Background())
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}
	if len(first.Changes) != 1 || first.Changes[0].Path != "styles.css" || first.Changes[0].Status != "M" {
		t.Fatalf("changes = %+v, want one modified styles.css", first.Changes)
	}
	for _, want := range []string{
		"diff --git a/styles.css b/styles.css",
		"--- a/styles.css",
		"+++ b/styles.css",
		"--accent: #c9f75b;",
		"+--accent: #facc15;",
	} {
		if !strings.Contains(first.Diff, want) {
			t.Errorf("diff missing %q:\n%s", want, first.Diff)
		}
	}

	again, err := observer.Observe(context.Background())
	if err != nil {
		t.Fatalf("second Observe: %v", err)
	}
	if len(again.Changes) != 0 || again.Diff != "" {
		t.Fatalf("an unchanged workspace reported %+v", again)
	}

	h.write("styles.css", "--accent: #facc15;\nbody { color: black; }\n")
	third, err := observer.Observe(context.Background())
	if err != nil {
		t.Fatalf("third Observe: %v", err)
	}
	if !strings.Contains(third.Diff, "-body { color: white; }") ||
		!strings.Contains(third.Diff, "+body { color: black; }") {
		t.Fatalf("third diff did not report the second edit's delta:\n%s", third.Diff)
	}
	if strings.Contains(third.Diff, "#c9f75b") {
		t.Fatalf("third diff replayed the first edit:\n%s", third.Diff)
	}
}

// A deletion is rendered from the checkpoint's captured content, so the diff
// can say what was removed even though the file is gone.
func TestObserveRendersADeletedFileFromTheCheckpoint(t *testing.T) {
	h := newHarness(t, 2)
	h.write("old.txt", "gone\n")
	txn := h.begin("bash")
	observer := txn.(agent.WorkspaceObserver)

	if err := os.Remove(filepath.Join(h.root, "old.txt")); err != nil {
		t.Fatalf("remove: %v", err)
	}
	observation, err := observer.Observe(context.Background())
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}
	if len(observation.Changes) != 1 || observation.Changes[0].Status != "D" {
		t.Fatalf("changes = %+v, want one deletion", observation.Changes)
	}
	if !strings.Contains(observation.Diff, "--- a/old.txt") ||
		!strings.Contains(observation.Diff, "+++ /dev/null") {
		t.Fatalf("deletion diff headers = %q", observation.Diff)
	}
	if !strings.Contains(observation.Diff, "-gone") {
		t.Fatalf("deletion diff lost the removed content:\n%s", observation.Diff)
	}
}
