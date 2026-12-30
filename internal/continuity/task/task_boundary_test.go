package task

import "testing"

// A committed transition out of RUNNING notifies the host with the task id
// whose detached processes must stop. Pause, completion, and detach all cross
// that boundary; a new task creation does not stop the task it replaces.
func TestTaskBoundaryHookFiresOnPauseCompleteAndDetach(t *testing.T) {
	controller := NewController(NewStore(t.TempDir()), nil)
	var stopped []string
	controller.SetTaskBoundaryHook(func(id string) { stopped = append(stopped, id) })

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
	if len(stopped) != 1 || stopped[0] != begun.ID {
		t.Fatalf("stopped after Pause = %v, want [%s]", stopped, begun.ID)
	}

	if _, err := controller.Begin(testIntent("serve a page"), nil); err != nil {
		t.Fatalf("resume Begin: %v", err)
	}
	if _, err := controller.Complete(); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if len(stopped) != 2 || stopped[1] != begun.ID {
		t.Fatalf("stopped after Complete = %v, want [%s %s]", stopped, begun.ID, begun.ID)
	}
	if _, _, err := controller.Detach(); err != nil {
		t.Fatalf("Detach: %v", err)
	}
	if len(stopped) != 3 || stopped[2] != begun.ID {
		t.Fatalf("stopped after Detach = %v, want another [%s]", stopped, begun.ID)
	}
}
