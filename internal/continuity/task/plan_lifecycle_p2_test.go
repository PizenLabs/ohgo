package task

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
)

func planArtifact(id, goal string, files ...string) workspace.Artifact {
	planFiles := make([]workspace.ArtifactPlanFile, 0, len(files))
	for _, path := range files {
		planFiles = append(planFiles, workspace.ArtifactPlanFile{Path: path, Change: "change " + path})
	}
	return workspace.Artifact{
		ID: id, Kind: workspace.KindPlan, Origin: workspace.Ask, Target: goal,
		Plan: &workspace.ArtifactPlan{Goal: goal, Files: planFiles},
	}
}

// Editing an approved plan keeps the plan identity, increments its revision,
// returns it to draft, and removes the old executable completion contract until
// the human approves it again.
func TestPlanRevisionKeepsIDAndResetsApprovalAndContract(t *testing.T) {
	role := workspace.Ask
	controller := planTestController(t, &role)
	if _, err := controller.Begin(contract.IntentContract{
		Objective: "plan how to split the game", Kind: contract.ObjectiveInformational,
	}, nil); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if err := controller.RecordArtifact(planArtifact("plan-split", "split the game", "fishing.html")); err != nil {
		t.Fatalf("RecordArtifact initial: %v", err)
	}
	approved, err := controller.ApprovePlan()
	if err != nil {
		t.Fatalf("ApprovePlan: %v", err)
	}
	if approved.Plan.Status != PlanApproved || approved.Contract == nil || approved.Contract.Kind != contract.ObjectiveMutation {
		t.Fatalf("approved plan/contract = %+v / %+v, want approved mutation", approved.Plan, approved.Contract)
	}
	if approved.Plan.ExecutionObjective == "" || approved.Plan.ExecutionApprovedAt.IsZero() {
		t.Fatalf("approved plan = %+v, want execution state", approved.Plan)
	}

	if err := controller.RecordArtifact(planArtifact("plan-split", "split the game and add audio", "index.html", "styles.css", "script.js")); err != nil {
		t.Fatalf("RecordArtifact revision: %v", err)
	}
	revised, _ := controller.Current()
	if revised.Plan.ID != "plan-split" || revised.Plan.Revision != 2 {
		t.Fatalf("revised plan = %+v, want same id revision 2", revised.Plan)
	}
	if revised.Plan.Status != PlanDraft || revised.Plan.ExecutionObjective != "" || !revised.Plan.ExecutionApprovedAt.IsZero() {
		t.Fatalf("revised plan approval state = %+v, want draft with approval reset", revised.Plan)
	}
	if revised.Contract == nil || revised.Contract.Kind != contract.ObjectiveInformational {
		t.Fatalf("task contract after revision = %+v, want informational draft contract", revised.Contract)
	}
	if revised.Contract.Grounding != nil && revised.Contract.Grounding.MutationIntent {
		t.Fatalf("draft contract still claims mutation: %+v", revised.Contract.Grounding)
	}
	if !revised.HasEvent(TimelinePlanRevised, "plan-split", string(PlanDraft)) {
		t.Fatal("plan revision event missing from timeline")
	}
	if !strings.Contains(strings.Join(ContextFor(revised, workspace.Ask, ""), "\n"), "revision=2") {
		t.Fatal("ASK context does not expose the revised plan revision")
	}
	restoredController := NewController(controller.Store(), nil)
	if _, _, err := restoredController.Restore(); err != nil {
		t.Fatalf("Restore revision checkpoint: %v", err)
	}
	restored, ok := restoredController.Current()
	if !ok || restored.Plan == nil || restored.Plan.Revision != 2 || restored.Plan.Status != PlanDraft {
		t.Fatalf("restored plan = %+v, want revision 2 draft", restored.Plan)
	}

	// Re-approval restores executable state on the revised plan without
	// changing its identity or revision.
	reapproved, err := controller.ApprovePlan()
	if err != nil {
		t.Fatalf("ApprovePlan after revision: %v", err)
	}
	if reapproved.Plan.ID != "plan-split" || reapproved.Plan.Revision != 2 || reapproved.Plan.Status != PlanApproved {
		t.Fatalf("re-approved plan = %+v, want approved revision 2", reapproved.Plan)
	}
	if reapproved.Contract == nil || reapproved.Contract.Kind != contract.ObjectiveMutation ||
		reapproved.Contract.Objective != "split the game and add audio" {
		t.Fatalf("re-approved contract = %+v, want mutation for revised goal", reapproved.Contract)
	}
}

// ReopenPlanForEdit resets approval before the model edits the plan and keeps
// the task identity and evidence intact.
func TestReopenPlanForEditKeepsTaskIdentityAndResetsExecutableContract(t *testing.T) {
	role := workspace.Ask
	controller := planTestController(t, &role)
	created, err := controller.Begin(contract.IntentContract{
		Objective: "plan how to split the game", Kind: contract.ObjectiveInformational,
	}, nil)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if err := controller.RecordArtifact(planArtifact("plan-split", "split the game", "fishing.html")); err != nil {
		t.Fatalf("RecordArtifact: %v", err)
	}
	if _, err := controller.ApprovePlan(); err != nil {
		t.Fatalf("ApprovePlan: %v", err)
	}
	reopened, err := controller.ReopenPlanForEdit()
	if err != nil {
		t.Fatalf("ReopenPlanForEdit: %v", err)
	}
	if reopened.ID != created.ID {
		t.Fatalf("task id changed from %q to %q", created.ID, reopened.ID)
	}
	if reopened.Plan == nil || reopened.Plan.Status != PlanDraft || reopened.Plan.ExecutionObjective != "" {
		t.Fatalf("reopened plan = %+v, want draft with cleared approval", reopened.Plan)
	}
	if reopened.Plan.Revision != 1 {
		t.Fatalf("reopened plan revision = %d, want 1 until the revised artifact lands", reopened.Plan.Revision)
	}
	if reopened.Contract == nil || reopened.Contract.Kind != contract.ObjectiveInformational {
		t.Fatalf("reopened contract = %+v, want informational draft contract", reopened.Contract)
	}
	if reopened.Objective != "plan how to split the game" {
		t.Fatalf("objective = %q, want preserved", reopened.Objective)
	}
}

// Recovery of an approved human handoff whose target is already live must
// perform the same plan approval and contract upgrade as normal application.
func TestReconcileRecoveredHandoffApprovesPlanAndUpgradesContract(t *testing.T) {
	role := workspace.Ask
	controller := planTestController(t, &role)
	if _, err := controller.Begin(contract.IntentContract{
		Objective: "plan how to split the game", Kind: contract.ObjectiveInformational,
	}, nil); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if err := controller.RecordArtifact(planArtifact("plan-split", "split the game", "fishing.html")); err != nil {
		t.Fatalf("RecordArtifact: %v", err)
	}
	handoff, err := controller.ProposeHandoff(HandoffInput{To: workspace.Build, Reason: "execute the approved plan"})
	if err != nil {
		t.Fatalf("ProposeHandoff: %v", err)
	}
	if _, err := controller.ApproveHandoff(handoff.ID); err != nil {
		t.Fatalf("ApproveHandoff: %v", err)
	}
	// Simulate a restart after the human approval and live authority move but
	// before the turn-boundary application recorded the plan approval.
	role = workspace.Build
	recovery, err := controller.ReconcileRecoveredHandoff(workspace.Build)
	if err != nil {
		t.Fatalf("ReconcileRecoveredHandoff: %v", err)
	}
	if recovery.Handoff.Status != HandoffApplied || !recovery.Handoff.Consumed {
		t.Fatalf("recovered handoff = %+v, want applied and consumed", recovery.Handoff)
	}
	current, _ := controller.Current()
	if current.Plan == nil || current.Plan.Status != PlanApproved {
		t.Fatalf("recovered plan = %+v, want approved", current.Plan)
	}
	if current.Plan.ExecutionObjective != "split the game" || current.Plan.ExecutionApprovedAt.IsZero() {
		t.Fatalf("recovered plan execution state = %+v, want explicit objective and approval time", current.Plan)
	}
	if current.Contract == nil || current.Contract.Kind != contract.ObjectiveMutation {
		t.Fatalf("recovered contract = %+v, want executable mutation contract", current.Contract)
	}
	if !current.ExecutionContract.Mutate {
		t.Fatalf("recovered execution contract = %s, want mutation authority", current.ExecutionContract)
	}
	if current.ActiveRole != workspace.Build {
		t.Fatalf("active role = %s, want BUILD", current.ActiveRole)
	}
}
