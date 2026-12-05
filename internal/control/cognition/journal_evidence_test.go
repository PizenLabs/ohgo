package cognition

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// A verify batch can open the journal before a baseline even though it does
// not change anything. The later explicit edit must keep its observation
// order; otherwise the journal moves the mutation before the baseline and the
// run reports an unattributable addition.
func TestJournalDoesNotMoveAnExplicitMutationBeforeTheBaseline(t *testing.T) {
	state := NewEvidenceState()
	state.ObserveOutcome(agent.ToolOutcome{
		ToolName: "verify",
		Result: agent.Result{
			Text:         "verification: FAIL; no animation",
			IsError:      true,
			FailureClass: agent.ToolFailureVerification,
			Diagnosis: &agent.VerificationEvidence{
				Class:  agent.VerificationMotion,
				Target: agent.TargetIdentity{Kind: "browser", Primary: ".hero__title-accent"},
			},
		},
	})
	state.ObserveOutcome(agent.ToolOutcome{
		ToolName: "edit",
		Args:     map[string]any{"path": "styles.css"},
		Result:   agent.Result{Mutates: true, AffectedPaths: []string{"styles.css"}},
	})
	state.ObserveJournal(agent.MutationProvenance{
		Captured: true,
		Changes:  []agent.MutationChange{{Path: "styles.css"}},
	}, 0)

	for _, item := range state.Items {
		if item.ID == "mutation:journal:styles.css" {
			t.Fatalf("journal overrode an explicit mutation at seq %d", item.Seq)
		}
	}
	execution := ExecutionFromEvidence(state)
	if !execution.DiagnosedClassBeforeMutation(agent.VerificationMotion) {
		t.Fatalf("baseline was ordered after the mutation: %+v", execution)
	}
	if execution.FirstMutation < 2 {
		t.Fatalf("first mutation = %d, want >= 2", execution.FirstMutation)
	}
}

// The same evidence shape without the explicit edit keeps the journal's
// boundary position: an opaque change whose path no tool named is still
// attributed to the batch that opened the boundary.
func TestJournalPositionRemainsForAnOpaqueMutation(t *testing.T) {
	state := NewEvidenceState()
	state.ObserveJournal(agent.MutationProvenance{
		Captured: true,
		Changes:  []agent.MutationChange{{Path: "generated.css"}},
	}, 7)
	for _, item := range state.Items {
		if item.ID == "mutation:journal:generated.css" && item.Seq != 7 {
			t.Fatalf("journal mutation seq = %d, want 7", item.Seq)
		}
	}
}

func TestDiagnosisBeforeJournalMutationSatisfiesBaseline(t *testing.T) {
	shape := BuildShape(contract.IntentContract{
		Objective:           "add smooth motion",
		Kind:                contract.ObjectiveMutation,
		BehavioralObjective: true,
		BaselineRequired:    true,
		Verification: []contract.VerificationRequirement{{
			Kind:        contract.VerifyAny,
			Observation: contract.ObserveMotion,
		}},
	}, ShapeParams{Authority: "build"})
	state := NewEvidenceState()
	state.ObserveOutcome(agent.ToolOutcome{
		ToolName: "verify",
		Result: agent.Result{
			Text:         "verification: FAIL; no animation",
			IsError:      true,
			FailureClass: agent.ToolFailureVerification,
			Diagnosis: &agent.VerificationEvidence{
				Class:  agent.VerificationMotion,
				Target: agent.TargetIdentity{Kind: "browser", Primary: ".accent"},
			},
		},
	})
	state.ObserveOutcome(agent.ToolOutcome{
		ToolName: "edit",
		Args:     map[string]any{"path": "styles.css"},
		Result:   agent.Result{Mutates: true, AffectedPaths: []string{"styles.css"}},
	})
	state.ObserveJournal(agent.MutationProvenance{
		Captured: true,
		Changes:  []agent.MutationChange{{Path: "styles.css"}},
	}, 0)
	suff := EvaluateSufficiency(shape, state, ExecutionFromEvidence(state), false)
	if suff.Kind == BlockProgressStalled && strings.Contains(strings.Join(suff.Reasons, " "), "before the target") {
		t.Fatalf("baseline was treated as post-change: %+v", suff)
	}
}

// Older evidence can already contain an early journal item beside a later
// explicit mutation. Reconstruction must prefer the explicit observation so a
// resumed task does not repeat the false baseline order.
func TestExecutionFromEvidenceIgnoresStaleJournalBesideExplicitMutation(t *testing.T) {
	state := NewEvidenceState()
	state.ObserveOutcome(agent.ToolOutcome{
		ToolName: "verify",
		Result: agent.Result{
			Text:         "verification: FAIL; no animation",
			IsError:      true,
			FailureClass: agent.ToolFailureVerification,
			Diagnosis: &agent.VerificationEvidence{
				Class:  agent.VerificationMotion,
				Target: agent.TargetIdentity{Kind: "browser", Primary: ".accent"},
			},
		},
	})
	state.ObserveOutcome(agent.ToolOutcome{
		ToolName: "edit",
		Args:     map[string]any{"path": "styles.css"},
		Result:   agent.Result{Mutates: true, AffectedPaths: []string{"styles.css"}},
	})
	state.Items = append(state.Items, EvidenceItem{
		ID: "mutation:journal:styles.css", Status: StatusKnown,
		Source: Source{Tool: "edit-journal", Path: "styles.css"}, Seq: 0,
	})
	execution := ExecutionFromEvidence(state)
	if !execution.DiagnosedClassBeforeMutation(agent.VerificationMotion) {
		t.Fatalf("stale journal moved the mutation before the baseline: %+v", execution)
	}
}
