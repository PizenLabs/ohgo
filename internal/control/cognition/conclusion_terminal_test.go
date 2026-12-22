package cognition

import (
	"strings"
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

func investigationProjectorRequest(shape TaskShape, tools []agent.Tool, turns []agent.Turn) agent.ProjectionRequest {
	return agent.ProjectionRequest{
		Messages: []agent.Message{agent.UserMessage{Text: shape.Objective}},
		Turns:    turns,
		Tools:    tools,
		System:   []ai.SystemPromptBlock{{Text: "base"}},
	}
}

// A recorded conclusion is terminal. Bookkeeping turns and the generic
// no-progress breaker must not overwrite a sufficient answer boundary with
// progress_stalled, and the todo loop is locked once the verdict exists.
func TestRecordedConclusionIsNotOverwrittenByBookkeepingStall(t *testing.T) {
	shape := conclusionShape("Investigate potential dangerous bugs and conclude SAFE, BUG, or UNRESOLVED.")
	projector := NewProjector(shape, NewEvidenceState(), RepositoryFacts{Go: true})
	tools := []agent.Tool{
		testTool{name: "read", tier: agent.TierRead},
		testTool{name: "todo", tier: agent.TierRead, classes: []agent.ActionClass{agent.ActionPlan}},
	}

	base := []agent.Turn{
		readTurn("read-1", "database/user.go", "package database\n\nfunc GetUserByID() {}\n"),
		readTurn("read-2", "database/client.go", "package database\n\nfunc GetClientByID() {}\n"),
		{Results: []agent.ToolOutcome{{
			CallID: "bash-1", ToolName: "bash", Args: map[string]any{"command": "go test ./database/..."},
			Result: agent.Result{Text: "ok example.com/app/database", Executes: true, Finished: true,
				Details: map[string]any{"command": "go test ./database/...", "exitCode": 0}},
		}}},
		conclusionTurn("conclude-1", "UNRESOLVED", "no reproducible dangerous bug found", "static review only"),
	}
	turns := append([]agent.Turn(nil), base...)
	projected := projector.Project(investigationProjectorRequest(shape, tools, turns))
	if projected.Report.Sufficiency != string(Sufficient) || projected.Report.Stage != string(StageAnswer) {
		t.Fatalf("after conclusion = %s/%s missing=%v, want SUFFICIENT/answer",
			projected.Report.Sufficiency, projected.Report.Stage, projected.Report.Missing)
	}
	if !projected.Report.AnswerEligible {
		t.Fatal("a recorded conclusion did not open the answer boundary")
	}
	// Five bookkeeping turns after the verdict: the old breaker counted these
	// as no-progress turns and blocked a task whose evidence was complete.
	for i := 0; i < MaxConsecutiveNoProgress+1; i++ {
		turns = append(turns, agent.Turn{Results: []agent.ToolOutcome{{
			CallID: "todo-" + itoa(i), ToolName: "todo",
			Args:   map[string]any{"op": "view"},
			Result: agent.Result{Text: "Todo: 4/4 done"},
		}}})
		projected = projector.Project(investigationProjectorRequest(shape, tools, turns))
		if projected.Report.Terminal || projected.Report.Sufficiency == string(Blocked) {
			t.Fatalf("bookkeeping turn %d turned a conclusion into %s: %s",
				i+1, projected.Report.Sufficiency, projected.Report.StopReason)
		}
		if !projected.Report.AnswerEligible {
			t.Fatalf("bookkeeping turn %d closed the answer boundary", i+1)
		}
		if projected.Report.NoProgressTurns != 0 {
			t.Fatalf("bookkeeping turn %d kept a no-progress count of %d", i+1, projected.Report.NoProgressTurns)
		}
	}
}

// Once a conclusion is recorded, the todo control tool is withheld even while
// some other non-terminal surface is open: task bookkeeping cannot change the
// verdict.
func TestTodoToolIsWithheldAfterRecordedConclusion(t *testing.T) {
	shape := conclusionShape("Investigate potential dangerous bugs and conclude SAFE, BUG, or UNRESOLVED.")
	evidence := NewEvidenceState()
	evidence.ensureRequirements(shape)
	evidence.ObserveTurns(shape, []agent.Turn{
		conclusionTurn("conclude-1", "SAFE", "no production-reachable defect", ""),
	})
	suff := Sufficiency{State: Insufficient, Stage: StageExplore}
	set := Candidates(shape, evidence, ExecutionState{}, []agent.Tool{
		testTool{name: "read", tier: agent.TierRead},
		testTool{name: "todo", tier: agent.TierRead, classes: []agent.ActionClass{agent.ActionPlan}},
	}, RepositoryFacts{Go: true}, suff)
	if toolNamed(set.Tools, "todo") != nil {
		t.Fatalf("offered tools = %v, want todo withheld after the conclusion", toolNames(set.Tools))
	}
	found := false
	for _, exclusion := range set.Excluded {
		if exclusion.Tool == "todo" && strings.Contains(exclusion.Reason, "conclusion") {
			found = true
		}
	}
	if !found {
		t.Fatalf("excluded = %+v, want todo excluded because the conclusion is recorded", set.Excluded)
	}
}

// A streak of turns that add no new evidence forces the terminal conclusion
// instead of letting a read-only audit loop.
func TestNoNewEvidenceStreakForcesConclusion(t *testing.T) {
	shape := conclusionShape("Investigate the order flow and conclude SAFE, BUG, or UNRESOLVED.")
	shape.Budget = BudgetShape{MaxTurns: 80}
	projector := NewProjector(shape, NewEvidenceState(), RepositoryFacts{Go: true})
	tools := []agent.Tool{
		testTool{name: "read", tier: agent.TierRead},
		testTool{name: "conclude", tier: agent.TierRead, classes: []agent.ActionClass{agent.ActionPlan}},
	}
	turns := []agent.Turn{readTurn("read-0", "checkout.go", "package checkout\n\nfunc Place() {}")}
	projector.Project(investigationProjectorRequest(shape, tools, turns))
	var projected agent.ProjectionResult
	for i := 1; i <= MaxInvestigationNoProgressTurns; i++ {
		turns = append(turns, readTurn("read-"+itoa(i), "checkout.go", "package checkout\n\nfunc Place() {}"))
		projected = projector.Project(investigationProjectorRequest(shape, tools, turns))
		if i < MaxInvestigationNoProgressTurns {
			if projected.ToolChoice.ToolName == "conclude" {
				t.Fatalf("repeated read %d forced conclude before the streak bound", i)
			}
		}
	}
	if projected.ToolChoice.ToolName != "conclude" {
		t.Fatalf("tool choice = %+v, want conclude after %d no-evidence turns", projected.ToolChoice, MaxInvestigationNoProgressTurns)
	}
	if len(projected.Tools) != 1 || projected.Tools[0].Name() != "conclude" {
		t.Fatalf("tools = %v, want only conclude", toolNames(projected.Tools))
	}
}

// Even while every read is genuinely new, a read-only investigation has a
// finite observation allowance derived from its turn grant.
func TestInvestigationObservationAllowanceForcesConclusion(t *testing.T) {
	shape := conclusionShape("Investigate the order flow and conclude SAFE, BUG, or UNRESOLVED.")
	shape.Budget = BudgetShape{MaxTurns: 80}
	projector := NewProjector(shape, NewEvidenceState(), RepositoryFacts{Go: true})
	tools := []agent.Tool{
		testTool{name: "read", tier: agent.TierRead},
		testTool{name: "conclude", tier: agent.TierRead, classes: []agent.ActionClass{agent.ActionPlan}},
	}
	allowance := InvestigationObservationAllowance(shape)
	var turns []agent.Turn
	for i := 0; i < allowance; i++ {
		turns = append(turns, readTurn("read-"+itoa(i), "checkout"+itoa(i)+".go", "package checkout\n\nfunc Place() {}"))
		projected := projector.Project(investigationProjectorRequest(shape, tools, turns))
		if i+1 < allowance {
			if projected.ToolChoice.ToolName == "conclude" {
				t.Fatalf("turn %d forced conclude before allowance %d", i+1, allowance)
			}
			continue
		}
		if projected.ToolChoice.ToolName != "conclude" {
			t.Fatalf("turn %d tool choice = %+v, want conclude", i+1, projected.ToolChoice)
		}
	}
}

// Dirty working-tree paths measured at startup are rendered as orientation
// state so the model does not spend turns attributing a pre-existing diff to
// itself.
func TestRenderStateNamesPreExistingDirtyPaths(t *testing.T) {
	shape := BuildShape(readContract("Explain the checkout flow."), ShapeParams{
		Authority: "fuzz", Facts: RepositoryFacts{Go: true, DirtyPaths: []string{"database/user.go", "database/user_test.go"}},
	})
	evidence := NewEvidenceState()
	suff := EvaluateSufficiency(shape, evidence, ExecutionState{ToolCalls: 1}, false)
	text := RenderState(shape, evidence, ExecutionState{ToolCalls: 1}, suff, CandidateSet{}, DefaultStateBlockBytes, DefaultStateBlockItems)
	if !strings.Contains(text, "Working tree at turn start") {
		t.Fatalf("state block omitted dirty-state orientation:\n%s", text)
	}
	for _, path := range []string{"database/user.go", "database/user_test.go"} {
		if !strings.Contains(text, path) {
			t.Fatalf("state block omitted dirty path %q:\n%s", path, text)
		}
	}
}

var _ = contract.VerdictSafe

// A model that batches many reads per turn can stay below the turn allowance
// while still running for many minutes. The wall-clock budget forces the
// terminal conclusion independently of the turn count.
func TestInvestigationWallClockForcesConclusion(t *testing.T) {
	shape := conclusionShape("Investigate the order flow and conclude SAFE, BUG, or UNRESOLVED.")
	shape.Budget = BudgetShape{MaxTurns: 200}
	projector := NewProjector(shape, NewEvidenceState(), RepositoryFacts{Go: true})
	now := time.Unix(1000, 0)
	projector.Now = func() time.Time { return now }
	tools := []agent.Tool{
		testTool{name: "read", tier: agent.TierRead},
		testTool{name: "conclude", tier: agent.TierRead, classes: []agent.ActionClass{agent.ActionPlan}},
	}
	turns := []agent.Turn{readTurn("read-1", "checkout.go", "package checkout\n\nfunc Place() {}")}
	projector.Project(investigationProjectorRequest(shape, tools, turns))
	turns = append(turns, readTurn("read-2", "checkout2.go", "package checkout\n\nfunc Pay() {}"))
	now = now.Add(MaxInvestigationWallTime + time.Second)
	projected := projector.Project(investigationProjectorRequest(shape, tools, turns))
	if projected.ToolChoice.ToolName != "conclude" {
		t.Fatalf("tool choice = %+v, want conclude after the wall-clock budget", projected.ToolChoice)
	}
}

// Re-inspecting a pending conclusion coordinate through the observation cache
// still satisfies that target: the model saw the replay payload, so it must be
// able to re-record its terminal verdict instead of being trapped by a stale
// "unobserved" target.
func TestReusedObservationSettlesPendingConclusionTarget(t *testing.T) {
	shape := conclusionShape("Investigate potential dangerous bugs and conclude SAFE, BUG, or UNRESOLVED.")
	state := NewEvidenceState()
	state.ensureRequirements(shape)
	partial := readTurnWindow("read-0", "api/message.go", "package api\n\nfunc CreateMessage() {}\n", 1, 10, 100)
	state.ObserveTurns(shape, []agent.Turn{partial})
	state.ObserveTurns(shape, []agent.Turn{
		conclusionTurn("conclude-1", "UNRESOLVED", "reviewed auth and message flow", "api/message.go was not inspected in full"),
	})
	if state.Satisfied("investigation_conclusion", ExecutionState{}) {
		t.Fatal("precondition: a conclusion with an unresolved target was already complete")
	}
	reused := agent.Turn{Results: []agent.ToolOutcome{{
		CallID: "read-2", ToolName: "read", Args: map[string]any{"path": "api/message.go"},
		Result: agent.Result{
			Text:    "This observation is unchanged since your earlier call in this run. Its payload is replayed below.\n\npackage api\n\nfunc CreateMessage() {}\n",
			Reused:  true,
			Useless: true,
			Details: map[string]any{"reused": true},
		},
	}}}
	state.ObserveTurns(shape, []agent.Turn{reused})
	if !state.Satisfied("investigation_target:api/message.go", ExecutionState{}) {
		t.Fatal("a reused observation did not settle the pending conclusion target")
	}
	if state.Satisfied("investigation_conclusion", ExecutionState{}) {
		t.Fatal("the stale conclusion became complete without a new terminal verdict")
	}
	state.ObserveTurns(shape, []agent.Turn{
		conclusionTurn("conclude-2", "UNRESOLVED", "reviewed auth and message flow; api/message.go inspected", ""),
	})
	if !state.Satisfied("investigation_conclusion", ExecutionState{}) {
		t.Fatal("the re-recorded conclusion did not complete after the target was observed")
	}
}

// A complete file read remains a known investigation target after the bounded
// evidence ledger trims its payload. The conclusion must not force a reread of
// a file the run already fully observed.
func TestCompleteReadSurvivesEvidenceTrimForPendingTarget(t *testing.T) {
	shape := conclusionShape("Investigate potential dangerous bugs and conclude SAFE, BUG, or UNRESOLVED.")
	state := NewEvidenceState()
	state.ensureRequirements(shape)
	state.ObserveTurns(shape, []agent.Turn{
		readTurn("read-db", "database/user.go", "package database\n\nfunc GetUserByID() {}\n"),
	})
	for i := 0; i < 10; i++ {
		state.ObserveTurns(shape, []agent.Turn{
			readTurn("read-"+itoa(i), "database/large"+itoa(i)+".go", strings.Repeat("x", MaxEvidenceValueBytes+1024)),
		})
	}
	if _, ok := state.Find("file:database/user.go"); ok {
		t.Fatal("precondition: the early read payload was not trimmed")
	}
	state.ObserveTurns(shape, []agent.Turn{
		conclusionTurn("conclude-1", "BUG", "static review found a zero-value lookup",
			"database/user.go GetUserByName(\"\") was not inspected in this run"),
	})
	latest, ok := state.latestConclusion()
	if !ok || !latest.Complete {
		t.Fatalf("latest conclusion = %+v, want complete after the pre-read target was dropped", latest)
	}
	if pending := state.PendingConclusionTargets(); len(pending) != 0 {
		t.Fatalf("pending targets = %v, want none", pending)
	}
}
