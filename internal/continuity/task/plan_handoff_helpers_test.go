package task

import "github.com/PizenLabs/ohgo/internal/control/cognition"

func cognitionTestEvidence() cognition.EvidenceState {
	return cognition.EvidenceState{Seq: 1, Items: []cognition.EvidenceItem{cognitionEvidenceItem("seed")}}
}

func cognitionEvidenceItem(id string) cognition.EvidenceItem {
	return cognition.EvidenceItem{ID: id, Status: cognition.StatusKnown, Digest: "digest-" + id, Seq: 1}
}
