package main

import (
	"testing"

	"github.com/PizenLabs/ohgo/internal/continuity/task"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
)

// The host router seam reads the open task and plan, so the TUI, REPL, and
// headless paths all classify the same deictic plan prompt identically.
func TestHostRequestRequirementUsesOpenPlanContext(t *testing.T) {
	role := workspace.Ask
	controller := task.NewController(task.NewStore(t.TempDir()), nil)
	controller.SetRoleSource(func() workspace.Workspace { return role })
	if _, err := controller.Begin(workspace.IntentContract{
		Objective: "plan how to split the game",
		Kind:      workspace.ObjectiveInformational,
	}, nil); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if err := controller.RecordArtifact(workspace.Artifact{
		ID: "plan-split", Kind: workspace.KindPlan, Origin: workspace.Ask, Target: "split the game",
		Plan: &workspace.ArtifactPlan{
			Goal:  "Split the game into index.html, styles.css, and script.js",
			Files: []workspace.ArtifactPlanFile{{Path: "index.html", Change: "shell"}},
		},
	}); err != nil {
		t.Fatalf("RecordArtifact: %v", err)
	}

	req := hostRequestRequirement(controller, "ok, let's do it", "")
	if req.Capability != workspace.CapabilityMutate || req.PlanOperation != workspace.PlanOperationExecute {
		t.Fatalf("deictic plan requirement = %+v, want mutate/execute_plan", req)
	}
	contract := hostRequestContract(controller, "ok, let's do it", "")
	if contract.Kind != workspace.ObjectiveMutation || contract.Objective != "Split the game into index.html, styles.css, and script.js" {
		t.Fatalf("deictic plan contract = %+v, want approved plan objective", contract)
	}

	ref := hostRequestRequirement(controller, "use the plan as reference only, don't build yet", "")
	if ref.Capability != workspace.CapabilityRead || ref.PlanOperation != workspace.PlanOperationReference {
		t.Fatalf("reference-only requirement = %+v, want read/reference_plan", ref)
	}
}
