package cognition

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

func pureObservationTurn(id, command, text string) agent.Turn {
	return agent.Turn{Results: []agent.ToolOutcome{{
		CallID:   id,
		ToolName: "bash",
		Args:     map[string]any{"command": command},
		Result: agent.Result{
			Text:        text,
			Executes:    true,
			Finished:    true,
			Observation: true,
		},
	}}}
}

// The recorded failure: a BUILD run polled git status/diff for dozens of
// turns; every finished process was credited as workspace work and skipped the
// pre-action observation window, so the run burned the grant with zero edits.
// A pure read-only inspection must count as an observation, not an action.
func TestPureBashObservationCountsTowardPreActionWindow(t *testing.T) {
	shape := BuildShape(shellContract(), ShapeParams{Authority: "build"})
	projector := NewProjector(shape, NewEvidenceState(), RepositoryFacts{})
	tools := workingTools()
	request := func(turns []agent.Turn) agent.ProjectionResult {
		return projector.Project(agent.ProjectionRequest{
			Messages: []agent.Message{agent.UserMessage{Text: shape.Objective}},
			Turns:    turns,
			Tools:    tools,
			System:   []ai.SystemPromptBlock{{Text: "base"}},
		})
	}
	turns := []agent.Turn{readTurn("read-0", "styles.css", "body{}")}
	if projected := request(turns); projected.Report.Stage != string(StageAct) {
		t.Fatalf("stage after the pre-change read = %q, want act: %s", projected.Report.Stage, projected.Report.StopReason)
	}
	allowed := PreActionObservationAllowance(shape)
	var projected agent.ProjectionResult
	// The initial read is itself the first observation in the window.
	for i := range allowed - 1 {
		turns = append(turns, pureObservationTurn(
			"obs-"+itoa(i), "git diff --stat -- styles"+itoa(i),
			"diff-"+itoa(i)))
		projected = request(turns)
		if projected.Report.Terminal {
			t.Fatalf("observation %d closed before the window of %d: %s", i+2, allowed, projected.Report.StopReason)
		}
	}
	turns = append(turns, pureObservationTurn("obs-final", "git diff --stat -- final", "diff-final"))
	projected = request(turns)
	if !projected.Report.Terminal {
		t.Fatalf("pure observations did not exhaust the pre-action window: %+v", projected.Report)
	}
	if !strings.Contains(projected.Report.StopReason, "observation turns") ||
		!strings.Contains(projected.Report.StopReason, "not performed") ||
		strings.Contains(projected.Report.StopReason, "may change the workspace") {
		t.Fatalf("stop reason = %q, want an unperformed change without a false mutation claim",
			projected.Report.StopReason)
	}
}

// A tight grant must retain its full pre-action window while observations
// accrue. The allowance is derived from the grant snapshot; if it is
// recomputed from the shrinking remaining turns on every projection, a
// 12-turn grant closes after roughly half its observations and blocks a
// legitimate first pass before the model can apply the change.
func TestTightGrantPreActionWindowDoesNotShrinkWhileObserving(t *testing.T) {
	shape := BuildShape(shellContract(), ShapeParams{
		Authority: "build",
		Budget:    BudgetShape{MaxTurns: 12},
	})
	if got := PreActionObservationAllowance(shape); got != 12 {
		t.Fatalf("tight-grant allowance = %d, want the full 12-turn window", got)
	}
	projector := NewProjector(shape, NewEvidenceState(), RepositoryFacts{})
	tools := workingTools()
	request := func(turns []agent.Turn) agent.ProjectionResult {
		return projector.Project(agent.ProjectionRequest{
			Messages: []agent.Message{agent.UserMessage{Text: shape.Objective}},
			Turns:    turns,
			Tools:    tools,
			System:   []ai.SystemPromptBlock{{Text: "base"}},
		})
	}
	var turns []agent.Turn
	request(turns)
	var projected agent.ProjectionResult
	for i := range 8 {
		turns = append(turns, readTurn("tight-read-"+itoa(i), "styles"+itoa(i)+".css", "body{}"))
		projected = request(turns)
		if projected.Report.Terminal {
			t.Fatalf("tight grant closed after %d observations before the change: %s",
				i+1, projected.Report.StopReason)
		}
	}
	if toolNamed(projected.Tools, "edit") == nil {
		t.Fatalf("edit withheld before the change in a tight grant: %v", toolNames(projected.Tools))
	}
	turns = append(turns, mutationTurn("tight-edit", "styles.css"))
	projected = request(turns)
	if projected.Report.Terminal || projected.Report.Stage != string(StageVerify) {
		t.Fatalf("tight grant did not reach verification after the change: stage=%q stop=%q",
			projected.Report.Stage, projected.Report.StopReason)
	}
}

// A recognized check is an observation of test state, not a workspace action.
// It must count toward the pre-action window so a green test run cannot be
// misreported as a command that may have changed the workspace.
func TestPassingCheckCountsAsObservationAtPreAction(t *testing.T) {
	shape := BuildShape(shellContract(), ShapeParams{Authority: "build"})
	projector := NewProjector(shape, NewEvidenceState(), RepositoryFacts{})
	request := func(turns []agent.Turn) agent.ProjectionResult {
		return projector.Project(agent.ProjectionRequest{
			Messages: []agent.Message{agent.UserMessage{Text: shape.Objective}},
			Turns:    turns,
			Tools:    workingTools(),
			System:   []ai.SystemPromptBlock{{Text: "base"}},
		})
	}
	turns := []agent.Turn{readTurn("read-0", "styles.css", "body{}")}
	first := request(turns)
	baseline := first.Report.ExplorationTurns
	turns = append(turns, agent.Turn{Results: []agent.ToolOutcome{{
		CallID: "check-1", ToolName: "check", Args: map[string]any{"mode": "run"},
		Result: agent.Result{
			Text: "checks: PASS", Executes: true, Finished: true, Verifies: true,
			Verification: &agent.VerificationEvidence{Check: contract.CheckTest},
		},
	}}})
	projected := request(turns)
	if projected.Report.ExplorationTurns != baseline+1 {
		t.Fatalf("check observation exploration turns = %d, want %d", projected.Report.ExplorationTurns, baseline+1)
	}
}

// A pure read-only inspection cannot order a later diagnosis as post-mutation.
// An opaque execution keeps the conservative ordering.
func TestPureObservationDoesNotSetFirstMutation(t *testing.T) {
	observed := SummarizeExecution([]agent.Turn{
		pureObservationTurn("obs-1", "git status --short", "clean working tree"),
	})
	if observed.FirstMutation != -1 {
		t.Fatalf("first mutation = %d, want -1 for a read-only inspection", observed.FirstMutation)
	}
	if observed.ActionExecuted {
		t.Fatal("a read-only inspection was counted as an action execution")
	}
	opaque := SummarizeExecution([]agent.Turn{{
		Results: []agent.ToolOutcome{{
			CallID: "bash-1", ToolName: "bash",
			Result: agent.Result{Text: "ok", Executes: true, Finished: true},
		}},
	}})
	if opaque.FirstMutation < 0 || !opaque.ActionExecuted {
		t.Fatalf("opaque execution = %+v, want conservative action ordering", opaque)
	}
}

func uselessInvestigationTurn(id, question string) agent.Turn {
	return agent.Turn{Results: []agent.ToolOutcome{{
		CallID:   id,
		ToolName: "investigate",
		Args:     map[string]any{"question": question},
		Result: agent.Result{
			Text:    "investigation: partial · providers: retrieval(failed), structural(partial)\nskipped: semantic: language server unavailable",
			Useless: true,
			Details: map[string]any{
				"status":      "partial",
				"stop_reason": "no provider could add evidence",
			},
		},
	}}}
}

// A failed or skipped investigation adds no repository fact. Counting each
// distinct failed question as novel evidence kept the observation window open
// for its full allowance and turned a dead provider into a survey loop.
func TestFailedInvestigationIsNotNovelEvidence(t *testing.T) {
	state := NewEvidenceState()
	observed, novel := state.ObserveTurns(TaskShape{}, []agent.Turn{
		uselessInvestigationTurn("inv-1", "where is authentication implemented?"),
	})
	if observed != 0 || novel != 0 {
		t.Fatalf("failed investigation counted as evidence: observed=%d novel=%d", observed, novel)
	}
	item, ok := state.Find("investigation:where is authentication implemented?")
	if !ok {
		t.Fatal("the failed investigation was not retained for audit")
	}
	if item.Retention != RetentionDiagnostic || item.Complete {
		t.Fatalf("failed investigation item = %+v, want diagnostic and incomplete", item)
	}
}

// Repeated distinct failed investigations must stop at the semantic
// stagnation bound instead of consuming the pre-action observation allowance.
func TestRepeatedFailedInvestigationsStopAtStagnationBound(t *testing.T) {
	shape := BuildShape(shellContract(), ShapeParams{Authority: "build"})
	projector := NewProjector(shape, NewEvidenceState(), RepositoryFacts{})
	tools := append(workingTools(), testTool{
		name: "investigate", tier: agent.TierRead,
		classes: []agent.ActionClass{agent.ActionObserve},
	})
	request := func(turns []agent.Turn) agent.ProjectionResult {
		return projector.Project(agent.ProjectionRequest{
			Messages: []agent.Message{agent.UserMessage{Text: shape.Objective}},
			Turns:    turns,
			Tools:    tools,
			System:   []ai.SystemPromptBlock{{Text: "base"}},
		})
	}
	var turns []agent.Turn
	request(turns)
	closed := false
	var projected agent.ProjectionResult
	for i := range MaxConsecutiveNoProgress + 3 {
		turns = append(turns, uselessInvestigationTurn("inv-"+itoa(i), "distinct failed question "+itoa(i)))
		projected = request(turns)
		if projected.Report.Terminal {
			closed = true
			break
		}
	}
	if !closed {
		t.Fatalf("failed investigations did not reach the stagnation bound: %+v", projected.Report)
	}
	if projected.Report.NoProgressTurns == 0 && !strings.Contains(projected.Report.StopReason, "no meaningful task progress") {
		t.Fatalf("the stop was not diagnosed as stagnation: %+v", projected.Report)
	}
}

func targetlessDefectShape() TaskShape {
	shape := BuildShape(contract.IntentContract{
		Kind:              contract.ObjectiveMutation,
		Objective:         "Investigate the text matching path and fix one concrete correctness or robustness defect.",
		DiagnosisRequired: true,
	}, ShapeParams{Authority: "build", Intent: "investigate", Facts: RepositoryFacts{Go: true}})
	shape.RequiredKnowledge = nil
	shape.RequiredFacets = nil
	shape.Mutation.Paths = nil
	shape.Mutation.Targets = nil
	shape.BaselineRequired = false
	return shape
}

// The Hypothesis Gate: a targetless defect repair must reproduce a failing
// observation on a concrete target before mutation tools are offered.
func TestTargetlessDefectRequiresReproducedHypothesis(t *testing.T) {
	shape := targetlessDefectShape()
	if !targetlessDefect(shape) {
		t.Fatalf("fixture is not a targetless defect: %+v", shape.Mutation)
	}
	execution := ExecutionState{
		LastMutation: -1, FirstMutation: -1, LastVerification: -1, LastExecution: -1,
		PendingFailures: map[string]int{},
	}
	suff := EvaluateSufficiency(shape, NewEvidenceState(), execution, false)
	if suff.Stage != StageExplore || suff.State != Insufficient || !containsString(suff.Missing, "hypothesis") {
		t.Fatalf("targetless defect sufficiency = %s/%s missing=%v, want explore/hypothesis",
			suff.State, suff.Stage, suff.Missing)
	}
	tools := []agent.Tool{
		testTool{name: "read", tier: agent.TierRead, classes: []agent.ActionClass{agent.ActionObserve}},
		testTool{name: "edit", tier: agent.TierWrite, classes: []agent.ActionClass{agent.ActionMutate}},
		testTool{name: "bash", tier: agent.TierExec, classes: []agent.ActionClass{agent.ActionExecute, agent.ActionMutate}},
		testTool{name: "check", tier: agent.TierExec, classes: []agent.ActionClass{agent.ActionExecute}},
	}
	set := Candidates(shape, NewEvidenceState(), execution, tools, RepositoryFacts{Go: true}, suff)
	if toolNamed(set.Tools, "edit") != nil {
		t.Fatalf("mutation tool offered before a reproduced hypothesis: %v", toolNames(set.Tools))
	}
	if toolNamed(set.Tools, "bash") == nil {
		t.Fatalf("shell withheld at the hypothesis gate; it cannot run the failing reproduction: %v", toolNames(set.Tools))
	}
	var reason string
	for _, exclusion := range set.Excluded {
		if exclusion.Tool == "edit" {
			reason = exclusion.Reason
		}
	}
	if !strings.Contains(reason, "reproduce the defect on a specific file or symbol") {
		t.Fatalf("edit exclusion = %q, want the hypothesis gate named", reason)
	}

	execution.Diagnosed = true
	execution.Diagnoses = []VerificationRecord{{Position: 0, Class: agent.VerificationTest}}
	suff = EvaluateSufficiency(shape, NewEvidenceState(), execution, false)
	if containsString(suff.Missing, "hypothesis") || suff.Stage != StageAct {
		t.Fatalf("a reproduced hypothesis did not open act: %s/%s missing=%v",
			suff.State, suff.Stage, suff.Missing)
	}
}

// When the hypothesis budget is spent without a reproduced defect, the
// terminal outcome names the diagnosis gap instead of collapsing into generic
// progress_stalled.
func TestTargetlessDefectStallReportsDiagnosisNotEstablished(t *testing.T) {
	shape := targetlessDefectShape()
	suff := Sufficiency{
		State:   Blocked,
		Stage:   StageBlocked,
		Kind:    BlockProgressStalled,
		Missing: []string{"hypothesis"},
	}
	conclusion := terminalRunConclusion(shape, &suff, ExecutionState{FirstMutation: -1})
	if conclusion.Status != agent.ConclusionUnresolved ||
		conclusion.Reason != agent.ConclusionDiagnosisNotEstablished {
		t.Fatalf("conclusion = %s/%s, want UNRESOLVED/%s",
			conclusion.Status, conclusion.Reason, agent.ConclusionDiagnosisNotEstablished)
	}
	if !strings.Contains(strings.ToLower(conclusion.Summary), "reproduce") {
		t.Fatalf("summary = %q, want the reproduction next step", conclusion.Summary)
	}
}

// The acceptance ledger exposes the hypothesis criterion to the model before
// it attempts an edit.
func TestTargetlessDefectAcceptanceNamesHypothesis(t *testing.T) {
	shape := targetlessDefectShape()
	ledger := AcceptanceLedger(shape, ExecutionState{FirstMutation: -1}, NewEvidenceState())
	for _, criterion := range ledger {
		if criterion.Key != "hypothesis" {
			continue
		}
		if criterion.Status != ProofPending || !strings.Contains(criterion.Next, "reproduce") {
			t.Fatalf("hypothesis criterion = %+v, want pending with reproduction next step", criterion)
		}
		return
	}
	t.Fatalf("acceptance ledger has no hypothesis criterion: %+v", ledger)
}
