package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
)

// The headless task host wires the controller boundary hook to the shared
// tool set: a paused task stops the background server it owns.
func TestHeadlessTaskBoundaryStopsOwnedBackgroundJobs(t *testing.T) {
	root := t.TempDir()
	bash := tools.NewBashTool(root)
	host := newHeadlessTaskHost(root, []agent.Tool{bash, tools.NewWaitTool(bash.Jobs())}, func() workspace.Workspace {
		return workspace.Build
	})
	if host == nil {
		t.Fatal("headless task host was not created")
	}
	if !host.begin(workspace.BuildIntentContract("serve a page"), nil) {
		t.Fatal("task did not begin")
	}
	taskID := host.taskID()
	if taskID == "" {
		t.Fatal("task id is empty")
	}
	pidFile := filepath.Join(root, "server.pid")
	spawned := bash.Execute(agent.Context{Ctx: context.Background(), TaskID: taskID},
		map[string]any{"command": "echo $$ > " + pidFile + "; sleep 30", "background": true})
	if spawned.IsError {
		t.Fatalf("spawn: %s", spawned.Text)
	}
	defer bash.StopJobs()
	pid := readPIDFile(t, pidFile)
	if _, err := host.controller.Pause("task boundary"); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if err := exec.Command("kill", "-0", pid).Run(); err != nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("background job pid %s survived the task boundary", pid)
}

func readPIDFile(t *testing.T, path string) string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(path)
		if err == nil && strings.TrimSpace(string(data)) != "" {
			return strings.TrimSpace(string(data))
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("pid file %s was not written", path)
	return ""
}
