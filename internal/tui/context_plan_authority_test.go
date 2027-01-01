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
	"github.com/PizenLabs/ohgo/internal/jsonschema"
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

// The recorded sizing failure: a request to expand the game screen because
// the content is cut off, answered with a question, then the deictic "this
// project". The follow-up must carry the mutation contract into BUILD so the
// answer-plan gate cannot close the surface before an edit.
func TestSizingReportFollowUpKeepsBuildMutationSurface(t *testing.T) {
	root := t.TempDir()
	const prompt = "Currently, the game screen is still a bit small and the content is being cut off; it needs to be expanded and adjusted more reasonably."
	if err := os.WriteFile(filepath.Join(root, "game.html"), []byte("<div>fish</div>\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := newReadinessRuntime(t, root, workspace.Build,
		[]agent.Tool{
			tools.NewReadTool(root),
			tools.NewWriteTool(root),
			tools.NewBashTool(root),
		},
		[]ai.AssistantMessage{
			readinessAnswer("Could you share the repo path or file?"),
			readinessToolCall("read-1", "read", map[string]any{"path": "game.html"}),
			readinessAnswer("The page can be expanded."),
		})

	r.turn(prompt)
	r.turn("this project")

	current := r.currentTask()
	if current.Contract == nil || current.Contract.Kind != contract.ObjectiveMutation {
		t.Fatalf("follow-up contract = %+v, want mutation", current.Contract)
	}
	if current.Objective != prompt {
		t.Fatalf("objective = %q, want the resolved prior request", current.Objective)
	}
	report, ok := r.controller.LastProjection()
	if !ok {
		t.Fatal("no projection recorded for the follow-up")
	}
	if strings.Contains(report.Shape, "mutation=forbidden") {
		t.Fatalf("follow-up shape = %q, want mutation authority", report.Shape)
	}
	if report.AnswerEligible {
		t.Fatalf("follow-up reached an answer boundary before the change: %+v", report)
	}
	if !report.ActionRequired {
		t.Fatalf("follow-up projection did not require repository work: %+v", report)
	}
	if report.SurfaceClosedBy != "" {
		t.Fatalf("follow-up closed the surface at %q: %+v", report.SurfaceClosedBy, report)
	}
	if !slices.Contains(report.ToolNames, "read") {
		t.Fatalf("offered tools = %v, want the exploration surface open", report.ToolNames)
	}
	// A stated defect owes its diagnosis before the write surface opens; the
	// projection must either offer write or name the pending reproduction.
	writeOffered := slices.Contains(report.ToolNames, "write")
	writeGatedForDiagnosis := false
	for _, excluded := range report.Excluded {
		if excluded.Tool == "write" && strings.Contains(excluded.Reason, "reproduce") {
			writeGatedForDiagnosis = true
		}
	}
	if !writeOffered && !writeGatedForDiagnosis {
		t.Fatalf("write neither offered nor gated for diagnosis: tools=%v excluded=%+v",
			report.ToolNames, report.Excluded)
	}
}

// sizingLayoutVerifyTool models the browser geometry check: the first call
// diagnoses the clipped stage before the edit, the second verifies the fix.
type sizingLayoutVerifyTool struct{ calls int }

func (v *sizingLayoutVerifyTool) Name() string        { return "verify" }
func (v *sizingLayoutVerifyTool) Description() string { return "observe the rendered layout" }
func (v *sizingLayoutVerifyTool) Parameters() *jsonschema.Schema {
	return jsonschema.MustCompile([]byte(`{"type":"object"}`))
}
func (v *sizingLayoutVerifyTool) Approval() agent.Approval {
	return agent.Approval{Tier: agent.TierExec, Policy: agent.PolicyAllow}
}
func (v *sizingLayoutVerifyTool) Exclusive(map[string]any) bool { return false }
func (v *sizingLayoutVerifyTool) Execute(agent.Context, map[string]any) agent.Result {
	v.calls++
	const viewport = "1280x800"
	baseline := &agent.VerificationEvidence{
		Command: "verify", Check: contract.CheckAny,
		Class:  agent.VerificationBehavioral,
		Target: agent.TargetIdentity{Kind: "browser", Primary: ".panel,.stage", Modality: "geometry", Viewport: viewport},
		Layout: &agent.LayoutEvidence{
			Viewports:  []string{viewport},
			Assertions: []agent.LayoutAssertion{{Selector: ".panel", Within: ".stage"}},
			Rects: []agent.LayoutRect{
				{Viewport: viewport, Selector: ".panel", Left: 120, Top: 100, Right: 620, Bottom: 700, Width: 500, Height: 600},
				{Viewport: viewport, Selector: ".stage", Left: 100, Top: 100, Right: 1100, Bottom: 660, Width: 1000, Height: 560},
			},
		},
	}
	if v.calls == 1 {
		return agent.Result{
			Text:    "layout: FAIL; .panel is 600px tall and does not fit .stage (560px)",
			IsError: true, Executes: true, Finished: true,
			FailureClass: agent.ToolFailureVerification,
			Diagnosis:    baseline,
		}
	}
	minWidth := 900.0
	passing := &agent.VerificationEvidence{
		Command: "verify", Check: contract.CheckAny,
		Class:  agent.VerificationBehavioral,
		Target: agent.TargetIdentity{Kind: "browser", Primary: "#game,.panel,.stage", Modality: "geometry", Viewport: viewport},
		Layout: &agent.LayoutEvidence{
			Viewports: []string{viewport},
			Assertions: []agent.LayoutAssertion{
				{Selector: "#game", Edge: "width", Min: &minWidth},
				{Selector: ".panel", Within: ".stage"},
			},
			Rects: []agent.LayoutRect{
				{Viewport: viewport, Selector: "#game", Left: 140, Top: 80, Right: 1140, Bottom: 642.5, Width: 1000, Height: 562.5},
				{Viewport: viewport, Selector: ".panel", Left: 200, Top: 150, Right: 700, Bottom: 400, Width: 500, Height: 250},
				{Viewport: viewport, Selector: ".stage", Left: 140, Top: 80, Right: 1140, Bottom: 675, Width: 1000, Height: 595},
			},
		},
	}
	return agent.Result{
		Text:     "layout: PASS; #game renders at 1000x562.5 and .panel fits .stage",
		Executes: true, Finished: true, Verifies: true,
		Verification: passing,
	}
}

// The turn that follows the sizing request must reach an actual edit and a
// post-change rendered check, not stop at a read-only survey. The diagnosis
// gates the write; once observed, the real write tool modifies the stage and
// the passing geometry check completes the task.
func TestSizingRequestEditsAndVerifiesRenderedSurface(t *testing.T) {
	root := t.TempDir()
	const prompt = "Currently, the game screen is still a bit small and the content is being cut off; it needs to be expanded and adjusted more reasonably."
	const page = "<div class=\"stage\"><canvas id=\"game\" width=\"960\" height=\"540\"></canvas><div class=\"panel\"></div></div>\n"
	expanded := strings.Replace(page, `width="960" height="540"`, `width="1280" height="720"`, 1)
	if expanded == page {
		t.Fatal("fixture replacement did not apply")
	}
	if err := os.WriteFile(filepath.Join(root, "index.html"), []byte(page), 0o644); err != nil {
		t.Fatal(err)
	}
	verify := &sizingLayoutVerifyTool{}
	r := newReadinessRuntime(t, root, workspace.Build,
		[]agent.Tool{
			tools.NewReadTool(root),
			tools.NewWriteTool(root),
			tools.NewBashTool(root),
			verify,
		},
		[]ai.AssistantMessage{
			readinessToolCall("read-1", "read", map[string]any{"path": "index.html"}),
			readinessToolCall("verify-1", "verify", map[string]any{}),
			readinessToolCall("write-1", "write", map[string]any{"path": "index.html", "content": expanded}),
			readinessToolCall("verify-2", "verify", map[string]any{}),
			readinessAnswer("Expanded the game stage and verified the layout fits."),
		})

	r.turn(prompt)

	if verify.calls != 2 {
		t.Fatalf("verify calls = %d, want the failing diagnosis and the passing check", verify.calls)
	}
	got, err := os.ReadFile(filepath.Join(root, "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != expanded {
		t.Fatalf("index.html = %q, want the expanded stage", got)
	}
	for _, result := range r.toolResults() {
		if result.ToolName == "write" && result.IsError {
			t.Fatalf("the write result was refused: %s", result.Text())
		}
	}
	current := r.currentTask()
	if current.Status != task.StatusCompleted {
		t.Fatalf("task status = %s, want COMPLETED; reason %q", current.Status, current.ReviewReason)
	}
	if current.Objective != prompt {
		t.Fatalf("objective = %q, want the request", current.Objective)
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
