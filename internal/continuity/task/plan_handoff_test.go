package task

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/control/cognition"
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

// Approving a plan must derive its executable contract from the plan's file
// map and verification_contract, not from goal words that happen to sound
// like a verification kind ("build a complete game" is not a build check).
func TestApprovedPlanContractUsesPlanFilesAndVerification(t *testing.T) {
	role := workspace.Ask
	controller := planTestController(t, &role)
	if _, err := controller.Begin(contract.IntentContract{Objective: "plan the game", Kind: contract.ObjectiveInformational}, nil); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if err := controller.RecordArtifact(workspace.Artifact{
		ID: "plan-racing", Kind: workspace.KindPlan, Origin: workspace.Ask, Target: "build a racing game",
		Plan: &workspace.ArtifactPlan{
			Goal: "Design and build a complete racing game",
			Files: []workspace.ArtifactPlanFile{
				{Path: "index.html"}, {Path: "styles.css"}, {Path: "src/main.js"},
			},
			VerificationContract: []string{
				"Serve the folder with a local static server and confirm the menu loads",
				"Drive a full lap by keyboard and confirm the lap counter increments",
			},
		},
	}); err != nil {
		t.Fatalf("RecordArtifact: %v", err)
	}
	approved, err := controller.ApprovePlan()
	if err != nil {
		t.Fatalf("ApprovePlan: %v", err)
	}
	if approved.Contract == nil || approved.Contract.Kind != contract.ObjectiveMutation {
		t.Fatalf("contract = %+v, want executable mutation", approved.Contract)
	}
	if len(approved.Contract.PlannedFiles) != 3 {
		t.Fatalf("planned files = %v, want plan file map", approved.Contract.PlannedFiles)
	}
	for _, requirement := range approved.Contract.Verification {
		if requirement.EffectiveCheck() == contract.CheckBuild {
			t.Fatalf("goal prose became a build check: %+v", requirement)
		}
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

func TestHumanApprovedHandoffApprovesPlanForBuild(t *testing.T) {
	role := workspace.Ask
	controller := planTestController(t, &role)
	intent := contract.IntentContract{Objective: "fix the arithmetic bug", Kind: contract.ObjectiveInformational}
	if _, err := controller.Begin(intent, nil); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if err := controller.RecordArtifact(workspace.Artifact{
		ID: "plan-1", Kind: workspace.KindPlan, Origin: workspace.Ask, Target: "fix Add",
		Plan: &workspace.ArtifactPlan{
			Goal:  "fix Add and keep Mul unchanged",
			Files: []workspace.ArtifactPlanFile{{Path: "calc.go", Change: "fix subtraction"}},
		},
	}); err != nil {
		t.Fatalf("RecordArtifact: %v", err)
	}
	handoff, err := controller.ProposeHandoff(HandoffInput{To: workspace.Build, Reason: "implement the plan"})
	if err != nil {
		t.Fatalf("ProposeHandoff: %v", err)
	}
	if _, err := controller.ApproveHandoff(handoff.ID); err != nil {
		t.Fatalf("ApproveHandoff: %v", err)
	}
	// The turn boundary applies the approved handoff when the live role has
	// moved. That is the same path the TUI confirmation prompt uses.
	role = workspace.Build
	if _, err := controller.Begin(intent, nil); err != nil {
		t.Fatalf("Begin BUILD: %v", err)
	}
	current, ok := controller.Current()
	if !ok || current.Plan == nil || current.Plan.Status != PlanApproved {
		t.Fatalf("plan = %+v, want approved after the human handoff", current.Plan)
	}
	if current.Plan.ExecutionObjective != "fix Add and keep Mul unchanged" || current.Plan.ExecutionApprovedAt.IsZero() {
		t.Fatalf("plan execution state = %+v, want explicit objective and approval time", current.Plan)
	}
	if current.Contract == nil || current.Contract.Kind != contract.ObjectiveMutation {
		t.Fatalf("contract = %+v, want executable mutation after approving the plan", current.Contract)
	}
	if current.Contract.Grounding == nil || !current.Contract.Grounding.MutationIntent ||
		!current.Contract.Grounding.HasAction(contract.GroundingMutate) {
		t.Fatalf("plan contract grounding = %+v, want mutation authority", current.Contract.Grounding)
	}
	contextText := strings.Join(controller.Context(), "\n")
	if !strings.Contains(contextText, "plan [approved]") || !strings.Contains(contextText, "fix Add and keep Mul unchanged") {
		t.Fatalf("BUILD context did not carry the approved plan:\n%s", contextText)
	}
}

func TestReplacementPlanInvariantDropEntersReview(t *testing.T) {
	role := workspace.Ask
	controller := planTestController(t, &role)
	if _, err := controller.Begin(contract.IntentContract{Objective: "change", Kind: contract.ObjectiveMutation}, nil); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if err := controller.RecordArtifact(workspace.Artifact{
		ID: "plan-1", Kind: workspace.KindPlan, Origin: workspace.Ask, Target: "first",
		Plan: &workspace.ArtifactPlan{Goal: "keep the API", Invariants: []string{"keep the public API"}},
	}); err != nil {
		t.Fatalf("RecordArtifact first plan: %v", err)
	}
	if _, err := controller.ApprovePlan(); err != nil {
		t.Fatalf("ApprovePlan: %v", err)
	}
	if err := controller.RecordArtifact(workspace.Artifact{
		ID: "plan-2", Kind: workspace.KindPlan, Origin: workspace.Ask, Target: "second",
		Plan: &workspace.ArtifactPlan{Goal: "replace it with no invariants"},
	}); err != nil {
		t.Fatalf("RecordArtifact replacement plan: %v", err)
	}
	updated, _ := controller.Current()
	if updated.Plan == nil || updated.Plan.Status != PlanDrifted || updated.Plan.DeviationKind != PlanDeviationInvariant {
		t.Fatalf("replacement plan = %+v, want drifted on invariant drop", updated.Plan)
	}
	if updated.Status != StatusNeedsReview || !strings.Contains(updated.ReviewReason, "invariant") {
		t.Fatalf("task status=%s reason=%q, want NEEDS_REVIEW naming the invariant", updated.Status, updated.ReviewReason)
	}
}

func TestFileOutsidePlanMapRecordedAtCheckpoint(t *testing.T) {
	role := workspace.Build
	controller := planTestController(t, &role)
	if _, err := controller.Begin(contract.IntentContract{Objective: "change", Kind: contract.ObjectiveMutation}, nil); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if err := controller.RecordArtifact(workspace.Artifact{
		ID: "plan-1", Kind: workspace.KindPlan, Origin: workspace.Ask, Target: "change a.go",
		Plan: &workspace.ArtifactPlan{Goal: "change only a.go", Files: []workspace.ArtifactPlanFile{{Path: "a.go"}}},
	}); err != nil {
		t.Fatalf("RecordArtifact: %v", err)
	}
	if _, err := controller.ApprovePlan(); err != nil {
		t.Fatalf("ApprovePlan: %v", err)
	}
	controller.evidence = &cognition.EvidenceState{Seq: 2, Items: []cognition.EvidenceItem{{
		ID: "mutation:b.go", Status: cognition.StatusKnown, Retention: cognition.RetentionExact,
		Summary: "changed b.go", Source: cognition.Source{Path: "b.go"}, Seq: 2,
	}}}
	if _, err := controller.Sync(); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	current, _ := controller.Current()
	if current.Plan == nil || current.Plan.DeviationKind != PlanDeviationFile || !strings.Contains(current.Plan.Deviation, "b.go") {
		t.Fatalf("plan deviation = %+v, want b.go outside the file map", current.Plan)
	}
	if current.Plan.Status != PlanDrifted || current.Status != StatusNeedsReview {
		t.Fatalf("file-map drift = plan %q / task %q, want drifted and NEEDS_REVIEW", current.Plan.Status, current.Status)
	}
	if !current.HasEvent(TimelinePlanDrifted, "plan-1", string(PlanDrifted)) {
		t.Fatal("plan file deviation was not recorded in the timeline")
	}
}

func TestJournalDirectoryCoveredByPlanFilesDoesNotDrift(t *testing.T) {
	role := workspace.Build
	controller := planTestController(t, &role)
	if _, err := controller.Begin(contract.IntentContract{Objective: "build the game", Kind: contract.ObjectiveMutation}, nil); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if err := controller.RecordArtifact(workspace.Artifact{
		ID: "plan-1", Kind: workspace.KindPlan, Origin: workspace.Ask, Target: "build the game",
		Plan: &workspace.ArtifactPlan{
			Goal:  "build the game",
			Files: []workspace.ArtifactPlanFile{{Path: "js/main.js"}, {Path: "js/ui.js"}},
		},
	}); err != nil {
		t.Fatalf("RecordArtifact: %v", err)
	}
	if _, err := controller.ApprovePlan(); err != nil {
		t.Fatalf("ApprovePlan: %v", err)
	}
	controller.evidence = &cognition.EvidenceState{Seq: 2, Items: []cognition.EvidenceItem{{
		ID: "mutation:journal:js", Status: cognition.StatusKnown, Retention: cognition.RetentionExact,
		Summary: "changed js", Source: cognition.Source{Tool: "edit-journal", Path: "js"}, Seq: 2,
	}}}
	if _, err := controller.Sync(); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	current, _ := controller.Current()
	if current.Plan == nil || current.Plan.Status != PlanApproved || current.Plan.DeviationKind != "" {
		t.Fatalf("journal directory=%+v, want approved plan without file-map drift", current.Plan)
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
	// A repeated file observation is not progress and must not reset the
	// no-evidence streak.
	controller.evidence.Items = append(controller.evidence.Items, cognitionEvidenceItem("file:repeated.go"))
	controller.evidence.Seq++
	if err := controller.CheckAutomaticSwitch(); !errors.Is(err, ErrHandoffBudget) {
		t.Fatalf("repeated file observation reset the budget: %v", err)
	}
	// New progress evidence resets the consecutive no-evidence streak.
	controller.evidence.Items = append(controller.evidence.Items, cognitionEvidenceItem("mutation:new-file.go"))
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

func TestApprovedPlanContextDirectsExecution(t *testing.T) {
	role := workspace.Ask
	controller := planTestController(t, &role)
	if _, err := controller.Begin(contract.IntentContract{Objective: "build the game", Kind: contract.ObjectiveMutation}, nil); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if err := controller.RecordArtifact(workspace.Artifact{
		ID: "plan-1", Kind: workspace.KindPlan, Origin: workspace.Ask, Target: "build the game",
		Plan: &workspace.ArtifactPlan{
			Goal: "build the game", Files: []workspace.ArtifactPlanFile{{Path: "game.html", Change: "create the game"}},
			VerificationContract: []string{"open game.html in a browser"},
		},
	}); err != nil {
		t.Fatalf("RecordArtifact: %v", err)
	}
	if _, err := controller.ApprovePlan(); err != nil {
		t.Fatalf("ApprovePlan: %v", err)
	}
	role = workspace.Build
	contextText := strings.Join(controller.Context(), "\n")
	for _, want := range []string{
		"plan [approved]",
		"execute this approved plan",
		"game.html",
		"open game.html in a browser",
	} {
		if !strings.Contains(contextText, want) {
			t.Errorf("BUILD context missing %q:\n%s", want, contextText)
		}
	}
}

// The full verification contract is rendered as its own bounded block; the old
// single-line plan block silently truncated it once goal/files/invariants used
// the field cap.
func TestPlanContextExposesCompleteVerificationContract(t *testing.T) {
	role := workspace.Build
	controller := planTestController(t, &role)
	if _, err := controller.Begin(contract.IntentContract{Objective: "split the game", Kind: contract.ObjectiveMutation}, nil); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	checks := []string{
		"open index.html and confirm the canvas renders",
		"verify styles.css loads without a 404",
		"verify script.js is requested from the page",
		"confirm casting a line updates the score",
		"confirm a fish can be caught",
		"confirm the game loop continues after a catch",
		"confirm touch controls respond on a narrow viewport",
		"confirm no console error appears during a cast",
	}
	if err := controller.RecordArtifact(workspace.Artifact{
		ID: "plan-verify", Kind: workspace.KindPlan, Origin: workspace.Ask, Target: "split the game",
		Plan: &workspace.ArtifactPlan{
			Goal:                 "Split the game into index.html, styles.css, and script.js",
			Files:                []workspace.ArtifactPlanFile{{Path: "index.html", Change: "shell"}, {Path: "styles.css", Change: "styles"}, {Path: "script.js", Change: "script"}},
			VerificationContract: checks,
		},
	}); err != nil {
		t.Fatalf("RecordArtifact: %v", err)
	}
	if _, err := controller.ApprovePlan(); err != nil {
		t.Fatalf("ApprovePlan: %v", err)
	}
	current, _ := controller.Current()
	brief := strings.Join(ContextFor(current, workspace.Build, ""), "\n")
	for _, check := range checks {
		if !strings.Contains(brief, check) {
			t.Fatalf("plan briefing omitted verification check %q:\n%s", check, brief)
		}
	}
	if !strings.Contains(brief, "plan [approved]") || !strings.Contains(brief, "execute this approved plan") {
		t.Fatalf("plan briefing lost its execution directive:\n%s", brief)
	}
}

// A file outside the approved plan map is a real drift review boundary, not
// merely an advisory line.
func TestFileDeviationReviewReasonNamesThePlanDrift(t *testing.T) {
	role := workspace.Build
	controller := planTestController(t, &role)
	if _, err := controller.Begin(contract.IntentContract{Objective: "change only a.go", Kind: contract.ObjectiveMutation}, nil); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if err := controller.RecordArtifact(workspace.Artifact{
		ID: "plan-a", Kind: workspace.KindPlan, Origin: workspace.Ask, Target: "change a.go",
		Plan: &workspace.ArtifactPlan{Goal: "change only a.go", Files: []workspace.ArtifactPlanFile{{Path: "a.go"}}},
	}); err != nil {
		t.Fatalf("RecordArtifact: %v", err)
	}
	if _, err := controller.ApprovePlan(); err != nil {
		t.Fatalf("ApprovePlan: %v", err)
	}
	controller.evidence = &cognition.EvidenceState{Seq: 1, Items: []cognition.EvidenceItem{{
		ID: "mutation:b.go", Status: cognition.StatusKnown, Retention: cognition.RetentionExact,
		Summary: "changed b.go", Source: cognition.Source{Path: "b.go"}, Seq: 1,
	}}}
	if _, err := controller.Sync(); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	current, _ := controller.Current()
	if current.Status != StatusNeedsReview || !strings.Contains(current.ReviewReason, "b.go") {
		t.Fatalf("file deviation review = status %s reason %q, want NEEDS_REVIEW naming b.go", current.Status, current.ReviewReason)
	}
	if !strings.Contains(current.Plan.Deviation, "b.go") || current.Plan.Status != PlanDrifted {
		t.Fatalf("plan = %+v, want drifted", current.Plan)
	}
}
