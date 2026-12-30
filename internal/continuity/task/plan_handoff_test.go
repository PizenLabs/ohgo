package task

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
)

func planTestController(t *testing.T, role *workspace.Workspace) *Controller {
	t.Helper()
	controller := NewController(NewStore(t.TempDir()), nil)
	if role != nil {
		controller.SetRoleSource(func() workspace.Workspace { return *role })
	}
	controller.SetModelSource(func() string { return "provider/model-a" })
	controller.SetBaseCommitSource(func() string { return "1111111111111111111111111111111111111111" })
	return controller
}

func TestPlanArtifactPersistsApprovalAndArchive(t *testing.T) {
	role := workspace.Ask
	controller := planTestController(t, &role)
	if _, err := controller.Begin(contract.IntentContract{Objective: "plan the change", Kind: contract.ObjectiveInformational}, nil); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	artifact := workspace.Artifact{
		ID: "plan-1", Kind: workspace.KindPlan, Origin: workspace.Ask, Target: "add the plan state",
		Plan: &workspace.ArtifactPlan{
			Goal:                 "persist an ASK plan",
			Files:                []workspace.ArtifactPlanFile{{Path: "internal/continuity/task/plan.go", Change: "add plan state"}},
			Invariants:           []string{"plan is advisory, never authority"},
			NonGoals:             []string{"no plans directory"},
			VerificationContract: []string{"go test ./internal/continuity/task"},
		},
	}
	if err := controller.RecordArtifact(artifact); err != nil {
		t.Fatalf("RecordArtifact: %v", err)
	}
	current, ok := controller.Current()
	if !ok || current.Plan == nil {
		t.Fatal("plan was not recorded")
	}
	if current.Plan.Status != PlanDraft || current.Plan.SourceModel != "provider/model-a" {
		t.Fatalf("plan = %+v, want draft with source model", current.Plan)
	}
	if current.Plan.BaseCommit == "" || len(current.Plan.FileMap) != 1 || len(current.Plan.Invariants) != 1 {
		t.Fatalf("plan fields = %+v", current.Plan)
	}
	if _, err := controller.ApprovePlan(); err != nil {
		t.Fatalf("ApprovePlan: %v", err)
	}
	approved, _ := controller.Current()
	if approved.Plan.Status != PlanApproved {
		t.Fatalf("status = %s, want approved", approved.Plan.Status)
	}
	// Reload from disk: the plan survives the checkpoint and archive mirror.
	reloaded := NewController(NewStore(controller.Store().Root()), nil)
	if err := reloaded.ensureLoaded(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	loaded, ok := reloaded.Current()
	if !ok || loaded.Plan == nil || loaded.Plan.Status != PlanApproved || loaded.Plan.Goal != "persist an ASK plan" {
		t.Fatalf("reloaded plan = %+v", loaded.Plan)
	}
	if _, _, err := controller.Detach(); err != nil {
		t.Fatalf("Detach: %v", err)
	}
	snapshot, err := controller.Store().LoadArchived(approved.ID)
	if err != nil || !snapshot.Found || snapshot.Task.Plan == nil || snapshot.Task.Plan.Status != PlanApproved {
		t.Fatalf("archived plan = %+v, err=%v", snapshot.Task.Plan, err)
	}
}

func TestPlanBaseCommitDriftMarksStaleOnce(t *testing.T) {
	role := workspace.Ask
	controller := planTestController(t, &role)
	if _, err := controller.Begin(contract.IntentContract{Objective: "plan", Kind: contract.ObjectiveInformational}, nil); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if err := controller.RecordArtifact(workspace.Artifact{
		ID: "plan-1", Kind: workspace.KindPlan, Origin: workspace.Ask, Target: "goal",
	}); err != nil {
		t.Fatalf("RecordArtifact: %v", err)
	}
	controller.SetBaseCommitSource(func() string { return "2222222222222222222222222222222222222222" })
	stale, newly, detail, err := controller.CheckPlanStale()
	if err != nil {
		t.Fatalf("CheckPlanStale: %v", err)
	}
	if !stale || !newly || !strings.Contains(detail, "diverged") {
		t.Fatalf("check = stale=%v newly=%v detail=%q", stale, newly, detail)
	}
	current, _ := controller.Current()
	if current.Plan.Status != PlanStale || current.Plan.DeviationKind != PlanDeviationStale {
		t.Fatalf("plan = %+v, want stale", current.Plan)
	}
	stale, newly, _, err = controller.CheckPlanStale()
	if err != nil || !stale || newly {
		t.Fatalf("second check = stale=%v newly=%v err=%v", stale, newly, err)
	}
	if !current.HasEvent(TimelinePlanStale, "plan-1", string(PlanStale)) {
		t.Fatal("stale plan event missing from timeline")
	}
}

func TestPlanInvariantDropForcesReviewAndBlocksCompletion(t *testing.T) {
	role := workspace.Ask
	controller := planTestController(t, &role)
	if _, err := controller.Begin(contract.IntentContract{Objective: "change", Kind: contract.ObjectiveMutation}, nil); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if err := controller.RecordArtifact(workspace.Artifact{
		ID: "plan-1", Kind: workspace.KindPlan, Origin: workspace.Ask, Target: "goal",
		Plan: &workspace.ArtifactPlan{Goal: "goal", Invariants: []string{"keep the public API"}},
	}); err != nil {
		t.Fatalf("RecordArtifact: %v", err)
	}
	if _, err := controller.ApprovePlan(); err != nil {
		t.Fatalf("ApprovePlan: %v", err)
	}
	updated, err := controller.RecordPlanDeviation(PlanDeviationInvariant, "public API removed")
	if err != nil {
		t.Fatalf("RecordPlanDeviation: %v", err)
	}
	if updated.Plan.Status != PlanDrifted || updated.Plan.DeviationKind != PlanDeviationInvariant {
		t.Fatalf("plan = %+v", updated.Plan)
	}
	if updated.Status != StatusNeedsReview {
		t.Fatalf("status = %s, want NEEDS_REVIEW", updated.Status)
	}
	if !strings.Contains(updated.ReviewReason, "invariant") {
		t.Fatalf("review reason = %q, want invariant deviation", updated.ReviewReason)
	}
	if _, err := controller.CompleteWithEvidence(CompletionEvidence{Complete: true}); !errors.Is(err, ErrUnprovenCompletion) {
		t.Fatalf("completion error = %v, want ErrUnprovenCompletion", err)
	}
}

func TestBounceBudgetBlocksThirdNoEvidenceHandoff(t *testing.T) {
	role := workspace.Build
	controller := planTestController(t, &role)
	if _, err := controller.Begin(contract.IntentContract{Objective: "work", Kind: contract.ObjectiveMutation}, nil); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	// Establish a non-empty evidence mark so "no new evidence" is observable.
	seed := cognitionTestEvidence()
	controller.evidence = &seed
	step := func(from, to workspace.Workspace) {
		t.Helper()
		role = to
		if err := controller.RecordAutomaticSwitch(from, to, "test routing", ""); err != nil {
			t.Fatalf("RecordAutomaticSwitch(%s->%s): %v", from, to, err)
		}
	}
	step(workspace.Build, workspace.Fuzz)
	step(workspace.Fuzz, workspace.Build)
	step(workspace.Build, workspace.Fuzz)
	current, _ := controller.Current()
	if current.Handoff == nil || current.Handoff.ConsecutiveNoEvidence != 2 {
		t.Fatalf("handoff = %+v, want consecutive count 2", current.Handoff)
	}
	if current.Handoff.ReasonCode != HandoffReasonReproNeeded || current.Handoff.ExpectedExit == "" {
		t.Fatalf("handoff reason/exit = %+v", current.Handoff)
	}
	role = workspace.Build
	if err := controller.CheckAutomaticSwitch(); !errors.Is(err, ErrHandoffBudget) {
		t.Fatalf("third check error = %v, want ErrHandoffBudget", err)
	}
	// New evidence resets the consecutive no-evidence streak.
	controller.evidence.Items = append(controller.evidence.Items, cognitionEvidenceItem("new-item"))
	controller.evidence.Seq++
	if err := controller.CheckAutomaticSwitch(); err != nil {
		t.Fatalf("new evidence still blocked: %v", err)
	}
	if err := controller.RecordAutomaticSwitch(workspace.Fuzz, workspace.Build, "new evidence", ""); err != nil {
		t.Fatalf("RecordAutomaticSwitch: %v", err)
	}
	after, _ := controller.Current()
	if after.Handoff.ConsecutiveNoEvidence != 0 {
		t.Fatalf("consecutive count after new evidence = %d, want 0", after.Handoff.ConsecutiveNoEvidence)
	}
}

func TestPruneArchivedRemovesOnlyTerminalBeyondKeep(t *testing.T) {
	store := NewStore(t.TempDir())
	now := time.Now().UTC()
	for i, status := range []Status{StatusCompleted, StatusCancelled, StatusCompleted, StatusNeedsReview} {
		task, err := New("task")
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		task.Status = status
		task.UpdatedAt = now.Add(time.Duration(i) * time.Minute)
		progress := ProgressFrom(task)
		progress.CheckpointAt = task.UpdatedAt
		if err := store.ArchiveTask(task, progress); err != nil {
			t.Fatalf("ArchiveTask: %v", err)
		}
	}
	controller := NewController(store, nil)
	removed, err := controller.PruneArchived(1)
	if err != nil {
		t.Fatalf("PruneArchived: %v", err)
	}
	if removed != 2 {
		t.Fatalf("removed = %d, want 2 oldest terminal archives", removed)
	}
	remaining, err := store.ListArchived()
	if err != nil {
		t.Fatalf("ListArchived: %v", err)
	}
	var terminal, resumable int
	for _, snapshot := range remaining {
		if snapshot.Task.Status.IsTerminal() {
			terminal++
		} else {
			resumable++
		}
	}
	if terminal != 1 || resumable != 1 {
		t.Fatalf("remaining terminal=%d resumable=%d, want 1/1", terminal, resumable)
	}
}

// tiny helpers keeping the evidence constructor readable in this file.
