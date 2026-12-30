package recovery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func contentHashForTest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// A mutation-failure snapshot catches the workspace tree through the existing
// blob store and is verifiable without touching the workspace or the undo
// timeline.
func TestMutationFailureSnapshotIsStoredAndVerifiable(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "game.js")
	content := []byte("function boot() {\n  run();\n}\nboot();\n")
	if err := os.WriteFile(target, content, 0o644); err != nil {
		t.Fatalf("write target: %v", err)
	}
	store, err := Open(filepath.Join(t.TempDir(), "recovery.db"))
	if err != nil {
		t.Fatalf("recovery.Open: %v", err)
	}
	defer func() { _ = store.Close() }()
	scope, err := NewScope(7, root)
	if err != nil {
		t.Fatalf("NewScope: %v", err)
	}
	controller, err := store.Controller(scope)
	if err != nil {
		t.Fatalf("Controller: %v", err)
	}
	reason := "mutation failure circuit breaker: 2 consecutive failures on edit path game.js"
	if err := controller.RecordMutationFailureSnapshot(context.Background(), "edit\x00path:game.js", reason, 2); err != nil {
		t.Fatalf("RecordMutationFailureSnapshot: %v", err)
	}
	snapshots, err := store.MutationSnapshots(scope, 10)
	if err != nil {
		t.Fatalf("MutationSnapshots: %v", err)
	}
	if len(snapshots) != 1 {
		t.Fatalf("snapshots = %+v, want 1", snapshots)
	}
	snap := snapshots[0]
	if snap.Target != "edit\x00path:game.js" || snap.Failures != 2 || !strings.Contains(snap.Reason, "circuit breaker") {
		t.Fatalf("snapshot metadata = %+v", snap)
	}
	verified, err := store.VerifyMutationSnapshot(scope, snap.ID)
	if err != nil {
		t.Fatalf("VerifyMutationSnapshot: %v", err)
	}
	if verified.TreeHash != snap.TreeHash {
		t.Fatalf("verified tree = %q, want %q", verified.TreeHash, snap.TreeHash)
	}
	tree, err := store.loadTree(snap.TreeHash)
	if err != nil {
		t.Fatalf("loadTree: %v", err)
	}
	entry, ok := tree.Lookup("game.js")
	if !ok || entry.Kind != KindFile {
		t.Fatalf("snapshot tree missing game.js: %+v", tree.Entries)
	}
	if entry.Hash != contentHashForTest(content) {
		t.Fatalf("snapshot content hash = %q, want %q", entry.Hash, contentHashForTest(content))
	}
	// The snapshot is a backup, not an undo timeline step.
	history, err := store.History(scope, 10)
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if len(history) != 0 {
		t.Fatalf("mutation snapshot polluted the undo timeline: %+v", history)
	}
}

// Restoring a snapshot overwrites live drift after verifying the snapshot,
// and keeps the overwritten state as a pre-restore backup that can itself be
// restored. The undo timeline is left untouched.
func TestRestoreSnapshotOverwritesDriftAndKeepsPreRestoreBackup(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "game.js")
	original := []byte("function boot() {\n  run();\n}\nboot();\n")
	if err := os.WriteFile(target, original, 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	store, err := Open(filepath.Join(t.TempDir(), "recovery.db"))
	if err != nil {
		t.Fatalf("recovery.Open: %v", err)
	}
	defer func() { _ = store.Close() }()
	scope, err := NewScope(8, root)
	if err != nil {
		t.Fatalf("NewScope: %v", err)
	}
	controller, err := store.Controller(scope)
	if err != nil {
		t.Fatalf("Controller: %v", err)
	}
	if err := controller.RecordMutationFailureSnapshot(context.Background(), "edit\x00path:game.js", "anchor failures", 2); err != nil {
		t.Fatalf("RecordMutationFailureSnapshot: %v", err)
	}
	before, err := store.MutationSnapshots(scope, 10)
	if err != nil || len(before) != 1 {
		t.Fatalf("snapshots before restore = %+v (%v)", before, err)
	}
	targetSnapshot := before[0]

	// Simulate workspace drift while the task is parked in NEEDS_REVIEW.
	if err := os.WriteFile(target, []byte("function boot() {\n  broken();\n"), 0o644); err != nil {
		t.Fatalf("drift: %v", err)
	}
	result := controller.RestoreSnapshot(context.Background(), targetSnapshot.ID)
	if !result.Verified() || result.Op != OpRestore || result.SnapshotID != targetSnapshot.ID {
		t.Fatalf("restore = %+v, want VERIFIED restore of %s", result, targetSnapshot.ID)
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != string(original) {
		t.Fatalf("restored file = %q (err=%v), want original", got, err)
	}

	after, err := store.MutationSnapshots(scope, 10)
	if err != nil {
		t.Fatalf("MutationSnapshots: %v", err)
	}
	if len(after) != 2 {
		t.Fatalf("snapshots after restore = %+v, want the original plus pre-restore backup", after)
	}
	var backup MutationSnapshot
	for _, snap := range after {
		if strings.Contains(snap.Reason, "pre-restore backup") {
			backup = snap
		}
	}
	if backup.ID == "" {
		t.Fatalf("no pre-restore backup recorded: %+v", after)
	}
	// Restoring the pre-restore backup brings the drifted bytes back.
	back := controller.RestoreSnapshot(context.Background(), backup.ID)
	if !back.Verified() {
		t.Fatalf("restore backup = %+v, want VERIFIED", back)
	}
	got, err = os.ReadFile(target)
	if err != nil || !strings.Contains(string(got), "broken();") {
		t.Fatalf("backup restore = %q (err=%v), want drifted bytes", got, err)
	}

	// A second restore of the same snapshot is a verified no-op state, not a
	// second destructive write.
	again := controller.RestoreSnapshot(context.Background(), targetSnapshot.ID)
	if !again.Verified() {
		t.Fatalf("second restore = %+v, want VERIFIED", again)
	}
	noop := controller.RestoreSnapshot(context.Background(), targetSnapshot.ID)
	if noop.State != StateEmpty {
		t.Fatalf("restoring matching snapshot = %+v, want EMPTY no-op", noop)
	}
}

func TestRestoreSnapshotRejectsAnotherScopeAndUnknownID(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "note.txt")
	if err := os.WriteFile(target, []byte("untouched\n"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	store, err := Open(filepath.Join(t.TempDir(), "recovery.db"))
	if err != nil {
		t.Fatalf("recovery.Open: %v", err)
	}
	defer func() { _ = store.Close() }()
	ownerScope, _ := NewScope(1, root)
	owner, _ := store.Controller(ownerScope)
	if err := owner.RecordMutationFailureSnapshot(context.Background(), "target", "failures", 2); err != nil {
		t.Fatalf("RecordMutationFailureSnapshot: %v", err)
	}
	snaps, _ := store.MutationSnapshots(ownerScope, 10)
	if len(snaps) != 1 {
		t.Fatalf("snapshots = %+v", snaps)
	}
	otherScope, _ := NewScope(2, root)
	other, _ := store.Controller(otherScope)
	for _, id := range []string{snaps[0].ID, "snap-missing"} {
		result := other.RestoreSnapshot(context.Background(), id)
		if result.State != StateFailed {
			t.Fatalf("foreign snapshot %s restore = %+v, want FAILED", id, result)
		}
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != "untouched\n" {
		t.Fatalf("failed restore modified the workspace: %q (err=%v)", got, err)
	}
}
