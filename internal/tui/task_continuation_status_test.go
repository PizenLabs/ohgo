package tui

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/continuity/task"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
)

// A short follow-up with a trailing urgency word still refers to the paused
// task's own result. It must attach, not start a new objective that the
// completion contract immediately has to reject.
func TestTrailingDirectiveFollowUpAttachesToPausedTask(t *testing.T) {
	for _, text := range []string{"fix it now", "do it please", "continue right now", "fix it"} {
		current := TaskResume{
			ID:          "task-1",
			Status:      string(task.StatusPaused),
			HasContract: true,
			Contract: contract.IntentContract{
				Kind:      contract.ObjectiveMutation,
				Objective: "change the documentation path to /docs",
			},
		}
		decision, owned := taskTurnDecision(current, text, "build", workspace.BuildIntentContract(text))
		if !owned {
			t.Fatalf("%q did not attach to the paused task", text)
		}
		switch decision {
		case "TASK_FOLLOW_UP", "EXPLICIT_RESUME":
		default:
			t.Fatalf("%q decision = %q, want a continuation", text, decision)
		}
	}
}

// Several paused tasks leave a bare continuation without an unambiguous
// referent. The user gets the explicit resume choices instead of a stub task
// that fails target validation.
func TestAmbiguousContinuationOffersExplicitResumeChoices(t *testing.T) {
	p := &Program{}
	p.task.ListResumable = func() []TaskResume {
		return []TaskResume{
			{
				ID: "task-aaaa1111", Status: string(task.StatusNeedsReview), HasContract: true,
				Contract: contract.IntentContract{Kind: contract.ObjectiveMutation, Objective: "redesign the docs page"},
			},
			{
				ID: "task-bbbb2222", Status: string(task.StatusPaused), HasContract: true,
				Contract: contract.IntentContract{Kind: contract.ObjectiveMutation, Objective: "change the info path"},
			},
		}
	}
	notice := p.ambiguousResumeNotice("fix it", "build")
	if notice == "" {
		t.Fatal("two matching paused tasks produced no resume confirmation")
	}
	for _, want := range []string{"2 resumable tasks", "/task resume task-aaa", "/task resume task-bbb"} {
		if !strings.Contains(notice, want) {
			t.Fatalf("notice = %q, want %q", notice, want)
		}
	}
}

// A single matching task is the ordinary weak-match selection. The notice must
// stay out of the way so the continuation binds instead of asking.
func TestSingleContinuationCandidateNeedsNoConfirmation(t *testing.T) {
	p := &Program{}
	p.task.ListResumable = func() []TaskResume {
		return []TaskResume{{
			ID: "task-aaaa1111", Status: string(task.StatusPaused), HasContract: true,
			Contract: contract.IntentContract{Kind: contract.ObjectiveMutation, Objective: "redesign the docs page"},
		}}
	}
	if notice := p.ambiguousResumeNotice("fix it", "build"); notice != "" {
		t.Fatalf("a single candidate asked for a choice: %q", notice)
	}
}

// Starting a new task clears the previous task's live binding before its
// replacement lands, so the header's review badge cannot describe work the
// session no longer owns.
func TestNewTaskClearDropsThePreviousReviewBinding(t *testing.T) {
	s := New()
	s.Apply(TaskProjected{Projection: TaskProjection{
		ID: "old", Status: string(task.StatusNeedsReview), Objective: "redesign the docs",
		Items: []TaskItem{{State: taskStateActive, Label: "implement"}},
	}})
	if got := DeriveRuntime(s); got != RuntimeReview {
		t.Fatalf("runtime before clear = %s, want review", got)
	}
	s.Apply(TaskCleared{})
	if got := DeriveRuntime(s); got != RuntimeIdle {
		t.Fatalf("runtime after clear = %s, want idle", got)
	}
	if task := latestTaskProjection(&s); task != nil {
		t.Fatalf("clear kept the stale projection: %+v", task)
	}
	s.Apply(TaskProjected{Projection: TaskProjection{
		ID: "new", Status: string(task.StatusRunning), Objective: "change the info path",
		Items: []TaskItem{{State: taskStateActive, Label: "change"}},
	}})
	task := latestTaskProjection(&s)
	if task == nil || task.ID != "new" {
		t.Fatalf("new task binding = %+v, want the new identity", task)
	}
	if got := DeriveRuntime(s); got != RuntimeIdle {
		t.Fatalf("runtime after new task = %s, want idle", got)
	}
}

// An action prompt in BUILD is a complete objective of its own. Stale
// resumable execution tasks that share follow-up wording must not refuse it
// in a loop; the prompt starts a new task and the old tasks stay resumable.
func TestActionPromptStartsNewTaskDespiteMatchingResumableTasks(t *testing.T) {
	controller := task.NewController(task.NewStore(t.TempDir()), nil)
	role := workspace.Build
	controller.SetRoleSource(func() workspace.Workspace { return role })
	var oldIDs []string
	for _, objective := range []string{
		"run this project with new tab chromium help me",
		"run this project with new tab chrome help me",
		"run this project with new tab chromium help me please",
	} {
		started, err := controller.Begin(workspace.BuildIntentContract(objective), nil)
		if err != nil {
			t.Fatalf("Begin(%q): %v", objective, err)
		}
		oldIDs = append(oldIDs, started.ID)
		if _, err := controller.Pause("interrupted"); err != nil {
			t.Fatalf("Pause(%q): %v", objective, err)
		}
		if _, _, err := controller.Detach(); err != nil {
			t.Fatalf("Detach(%q): %v", objective, err)
		}
	}
	program := continuityTestProgram(t, controller)
	if got := program.ambiguousResumeMatches("can you run it?", "build"); len(got) != len(oldIDs) {
		t.Fatalf("ambiguous matches = %d, want %d before the turn", len(got), len(oldIDs))
	}

	program.runTurn("can you run it?")

	current, ok := controller.Current()
	if !ok {
		t.Fatal("the action prompt created no current task")
	}
	for _, id := range oldIDs {
		if current.ID == id {
			t.Fatalf("the action prompt resumed archived task %s", id)
		}
	}
	if current.Objective != "can you run it?" {
		t.Fatalf("current objective = %q, want the action prompt", current.Objective)
	}
	if decision := program.TaskDecision(); decision != "NEW_INTENT" {
		t.Fatalf("decision = %q, want NEW_INTENT", decision)
	}
	resumable, err := controller.ListResumable()
	if err != nil {
		t.Fatalf("ListResumable: %v", err)
	}
	for _, id := range oldIDs {
		found := false
		for _, candidate := range resumable {
			if candidate.ID == id {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("archived task %s was lost after the action prompt", id)
		}
	}

	noticeSeen := false
	pickerSeen := false
	for {
		select {
		case event := <-program.events:
			switch e := event.(type) {
			case Notice:
				if strings.Contains(e.Text, "starting a new task") {
					noticeSeen = true
				}
			case PickerOpened:
				if e.Kind == PickerAmbiguousTask {
					pickerSeen = true
				}
			}
		default:
			goto checked
		}
	}
checked:
	if pickerSeen {
		t.Fatal("an actionable BUILD prompt opened the ambiguity picker")
	}
	if !noticeSeen {
		t.Fatal("the turn did not explain why it started a new task")
	}
}

// Several paused tasks leave a bare continuation ambiguous. The refusal must
// explain why it did not run and offer a direct new-task confirmation that
// starts the pending prompt without requiring /new and retyping it.
func TestAmbiguousContinuationPickerStartsNewTaskWithoutRetyping(t *testing.T) {
	controller := task.NewController(task.NewStore(t.TempDir()), nil)
	role := workspace.Build
	controller.SetRoleSource(func() workspace.Workspace { return role })
	var oldIDs []string
	for _, objective := range []string{"redesign the docs page", "change the info path"} {
		started, err := controller.Begin(contract.IntentContract{
			Objective:    objective,
			Kind:         contract.ObjectiveMutation,
			Verification: []contract.VerificationRequirement{{Kind: contract.VerifyAny}},
		}, nil)
		if err != nil {
			t.Fatalf("Begin(%q): %v", objective, err)
		}
		oldIDs = append(oldIDs, started.ID)
		if _, err := controller.Pause("interrupted"); err != nil {
			t.Fatalf("Pause(%q): %v", objective, err)
		}
		if _, _, err := controller.Detach(); err != nil {
			t.Fatalf("Detach(%q): %v", objective, err)
		}
	}
	program := continuityTestProgram(t, controller)
	program.runTurn("fix it")
	drainProgramEvents(t, program)

	if program.state.Picker == nil || program.state.Picker.Kind != PickerAmbiguousTask {
		t.Fatalf("ambiguous continuation did not open the picker: %+v", program.state.Picker)
	}
	items := program.state.Picker.Items
	if len(items) != len(oldIDs)+1 {
		t.Fatalf("picker items = %d, want %d choices", len(items), len(oldIDs)+1)
	}
	if items[0].Value != ambiguousNewTaskValue || items[0].Title != "Start a new task" {
		t.Fatalf("first picker row = %+v, want the new-task confirmation", items[0])
	}
	noticeSeen := false
	for _, entry := range program.state.Entries {
		if entry.Kind == EntryNotice && strings.Contains(entry.Notice, "not run automatically") {
			noticeSeen = true
		}
	}
	if !noticeSeen {
		t.Fatal("the refusal did not explain why the prompt did not run automatically")
	}

	_, cmd := program.choosePicker()
	if cmd == nil {
		t.Fatal("choosing Start a new task produced no turn")
	}
	cmd()

	current, ok := controller.Current()
	if !ok {
		t.Fatal("Start a new task created no current task")
	}
	for _, id := range oldIDs {
		if current.ID == id {
			t.Fatalf("Start a new task resumed archived task %s", id)
		}
	}
	if current.Objective != "fix it" {
		t.Fatalf("new task objective = %q, want the pending prompt", current.Objective)
	}
	if program.ambiguousPrompt != "" {
		t.Fatal("the pending prompt survived its confirmation")
	}
}

// Choosing a matching task from the picker resumes it and runs the pending
// prompt itself, so neither path requires retyping.
func TestAmbiguousContinuationPickerResumesChosenTaskAndRunsPrompt(t *testing.T) {
	controller := task.NewController(task.NewStore(t.TempDir()), nil)
	role := workspace.Build
	controller.SetRoleSource(func() workspace.Workspace { return role })
	var oldIDs []string
	for _, objective := range []string{"redesign the docs page", "change the info path"} {
		started, err := controller.Begin(contract.IntentContract{
			Objective:    objective,
			Kind:         contract.ObjectiveMutation,
			Verification: []contract.VerificationRequirement{{Kind: contract.VerifyAny}},
		}, nil)
		if err != nil {
			t.Fatalf("Begin(%q): %v", objective, err)
		}
		oldIDs = append(oldIDs, started.ID)
		if _, err := controller.Pause("interrupted"); err != nil {
			t.Fatalf("Pause(%q): %v", objective, err)
		}
		if _, _, err := controller.Detach(); err != nil {
			t.Fatalf("Detach(%q): %v", objective, err)
		}
	}
	program := continuityTestProgram(t, controller)
	program.runTurn("fix it")
	drainProgramEvents(t, program)
	program.state.Apply(PickerMoved{Delta: 1})
	wantID := program.state.Picker.Items[1].Value

	_, cmd := program.choosePicker()
	if cmd == nil {
		t.Fatal("choosing a matching task produced no turn")
	}
	cmd()

	current, ok := controller.Current()
	if !ok {
		t.Fatal("choosing a matching task attached no task")
	}
	if current.ID != wantID {
		t.Fatalf("attached task = %s, want %s", current.ID, wantID)
	}
	foundChosen := false
	for _, id := range oldIDs {
		foundChosen = foundChosen || id == wantID
	}
	if !foundChosen {
		t.Fatalf("selected task %s was not one of the archived matches", wantID)
	}
	if decision := program.TaskDecision(); decision != "TASK_FOLLOW_UP" {
		t.Fatalf("decision = %q, want TASK_FOLLOW_UP", decision)
	}
	if program.ambiguousPrompt != "" {
		t.Fatal("the pending prompt survived the resume choice")
	}
}

// Cancelling the ambiguous picker restores the prompt to the composer; the
// user can edit or resend without retyping from scratch.
func TestAmbiguousContinuationPickerCancelRestoresPrompt(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	p.task.ListResumable = func() []TaskResume {
		return []TaskResume{
			{
				ID: "task-aaaa1111", Status: string(task.StatusPaused), HasContract: true,
				Contract: contract.IntentContract{Kind: contract.ObjectiveMutation, Objective: "redesign the docs page"},
			},
			{
				ID: "task-bbbb2222", Status: string(task.StatusPaused), HasContract: true,
				Contract: contract.IntentContract{Kind: contract.ObjectiveMutation, Objective: "change the info path"},
			},
		}
	}
	p.runTurn("fix it")
	drainProgramEvents(t, p)
	if p.state.Picker == nil || p.state.Picker.Kind != PickerAmbiguousTask {
		t.Fatalf("ambiguous continuation did not open the picker: %+v", p.state.Picker)
	}
	p.closePicker()
	if p.state.Picker != nil {
		t.Fatalf("closing the picker left it open: %+v", p.state.Picker)
	}
	if p.state.Input != "fix it" {
		t.Fatalf("composer = %q, want the cancelled prompt restored", p.state.Input)
	}
	if pending := p.takeAmbiguousPrompt(); pending != "" {
		t.Fatalf("closing the picker left %q pending", pending)
	}
}

func drainProgramEvents(t *testing.T, p *Program) {
	t.Helper()
	for {
		select {
		case event := <-p.events:
			p.apply(event)
		default:
			return
		}
	}
}

// A late task projection from a finished turn must not overwrite the task
// surface after a newer prompt has become the rendered turn. Unattributed
// host projections still apply.
func TestStaleTurnTaskProjectionDoesNotOverwriteNewerTurn(t *testing.T) {
	s := New()
	s.Apply(UserSubmitted{Text: "check this project", Seq: 1})
	s.Apply(TaskProjected{Seq: 1, Projection: TaskProjection{
		ID: "old", Status: "COMPLETED", ObjectiveState: "PROVEN",
		Objective: "check this project and analyze what this project is about?",
	}})
	s.Apply(AssistantDone{Seq: 1})
	s.Apply(UserSubmitted{Text: "can you run it?", Seq: 2})
	s.Apply(TaskProjected{Seq: 2, Projection: TaskProjection{
		ID: "new", Status: "RUNNING", Objective: "can you run it?",
	}})
	// The old turn's completion event lands out of order.
	s.Apply(TaskProjected{Seq: 1, Projection: TaskProjection{
		ID: "old", Status: "COMPLETED", ObjectiveState: "PROVEN",
		Objective: "check this project and analyze what this project is about?",
	}})
	task := latestTaskProjection(&s)
	if task == nil || task.ID != "new" || task.Status != "RUNNING" {
		t.Fatalf("task after stale projection = %+v, want the newer running task", task)
	}
	s.Apply(TaskCleared{Seq: 1})
	if task := latestTaskProjection(&s); task == nil || task.ID != "new" {
		t.Fatalf("stale clear removed the newer task: %+v", task)
	}

	// An out-of-turn host update (e.g. /task resume) carries no seq and applies.
	s.Apply(TaskProjected{Projection: TaskProjection{
		ID: "new", Status: "RUNNING", Objective: "resumed task",
	}})
	task = latestTaskProjection(&s)
	if task == nil || task.Objective != "resumed task" {
		t.Fatalf("unattributed task projection was ignored: %+v", task)
	}
}
