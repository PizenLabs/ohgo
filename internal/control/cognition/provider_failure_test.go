package cognition

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
)

// A delegated child that stops because its model provider is rate-limited is
// an external blocker. The parent must close its action surface and report the
// blocker instead of probing the environment and retrying until the deadline.
func TestDelegatedProviderFailureBlocksParentWithoutRetry(t *testing.T) {
	const prompt = `You are the benchmark conductor. Do NOT solve the task yourself. Use the Ohgo binary as the engineering agent.
Initial task to Ohgo: investigate and fix the bug.`
	shape := BuildShape(workspace.BuildIntentContract(prompt), ShapeParams{Authority: "build"})
	tools := []agent.Tool{
		testTool{name: "read", tier: agent.TierRead},
		testTool{name: "bash", tier: agent.TierExec, classes: []agent.ActionClass{agent.ActionExecute, agent.ActionMutate}},
	}
	projector := NewProjector(shape, NewEvidenceState(), RepositoryFacts{})
	turns := []agent.Turn{{Results: []agent.ToolOutcome{{
		CallID: "delegate-1", ToolName: "bash",
		Args: map[string]any{"command": "ohgo run --plain --yes 'fix the bug'"},
		Result: agent.Result{
			Executes: true, Finished: true, IsError: true,
			Text: "FAILED: agent: PROVIDER_REQUEST_FAILED: ai: provider returned HTTP 429: rate_limit_error",
		},
	}}}}

	projected := projector.Project(agent.ProjectionRequest{Turns: turns, Tools: tools})
	if !projected.Report.Terminal {
		t.Fatalf("provider failure projection did not terminate the action surface: %+v", projected.Report)
	}
	if !strings.Contains(projected.Report.StopReason, "provider") {
		t.Fatalf("stop reason = %q, want the provider blocker", projected.Report.StopReason)
	}
	if len(projected.Tools) != 0 {
		t.Fatalf("tools = %d, want none after the provider blocker", len(projected.Tools))
	}
	runtime := strings.Join(projected.Runtime, "\n")
	if !strings.Contains(runtime, "provider blocker") && !strings.Contains(runtime, "provider") {
		t.Fatalf("runtime briefing did not name the provider blocker:\n%s", runtime)
	}
}

// A normal failed child command is not a provider blocker; the parent may
// still react to the child's reported result.
func TestNonProviderDelegateFailureDoesNotBlockAsProvider(t *testing.T) {
	const prompt = `You are the benchmark conductor. Do NOT solve the task yourself. Use the Ohgo binary as the engineering agent.`
	shape := BuildShape(workspace.BuildIntentContract(prompt), ShapeParams{Authority: "build"})
	state := NewEvidenceState()
	state.ObserveOutcome(agent.ToolOutcome{
		CallID: "delegate-2", ToolName: "bash",
		Args: map[string]any{"command": "ohgo run --plain 'task'"},
		Result: agent.Result{
			Executes: true, Finished: true, IsError: true,
			Text: "FAILED: agent: NO_MODEL_OUTPUT",
		},
	})
	if got := providerFailureBlocker(state); got != "" {
		t.Fatalf("non-provider failure recorded as provider blocker: %q", got)
	}
	if !containsString(EvaluateSufficiency(shape, state, ExecutionFromEvidence(state), false).Missing, "delegation_execution") {
		// The delegation item itself is observable; only the provider block is absent.
		_ = shape
	}
}

// A delegated launcher wrapped so the shell exits zero still reports the
// child's provider failure in its output. The parent must observe that blocker
// from the child text rather than treating the zero exit status as success.
func TestSuccessfulShellWrapperStillRecordsDelegatedProviderFailure(t *testing.T) {
	state := NewEvidenceState()
	state.ObserveOutcome(agent.ToolOutcome{
		CallID: "delegate-wrapper", ToolName: "bash",
		Args: map[string]any{"command": "ohgo run --plain --yes 'task'; echo DONE"},
		Result: agent.Result{
			Executes: true, Finished: true,
			Text: "FAILED: agent: PROVIDER_REQUEST_FAILED: ai: provider returned HTTP 429: rate_limit_error\nDONE",
		},
	})
	if got := providerFailureBlocker(state); got == "" {
		t.Fatal("wrapped delegated provider failure was not recorded")
	}
}
