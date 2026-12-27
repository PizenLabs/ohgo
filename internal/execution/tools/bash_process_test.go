//go:build !windows

package tools

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
)

// A foreground bash command that exits successfully must not leave a child it
// spawned behind holding a port. The recorded failure left `python3 -m
// http.server 8000 &` running from a foreground command, so every later verify
// service block was refused because the endpoint was already accepting.
func TestBashExitKillsTheProcessGroup(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh is not installed")
	}
	root := t.TempDir()
	pidFile := filepath.Join(root, "child.pid")
	result := NewBashTool(root).Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"command": "sleep 30 > /dev/null 2>&1 & echo $! > " + pidFile,
		"timeout": float64(10000),
	})
	if result.IsError {
		t.Fatalf("command failed: %s", result.Text)
	}
	assertProcessGone(t, pidFile, "bash exit")
}

// A child holding the inherited output pipe makes exec report ErrWaitDelay
// after WaitDelay. The shell itself exited successfully and the lingering
// child is killed, so the command result must be success with exit code 0.
func TestBashWaitDelayFromOrphanIsSuccessAndKilled(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh is not installed")
	}
	root := t.TempDir()
	pidFile := filepath.Join(root, "child.pid")
	start := time.Now()
	result := NewBashTool(root).Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"command": "sleep 30 & echo $! > " + pidFile,
		"timeout": float64(10000),
	})
	if result.IsError {
		t.Fatalf("orphaned-child command failed: %s", result.Text)
	}
	if !strings.Contains(result.Text, "exit code 0") {
		t.Fatalf("result = %q, want exit code 0", result.Text)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("command took %s, want WaitDelay-bounded completion", elapsed)
	}
	assertProcessGone(t, pidFile, "wait-delay orphan")
}

func assertProcessGone(t *testing.T, pidFile, label string) {
	t.Helper()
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
	t.Fatalf("child process %s survived %s", pid, label)
}

// A foreground shell runs in its own process group, so the cleanup kill can
// never signal the runner or a parent wrapper that shares the caller's group.
func TestForegroundShellRunsInItsOwnProcessGroup(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh is not installed")
	}
	if _, err := exec.LookPath("ps"); err != nil {
		t.Skip("ps is not installed")
	}
	ownPGID, err := syscall.Getpgid(os.Getpid())
	if err != nil {
		t.Fatalf("own pgid: %v", err)
	}
	root := t.TempDir()
	result := NewBashTool(root).Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"command": `printf 'SHELLPID=%s\nSHELLPGID=%s\n' "$$" "$(ps -o pgid= -p $$)"`,
	})
	if result.IsError {
		t.Fatalf("command failed: %s", result.Text)
	}
	var pidText, pgidText string
	for _, line := range strings.Split(result.Text, "\n") {
		if value, ok := strings.CutPrefix(strings.TrimSpace(line), "SHELLPID="); ok {
			pidText = value
		}
		if value, ok := strings.CutPrefix(strings.TrimSpace(line), "SHELLPGID="); ok {
			pgidText = value
		}
	}
	if pidText == "" || pgidText == "" {
		t.Fatalf("result = %q, want SHELLPID and SHELLPGID lines", result.Text)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(pidText))
	if err != nil {
		t.Fatalf("parse pid %q: %v", pidText, err)
	}
	pgid, err := strconv.Atoi(strings.TrimSpace(pgidText))
	if err != nil {
		t.Fatalf("parse pgid %q: %v", pgidText, err)
	}
	if pid != pgid {
		t.Fatalf("shell pid %d has pgid %d, want its own process group", pid, pgid)
	}
	if pgid == ownPGID {
		t.Fatalf("shell pgid %d equals the test runner pgid, cleanup could signal the runner", pgid)
	}
}
