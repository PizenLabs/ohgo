package tui

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/continuity/task"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

func contractHasObservation(requirements []contract.VerificationRequirement, want contract.Observation) bool {
	for _, requirement := range requirements {
		if requirement.Observation.Covers(want) {
			return true
		}
	}
	return false
}

func reviewCorrectionTask(id, objective string) TaskResume {
	return TaskResume{
		ID: id, Status: "NEEDS_REVIEW", Objective: objective, Role: "build",
		HasContract: true,
		Contract: contract.IntentContract{
			Objective: objective, Kind: contract.ObjectiveMutation,
			Verification: []contract.VerificationRequirement{{Kind: contract.VerifyAny}},
		},
	}
}

// A task parked at the last review boundary is the referent of a correction.
// Searching every resumable task made "fix it" ambiguous as soon as another
// reviewed task existed, so the correction started a new task instead of the
// one the user was reacting to.
func TestParkedReviewOwnsACorrectiveFollowUp(t *testing.T) {
	parked := reviewCorrectionTask("parked", "redesign the footer")
	older := reviewCorrectionTask("older", "fix the deployment script")
	p := &Program{}
	p.task.Current = func() (TaskResume, bool) { return parked, true }
	p.lastParkedTaskID = parked.ID
	p.task.ListResumable = func() []TaskResume { return []TaskResume{older, parked} }
	p.task.ResumeTask = func(string) TaskProjection { return TaskProjection{} }

	cases := []struct {
		text     string
		decision string
	}{
		{"fix it", "TASK_FOLLOW_UP"},
		{"however, it is still asymmetrical, please help me adjust the layout", "VERIFICATION_CONFLICT"},
		{"continue", "EXPLICIT_RESUME"},
	}
	for _, tc := range cases {
		got, decision, owned := p.taskContinuationFor(tc.text, "build")
		if !owned || got.ID != parked.ID {
			t.Fatalf("%q attached to %q (owned=%t), want the parked task %q", tc.text, got.ID, owned, parked.ID)
		}
		if decision != tc.decision {
			t.Fatalf("%q decision = %q, want %q", tc.text, decision, tc.decision)
		}
	}

	if got, _, owned := p.taskContinuationFor("summarize the deployment guide", "build"); owned {
		t.Fatalf("an unrelated objective attached to %q", got.ID)
	}
}

// A parked review task is not resumed by repeating its objective. The user
// must say /task resume or state a correction; otherwise every repeated
// description would reopen the reviewed ledger.
func TestParkedReviewDoesNotResumeOnARepeatedObjective(t *testing.T) {
	parked := reviewCorrectionTask("parked", "redesign the footer")
	p := &Program{}
	p.task.Current = func() (TaskResume, bool) { return parked, true }
	p.lastParkedTaskID = parked.ID
	p.task.ListResumable = func() []TaskResume { return []TaskResume{parked} }
	p.task.ResumeTask = func(string) TaskProjection { return TaskProjection{} }

	if got, decision, owned := p.taskContinuationFor("redesign the footer", "build"); owned {
		t.Fatalf("the repeated reviewed objective attached as %q to %q", decision, got.ID)
	}
}

// seedVerifiedReviewTask persists a reviewed task whose last change was
// followed by a successful check. That is the state a resume sees after a
// verified turn that ended at an answer/review boundary.
func seedVerifiedReviewTask(t *testing.T, root string) task.Task {
	t.Helper()
	controller := task.NewController(task.NewStore(root), nil)
	role := workspace.Build
	controller.SetRoleSource(func() workspace.Workspace { return role })
	intent := workspace.BuildIntentContract("Edit note.txt to say hello")
	if intent.Kind != contract.ObjectiveMutation {
		t.Fatalf("objective contract = %+v, want mutation", intent)
	}
	started, err := controller.Begin(intent, nil)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	controller.ObserveTurns([]agent.Turn{
		{Results: []agent.ToolOutcome{{
			ToolName: "write",
			Result: agent.Result{
				Text: "wrote note.txt", Mutates: true,
				AffectedPaths: []string{"note.txt"},
				Details:       map[string]any{"path": "note.txt"},
			},
		}}},
		{Results: []agent.ToolOutcome{{
			ToolName: "verify",
			Result: agent.Result{
				Text: "verification: PASS", Executes: true, Finished: true, Verifies: true,
				Verification: &agent.VerificationEvidence{
					Command: "test -f note.txt", Check: contract.CheckAny,
					Class: agent.VerificationStatic,
				},
			},
		}}},
	})
	if _, err := controller.NeedsReview("the answer was withheld for review"); err != nil {
		t.Fatalf("NeedsReview: %v", err)
	}
	if !controller.HasCurrentChange() {
		t.Fatal("the seeded verified change is not current")
	}
	return started
}

// The recorded failure: a verified task ended in review, the user said "fix
// it", and the turn had no write or verification tool because the prior
// verification still closed the evidence lifecycle. A correction reopens the
// work while preserving the task identity and its observed context.
func TestFixItAfterAVerifiedReviewReopensTheWriteSurface(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "note.txt"), []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	started := seedVerifiedReviewTask(t, root)

	r := newReadinessRuntime(t, root, workspace.Build,
		[]agent.Tool{
			tools.NewReadTool(root), tools.NewWriteTool(root), tools.NewEditTool(root),
			tools.NewVerifyTool(root),
		},
		[]ai.AssistantMessage{
			readinessToolCall("write-fix", "write", map[string]any{
				"path": "note.txt", "content": "hello\n",
			}),
			readinessToolCall("verify-fix", "verify", map[string]any{
				"checks": []any{map[string]any{
					"kind": "command", "command": "test -f note.txt",
				}},
			}),
			readinessAnswer("fixed note.txt and verified it"),
		})
	r.turn("fix it")

	current := r.currentTask()
	if current.ID != started.ID {
		t.Fatalf("the correction replaced the task: %q -> %q", started.ID, current.ID)
	}
	data, err := os.ReadFile(filepath.Join(root, "note.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "hello") {
		t.Fatalf("the correction never reached the file: %q", data)
	}
	if current := r.currentTask(); current.ObjectiveState() != task.ObjectiveProven {
		t.Fatalf("repaired objective = %s (%s), want PROVEN after the new change and check",
			current.ObjectiveState(), current.CompletionSummary())
	}
}

// A state report after a verified change is a conflict, not a fresh task. The
// runtime must keep the task and offer the observation surface before another
// mutation, so the user's report is checked rather than repeated blindly.
func TestStateReportAfterReviewKeepsTheTaskAndRequiresObservation(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "note.txt"), []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	started := seedVerifiedReviewTask(t, root)

	r := newReadinessRuntime(t, root, workspace.Build,
		[]agent.Tool{
			tools.NewReadTool(root), tools.NewWriteTool(root), tools.NewEditTool(root),
			tools.NewVerifyTool(root),
		},
		[]ai.AssistantMessage{
			readinessAnswer("no tools were used"),
		})
	r.turn("however, it is still asymmetrical, please help me adjust the layout")

	current := r.currentTask()
	if current.ID != started.ID {
		t.Fatalf("the state report replaced the task: %q -> %q", started.ID, current.ID)
	}
	// The correction names a rendered-geometry behavior. The task's completion
	// boundary must carry it, or a later static check could claim the layout
	// was established without observing the page.
	if current.Contract == nil || !contractHasObservation(current.Contract.Verification, contract.ObserveBehavioral) {
		t.Fatalf("contract = %+v, want the correction's behavioral observation", current.Contract)
	}
	report, ok := r.controller.LastProjection()
	if !ok {
		t.Logf("task status=%s review=%q contract=%+v", current.Status, current.ReviewReason, current.Contract)
		for _, entry := range r.program.state.Entries {
			if entry.Kind == EntryNotice {
				t.Logf("notice: %s", entry.Notice)
			}
		}
		t.Fatal("the correction recorded no projection")
	}
	if !slices.Contains(report.ToolNames, "read") || !slices.Contains(report.ToolNames, "verify") {
		t.Fatalf("offered tools = %v, want the observation surface", report.ToolNames)
	}
	if slices.Contains(report.ToolNames, "write") || slices.Contains(report.ToolNames, "edit") {
		t.Fatalf("offered tools = %v, want mutation withheld until the report is observed", report.ToolNames)
	}
}

// A conversational acknowledgement has no delta to refine, even when the
// parked task has an observed change to refine.
func TestConversationalAcknowledgementDoesNotRefineAParkedReview(t *testing.T) {
	current := reviewCorrectionTask("parked", "redesign the footer")
	for _, text := range []string{"hello", "thanks", "thank you"} {
		if implementationRefinement(current, text, "build", workspace.BuildIntentContract(text)) {
			t.Fatalf("%q was treated as an implementation refinement", text)
		}
	}
}
