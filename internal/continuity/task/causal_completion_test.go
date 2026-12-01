package task

import (
	"errors"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
)

func causalTaskTurns(diagnosed, recovered agent.TargetIdentity, withDiagnosis bool) []agent.Turn {
	var turns []agent.Turn
	if withDiagnosis {
		turns = append(turns, agent.Turn{Results: []agent.ToolOutcome{{
			CallID: "diagnose-1", ToolName: "verify",
			Result: agent.Result{
				Text:         "verification: FAIL; 657px gap",
				IsError:      true,
				Executes:     true,
				Finished:     true,
				FailureClass: agent.ToolFailureVerification,
				Diagnosis: &agent.VerificationEvidence{
					Command: "verify",
					Class:   agent.VerificationCoverage,
					Target:  diagnosed,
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
				Text:     "verification: PASS; covered",
				Executes: true,
				Finished: true,
				Verifies: true,
				Verification: &agent.VerificationEvidence{
					Command: "verify",
					Class:   agent.VerificationCoverage,
					Target:  recovered,
				},
			},
		}}},
	)
}

func causalTaskController(t *testing.T) (*Controller, workspace.IntentContract) {
	t.Helper()
	controller := NewController(NewStore(t.TempDir()), nil)
	intent := workspace.BuildIntentContract("Fix the gap in the carousel so it loops continuously.")
	if intent.Kind != workspace.ObjectiveMutation || !intent.DiagnosisRequired {
		t.Fatalf("intent = %+v, want a diagnosed mutation", intent)
	}
	if _, err := controller.Begin(intent, nil); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	return controller, intent
}

// The durable boundary records the diagnosis and recovery only when they name
// the same target, and the proof carries both identities.
func TestDurableCompletionRequiresSameTargetDiagnosis(t *testing.T) {
	controller, _ := causalTaskController(t)
	controller.ObserveTurns(causalTaskTurns(
		agent.TargetIdentity{Kind: "browser", Primary: ".track"},
		agent.TargetIdentity{Kind: "browser", Primary: ".track"},
		true,
	))
	completed, err := controller.CompleteWithEvidence(CompletionEvidence{Complete: true})
	if err != nil {
		t.Fatalf("CompleteWithEvidence: %v", err)
	}
	proof, ok := completed.CompletionProof()
	if !ok || len(proof.Diagnosed) != 1 || len(proof.Targets) != 1 ||
		proof.Diagnosed[0] != proof.Targets[0] {
		t.Fatalf("proof = %+v, want the same diagnosed and recovered target", proof)
	}
}

func TestDurableCompletionRefusesWrongOrMissingDiagnosis(t *testing.T) {
	cases := []struct {
		name      string
		diagnosed agent.TargetIdentity
		recovered agent.TargetIdentity
		diagnose  bool
	}{
		{
			name:      "wrong target",
			diagnosed: agent.TargetIdentity{Kind: "browser", Primary: ".ticker"},
			recovered: agent.TargetIdentity{Kind: "browser", Primary: ".track"},
			diagnose:  true,
		},
		{
			name:      "no reproduction",
			recovered: agent.TargetIdentity{Kind: "browser", Primary: ".track"},
			diagnose:  false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			controller, _ := causalTaskController(t)
			controller.ObserveTurns(causalTaskTurns(tc.diagnosed, tc.recovered, tc.diagnose))
			_, err := controller.CompleteWithEvidence(CompletionEvidence{Complete: true})
			if !errors.Is(err, ErrUnprovenCompletion) {
				t.Fatalf("completion error = %v, want ErrUnprovenCompletion", err)
			}
		})
	}
}

func TestDurableReferenceBindingIsRequiredAndRecorded(t *testing.T) {
	controller := NewController(NewStore(t.TempDir()), nil)
	intent := workspace.BuildIntentContract("Fix the gap in the carousel so it loops continuously. @reference.png")
	if intent.Kind != workspace.ObjectiveMutation || !intent.DiagnosisRequired {
		t.Fatalf("intent = %+v, want a diagnosed mutation", intent)
	}
	if _, err := controller.Begin(intent, nil); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	target := agent.TargetIdentity{Kind: "browser", Primary: ".track"}
	turns := []agent.Turn{
		{Results: []agent.ToolOutcome{{
			CallID: "diagnose-1", ToolName: "verify",
			Result: agent.Result{
				Text: "verification: FAIL", IsError: true, Executes: true, Finished: true,
				FailureClass: agent.ToolFailureVerification,
				Diagnosis: &agent.VerificationEvidence{
					Command: "verify", Class: agent.VerificationCoverage, Target: target,
					CandidateID: "target-projects", Reference: "reference.png",
				},
			},
		}}},
		{Results: []agent.ToolOutcome{{
			CallID: "write-1", ToolName: "write", Args: map[string]any{"path": "styles.css"},
			Result: agent.Result{Text: "wrote", Mutates: true, Details: map[string]any{
				"path": "styles.css", "bytes": 10, "diff": "changed",
			}},
		}}},
		{Results: []agent.ToolOutcome{{
			CallID: "verify-1", ToolName: "verify",
			Result: agent.Result{
				Text: "verification: PASS", Executes: true, Finished: true, Verifies: true,
				Verification: &agent.VerificationEvidence{
					Command: "verify", Class: agent.VerificationCoverage, Target: target,
					CandidateID: "target-projects", Reference: "reference.png",
				},
			},
		}}},
	}
	controller.ObserveTurns(turns)
	completed, err := controller.CompleteWithEvidence(CompletionEvidence{Complete: true})
	if err != nil {
		t.Fatalf("CompleteWithEvidence: %v", err)
	}
	proof, ok := completed.CompletionProof()
	if !ok || proof.CandidateID != "target-projects" || proof.Reference != "reference.png" {
		t.Fatalf("proof = %+v, want the reference binding", proof)
	}
}

func TestDurableReferenceBindingRejectsMissingBinding(t *testing.T) {
	controller := NewController(NewStore(t.TempDir()), nil)
	intent := workspace.BuildIntentContract("Fix the gap in the carousel so it loops continuously. @reference.png")
	if _, err := controller.Begin(intent, nil); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	target := agent.TargetIdentity{Kind: "browser", Primary: ".track"}
	controller.ObserveTurns([]agent.Turn{
		{Results: []agent.ToolOutcome{{
			CallID: "diagnose-1", ToolName: "verify",
			Result: agent.Result{Text: "fail", IsError: true, Executes: true, Finished: true,
				FailureClass: agent.ToolFailureVerification,
				Diagnosis:    &agent.VerificationEvidence{Command: "verify", Class: agent.VerificationCoverage, Target: target}},
		}}},
		{Results: []agent.ToolOutcome{{
			CallID: "write-1", ToolName: "write", Args: map[string]any{"path": "styles.css"},
			Result: agent.Result{Text: "wrote", Mutates: true, Details: map[string]any{
				"path": "styles.css", "bytes": 10, "diff": "changed",
			}},
		}}},
		{Results: []agent.ToolOutcome{{
			CallID: "verify-1", ToolName: "verify",
			Result: agent.Result{Text: "pass", Executes: true, Finished: true, Verifies: true,
				Verification: &agent.VerificationEvidence{Command: "verify", Class: agent.VerificationCoverage, Target: target}},
		}}},
	})
	if _, err := controller.CompleteWithEvidence(CompletionEvidence{Complete: true}); !errors.Is(err, ErrUnprovenCompletion) {
		t.Fatalf("completion error = %v, want ErrUnprovenCompletion", err)
	}
}
