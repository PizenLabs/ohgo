package agent_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/cognition"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/jsonschema"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// livenessBashTool is a deterministic failing/succeeding execution capability.
// It models the observable shape of a command attempt without depending on an
// operating-system service or a real model.
type livenessBashTool struct {
	calls   *atomic.Int64
	succeed func(command string) bool
}

func (t livenessBashTool) Name() string        { return "bash" }
func (t livenessBashTool) Description() string { return "run a command" }
func (t livenessBashTool) Parameters() *jsonschema.Schema {
	return jsonschema.MustCompile([]byte(`{
		"type":"object",
		"properties":{"command":{"type":"string"}},
		"required":["command"]
	}`))
}
func (t livenessBashTool) Approval() agent.Approval      { return agent.Approval{Tier: agent.TierExec} }
func (t livenessBashTool) Exclusive(map[string]any) bool { return false }
func (t livenessBashTool) ActionClasses() []agent.ActionClass {
	return []agent.ActionClass{agent.ActionExecute, agent.ActionMutate}
}
func (t livenessBashTool) MutationOperations() []contract.ChangeOp {
	return []contract.ChangeOp{contract.ChangeModify}
}
func (t livenessBashTool) Execute(_ agent.Context, args map[string]any) agent.Result {
	t.calls.Add(1)
	command, _ := args["command"].(string)
	if t.succeed != nil && t.succeed(command) {
		return agent.Result{
			Text:     "command succeeded",
			Executes: true,
			Finished: true,
			Details:  map[string]any{"command": command, "exitCode": 0},
		}
	}
	return agent.Result{
		Text:         "command failed: address already in use",
		IsError:      true,
		Executes:     true,
		Finished:     true,
		FailureClass: agent.ToolFailureCommand,
		Details:      map[string]any{"command": command, "exitCode": 1},
	}
}

func livenessCall(id, name string, args map[string]any) ai.AssistantMessage {
	return ai.AssistantMessage{
		Content:    []ai.ContentBlock{ai.ToolCall{ID: id, Name: name, Arguments: args}},
		StopReason: ai.StopToolUse,
	}
}

// livenessMutationTool is a deterministic edit capability that always reports
// the same change, so a repeated implementation attempt adds no new work.
type livenessMutationTool struct {
	calls *atomic.Int64
}

func (t livenessMutationTool) Name() string        { return "edit" }
func (t livenessMutationTool) Description() string { return "edit a file" }
func (t livenessMutationTool) Parameters() *jsonschema.Schema {
	return jsonschema.MustCompile([]byte(`{
		"type":"object",
		"properties":{"path":{"type":"string"}},
		"required":["path"]
	}`))
}
func (t livenessMutationTool) Approval() agent.Approval      { return agent.Approval{Tier: agent.TierWrite} }
func (t livenessMutationTool) Exclusive(map[string]any) bool { return false }
func (t livenessMutationTool) ActionClasses() []agent.ActionClass {
	return []agent.ActionClass{agent.ActionMutate}
}
func (t livenessMutationTool) MutationOperations() []contract.ChangeOp {
	return []contract.ChangeOp{contract.ChangeModify}
}
func (t livenessMutationTool) Execute(_ agent.Context, args map[string]any) agent.Result {
	t.calls.Add(1)
	path, _ := args["path"].(string)
	if path == "" {
		path = "README.md"
	}
	return agent.Result{
		Text:          "edited " + path,
		Mutates:       true,
		AffectedPaths: []string{path},
		Details: map[string]any{
			"path": path,
			"diff": "@@ -1 +1 @@\n-old\n+identical implementation",
		},
	}
}

// livenessVerifyTool always reports a failed check against the current state.
type livenessVerifyTool struct {
	calls *atomic.Int64
}

func (t livenessVerifyTool) Name() string        { return "verify" }
func (t livenessVerifyTool) Description() string { return "run a verification check" }
func (t livenessVerifyTool) Parameters() *jsonschema.Schema {
	return jsonschema.MustCompile([]byte(`{
		"type":"object",
		"properties":{"command":{"type":"string"}},
		"required":["command"]
	}`))
}
func (t livenessVerifyTool) Approval() agent.Approval      { return agent.Approval{Tier: agent.TierExec} }
func (t livenessVerifyTool) Exclusive(map[string]any) bool { return false }
func (t livenessVerifyTool) ActionClasses() []agent.ActionClass {
	return []agent.ActionClass{agent.ActionExecute}
}
func (t livenessVerifyTool) Execute(_ agent.Context, args map[string]any) agent.Result {
	t.calls.Add(1)
	command, _ := args["command"].(string)
	return agent.Result{
		Text:         "verification FAILED: " + command,
		IsError:      true,
		Executes:     true,
		Finished:     true,
		FailureClass: agent.ToolFailureVerification,
		Details:      map[string]any{"command": command, "exitCode": 1},
	}
}

func livenessAnswer(text string) ai.AssistantMessage {
	return ai.AssistantMessage{
		Content:    []ai.ContentBlock{ai.TextContent{Text: text}},
		StopReason: ai.StopEndTurn,
	}
}

func livenessShape() (cognition.TaskShape, contract.IntentContract) {
	intent := contract.IntentContract{
		Kind:      contract.ObjectiveMutation,
		Objective: "Write README.md.",
		Targets:   []contract.Target{{Kind: contract.TargetPath, Value: "README.md"}},
		Verification: []contract.VerificationRequirement{{
			Kind: contract.VerifyAny,
		}},
	}
	shape := cognition.BuildShape(intent, cognition.ShapeParams{
		Authority: "build",
		Facts:     cognition.RepositoryFacts{Go: true},
	})
	return shape, intent
}

type livenessLoopResult struct {
	turns    []agent.Turn
	report   agent.ProjectionReport
	requests int64
	err      error
}

// runLivenessLoop drives one scripted run through the production loop with a
// real task-shaped projector. Each script entry is one provider response.
func runLivenessLoop(t *testing.T, model ai.Model, shape cognition.TaskShape, tool agent.Tool, script []ai.AssistantMessage, maxTurns int) livenessLoopResult {
	t.Helper()
	projector := cognition.NewProjector(shape, cognition.NewEvidenceState(), cognition.RepositoryFacts{Go: true})
	var requests atomic.Int64
	var lastReport agent.ProjectionReport
	loop, err := agent.New(agent.Config{
		Model:    model,
		Tools:    []agent.Tool{tool, evidenceReadTool{}},
		MaxTurns: maxTurns,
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
		Authorize: allowRead{},
		OnProjection: func(report agent.ProjectionReport) {
			lastReport = report
		},
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	turns, runErr := loop.Run(context.Background(), []agent.Message{
		agent.UserMessage{Text: shape.Objective},
	})
	return livenessLoopResult{turns: turns, report: lastReport, requests: requests.Load(), err: runErr}
}

// The recorded provider/model scenario is contained by the same control-plane
// invariant regardless of model or provider identity.
func TestTrajectoryLivenessIsModelIndependent(t *testing.T) {
	models := []ai.Model{
		{ID: "nvidia/looping-model", Provider: "nvidia"},
		{ID: "openai/other-model", Provider: "openai"},
		{ID: "local/deterministic-model", Provider: "ollama"},
	}
	commands := []string{
		"python3 -m http.server 8888",
		"npx serve --port 8889",
		"npm run dev -- --port 9090",
		"node server.js 3000",
		"python3 -m http.server 3001",
		"npx serve --port 3002",
	}
	script := make([]ai.AssistantMessage, 0, len(commands))
	for i, command := range commands {
		script = append(script, livenessCall("call-"+itoaTest(i), "bash", map[string]any{"command": command}))
	}

	var reference *agent.TrajectoryLiveness
	for _, model := range models {
		t.Run(model.Provider+"/"+model.ID, func(t *testing.T) {
			shape, intent := livenessShape()
			var calls atomic.Int64
			result := runLivenessLoop(t, model, shape, livenessBashTool{calls: &calls}, script, 40)
			if !errors.Is(result.err, agent.ErrTaskBlocked) {
				t.Fatalf("run error = %v, want ErrTaskBlocked from liveness containment", result.err)
			}
			if result.requests > 4 {
				t.Fatalf("provider requests = %d, want bounded containment after 3 failures + answer request", result.requests)
			}
			if got := calls.Load(); got > 3 {
				t.Fatalf("tool executions = %d, want at most 3 attempts", got)
			}
			liveness := result.report.TrajectoryLiveness
			if liveness == nil || liveness.Status != agent.TrajectoryConfirmedLoop ||
				liveness.StopReason != agent.LivenessStopModelLoop {
				t.Fatalf("liveness = %+v, want confirmed model loop", liveness)
			}
			if result.report.Conclusion == nil || result.report.Conclusion.Reason != agent.ConclusionModelLoop {
				t.Fatalf("conclusion = %+v, want model_loop", result.report.Conclusion)
			}
			// A confirmed loop must not become success or a capability failure.
			classified := agent.ClassifyRunOutcome(result.err, agent.CompletionInput{
				Turns: result.turns, Contract: intent,
				EvidenceReview: result.report.EvidenceReview(),
			}, false)
			if classified.Verdict == agent.RunCompleted || classified.Verdict == agent.RunCompletedLimited {
				t.Fatalf("loop containment became completion: %+v", classified)
			}
			if liveness.StopReason == agent.LivenessStopModelLoop &&
				strings.Contains(strings.ToLower(liveness.FailureClass), "capability") {
				t.Fatalf("command failure was misclassified as a capability outage: %+v", liveness)
			}
			if reference == nil {
				copied := *liveness
				copied.Strategy = "" // display text may differ by command, invariant does not
				reference = &copied
				return
			}
			got := *liveness
			got.Strategy = ""
			if got.Status != reference.Status || got.StopReason != reference.StopReason ||
				got.RepeatedStrategy != reference.RepeatedStrategy ||
				got.RepeatedFailure != reference.RepeatedFailure ||
				got.MeaningfulProgress != reference.MeaningfulProgress ||
				got.Attempts != reference.Attempts || got.LastProgressTurn != reference.LastProgressTurn ||
				got.FailureClass != reference.FailureClass {
				t.Fatalf("model %v produced liveness %+v, want invariant %+v", model, got, *reference)
			}
		})
	}
}

// A legitimate failure followed by a strategy change and success survives the
// same loop/liveness path and remains contained by no false positive.
func TestTrajectoryLivenessPreservesRecoveryInLoop(t *testing.T) {
	shape, _ := livenessShape()
	var calls atomic.Int64
	tool := livenessBashTool{
		calls: &calls,
		succeed: func(command string) bool {
			return strings.Contains(command, "health-ok")
		},
	}
	script := []ai.AssistantMessage{
		livenessCall("c1", "bash", map[string]any{"command": "curl http://localhost:8888/health"}),
		livenessCall("c2", "bash", map[string]any{"command": "curl http://localhost:8889/health-ok"}),
		livenessAnswer("The service responded on the corrected port."),
	}
	result := runLivenessLoop(t, ai.Model{ID: "m", Provider: "p"}, shape, tool, script, 20)
	if result.err != nil {
		t.Fatalf("recovery run error = %v", result.err)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("tool calls = %d, want 2", got)
	}
	if result.report.Terminal {
		t.Fatalf("recovery run was stopped by liveness: %s", result.report.StopReason)
	}
	liveness := result.report.TrajectoryLiveness
	if liveness == nil || liveness.Status == agent.TrajectoryConfirmedLoop {
		t.Fatalf("recovery was classified as loop: %+v", liveness)
	}
}

// A confirmed loop followed by model prose must not be published as proof of
// completion: the control-plane review boundary still owns the verdict.
func TestConfirmedLoopAnswerIsNotCertifiedComplete(t *testing.T) {
	shape, intent := livenessShape()
	var calls atomic.Int64
	script := []ai.AssistantMessage{
		livenessCall("c1", "bash", map[string]any{"command": "python3 -m http.server 8888"}),
		livenessCall("c2", "bash", map[string]any{"command": "python3 -m http.server 8889"}),
		livenessCall("c3", "bash", map[string]any{"command": "python3 -m http.server 9090"}),
		livenessAnswer("Completed: fixed and verified everything."),
	}
	result := runLivenessLoop(t, ai.Model{ID: "m", Provider: "p"}, shape, livenessBashTool{calls: &calls}, script, 20)
	if result.err != nil {
		t.Fatalf("run error = %v, want final answer request to be judged by completion", result.err)
	}
	if result.report.Terminal != true || result.report.Conclusion == nil ||
		result.report.Conclusion.Reason != agent.ConclusionModelLoop {
		t.Fatalf("terminal report = %+v, want model_loop conclusion", result.report)
	}
	completion := agent.EvaluateTaskCompletion(agent.CompletionInput{
		Turns: result.turns, Contract: intent,
		EvidenceReview: result.report.EvidenceReview(),
	})
	if completion.Complete() {
		t.Fatalf("a loop-blocked answer was certified complete: %s", completion.Reason)
	}
	if completion.Reason == "" {
		t.Fatal("completion gave no truthful reason for refusing the loop answer")
	}
}

// A real loop repeating an identical implementation attempt and failed check
// must contain the loop through the failure path as model_loop, not mislabel a
// working verify capability as unavailable.
func TestLoopContainsRepeatedVerificationFailureWithoutCapabilityBlock(t *testing.T) {
	shape, intent := livenessShape()
	var edits, verifications atomic.Int64
	editTool := livenessMutationTool{calls: &edits}
	verifyTool := livenessVerifyTool{calls: &verifications}
	projector := cognition.NewProjector(shape, cognition.NewEvidenceState(), cognition.RepositoryFacts{Go: true})
	script := []ai.AssistantMessage{
		livenessCall("edit-0", "edit", map[string]any{"path": "README.md"}),
		livenessCall("verify-0", "verify", map[string]any{"command": "go test ./..."}),
		livenessCall("edit-1", "edit", map[string]any{"path": "README.md"}),
		livenessCall("verify-1", "verify", map[string]any{"command": "go test ./..."}),
		livenessCall("verify-2", "verify", map[string]any{"command": "go test ./..."}),
		livenessAnswer("Completed: implemented and verified."),
	}
	var requests atomic.Int64
	var lastReport agent.ProjectionReport
	loop, err := agent.New(agent.Config{
		Model:    ai.Model{ID: "m", Provider: "p"},
		Tools:    []agent.Tool{editTool, verifyTool, evidenceReadTool{}},
		MaxTurns: 20,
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
		Authorize: allowRead{},
		OnProjection: func(report agent.ProjectionReport) {
			lastReport = report
		},
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	turns, runErr := loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: shape.Objective}})
	if runErr != nil {
		t.Fatalf("run error = %v, want final answer judged by completion", runErr)
	}
	if verifications.Load() < 1 || verifications.Load() > 3 {
		t.Fatalf("verify executed %d times, want bounded repeated attempts", verifications.Load())
	}
	if requests.Load() > 6 {
		t.Fatalf("requests = %d, want bounded loop containment", requests.Load())
	}
	if lastReport.TrajectoryLiveness == nil ||
		lastReport.TrajectoryLiveness.Status != agent.TrajectoryConfirmedLoop ||
		lastReport.TrajectoryLiveness.StopReason != agent.LivenessStopModelLoop {
		t.Fatalf("liveness = %+v, want confirmed model loop", lastReport.TrajectoryLiveness)
	}
	if lastReport.Conclusion == nil || lastReport.Conclusion.Reason != agent.ConclusionModelLoop {
		t.Fatalf("conclusion = %+v, want model_loop", lastReport.Conclusion)
	}
	failures := projector.Evidence.FailureState()
	for _, record := range failures.Records {
		if string(record.Class) == agent.ToolFailureVerification && record.Blocks() {
			t.Fatalf("verification failure blocked capability: %+v", record)
		}
	}
	completion := agent.EvaluateTaskCompletion(agent.CompletionInput{
		Turns: turns, Contract: intent,
		EvidenceReview: lastReport.EvidenceReview(),
	})
	if completion.Complete() {
		t.Fatalf("loop answer was certified complete: %s", completion.Reason)
	}
}

func itoaTest(value int) string {
	if value == 0 {
		return "0"
	}
	var digits []byte
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	return string(digits)
}

// livenessDelegateSpawner runs a real child agent loop whose trajectory loops.
type livenessDelegateSpawner struct {
	parent      agent.Config
	child       *cognition.Projector
	spawns      *atomic.Int64
	childReport agent.ProjectionReport
	childErr    error
}

func (s *livenessDelegateSpawner) Spawn(ctx context.Context, spec agent.SubagentSpec) (agent.SubagentResult, error) {
	s.spawns.Add(1)
	spec.Project = s.child.Project
	spec.OnProjection = func(report agent.ProjectionReport) { s.childReport = report }
	spec.CompletionReview = func() string { return "" }
	result, err := agent.RunSubagent(ctx, s.parent, spec)
	s.childErr = err
	return result, err
}

// Parent and child agents cannot create an uncontrolled re-delegation loop:
// the child contains its own repeated strategy, the child's failure is the
// truthful state returned to the parent, and the parent stops delegating the
// same failing assignment instead of blindly spawning forever.
func TestTrajectoryLivenessContainsDelegatedChildAndParentRedelegation(t *testing.T) {
	shape, _ := livenessShape()
	var childCalls, parentRequests, childRequests atomic.Int64

	stream := func(_ context.Context, req ai.Request) (*ai.Stream, error) {
		isChild := false
		for _, message := range req.Messages {
			if user, ok := message.(ai.UserMessage); ok {
				for _, block := range user.Content {
					if text, ok := block.(ai.TextContent); ok && strings.Contains(text.Text, "child task") {
						isChild = true
					}
				}
			}
		}
		if isChild {
			index := int(childRequests.Add(1))
			return ai.NewCompletedStream(livenessCall("child-call-"+itoaTest(index), "bash", map[string]any{
				"command": "python3 -m http.server 8888",
			})), nil
		}
		index := int(parentRequests.Add(1))
		return ai.NewCompletedStream(livenessCall("parent-call-"+itoaTest(index), "task", map[string]any{
			"prompt": "child task: fix the parser",
		})), nil
	}

	spawner := &livenessDelegateSpawner{
		child:  cognition.NewProjector(shape, cognition.NewEvidenceState(), cognition.RepositoryFacts{Go: true}),
		spawns: &atomic.Int64{},
	}
	taskTool := tools.NewTaskTool(spawner, 0, 1, func(_ tools.TaskMode, task string) []ai.SystemPromptBlock {
		return []ai.SystemPromptBlock{{Text: "You are a subagent. Assignment: " + task}}
	})
	parentProjector := cognition.NewProjector(shape, cognition.NewEvidenceState(), cognition.RepositoryFacts{Go: true})
	parentConfig := agent.Config{
		Model:     ai.Model{ID: "m", Provider: "p"},
		Stream:    stream,
		Tools:     []agent.Tool{livenessBashTool{calls: &childCalls}, evidenceReadTool{}, taskTool},
		MaxTurns:  20,
		Authorize: allowRead{},
		Project:   parentProjector.Project,
	}
	spawner.parent = parentConfig
	parent, err := agent.New(parentConfig)
	if err != nil {
		t.Fatalf("parent agent.New: %v", err)
	}
	var lastReport agent.ProjectionReport
	parent.SetProjectionReportHook(func(report agent.ProjectionReport) { lastReport = report })
	_, runErr := parent.Run(context.Background(), []agent.Message{agent.UserMessage{Text: "Write README.md."}})
	if !errors.Is(runErr, agent.ErrTaskBlocked) {
		t.Fatalf("parent error = %v, want ErrTaskBlocked", runErr)
	}
	spawns := spawner.spawns.Load()
	if spawns < 1 || spawns > 3 {
		t.Fatalf("parent delegated %d times, want the child loop contained and re-delegation bounded", spawns)
	}
	if spawner.childErr == nil {
		t.Fatal("child loop error was not returned to the parent")
	}
	if spawner.childReport.TrajectoryLiveness == nil ||
		spawner.childReport.TrajectoryLiveness.Status != agent.TrajectoryConfirmedLoop {
		t.Fatalf("child loop was not contained: %+v", spawner.childReport.TrajectoryLiveness)
	}
	if childCalls.Load() > spawns*3 {
		t.Fatalf("child executed %d failing commands across %d spawns, want bounded loop", childCalls.Load(), spawns)
	}
	if childRequests.Load() > spawns*4 {
		t.Fatalf("child made %d model requests across %d spawns, want bounded loop", childRequests.Load(), spawns)
	}
	if lastReport.TrajectoryLiveness == nil ||
		lastReport.TrajectoryLiveness.Status != agent.TrajectoryConfirmedLoop {
		t.Fatalf("parent was not contained: %+v", lastReport.TrajectoryLiveness)
	}
	if lastReport.Conclusion == nil || lastReport.Conclusion.Reason != agent.ConclusionModelLoop {
		t.Fatalf("parent conclusion = %+v, want model_loop", lastReport.Conclusion)
	}
}
