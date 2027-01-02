package agent

import (
	"errors"
	"strings"
	"time"
)

// ErrInvalidConclusion means a conclusion is missing the status or reason a
// durable record requires.
var ErrInvalidConclusion = errors.New("agent: invalid run conclusion")

// ConclusionStatus is the semantic outcome of a task that is not a proven
// completion.
//
// The lifecycle status answers whether the runtime can continue; the
// conclusion answers what the task established. They are deliberately
// separate: NEEDS_REVIEW is non-terminal and resumable, while an unresolved
// conclusion records that this run could not establish the objective's
// missing evidence. Completion and failure keep owning PASS and FAIL through
// the task lifecycle and its proof, so only the unresolved and
// environment-blocked outcomes need their own record here.
type ConclusionStatus string

// ConclusionUnresolved means the objective was not established and no further
// action in this run can establish it. It is not a failure verdict: the task
// and its observed evidence remain resumable.
const ConclusionUnresolved ConclusionStatus = "UNRESOLVED"

// ConclusionBlockedEnvironment means the objective's staged change is complete
// and verified at the task-specific scope, while the full workspace check is
// blocked by a pre-existing environment defect outside the change. It is a
// distinct clean outcome, not an unresolved failed edit.
const ConclusionBlockedEnvironment ConclusionStatus = "BLOCKED_ENV"

// Conclusion reason codes. They are machine-readable vocabulary, not prose: a
// host must not have to parse the human explanation to learn why the runtime
// stopped.
const (
	// ConclusionEnvironmentBlocked means full-workspace verification is blocked
	// by a missing pre-existing prerequisite outside the current metadata-only
	// transaction; the staged changes are ready to commit once it is repaired.
	ConclusionEnvironmentBlocked = "environment_blocked"
	// ConclusionVerificationNotEstablished means a change waited for its check
	// past the runtime's bounded observation window. Another read or repeat of
	// the same check cannot close the gap.
	ConclusionVerificationNotEstablished = "verification_not_established"
	// ConclusionBaselineNotEstablished means a requested additive behavior was
	// never observed absent before the change, so the addition cannot be
	// attributed. The task remains resumable with a corrected baseline.
	ConclusionBaselineNotEstablished = "baseline_not_established"
	// ConclusionProgressStalled means consecutive turns did not change the
	// workspace, establish a check, or name a new blocker.
	ConclusionProgressStalled = "progress_stalled"
	// ConclusionDiagnosisNotEstablished means a defect-repair objective could
	// not confirm a reproduced defect on a concrete target before the bounded
	// observation budget was spent. It is the honest terminal outcome of a
	// failed hypothesis gate, distinct from generic stagnation.
	ConclusionDiagnosisNotEstablished = "diagnosis_not_established"
	// ConclusionChangeNotApplied means the run kept attempting a workspace
	// change but every attempt was refused or failed, so no change exists for a
	// check to verify. It is distinct from a missing verification: reporting
	// the verification window here would misstate what actually blocked the
	// run.
	ConclusionChangeNotApplied = "change_not_applied"
	// ConclusionRepetitionStalled means the model repeated the same status text
	// instead of taking the offered action. The run stopped before spending
	// more requests on text that cannot change the task.
	ConclusionRepetitionStalled = "repetition_stalled"
	// ConclusionModelLoop means the trajectory repeatedly pursued the same
	// normalized action strategy or oscillating strategies without meaningful
	// progress, and the control plane stopped autonomous continuation. It is a
	// no-progress subtype, deliberately distinct from a capability or provider
	// outage and from prose-only repetition.
	ConclusionModelLoop = "model_loop"
	// ConclusionCapabilityUnavailable means the runtime cannot perform a
	// capability the objective requires.
	ConclusionCapabilityUnavailable = "capability_unavailable"
	// ConclusionToolSurfaceClosed means the run reached a tool-less boundary
	// without producing publishable prose.
	ConclusionToolSurfaceClosed = "tool_surface_closed"
	// ConclusionInvocationRejected means the runtime rejected every proposed
	// invocation while a capability was still offered and the model did not
	// submit a valid correction. It is distinct from a closed surface: the
	// model's calls failed request validation, not a gate that withdrew tools.
	ConclusionInvocationRejected = "invocation_rejected"
	// ConclusionToolCallIncomplete means a streamed tool call closed with
	// incomplete or malformed argument JSON and the bounded recovery did not
	// produce a complete call. Nothing from that call executed; the task and
	// earlier mutations remain resumable, and this is not a closed tool
	// surface.
	ConclusionToolCallIncomplete = "tool_call_incomplete"
)

// Resolution distinguishes a clean outcome from a recoverable gap and a real
// blocker. It is derived from the durable verdict, never from model prose.
type Resolution string

// Resolution classes.
const (
	// ResolutionResolved means the objective was proven by observed evidence.
	ResolutionResolved Resolution = "RESOLVED"
	// ResolutionPartialWithGaps means the work exists but a check was skipped,
	// unverified, or a side artifact was quarantined; it is a recoverable gap,
	// not a dead end.
	ResolutionPartialWithGaps Resolution = "PARTIAL_WITH_GAPS"
	// ResolutionUnresolved means a real blocker closed the action surface and
	// requires an operator decision or an explicit resume.
	ResolutionUnresolved Resolution = "UNRESOLVED"
)

// Resolution classifies this conclusion's unresolved outcome.
func (c RunConclusion) Resolution() Resolution {
	if c.Status == ConclusionBlockedEnvironment {
		return ResolutionPartialWithGaps
	}
	switch c.Reason {
	case ConclusionVerificationNotEstablished, ConclusionBaselineNotEstablished,
		ConclusionToolCallIncomplete:
		return ResolutionPartialWithGaps
	default:
		return ResolutionUnresolved
	}
}

// RunConclusion is the terminal semantic outcome of a run that did not prove
// its objective.
//
// It is evidence, never authority, and it never completes or fails a task by
// itself. The Summary is the authoritative explanation a host may publish when
// the model produced no final answer; it states what the runtime observed and
// what remains unresolved without claiming an execution it did not see.
type RunConclusion struct {
	// Status is the semantic outcome.
	Status ConclusionStatus `json:"status"`
	// Reason is the machine-readable cause. It is a stable code, not prose.
	Reason string `json:"reason,omitempty"`
	// Summary explains the outcome in bounded, observed terms.
	Summary string `json:"summary,omitempty"`
	// SurfaceClosedBy records the invariant or gate that withdrew every tool
	// on the final request when Reason is tool_surface_closed. It is empty
	// when the surface stayed open or the closure cause was not recorded.
	SurfaceClosedBy string `json:"surfaceClosedBy,omitempty"`
	// SurfaceClosureReason is the deciding gate's bounded explanation for
	// SurfaceClosedBy.
	SurfaceClosureReason string `json:"surfaceClosureReason,omitempty"`
	// Generation is the last structural snapshot generation the run observed,
	// or zero when no structural result carried one. It lets a stale
	// structural view be distinguished from the current one after the fact.
	Generation uint64 `json:"generation,omitempty"`
	// Pause is the structured 3-tuple handoff a review boundary emits: what
	// the run verified, why the remaining proof is missing, and the smallest
	// selector that resumes the work. It is classification, never authority.
	Pause *PauseHandoff `json:"pause,omitempty"`
	// Gaps classifies the run's incomplete proof into code/check errors,
	// missing proofs, and environment bottlenecks. It is derived from
	// structured outcomes, never prose, and is additive: an older checkpoint
	// without it still validates.
	Gaps *GapSummary `json:"gaps,omitempty"`
	// FinalEvidence is the bounded evidence-gathering pass recorded before a
	// conclusion: HTTP statuses, exit codes, structured console errors, and
	// the actual diff summary. It is derived from tool results, never prose.
	FinalEvidence *FinalEvidence `json:"finalEvidence,omitempty"`
	// At is when the durable task recorded the conclusion. A live projection
	// leaves it zero; the task boundary stamps it.
	At time.Time `json:"at,omitempty"`
}

// Validate reports whether the conclusion carries the vocabulary a persisted
// record requires.
func (c RunConclusion) Validate() error {
	if c.Status != ConclusionUnresolved && c.Status != ConclusionBlockedEnvironment {
		return ErrInvalidConclusion
	}
	if strings.TrimSpace(c.Reason) == "" {
		return ErrInvalidConclusion
	}
	if c.Pause != nil && c.Pause.MissingProofReason != "" && !c.Pause.MissingProofReason.Valid() {
		return ErrInvalidConclusion
	}
	return nil
}

// Label renders the status and reason as one stable line. The summary remains
// separate so a caller can wrap it.
func (c RunConclusion) Label() string {
	label := string(c.Status)
	if reason := strings.TrimSpace(c.Reason); reason != "" {
		label += " · " + reason
	}
	return label
}
