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

// The production regression: "Help me split this into 3 files..." followed by
// the deictic referent "this project" must run with mutation authority in
// BUILD, not create an informational task whose tool surface closes after a
// partial read.
func TestDeicticProjectFollowUpKeepsBuildMutationSurface(t *testing.T) {
	root := t.TempDir()
	large := strings.Repeat("<div>fish</div>\n", 1200)
	if err := os.WriteFile(filepath.Join(root, "fishing-game.html"), []byte(large), 0o644); err != nil {
		t.Fatal(err)
	}
	r := newReadinessRuntime(t, root, workspace.Build,
		[]agent.Tool{
			tools.NewReadTool(root),
			tools.NewWriteTool(root),
			tools.NewBashTool(root),
		},
		[]ai.AssistantMessage{
			readinessAnswer("Please paste the code so I can split it."),
			readinessToolCall("read-1", "read", map[string]any{"path": "fishing-game.html"}),
			readinessAnswer("Split requested; the file is ready."),
		})

	r.turn("Help me split this into 3 files: html, css, and js.")
	r.turn("this project")

	current := r.currentTask()
	if current.Contract == nil || current.Contract.Kind != contract.ObjectiveMutation {
		t.Fatalf("follow-up contract = %+v, want mutation", current.Contract)
	}
	if current.Objective != "Help me split this into 3 files: html, css, and js." {
		t.Fatalf("objective = %q, want the resolved prior request", current.Objective)
	}
	report, ok := r.controller.LastProjection()
	if !ok {
		t.Fatal("no projection recorded for the follow-up")
	}
	if strings.Contains(report.Shape, "mutation=forbidden") {
		t.Fatalf("follow-up shape = %q, want mutation authority", report.Shape)
	}
	if !slices.Contains(report.ToolNames, "write") || !slices.Contains(report.ToolNames, "read") {
		t.Fatalf("offered tools = %v, want read and write", report.ToolNames)
	}
	if report.AnswerEligible {
		t.Fatalf("follow-up reached an answer boundary before the split: %+v", report)
	}
}

// Approving a structured plan from ASK for BUILD must upgrade an informational
// planning task to an executable mutation contract. The following BUILD turn
// must offer the write surface and keep the approved plan context.
func TestApprovedPlanUpgradesInformationalTaskForBuild(t *testing.T) {
	root := t.TempDir()
	r := newReadinessRuntime(t, root, workspace.Ask,
		[]agent.Tool{tools.NewReadTool(root), tools.NewWriteTool(root), tools.NewBashTool(root)},
		[]ai.AssistantMessage{readinessAnswer("implemented the approved plan")})

	if _, err := r.controller.Begin(contract.IntentContract{
		Objective: "plan how to split the game", Kind: contract.ObjectiveInformational,
	}, nil); err != nil {
		t.Fatalf("Begin ASK: %v", err)
	}
	if err := r.controller.RecordArtifact(workspace.Artifact{
		ID: "plan-split", Kind: workspace.KindPlan, Origin: workspace.Ask, Target: "split the game",
		Plan: &workspace.ArtifactPlan{
			Goal: "Split the game into index.html, styles.css, and script.js",
			Files: []workspace.ArtifactPlanFile{
				{Path: "index.html", Change: "HTML shell"},
				{Path: "styles.css", Change: "styles"},
				{Path: "script.js", Change: "game script"},
			},
			VerificationContract: []string{"load the page and verify the game loop"},
		},
	}); err != nil {
		t.Fatalf("RecordArtifact plan: %v", err)
	}

	if cmd := r.program.submit("use the plan"); cmd != nil {
		t.Fatal("plan execution ran before the BUILD decision")
	}
	pending := r.program.state.Transition
	if pending == nil || pending.Proposed != "BUILD" || pending.Automatic {
		t.Fatalf("transition = %+v, want a confirmed ASK -> BUILD handoff", pending)
	}
	if *r.role != workspace.Ask {
		t.Fatalf("pending handoff moved authority to %s", *r.role)
	}
	_, cmd := r.program.resolveTransition(true)
	if cmd == nil {
		t.Fatal("approved plan handoff did not release the BUILD turn")
	}
	if *r.role != workspace.Build {
		t.Fatalf("live role = %s, want BUILD", *r.role)
	}
	cmd()
	drainProgram(r.program)

	current := r.currentTask()
	if current.Plan == nil || current.Plan.Status != "approved" {
		t.Fatalf("plan = %+v, want approved", current.Plan)
	}
	if current.Contract == nil || current.Contract.Kind != contract.ObjectiveMutation {
		t.Fatalf("task contract = %+v, want executable mutation after plan approval", current.Contract)
	}
	if current.Contract.Grounding == nil || !current.Contract.Grounding.MutationIntent {
		t.Fatalf("contract grounding = %+v, want mutation intent", current.Contract.Grounding)
	}
	report, ok := r.controller.LastProjection()
	if !ok {
		t.Fatal("no BUILD projection recorded")
	}
	if strings.Contains(report.Shape, "mutation=forbidden") {
		t.Fatalf("BUILD plan shape = %q, want mutation authority", report.Shape)
	}
	if !slices.Contains(report.ToolNames, "write") {
		t.Fatalf("BUILD offered tools = %v, want write for the approved plan", report.ToolNames)
	}
}

// A deictic "ok, let's do it" carries out an open plan just like an explicit
// "use the plan": it proposes ASK -> BUILD and preserves the plan objective.
func TestDeicticPlanExecutionPromptProposesBuild(t *testing.T) {
	root := t.TempDir()
	r := newReadinessRuntime(t, root, workspace.Ask,
		[]agent.Tool{tools.NewReadTool(root), tools.NewWriteTool(root), tools.NewBashTool(root)},
		[]ai.AssistantMessage{readinessAnswer("implemented the approved plan")})
	if _, err := r.controller.Begin(contract.IntentContract{
		Objective: "plan how to split the game", Kind: contract.ObjectiveInformational,
	}, nil); err != nil {
		t.Fatalf("Begin ASK: %v", err)
	}
	if err := r.controller.RecordArtifact(workspace.Artifact{
		ID: "plan-deictic", Kind: workspace.KindPlan, Origin: workspace.Ask, Target: "split the game",
		Plan: &workspace.ArtifactPlan{
			Goal:  "Split the game into index.html, styles.css, and script.js",
			Files: []workspace.ArtifactPlanFile{{Path: "index.html", Change: "shell"}},
		},
	}); err != nil {
		t.Fatalf("RecordArtifact: %v", err)
	}
	if cmd := r.program.submit("ok, let's do it"); cmd != nil {
		t.Fatal("deictic plan execution ran without the BUILD decision")
	}
	pending := r.program.state.Transition
	if pending == nil || pending.Proposed != "BUILD" || pending.Automatic {
		t.Fatalf("transition = %+v, want confirmed ASK -> BUILD", pending)
	}
	if *r.role != workspace.Ask {
		t.Fatalf("pending decision moved authority to %s", *r.role)
	}
	_, cmd := r.program.resolveTransition(true)
	if cmd == nil {
		t.Fatal("approved deictic plan handoff did not release the BUILD turn")
	}
	if *r.role != workspace.Build {
		t.Fatalf("live role = %s, want BUILD", *r.role)
	}
	cmd()
	drainProgram(r.program)
	current := r.currentTask()
	if current.Plan == nil || current.Plan.Status != "approved" {
		t.Fatalf("plan = %+v, want approved", current.Plan)
	}
	if current.Contract == nil || current.Contract.Kind != contract.ObjectiveMutation {
		t.Fatalf("contract = %+v, want mutation after plan approval", current.Contract)
	}
	if current.Plan.ExecutionObjective == "" {
		t.Fatal("approved plan did not record an execution objective")
	}
}

// A reference-only phrase that mentions the plan must not raise a BUILD
// confirmation from ASK.
func TestPlanReferenceOnlyDoesNotProposeBuild(t *testing.T) {
	root := t.TempDir()
	r := newReadinessRuntime(t, root, workspace.Ask,
		[]agent.Tool{tools.NewReadTool(root), tools.NewWriteTool(root)},
		[]ai.AssistantMessage{readinessAnswer("the plan is for reference only")})
	if _, err := r.controller.Begin(contract.IntentContract{
		Objective: "plan how to split the game", Kind: contract.ObjectiveInformational,
	}, nil); err != nil {
		t.Fatalf("Begin ASK: %v", err)
	}
	if err := r.controller.RecordArtifact(workspace.Artifact{
		ID: "plan-ref", Kind: workspace.KindPlan, Origin: workspace.Ask, Target: "split the game",
		Plan: &workspace.ArtifactPlan{
			Goal:  "Split the game into index.html, styles.css, and script.js",
			Files: []workspace.ArtifactPlanFile{{Path: "index.html", Change: "shell"}},
		},
	}); err != nil {
		t.Fatalf("RecordArtifact: %v", err)
	}
	_ = r.program.submit("use the plan as reference only, don't build yet")
	if r.program.state.Transition != nil {
		t.Fatalf("reference-only request raised a transition: %+v", r.program.state.Transition)
	}
	if *r.role != workspace.Ask {
		t.Fatalf("reference-only request moved authority to %s", *r.role)
	}
}

// Plan reference, discussion, and edit prompts attach to the open plan task
// instead of detaching it or starting a new objective.
func TestPlanOperationPromptsAttachToOpenPlanTask(t *testing.T) {
	current := TaskResume{
		Status:      "RUNNING",
		Objective:   "create the fishing game",
		Role:        "ask",
		PlanStatus:  "approved",
		PlanGoal:    "Split the game into index.html, styles.css, and script.js",
		HasContract: true,
		Contract: contract.IntentContract{
			Objective: "create the fishing game",
			Kind:      contract.ObjectiveMutation,
		},
	}
	cases := []struct {
		text string
		want string
	}{
		{"change step 2 of the plan", "PLAN_EDIT"},
		{"use the plan as reference only, don't build yet", "PLAN_REFERENCE"},
		{"explain why we should not use the plan", "PLAN_DISCUSS"},
		{"ok, let's do it", "PLAN_EXECUTION"},
	}
	for _, tc := range cases {
		decision, owned := taskTurnDecision(current, tc.text, "ask", workspace.BuildIntentContract(tc.text))
		if !owned || decision != tc.want {
			t.Errorf("taskTurnDecision(%q) = %q owned=%v, want %q owned=true", tc.text, decision, owned, tc.want)
		}
	}
}

// A plan-edit turn keeps the task identity while reopening the plan and
// resetting its executable contract through the task hook.
func TestPlanEditTurnKeepsTaskAndReopensPlan(t *testing.T) {
	root := t.TempDir()
	r := newReadinessRuntime(t, root, workspace.Ask,
		[]agent.Tool{tools.NewReadTool(root), tools.NewWriteTool(root)},
		[]ai.AssistantMessage{readinessAnswer("updated the plan")})
	created, err := r.controller.Begin(contract.IntentContract{
		Objective: "plan how to split the game", Kind: contract.ObjectiveInformational,
	}, nil)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if err := r.controller.RecordArtifact(workspace.Artifact{
		ID: "plan-edit", Kind: workspace.KindPlan, Origin: workspace.Ask, Target: "split the game",
		Plan: &workspace.ArtifactPlan{
			Goal:  "Split the game into index.html, styles.css, and script.js",
			Files: []workspace.ArtifactPlanFile{{Path: "index.html", Change: "shell"}},
		},
	}); err != nil {
		t.Fatalf("RecordArtifact: %v", err)
	}
	if _, err := r.controller.ApprovePlan(); err != nil {
		t.Fatalf("ApprovePlan: %v", err)
	}
	r.turn("change step 2 of the plan")
	current := r.currentTask()
	if current.ID != created.ID {
		t.Fatalf("plan edit detach/replaced the task: %q -> %q", created.ID, current.ID)
	}
	if current.Plan == nil || current.Plan.Status != task.PlanDraft || current.Plan.ExecutionObjective != "" {
		t.Fatalf("plan after edit turn = %+v, want draft with approval reset", current.Plan)
	}
}

// A completed ASK planning task still owns its plan. The execution prompt must
// propose BUILD and create a new task seeded with the approved plan and the
// plan objective, not a cold task carrying only the deictic prompt.
func TestCompletedAskPlanExecutionCreatesApprovedBuildTask(t *testing.T) {
	root := t.TempDir()
	r := newReadinessRuntime(t, root, workspace.Ask,
		[]agent.Tool{tools.NewReadTool(root), tools.NewWriteTool(root), tools.NewBashTool(root)},
		[]ai.AssistantMessage{readinessAnswer("implemented the racing game")})
	if _, err := r.controller.Begin(contract.IntentContract{
		Objective: "plan a racing game", Kind: contract.ObjectiveInformational,
	}, nil); err != nil {
		t.Fatalf("Begin ASK: %v", err)
	}
	if err := r.controller.RecordArtifact(workspace.Artifact{
		ID: "plan-race", Kind: workspace.KindPlan, Origin: workspace.Ask, Target: "race plan",
		Plan: &workspace.ArtifactPlan{
			Goal:                 "Build a top-down racing game",
			Files:                []workspace.ArtifactPlanFile{{Path: "index.html", Change: "game shell"}},
			VerificationContract: []string{"node --check js/game.js"},
		},
	}); err != nil {
		t.Fatalf("RecordArtifact: %v", err)
	}
	if _, err := r.controller.Complete(); err != nil {
		t.Fatalf("Complete ASK: %v", err)
	}
	source := r.currentTask()
	if !source.Status.IsTerminal() {
		t.Fatalf("ASK task status = %s, want terminal", source.Status)
	}

	if cmd := r.program.submit("ok, let's do it"); cmd != nil {
		t.Fatal("completed-plan execution ran without the BUILD decision")
	}
	pending := r.program.state.Transition
	if pending == nil || pending.Proposed != "BUILD" || pending.Automatic {
		t.Fatalf("transition = %+v, want confirmed ASK -> BUILD", pending)
	}
	_, cmd := r.program.resolveTransition(true)
	if cmd == nil {
		t.Fatal("approved completed-plan execution did not release the BUILD turn")
	}
	cmd()
	drainProgram(r.program)

	current := r.currentTask()
	if current.ID == source.ID {
		t.Fatal("completed planning task was reopened instead of seeding a new task")
	}
	if current.Objective != "Build a top-down racing game" {
		t.Fatalf("objective = %q, want the plan goal", current.Objective)
	}
	if current.Plan == nil || current.Plan.ID != "plan-race" || current.Plan.Status != task.PlanApproved {
		t.Fatalf("plan = %+v, want the predecessor plan approved", current.Plan)
	}
	if current.Contract == nil || current.Contract.Kind != contract.ObjectiveMutation {
		t.Fatalf("contract = %+v, want executable mutation", current.Contract)
	}
	if !current.ExecutionContract.PermitsRole(workspace.Build) {
		t.Fatalf("execution contract = %s, want BUILD authority", current.ExecutionContract)
	}
}
