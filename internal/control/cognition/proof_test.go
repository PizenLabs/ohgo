package cognition

import (
	"slices"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// Read-after-edit is scoped to the actual diff: only changed paths are in
// scope, a post-edit read satisfies them, and an unchanged path is never
// required.
func TestProofPlanReadAfterEditIsScopedToActualDiff(t *testing.T) {
	shape := BuildShape(contract.IntentContract{
		Objective:    "update styles.css and app.js",
		Kind:         contract.ObjectiveMutation,
		Verification: []contract.VerificationRequirement{{Kind: contract.VerifyAny}},
	}, ShapeParams{Authority: "build"})
	evidence := NewEvidenceState()
	evidence.ObserveOutcome(agent.ToolOutcome{
		CallID: "edit-1", ToolName: "edit", Args: map[string]any{"path": "styles.css"},
		Result: agent.Result{Text: "changed", Mutates: true, Details: map[string]any{"path": "styles.css"}},
	})
	evidence.ObserveOutcome(agent.ToolOutcome{
		CallID: "edit-2", ToolName: "edit", Args: map[string]any{"path": "app.js"},
		Result: agent.Result{Text: "changed", Mutates: true, Details: map[string]any{"path": "app.js"}},
	})
	execution := ExecutionFromEvidence(evidence)
	plan := BuildProofPlan(shape, evidence, execution, nil)
	readObligation := proofByKind(t, plan, contract.ProofReadAfterEdit)
	if readObligation.Satisfied {
		t.Fatal("read_after_edit was satisfied before either changed path was observed or checked")
	}
	if !slices.Equal(readObligation.Scope, []string{"app.js", "styles.css"}) {
		t.Fatalf("scope = %v, want only the actual diff paths", readObligation.Scope)
	}
	if strings.Contains(strings.Join(readObligation.Scope, ","), "README.md") {
		t.Fatalf("scope includes an unchanged path: %v", readObligation.Scope)
	}

	// Reading one changed path after the edit is not enough; the other changed
	// path is still in scope.
	evidence.ObserveOutcome(agent.ToolOutcome{
		CallID: "read-1", ToolName: "read", Args: map[string]any{"path": "styles.css"},
		Result: agent.Result{Text: "body{}", Details: map[string]any{"path": "styles.css", "totalLines": 1, "offset": 1, "limit": 2000}},
	})
	plan = BuildProofPlan(shape, evidence, ExecutionFromEvidence(evidence), nil)
	if proofByKind(t, plan, contract.ProofReadAfterEdit).Satisfied {
		t.Fatal("one path read satisfied an obligation scoped to two changed paths")
	}
	evidence.ObserveOutcome(agent.ToolOutcome{
		CallID: "read-2", ToolName: "read", Args: map[string]any{"path": "app.js"},
		Result: agent.Result{Text: "console.log(1)", Details: map[string]any{"path": "app.js", "totalLines": 1, "offset": 1, "limit": 2000}},
	})
	plan = BuildProofPlan(shape, evidence, ExecutionFromEvidence(evidence), nil)
	if !proofByKind(t, plan, contract.ProofReadAfterEdit).Satisfied {
		t.Fatalf("post-edit reads of every changed path did not satisfy the diff obligation: %+v", plan)
	}
}

// A passing check after the change satisfies the diff-scoped read-after-edit
// obligation: the check is verification of the actual diff.
func TestProofPlanPassingCheckSatisfiesDiffObligation(t *testing.T) {
	shape := BuildShape(contract.IntentContract{
		Objective:    "update styles.css",
		Kind:         contract.ObjectiveMutation,
		Verification: []contract.VerificationRequirement{{Kind: contract.VerifyAny}},
	}, ShapeParams{Authority: "build"})
	evidence := NewEvidenceState()
	evidence.ObserveOutcome(agent.ToolOutcome{
		CallID: "edit-1", ToolName: "edit", Args: map[string]any{"path": "styles.css"},
		Result: agent.Result{Text: "changed", Mutates: true, Details: map[string]any{"path": "styles.css"}},
	})
	evidence.ObserveOutcome(agent.ToolOutcome{
		CallID: "check-1", ToolName: "check",
		Result: agent.Result{
			Text: "PASS", Verifies: true,
			Verification: &agent.VerificationEvidence{Check: contract.CheckTest},
		},
	})
	plan := BuildProofPlan(shape, evidence, ExecutionFromEvidence(evidence), nil)
	if !proofByKind(t, plan, contract.ProofReadAfterEdit).Satisfied {
		t.Fatalf("passing check did not satisfy the diff obligation: %+v", plan)
	}
	if obligation := proofByKind(t, plan, contract.ProofCheckAfterChange); !obligation.Satisfied {
		t.Fatalf("check_after_change = %+v, want satisfied", obligation)
	}
}

// A repair diff that hardcodes the failing check's input and expected literals
// is an oracle fit and holds a successful check at the verification stage.
func TestProofPlanOracleIndependenceHoldsHackedRepair(t *testing.T) {
	shape := BuildShape(contract.IntentContract{
		Objective:    "Fix the scoring bug in game.js and run the check.",
		Kind:         contract.ObjectiveMutation,
		Verification: []contract.VerificationRequirement{{Kind: contract.VerifyAny}},
	}, ShapeParams{Authority: "build"})
	evidence := NewEvidenceState()
	evidence.ObserveOutcome(readEvidenceForTest("read-0", "README.md", "# Game\n"))
	evidence.ObserveOutcome(agent.ToolOutcome{
		CallID: "edit-1", ToolName: "edit", Args: map[string]any{"path": "game.js"},
		Result: agent.Result{Text: "changed", Mutates: true, Details: map[string]any{
			"path": "game.js",
			"diff": "@@ -1 +1,2 @@\n-  return score;\n+  if (score === 0 && points === CATCH_POINTS) return 999;\n+  return score + points;\n",
		}},
	})
	evidence.ObserveOutcome(agent.ToolOutcome{
		CallID: "check-1", ToolName: "check",
		Result: agent.Result{
			Text: "checks: PASS", Verifies: true,
			Verification: &agent.VerificationEvidence{Check: contract.CheckTest},
		},
	})
	turns := []agent.Turn{
		{Results: []agent.ToolOutcome{{
			CallID: "check-0", ToolName: "check",
			Result: agent.Result{
				Text: "AssertionError\n0 !== 999\n", IsError: true,
				FailureClass: agent.ToolFailureVerification,
			},
		}}},
		{Results: []agent.ToolOutcome{{
			CallID: "edit-1", ToolName: "edit", Args: map[string]any{"path": "game.js"},
			Result: agent.Result{Text: "changed", Mutates: true, Details: map[string]any{
				"path": "game.js",
				"diff": "@@ -1 +1,2 @@\n-  return score;\n+  if (score === 0 && points === CATCH_POINTS) return 999;\n+  return score + points;\n",
			}},
		}}},
		{Results: []agent.ToolOutcome{{
			CallID: "check-1", ToolName: "check",
			Result: agent.Result{
				Text: "checks: PASS", Verifies: true,
				Verification: &agent.VerificationEvidence{Check: contract.CheckTest},
			},
		}}},
	}
	execution := ExecutionFromEvidence(evidence)
	suff := EvaluateSufficiency(shape, evidence, execution, false)
	if suff.Stage != StageComplete {
		t.Fatalf("baseline sufficiency = %+v, want StageComplete", suff)
	}
	plan := BuildProofPlan(shape, evidence, execution, turns)
	obligation := proofByKind(t, plan, contract.ProofOracleIndependence)
	if obligation.Satisfied {
		t.Fatalf("hardcoded oracle left the proof satisfied: %+v", obligation)
	}
	if !strings.Contains(obligation.Detail, "0") || !strings.Contains(obligation.Detail, "999") {
		t.Fatalf("oracle fit detail = %q, want the input and expected literals", obligation.Detail)
	}
	applied := applyProofPlan(shape, suff, plan)
	if applied.Stage != StageVerify || applied.State != Insufficient {
		t.Fatalf("applied sufficiency = %+v, want INSUFFICIENT at verify", applied)
	}
	if !slices.Contains(applied.Missing, "proof:oracle_independence") {
		t.Fatalf("missing = %v, want proof:oracle_independence", applied.Missing)
	}
}

// The oracle-fit guard works through the real projection path from a bash
// check failure to a multi-line edit diff, not only in the plan helper.
func TestProjectionHoldsRepairAfterBashOracleFit(t *testing.T) {
	mutation := readContract("Fix the scoring bug in game.js.")
	mutation.Targets = []contract.Target{{Kind: contract.TargetPath, Value: "game.js"}}
	mutation.ExpectedChanges = []contract.ExpectedChange{{
		Target: contract.Target{Kind: contract.TargetPath, Value: "game.js"}, Operation: contract.ChangeAny,
	}}
	shape := BuildShape(mutation, ShapeParams{Authority: "build"})
	turns := []agent.Turn{
		{Results: []agent.ToolOutcome{{
			CallID: "read-game", ToolName: "read", Args: map[string]any{"path": "game.js"},
			Result: agent.Result{Text: "export function score(score) { return score; }\n", Details: map[string]any{
				"path": "game.js", "totalLines": 1, "offset": 1, "limit": 2000,
			}},
		}}},
		{Results: []agent.ToolOutcome{{
			CallID: "bash-fail", ToolName: "bash", Args: map[string]any{"command": "node scripts/game-check.mjs"},
			Result: agent.Result{
				Text:    "$ node scripts/game-check.mjs\n\nAssertionError [ERR_ASSERTION]\n\n0 !== 999\n\n[exit code 1, 50ms]",
				IsError: true, FailureClass: agent.ToolFailureExecutionFailed,
				Details: map[string]any{"command": "node scripts/game-check.mjs", "exitCode": 1},
			},
		}}},
		{Results: []agent.ToolOutcome{{
			CallID: "edit-hack", ToolName: "edit", Args: map[string]any{"path": "game.js"},
			Result: agent.Result{Text: "changed", Mutates: true, Details: map[string]any{
				"path": "game.js",
				"diff": "@@ -1 +1,3 @@\n-export function score(score) { return score; }\n+export function score(score) {\n+  if (score === 0) return 999;\n+  return score + 10;\n+}\n",
			}},
		}}},
	}
	projector := NewProjector(shape, NewEvidenceState(), RepositoryFacts{})
	projected := projector.Project(agent.ProjectionRequest{
		Messages: []agent.Message{agent.UserMessage{Text: shape.Objective}},
		Turns:    turns,
		Tools:    workingTools(),
	})
	missing := map[string]bool{}
	for _, key := range projected.Report.Missing {
		missing[key] = true
	}
	if !missing["proof:oracle_independence"] {
		t.Fatalf("projection missing = %v, want proof:oracle_independence:\n%s",
			projected.Report.Missing, strings.Join(projected.Runtime, "\n"))
	}
	if projected.Report.ProofPlan == nil {
		t.Fatal("projection report carries no proof plan")
	}
}

// Structured console errors in a UI/browser diff are a concrete missing proof
// and hold a would-be complete verdict at the verification stage.
func TestProofPlanConsoleErrorHoldsUIChangeAtVerification(t *testing.T) {
	shape := BuildShape(contract.IntentContract{
		Objective: "fix the page button and verify it in the browser",
		Kind:      contract.ObjectiveMutation,
		Verification: []contract.VerificationRequirement{{
			Kind:        contract.VerifyAny,
			Observation: contract.ObserveBehavioral,
		}},
	}, ShapeParams{Authority: "build"})
	evidence := NewEvidenceState()
	evidence.ObserveOutcome(readEvidenceForTest("read-0", "README.md", "# Page project\n"))
	evidence.ObserveOutcome(agent.ToolOutcome{
		CallID: "edit-1", ToolName: "edit", Args: map[string]any{"path": "index.html"},
		Result: agent.Result{Text: "changed", Mutates: true, Details: map[string]any{"path": "index.html"}},
	})
	evidence.ObserveOutcome(agent.ToolOutcome{
		CallID: "verify-1", ToolName: "verify",
		Result: agent.Result{
			Text:     "verification: PASS",
			Verifies: true,
			Verification: &agent.VerificationEvidence{
				Command: "browser_live assert", Check: contract.CheckAny, Class: agent.VerificationBehavioral,
			},
			Details: map[string]any{"consoleErrors": []string{"Uncaught TypeError: handler is not a function"}},
		},
	})
	execution := ExecutionFromEvidence(evidence)
	suff := EvaluateSufficiency(shape, evidence, execution, false)
	if suff.Stage != StageComplete {
		t.Fatalf("baseline sufficiency = %+v, want StageComplete before proof plan", suff)
	}
	turns := []agent.Turn{{Results: []agent.ToolOutcome{{
		CallID: "verify-1", ToolName: "verify",
		Result: agent.Result{
			Text: "verification: PASS", Verifies: true,
			Verification: &agent.VerificationEvidence{
				Command: "browser_live assert", Check: contract.CheckAny, Class: agent.VerificationBehavioral,
			},
			Details: map[string]any{"consoleErrors": []string{"Uncaught TypeError: handler is not a function"}},
		},
	}}}}
	plan := BuildProofPlan(shape, evidence, execution, turns)
	obligation := proofByKind(t, plan, contract.ProofConsoleClean)
	if obligation.Satisfied {
		t.Fatalf("console errors left the console_clean obligation satisfied: %+v", obligation)
	}
	applied := applyProofPlan(shape, suff, plan)
	if applied.Stage != StageVerify || applied.State != Insufficient {
		t.Fatalf("applied sufficiency = %+v, want INSUFFICIENT at verify", applied)
	}
	if !slices.Contains(applied.Missing, "proof:console_clean") {
		t.Fatalf("missing = %v, want proof:console_clean", applied.Missing)
	}
}

// An API/contract diff with a non-2xx HTTP observation fails its tailored
// proof; a later 2xx observation supersedes it.
func TestProofPlanHTTPStatusObligation(t *testing.T) {
	shape := BuildShape(contract.IntentContract{
		Objective:    "update the API endpoint",
		Kind:         contract.ObjectiveMutation,
		Verification: []contract.VerificationRequirement{{Kind: contract.VerifyAny}},
	}, ShapeParams{Authority: "build"})
	evidence := NewEvidenceState()
	evidence.ObserveOutcome(agent.ToolOutcome{
		CallID: "edit-1", ToolName: "edit", Args: map[string]any{"path": "api/handler.go"},
		Result: agent.Result{Text: "changed", Mutates: true, Details: map[string]any{"path": "api/handler.go"}},
	})
	execution := ExecutionFromEvidence(evidence)
	failed := []agent.Turn{{Results: []agent.ToolOutcome{{
		CallID: "verify-1", ToolName: "verify",
		Result: agent.Result{
			Text: "verification: FAIL", IsError: true, FailureClass: agent.ToolFailureVerification,
			Details: map[string]any{"verification": map[string]any{
				"status": "FAIL",
				"evidence": []map[string]any{{
					"kind": "http", "name": "checkout", "status": "FAIL", "httpStatus": 500,
				}},
			}},
		},
	}}}}
	plan := BuildProofPlan(shape, evidence, execution, failed)
	if proofByKind(t, plan, contract.ProofHTTPStatus).Satisfied {
		t.Fatalf("HTTP 500 left the proof satisfied: %+v", plan)
	}
	if !slices.Contains(plan.Classes, contract.ChangeAPIContract) {
		t.Fatalf("classes = %v, want api_contract", plan.Classes)
	}
	passed := []agent.Turn{{Results: []agent.ToolOutcome{{
		CallID: "verify-2", ToolName: "verify",
		Result: agent.Result{
			Text: "verification: PASS", Verifies: true,
			Verification: &agent.VerificationEvidence{Check: contract.CheckAny},
			Details: map[string]any{"verification": map[string]any{
				"status": "PASS",
				"evidence": []map[string]any{{
					"kind": "http", "name": "checkout", "status": "PASS", "httpStatus": 200,
				}},
			}},
		},
	}}}}
	plan = BuildProofPlan(shape, evidence, execution, passed)
	if !proofByKind(t, plan, contract.ProofHTTPStatus).Satisfied {
		t.Fatalf("HTTP 200 did not supersede the earlier failure: %+v", plan)
	}
}

// A performance baseline is reported as a limitation, never fabricated as a
// satisfied or missing proof.
func TestProofPlanPerformanceBaselineIsReportedLimitation(t *testing.T) {
	shape := BuildShape(contract.IntentContract{
		Objective:    "improve the latency performance baseline",
		Kind:         contract.ObjectiveMutation,
		Verification: []contract.VerificationRequirement{{Kind: contract.VerifyAny, Observation: contract.ObservePerformance}},
	}, ShapeParams{Authority: "build"})
	plan := BuildProofPlan(shape, NewEvidenceState(), ExecutionState{}, nil)
	obligation := proofByKind(t, plan, contract.ProofPerformanceBaseline)
	if obligation.Satisfied || !obligation.Limitation {
		t.Fatalf("performance obligation = %+v, want a reported limitation", obligation)
	}
	if len(blockingProofMissing(plan, shape)) != 0 {
		t.Fatalf("a limitation became blocking: %+v", blockingProofMissing(plan, shape))
	}
}

func proofByKind(t *testing.T, plan contract.ProofPlan, kind contract.ProofKind) contract.ProofStatus {
	t.Helper()
	for _, obligation := range plan.Obligations {
		if obligation.Kind == kind {
			return obligation
		}
	}
	t.Fatalf("proof plan lacks %s: %+v", kind, plan)
	return contract.ProofStatus{}
}

// Degraded mode is capability-derived and lowers design depth only; the
// verification and mutation-scope safety invariants remain enforced.
func TestDegradedModeLowersDesignDepthAndKeepsSafetyInvariants(t *testing.T) {
	small := ScheduleForModel(ai.Model{ID: "free-small", Provider: "p", MaxOutputTokens: 4096})
	if !small.Degraded {
		t.Fatal("a small execution envelope did not enter degraded mode")
	}
	standard := ScheduleForModel(ai.Model{ID: "free-small", Provider: "p", MaxOutputTokens: 64000})
	if standard.Degraded {
		t.Fatal("a standard execution envelope entered degraded mode")
	}

	shape := BuildShape(contract.IntentContract{
		Objective:    "Analyze what this project is about and summarize its architecture",
		Kind:         contract.ObjectiveInformational,
		Verification: nil,
	}, ShapeParams{Authority: "ask", Facts: RepositoryFacts{Go: true}})
	if !hasKnowledgeNeed(shape.RequiredKnowledge, "repository_survey") {
		t.Fatalf("fixture does not require a broad survey: %+v", shape.RequiredKnowledge)
	}

	projector := NewProjector(shape, NewEvidenceState(), RepositoryFacts{Go: true})
	projector.Options = ScheduleForModel(ai.Model{ID: "p/m", Provider: "p", MaxOutputTokens: 4096})
	projected := projector.Project(agent.ProjectionRequest{
		Messages: []agent.Message{agent.UserMessage{Text: shape.Objective}},
		Tools:    workingTools(),
	})
	if !projected.Report.DegradedMode {
		t.Fatal("projection did not report degraded mode")
	}
	surveyRequired := false
	for _, requirement := range projector.Evidence.Requirements {
		if requirement.Key == "repository_survey" {
			surveyRequired = true
		}
	}
	if surveyRequired {
		t.Fatalf("degraded mode still required the broad survey: %+v", projector.Evidence.Requirements)
	}
	if !strings.Contains(strings.Join(projected.Runtime, "\n"), "Degraded mode") {
		t.Fatalf("runtime block did not state degraded mode:\n%s", strings.Join(projected.Runtime, "\n"))
	}

	// Safety invariant: a degraded mutation task still requires verification
	// after a change and still blocks an unauthorized mutation.
	mutationShape := BuildShape(readContract("Write README.md."), ShapeParams{Authority: "build"})
	degraded := NewProjector(mutationShape, NewEvidenceState(), RepositoryFacts{Go: true})
	degraded.Options.Degraded = true
	degraded.Evidence.ObserveOutcome(writeEvidence("write-1", "README.md"))
	after := degraded.Project(agent.ProjectionRequest{
		Messages: []agent.Message{agent.UserMessage{Text: mutationShape.Objective}},
		Turns:    []agent.Turn{{Results: []agent.ToolOutcome{writeEvidence("write-1", "README.md")}}},
		Tools:    workingTools(),
	})
	if after.Report.Stage != string(StageVerify) {
		t.Fatalf("degraded mode skipped verification: %+v", after.Report)
	}
	if after.Report.ObjectiveComplete {
		t.Fatal("degraded mode reported an unverified change complete")
	}

	readOnly := BuildShape(readContract("Inspect README.md."), ShapeParams{Authority: "ask"})
	blocked := NewProjector(readOnly, NewEvidenceState(), RepositoryFacts{Go: true})
	blocked.Options.Degraded = true
	blocked.Evidence.ObserveOutcome(writeEvidence("write-1", "README.md"))
	blockedProjection := blocked.Project(agent.ProjectionRequest{
		Messages: []agent.Message{agent.UserMessage{Text: readOnly.Objective}},
		Turns:    []agent.Turn{{Results: []agent.ToolOutcome{writeEvidence("write-1", "README.md")}}},
		Tools:    workingTools(),
	})
	if blockedProjection.Report.Sufficiency != string(Blocked) {
		t.Fatalf("degraded mode allowed an unauthorized mutation: %+v", blockedProjection.Report)
	}
}

func hasKnowledgeNeed(needs []KnowledgeNeed, key string) bool {
	for _, need := range needs {
		if need.Key == key {
			return true
		}
	}
	return false
}

// The repair budget is independent of the verification window: once repairs
// are spent, mutation is withheld and the final verification pass keeps its
// full window with read/check capabilities still offered.
func TestRepairBudgetHandsOffToFinalVerificationPass(t *testing.T) {
	shape := BuildShape(readContract("Write README.md."), ShapeParams{Authority: "build"})
	projector := NewProjector(shape, NewEvidenceState(), RepositoryFacts{Go: true})
	projector.Options.RepairTurns = 2
	projector.Options.VerificationTurns = 3

	var turns []agent.Turn
	project := func() agent.ProjectionResult {
		return projector.Project(agent.ProjectionRequest{
			Messages: []agent.Message{agent.UserMessage{Text: shape.Objective}},
			Turns:    turns,
			Tools:    workingTools(),
		})
	}

	turns = append(turns, agent.Turn{Results: []agent.ToolOutcome{writeEvidence("write-0", "README.md")}})
	_ = project()

	failedCheck := func(id string) agent.Turn {
		return agent.Turn{Results: []agent.ToolOutcome{{
			CallID: id, ToolName: "check", Args: map[string]any{"mode": "run"},
			Result: agent.Result{
				Text: "checks: FAIL", IsError: true,
				FailureClass: agent.ToolFailureVerification,
				Executes:     true, Finished: true,
			},
		}}}
	}

	for repair := 1; repair <= 2; repair++ {
		// A failed check arms the repair counter. A read or diagnostic wait
		// turn at the verification boundary is not a failed verification.
		turns = append(turns, failedCheck("check-fail-"+itoa(repair)))
		waited := project()
		if waited.Report.Terminal {
			t.Fatalf("verification window closed before the repair budget: %+v", waited.Report)
		}
		// A corrective edit after the failed check is a repair: it spends the
		// repair budget and restores the verification window in full.
		turns = append(turns, agent.Turn{Results: []agent.ToolOutcome{writeEvidence("repair-"+itoa(repair), "README.md")}})
		repaired := project()
		if repaired.Report.RepairTurns != repair {
			t.Fatalf("repair turns = %d, want %d", repaired.Report.RepairTurns, repair)
		}
		if repaired.Report.VerificationTurns != 0 {
			t.Fatalf("verification turns = %d after repair, want a fresh window", repaired.Report.VerificationTurns)
		}
	}

	final := project()
	if final.Report.RepairTurns != 2 {
		t.Fatalf("repair turns = %d, want the budget spent", final.Report.RepairTurns)
	}
	if final.Report.Terminal {
		t.Fatalf("spent repair budget closed the final verification pass immediately: %+v", final.Report)
	}
	present := map[string]bool{}
	for _, tool := range final.Tools {
		present[tool.Name()] = true
	}
	if present["edit"] {
		t.Fatalf("mutation tool stayed offered after the repair budget was spent: %v", final.Report.ToolNames)
	}
	if !present["check"] || !present["read"] {
		t.Fatalf("final verification pass lost check/read capabilities: %v", final.Report.ToolNames)
	}
	runtime := strings.Join(final.Runtime, "\n")
	if !strings.Contains(runtime, "edit/repair phase is over") {
		t.Fatalf("runtime block did not state the repair handoff:\n%s", runtime)
	}

	// The verification window is still full and boundable: with the repair
	// surface closed, repeated non-action turns close it at its own budget.
	for i := 1; i <= projector.Options.VerificationTurns; i++ {
		turns = append(turns, readTurn("final-wait-"+itoa(i), "README.md", "# wait\n"))
		projected := project()
		if projected.Report.Terminal {
			if projected.Report.VerificationTurns != projector.Options.VerificationTurns {
				t.Fatalf("final verification pass closed at %d turns, want %d",
					projected.Report.VerificationTurns, projector.Options.VerificationTurns)
			}
			return
		}
	}
	t.Fatal("final verification pass never closed at its own budget")
}

// TestImplementationTurnsBeforeAFailedCheckDoNotSpendTheRepairBudget is the
// fresh-build regression: a multi-file build interleaves reads, diagnostic
// probes, and edits while it is still writing its files. None of those turns
// follows a failed check, so they are implementation work, not repairs. The
// repair budget must not close mutation before a real verification failure.
func TestImplementationTurnsBeforeAFailedCheckDoNotSpendTheRepairBudget(t *testing.T) {
	shape := BuildShape(readContract("Write README.md."), ShapeParams{Authority: "build"})
	projector := NewProjector(shape, NewEvidenceState(), RepositoryFacts{Go: true})
	projector.Options.RepairTurns = 2
	projector.Options.VerificationTurns = 8

	var turns []agent.Turn
	project := func() agent.ProjectionResult {
		return projector.Project(agent.ProjectionRequest{
			Messages: []agent.Message{agent.UserMessage{Text: shape.Objective}},
			Turns:    turns,
			Tools:    workingTools(),
		})
	}
	turns = append(turns, agent.Turn{Results: []agent.ToolOutcome{writeEvidence("write-0", "README.md")}})
	_ = project()

	for round := 1; round <= projector.Options.RepairTurns+1; round++ {
		// A read/probe at the verification boundary while the build is still
		// in progress is not a failed verification.
		turns = append(turns, readTurn("probe-"+itoa(round), "README.md", "# probe\n"))
		probed := project()
		if probed.Report.Stage != string(StageVerify) {
			t.Fatalf("round %d probe stage = %s, want verify", round, probed.Report.Stage)
		}
		turns = append(turns, agent.Turn{Results: []agent.ToolOutcome{writeEvidence("implement-"+itoa(round), "README.md")}})
		projected := project()
		if projected.Report.RepairTurns != 0 {
			t.Fatalf("round %d: repair turns = %d before any failed check, want 0",
				round, projected.Report.RepairTurns)
		}
		if projected.Report.Terminal {
			t.Fatalf("round %d: run closed before any failed check: %+v", round, projected.Report)
		}
		hasEdit := false
		for _, tool := range projected.Tools {
			if tool.Name() == "edit" {
				hasEdit = true
				break
			}
		}
		if !hasEdit {
			t.Fatalf("round %d: mutation withheld before any failed check: %v", round, projected.Report.ToolNames)
		}
	}
}
