package cognition

import (
	"fmt"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/budget"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/external/knowledge"
	"github.com/PizenLabs/ohgo/internal/security"
)

func failureOutcome(callID, tool string, args map[string]any, class knowledge.FailureClass, retryable bool) agent.ToolOutcome {
	return agent.ToolOutcome{
		CallID:   callID,
		ToolName: tool,
		Args:     args,
		Result: agent.Result{
			Text:             "capability failed: " + string(class),
			IsError:          true,
			FailureClass:     string(class),
			FailureRetryable: retryable,
			Details: map[string]any{
				"capability":             "mcp.read_tool",
				"failure_classification": string(class),
				"retryable":              retryable,
			},
		},
	}
}

func refusedOutcome(callID, tool string, args map[string]any, text string) agent.ToolOutcome {
	return agent.ToolOutcome{
		CallID:   callID,
		ToolName: tool,
		Args:     args,
		Result: agent.Result{
			Text:              text,
			IsError:           true,
			CandidateRejected: true,
			FailureRejected:   true,
		},
	}
}

func githubShape() TaskShape {
	return BuildShape(contract.IntentContract{
		Objective: "check this project and analyze what this project is about? use gry mcp",
		Kind:      contract.ObjectiveInformational,
	}, ShapeParams{Authority: "ask", Facts: RepositoryFacts{Go: true}})
}

func blockedBy(state *EvidenceState, shape TaskShape) bool {
	suff := EvaluateSufficiency(shape, state, ExecutionState{}, false)
	return suff.State == Blocked && suff.Kind == BlockCapabilityFailure
}

// A persisted execution-class failure for a capability is recovered once that
// capability succeeds with a different invocation: the tool is demonstrably
// working, so the old "failed capability" briefing must not survive a resume.
func TestDifferentSuccessRecoversAPersistedExecutionFailure(t *testing.T) {
	state := NewEvidenceState()
	state.ObserveOutcome(agent.ToolOutcome{
		CallID: "c1", ToolName: "bash",
		Args: map[string]any{"command": "git log --oneline -5"},
		Result: agent.Result{
			Text: "boom", IsError: true,
			FailureClass: agent.ToolFailureRuntime,
			Executes:     true, Finished: true,
		},
	})
	if records := state.FailureState().Records; len(records) != 1 {
		t.Fatalf("records = %+v, want the execution failure recorded", records)
	}
	state.ObserveOutcome(agent.ToolOutcome{
		CallID: "c2", ToolName: "bash",
		Args:   map[string]any{"command": "ls -la"},
		Result: agent.Result{Text: "index.html", Executes: true, Finished: true},
	})
	if records := state.FailureState().Records; len(records) != 0 {
		t.Fatalf("records = %+v, want the capability failure recovered by a later success", records)
	}
}

// A non-retryable failure refuses the identical call after one execution, then
// closes the task when the model repeats it. The second proposal never runs.
func TestNonRetryableFailureRefusesRepeatThenBlocks(t *testing.T) {
	state := NewEvidenceState()
	shape := githubShape()
	args := map[string]any{"capability": "gry:nope"}
	first := failureOutcome("c1", "mcp_read", args, knowledge.FailureUnknownCapability, false)
	state.ObserveOutcome(first)

	if blockedBy(state, shape) {
		t.Fatal("a single non-retryable failure blocked before the model could correct it")
	}
	failures := state.FailureState()
	if _, refused := failures.Refusals[agent.CallSignature("mcp_read", args)]; !refused {
		t.Fatal("the identical non-retryable call was not refused")
	}

	state.ObserveOutcome(refusedOutcome("c2", "mcp_read", args, "not executed again"))
	if !blockedBy(state, shape) {
		t.Fatal("a repeated non-retryable failure did not close the task")
	}
}

// A fatal class cannot recover without an external change, so it blocks at the
// first failure rather than waiting for a repeat.
func TestFatalFailureBlocksAtTheFirstFailure(t *testing.T) {
	state := NewEvidenceState()
	shape := githubShape()
	state.ObserveOutcome(failureOutcome("c1", "mcp_read",
		map[string]any{"capability": "gry:search"}, knowledge.FailureAuthentication, false))
	if !blockedBy(state, shape) {
		t.Fatal("an authentication failure did not block the required capability")
	}
}

// A retryable class gets one bounded retry, then the identical call is refused
// and the task closes. The budget is class-based, not provider-based.
func TestRetryableFailureGetsOneRetryThenBlocks(t *testing.T) {
	state := NewEvidenceState()
	shape := githubShape()
	args := map[string]any{"capability": "gry:search"}
	state.ObserveOutcome(failureOutcome("c1", "mcp_read", args, knowledge.FailureTimeout, true))
	if blockedBy(state, shape) {
		t.Fatal("the first retryable failure closed the task")
	}
	if _, refused := state.FailureState().Refusals[agent.CallSignature("mcp_read", args)]; refused {
		t.Fatal("the first retryable failure refused the one allowed retry")
	}
	state.ObserveOutcome(failureOutcome("c2", "mcp_read", args, knowledge.FailureTimeout, true))
	if _, refused := state.FailureState().Refusals[agent.CallSignature("mcp_read", args)]; !refused {
		t.Fatal("the retry budget was not enforced after the second failure")
	}
	state.ObserveOutcome(refusedOutcome("c3", "mcp_read", args, "retry budget spent"))
	if !blockedBy(state, shape) {
		t.Fatal("a repeated retryable failure did not close the task")
	}
}

// A successful observation of the same coordinate recovers the failure, so a
// corrected retry is not punished.
func TestSuccessfulRetryResolvesFailure(t *testing.T) {
	state := NewEvidenceState()
	shape := githubShape()
	args := map[string]any{"capability": "gry:search"}
	state.ObserveOutcome(failureOutcome("c1", "mcp_read", args, knowledge.FailureTimeout, true))
	state.ObserveOutcome(agent.ToolOutcome{
		CallID:   "c2",
		ToolName: "mcp_read",
		Args:     args,
		Result: agent.Result{
			Text:    "MCP tool result",
			Details: map[string]any{"status": "ok"},
		},
	})
	if blockedBy(state, shape) {
		t.Fatal("a recovered failure still blocked the task")
	}
	if records := state.FailureState().Records; len(records) != 0 {
		t.Fatalf("failure records = %+v, want the recovered record excluded", records)
	}
}

// A failure does not block when the evidence already satisfies the objective.
// The ledger narrows retries; it never overrides sufficient evidence.
func TestFailureDoesNotBlockSufficientEvidence(t *testing.T) {
	shape := BuildShape(contract.IntentContract{
		Objective: "Does this workflow run automatically?",
		Kind:      contract.ObjectiveInformational,
	}, ShapeParams{Authority: "ask", Facts: RepositoryFacts{Go: true}})
	state := NewEvidenceState()
	state.ObserveTurns(shape, []agent.Turn{{Results: []agent.ToolOutcome{
		readEvidenceForTest("read-1", ".github/workflows/ci.yml", "1\ton: schedule"),
	}}})
	state.ObserveOutcome(failureOutcome("c1", "mcp_read",
		map[string]any{"capability": "gry:nope"}, knowledge.FailureUnknownCapability, false))
	state.ObserveOutcome(refusedOutcome("c2", "mcp_read",
		map[string]any{"capability": "gry:nope"}, "not executed"))
	suff := EvaluateSufficiency(shape, state, ExecutionState{}, false)
	if suff.State == Blocked {
		t.Fatalf("sufficient evidence was blocked by an optional failure: %+v", suff)
	}
}

// A refusal, an absence, and a resource stop are control observations, not
// failed capabilities.
func TestNonFailuresDoNotEnterTheLedger(t *testing.T) {
	state := NewEvidenceState()
	state.ObserveOutcome(agent.ToolOutcome{
		CallID: "denied", ToolName: "write",
		Result: agent.Result{Text: "authorization denied", IsError: true, CandidateRejected: true},
	})
	state.ObserveOutcome(agent.ToolOutcome{
		CallID: "absent", ToolName: "read",
		Result: agent.Result{Text: "no such file", IsError: true, ObservedAbsence: true},
	})
	state.ObserveOutcome(agent.ToolOutcome{
		CallID: "budget", ToolName: "bash",
		Result: agent.Result{
			Text:      "budget exhausted",
			IsError:   true,
			Exhausted: &budget.ExhaustedError{Dimension: budget.DimensionToolCalls},
		},
	})
	if records := state.FailureState().Records; len(records) != 0 {
		t.Fatalf("control decisions entered the failure ledger: %+v", records)
	}
}

// A security denial whose own mutation preview failed (a stale or ambiguous
// edit anchor) is a rejected invocation, not a policy decision about the
// repository. The ledger must record it request-level so the exact
// (path, old_string, new_string) tuple is refused without executing again,
// while a corrected anchor stays eligible.
func TestInvalidMutationDenialRefusesIdenticalTuple(t *testing.T) {
	state := NewEvidenceState()
	args := map[string]any{
		"path":       "index.html",
		"old_string": "  nav .brand { font-weight: 600; }",
		"new_string": "  nav .brand { display: flex; }",
	}
	state.ObserveOutcome(agent.ToolOutcome{
		CallID:   "edit-1",
		ToolName: "edit",
		Args:     args,
		Result: agent.Result{
			Text:         "authorization denied (invalid_mutation): old_string not found in \"index.html\"",
			IsError:      true,
			FailureClass: agent.ToolFailureInvocationRejected,
		},
		Authorization: &security.Decision{
			Outcome: security.OutcomeDeny,
			Rule:    security.RuleInvalidMutation,
			Reason:  "old_string not found",
		},
	})

	failures := state.FailureState()
	if len(failures.Records) != 1 {
		t.Fatalf("failure records = %+v, want the rejected invocation", failures.Records)
	}
	record := failures.Records[0]
	if !record.RequestLevel() || !record.Refuses() || record.Blocks() {
		t.Fatalf("invalid mutation record = %+v, want request-level refusal without blocking", record)
	}
	if _, refused := failures.Refusals[agent.CallSignature("edit", args)]; !refused {
		t.Fatal("the identical invalid mutation tuple was not refused")
	}
	corrected := map[string]any{
		"path":       "index.html",
		"old_string": "  nav .brand { font-weight: 600; letter-spacing: -0.01em; }",
		"new_string": "  nav .brand { display: flex; }",
	}
	if _, refused := failures.Refusals[agent.CallSignature("edit", corrected)]; refused {
		t.Fatal("a corrected edit tuple was refused with the stale one")
	}
}

// The state block names the failed capability and its class, so the model sees
// why the action surface closed.
func TestRenderStateShowsFailedCapability(t *testing.T) {
	shape := githubShape()
	state := NewEvidenceState()
	args := map[string]any{"capability": "gry:nope"}
	state.ObserveOutcome(failureOutcome("c1", "mcp_read", args, knowledge.FailureUnknownCapability, false))
	state.ObserveOutcome(refusedOutcome("c2", "mcp_read", args, "not executed"))
	suff := EvaluateSufficiency(shape, state, ExecutionState{}, false)
	text := RenderState(shape, state, ExecutionState{}, suff, CandidateSet{}, 2000, 20)
	for _, want := range []string{"Failed capabilities", "mcp_read", "unknown_capability"} {
		if !strings.Contains(text, want) {
			t.Fatalf("state block missing %q:\n%s", want, text)
		}
	}
}

// A required external objective cannot guess capability names forever. Each
// distinct failed capability is a legitimate recovery attempt up to the bound;
// after it, the task closes even though no single signature repeated.
func TestRequiredExternalFailureBudgetClosesDistinctGuesses(t *testing.T) {
	state := NewEvidenceState()
	shape := githubShape()
	for i, capability := range []string{"gry:one", "gry:two", "gry:three"} {
		state.ObserveOutcome(failureOutcome(
			fmt.Sprintf("c%d", i), "mcp_read",
			map[string]any{"capability": capability},
			knowledge.FailureUnknownCapability, false,
		))
	}
	suff := EvaluateSufficiency(shape, state, ExecutionState{}, false)
	if suff.State != Blocked || suff.Kind != BlockCapabilityFailure {
		t.Fatalf("sufficiency = %+v, want a capability block after three distinct guesses", suff)
	}
	if !strings.Contains(strings.Join(suff.Reasons, ";"), "required external capability") {
		t.Fatalf("block reason = %v, want the required-external-capability reason", suff.Reasons)
	}
}

// An error a capability did not classify is a rejected invocation, not a
// remote outage. The identical bytes are refused, but the capability stays
// available and the task is never blocked on it, so one bad argument cannot
// close every later read.
func TestUnclassifiedErrorIsARequestLevelRejection(t *testing.T) {
	state := NewEvidenceState()
	shape := githubShape()
	args := map[string]any{"path": "index.html", "offset": 1935031.0}
	state.ObserveOutcome(agent.ToolOutcome{
		CallID: "r1", ToolName: "read", Args: args,
		Result: agent.Result{
			Text:    `offset 1935031 is past the end of "index.html" (22662 bytes)`,
			IsError: true,
			Refused: false,
			Details: map[string]any{"path": "index.html"},
		},
	})
	if len(state.Failures) != 1 {
		t.Fatalf("failures = %+v, want the rejected invocation recorded", state.Failures)
	}
	record := state.Failures[0]
	if record.Class != knowledge.FailureInvalidRequest {
		t.Fatalf("class = %q, want request-level invalid_request", record.Class)
	}
	if record.Blocks() {
		t.Fatal("an unclassified invocation error blocked the task")
	}
	state.ObserveOutcome(agent.ToolOutcome{
		CallID: "r2", ToolName: "read", Args: args,
		Result: agent.Result{Text: "refused", IsError: true, FailureRejected: true},
	})
	reason := state.FailureState().Refusals[agent.CallSignature("read", args)]
	if reason == "" {
		t.Fatal("the identical repeat was not refused")
	}
	if strings.Contains(reason, `Capability "read" already failed`) ||
		strings.Contains(reason, "remote_tool_error") {
		t.Fatalf("refusal reported a capability outage: %q", reason)
	}
	if !strings.Contains(reason, "remains available") {
		t.Fatalf("refusal did not say the capability remains available: %q", reason)
	}
	if blockedBy(state, shape) {
		t.Fatal("a request-level rejection blocked the task")
	}
}

// A workspace change invalidates a non-fatal failure: the same command is a
// different proposal once the code it checks has changed.
func TestMutationInvalidatesNonFatalFailure(t *testing.T) {
	state := NewEvidenceState()
	shape := githubShape()
	args := map[string]any{"command": "go test ./..."}
	state.ObserveOutcome(failureOutcome("c1", "bash", args, knowledge.FailureToolError, false))
	if _, refused := state.FailureState().Refusals[agent.CallSignature("bash", args)]; !refused {
		t.Fatal("the failed command was not refused before a change")
	}
	state.ObserveOutcome(agent.ToolOutcome{
		CallID: "c2", ToolName: "edit", Args: map[string]any{"path": "calc.go"},
		Result: agent.Result{Text: "fixed", Mutates: true, Details: map[string]any{"path": "calc.go"}},
	})
	if _, refused := state.FailureState().Refusals[agent.CallSignature("bash", args)]; refused {
		t.Fatal("a workspace change did not invalidate the pre-change failure")
	}
	if blockedBy(state, shape) {
		t.Fatal("a resolved pre-change failure still blocked the task")
	}
}

func stateDependentBrowserOutcome(callID string, args map[string]any) agent.ToolOutcome {
	return agent.ToolOutcome{
		CallID: callID, ToolName: "browser_live", Args: args,
		Result: agent.Result{
			Text:                  "navigation to http://127.0.0.1:8765/index.html failed in the browser: net::ERR_CONNECTION_REFUSED",
			IsError:               true,
			FailureClass:          agent.ToolFailureTransport,
			FailureRetryable:      true,
			FailureStateDependent: true,
			Details:               map[string]any{"operation": "browser_live"},
		},
	}
}

func readinessProbeOutcome(callID string) agent.ToolOutcome {
	return agent.ToolOutcome{
		CallID: callID, ToolName: "bash",
		Args: map[string]any{"command": "curl -sf http://127.0.0.1:8765/index.html"},
		Result: agent.Result{
			Text: "ok", Executes: true, Finished: true,
			Details: map[string]any{"command": "curl -sf http://127.0.0.1:8765/index.html"},
		},
	}
}

// A transient environment failure is refused while the state is unchanged,
// but a readiness observation re-arms the same invocation once. The retry can
// then execute and resolve the failure.
func TestTransientFailureRearmsAfterReadinessObservation(t *testing.T) {
	state := NewEvidenceState()
	args := map[string]any{"operation": "open", "url": "http://127.0.0.1:8765/index.html"}
	signature := agent.CallSignature("browser_live", args)
	state.ObserveOutcome(stateDependentBrowserOutcome("open-1", args))

	failures := state.FailureState()
	if _, refused := failures.Refusals[signature]; !refused {
		t.Fatal("the identical transient failure was not refused before the state moved")
	}
	if len(failures.Records) != 1 || !failures.Records[0].StateDependent || failures.Records[0].Blocks() {
		t.Fatalf("record = %+v, want one non-blocking state-dependent failure", failures.Records)
	}

	state.ObserveOutcome(readinessProbeOutcome("probe-1"))
	if _, refused := state.FailureState().Refusals[signature]; refused {
		t.Fatal("a readiness observation did not re-arm the transient invocation")
	}

	state.ObserveOutcome(agent.ToolOutcome{
		CallID: "open-2", ToolName: "browser_live", Args: args,
		Result: agent.Result{Text: "url: http://127.0.0.1:8765/index.html", Details: map[string]any{"operation": "open"}},
	})
	if records := state.FailureState().Records; len(records) != 0 {
		t.Fatalf("records = %+v, want the recovered failure resolved", records)
	}
}

// One readiness probe may retry a transient failure, but the re-arm budget is
// strictly bounded. Exhausting it refuses the identical call even after more
// observations and never blocks the capability as an outage.
func TestStateDependentRetryBudgetIsBounded(t *testing.T) {
	state := NewEvidenceState()
	args := map[string]any{"operation": "open", "url": "http://127.0.0.1:8765/index.html"}
	signature := agent.CallSignature("browser_live", args)
	state.ObserveOutcome(stateDependentBrowserOutcome("open-0", args))

	for rearm := 1; rearm <= MaxStateDependentFailureRearms; rearm++ {
		state.ObserveOutcome(readinessProbeOutcome(fmt.Sprintf("probe-%d", rearm)))
		if _, refused := state.FailureState().Refusals[signature]; refused {
			t.Fatalf("rearm %d was refused before the retry executed", rearm)
		}
		state.ObserveOutcome(stateDependentBrowserOutcome(fmt.Sprintf("open-%d", rearm), args))
		if _, refused := state.FailureState().Refusals[signature]; !refused {
			t.Fatalf("identical retry %d was not refused after refailing", rearm)
		}
	}

	state.ObserveOutcome(readinessProbeOutcome("probe-final"))
	failures := state.FailureState()
	reason := failures.Refusals[signature]
	if reason == "" {
		t.Fatal("exhausted transient retry budget still allowed the identical call")
	}
	if !strings.Contains(reason, "transient retry budget is spent") {
		t.Fatalf("exhausted refusal did not name the spent transient budget: %q", reason)
	}
	if len(failures.Records) != 1 || failures.Records[0].Blocks() {
		t.Fatalf("records = %+v, want one non-blocking transient record", failures.Records)
	}
	if got := failures.Records[0].Failures; got != 1+MaxStateDependentFailureRearms {
		t.Fatalf("failure attempts = %d, want %d", got, 1+MaxStateDependentFailureRearms)
	}
}

// A passing verification of another obligation must not erase the bounded
// budget of a state-dependent failure. Otherwise the model alternates a
// passing verify with the identical failing browser open forever.
func TestSuccessfulVerificationDoesNotResetStateDependentBudget(t *testing.T) {
	state := NewEvidenceState()
	args := map[string]any{"operation": "open", "url": "http://127.0.0.1:8765/index.html"}
	signature := agent.CallSignature("browser_live", args)
	state.ObserveOutcome(stateDependentBrowserOutcome("open-0", args))

	for rearm := 1; rearm <= MaxStateDependentFailureRearms; rearm++ {
		state.ObserveOutcome(verifyPassTurn("verify-"+itoa(rearm), "go test ./...").Results[0])
		if _, refused := state.FailureState().Refusals[signature]; refused {
			t.Fatalf("passing verification refused rearm %d before the retry executed", rearm)
		}
		state.ObserveOutcome(stateDependentBrowserOutcome("open-"+itoa(rearm), args))
		if _, refused := state.FailureState().Refusals[signature]; !refused {
			t.Fatalf("identical retry %d was not refused after refailing", rearm)
		}
	}

	state.ObserveOutcome(verifyPassTurn("verify-final", "go test ./...").Results[0])
	failures := state.FailureState()
	if failures.Refusals[signature] == "" {
		t.Fatal("a passing verification reset the spent transient retry budget")
	}
	if len(failures.Records) != 1 || failures.Records[0].Resolved {
		t.Fatalf("records = %+v, want one unresolved state-dependent failure", failures.Records)
	}
	if got := failures.Records[0].StateRearms; got != MaxStateDependentFailureRearms {
		t.Fatalf("state re-arms = %d, want %d", got, MaxStateDependentFailureRearms)
	}
}

// readEvidenceForTest builds a real successful read outcome with the metadata
// the evidence model needs to attribute it.
func readEvidenceForTest(id, path, body string) agent.ToolOutcome {
	return agent.ToolOutcome{
		CallID: id, ToolName: "read", Args: map[string]any{"path": path},
		Result: agent.Result{Text: body, Details: map[string]any{
			"path": path, "totalLines": 1, "offset": 1, "limit": 2000,
		}},
	}
}

// A refused answer plan is control feedback, not a failed capability. The
// same plan call must be re-audited after new observations; otherwise the
// failure ledger blocks it with stale issues and the run cannot converge.
func TestAnswerPlanRefusalIsReauditableAfterObservations(t *testing.T) {
	state := NewEvidenceState()
	args := map[string]any{"claims": []any{"There are no Go test files."}}
	outcome := agent.ToolOutcome{
		CallID:   "plan-1",
		ToolName: agent.AnswerPlanToolName,
		Args:     args,
		Result: agent.Result{
			Text:         "answer plan refused: missing test inventory",
			IsError:      true,
			FailureClass: agent.ToolFailureAnswerPlan,
			Details: agent.AnswerPlanResult{
				Reviewed: true,
				Accepted: false,
			},
		},
	}
	state.ObserveOutcome(outcome)
	state.ObserveOutcome(agent.ToolOutcome{
		CallID:   "read-1",
		ToolName: "read",
		Args:     map[string]any{"path": "go.mod"},
		Result:   agent.Result{Text: "module example", Finished: true},
	})
	failures := state.FailureState()
	if len(failures.Records) != 0 {
		t.Fatalf("plan refusal entered the failure ledger: %+v", failures.Records)
	}
	if _, refused := failures.Refusals[agent.CallSignature(agent.AnswerPlanToolName, args)]; refused {
		t.Fatal("an identical plan call was refused instead of re-audited")
	}
}
