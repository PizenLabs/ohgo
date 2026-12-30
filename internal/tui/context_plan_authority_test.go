package tui

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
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
