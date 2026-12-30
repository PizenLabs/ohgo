package cognition

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// A performance requirement the runtime cannot measure is an answer boundary,
// not another observation request. Leaving read tools open let the model keep
// exploring until the no-progress breaker ended the run in review without ever
// asking for the limitation it was supposed to report.
func TestUnmeasurableActionRequirementIsAnAnswerBoundary(t *testing.T) {
	intent := readContract("smooth the page")
	intent.Verification = []contract.VerificationRequirement{{
		Kind: contract.VerifyAny, Observation: contract.ObservePerformance,
	}}
	shape := BuildShape(intent, ShapeParams{Authority: "build"})
	if !shape.Mutation.Allowed {
		t.Fatal("the test shape must permit its change")
	}

	turns := []agent.Turn{{Results: []agent.ToolOutcome{
		{
			CallID: "write-1", ToolName: "write",
			Result: agent.Result{Text: "wrote", Mutates: true,
				Details: map[string]any{"path": "README.md", "bytes": 5}},
		},
		{
			CallID: "bash-1", ToolName: "bash",
			Result: agent.Result{
				Text: "ok", Executes: true, Finished: true, Verifies: true,
				Verification: &agent.VerificationEvidence{Command: "go test ./..."},
			},
		},
	}}}
	evidence := NewEvidenceState()
	evidence.ensureRequirements(shape)
	evidence.ObserveTurns(shape, turns)
	execution := SummarizeExecution(turns)
	suff := EvaluateSufficiency(shape, evidence, execution, false)
	if suff.State != Sufficient || suff.Stage != StageAnswer {
		t.Fatalf("sufficiency = %s/%s, want SUFFICIENT/answer: %+v", suff.State, suff.Stage, suff)
	}

	tools := []agent.Tool{
		testTool{name: "read", tier: agent.TierRead},
		testTool{name: "write", tier: agent.TierWrite, classes: []agent.ActionClass{agent.ActionMutate},
			ops: []contract.ChangeOp{contract.ChangeModify}},
		testTool{name: "bash", tier: agent.TierExec, classes: []agent.ActionClass{agent.ActionExecute}},
		planTestTool{
			testTool: testTool{name: "todo", tier: agent.TierRead, classes: []agent.ActionClass{agent.ActionPlan}},
			open:     []string{"verify the motion"},
		},
	}
	report := NewProjector(shape, evidence, RepositoryFacts{}).Project(agent.ProjectionRequest{
		Turn:          2,
		Tools:         tools,
		PlanGateArmed: true,
		Messages:      []agent.Message{agent.UserMessage{Text: "smooth the page"}},
	})
	if !report.Report.AnswerEligible {
		t.Fatalf("the answer boundary was not eligible: %+v", report.Report)
	}
	if report.Report.Stage != string(StageAnswer) {
		t.Fatalf("stage = %q, want answer", report.Report.Stage)
	}
	for _, tool := range report.Tools {
		if tool.Name() == "read" {
			t.Fatalf("a read tool stayed offered at the answer boundary: %v", toolNames(report.Tools))
		}
	}
	// The answer boundary closes the whole surface. A model-authored plan is
	// guidance, not evidence, and cannot keep a bookkeeping tool open after the
	// evidence contract is satisfied.
	set := Candidates(shape, evidence, execution, tools, RepositoryFacts{}, suff)
	if len(set.Tools) != 0 {
		t.Fatalf("candidate tools = %v, excluded = %+v, conversational = %v", toolNames(set.Tools), set.Excluded, shape.Conversational())
	}
	if len(report.Tools) != 0 {
		t.Fatalf("offered tools = %v, excluded = %+v", toolNames(report.Tools), report.Report.Excluded)
	}
	if !strings.Contains(strings.Join(report.Runtime, "\n"), "timing or performance") {
		t.Fatalf("the answer boundary did not name the limitation: %q", report.Runtime)
	}
}

// An ASK plan artifact is control metadata, not evidence. It must stay
// reachable for the single answer-boundary turn after the evidence closes, and
// disappear once a successful artifact record exists so the final answer is
// not delayed by a bookkeeping loop.
func TestASKPlanArtifactStaysAvailableAtAnswerBoundaryUntilRecorded(t *testing.T) {
	shape := broadShape(RepositoryFacts{Go: true})
	evidence := NewEvidenceState()
	observeReads(evidence, shape,
		readEvidenceForTest("read-1", "README.md", "# Project"),
		readEvidenceForTest("read-2", "main.go", "package main"),
	)
	suff := EvaluateSufficiency(shape, evidence, ExecutionState{}, false)
	if suff.Stage != StageAnswer {
		t.Fatalf("stage = %s, want answer", suff.Stage)
	}
	tools := []agent.Tool{
		testTool{name: "read", tier: agent.TierRead},
		testTool{name: "artifact", tier: agent.TierRead, classes: []agent.ActionClass{agent.ActionPlan}},
	}
	projector := NewProjector(shape, evidence, RepositoryFacts{Go: true})
	projected := projector.Project(agent.ProjectionRequest{
		Turn:     2,
		Tools:    tools,
		Messages: []agent.Message{agent.UserMessage{Text: shape.Objective}},
	})
	if projected.Report.AnswerEligible {
		t.Fatal("answer boundary closed before the ASK plan artifact could be recorded")
	}
	if len(projected.Tools) != 1 || projected.Tools[0].Name() != "artifact" {
		t.Fatalf("offered tools = %v, want only artifact", toolNames(projected.Tools))
	}

	recorded := projector.Project(agent.ProjectionRequest{
		Turn:  2,
		Tools: tools,
		Turns: []agent.Turn{{Results: []agent.ToolOutcome{{
			CallID: "artifact-1", ToolName: "artifact",
			Result: agent.Result{Text: "recorded plan plan-1"},
		}}}},
		Messages: []agent.Message{agent.UserMessage{Text: shape.Objective}},
	})
	if !recorded.Report.AnswerEligible || len(recorded.Tools) != 0 {
		t.Fatalf("after recording: eligible=%v tools=%v, want closed answer boundary",
			recorded.Report.AnswerEligible, toolNames(recorded.Tools))
	}
}

// The same answer-boundary metadata exception applies to the FUZZ finding
// artifact: an investigation that reproduced a defect must be able to record
// the finding before the surface closes for the answer.
func TestFUZZFindingArtifactStaysAvailableAtAnswerBoundaryUntilRecorded(t *testing.T) {
	shape := broadShape(RepositoryFacts{Go: true})
	shape.Authority.Workspace = "fuzz"
	evidence := NewEvidenceState()
	observeReads(evidence, shape,
		readEvidenceForTest("read-1", "README.md", "# Project"),
		readEvidenceForTest("read-2", "main.go", "package main"),
	)
	suff := EvaluateSufficiency(shape, evidence, ExecutionState{}, false)
	if suff.Stage != StageAnswer {
		t.Fatalf("stage = %s, want answer", suff.Stage)
	}
	tools := []agent.Tool{
		testTool{name: "bash", tier: agent.TierExec, classes: []agent.ActionClass{agent.ActionExecute}},
		testTool{name: "artifact", tier: agent.TierRead, classes: []agent.ActionClass{agent.ActionPlan}},
	}
	projector := NewProjector(shape, evidence, RepositoryFacts{Go: true})
	projected := projector.Project(agent.ProjectionRequest{
		Turn:     2,
		Tools:    tools,
		Messages: []agent.Message{agent.UserMessage{Text: shape.Objective}},
	})
	if projected.Report.AnswerEligible {
		t.Fatal("answer boundary closed before the FUZZ finding artifact could be recorded")
	}
	if len(projected.Tools) != 1 || projected.Tools[0].Name() != "artifact" {
		t.Fatalf("offered tools = %v, want only artifact", toolNames(projected.Tools))
	}

	recorded := projector.Project(agent.ProjectionRequest{
		Turn:  2,
		Tools: tools,
		Turns: []agent.Turn{{Results: []agent.ToolOutcome{{
			CallID: "artifact-1", ToolName: "artifact",
			Result: agent.Result{Text: "recorded finding finding-1"},
		}}}},
		Messages: []agent.Message{agent.UserMessage{Text: shape.Objective}},
	})
	if !recorded.Report.AnswerEligible || len(recorded.Tools) != 0 {
		t.Fatalf("after recording: eligible=%v tools=%v, want closed answer boundary",
			recorded.Report.AnswerEligible, toolNames(recorded.Tools))
	}
}
