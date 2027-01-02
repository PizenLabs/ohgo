package agent

import (
	"fmt"
	"strings"
)

// PauseCause classifies why a review boundary could not close the proof it
// needed. It is derived from the durable conclusion and the observed turns,
// never from model prose, so every shell renders and tags the same cause.
type PauseCause string

// Pause cause classes. Each names what can close the proof gap: re-observe a
// moving target, enable a missing runtime capability, change the contract or
// environment, or re-emit an incomplete call.
const (
	// PauseCauseFlake means a verification attempt failed while observing a
	// live target whose state moved between attempts. The missing proof is
	// timing-sensitive; re-observing the stable state can close it.
	PauseCauseFlake PauseCause = "flake"
	// PauseCauseCapabilityGap means the runtime could not perform the proof it
	// required — a missing local runner (for example no browser) or a required
	// capability it does not offer — so another turn with the same capability
	// cannot close the gap.
	PauseCauseCapabilityGap PauseCause = "capability_gap"
	// PauseCauseContractIssue means the remaining proof cannot be closed by
	// another observation of the same shape: the requirement, environment,
	// authority, or work itself must change first.
	PauseCauseContractIssue PauseCause = "contract_issue"
	// PauseCauseIncompleteCall means the run stopped on a streamed tool call
	// whose argument JSON never completed, so nothing from it executed.
	PauseCauseIncompleteCall PauseCause = "incomplete_call"
	// PauseCauseEnvironmentBlocked means an infrastructure bottleneck (an
	// occupied port, an unavailable endpoint) stopped the proof. It is kept
	// distinct from a contract gap and from a missing runner: retrying the same
	// proof after freeing the resource or asking the runtime for a dynamic port
	// can close it, while the change itself was not shown to be broken.
	PauseCauseEnvironmentBlocked PauseCause = "environment_blocked"
)

// Valid reports whether the cause is one this runtime can record. An unknown
// cause is refused rather than silently treated as a contract issue.
func (c PauseCause) Valid() bool {
	switch c {
	case PauseCauseFlake, PauseCauseCapabilityGap, PauseCauseContractIssue,
		PauseCauseIncompleteCall, PauseCauseEnvironmentBlocked:
		return true
	default:
		return false
	}
}

// maxHandoffArtifacts bounds one rendered handoff label; the durable slice
// keeps every observed artifact.
const maxHandoffArtifacts = 4

// PauseHandoff is the three-field handoff every paused turn emits:
//
//   - VerifiedArtifacts — the work the runtime actually observed and can carry
//     into a resumed turn (changed paths, passing checks).
//   - MissingProofReason — why the remaining proof is missing, as a cause.
//   - MinimalResumeSelector — the smallest command that resumes the parked work.
//
// It is a projection of runtime facts, never authority and never model prose.
type PauseHandoff struct {
	VerifiedArtifacts     []string   `json:"verifiedArtifacts,omitempty"`
	MissingProofReason    PauseCause `json:"missingProofReason,omitempty"`
	MinimalResumeSelector string     `json:"minimalResumeSelector,omitempty"`
	// OpenGaps is the bounded three-state gap list the run leaves open
	// (code/check errors, missing proofs, environment bottlenecks). It is a
	// minimal checkpoint, never a payload log: the cause plus at most a few
	// short entries.
	OpenGaps []ProofGap `json:"openGaps,omitempty"`
}

// Label renders the handoff as one stable line for a pause card or task view.
// Empty fields are omitted so an unclassified handoff never invents a cause.
func (h PauseHandoff) Label() string {
	parts := make([]string, 0, 4)
	if cause := strings.TrimSpace(string(h.MissingProofReason)); cause != "" {
		parts = append(parts, "Proof gap: "+cause)
	}
	if artifacts := handoffArtifactsLabel(h.VerifiedArtifacts); artifacts != "" {
		parts = append(parts, "Verified: "+artifacts)
	}
	if summary := GapSummaryOf(h.OpenGaps); !summary.Empty() {
		parts = append(parts, "Gaps: "+summary.Label())
	}
	if selector := strings.TrimSpace(h.MinimalResumeSelector); selector != "" {
		parts = append(parts, "Resume: "+selector)
	}
	return strings.Join(parts, " · ")
}

// handoffArtifactsLabel bounds the rendered artifact list. The durable slice
// stays complete; the label shows the newest bounded set plus the remainder.
func handoffArtifactsLabel(artifacts []string) string {
	clean := make([]string, 0, len(artifacts))
	for _, artifact := range artifacts {
		if value := strings.TrimSpace(artifact); value != "" {
			clean = append(clean, value)
		}
	}
	if len(clean) == 0 {
		return ""
	}
	if len(clean) <= maxHandoffArtifacts {
		return strings.Join(clean, ", ")
	}
	return strings.Join(clean[:maxHandoffArtifacts], ", ") +
		fmt.Sprintf(" (+%d)", len(clean)-maxHandoffArtifacts)
}

// ClassifyPause derives the missing-proof cause of a review boundary from the
// durable conclusion and the observed turns.
//
// An incomplete tool call is its own cause because nothing from it ran. A
// missing runner or required capability is a capability gap: no unchanged
// retry of the work can establish the proof. A verification boundary whose
// failed checks observed a live element changing state is a timing flake, not
// a contract defect. Any other gap is a contract issue: another probe of the
// same shape cannot close it.
func ClassifyPause(conclusion *RunConclusion, reason string, turns []Turn) PauseCause {
	if incompleteToolCall(conclusion, reason) {
		return PauseCauseIncompleteCall
	}
	if environmentBlocked(turns) {
		return PauseCauseEnvironmentBlocked
	}
	if capabilityGap(conclusion, turns) {
		return PauseCauseCapabilityGap
	}
	if verificationPause(conclusion, reason) && transientVerification(turns) {
		return PauseCauseFlake
	}
	return PauseCauseContractIssue
}

// environmentBlocked reports whether a structured infrastructure bottleneck
// is the run's outstanding blocker: an occupied port, an unavailable endpoint,
// or an explicit environment-blocked detail. Only structured fields count; a
// prose environment note stays the contract gap it always was. A later passing
// check, or a later failed check whose target actually ran, supersedes an
// earlier environment block so a resolved port collision does not mislabel the
// current gap.
func environmentBlocked(turns []Turn) bool {
	lastEnvironment, lastSuperseding := -1, -1
	position := 0
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			if outcome.Result.AnswerRequired || outcome.Result.CandidateRejected || outcome.Result.FailureRejected {
				position++
				continue
			}
			switch {
			case outcomeInfrastructureBlocked(outcome):
				lastEnvironment = position
			case outcome.Result.Verifies || (!outcome.Result.IsError && outcome.Result.Verification != nil):
				// A later passing check supersedes an earlier environment block.
				lastSuperseding = position
			default:
				details, _ := outcome.Result.Details.(map[string]any)
				if outcome.Result.FailureClass == ToolFailureVerification ||
					outcome.Result.FailureClass == ToolFailureExecutionFailed ||
					strings.EqualFold(detailString(details, "verdict"), "FAIL") {
					lastSuperseding = position
				}
			}
			position++
		}
	}
	return lastEnvironment >= 0 && lastEnvironment > lastSuperseding
}

// capabilityGap reports whether the run lacked a capability the proof needed:
// an unavailable local runner, a blocked environment, or a required
// capability the runtime does not hold. Only an executed failure with one of
// those structured classes counts; a refused proposal is a control decision
// and stays a contract or requirement question.
func capabilityGap(conclusion *RunConclusion, turns []Turn) bool {
	if conclusion != nil &&
		(conclusion.Status == ConclusionBlockedEnvironment ||
			conclusion.Reason == ConclusionCapabilityUnavailable) {
		return true
	}
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			if outcome.Refused() {
				continue
			}
			switch outcome.Result.FailureClass {
			case ToolFailureEnvironmentUnavailable, ToolFailureCapabilityUnavailable:
				return true
			}
		}
	}
	return false
}

// incompleteToolCall reports whether the durable conclusion, or the raw stop
// reason when the conclusion is absent, names a streamed tool call whose
// argument JSON never completed. A conclusion with another reason stays
// authoritative over a reason string that happens to mention arguments.
func incompleteToolCall(conclusion *RunConclusion, reason string) bool {
	if conclusion != nil && strings.TrimSpace(conclusion.Reason) != "" {
		return conclusion.Reason == ConclusionToolCallIncomplete
	}
	lower := strings.ToLower(strings.TrimSpace(reason))
	return strings.Contains(lower, "tool_call_incomplete") ||
		strings.Contains(lower, "argument json is incomplete") ||
		strings.Contains(lower, "argument json exceeded") ||
		strings.Contains(lower, "arguments could not be decoded") ||
		strings.Contains(lower, "previous tool call did not complete")
}

// verificationPause reports whether the boundary is a verification gap whose
// timing could matter. A blocked environment or a missing pre-change baseline
// is a prerequisite gap, not a transient check, even when it reports the
// verification reason code.
func verificationPause(conclusion *RunConclusion, reason string) bool {
	if conclusion != nil {
		if conclusion.Status == ConclusionBlockedEnvironment {
			return false
		}
		if blockerText(conclusion.Reason) || blockerText(conclusion.Summary) {
			return false
		}
		if strings.TrimSpace(conclusion.Reason) != "" {
			return conclusion.Reason == ConclusionVerificationNotEstablished
		}
	}
	return strings.Contains(strings.ToLower(strings.TrimSpace(reason)), "verif")
}

// blockerText reports whether text names a prerequisite or environment gap
// rather than a timing-sensitive verification failure.
func blockerText(text string) bool {
	lower := strings.ToLower(text)
	return strings.Contains(lower, "environment blocker") ||
		strings.Contains(lower, "missing pre-existing path") ||
		strings.Contains(lower, "blocked_env") ||
		strings.Contains(lower, "environment_blocked") ||
		strings.Contains(lower, "pre-change baseline")
}

// transientVerification reports whether the run's failed checks observed a
// live element whose state changed between attempts. A browser assertion that
// fails on a found element with one observed value and fails again on the same
// element with another is a moving target: the expectation was asserted
// against a state that had already transitioned.
func transientVerification(turns []Turn) bool {
	observed := make(map[string]string)
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			if outcome.Refused() || outcome.ToolName != "browser_live" {
				continue
			}
			if detailString(outcome.Result.Details, "operation") != "assert" ||
				detailString(outcome.Result.Details, "verdict") != "FAIL" {
				continue
			}
			if !detailBool(outcome.Result.Details, "found") {
				continue
			}
			state := strings.TrimSpace(detailString(outcome.Result.Details, "observed"))
			if state == "" {
				continue
			}
			key := detailString(outcome.Result.Details, "url") + "\x00" +
				detailString(outcome.Result.Details, "selector") + "\x00" +
				detailString(outcome.Result.Details, "kind")
			if previous, ok := observed[key]; ok && previous != state {
				return true
			}
			observed[key] = state
		}
	}
	return false
}

// detailBool reads a boolean field from a tool result's Details map.
func detailBool(details any, key string) bool {
	values, ok := details.(map[string]any)
	if !ok {
		return false
	}
	value, _ := values[key].(bool)
	return value
}
