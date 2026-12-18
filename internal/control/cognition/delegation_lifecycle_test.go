package cognition

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
)

const conductorAcceptancePrompt = `You are the benchmark conductor. Do NOT solve the task yourself. Use the Ohgo binary as the engineering agent.
Initial task to Ohgo: investigate, fix the bug, and verify the fix.`

func conductorShape() TaskShape {
	return BuildShape(workspace.BuildIntentContract(conductorAcceptancePrompt), ShapeParams{Authority: "build"})
}

func delegationHistoryString(history []DelegationPhase) string {
	parts := make([]string, 0, len(history))
	for _, phase := range history {
		parts = append(parts, string(phase))
	}
	return strings.Join(parts, ",")
}

func completedDelegatedResult() contract.DelegatedResult {
	return contract.DelegatedResult{
		Schema: contract.DelegatedResultSchema, State: "COMPLETED", OK: true,
		Mutated: true, Verified: true, Turns: 4, ToolCalls: 3,
	}
}

func delegatingOutcome(command string, result agent.Result) agent.ToolOutcome {
	return agent.ToolOutcome{
		CallID:   "delegate-call",
		ToolName: "bash",
		Args:     map[string]any{"command": command},
		Result:   result,
	}
}

// A delegated child that launches, executes, and reports a completed
// structured result must walk the full truthful lifecycle. NOT_LAUNCHED is
// implicit until observed; every later phase comes from the child's outcome.
func TestDelegationLifecycleSuccessChain(t *testing.T) {
	state := NewEvidenceState()
	if got := DelegationLifecycle(state); got != DelegationNotLaunched {
		t.Fatalf("initial phase = %s, want NOT_LAUNCHED", got)
	}
	if delegationObserved(state) {
		t.Fatal("an unlaunched delegation was reported as observed")
	}
	state.ObserveOutcome(delegatingOutcome("ohgo run --plain 'fix the bug'", agent.Result{
		Executes: true, Finished: true, Text: "COMPLETED\nfixed and verified",
		Details: map[string]any{"delegated_result": completedDelegatedResult()},
	}))
	if got := delegationHistoryString(DelegationHistory(state)); got != "NOT_LAUNCHED,LAUNCH_REQUESTED,LAUNCHED,EXECUTING,COMPLETED" {
		t.Fatalf("history = %s", got)
	}
	if !delegationObserved(state) || !delegationCompleted(state) {
		t.Fatal("completed delegation was not recorded as observed and completed")
	}
	if !state.Delegation.StructuredResult || !state.Delegation.Mutated || !state.Delegation.Verified {
		t.Fatalf("structured child evidence was not retained: %+v", state.Delegation)
	}
}

// Refused or unstarted launches fail at the launch boundary and remain
// unobserved; a child that actually starts and then fails is observed and
// must never be described as never launched.
func TestDelegationLifecycleFailurePaths(t *testing.T) {
	t.Run("launch refused", func(t *testing.T) {
		state := NewEvidenceState()
		state.ObserveOutcome(delegatingOutcome("ohgo run --plain 'fix the bug'", agent.Result{
			Text: "approval declined", IsError: true, Refused: true,
		}))
		if got := delegationHistoryString(DelegationHistory(state)); got != "NOT_LAUNCHED,LAUNCH_REQUESTED,FAILED" {
			t.Fatalf("history = %s", got)
		}
		if delegationObserved(state) {
			t.Fatal("a refused launch was recorded as an observed launch")
		}
	})

	t.Run("launch failed before process start", func(t *testing.T) {
		state := NewEvidenceState()
		state.ObserveOutcome(delegatingOutcome("ohgo run --plain 'fix the bug'", agent.Result{
			Text: "ohgo: command not found", IsError: true, Executes: false, Finished: false,
		}))
		if got := delegationHistoryString(DelegationHistory(state)); got != "NOT_LAUNCHED,LAUNCH_REQUESTED,FAILED" {
			t.Fatalf("history = %s", got)
		}
		if delegationObserved(state) {
			t.Fatal("a process that never started was recorded as observed")
		}
	})

	t.Run("child started then failed", func(t *testing.T) {
		state := NewEvidenceState()
		state.ObserveOutcome(delegatingOutcome("ohgo run --plain 'fix the bug'", agent.Result{
			Executes: true, Finished: true, IsError: true,
			Text: "FAILED: agent: NO_MODEL_OUTPUT",
		}))
		if got := delegationHistoryString(DelegationHistory(state)); got != "NOT_LAUNCHED,LAUNCH_REQUESTED,LAUNCHED,EXECUTING,FAILED" {
			t.Fatalf("history = %s", got)
		}
		if !delegationObserved(state) || delegationCompleted(state) {
			t.Fatalf("failed child observed=%v completed=%v, want observed and not completed",
				delegationObserved(state), delegationCompleted(state))
		}
		projector := NewProjector(conductorShape(), NewEvidenceState(), RepositoryFacts{})
		projected := projector.Project(agent.ProjectionRequest{
			Turns: []agent.Turn{{Results: []agent.ToolOutcome{delegatingOutcome("ohgo run --plain 'fix the bug'", agent.Result{
				Executes: true, Finished: true, IsError: true, Text: "FAILED: agent: NO_MODEL_OUTPUT",
			})}}},
		})
		joined := strings.Join(projected.Runtime, "\n") + " " + projected.Report.StopReason
		if strings.Contains(joined, "has not been launched") {
			t.Fatalf("a started-and-failed child was reported as never launched: %s", joined)
		}
		if !containsString(projected.Report.Missing, "delegation_completion") {
			t.Fatalf("missing = %v, want delegation_completion", projected.Report.Missing)
		}
	})

	t.Run("executing child blocked by provider", func(t *testing.T) {
		state := NewEvidenceState()
		state.ObserveOutcome(delegatingOutcome("ohgo run --plain 'fix the bug'", agent.Result{
			Executes: true, Finished: true, IsError: true,
			Text: "FAILED: agent: PROVIDER_REQUEST_FAILED: ai: provider returned HTTP 429: rate_limit_error",
			Details: map[string]any{"delegated_result": contract.DelegatedResult{
				Schema: contract.DelegatedResultSchema, State: "NEEDS_REVIEW",
				ProviderFailure: true, ProviderFailureReason: "provider rate limited",
				Reason: "PROVIDER_REQUEST_FAILED: HTTP 429",
			}},
		}))
		if got := delegationHistoryString(DelegationHistory(state)); got != "NOT_LAUNCHED,LAUNCH_REQUESTED,LAUNCHED,EXECUTING,BLOCKED" {
			t.Fatalf("history = %s", got)
		}
		if !delegationObserved(state) || delegationCompleted(state) {
			t.Fatal("provider-blocked child must be observed but not completed")
		}
		if providerFailureBlocker(state) == "" {
			t.Fatal("provider failure evidence was not retained")
		}
		projector := NewProjector(conductorShape(), state, RepositoryFacts{})
		projected := projector.Project(agent.ProjectionRequest{})
		if projected.Report.Stage != string(StageBlocked) || !projected.Report.Terminal {
			t.Fatalf("provider-blocked projection stage=%q terminal=%v, want BLOCKED/terminal",
				projected.Report.Stage, projected.Report.Terminal)
		}
		if len(projected.Tools) != 0 {
			t.Fatalf("tools = %d, want none after provider blocker", len(projected.Tools))
		}
	})

	t.Run("background launched then failed from launched", func(t *testing.T) {
		state := NewEvidenceState()
		spawn := agent.ToolOutcome{
			CallID: "bg-delegate", ToolName: "bash",
			Args: map[string]any{"command": "ohgo run --plain 'fix the bug'", "background": true},
			Result: agent.Result{
				Executes: true, Finished: false,
				Text:    "$ ohgo run --plain 'fix the bug'\n\n[background job job-1 started]",
				Details: map[string]any{"job": "job-1", "command": "ohgo run --plain 'fix the bug'"},
			},
		}
		state.ObserveOutcome(spawn)
		if got := delegationHistoryString(DelegationHistory(state)); got != "NOT_LAUNCHED,LAUNCH_REQUESTED,LAUNCHED" {
			t.Fatalf("spawn history = %s", got)
		}
		if !delegationObserved(state) || delegationCompleted(state) {
			t.Fatal("background spawn must be observed and not completed")
		}
		state.ObserveOutcome(agent.ToolOutcome{
			CallID: "wait-delegate", ToolName: "wait",
			Args: map[string]any{"jobId": "job-1"},
			Result: agent.Result{
				Executes: true, Finished: true, IsError: true,
				Text: "[job job-1 finished, exit code 1]",
				Details: map[string]any{"job": "job-1", "done": true, "exitCode": 1,
					"command": "ohgo run --plain 'fix the bug'"},
			},
		})
		if got := delegationHistoryString(DelegationHistory(state)); got != "NOT_LAUNCHED,LAUNCH_REQUESTED,LAUNCHED,FAILED" {
			t.Fatalf("failed wait history = %s", got)
		}
		if !delegationObserved(state) || delegationCompleted(state) {
			t.Fatal("failed background child must stay observed and not completed")
		}
	})

	t.Run("background launched then executing then failed", func(t *testing.T) {
		state := NewEvidenceState()
		spawn := agent.ToolOutcome{
			CallID: "bg-delegate", ToolName: "bash",
			Args: map[string]any{"command": "ohgo run --plain 'fix the bug'", "background": true},
			Result: agent.Result{
				Executes: true, Finished: false, Text: "[background job job-2 started]",
				Details: map[string]any{"job": "job-2", "command": "ohgo run --plain 'fix the bug'"},
			},
		}
		state.ObserveOutcome(spawn)
		state.ObserveOutcome(agent.ToolOutcome{
			CallID: "wait-running", ToolName: "wait",
			Result: agent.Result{
				Text:    "[job job-2 still running]",
				Details: map[string]any{"job": "job-2", "done": false, "command": "ohgo run --plain 'fix the bug'"},
			},
		})
		if got := delegationHistoryString(DelegationHistory(state)); got != "NOT_LAUNCHED,LAUNCH_REQUESTED,LAUNCHED,EXECUTING" {
			t.Fatalf("running wait history = %s", got)
		}
		state.ObserveOutcome(agent.ToolOutcome{
			CallID: "wait-failed", ToolName: "wait",
			Result: agent.Result{
				Executes: true, Finished: true, IsError: true,
				Text: "[job job-2 finished, exit code 1]",
				Details: map[string]any{"job": "job-2", "done": true, "exitCode": 1,
					"command": "ohgo run --plain 'fix the bug'"},
			},
		})
		if got := delegationHistoryString(DelegationHistory(state)); got != "NOT_LAUNCHED,LAUNCH_REQUESTED,LAUNCHED,EXECUTING,FAILED" {
			t.Fatalf("executing failure history = %s", got)
		}
	})
}

// The child's task wording begins with "Investigate", but it also requires an
// implementation. Under BUILD the child's execution contract must keep its
// mutation and execution authority instead of being downgraded to FUZZ-only.
func TestDelegatedChildPromptKeepsExecutionAuthority(t *testing.T) {
	const benchmarkChildPrompt = `Repository: https://github.com/gotify/server

Investigate this repository as a real software-engineering task. First understand the project structure, architecture, development workflow, testing conventions, and relevant constraints. Then identify an appropriate open bug/issue in the repository, read and understand the issue and its surrounding context, inspect the relevant implementation, and determine whether the reported problem can be reproduced. If the issue is suitable for this benchmark, proceed to diagnose the root cause, implement a minimal and idiomatic fix, add or update regression coverage as appropriate, and verify the result thoroughly. At the end, provide a concise summary of the issue, root cause, changes, tests, verification evidence, and any remaining uncertainty.`

	requirement := workspace.AnalyzeRequest(benchmarkChildPrompt)
	if requirement.Capability == workspace.CapabilityRead {
		t.Fatalf("child execution request downgraded to read: %+v", requirement)
	}
	decision := workspace.DecideTransition(workspace.Build, workspace.ContractFor(workspace.Build), requirement)
	if decision.Automatic() && decision.Target == workspace.Fuzz {
		t.Fatalf("child execution request was automatically downgraded to FUZZ: %+v", decision)
	}
	if decision.Target != workspace.Build {
		t.Fatalf("child decision target = %s, want BUILD", decision.Target)
	}
	intent := workspace.BuildIntentContract(benchmarkChildPrompt)
	if intent.Kind == contract.ObjectiveInformational {
		t.Fatalf("child execution contract became informational: %+v", intent)
	}
	shape := BuildShape(intent, ShapeParams{Authority: "build"})
	if !shape.Mutation.Allowed {
		t.Fatalf("child BUILD shape forbids mutation: %+v", shape.Mutation)
	}
	if !shape.NeedsExecution {
		t.Fatal("child BUILD shape lost execution")
	}
	if hasConstraint(shape.Constraints, "delegation_required") {
		t.Fatalf("child was misclassified as a conductor: constraints=%v", shape.Constraints)
	}
}

// A delegated launcher wrapped in a successful shell command still cannot
// launder a provider failure: the text fallback records the blocker and blocks
// the parent action surface.
func TestWrappedDelegationProviderFailureBlocksEvenWhenShellExitsZero(t *testing.T) {
	state := NewEvidenceState()
	state.ObserveOutcome(delegatingOutcome("ohgo run --plain 'fix the bug'; echo DONE", agent.Result{
		Executes: true, Finished: true,
		Text: "FAILED: agent: PROVIDER_REQUEST_FAILED: ai: provider returned HTTP 429: rate_limit_error\nDONE",
	}))
	if got := delegationHistoryString(DelegationHistory(state)); got != "NOT_LAUNCHED,LAUNCH_REQUESTED,LAUNCHED,EXECUTING,BLOCKED" {
		t.Fatalf("wrapper provider failure history = %s", got)
	}
	if !delegationObserved(state) || delegationCompleted(state) {
		t.Fatal("wrapper provider failure must be observed and blocked, not completed")
	}
	if providerFailureBlocker(state) == "" {
		t.Fatal("wrapped provider failure was not recorded")
	}
	projector := NewProjector(conductorShape(), state, RepositoryFacts{})
	projected := projector.Project(agent.ProjectionRequest{})
	if projected.Report.Stage != string(StageBlocked) {
		t.Fatalf("stage = %q, want BLOCKED", projected.Report.Stage)
	}
	if len(projected.Tools) != 0 {
		t.Fatalf("tools = %d, want none after wrapper provider blocker", len(projected.Tools))
	}
}
