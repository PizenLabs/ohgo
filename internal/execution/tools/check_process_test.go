//go:build !windows

package tools

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A check that times out must not leave the tree it started running. `go test`
// and package managers spawn test binaries and dev servers; killing only the
// parent leaks them, which is the exact failure a bounded check timeout exists
// to prevent.
func TestCheckTimeoutKillsTheProcessGroup(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh is not installed")
	}
	root := t.TempDir()
	pidFile := filepath.Join(root, "child.pid")
	// The background child records its own pid; the parent shell waits for it.
	// A parent-only kill leaves the child alive, and because the child holds
	// the inherited output pipes, Wait then blocks until that child exits.
	script := "sleep 5 & echo $! > " + pidFile + "; wait"
	start := time.Now()
	execution := runCheckCommand(context.Background(), checkCommand{
		argv: []string{"sh", "-c", script},
		dir:  root,
	}, 150*time.Millisecond)
	elapsed := time.Since(start)
	if !errors.Is(execution.err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context deadline exceeded", execution.err)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("check timeout returned after %s; the timed-out tree kept its pipes open", elapsed)
	}
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Skipf("the shell did not record its child pid: %v", err)
	}
	pid := strings.TrimSpace(string(data))
	if pid == "" {
		t.Skip("the shell recorded an empty child pid")
	}
	t.Cleanup(func() {
		if processAlive(pid) {
			_ = exec.Command("kill", "-9", pid).Run()
		}
	})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !processAlive(pid) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("check child process %s survived the timeout", pid)
}

// A check that exits successfully can still leave a daemon behind. The
// process group must be killed after the command returns, not only when the
// timeout fires.
func TestCheckExitKillsTheProcessGroup(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh is not installed")
	}
	root := t.TempDir()
	pidFile := filepath.Join(root, "child.pid")
	// The shell exits immediately; the background child keeps the inherited
	// output pipes open.
	script := "sleep 30 & echo $! > " + pidFile
	start := time.Now()
	execution := runCheckCommand(context.Background(), checkCommand{
		argv: []string{"sh", "-c", script},
		dir:  root,
	}, 5*time.Second)
	elapsed := time.Since(start)
	if execution.err != nil {
		t.Fatalf("err = %v, want a successful check", execution.err)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("check waited %s for a child that should have been killed", elapsed)
	}
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Skipf("the shell did not record its child pid: %v", err)
	}
	pid := strings.TrimSpace(string(data))
	if pid == "" {
		t.Skip("the shell recorded an empty child pid")
	}
	t.Cleanup(func() {
		if processAlive(pid) {
			_ = exec.Command("kill", "-9", pid).Run()
		}
	})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !processAlive(pid) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("check child process %s survived a successful check", pid)
}
