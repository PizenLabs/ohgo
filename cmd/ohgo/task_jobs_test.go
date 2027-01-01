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
// tool set: a resumable pause keeps the owned background server alive for
// `/task resume`, while a terminal cancellation stops it.
func TestHeadlessTaskBoundaryKeepsAndStopsOwnedBackgroundJobs(t *testing.T) {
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
	if err := exec.Command("kill", "-0", pid).Run(); err != nil {
		t.Fatalf("resumable pause killed background job pid %s: %v", pid, err)
	}
	if _, err := host.controller.Cancel("done"); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if err := exec.Command("kill", "-0", pid).Run(); err != nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("background job pid %s survived the terminal task boundary", pid)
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

// The headless detach boundary records the stopped job's command and port on
// the archived task, and a fresh session resuming it sees the inactive job in
// its resume context.
func TestHeadlessDetachRecordsStoppedJobsForResume(t *testing.T) {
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
	command := "sleep 30 # --port 40127"
	spawned := bash.Execute(agent.Context{Ctx: context.Background(), TaskID: taskID},
		map[string]any{"command": command, "background": true})
	if spawned.IsError {
		t.Fatalf("spawn: %s", spawned.Text)
	}
	defer bash.StopJobs()

	archived, detached, err := host.controller.Detach()
	if err != nil {
		t.Fatalf("Detach: %v", err)
	}
	if !detached {
		t.Fatal("detach did not report a resumable task")
	}
	if len(archived.StoppedAtDetach) != 1 {
		t.Fatalf("archived stopped jobs = %+v, want one", archived.StoppedAtDetach)
	}
	got := archived.StoppedAtDetach[0]
	if got.Command != command || got.Port != 40127 {
		t.Fatalf("stopped job = %+v, want command %q port 40127", got, command)
	}

	resumed := newHeadlessTaskHost(root, []agent.Tool{bash, tools.NewWaitTool(bash.Jobs())}, func() workspace.Workspace {
		return workspace.Build
	})
	if resumed == nil {
		t.Fatal("resumed headless task host was not created")
	}
	if _, err := resumed.controller.ResumeTask(taskID); err != nil {
		t.Fatalf("ResumeTask: %v", err)
	}
	contextText := strings.Join(resumed.controller.Context(), "\n")
	for _, want := range []string{command, "port 40127", "no longer active"} {
		if !strings.Contains(contextText, want) {
			t.Fatalf("resumed context missing %q:\n%s", want, contextText)
		}
	}
}
