package cognition

import (
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
)

// A journal diff is recorded at the end of the run, but it belongs to the
// first mutating batch. An older checkpoint's turn-prefix position can precede
// the baseline diagnosis that actually preceded the mutation; the journal must
// not re-order that baseline after the change.
func TestJournalEvidenceIsOrderedAfterAPrecedingDiagnosis(t *testing.T) {
	state := NewEvidenceState()
	state.upsert(EvidenceItem{
		ID:  "diagnosis:baseline",
		Seq: 3,
		Source: Source{
			Tool:   "verify",
			Class:  "MOTION",
			Target: "browser\x00motion\x00.brand__accent\x001280x800",
		},
		Summary: "diagnosis MOTION browser .brand__accent",
	})
	state.upsert(EvidenceItem{ID: "mutation:rgba", Seq: 4, Summary: "changed rgba"})
	state.Seq = 4

	state.ObserveJournal(agent.MutationProvenance{
		Captured: true,
		Changes:  []agent.MutationChange{{Path: "styles.css"}},
	}, 2)

	seq := 0
	for _, item := range state.Items {
		if item.ID == "mutation:journal:styles.css" {
			seq = item.Seq
		}
	}
	if seq != 4 {
		t.Fatalf("journal item seq = %d, want 4 (the explicit mutation batch, after the seq-3 diagnosis)", seq)
	}
}

// A checkpoint written before the fix can already contain the inverted order.
// Normalize repairs it on restore rather than asking the user to start over.
func TestNormalizeRepairsAPersistedJournalOrder(t *testing.T) {
	state := NewEvidenceState()
	state.Items = []EvidenceItem{
		{ID: "mutation:journal:styles.css", Seq: 2, Summary: "changed styles.css"},
		{ID: "diagnosis:baseline", Seq: 3, Source: Source{Class: "MOTION"}, Summary: "diagnosis"},
		{ID: "mutation:rgba", Seq: 4, Summary: "changed rgba"},
	}
	state.Normalize()
	if got := state.Items[0].Seq; got != 4 {
		t.Fatalf("normalized journal seq = %d, want 4", got)
	}
}
