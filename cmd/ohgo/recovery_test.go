package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/continuity/recovery"
	"github.com/PizenLabs/ohgo/internal/continuity/session"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// isolateRecoveryState points the machine-level state directory at a temp home.
func isolateRecoveryState(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
}

func TestRecoveryServiceRoundTrip(t *testing.T) {
	isolateRecoveryState(t)
	root := t.TempDir()
	path := filepath.Join(root, "a.go")
	if err := os.WriteFile(path, []byte("package a\n"), 0o600); err != nil {
		t.Fatalf("fixture: %v", err)
	}

	service := openRecoveryService(root)
	defer func() { _ = service.Close() }()
	if err := service.Err(); err != nil {
		t.Fatalf("open: %v", err)
	}

	journal := service.Journal(1)
	txn, err := journal.BeginEdit(context.Background(), agent.EditBoundary{Tools: []string{"write"}})
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if err := os.WriteFile(path, []byte("package a\n\nfunc X() {}\n"), 0o644); err != nil {
		t.Fatalf("mutate: %v", err)
	}
	if err := txn.Commit(context.Background()); err != nil {
		t.Fatalf("commit: %v", err)
	}

	undo := service.Undo(context.Background(), 1)
	if !undo.Verified() {
		t.Fatalf("undo = %s (%s)", undo.State, undo.Reason)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(data) != "package a\n" {
		t.Errorf("content after undo = %q", data)
	}

	redo := service.Redo(context.Background(), 1)
	if !redo.Verified() {
		t.Fatalf("redo = %s (%s)", redo.State, redo.Reason)
	}
	data, err = os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(data) != "package a\n\nfunc X() {}\n" {
		t.Errorf("content after redo = %q", data)
	}
}

func TestRecoveryServiceRefusesMutationWhenStoreIsUnavailable(t *testing.T) {
	// A regular file where the state directory should be makes ~/.ohgo
	// impossible to create, so the store cannot open.
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, ".ohgo"), []byte("not a directory"), 0o600); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	t.Setenv("HOME", home)

	service := openRecoveryService(t.TempDir())
	defer func() { _ = service.Close() }()
	if service.Err() == nil {
		t.Fatal("the service reported a working store it could not open")
	}

	journal := service.Journal(1)
	if _, err := journal.BeginEdit(context.Background(), agent.EditBoundary{}); err == nil {
		t.Fatal("a mutating batch was admitted without a recovery point")
	}
	result := service.Undo(context.Background(), 1)
	if result.State != recovery.StateFailed {
		t.Errorf("undo state = %s, want FAILED", result.State)
	}
}

func TestRecoveryServiceRestoresSnapshotAndREPLRequiresConfirmation(t *testing.T) {
	isolateRecoveryState(t)
	root := t.TempDir()
	target := filepath.Join(root, "game.js")
	original := "function boot() {\n  run();\n}\nboot();\n"
	if err := os.WriteFile(target, []byte(original), 0o644); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	service := openRecoveryService(root)
	defer func() { _ = service.Close() }()
	controller, err := service.controller(1)
	if err != nil {
		t.Fatalf("controller: %v", err)
	}
	if err := controller.RecordMutationFailureSnapshot(context.Background(),
		"edit\x00path:game.js", "anchor failures", 2); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	snapshots, err := service.Snapshots(1)
	if err != nil || len(snapshots) != 1 {
		t.Fatalf("snapshots = %+v (%v)", snapshots, err)
	}
	snap := snapshots[0]
	if err := os.WriteFile(target, []byte("function boot() {\n  broken();\n"), 0o644); err != nil {
		t.Fatalf("drift: %v", err)
	}

	h := &harness{rec: service, sess: &session.Session{ID: 1}}
	var out bytes.Buffer
	input := "/restore " + snap.ID + "\nn\n/restore " + snap.ID + "\ny\n/quit\n"
	if err := repl(h, &out, strings.NewReader(input), nil); err != nil {
		t.Fatalf("repl: %v", err)
	}
	text := out.String()
	if !strings.Contains(text, "restore cancelled; workspace unchanged") {
		t.Fatalf("REPL did not report the declined confirmation:\n%s", text)
	}
	if !strings.Contains(text, "Restored snapshot "+snap.ID) {
		t.Fatalf("REPL did not report the confirmed restore:\n%s", text)
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != original {
		t.Fatalf("restored file = %q (err=%v), want original", got, err)
	}
}

// TestNoRecoveryToolIsRegistered proves the model has no path to recovery
// authority: the built-in tool set contains no undo, redo, or checkpoint tool.
func TestNoRecoveryToolIsRegistered(t *testing.T) {
	t.Setenv("OHGO_HISTORY_FILE", "")
	toolSet := buildTools(testOptions(t, t.TempDir(), 1), ai.NewRegistry())
	for _, tool := range toolSet {
		switch tool.Name() {
		case "undo", "redo", "recovery", "checkpoint", "restore":
			t.Errorf("recovery authority is exposed as tool %q", tool.Name())
		}
	}
}
