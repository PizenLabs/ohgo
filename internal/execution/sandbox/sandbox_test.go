package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCommandRefusesReadOnlyWithoutARoot(t *testing.T) {
	_, err := Command(context.Background(), Spec{
		Argv:     []string{"sh", "-c", "true"},
		ReadOnly: true,
	})
	if !errors.Is(err, ErrNoRoot) {
		t.Fatalf("err = %v, want ErrNoRoot", err)
	}
}

func TestCommandRunsUnguardedWhenWritable(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh is not installed")
	}
	dir := t.TempDir()
	cmd, err := Command(context.Background(), Spec{
		Argv: []string{"sh", "-c", "echo ok > out.txt"},
		Dir:  dir,
		Root: dir,
	})
	if err != nil {
		t.Fatalf("Command: %v", err)
	}
	Configure(cmd)
	if err := cmd.Run(); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if _, err := os.Stat(dir + "/out.txt"); err != nil {
		t.Fatalf("the writable command did not write: %v", err)
	}
}

func TestCommandReadOnlyRequiresAnExistingRoot(t *testing.T) {
	_, err := Command(context.Background(), Spec{
		Argv:     []string{"sh", "-c", "true"},
		Root:     t.TempDir() + "/missing",
		ReadOnly: true,
	})
	if err == nil {
		t.Fatal("a missing root was accepted for read-only execution")
	}
}

// A writable command without containment keeps the historical unguarded
// behaviour, including writes outside the workspace root.
func TestCommandWritableWithoutContainmentCanWriteOutsideRoot(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh is not installed")
	}
	root := t.TempDir()
	outsideFile := filepath.Join(outsideContainmentDirs(t), "outside.txt")
	cmd, err := Command(context.Background(), Spec{
		Argv: []string{"sh", "-c", fmt.Sprintf("echo outside > %q", outsideFile)},
		Dir:  root,
		Root: root,
	})
	if err != nil {
		t.Fatalf("Command: %v", err)
	}
	Configure(cmd)
	if err := cmd.Run(); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if _, err := os.Stat(outsideFile); err != nil {
		t.Fatalf("the default writable command did not write outside root: %v", err)
	}
}

// Write containment allows writes inside the workspace, blocks writes outside
// the workspace and documented temp/cache allowances, and leaves reads open.
func TestCommandWriteContainmentBlocksOutsideWrites(t *testing.T) {
	if !ContainmentSupported() {
		t.Skip("no enforceable write containment on this platform")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh is not installed")
	}
	root := t.TempDir()
	outside := outsideContainmentDirs(t)
	outsideFile := filepath.Join(outside, "outside.txt")
	if err := os.WriteFile(outsideFile, []byte("readable"), 0o644); err != nil {
		t.Fatal(err)
	}
	insideFile := filepath.Join(root, "inside.txt")

	cmd, err := Command(context.Background(), Spec{
		Argv: []string{"sh", "-c", fmt.Sprintf(
			"echo inside > %q; echo blocked > %q || true; cat %q", insideFile, outsideFile, outsideFile)},
		Dir:              root,
		Root:             root,
		WriteContainment: true,
	})
	if err != nil {
		t.Fatalf("Command: %v", err)
	}
	Configure(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}

	if data, err := os.ReadFile(insideFile); err != nil || strings.TrimSpace(string(data)) != "inside" {
		t.Fatalf("inside write = %q, err %v; want inside", data, err)
	}
	if data, err := os.ReadFile(outsideFile); err != nil || string(data) != "readable" {
		t.Fatalf("outside file = %q, err %v; write containment mutated it", data, err)
	}
	if !strings.Contains(string(out), "readable") {
		t.Fatalf("contained read did not return the outside file: %q", out)
	}
}

// Builds need to write temporary files and caches even when the workspace is
// contained. The allowance is part of the writable set.
func TestCommandWriteContainmentAllowsTempWrites(t *testing.T) {
	if !ContainmentSupported() {
		t.Skip("no enforceable write containment on this platform")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh is not installed")
	}
	root := t.TempDir()
	tmpDir, err := os.MkdirTemp("", "ohgo-containment-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmpDir) })
	tmpFile := filepath.Join(tmpDir, "cache.tmp")

	cmd, err := Command(context.Background(), Spec{
		Argv:             []string{"sh", "-c", fmt.Sprintf("echo temp > %q", tmpFile)},
		Dir:              root,
		Root:             root,
		WriteContainment: true,
	})
	if err != nil {
		t.Fatalf("Command: %v", err)
	}
	Configure(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("temp write failed: %v\n%s", err, out)
	}
	if data, err := os.ReadFile(tmpFile); err != nil || strings.TrimSpace(string(data)) != "temp" {
		t.Fatalf("temp file = %q, err %v; want temp", data, err)
	}
}

func TestCommandWriteContainmentRequiresAnExistingRoot(t *testing.T) {
	_, err := Command(context.Background(), Spec{
		Argv:             []string{"sh", "-c", "true"},
		Root:             t.TempDir() + "/missing",
		WriteContainment: true,
	})
	if err == nil {
		t.Fatal("a missing root was accepted for write containment")
	}
}

func TestCommandWriteContainmentFailsClosedWhenUnsupported(t *testing.T) {
	if ContainmentSupported() {
		t.Skip("write containment is supported on this platform")
	}
	root := t.TempDir()
	_, err := Command(context.Background(), Spec{
		Argv:             []string{"sh", "-c", "true"},
		Root:             root,
		WriteContainment: true,
	})
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("err = %v, want ErrUnsupported", err)
	}
}

// outsideContainmentDirs returns a fresh directory outside the temp and cache
// locations write containment allows, so a denial is not masked by the temp
// allowance.
func outsideContainmentDirs(t *testing.T) string {
	t.Helper()
	base := "/var/tmp"
	info, err := os.Stat(base)
	if err != nil || !info.IsDir() {
		t.Skip("/var/tmp is unavailable for an outside-root write test")
	}
	dir, err := os.MkdirTemp(base, "ohgo-sandbox-outside-*")
	if err != nil {
		t.Skipf("cannot create a directory under /var/tmp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}
