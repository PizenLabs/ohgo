package task

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
)

func baselineTaskTurns(withBaseline bool) []agent.Turn {
	var turns []agent.Turn
	if withBaseline {
		turns = append(turns, agent.Turn{Results: []agent.ToolOutcome{{
			CallID: "baseline-1", ToolName: "verify",
			Result: agent.Result{
				Text:         "verification: FAIL; no movement",
				IsError:      true,
				Executes:     true,
				Finished:     true,
				FailureClass: agent.ToolFailureVerification,
				Diagnosis: &agent.VerificationEvidence{
					Command: "verify",
					Class:   agent.VerificationMotion,
					Target:  agent.TargetIdentity{Kind: "browser", Primary: ".projects__track"},
				},
			},
		}}})
	}
	return append(turns,
		agent.Turn{Results: []agent.ToolOutcome{{
			CallID: "write-1", ToolName: "write", Args: map[string]any{"path": "styles.css"},
			Result: agent.Result{Text: "wrote", Mutates: true, Details: map[string]any{
				"path": "styles.css", "bytes": 10, "diff": "changed",
			}},
		}}},
		agent.Turn{Results: []agent.ToolOutcome{{
			CallID: "verify-1", ToolName: "verify",
			Result: agent.Result{
				Text:     "verification: PASS; motion sampled",
				Executes: true,
				Finished: true,
				Verifies: true,
				Verification: &agent.VerificationEvidence{
					Command: "verify",
					Class:   agent.VerificationMotion,
					Target:  agent.TargetIdentity{Kind: "browser", Primary: ".projects__track"},
				},
			},
		}}},
	)
}

func baselineTaskController(t *testing.T) *Controller {
	t.Helper()
	controller := NewController(NewStore(t.TempDir()), nil)
	intent := workspace.BuildIntentContract("Add some smooth motion effects to the projects row.")
	if intent.Kind != workspace.ObjectiveMutation || !intent.BaselineRequired {
		t.Fatalf("intent = %+v, want an additive behavioral mutation", intent)
	}
	if _, err := controller.Begin(intent, nil); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	return controller
}

// The durable boundary must apply the same causality as the run evaluator: a
// post-change motion sample cannot prove that the requested motion was added.
func TestDurableCompletionRequiresBaselineForAnAddition(t *testing.T) {
	controller := baselineTaskController(t)
	controller.ObserveTurns(baselineTaskTurns(false))
	_, err := controller.CompleteWithEvidence(CompletionEvidence{Complete: true})
	if err == nil {
		t.Fatal("an addition without a pre-change baseline completed")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "preceded the change") {
		t.Fatalf("error = %q, want the missing baseline named", err)
	}

	controller = baselineTaskController(t)
	controller.ObserveTurns(baselineTaskTurns(true))
	if _, err := controller.CompleteWithEvidence(CompletionEvidence{Complete: true}); err != nil {
		t.Fatalf("a baseline and recovery on the same target did not complete: %v", err)
	}
}
