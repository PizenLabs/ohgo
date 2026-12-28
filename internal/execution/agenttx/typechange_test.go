package agenttx

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTypeChangePathsDetectsSymlinkMaterializationAndOp(t *testing.T) {
	root := t.TempDir()
	host := filepath.Join(root, "host")
	shadow := filepath.Join(root, "shadow")
	for _, base := range []string{host, shadow} {
		if err := os.MkdirAll(filepath.Join(base, "assets"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(host, "assets", "real.txt"), []byte("real"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real.txt", filepath.Join(host, "assets", "link.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	// The shadow materializes the symlink as a regular file.
	if err := os.WriteFile(filepath.Join(shadow, "assets", "link.txt"), []byte("real"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A receipt operation can also report typechange directly.
	for _, base := range []string{host, shadow} {
		if err := os.WriteFile(filepath.Join(base, "assets", "typed.txt"), []byte("same"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	changes := []FileChange{
		{Path: "assets/link.txt", Op: "modify"},
		{Path: "assets/typed.txt", Op: "typechange"},
	}
	paths := TypeChangePaths(host, shadow, changes)
	if len(paths) != 2 || paths[0] != "assets/link.txt" || paths[1] != "assets/typed.txt" {
		t.Fatalf("typechange paths = %v, want both staged hazards", paths)
	}
	if !PathTypeChanged(host, shadow, "assets/link.txt", "modify", false) {
		t.Fatal("host symlink -> shadow regular file was not a typechange")
	}
}

func TestReadPendingCountsTypeChangesFromShadowDiff(t *testing.T) {
	root := t.TempDir()
	txID := "tx-type"
	shadow := filepath.Join(root, ".agent-tx", txID, "shadow")
	for _, base := range []string{root, shadow} {
		if err := os.MkdirAll(filepath.Join(base, "assets"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "assets", "real.txt"), []byte("real"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real.txt", filepath.Join(root, "assets", "link.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.WriteFile(filepath.Join(shadow, "assets", "link.txt"), []byte("real"), 0o644); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(t.TempDir(), "tx")
	script := `#!/bin/sh
if [ "$1" = "--version" ]; then echo "tx test"; exit 0; fi
case "$1" in
  status)
    echo '{"tx_id":"tx-type","status":"active","changed_files":2}'
    ;;
  diff)
    echo '{"tx_id":"tx-type","changed_files":[{"path":"assets/link.txt","op":"modify"},{"path":"assets/new.txt","op":"add"}]}'
    ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(binary, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Enabled: true, Binary: binary}
	pending, ok, err := ReadPending(context.Background(), cfg, root, txID)
	if err != nil || !ok {
		t.Fatalf("ReadPending = ok:%v err:%v, want pending", ok, err)
	}
	if pending.ChangedFiles != 2 || pending.TypeChanges != 1 {
		t.Fatalf("pending = %+v, want 2 files and 1 typechange", pending)
	}
	if len(pending.TypeChangePaths) != 1 || pending.TypeChangePaths[0] != "assets/link.txt" {
		t.Fatalf("typechange paths = %v, want assets/link.txt", pending.TypeChangePaths)
	}
	if !strings.Contains(pending.ShadowRoot, shadow) && pending.ShadowRoot != shadow {
		t.Fatalf("shadow root = %q, want %q", pending.ShadowRoot, shadow)
	}
	active, err := PendingActive(context.Background(), cfg, root)
	if err != nil || len(active) != 1 || active[0].TypeChanges != 1 {
		t.Fatalf("PendingActive = %+v err=%v, want one pending with 1 typechange", active, err)
	}
}
