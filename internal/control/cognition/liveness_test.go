package cognition

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/external/knowledge"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

func livenessTools() []agent.Tool {
	return []agent.Tool{
		testTool{name: "read", tier: agent.TierRead, classes: []agent.ActionClass{agent.ActionObserve}},
		testTool{name: "ls", tier: agent.TierRead, classes: []agent.ActionClass{agent.ActionObserve}},
		testTool{name: "grep", tier: agent.TierRead, classes: []agent.ActionClass{agent.ActionObserve}},
		testTool{name: "bash", tier: agent.TierExec, classes: []agent.ActionClass{agent.ActionExecute, agent.ActionMutate}},
		testTool{name: "edit", tier: agent.TierWrite, classes: []agent.ActionClass{agent.ActionMutate}},
		testTool{name: "write", tier: agent.TierWrite, classes: []agent.ActionClass{agent.ActionMutate}},
		testTool{name: "verify", tier: agent.TierExec, classes: []agent.ActionClass{agent.ActionExecute}},
		testTool{name: "check", tier: agent.TierExec, classes: []agent.ActionClass{agent.ActionExecute}},
		testTool{name: "browser_live", tier: agent.TierExec, classes: []agent.ActionClass{agent.ActionExecute}},
		testTool{name: "task", tier: agent.TierRead, classes: []agent.ActionClass{agent.ActionDelegate}},
	}
}

type livenessHarness struct {
	t         *testing.T
	shape     TaskShape
	projector *Projector
	tools     []agent.Tool
	turns     []agent.Turn
}

func newLivenessHarness(t *testing.T) *livenessHarness {
	t.Helper()
	shape := BuildShape(readContract("Write README.md."), ShapeParams{Authority: "build", Facts: RepositoryFacts{Go: true}})
	h := &livenessHarness{
		t:         t,
		shape:     shape,
		projector: NewProjector(shape, NewEvidenceState(), RepositoryFacts{Go: true}),
		tools:     livenessTools(),
	}
	h.project() // seed the trajectory baseline
	return h
}

func (h *livenessHarness) project() agent.ProjectionResult {
	h.t.Helper()
	return h.projector.Project(agent.ProjectionRequest{
		Messages: []agent.Message{agent.UserMessage{Text: h.shape.Objective}},
		Turns:    h.turns,
		Tools:    h.tools,
		System:   []ai.SystemPromptBlock{{Text: "base"}},
	})
}

func (h *livenessHarness) add(turn agent.Turn) agent.ProjectionResult {
	h.t.Helper()
	h.turns = append(h.turns, turn)
	return h.project()
}

func livenessFailureTurn(id, tool string, args map[string]any, class string, text string) agent.Turn {
	return agent.Turn{Results: []agent.ToolOutcome{{
		CallID:   id,
		ToolName: tool,
		Args:     args,
		Result: agent.Result{
			Text:         text,
			IsError:      true,
			Executes:     true,
			Finished:     true,
			FailureClass: class,
			Details:      map[string]any{"command": argString(args, "command"), "exitCode": 1},
		},
	}}}
}

func failedCommandTurn(id, command string) agent.Turn {
	return livenessFailureTurn(id, "bash", map[string]any{"command": command},
		agent.ToolFailureCommand, "command failed: address already in use")
}

func failedVerifyTurn(id, command string) agent.Turn {
	return livenessFailureTurn(id, "verify", map[string]any{"command": command},
		agent.ToolFailureVerification, "verification FAILED")
}

func successfulCommandTurn(id, command string) agent.Turn {
	return agent.Turn{Results: []agent.ToolOutcome{{
		CallID:   id,
		ToolName: "bash",
		Args:     map[string]any{"command": command},
		Result: agent.Result{
			Text:     "ok",
			Executes: true,
			Finished: true,
			Details:  map[string]any{"command": command, "exitCode": 0},
		},
	}}}
}

func editDiffTurn(id, path, diff string) agent.Turn {
	return agent.Turn{Results: []agent.ToolOutcome{{
		CallID:   id,
		ToolName: "edit",
		Args:     map[string]any{"path": path},
		Result: agent.Result{
			Text:          "edited " + path,
			Mutates:       true,
			AffectedPaths: []string{path},
			Details:       map[string]any{"path": path, "diff": diff},
		},
	}}}
}

func verifyPassTurn(id, command string) agent.Turn {
	return agent.Turn{Results: []agent.ToolOutcome{{
		CallID:   id,
		ToolName: "verify",
		Args:     map[string]any{"command": command},
		Result: agent.Result{
			Text:     "verification PASS",
			Executes: true,
			Finished: true,
			Verifies: true,
			Details:  map[string]any{"command": command, "exitCode": 0},
			Verification: &agent.VerificationEvidence{
				Command: command,
				Check:   contract.CheckAny,
				Class:   agent.VerificationTest,
			},
		},
	}}}
}

func browserAssertTurn(id, selector string, fail bool) agent.Turn {
	result := agent.Result{
		Text:     "browser assert PASS on " + selector,
		Verifies: true,
		Details:  map[string]any{"operation": "assert", "selector": selector, "kind": "text"},
		Verification: &agent.VerificationEvidence{
			Check:  contract.CheckAny,
			Class:  agent.VerificationBehavioral,
			Target: agent.TargetIdentity{Kind: "browser", Primary: selector, Modality: "page"},
		},
	}
	if fail {
		result.Text = "browser assert FAIL on " + selector
		result.IsError = true
		result.Verifies = false
		result.FailureClass = agent.ToolFailureVerification
		result.Verification = nil
		result.Diagnosis = &agent.VerificationEvidence{
			Check:  contract.CheckAny,
			Class:  agent.VerificationBehavioral,
			Target: agent.TargetIdentity{Kind: "browser", Primary: selector, Modality: "page"},
		}
	}
	return agent.Turn{Results: []agent.ToolOutcome{{
		CallID:   id,
		ToolName: "browser_live",
		Args:     map[string]any{"operation": "assert", "selector": selector, "kind": "text"},
		Result:   result,
	}}}
}

func taskFailureTurn(id, prompt string) agent.Turn {
	return livenessFailureTurn(id, "task", map[string]any{"prompt": prompt}, "", "subagent failed: progress_stalled")
}

func requireLiveness(t *testing.T, projected agent.ProjectionResult) *agent.TrajectoryLiveness {
	t.Helper()
	if projected.Report.TrajectoryLiveness == nil {
		t.Fatalf("projection report has no trajectory liveness: %+v", projected.Report)
	}
	return projected.Report.TrajectoryLiveness
}

// Test 1: failure → different command → success is recovery, not a loop.
func TestLivenessPreservesFailureThenDifferentCommandSuccess(t *testing.T) {
	h := newLivenessHarness(t)
	p := h.add(failedCommandTurn("c1", "curl http://localhost:8888/health"))
	if p.Report.Terminal {
		t.Fatalf("first failure stopped immediately: %s", p.Report.StopReason)
	}
	p = h.add(successfulCommandTurn("c2", "curl http://localhost:8889/health"))
	if p.Report.Terminal {
		t.Fatalf("legitimate recovery stopped: %s", p.Report.StopReason)
	}
	liveness := requireLiveness(t, p)
	if liveness.Status != agent.TrajectoryNormal || !liveness.MeaningfulProgress {
		t.Fatalf("liveness = %+v, want NORMAL with meaningful progress", liveness)
	}
}

// Test 2: changing the diagnosis and strategy is adaptation, not a loop.
func TestLivenessPreservesDiagnosisChangeFollowedByDifferentStrategy(t *testing.T) {
	h := newLivenessHarness(t)
	if p := h.add(failedCommandTurn("c1", "go test ./alpha")); p.Report.Terminal {
		t.Fatalf("first failure stopped: %s", p.Report.StopReason)
	}
	if p := h.add(failedVerifyTurn("c2", "verify --target checkout")); p.Report.Terminal {
		t.Fatalf("a different diagnosis/strategy stopped: %s", p.Report.StopReason)
	}
	p := h.add(editDiffTurn("c3", "README.md", "@@ -1 +1 @@\n-old\n+new"))
	if p.Report.Terminal {
		t.Fatalf("recovery after diagnosis change stopped: %s", p.Report.StopReason)
	}
	if liveness := requireLiveness(t, p); liveness.Status != agent.TrajectoryNormal || !liveness.MeaningfulProgress {
		t.Fatalf("liveness = %+v, want NORMAL progress", liveness)
	}
}

// Test 3: verification failure → source modification → verification rerun/pass
// is the canonical recovery loop that must stay allowed.
func TestLivenessPreservesVerificationFailureThenCorrectionThenPass(t *testing.T) {
	h := newLivenessHarness(t)
	h.add(editDiffTurn("e1", "README.md", "@@ -1 +1 @@\n-old\n+v1"))
	p := h.add(failedVerifyTurn("v1", "go test ./..."))
	if p.Report.Terminal {
		t.Fatalf("first verification failure stopped: %s", p.Report.StopReason)
	}
	p = h.add(editDiffTurn("e2", "README.md", "@@ -1 +1 @@\n+v1\n+v2"))
	if p.Report.Terminal {
		t.Fatalf("corrective source modification stopped: %s", p.Report.StopReason)
	}
	p = h.add(verifyPassTurn("v2", "go test ./..."))
	if p.Report.Terminal {
		t.Fatalf("passing verification rerun stopped: %s", p.Report.StopReason)
	}
	if liveness := requireLiveness(t, p); liveness.Status != agent.TrajectoryNormal || !liveness.MeaningfulProgress {
		t.Fatalf("liveness = %+v, want NORMAL verified progress", liveness)
	}
}

// Test 4: browser assertion failure → UI correction → passing assertion is
// ordinary recovery, not a browser-specific loop.
func TestLivenessPreservesBrowserFailureThenCorrectionThenPass(t *testing.T) {
	h := newLivenessHarness(t)
	p := h.add(browserAssertTurn("b1", "#menu-toggle", true))
	if p.Report.Terminal {
		t.Fatalf("first browser assertion failure stopped: %s", p.Report.StopReason)
	}
	p = h.add(editDiffTurn("e1", "script.js", "@@ -1 +1 @@\n-old\n+fixed"))
	if p.Report.Terminal {
		t.Fatalf("UI correction stopped: %s", p.Report.StopReason)
	}
	p = h.add(browserAssertTurn("b2", "#menu-toggle", false))
	if p.Report.Terminal {
		t.Fatalf("passing browser assertion stopped: %s", p.Report.StopReason)
	}
	if liveness := requireLiveness(t, p); liveness.Status != agent.TrajectoryNormal {
		t.Fatalf("liveness = %+v, want NORMAL after browser recovery", liveness)
	}
}

// Test 5: multiple failures followed by genuinely new evidence and correct
// recovery must not be classified as a loop.
func TestLivenessPreservesMultipleFailuresThenNewEvidenceThenRecovery(t *testing.T) {
	h := newLivenessHarness(t)
	h.add(livenessFailureTurn("c1", "bash", map[string]any{"command": "go test ./alpha"},
		agent.ToolFailureCommand, "FAIL alpha"))
	h.add(livenessFailureTurn("c2", "bash", map[string]any{"command": "npm run build"},
		agent.ToolFailureCommand, "build failed"))
	p := h.add(readTurn("r1", "README.md", "1\t# Project\n2\tnew evidence"))
	if p.Report.Terminal {
		t.Fatalf("new evidence stopped the run: %s", p.Report.StopReason)
	}
	if l := requireLiveness(t, p); l.Status != agent.TrajectoryNormal || !l.MeaningfulProgress {
		t.Fatalf("liveness after new evidence = %+v, want NORMAL progress", l)
	}
	p = h.add(successfulCommandTurn("c3", "go test ./alpha"))
	if p.Report.Terminal {
		t.Fatalf("successful recovery stopped: %s", p.Report.StopReason)
	}
	if l := requireLiveness(t, p); l.Status != agent.TrajectoryNormal {
		t.Fatalf("liveness after recovery = %+v, want NORMAL", l)
	}
}

// Test 6: exact repeated action/failure is contained after bounded attempts.
func TestLivenessContainsExactRepeatedAction(t *testing.T) {
	h := newLivenessHarness(t)
	var p agent.ProjectionResult
	for i := 0; i < 2; i++ {
		p = h.add(failedCommandTurn("c"+itoa(i), "python3 -m http.server 8888"))
		if p.Report.Terminal {
			t.Fatalf("attempt %d stopped before the confirmed-loop bound: %s", i+1, p.Report.StopReason)
		}
	}
	p = h.add(failedCommandTurn("c2", "python3 -m http.server 8888"))
	if !p.Report.Terminal {
		t.Fatalf("exact repeated failure never stopped: %+v", p.Report)
	}
	l := requireLiveness(t, p)
	if l.Status != agent.TrajectoryConfirmedLoop || l.StopReason != agent.LivenessStopModelLoop {
		t.Fatalf("liveness = %+v, want CONFIRMED_LOOP / MODEL_LOOP", l)
	}
	if !l.RepeatedStrategy || !l.RepeatedFailure || l.MeaningfulProgress {
		t.Fatalf("liveness flags = %+v, want repeated strategy+failure and no progress", l)
	}
	if l.Strategy == "" || l.FailureClass != agent.ToolFailureCommand {
		t.Fatalf("liveness did not explain what repeated: %+v", l)
	}
	if l.Attempts < MaxRepeatedStrategyFailures {
		t.Fatalf("attempts = %d, want at least %d", l.Attempts, MaxRepeatedStrategyFailures)
	}
	if p.Report.Conclusion == nil || p.Report.Conclusion.Reason != agent.ConclusionModelLoop {
		t.Fatalf("conclusion = %+v, want model_loop", p.Report.Conclusion)
	}
	if len(p.Tools) != 0 {
		t.Fatalf("confirmed loop still offered %d tool(s)", len(p.Tools))
	}
	if audit := RenderAudit(p.Report); !strings.Contains(audit, "trajectory_liveness") ||
		!strings.Contains(audit, "stop_reason=MODEL_LOOP") ||
		!strings.Contains(audit, "repeated_strategy=true") {
		t.Fatalf("audit does not explain the loop:\n%s", audit)
	}
}

// Test 7: superficial variation (different ports, different server commands)
// is one semantic strategy and is contained without model/provider identity.
func TestLivenessContainsSuperficialStrategyVariation(t *testing.T) {
	commands := []string{
		"python3 -m http.server 8888",
		"npx serve --port 8889",
		"npm run dev -- --port 9090",
		"node server.js 3000",
	}
	for _, command := range commands {
		if got := strategyOf(failedCommandTurn("x", command).Results[0]); got.key != strategyOf(failedCommandTurn("y", commands[0]).Results[0]).key {
			t.Fatalf("server command %q produced a different strategy than the canonical serve strategy: %+v", command, got)
		}
	}
	h := newLivenessHarness(t)
	var p agent.ProjectionResult
	for i, command := range commands {
		p = h.add(failedCommandTurn("c"+itoa(i), command))
		if p.Report.Terminal {
			if i < 2 {
				t.Fatalf("stopped after only %d failures: %s", i+1, p.Report.StopReason)
			}
			break
		}
	}
	if !p.Report.Terminal {
		t.Fatalf("superficial retries never stopped: %+v", p.Report)
	}
	l := requireLiveness(t, p)
	if l.Status != agent.TrajectoryConfirmedLoop || l.StopReason != agent.LivenessStopModelLoop {
		t.Fatalf("liveness = %+v, want MODEL_LOOP", l)
	}
	if !l.RepeatedStrategy || !l.RepeatedFailure {
		t.Fatalf("liveness did not recognize the shared semantic strategy: %+v", l)
	}
	if p.Report.Conclusion == nil || p.Report.Conclusion.Reason != agent.ConclusionModelLoop {
		t.Fatalf("conclusion = %+v, want model_loop", p.Report.Conclusion)
	}
}

// Test 8: semantic oscillation A/B/A/B with no meaningful progress stops.
func TestLivenessContainsSemanticOscillation(t *testing.T) {
	h := newLivenessHarness(t)
	a := "go test ./alpha"
	b := "go test ./beta"
	if strategyOf(failedCommandTurn("a", a).Results[0]).key == strategyOf(failedCommandTurn("b", b).Results[0]).key {
		t.Fatal("fixture strategies collapsed; oscillation would not be observable")
	}
	sequence := []string{a, b, a, b, a}
	var p agent.ProjectionResult
	terminalAt := 0
	for i, command := range sequence {
		p = h.add(failedCommandTurn("c"+itoa(i), command))
		if p.Report.Terminal {
			terminalAt = i + 1
			break
		}
	}
	if !p.Report.Terminal {
		t.Fatalf("oscillation never stopped: %+v", p.Report)
	}
	if terminalAt < 3 {
		t.Fatalf("oscillation stopped before a pattern was observable (turn %d)", terminalAt)
	}
	l := requireLiveness(t, p)
	if l.Status != agent.TrajectoryConfirmedLoop || l.StopReason != agent.LivenessStopModelLoop || !l.Oscillating {
		t.Fatalf("liveness = %+v, want confirmed oscillating loop", l)
	}
	if p.Report.Conclusion == nil || p.Report.Conclusion.Reason != agent.ConclusionModelLoop {
		t.Fatalf("conclusion = %+v, want model_loop", p.Report.Conclusion)
	}
}

// Test 9: implement → verify fail → identical implementation attempt → verify
// fail → identical → verify fail is contained and is not mislabeled as a
// capability outage.
func TestLivenessContainsRepeatedVerificationFailure(t *testing.T) {
	h := newLivenessHarness(t)
	var p agent.ProjectionResult
	for round := 0; round < 3; round++ {
		p = h.add(editDiffTurn("edit-"+itoa(round), "README.md", "@@ -1 +1 @@\n-old\n+v1"))
		if p.Report.Terminal {
			break
		}
		p = h.add(failedVerifyTurn("verify-"+itoa(round), "go test ./..."))
		if p.Report.Terminal {
			break
		}
	}
	if !p.Report.Terminal {
		t.Fatalf("repeated verification failure never stopped: %+v", p.Report)
	}
	l := requireLiveness(t, p)
	if l.Status != agent.TrajectoryConfirmedLoop || l.StopReason != agent.LivenessStopModelLoop {
		t.Fatalf("liveness = %+v, want confirmed loop", l)
	}
	if l.FailureClass != agent.ToolFailureVerification {
		t.Fatalf("failure class = %q, want %q", l.FailureClass, agent.ToolFailureVerification)
	}
	if p.Report.Conclusion == nil || p.Report.Conclusion.Reason != agent.ConclusionModelLoop {
		t.Fatalf("conclusion = %+v, want model_loop (not capability_unavailable)", p.Report.Conclusion)
	}
	failures := h.projector.Evidence.FailureState()
	for _, record := range failures.Records {
		if string(record.Class) == agent.ToolFailureVerification && record.Blocks() {
			t.Fatalf("verification failure blocked as a capability outage: %+v", record)
		}
	}
}

// Test 10: parent repeated delegation failures are contained and the child
// failure remains the named blocker, not silently re-delegated forever.
func TestLivenessContainsRepeatedDelegationFailure(t *testing.T) {
	h := newLivenessHarness(t)
	var p agent.ProjectionResult
	for i := 0; i < 3; i++ {
		p = h.add(taskFailureTurn("task-"+itoa(i), "fix the parser"))
		if i < 2 && p.Report.Terminal {
			t.Fatalf("delegation stopped before confirmation at attempt %d: %s", i+1, p.Report.StopReason)
		}
	}
	if !p.Report.Terminal {
		t.Fatalf("repeated delegation failure never stopped: %+v", p.Report)
	}
	l := requireLiveness(t, p)
	if l.Status != agent.TrajectoryConfirmedLoop || l.StopReason != agent.LivenessStopModelLoop {
		t.Fatalf("liveness = %+v, want confirmed delegation loop", l)
	}
	if p.Report.Conclusion == nil || p.Report.Conclusion.Reason != agent.ConclusionModelLoop {
		t.Fatalf("conclusion = %+v, want model_loop", p.Report.Conclusion)
	}
	if !strings.Contains(strings.ToLower(p.Report.Conclusion.Summary), "progress_stalled") &&
		!strings.Contains(strings.ToLower(p.Report.Conclusion.Summary), "blocked") {
		t.Fatalf("conclusion did not preserve the child failure context: %q", p.Report.Conclusion.Summary)
	}
}

// Repeated browser assertions with no page change are the same generic loop;
// there is no browser-specific detector.
func TestLivenessContainsRepeatedBrowserAssertionFailure(t *testing.T) {
	h := newLivenessHarness(t)
	var p agent.ProjectionResult
	for i := 0; i < 3; i++ {
		p = h.add(browserAssertTurn("b-"+itoa(i), "#menu-toggle", true))
	}
	if !p.Report.Terminal {
		t.Fatalf("repeated browser assertion failure never stopped: %+v", p.Report)
	}
	l := requireLiveness(t, p)
	if l.Status != agent.TrajectoryConfirmedLoop || l.StopReason != agent.LivenessStopModelLoop {
		t.Fatalf("liveness = %+v, want confirmed browser loop", l)
	}
}

// Repeated provider/capability outage failures must remain capability
// failures, never model-loop verdicts.
func TestLivenessDoesNotMislabelCapabilityOutageAsModelLoop(t *testing.T) {
	shape := githubShape()
	state := NewEvidenceState()
	projector := NewProjector(shape, state, RepositoryFacts{Go: true})
	tools := livenessTools()
	project := func(turns []agent.Turn) agent.ProjectionResult {
		return projector.Project(agent.ProjectionRequest{
			Messages: []agent.Message{agent.UserMessage{Text: shape.Objective}},
			Turns:    turns,
			Tools:    tools,
			System:   []ai.SystemPromptBlock{{Text: "base"}},
		})
	}
	turns := []agent.Turn{
		{Results: []agent.ToolOutcome{failureOutcome("c1", "mcp_read",
			map[string]any{"capability": "gry:search"}, knowledge.FailureUnavailable, true)}},
	}
	project(turns)
	turns = append(turns, agent.Turn{Results: []agent.ToolOutcome{failureOutcome("c2", "mcp_read",
		map[string]any{"capability": "gry:search"}, knowledge.FailureUnavailable, true)}})
	p := project(turns)
	if p.Report.TrajectoryLiveness != nil && p.Report.TrajectoryLiveness.StopReason == agent.LivenessStopModelLoop {
		t.Fatalf("provider outage was classified as model loop: %+v", p.Report.TrajectoryLiveness)
	}
	if p.Report.Conclusion != nil && p.Report.Conclusion.Reason == agent.ConclusionModelLoop {
		t.Fatalf("provider outage conclusion was model_loop: %+v", p.Report.Conclusion)
	}
}

// A user-permission refusal loop keeps its failed-action classification and is
// not turned into a model-loop verdict by the liveness layer.
func TestLivenessDoesNotOverrideFailedActionRefusalClassification(t *testing.T) {
	h := newLivenessHarness(t)
	h.add(editDiffTurn("seed", "README.md", "@@ -1 +1 @@\n-old\n+new"))
	failed := func(id string) agent.Turn {
		return failedEditTurn(id, "approval rejected (approval_rejected): the operation was not approved")
	}
	var p agent.ProjectionResult
	for i := 0; i < MaxFailedActionTurns; i++ {
		p = h.add(failed("denied-" + itoa(i)))
	}
	if !p.Report.Terminal {
		t.Fatalf("failed-action refusal loop never stopped: %+v", p.Report)
	}
	if p.Report.Conclusion == nil || p.Report.Conclusion.Reason != agent.ConclusionChangeNotApplied {
		t.Fatalf("conclusion = %+v, want change_not_applied", p.Report.Conclusion)
	}
}

// Long productive work with new evidence per turn remains NORMAL.
func TestLivenessKeepsNormalLongProductiveTask(t *testing.T) {
	h := newLivenessHarness(t)
	var p agent.ProjectionResult
	for i := 0; i < 12; i++ {
		p = h.add(readTurn("read-"+itoa(i), "pkg/file"+itoa(i)+".go",
			"package pkg\n\nfunc F"+itoa(i)+"() {}"))
		if p.Report.Terminal {
			t.Fatalf("productive turn %d stopped: %s", i+1, p.Report.StopReason)
		}
		l := requireLiveness(t, p)
		if l.Status != agent.TrajectoryNormal {
			t.Fatalf("turn %d classified as %s: %+v", i+1, l.Status, l)
		}
	}
}

// The fisher loop shape: a stateful UI change waits for an interaction
// assertion while the model repeatedly runs unrelated passing checks and a
// failing browser open. The wait must close at the verification boundary,
// not keep resetting progress on each passing check.
func TestStatefulUIInteractionWaitClosesAtVerificationWindow(t *testing.T) {
	h := newLivenessHarness(t)
	// This fixture exercises the original three-attempt loop shape; the
	// default window is covered by TestVerificationBoundaryCapTerminatesAtConfiguredBudget.
	h.projector.Options.VerificationTurns = 3
	p := h.add(editDiffTurn("edit-ui", "README.md",
		"@@ -0,0 +1 @@\n+document.querySelector('#cast').addEventListener('click', () => { state.reeling = true; });"))
	if p.Report.Terminal {
		t.Fatalf("stateful UI edit closed the task: %s", p.Report.StopReason)
	}
	args := map[string]any{"operation": "open", "url": "http://127.0.0.1:8765/index.html"}
	p = h.add(verifyPassTurn("verify-1", "go test ./..."))
	if p.Report.Terminal {
		t.Fatalf("first passing check closed before the window: %s", p.Report.StopReason)
	}
	p = h.add(agent.Turn{Results: []agent.ToolOutcome{stateDependentBrowserOutcome("open-1", args)}})
	if p.Report.Terminal {
		t.Fatalf("transient browser failure closed before the window: %s", p.Report.StopReason)
	}
	p = h.add(verifyPassTurn("verify-2", "go test ./..."))
	if !p.Report.Terminal {
		t.Fatalf("passing unrelated checks kept the interaction wait open: %+v", p.Report)
	}
	if p.Report.Conclusion == nil || p.Report.Conclusion.Reason != agent.ConclusionVerificationNotEstablished {
		t.Fatalf("conclusion = %+v, want verification_not_established", p.Report.Conclusion)
	}
	if p.Report.TerminalOwner != "verification_window" {
		t.Fatalf("terminal owner = %q, want verification_window", p.Report.TerminalOwner)
	}
	if l := p.Report.TrajectoryLiveness; l != nil && l.StopReason == agent.LivenessStopModelLoop {
		t.Fatalf("the bounded wait was mislabelled model_loop: %+v", l)
	}
}

// Once the state-dependent re-arm budget is spent, repeating the identical
// refused call is no longer transient correction feedback; it is a genuine
// model loop, with the underlying transport class preserved.
func TestRepeatedRefusedStateDependentCallConfirmsModelLoop(t *testing.T) {
	h := newLivenessHarness(t)
	h.projector.Options.VerificationTurns = 20
	p := h.add(editDiffTurn("edit-ui", "README.md",
		"@@ -0,0 +1 @@\n+document.querySelector('#cast').addEventListener('click', () => { state.reeling = true; });"))
	if p.Report.Terminal {
		t.Fatalf("stateful UI edit closed the task: %s", p.Report.StopReason)
	}
	args := map[string]any{"operation": "open", "url": "http://127.0.0.1:8765/index.html"}
	p = h.add(agent.Turn{Results: []agent.ToolOutcome{stateDependentBrowserOutcome("open-0", args)}})
	for i := 1; i <= MaxRepeatedStrategyFailures; i++ {
		p = h.add(agent.Turn{Results: []agent.ToolOutcome{
			refusedOutcome("refused-"+itoa(i), "browser_live", args, "transient retry budget is spent"),
		}})
		if p.Report.Terminal {
			break
		}
	}
	if !p.Report.Terminal {
		t.Fatalf("repeated refused state-dependent call never closed: %+v", p.Report)
	}
	liveness := requireLiveness(t, p)
	if liveness.Status != agent.TrajectoryConfirmedLoop ||
		liveness.StopReason != agent.LivenessStopModelLoop {
		t.Fatalf("liveness = %+v, want CONFIRMED_LOOP / MODEL_LOOP", liveness)
	}
	if liveness.FailureClass != string(knowledge.FailureTransport) {
		t.Fatalf("failure class = %q, want %q (never invalid_target)", liveness.FailureClass, knowledge.FailureTransport)
	}
	if p.Report.TerminalOwner != "trajectory_liveness" {
		t.Fatalf("terminal owner = %q, want trajectory_liveness", p.Report.TerminalOwner)
	}
	if p.Report.FailureClass != string(knowledge.FailureTransport) {
		t.Fatalf("report failure class = %q, want %q", p.Report.FailureClass, knowledge.FailureTransport)
	}
	if p.Report.Conclusion == nil || p.Report.Conclusion.Reason != agent.ConclusionModelLoop {
		t.Fatalf("conclusion = %+v, want model_loop", p.Report.Conclusion)
	}
}

// The fisher incident shape: a static page was built, the browser endpoint was
// not ready yet, and a malformed verify plan was rejected. Neither event may be
// relabelled invalid_target/model_loop; the run must close at the verification
// gap and remain resumable.
func TestTransientBrowserAndSchemaRejectionsExitAtVerificationGap(t *testing.T) {
	shape := BuildShape(contract.IntentContract{
		Kind:      contract.ObjectiveMutation,
		Objective: "Build a static portfolio website with index.html.",
		Targets: []contract.Target{{
			Kind: contract.TargetPath, Value: "index.html",
		}},
		Verification: []contract.VerificationRequirement{{Kind: contract.VerifyAny}},
	}, ShapeParams{Authority: "build", Facts: RepositoryFacts{JavaScript: true}})
	facts := RepositoryFacts{JavaScript: true}
	h := &livenessHarness{
		t:         t,
		shape:     shape,
		projector: NewProjector(shape, NewEvidenceState(), facts),
		tools:     livenessTools(),
	}
	h.projector.Options.VerificationTurns = 3
	h.project()
	h.add(editDiffTurn("write-index", "index.html", "@@ -0,0 +1 @@\n+<!doctype html>"))
	verifyArgs := map[string]any{"checks": []any{map[string]any{
		"kind": "browser", "url": "http://127.0.0.1:8765/index.html",
	}}}
	var p agent.ProjectionResult
	for i := range 8 {
		p = h.add(agent.Turn{Results: []agent.ToolOutcome{
			stateDependentBrowserOutcome("browser-"+itoa(i),
				map[string]any{"operation": "open", "url": "http://127.0.0.1:8765/index.html"}),
			requestRejection("verify-"+itoa(i), "verify", verifyArgs, agent.ToolFailureInvalidArgument),
		}})
		if p.Report.Terminal {
			break
		}
	}
	if !p.Report.Terminal {
		t.Fatalf("the verification gap never closed: %+v", p.Report)
	}
	if p.Report.TerminalOwner != "verification_window" {
		t.Fatalf("terminal owner = %q, want verification_window", p.Report.TerminalOwner)
	}
	if p.Report.Conclusion == nil ||
		p.Report.Conclusion.Reason != agent.ConclusionVerificationNotEstablished {
		t.Fatalf("conclusion = %+v, want verification_not_established", p.Report.Conclusion)
	}
	if p.Report.Conclusion.Resolution() != agent.ResolutionPartialWithGaps {
		t.Fatalf("resolution = %s, want PARTIAL_WITH_GAPS", p.Report.Conclusion.Resolution())
	}
	liveness := requireLiveness(t, p)
	if liveness.StopReason == agent.LivenessStopModelLoop {
		t.Fatalf("transient browser/schema rejection was mislabelled model_loop: %+v", liveness)
	}
	if liveness.FailureClass == agent.ToolFailureInvalidTarget ||
		liveness.FailureClass == agent.ToolFailureInvalidArgument {
		t.Fatalf("liveness misattributed a correction/environment event: %+v", liveness)
	}
}

// A genuine repeated malformed invocation still confirms a loop. The first
// schema rejection is correction feedback; repeating the same rejected bytes
// after refusal is the anti-spin evidence.
func TestRepeatedRefusedInvalidArgumentStillConfirmsModelLoop(t *testing.T) {
	h := newLivenessHarness(t)
	args := map[string]any{"checks": []any{map[string]any{"url": "http://127.0.0.1:8765/"}}}
	h.add(agent.Turn{Results: []agent.ToolOutcome{
		requestRejection("bad-0", "verify", args, agent.ToolFailureInvalidArgument),
	}})
	var p agent.ProjectionResult
	for i := 1; i <= 6; i++ {
		p = h.add(agent.Turn{Results: []agent.ToolOutcome{
			refusedOutcome("bad-"+itoa(i), "verify", args, "already rejected"),
		}})
		if p.Report.Terminal {
			break
		}
	}
	if !p.Report.Terminal {
		t.Fatalf("repeated refused invalid invocation never closed: %+v", p.Report)
	}
	liveness := requireLiveness(t, p)
	if liveness.StopReason != agent.LivenessStopModelLoop {
		t.Fatalf("liveness = %+v, want MODEL_LOOP for repeated refused invalid arguments", liveness)
	}
	if p.Report.Conclusion == nil || p.Report.Conclusion.Reason != agent.ConclusionModelLoop {
		t.Fatalf("conclusion = %+v, want model_loop", p.Report.Conclusion)
	}
}

// Graduated feedback reaches the runtime block while SUSPICIOUS, before the
// confirmed stop.
func TestLivenessSuspiciousFeedbackPrecedesStop(t *testing.T) {
	h := newLivenessHarness(t)
	h.add(failedCommandTurn("c1", "python3 -m http.server 8888"))
	p := h.add(failedCommandTurn("c2", "python3 -m http.server 8889"))
	if p.Report.Terminal {
		t.Fatalf("second attempt stopped before graduated intervention: %+v", p.Report)
	}
	l := requireLiveness(t, p)
	if l.Status != agent.TrajectorySuspicious {
		t.Fatalf("status = %s, want SUSPICIOUS", l.Status)
	}
	if len(p.Runtime) == 0 {
		t.Fatal("suspicious trajectory carried no runtime feedback")
	}
	runtime := strings.Join(p.Runtime, "\n")
	if !strings.Contains(runtime, "change strategy") && !strings.Contains(runtime, "without meaningful progress") {
		t.Fatalf("runtime feedback does not explain the liveness suspicion:\n%s", runtime)
	}
}
