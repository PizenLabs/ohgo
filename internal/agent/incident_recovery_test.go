package agent_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/cognition"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/jsonschema"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

type incidentVerifyTool struct{}

func (incidentVerifyTool) Name() string        { return "verify" }
func (incidentVerifyTool) Description() string { return "verify the built page" }
func (incidentVerifyTool) Parameters() *jsonschema.Schema {
	return jsonschema.MustCompile([]byte(`{"type":"object"}`))
}
func (incidentVerifyTool) Approval() agent.Approval      { return agent.Approval{Tier: agent.TierExec} }
func (incidentVerifyTool) Exclusive(map[string]any) bool { return false }
func (incidentVerifyTool) ActionClasses() []agent.ActionClass {
	return []agent.ActionClass{agent.ActionExecute}
}
func (incidentVerifyTool) Execute(agent.Context, map[string]any) agent.Result {
	return agent.Result{
		Text: "verification: PASS", Executes: true, Finished: true, Verifies: true,
		Verification: &agent.VerificationEvidence{Check: contract.CheckAny, Class: agent.VerificationBehavioral},
		Details:      map[string]any{"command": "verify", "exitCode": 0},
	}
}

type incidentBashTool struct {
	calls *atomic.Int64
}

func (t incidentBashTool) Name() string        { return "bash" }
func (t incidentBashTool) Description() string { return "run a readiness probe" }
func (t incidentBashTool) Parameters() *jsonschema.Schema {
	return jsonschema.MustCompile([]byte(`{
		"type":"object",
		"properties":{"command":{"type":"string"}},
		"required":["command"]
	}`))
}
func (t incidentBashTool) Approval() agent.Approval      { return agent.Approval{Tier: agent.TierExec} }
func (t incidentBashTool) Exclusive(map[string]any) bool { return false }
func (t incidentBashTool) ActionClasses() []agent.ActionClass {
	return []agent.ActionClass{agent.ActionExecute, agent.ActionMutate}
}
func (t incidentBashTool) MutationOperations() []contract.ChangeOp {
	return []contract.ChangeOp{contract.ChangeAny}
}
func (t incidentBashTool) Execute(_ agent.Context, args map[string]any) agent.Result {
	t.calls.Add(1)
	command, _ := args["command"].(string)
	return agent.Result{
		Text: "command succeeded", Executes: true, Finished: true,
		Details: map[string]any{"command": command, "exitCode": 0},
	}
}

type incidentLoopResult struct {
	turns    []agent.Turn
	report   agent.ProjectionReport
	evidence *cognition.EvidenceState
	err      error
}

// runIncidentBuildLoop drives a scripted BUILD objective through the real loop
// and projector so metadata policy and failure re-arming are tested end to end.
func runIncidentBuildLoop(t *testing.T, prompt string, toolSet []agent.Tool, script []ai.AssistantMessage, verificationTurns int) incidentLoopResult {
	t.Helper()
	intent := workspace.BuildIntentContract(prompt)
	facts := cognition.RepositoryFacts{JavaScript: true}
	shape := cognition.BuildShape(intent, cognition.ShapeParams{Authority: "build", Facts: facts})
	evidence := cognition.NewEvidenceState()
	projector := cognition.NewProjector(shape, evidence, facts)
	if verificationTurns > 0 {
		projector.Options.VerificationTurns = verificationTurns
	}

	var requests atomic.Int64
	var lastReport agent.ProjectionReport
	loop, err := agent.New(agent.Config{
		Model:    ai.Model{ID: "m", Provider: "p"},
		Tools:    toolSet,
		MaxTurns: 16,
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			index := int(requests.Add(1)) - 1
			if index >= len(script) {
				t.Fatalf("provider request %d exceeded the script", index+1)
			}
			message := script[index]
			if message.StopReason == "" {
				message.StopReason = ai.StopEndTurn
			}
			return ai.NewCompletedStream(message), nil
		},
		Project:   projector.Project,
		Grounding: intent.Grounding,
		Authorize: allowRead{},
		OnProjection: func(report agent.ProjectionReport) {
			lastReport = report
		},
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	turns, runErr := loop.Run(context.Background(), []agent.Message{
		agent.UserMessage{Text: prompt},
	})
	return incidentLoopResult{turns: turns, report: lastReport, evidence: evidence, err: runErr}
}

// The opening turn must not be spent re-deriving runtime metadata. The model
// gets a concrete creation direction, and the next call writes the project.
func TestProjectStateReadsRecoverIntoWorkspaceCreation(t *testing.T) {
	root := t.TempDir()
	read := tools.NewReadTool(root)
	write := tools.NewWriteTool(root)
	script := []ai.AssistantMessage{
		{Content: []ai.ContentBlock{
			toolCall("state-progress", "read", map[string]any{"path": ".ohgo/progress.json"}),
			toolCall("state-task", "read", map[string]any{"path": ".ohgo/task.md"}),
			toolCall("state-project", "read", map[string]any{"path": ".ohgo/project.yml"}),
		}, StopReason: ai.StopToolUse},
		{Content: []ai.ContentBlock{
			toolCall("write-index", "write", map[string]any{
				"path": "index.html", "content": "<!doctype html><title>Portfolio</title>",
			}),
		}, StopReason: ai.StopToolUse},
		{Content: []ai.ContentBlock{toolCall("verify-1", "verify", map[string]any{})}, StopReason: ai.StopToolUse},
		{Content: []ai.ContentBlock{ai.TextContent{Text: "Created index.html."}}},
	}
	result := runIncidentBuildLoop(t, "Create a static portfolio website with index.html.",
		[]agent.Tool{read, write, incidentVerifyTool{}}, script, 0)
	if result.err != nil {
		t.Fatalf("Run: %v", result.err)
	}
	if len(result.turns) < 2 || len(result.turns[0].Results) != 3 {
		t.Fatalf("turns = %+v, want the three runtime-state reads followed by a write", result.turns)
	}
	for _, outcome := range result.turns[0].Results {
		if !outcome.Result.IsError || outcome.Result.FailureClass != agent.ToolFailureInvalidTarget {
			t.Fatalf("runtime-state read = %+v, want request-level invalid target", outcome.Result)
		}
		if !strings.Contains(outcome.Result.Text, "create/write the requested project files") {
			t.Fatalf("runtime-state guidance = %q, want direct workspace creation", outcome.Result.Text)
		}
	}
	if result.turns[1].Results[0].Result.IsError {
		t.Fatalf("write failed after metadata correction: %s", result.turns[1].Results[0].Result.Text)
	}
	body, err := os.ReadFile(filepath.Join(root, "index.html"))
	if err != nil {
		t.Fatalf("index.html was not created: %v", err)
	}
	if !strings.Contains(string(body), "Portfolio") {
		t.Fatalf("index.html = %q, want written content", body)
	}
	if result.report.Conclusion != nil && result.report.Conclusion.Reason == agent.ConclusionProgressStalled {
		t.Fatalf("metadata correction burned the opening turn: %+v", result.report.Conclusion)
	}
}

type incidentBrowserTool struct {
	calls *atomic.Int64
}

func (t incidentBrowserTool) Name() string        { return "browser_live" }
func (t incidentBrowserTool) Description() string { return "open a live page" }
func (t incidentBrowserTool) Parameters() *jsonschema.Schema {
	return jsonschema.MustCompile([]byte(`{
		"type":"object",
		"properties":{"operation":{"type":"string"},"url":{"type":"string"}},
		"required":["operation"]
	}`))
}
func (t incidentBrowserTool) Approval() agent.Approval      { return agent.Approval{Tier: agent.TierExec} }
func (t incidentBrowserTool) Exclusive(map[string]any) bool { return false }
func (t incidentBrowserTool) ActionClasses() []agent.ActionClass {
	return []agent.ActionClass{agent.ActionExecute}
}
func (t incidentBrowserTool) Execute(_ agent.Context, args map[string]any) agent.Result {
	url, _ := args["url"].(string)
	if t.calls.Add(1) == 1 {
		return agent.Result{
			Text:                  "navigation to " + url + " failed in the browser: net::ERR_CONNECTION_REFUSED (the target may not be serving yet; verify readiness and retry)",
			IsError:               true,
			FailureClass:          agent.ToolFailureTransport,
			FailureRetryable:      true,
			FailureStateDependent: true,
			Details:               map[string]any{"operation": "browser_live"},
		}
	}
	return agent.Result{
		Text:     "url: " + url + "\ntitle: Portfolio",
		Verifies: true,
		Verification: &agent.VerificationEvidence{
			Command: "browser_live open",
			Check:   contract.CheckAny,
			Class:   agent.VerificationBehavioral,
			Target: agent.TargetIdentity{
				Kind: "browser", Primary: url, Modality: "page",
			},
		},
		Details: map[string]any{
			"operation": "open", "url": url, "title": "Portfolio",
		},
	}
}

// A transient browser open failure is re-armed by the readiness probe. The
// identical retry executes instead of deadlocking behind the duplicate guard.
func TestTransientBrowserOpenRecoversAfterReadinessProbe(t *testing.T) {
	root := t.TempDir()
	write := tools.NewWriteTool(root)
	browserCalls := &atomic.Int64{}
	bashCalls := &atomic.Int64{}
	browser := incidentBrowserTool{calls: browserCalls}
	bash := incidentBashTool{calls: bashCalls}
	url := "http://127.0.0.1:8765/index.html"
	script := []ai.AssistantMessage{
		{Content: []ai.ContentBlock{
			toolCall("write-index", "write", map[string]any{
				"path": "index.html", "content": "<!doctype html><title>Portfolio</title>",
			}),
		}, StopReason: ai.StopToolUse},
		{Content: []ai.ContentBlock{
			toolCall("open-1", "browser_live", map[string]any{"operation": "open", "url": url}),
		}, StopReason: ai.StopToolUse},
		{Content: []ai.ContentBlock{
			toolCall("probe-1", "bash", map[string]any{"command": "curl -sf " + url}),
		}, StopReason: ai.StopToolUse},
		{Content: []ai.ContentBlock{
			toolCall("open-2", "browser_live", map[string]any{"operation": "open", "url": url}),
		}, StopReason: ai.StopToolUse},
		{Content: []ai.ContentBlock{ai.TextContent{Text: "Created and verified the page."}}},
	}
	result := runIncidentBuildLoop(t,
		"Create index.html, serve it with python3 -m http.server 8765, and verify http://127.0.0.1:8765/index.html with browser_live.",
		[]agent.Tool{write, browser, bash}, script, 0)
	if errors.Is(result.err, agent.ErrTaskBlocked) {
		t.Fatalf("transient browser failure blocked the task: %v (browser=%d bash=%d report=%+v)",
			result.err, browserCalls.Load(), bashCalls.Load(), result.report)
	}
	if result.err != nil {
		t.Fatalf("Run: %v", result.err)
	}
	if got := browserCalls.Load(); got != 2 {
		t.Fatalf("browser executions = %d, want two (failed open plus re-armed retry); turns=%+v", got, result.turns)
	}
	if got := bashCalls.Load(); got != 1 {
		t.Fatalf("readiness probes = %d, want 1", got)
	}
	if result.report.TrajectoryLiveness != nil &&
		result.report.TrajectoryLiveness.StopReason == agent.LivenessStopModelLoop {
		t.Fatalf("recovered transient failure was labelled model_loop: %+v", result.report.TrajectoryLiveness)
	}
}
