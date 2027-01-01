package agent

import (
	"strings"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// ProofTier names how much of the requested *change or runtime behaviour* the
// runtime actually established. It is deliberately separate from the completion
// verdict:
//
//	COMPLETED              the objective is satisfied by the evidence the runtime has
//	COMPLETED_LIMITED      the result exists, but a required observation is unavailable
//	NEEDS_REVIEW           the evidence contradicts or does not establish the result
//
// A visual request can therefore be implemented and behaviorally verified while
// its appearance remains unobserved. That is a limited proof, not a failed fix.
type ProofTier string

// unverifiedLayoutProof downgrades a proof whose passing check did not
// establish the requested rendered layout outcome or the changed rendered
// surface. The change remains implemented; the behavior claim is not verified.
func unverifiedLayoutProof(proof Proof) Proof {
	if proof.Tier == ProofBehaviorVerified || proof.Tier == ProofVisualVerified {
		proof.Tier = ProofImplemented
	}
	proof.BehaviorVerified = false
	proof.VisualVerified = false
	for _, item := range proof.Missing {
		if item == "rendered layout proof" {
			return proof
		}
	}
	proof.Missing = append(proof.Missing, "rendered layout proof")
	return proof
}

// Proof tiers, ordered from weakest to strongest.
const (
	// ProofNone means no change or runtime behaviour was observed. It is also
	// the tier of an informational objective, which requests neither; its
	// published answer is recorded by Proof.Answer instead.
	ProofNone ProofTier = "NONE"
	// ProofImplemented means the requested change or execution was observed, but
	// no successful check followed it.
	ProofImplemented ProofTier = "IMPLEMENTED"
	// ProofBehaviorVerified means a successful check followed the result and
	// observed the behavior the contract requires.
	ProofBehaviorVerified ProofTier = "BEHAVIOR_VERIFIED"
	// ProofVisualVerified means the rendered appearance itself was observed.
	ProofVisualVerified ProofTier = "VISUAL_VERIFIED"
)

// Valid reports whether the tier is one this runtime can record.
//
// An unknown tier is refused rather than treated as the zero value: a
// persisted proof that names no known evidence class must not silently become
// "nothing was established".
func (t ProofTier) Valid() bool {
	switch t {
	case ProofNone, ProofImplemented, ProofBehaviorVerified, ProofVisualVerified:
		return true
	default:
		return false
	}
}

// Clone returns a copy whose slices the caller may retain independently.
func (p Proof) Clone() Proof {
	out := p
	out.Missing = append([]string(nil), p.Missing...)
	return out
}

// Proof is the evidence the runtime actually established, independent of
// whether the completion gate accepted the result.
//
// The fields are the terminal-truth stages, kept separate so no single model
// claim can collapse them:
//
//	Published   — the model produced an accepted answer (MODEL_SAYS_DONE)
//	Implemented — a change, execution, or runtime was observed (EXECUTION_DONE)
//	BehaviorVerified / VisualVerified — a check/sample followed it (VERIFICATION_DONE)
//
// Only EvaluateTaskCompletion decides TERMINAL_PROVEN, and only that verdict
// maps to CompletionComplete. A model answer, an execution, or a check alone
// is never sufficient for the contract it does not cover.
//
// A host can show IMPLEMENTED / BEHAVIOR_VERIFIED / VISUAL_VERIFIED without
// re-deriving evidence from the reason string. The booleans are not a
// confidence score: each one is backed by a specific observation, and Missing
// names the evidence a stronger claim would have needed.
//
// Tier answers "how much of the requested change or runtime behaviour was
// proven?". Answer answers "what happened to the model's prose?". They are
// orthogonal: a rejected answer can accompany a fully verified fix, and a
// committed informational answer has no change tier at all.
type Proof struct {
	// Tier is the strongest change or runtime claim the observed evidence
	// supports. It is ProofNone for an informational objective.
	Tier ProofTier
	// Implemented reports a definite change or a successful execution.
	Implemented bool
	// BehaviorVerified reports a successful check after the result.
	BehaviorVerified bool
	// VisualVerified reports a rendered-appearance observation after the result.
	VisualVerified bool
	// Answer is the final answer's lifecycle disposition (committed, rejected,
	// superseded, narration, or unclassified). It is not a proof tier.
	Answer AnswerDisposition
	// Published reports a committed, non-empty final answer. It is a
	// convenience projection of Answer, kept on the proof so a host reading
	// only this struct does not have to re-check the turn.
	Published bool
	// Missing names evidence that was requested but not observed. It is
	// advisory: a missing visual observation limits the proof, it does not
	// invalidate an implemented and behaviorally verified result.
	Missing []string
}

// VisualMissing reports whether the requested appearance was not observed.
func (p Proof) VisualMissing() bool {
	for _, item := range p.Missing {
		if item == "visual appearance" {
			return true
		}
	}
	return false
}

// unattributedBehaviorProof downgrades a proof whose behavior observation was
// not caused by the requested change. The change is still implemented; the
// behavior claim is what the baseline is missing.
func unattributedBehaviorProof(proof Proof) Proof {
	if proof.Tier == ProofBehaviorVerified || proof.Tier == ProofVisualVerified {
		proof.Tier = ProofImplemented
	}
	proof.BehaviorVerified = false
	proof.VisualVerified = false
	for _, item := range proof.Missing {
		if item == "pre-change baseline" {
			return proof
		}
	}
	proof.Missing = append(proof.Missing, "pre-change baseline")
	return proof
}

// unverifiedAcceptanceProof downgrades a proof whose inferred acceptance
// artifact was not observed in the changed source. The change is still
// implemented, but the check did not establish the artifact the request
// supplied, so the behavior-verified claim is unavailable.
func unverifiedAcceptanceProof(proof Proof) Proof {
	if proof.Tier == ProofBehaviorVerified || proof.Tier == ProofVisualVerified {
		proof.Tier = ProofImplemented
	}
	proof.BehaviorVerified = false
	proof.VisualVerified = false
	for _, item := range proof.Missing {
		if item == "requested artifact" {
			return proof
		}
	}
	proof.Missing = append(proof.Missing, "requested artifact")
	return proof
}

// assessProof derives the proof tier from the same evidence scan completion
// uses. It reads observations, never model prose.
func assessProof(intent contract.IntentContract, turns []Turn, evidence completionEvidence, answer string, priorChange bool) Proof {
	proof := Proof{}
	last := turns[len(turns)-1]
	proof.Answer = last.Answer
	proof.Published = answerIsPublished(last, answer)

	if intent.Kind == contract.ObjectiveInformational {
		// An informational objective asks for prose, not a change. Its proof is
		// the answer lifecycle, not an evidence tier; settling on ProofNone
		// keeps Tier comparable across all objective kinds.
		proof.Tier = ProofNone
		return proof
	}

	switch intent.Kind {
	case contract.ObjectiveMutation:
		// A resumed verification-only turn may rely on a change the durable
		// task already recorded. It is still an implementation proof even
		// though this run's turn scan saw no new write.
		proof.Implemented = evidence.mutated || priorChange
	case contract.ObjectiveExecution:
		proof.Implemented = evidence.executed || evidence.runtimeObserved
	}
	proof.BehaviorVerified = proofBehaviorVerified(evidence)
	proof.VisualVerified = proofVisualVerified(evidence)
	switch {
	case proof.VisualVerified:
		proof.Tier = ProofVisualVerified
	case proof.BehaviorVerified:
		proof.Tier = ProofBehaviorVerified
	case proof.Implemented:
		proof.Tier = ProofImplemented
	default:
		proof.Tier = ProofNone
	}
	if contract.VisualAppearanceObjective(intent.Objective) && !proof.VisualVerified {
		proof.Missing = append(proof.Missing, "visual appearance")
	}
	return proof
}

// proofBehaviorVerified reports a successful check after the last observed
// change, or a live runtime observation for an execution objective.
func proofBehaviorVerified(evidence completionEvidence) bool {
	if evidence.stagedUnverified > 0 {
		return false
	}
	if evidence.runtimeObserved {
		return true
	}
	for _, record := range evidence.verifications {
		if record.position < evidence.lastPotentialMutation {
			continue
		}
		if record.evidence.EffectiveClass().Rank() >= VerificationTest.Rank() {
			return true
		}
	}
	return false
}

// proofVisualVerified reports a rendered-appearance observation after the last
// observed change.
func proofVisualVerified(evidence completionEvidence) bool {
	if evidence.stagedUnverified > 0 {
		return false
	}
	for _, record := range evidence.verifications {
		if record.position < evidence.lastPotentialMutation {
			continue
		}
		if record.evidence.EffectiveClass() == VerificationVisual {
			return true
		}
	}
	return false
}

// answerIsPublished reports whether the final answer was committed and is
// non-empty. A withheld or narration-only message is not a publication.
func answerIsPublished(turn Turn, answer string) bool {
	if strings.TrimSpace(answer) == "" {
		return false
	}
	switch turn.Answer {
	case AnswerRejected, AnswerSuperseded, AnswerNarration:
		return false
	default:
		return true
	}
}
