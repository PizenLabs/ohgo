package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/continuity/recovery"
)

func seedRestoreScenario(t *testing.T) (string, *recovery.Store, recovery.Scope, recovery.MutationSnapshot) {
	t.Helper()
	root := t.TempDir()
	target := filepath.Join(root, "game.js")
	original := "function boot() {\n  run();\n}\nboot();\n"
	if err := os.WriteFile(target, []byte(original), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	store, err := recovery.Open(filepath.Join(t.TempDir(), "recovery.db"))
	if err != nil {
		t.Fatalf("recovery.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	scope, err := recovery.NewScope(1, root)
	if err != nil {
		t.Fatalf("NewScope: %v", err)
	}
	controller, err := store.Controller(scope)
	if err != nil {
		t.Fatalf("Controller: %v", err)
	}
	if err := controller.RecordMutationFailureSnapshot(context.Background(),
		"edit\x00path:game.js", "mutation failure circuit breaker: 2 failures", 2); err != nil {
		t.Fatalf("RecordMutationFailureSnapshot: %v", err)
	}
	snapshots, err := store.MutationSnapshots(scope, 10)
	if err != nil || len(snapshots) != 1 {
		t.Fatalf("snapshots = %+v (%v)", snapshots, err)
	}
	if err := os.WriteFile(target, []byte("function boot() {\n  broken();\n"), 0o644); err != nil {
		t.Fatalf("drift: %v", err)
	}
	return root, store, scope, snapshots[0]
}

// Restoring a snapshot is a two-step human decision: pick the snapshot, then
// confirm with Cancel as the default row. No mutation happens on the first
// selection, on Enter at the default cursor, or when the turn is busy.
func TestRestoreCommandRequiresConfirmationBeforeOverwriting(t *testing.T) {
	root, store, _, snap := seedRestoreScenario(t)
	target := filepath.Join(root, "game.js")
	drifted := "function boot() {\n  broken();\n"

	p := NewProgram(nil, "test", 0)
	p.SetRecovery(&storeRecoverer{store: store, root: root})
	p.session = sessionForTest(1)
	p.task.Current = func() (TaskResume, bool) {
		return TaskResume{ID: "task-review", Status: "NEEDS_REVIEW", Conclusion: nil}, true
	}

	Command{Name: "restore"}.runOn(p)
	if p.state.Picker == nil || p.state.Picker.Kind != PickerSnapshots {
		t.Fatalf("picker = %+v, want snapshot selection", p.state.Picker)
	}
	if p.state.Picker.Items[0].Value != snap.ID {
		t.Fatalf("picker items = %+v, want %s first", p.state.Picker.Items, snap.ID)
	}
	// Choosing a snapshot opens confirmation; it must not mutate.
	if _, _ = p.choosePicker(); p.state.Picker == nil || p.state.Picker.Kind != PickerRestoreConfirm {
		t.Fatalf("confirmation picker = %+v, want restore confirmation", p.state.Picker)
	}
	if p.state.Picker.Cursor != 0 || p.state.Picker.Items[0].Value != restoreConfirmCancel {
		t.Fatalf("confirmation defaults = cursor %d items %+v, want Cancel selected", p.state.Picker.Cursor, p.state.Picker.Items)
	}
	if _, _ = p.choosePicker(); !strings.Contains(noticeText(p), "restore cancelled") {
		t.Fatalf("cancel notice missing: %q", noticeText(p))
	}
	if got, _ := os.ReadFile(target); string(got) != drifted {
		t.Fatalf("cancel modified the workspace: %q", got)
	}

	// The explicit restore row completes the confirmed restore.
	Command{Name: "restore", Args: []string{snap.ID}}.runOn(p)
	if p.state.Picker == nil || p.state.Picker.Kind != PickerRestoreConfirm {
		t.Fatalf("direct-id confirmation picker = %+v", p.state.Picker)
	}
	p.state.Picker.Cursor = 1
	if _, _ = p.choosePicker(); !strings.Contains(noticeText(p), "Restored snapshot "+snap.ID) {
		t.Fatalf("restore notice missing:\n%s", noticeText(p))
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != "function boot() {\n  run();\n}\nboot();\n" {
		t.Fatalf("restored file = %q (err=%v)", got, err)
	}
	if !strings.Contains(noticeText(p), "/task resume task-rev") {
		t.Fatalf("restore did not guide the operator to /task resume:\n%s", noticeText(p))
	}
	if !strings.Contains(noticeText(p), "pre-restore backup retained") {
		t.Fatalf("restore notice omitted the backup path:\n%s", noticeText(p))
	}
}

func TestRestoreCommandListsSnapshotsAndRefusesWhileBusy(t *testing.T) {
	root, store, _, snap := seedRestoreScenario(t)
	p := NewProgram(nil, "test", 0)
	p.SetRecovery(&storeRecoverer{store: store, root: root})
	p.session = sessionForTest(1)

	Command{Name: "restore", Args: []string{"list"}}.runOn(p)
	if text := noticeText(p); !strings.Contains(text, "1 mutation-failure snapshot(s)") ||
		!strings.Contains(text, snap.ID) || !strings.Contains(text, "Run /restore <id>") {
		t.Fatalf("list notice = %q", text)
	}

	p.state.Status.Busy = true
	Command{Name: "restore", Args: []string{snap.ID}}.runOn(p)
	if p.state.Picker != nil {
		t.Fatal("restore opened a confirmation while a turn was running")
	}
	if text := noticeText(p); !strings.Contains(text, "wait for the turn to finish") {
		t.Fatalf("busy notice = %q", text)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "game.js")); !strings.Contains(string(got), "broken();") {
		t.Fatalf("busy restore modified the workspace: %q", got)
	}
}
