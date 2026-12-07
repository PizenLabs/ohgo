package cognition

import (
	"slices"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
)

func reworkShape(authority string) TaskShape {
	return BuildShape(contract.IntentContract{
		Objective: "Edit note.txt to say hello",
		Kind:      contract.ObjectiveMutation,
		Targets:   []contract.Target{{Kind: contract.TargetPath, Value: "note.txt"}},
		Verification: []contract.VerificationRequirement{{
			Kind: contract.VerifyAny,
		}},
	}, ShapeParams{Authority: authority})
}

func verifiedThenReworked() *EvidenceState {
	state := NewEvidenceState()
	state.Seq = 2
	state.Items = []EvidenceItem{
		{
			ID: "mutation:note.txt", Status: StatusKnown, Retention: RetentionExact,
			Provenance: ProvenanceObservation, Summary: "wrote note.txt",
			Source: Source{Path: "note.txt"}, Seq: 1,
		},
		{
			ID: "verification:note.txt", Status: StatusKnown, Retention: RetentionExact,
			Provenance: ProvenanceObservation, Summary: "test -f note.txt passed",
			Source: Source{Tool: "verify", Check: string(contract.CheckAny), Class: "STATIC"},
			Seq:    2, Executed: true,
		},
	}
	state.RecordRework("fix it", 2, false, contract.ObserveBehavioral)
	return state
}

// A correction asks for work after the previous change. The change and its
// check stay in the ledger, but they cannot complete the new request: the
// next projection must offer the change surface again.
func TestReworkSupersedesTheVerifiedChange(t *testing.T) {
	shape := reworkShape("build")
	state := verifiedThenReworked()
	if !state.ReworkOpen() {
		t.Fatal("the rework boundary is already closed")
	}
	execution := ExecutionFromEvidence(state)
	if execution.Mutated || execution.VerifiedAfterMutation {
		t.Fatalf("execution = %+v, want the prior completed change superseded", execution)
	}
	suff := EvaluateSufficiency(shape, state, execution, false)
	if suff.Stage != StageAct {
		t.Fatalf("stage = %s (%v), want act after a rework", suff.Stage, suff.Reasons)
	}
	set := Candidates(shape, state, execution, conflictTools(), RepositoryFacts{}, suff)
	names := toolNames(set.Tools)
	if !slices.Contains(names, "write") || !slices.Contains(names, "edit") {
		t.Fatalf("tools = %v, want the reopened change surface", names)
	}
}

// A change after the rework is the new work. It closes the boundary and owes
// its own verification instead of inheriting the earlier check.
func TestANewChangeClosesTheReworkAndOwesVerification(t *testing.T) {
	shape := reworkShape("build")
	state := verifiedThenReworked()
	state.Seq = 3
	state.Items = append(state.Items, EvidenceItem{
		ID: "mutation:note.txt:2", Status: StatusKnown, Retention: RetentionExact,
		Provenance: ProvenanceObservation, Summary: "rewrote note.txt",
		Source: Source{Path: "note.txt"}, Seq: 3,
	})
	if state.ReworkOpen() {
		t.Fatal("a later change did not close the rework")
	}
	execution := ExecutionFromEvidence(state)
	if !execution.Mutated || execution.VerifiedAfterMutation {
		t.Fatalf("execution = %+v, want the new change pending verification", execution)
	}
	suff := EvaluateSufficiency(shape, state, execution, false)
	if suff.Stage != StageVerify {
		t.Fatalf("stage = %s (%v), want verify after the new change", suff.Stage, suff.Reasons)
	}
	names := toolNames(Candidates(shape, state, execution, conflictTools(), RepositoryFacts{}, suff).Tools)
	if !slices.Contains(names, "verify") {
		t.Fatalf("tools = %v, want the check surface", names)
	}
}

// The rework boundary reopens work; it never widens authority. Under a
// read-only authority the mutation surface stays withheld.
func TestReworkDoesNotWidenReadOnlyAuthority(t *testing.T) {
	shape := reworkShape("ask")
	state := verifiedThenReworked()
	execution := ExecutionFromEvidence(state)
	suff := EvaluateSufficiency(shape, state, execution, false)
	names := toolNames(Candidates(shape, state, execution, conflictTools(), RepositoryFacts{}, suff).Tools)
	for _, withheld := range []string{"write", "edit", "bash"} {
		if slices.Contains(names, withheld) {
			t.Fatalf("rework granted %s under ASK: %v", withheld, names)
		}
	}
}

// A layout correction names a rendered-geometry behavior. A static command or
// source check establishes that the files exist, not where the regions sit, so
// it cannot complete the corrected objective.
func TestLayoutCorrectionRequiresARenderedObservation(t *testing.T) {
	intent := workspace.BuildIntentContract("however, it is still asymmetrical, please help me adjust the layout")
	if intent.Kind != contract.ObjectiveMutation {
		t.Fatalf("correction contract = %+v, want mutation", intent)
	}
	shape := BuildShape(intent, ShapeParams{Authority: "build"})
	state := NewEvidenceState()
	state.Seq = 2
	state.Items = []EvidenceItem{
		{
			ID: "file:styles.css", Status: StatusKnown, Retention: RetentionExact,
			Provenance: ProvenanceObservation, Value: ":root { --page: 1200px; }",
			Summary: "read styles.css", Source: Source{Path: "styles.css", Tool: "read"},
		},
		{
			ID: "mutation:styles.css", Status: StatusKnown, Retention: RetentionExact,
			Provenance: ProvenanceObservation, Summary: "rewrote the footer grid",
			Source: Source{Path: "styles.css"}, Seq: 1,
		},
		{
			ID: "verification:styles.css", Status: StatusKnown, Retention: RetentionExact,
			Provenance: ProvenanceObservation, Summary: "test -f index.html passed",
			Source: Source{Tool: "verify", Check: string(contract.CheckAny), Class: string(agent.VerificationStatic)},
			Seq:    2, Executed: true,
		},
	}
	execution := ExecutionFromEvidence(state)
	suff := EvaluateSufficiency(shape, state, execution, false)
	if suff.Stage != StageVerify || !slices.Contains(suff.Missing, "verification:behavioral") {
		t.Fatalf("verdict = %s/%s missing=%v, want the rendered-geometry check", suff.Stage, suff.Kind, suff.Missing)
	}

	state.Seq = 3
	state.Items = append(state.Items, EvidenceItem{
		ID: "verification:geometry", Status: StatusKnown, Retention: RetentionExact,
		Provenance: ProvenanceObservation, Summary: "7 geometry attributes passed",
		Source: Source{Tool: "verify", Check: string(contract.CheckAny), Class: string(agent.VerificationBehavioral)},
		Seq:    3, Executed: true,
	})
	execution = ExecutionFromEvidence(state)
	suff = EvaluateSufficiency(shape, state, execution, false)
	if suff.Stage != StageComplete {
		t.Fatalf("verdict = %s/%s missing=%v, want complete after the rendered observation",
			suff.Stage, suff.Kind, suff.Missing)
	}
}
