package cognition

import (
	"slices"
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// A multi-file approved plan must stay in implementation (StageAct) until all
// its planned paths have changed. Entering verification after the first write
// let the bounded verification window close the task while later planned files
// were still unwritten.
func TestPlannedFilesKeepImplementationOpenBeforeVerification(t *testing.T) {
	shape := BuildShape(contract.IntentContract{
		Objective:    "implement the approved plan",
		Kind:         contract.ObjectiveMutation,
		PlannedFiles: []string{"src/a.js", "src/b.js"},
		Verification: []contract.VerificationRequirement{{Kind: contract.VerifyAny}},
	}, ShapeParams{Authority: "build"})
	// Isolate the planned-file stage transition; repository overview is
	// satisfied by the real host probe before the first model turn.
	shape.RequiredKnowledge = nil

	evidence := NewEvidenceState()
	evidence.ObserveOutcome(writeEvidence("write-a", "src/a.js"))
	execution := ExecutionFromEvidence(evidence)
	suff := EvaluateSufficiency(shape, evidence, execution, false)
	if suff.Stage != StageAct {
		t.Fatalf("stage after first planned file = %s, want %s (missing %v)", suff.Stage, StageAct, suff.Missing)
	}
	if !slices.Contains(suff.Missing, "plan_file:src/b.js") {
		t.Fatalf("missing = %v, want plan_file:src/b.js", suff.Missing)
	}

	evidence.ObserveOutcome(writeEvidence("write-b", "src/b.js"))
	execution = ExecutionFromEvidence(evidence)
	suff = EvaluateSufficiency(shape, evidence, execution, false)
	if suff.Stage != StageVerify {
		t.Fatalf("stage after all planned files = %s, want %s (missing %v)", suff.Stage, StageVerify, suff.Missing)
	}
	if slices.Contains(suff.Missing, "plan_file:src/a.js") || slices.Contains(suff.Missing, "plan_file:src/b.js") {
		t.Fatalf("missing = %v, want no unfinished planned files", suff.Missing)
	}
}
