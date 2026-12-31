package task

import (
	"strings"
	"testing"
)

// A resumable pause or review keeps the task's detached verification target
// alive so `/task resume` does not return to a dead port. Terminal transitions
// (complete, fail, cancel, undo) and detach at a session boundary stop it.
func TestTaskBoundaryHookKeepsResumableJobsAndStopsTerminalOnes(t *testing.T) {
	controller := NewController(NewStore(t.TempDir()), nil)
	var stopped []string
	controller.SetTaskBoundaryHook(func(id string) []StoppedProcess {
		stopped = append(stopped, id)
		return nil
	})

	begun, err := controller.Begin(testIntent("serve a page"), nil)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if len(stopped) != 0 {
		t.Fatalf("Begin stopped %v, want none", stopped)
	}
	if _, err := controller.Pause("interrupted"); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	if len(stopped) != 0 {
		t.Fatalf("Pause stopped %v, want the task's server kept for resume", stopped)
	}

	if _, err := controller.Begin(testIntent("serve a page"), nil); err != nil {
		t.Fatalf("resume Begin: %v", err)
	}
	if _, err := controller.NeedsReview("verification pending"); err != nil {
		t.Fatalf("NeedsReview: %v", err)
	}
	if len(stopped) != 0 {
		t.Fatalf("NeedsReview stopped %v, want the task's server kept for resume", stopped)
	}
	if _, err := controller.Begin(testIntent("serve a page"), nil); err != nil {
		t.Fatalf("second resume Begin: %v", err)
	}
	if _, err := controller.Complete(); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if len(stopped) != 1 || stopped[0] != begun.ID {
		t.Fatalf("stopped after Complete = %v, want [%s]", stopped, begun.ID)
	}
	if _, _, err := controller.Detach(); err != nil {
		t.Fatalf("Detach: %v", err)
	}
	if len(stopped) != 2 || stopped[1] != begun.ID {
		t.Fatalf("stopped after Detach = %v, want another [%s]", stopped, begun.ID)
	}
}

// A detach stops the task's background jobs and stores what it stopped on the
// archived task. A fresh session (new controller over the same project store)
// resumes the task and is told which commands and ports are no longer active,
// so it restarts the server instead of probing a dead port.
func TestDetachStoresStoppedJobsForCrossSessionResume(t *testing.T) {
	root := t.TempDir()
	first := NewController(NewStore(root), nil)
	stoppedJob := StoppedProcess{
		JobID:   "job-1",
		Command: "python3 -m http.server 8080",
		Port:    8080,
	}
	hookCalls := 0
	first.SetTaskBoundaryHook(func(taskID string) []StoppedProcess {
		hookCalls++
		return []StoppedProcess{stoppedJob}
	})
	begun, err := first.Begin(testIntent("serve a page"), nil)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	archived, detached, err := first.Detach()
	if err != nil {
		t.Fatalf("Detach: %v", err)
	}
	if !detached {
		t.Fatal("detach did not report a resumable task")
	}
	if hookCalls != 1 {
		t.Fatalf("boundary hook calls = %d, want 1", hookCalls)
	}
	if len(archived.StoppedAtDetach) != 1 || archived.StoppedAtDetach[0] != stoppedJob {
		t.Fatalf("archived stopped jobs = %+v, want %+v", archived.StoppedAtDetach, stoppedJob)
	}

	// A new controller is a new session reading the same durable store.
	second := NewController(NewStore(root), nil)
	resumed, err := second.ResumeTask(begun.ID)
	if err != nil {
		t.Fatalf("ResumeTask: %v", err)
	}
	if len(resumed.StoppedAtDetach) != 1 || resumed.StoppedAtDetach[0] != stoppedJob {
		t.Fatalf("resumed stopped jobs = %+v, want %+v", resumed.StoppedAtDetach, stoppedJob)
	}
	contextText := strings.Join(second.Context(), "\n")
	for _, want := range []string{
		"python3 -m http.server 8080",
		"port 8080",
		"no longer active",
	} {
		if !strings.Contains(contextText, want) {
			t.Fatalf("resumed context missing %q:\n%s", want, contextText)
		}
	}
}
