package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/control/cognition"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
)

// regressionDesiredStateRequest is the recorded follow-up that produced no
// change. The request has no imperative head ("I want it to …"), so it was
// classified as informational and BUILD reported mutation=forbidden even
// though the task's own origin was BUILD. The quoted screenshot is attached
// context, not a mutation target.
const regressionDesiredStateRequest = `I want it to display continuously in a closed loop instead of creating a gap like in the illustration. @"Screenshot 2026-11-28 at 5.06.31 PM.png"`

// regressionDesiredStateStyles is a transform-only loop with the duplicate
// copy sized to the viewport, the change the request asks for.
const regressionDesiredStateStyles = `body{margin:0}
.projects__viewport{overflow:hidden}
.projects__track{display:flex;width:max-content;animation:project-scroll 28s linear infinite;will-change:transform}
.projects__group{display:flex;flex:none;gap:.9rem;padding-right:.9rem}
@keyframes project-scroll{from{transform:translate3d(-50%,0,0)}to{transform:translate3d(0,0,0)}}
`

// TestRegressionDesiredStateExecutesTheChange is the recorded failure: the
// request reached a read-only contract, the model answered instead of
// editing, and the task was marked PROVEN with the gap still in the page.
func TestRegressionDesiredStateExecutesTheChange(t *testing.T) {
	root := siteFixture(t)
	// The initial page has one animated projects track, so target enumeration
	// can bind the component before the change.
	initial := `.projects__viewport{overflow:hidden}
.projects__track{display:flex;width:max-content;animation:project-scroll 28s linear infinite}
.projects__group{display:flex;flex:none;gap:.9rem;padding-right:.9rem}
`
	if err := os.WriteFile(filepath.Join(root, "styles.css"), []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}
	enumeration := tools.NewTargetsTool(root).Execute(agent.Context{Ctx: context.Background()}, nil)
	if len(enumeration.Candidates) == 0 {
		t.Fatalf("no candidates enumerated: %s", enumeration.Text)
	}
	candidate := enumeration.Candidates[0]
	reference := "Screenshot 2026-11-28 at 5.06.31 PM.png"
	intent := workspace.BuildIntentContract(regressionDesiredStateRequest)
	if intent.Kind != workspace.ObjectiveMutation {
		t.Fatalf("fixture intent = %s, want mutation", intent.Kind)
	}
	if intent.Grounding == nil || intent.Grounding.Action != contract.GroundingMutate {
		t.Fatalf("fixture grounding = %+v, want a grounded mutation", intent.Grounding)
	}

	facts := cognition.ProbeFacts(root)
	source := tools.NewStructuralSource(root)
	read := &countingTool{inner: tools.NewReadTool(root)}
	write := &countingTool{inner: tools.NewWriteTool(root)}
	check := &countingTool{inner: tools.NewCheckTool(source)}
	script := []ai.AssistantMessage{
		callTurn("read-1", "read", map[string]any{"path": "styles.css"}),
		callTurn("read-2", "read", map[string]any{"path": "index.html"}),
		callTurn("read-3", "read", map[string]any{"path": "script.js"}),
		callTurn("targets-1", "targets", map[string]any{}),
		callTurn("verify-before", "verify", map[string]any{
			"candidate": candidate.ID, "reference": reference,
			"checks": []any{map[string]any{"kind": "browser"}},
		}),
		callTurn("write-1", "write", map[string]any{
			"path": "styles.css", "content": regressionDesiredStateStyles,
		}),
		callTurn("check-1", "check", map[string]any{"mode": "run"}),
		callTurn("verify-1", "verify", map[string]any{
			"candidate": candidate.ID, "reference": reference,
			"checks": []any{map[string]any{"kind": "browser"}},
		}),
		finalAnswer("The projects row now loops continuously with no gap."),
	}
	runaway := callTurn("read-runaway", "read", map[string]any{"path": "styles.css"})
	stream, requests := countingStream(script, runaway)

	opts := options{root: root, settings: config.Default(), autoApprove: true}
	opts.setAuthority(workspace.Build)
	loop, err := agent.New(agent.Config{
		Model:     catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream:    stream,
		Tools:     []agent.Tool{read, write, check, tools.NewTargetsTool(root), newLoopVerifyBoundDiagnosisStub(candidate.ID, reference), tools.NewBashTool(root)},
		Authorize: opts.newSecurityGate(nil),
		MaxTurns:  40,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	shape := cognition.BuildShape(intent, cognition.ShapeParams{
		Authority: "build",
		Facts:     facts,
		Budget:    cognition.BudgetShapeFrom(loop.Budget().Snapshot()),
	})
	projector := cognition.NewProjector(shape, cognition.NewEvidenceState(), facts)
	var lastReport agent.ProjectionReport
	loop.SetGrounding(intent.Grounding)
	loop.SetProjectionHook(projector.Project)
	loop.SetProjectionReportHook(func(report agent.ProjectionReport) { lastReport = report })

	turns, err := loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: regressionDesiredStateRequest}})
	if err != nil && !errors.Is(err, agent.ErrTaskBlocked) {
		t.Fatalf("Run: %v", err)
	}
	if got := len(write.invoked()); got != 1 {
		t.Fatalf("write ran %d time(s), want 1; the run never applied the change (requests=%d)", got, requests())
	}

	body, readErr := os.ReadFile(filepath.Join(root, "styles.css"))
	if readErr != nil {
		t.Fatal(readErr)
	}
	for _, want := range []string{"animation:project-scroll", "translate3d(-50%,0,0)"} {
		if !strings.Contains(string(body), want) {
			t.Fatalf("implementation is missing %q:\n%s", want, body)
		}
	}
	if lastReport.Stage != string(cognition.StageComplete) {
		t.Fatalf("final stage = %q, want complete (missing=%v): %+v",
			lastReport.Stage, lastReport.Missing, lastReport)
	}
	outcome := projectRun("", nil, nil, turns, intent, nil, nil, false, lastReport.EvidenceReview(),
		lastReport.Provenance, loop.LastMutation(), lastReport.Unresolved, lastReport.UnresolvedFacets, lastReport.VerificationLimited)
	if outcome.State != runCompleted {
		t.Fatalf("outcome = %s (%s), want completed", outcome.State, outcome.Reason)
	}
}
