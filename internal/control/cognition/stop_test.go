package cognition

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// readTurn builds one completed turn that read a file with the given contents.
func readTurn(callID, path, body string) agent.Turn {
	return agent.Turn{Results: []agent.ToolOutcome{{
		CallID:   callID,
		ToolName: "read",
		Args:     map[string]any{"path": path},
		Result: agent.Result{Text: body, Details: map[string]any{
			"path": path, "totalLines": 3, "offset": 1, "limit": 2000,
		}},
	}}}
}

func informationalProjection(t *testing.T, shape TaskShape, turns []agent.Turn) agent.ProjectionResult {
	t.Helper()
	// The production runtime always builds a mutation and a command
	// capability; these fixtures describe objectives that need them, so a
	// read-only surface would be reported as a capability block instead of
	// exercising the projection rule under test.
	tools := []agent.Tool{
		testTool{name: "read", tier: agent.TierRead},
		testTool{name: "ls", tier: agent.TierRead},
		testTool{name: "write", tier: agent.TierWrite},
		testTool{name: "bash", tier: agent.TierExec},
	}
	projector := NewProjector(shape, NewEvidenceState(), RepositoryFacts{Go: true})
	return projector.Project(agent.ProjectionRequest{
		Messages: []agent.Message{agent.UserMessage{Text: shape.Objective}},
		Turns:    turns,
		Tools:    tools,
		System:   []ai.SystemPromptBlock{{Text: "base"}},
	})
}

// A repeated observation with required evidence still missing is a stalled
// path, not a finished investigation. The runtime must keep the surface open
// and escalate with the exact gap; closing it would force an answer that the
// completion boundary has to reject.
func TestProjectorEscalatesWhenATurnAddsNoEvidenceButRequirementsRemain(t *testing.T) {
	shape := BuildShape(contract.IntentContract{
		Kind:      contract.ObjectiveInformational,
		Objective: "check this project and analyze what this project is about?",
	}, ShapeParams{Authority: "ask"})

	first := readTurn("c1", ".github/workflows/telemetry.yml", "1\ton: schedule")
	projected := informationalProjection(t, shape, []agent.Turn{first})
	if len(projected.Tools) == 0 {
		t.Fatal("the first observation was stopped before it produced evidence")
	}

	// The identical observation again, with a new call identity.
	duplicate := readTurn("c2", ".github/workflows/telemetry.yml", "1\ton: schedule")
	projected = informationalProjection(t, shape, []agent.Turn{first, duplicate})
	if len(projected.Tools) == 0 {
		t.Fatalf("a stalled turn closed the surface while evidence was missing: %+v", projected.Report.Excluded)
	}
	if projected.Report.AnswerEligible {
		t.Fatal("a stalled, insufficient turn was declared answer-eligible")
	}
	if projected.Report.Sufficiency != string(Insufficient) {
		t.Fatalf("sufficiency = %s, want INSUFFICIENT", projected.Report.Sufficiency)
	}
	state := ""
	state += strings.Join(projected.Runtime, "\n")
	for _, want := range []string{"no new evidence", "repository_survey", "Next evidence"} {
		if !strings.Contains(state, want) {
			t.Fatalf("the runtime state does not explain the escalation with %q:\n%s", want, state)
		}
	}
}

// Once the required evidence exists, the same informational objective closes:
// the next request is the answer, not another observation. This is the stop
// that must stay cheap for an ordinary repository question.
func TestProjectorStopsOnceRequiredEvidenceIsKnown(t *testing.T) {
	shape := BuildShape(contract.IntentContract{
		Kind:      contract.ObjectiveInformational,
		Objective: "check this project and analyze what this project is about?",
	}, ShapeParams{Authority: "ask"})

	turns := []agent.Turn{
		{Results: []agent.ToolOutcome{readTurn("c1", "README.md", "1\t# Project").Results[0]}},
		{Results: []agent.ToolOutcome{readTurn("c2", "main.go", "1\tpackage main").Results[0]}},
	}
	projected := informationalProjection(t, shape, turns)
	if projected.Report.Sufficiency != string(Sufficient) {
		t.Fatalf("sufficiency = %s, want SUFFICIENT", projected.Report.Sufficiency)
	}
	if len(projected.Tools) != 0 {
		t.Fatalf("a sufficient answer still offered %d tool(s)", len(projected.Tools))
	}
	if !projected.Report.AnswerEligible {
		t.Fatal("a sufficient repository answer was not answer-eligible")
	}
	if len(projected.Report.Excluded) == 0 {
		t.Fatal("the evidence-complete stop was not audited")
	}
}

// A read the runtime cannot attribute to a repository path recorded no usable
// evidence. It must not be counted as an observation, because "observed but not
// novel" is exactly the signal that withholds every tool and asks for an answer.
func TestUnattributableReadIsNotEvidenceGain(t *testing.T) {
	shape := BuildShape(contract.IntentContract{
		Kind:      contract.ObjectiveInformational,
		Objective: "check this project and analyze what this project is about?",
	}, ShapeParams{Authority: "ask"})

	// The read succeeded, but the metadata names an absolute path outside the
	// repository-relative vocabulary. Nothing can be attributed.
	first := readTurn("c1", "/tmp/workspace/README.md", "# project")
	state := NewEvidenceState()
	observed, novel := state.ObserveTurns(shape, []agent.Turn{first})
	if observed != 0 || novel != 0 {
		t.Fatalf("unattributable read counted as evidence: observed=%d novel=%d", observed, novel)
	}

	duplicate := readTurn("c2", "/tmp/workspace/README.md", "# project")
	projected := informationalProjection(t, shape, []agent.Turn{first, duplicate})
	if len(projected.Tools) == 0 {
		t.Fatalf("an unattributable read triggered the answer-only stop: %+v", projected.Report.Excluded)
	}
}

// A different range of the same file is new information, so it must not be
// mistaken for a repeat.
func TestProjectorKeepsToolsWhenTheObservationAddsAFact(t *testing.T) {
	shape := BuildShape(contract.IntentContract{
		Kind:      contract.ObjectiveInformational,
		Objective: "check this project and analyze what this project is about?",
	}, ShapeParams{Authority: "ask"})
	first := readTurn("c1", "main.go", "1\tpackage main")
	second := agent.Turn{Results: []agent.ToolOutcome{{
		CallID:   "c2",
		ToolName: "read",
		Args:     map[string]any{"path": "main.go", "offset": 200},
		Result: agent.Result{Text: "200\tfunc main() {}", Details: map[string]any{
			"path": "main.go", "totalLines": 400, "offset": 200, "limit": 200,
		}},
	}}}
	projected := informationalProjection(t, shape, []agent.Turn{first, second})
	if len(projected.Tools) == 0 {
		t.Fatal("a second window of the same file was treated as a repeat")
	}
}

// A declared literal target has required evidence even when the request is not
// a repository-wide question. Once that evidence is known, the target answer is
// as complete as a repository overview: keeping tools open would be waste.
func TestProjectorClosesADeclaredTargetAnswer(t *testing.T) {
	shape := BuildShape(contract.IntentContract{
		Kind:      contract.ObjectiveInformational,
		Objective: "Read note.txt",
		Targets: []contract.Target{{
			Kind: contract.TargetPath, Value: "note.txt",
		}},
	}, ShapeParams{Authority: "ask"})

	first := readTurn("c1", "note.txt", "1\tcontents")
	projected := informationalProjection(t, shape, []agent.Turn{first})
	if projected.Report.Sufficiency != string(Sufficient) {
		t.Fatalf("sufficiency = %s, want SUFFICIENT", projected.Report.Sufficiency)
	}
	if len(projected.Tools) != 0 {
		t.Fatalf("a known literal target still offered %d tool(s)", len(projected.Tools))
	}
}

// A resumed task may begin by re-reading a file it already knows. The run's
// first observation turn is context re-establishment, not wasted work, so it is
// not judged as stagnation.
func TestProjectorDoesNotStopOnTheFirstTurnOfARun(t *testing.T) {
	shape := BuildShape(contract.IntentContract{
		Kind:      contract.ObjectiveInformational,
		Objective: "check this project and analyze what this project is about?",
	}, ShapeParams{Authority: "ask"})
	evidence := NewEvidenceState()
	// A fact persisted from an earlier user turn.
	evidence.ObserveOutcome(agent.ToolOutcome{
		CallID:   "previous-run",
		ToolName: "read",
		Args:     map[string]any{"path": "main.go"},
		Result: agent.Result{Text: "1\tpackage main", Details: map[string]any{
			"path": "main.go", "totalLines": 1, "offset": 1, "limit": 2000,
		}},
	})
	projector := NewProjector(shape, evidence, RepositoryFacts{Go: true})
	projected := projector.Project(agent.ProjectionRequest{
		Messages: []agent.Message{agent.UserMessage{Text: shape.Objective}},
		Turns:    []agent.Turn{readTurn("this-run", "main.go", "1\tpackage main")},
		Tools:    []agent.Tool{testTool{name: "read", tier: agent.TierRead}},
		System:   []ai.SystemPromptBlock{{Text: "base"}},
	})
	if len(projected.Tools) == 0 {
		t.Fatal("the first observation turn of a run was judged as stagnation")
	}
}

// A turn whose calls were all refused observed nothing, so it is not evidence
// of stagnation: the model is adapting, not repeating itself.
func TestProjectorDoesNotStopOnARefusedTurn(t *testing.T) {
	shape := BuildShape(contract.IntentContract{
		Kind:      contract.ObjectiveInformational,
		Objective: "check this project and analyze what this project is about?",
	}, ShapeParams{Authority: "ask"})
	first := readTurn("c1", "main.go", "1\tpackage main")
	refused := agent.Turn{Results: []agent.ToolOutcome{{
		CallID:   "c2",
		ToolName: "write",
		Result:   agent.Result{Text: "not offered in this task stage", IsError: true, CandidateRejected: true},
	}}}
	projected := informationalProjection(t, shape, []agent.Turn{first, refused})
	if len(projected.Tools) == 0 {
		t.Fatal("a refused turn was treated as evidence stagnation")
	}
}

// A resumed run has no live turns, but its evidence still carries the change
// the previous run applied. Reconstructing the execution state from evidence
// is what keeps the task in verification instead of treating it as unstarted.
func TestExecutionFromEvidenceKeepsPriorChangePendingVerification(t *testing.T) {
	shape := BuildShape(readContract("Write README.md."), ShapeParams{Authority: "build"})
	evidence := NewEvidenceState()
	evidence.ObserveOutcome(writeEvidence("write-1", "README.md"))

	execution := ExecutionFromEvidence(evidence)
	if !execution.Mutated || execution.VerifiedAfterMutation {
		t.Fatalf("durable execution = %+v, want a change without verification", execution)
	}
	if suff := EvaluateSufficiency(shape, evidence, execution, false); suff.Stage != StageVerify {
		t.Fatalf("stage = %s, want verify", suff.Stage)
	}

	evidence.ObserveOutcome(verifyEvidence("check-1"))
	execution = ExecutionFromEvidence(evidence)
	if !execution.VerifiedAfterMutation {
		t.Fatalf("durable execution = %+v, want the check after the change", execution)
	}
	if suff := EvaluateSufficiency(shape, evidence, execution, false); suff.Stage != StageComplete {
		t.Fatalf("stage = %s, want complete", suff.Stage)
	}
}

// A change waiting for its check is bounded by the verification window, not by
// the generic four-turn no-progress counter. The run must remain able to apply
// the change after four observations, then stop when the dedicated window ends
// and report the missing verification.
func TestProjectorStopsAfterVerificationWindowWithoutAChange(t *testing.T) {
	shape := BuildShape(readContract("Write README.md."), ShapeParams{Authority: "build"})
	evidence := NewEvidenceState()
	evidence.ObserveOutcome(writeEvidence("write-1", "README.md"))
	projector := NewProjector(shape, evidence, RepositoryFacts{Go: true})
	// Keep the dedicated window larger than the generic four-turn bound so
	// this test proves the generic counter does not prematurely close it.
	projector.Options.VerificationTurns = MaxConsecutiveNoProgress * 2
	tools := []agent.Tool{
		testTool{name: "read", tier: agent.TierRead},
		testTool{name: "write", tier: agent.TierWrite},
		testTool{name: "bash", tier: agent.TierExec},
	}

	request := func(turns []agent.Turn) agent.ProjectionResult {
		return projector.Project(agent.ProjectionRequest{
			Messages: []agent.Message{agent.UserMessage{Text: shape.Objective}},
			Turns:    turns,
			Tools:    tools,
			System:   []ai.SystemPromptBlock{{Text: "base"}},
		})
	}

	var turns []agent.Turn
	first := request(turns)
	if first.Report.Stage != string(StageVerify) {
		t.Fatalf("first projection stage = %s, want verify", first.Report.Stage)
	}
	if first.Report.Terminal || len(first.Tools) == 0 {
		t.Fatalf("the first projection stopped before it could verify: terminal=%t tools=%d",
			first.Report.Terminal, len(first.Tools))
	}

	// The generic bound is four turns; this change still has its dedicated
	// verification window open, so the surface must remain open too.
	var projected agent.ProjectionResult
	for turn := range MaxConsecutiveNoProgress {
		turns = append(turns, readTurn("read-"+itoa(turn), "README.md", "1\t# Project"))
		projected = request(turns)
	}
	if projected.Report.Terminal {
		t.Fatalf("the generic counter closed the verification window: %+v", projected.Report)
	}
	if projected.Report.Progress == "stalled" || projected.Report.NoProgressTurns != 0 {
		t.Fatalf("verification wait was counted by the generic stall: %s/%d",
			projected.Report.Progress, projected.Report.NoProgressTurns)
	}
	if len(projected.Tools) == 0 {
		t.Fatal("the verification wait still offered no tool")
	}

	terminal := false
	for turn := range projector.Options.VerificationTurns + 2 {
		turns = append(turns, readTurn("wait-"+itoa(turn), "README.md", "1\t# Project"))
		projected = request(turns)
		if projected.Report.Terminal {
			terminal = true
			break
		}
	}
	if !terminal {
		t.Fatalf("the run did not stop after its verification window: %+v", projected.Report)
	}
	if len(projected.Tools) != 0 {
		t.Fatalf("the stalled projection still offered %d tool(s)", len(projected.Tools))
	}
	if !strings.Contains(projected.Report.StopReason, "verification") {
		t.Fatalf("stop reason = %q, want the verification window", projected.Report.StopReason)
	}
	if projected.Report.VerificationTurns != projector.Options.VerificationTurns {
		t.Fatalf("verification turns = %d, want %d",
			projected.Report.VerificationTurns, projector.Options.VerificationTurns)
	}
}

// A change objective's next action is the change, not another observation. A
// repeated read must not remove the tools that can perform it.
func TestProjectorDoesNotStopAChangeObjective(t *testing.T) {
	shape := BuildShape(readContract("Write README.md."), ShapeParams{Authority: "build"})
	first := readTurn("c1", "README.md", "1\t# Project")
	duplicate := readTurn("c2", "README.md", "1\t# Project")
	projected := informationalProjection(t, shape, []agent.Turn{first, duplicate})
	if len(projected.Tools) == 0 {
		t.Fatal("a change objective was stopped before it could act")
	}
}

// An explicitly directory-scoped prompt reaches the answer stage once the
// directory has been listed and the named file has been read. The directory
// target must not demand file bytes it can never have.
func TestDirectoryScopedPromptReachesAnswerAfterListingAndFileRead(t *testing.T) {
	shape := BuildShape(contract.IntentContract{
		Kind:      contract.ObjectiveInformational,
		Objective: "Use ls to inspect the project root and backend/, read backend/go.mod, then tell me the module name.",
		Targets: []contract.Target{
			{Kind: contract.TargetPath, Value: "backend/"},
			{Kind: contract.TargetPath, Value: "backend/go.mod"},
		},
	}, ShapeParams{Authority: "ask", Facts: RepositoryFacts{Go: true}})

	turns := []agent.Turn{{Results: []agent.ToolOutcome{
		{
			CallID: "ls-1", ToolName: "ls", Args: map[string]any{"path": "."},
			Result: agent.Result{Text: "backend\nREADME.md", Details: map[string]any{"path": ".", "entries": 2}},
		},
		{
			CallID: "ls-2", ToolName: "ls", Args: map[string]any{"path": "backend"},
			Result: agent.Result{Text: "cmd\ninternal\ngo.mod", Details: map[string]any{"path": "backend", "entries": 3}},
		},
		readTurn("read-1", "backend/go.mod", "1\tmodule ecommerce").Results[0],
	}}}

	projected := informationalProjection(t, shape, turns)
	if projected.Report.Sufficiency != string(Sufficient) {
		t.Fatalf("sufficiency = %s (%s), want SUFFICIENT; excluded=%+v",
			projected.Report.Sufficiency, projected.Report.Evidence, projected.Report.Excluded)
	}
	if !projected.Report.AnswerEligible {
		t.Fatal("the answer stage was not reachable after the directory listing and file read")
	}
}

// A durable failure is recovered by a later successful check, exactly as it is
// in the live execution state. Reconstructing the ledger without that rule made
// a resumed task report the old failure even though the final state passed.
func TestExecutionFromEvidenceClearsFailureRecoveredByLaterCheck(t *testing.T) {
	evidence := NewEvidenceState()
	evidence.ObserveOutcome(agent.ToolOutcome{
		CallID: "fail-1", ToolName: "bash",
		Args: map[string]any{"command": "grep needle ."},
		Result: agent.Result{
			Text: "no match", IsError: true,
			FailureClass: agent.ToolFailureRuntime,
		},
	})
	if execution := ExecutionFromEvidence(evidence); execution.PendingFailures["bash"] == 0 {
		t.Fatalf("the unresolved failure was not reconstructed: %+v", execution.PendingFailures)
	}

	evidence.ObserveOutcome(verifyEvidence("check-1"))
	execution := ExecutionFromEvidence(evidence)
	if execution.PendingFailures["bash"] != 0 {
		t.Fatalf("a later successful check did not clear the failure: %+v", execution.PendingFailures)
	}

	// A failure that happens after the check is a new, unrecovered observation.
	late := NewEvidenceState()
	late.ObserveOutcome(verifyEvidence("check-2"))
	late.ObserveOutcome(agent.ToolOutcome{
		CallID: "fail-2", ToolName: "bash",
		Args: map[string]any{"command": "grep needle ."},
		Result: agent.Result{
			Text: "no match", IsError: true,
			FailureClass: agent.ToolFailureRuntime,
		},
	})
	if execution := ExecutionFromEvidence(late); execution.PendingFailures["bash"] == 0 {
		t.Fatalf("a failure after the last check was treated as recovered: %+v", execution.PendingFailures)
	}
}

// A verification plan the control plane refuses did not observe anything: the
// endpoint belonged to another process, so the runtime declined to attribute
// it. Charging that control decision to the verification window can exhaust the
// run before the model can retry the same assertions without the service block.
func TestRefusedVerificationPlanDoesNotConsumeTheVerificationWindow(t *testing.T) {
	shape := BuildShape(readContract("Write README.md."), ShapeParams{Authority: "build"})
	evidence := NewEvidenceState()
	evidence.ObserveOutcome(writeEvidence("write-1", "README.md"))
	projector := NewProjector(shape, evidence, RepositoryFacts{Go: true})
	tools := []agent.Tool{
		testTool{name: "read", tier: agent.TierRead},
		testTool{name: "write", tier: agent.TierWrite},
		testTool{name: "bash", tier: agent.TierExec},
	}
	refused := func(id string) agent.Turn {
		return agent.Turn{Results: []agent.ToolOutcome{{
			CallID:   id,
			ToolName: "verify",
			Result: agent.Result{
				Text:    "service refused: readiness endpoint 127.0.0.1:8765 was already accepting connections",
				IsError: true, Refused: true,
				Details: map[string]any{"verification": map[string]any{"status": "FAILED"}},
			},
		}}}
	}
	request := func(turns []agent.Turn) agent.ProjectionResult {
		return projector.Project(agent.ProjectionRequest{
			Messages: []agent.Message{agent.UserMessage{Text: shape.Objective}},
			Turns:    turns,
			Tools:    tools,
			System:   []ai.SystemPromptBlock{{Text: "base"}},
		})
	}

	var turns []agent.Turn
	first := request(turns)
	if first.Report.Stage != string(StageVerify) {
		t.Fatalf("first projection stage = %s, want verify", first.Report.Stage)
	}
	baseline := first.Report.VerificationTurns

	var projected agent.ProjectionResult
	for turn := range MaxVerifyObservationTurns * 2 {
		turns = append(turns, refused("refused-"+itoa(turn)))
		projected = request(turns)
		if projected.Report.Terminal {
			t.Fatalf("a control refusal consumed the verification window: %+v", projected.Report)
		}
	}
	if projected.Report.VerificationTurns != baseline {
		t.Fatalf("refused plans advanced the verification window from %d to %d",
			baseline, projected.Report.VerificationTurns)
	}

	// The same window still bounds genuine verification turns: a read observes
	// the workspace and is not a control refusal.
	terminal := false
	for turn := range MaxVerifyObservationTurns + 1 {
		turns = append(turns, readTurn("wait-"+itoa(turn), "README.md", "1\t# Project"))
		projected = request(turns)
		if projected.Report.Terminal {
			terminal = true
			break
		}
	}
	if !terminal {
		t.Fatalf("the verification window stopped bounding real turns: %+v", projected.Report)
	}
	if projected.Report.VerificationTurns < MaxVerifyObservationTurns {
		t.Fatalf("verification turns = %d, want the configured budget %d reached",
			projected.Report.VerificationTurns, MaxVerifyObservationTurns)
	}
}
