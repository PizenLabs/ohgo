package task

import "github.com/PizenLabs/ohgo/internal/agent"

// Resolution classifies the task's current outcome for operator presentation.
//
// It derives from durable proof/conclusion state: a proven completion is
// RESOLVED, a completed-limited or verified-but-unpublished result is
// PARTIAL_WITH_GAPS, and a closed action boundary or real blocker is
// UNRESOLVED. Transient lifecycle states have no outcome yet.
func (t Task) Resolution() agent.Resolution {
	switch t.Status {
	case StatusCompleted:
		if t.ObjectiveState() == ObjectiveProven {
			return agent.ResolutionResolved
		}
		return agent.ResolutionPartialWithGaps
	case StatusBlockedEnvironment:
		return agent.ResolutionPartialWithGaps
	case StatusNeedsReview:
		if t.Conclusion != nil {
			return t.Conclusion.Resolution()
		}
		if t.ReviewProof != nil && t.ReviewProof.Tier.Valid() &&
			t.ReviewProof.Tier != agent.ProofNone {
			return agent.ResolutionPartialWithGaps
		}
		return agent.ResolutionUnresolved
	default:
		return ""
	}
}
