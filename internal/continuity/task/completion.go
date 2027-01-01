package task

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/cognition"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
)

// ErrUnprovenCompletion means a completion request did not carry the evidence
// the objective requires. It is distinct from an invalid lifecycle transition:
// the task may still be completed later, after the missing evidence exists.
var ErrUnprovenCompletion = errors.New("task: completion is not supported by evidence")

// ObjectiveState is the truthful state of the objective, derived from the task
// lifecycle and the completion proof.
//
// It is a projection, never a second lifecycle. The task status remains the
// durable owner; this vocabulary answers the user's question ("is it actually
// done?") without letting a model claim success.
type ObjectiveState string

// Objective states.
const (
	// ObjectiveActive means work is in progress.
	ObjectiveActive ObjectiveState = "ACTIVE"
	// ObjectiveInterrupted means execution stopped at a recoverable checkpoint.
	ObjectiveInterrupted ObjectiveState = "INTERRUPTED"
	// ObjectiveNeedsReview means a turn ended without enough evidence to
	// complete. It is not a failure and not a success.
	ObjectiveNeedsReview ObjectiveState = "NEEDS_REVIEW"
	// ObjectiveBlocked means an unrecoverable failure or a task that cannot
	// complete without an explicit human decision.
	ObjectiveBlocked ObjectiveState = "BLOCKED"
	// ObjectiveBlockedEnvironment means the staged task work is verified but a
	// pre-existing environment defect blocks full workspace verification.
	ObjectiveBlockedEnvironment ObjectiveState = "BLOCKED_ENV"
	// ObjectiveProven means the objective's required conditions were checked
	// against current evidence and the observed result supports completion.
	ObjectiveProven ObjectiveState = "PROVEN"
	// ObjectiveCompletedUnproven means the lifecycle reached COMPLETED but no
	// evidence proof is attached, or its proof no longer resolves. Historical
	// completions and legacy checkpoints report this honestly instead of
	// claiming PROVEN.
	ObjectiveCompletedUnproven ObjectiveState = "COMPLETED_UNPROVEN"
	// ObjectiveCancelled means the user deliberately abandoned the task.
	ObjectiveCancelled ObjectiveState = "CANCELLED"
	// ObjectiveUndone means the task's workspace changes were reverted. It is
	// terminal and never resumable, unlike a cancelled objective whose work may
	// still exist.
	ObjectiveUndone ObjectiveState = "UNDONE"
	// ObjectiveCompletedLimited means the observed objective was reached and
	// the recorded verification limitation is current: the workspace had no
	// supported check, so the change could not be verified. It is a completion
	// with a stated limitation, not an unproven claim and not a review.
	ObjectiveCompletedLimited ObjectiveState = "COMPLETED_LIMITED_VERIFICATION"
)

// Valid reports whether the state is defined.
func (s ObjectiveState) Valid() bool {
	switch s {
	case ObjectiveActive, ObjectiveInterrupted, ObjectiveNeedsReview,
		ObjectiveBlocked, ObjectiveBlockedEnvironment, ObjectiveProven, ObjectiveCompletedUnproven,
		ObjectiveCompletedLimited, ObjectiveCancelled, ObjectiveUndone:
		return true
	default:
		return false
	}
}

// CompletionProof is the durable evidence that justified a completion.
//
// It records the evaluator's verdict and the observations the runtime actually
// saw. It never stores the assistant's answer or a tool payload: those remain
// in the session store. A proof whose referenced evidence is later invalidated
// stops supporting PROVEN, but the historical completion is not rewritten.
type CompletionProof struct {
	// Verdict is the evaluator's completion verdict. Only COMPLETED is
	// accepted when the proof is recorded.
	Verdict string `json:"verdict"`
	// Reason explains a non-completion, when the host supplied one. Empty for
	// a successful proof.
	Reason string `json:"reason,omitempty"`
	// Answered records that the final turn delivered a non-empty committed
	// answer. Only an informational objective requires it, where the answer is
	// the deliverable. Mutation and execution completions record it as
	// provenance: the answer is never evidence that the change happened, but a
	// host reading the proof can tell a reported change from a silent one.
	Answered bool `json:"answered,omitempty"`
	// Executed records that an execution objective observed a process or check
	// reach a successful terminal state.
	Executed bool `json:"executed,omitempty"`
	// Observed records that a mutation objective observed a definite change
	// against the pre-run target state.
	Observed bool `json:"observed,omitempty"`
	// Role is the execution role that completed the work.
	Role workspace.Workspace `json:"role,omitempty"`
	// EvidenceIDs are the current observations that supported the verdict.
	EvidenceIDs []string `json:"evidenceIds,omitempty"`
	// Verified are bounded descriptions of the checks that followed the last
	// change. They explain what was actually observed.
	Verified []string `json:"verified,omitempty"`
	// Diagnosed are the target identities observed failing before the change.
	// A repair of a stated defect, or an added behavior whose baseline failed,
	// must carry at least one.
	Diagnosed []string `json:"diagnosed,omitempty"`
	// Targets are the target identities the post-change checks recovered. The
	// proof is current only when one of them is also in Diagnosed.
	Targets []string `json:"targets,omitempty"`
	// CandidateID is the enumerated candidate the recovery bound.
	CandidateID string `json:"candidateId,omitempty"`
	// Reference is the reference artifact the binding used.
	Reference string `json:"reference,omitempty"`
	// Limitation is non-empty when the objective was completed with an
	// unavailable observation: the workspace had no supported check command, or
	// the requested appearance was not directly observed while the change and
	// its behavior check passed. The proof stays a completion; it never claims
	// the missing observation happened.
	Limitation string `json:"limitation,omitempty"`
	// At is when the proof was recorded.
	At time.Time `json:"at"`
}

// Clone returns a deep copy.
func (p CompletionProof) Clone() CompletionProof {
	out := p
	out.EvidenceIDs = append([]string(nil), p.EvidenceIDs...)
	out.Verified = append([]string(nil), p.Verified...)
	out.Diagnosed = append([]string(nil), p.Diagnosed...)
	out.Targets = append([]string(nil), p.Targets...)
	return out
}

// VerifiesEvidence reports whether the proof names one evidence record.
func (p CompletionProof) VerifiesEvidence(id string) bool {
	for _, existing := range p.EvidenceIDs {
		if existing == id {
			return true
		}
	}
	return false
}

// validateCompletionProofShape checks the fields a persisted proof must carry.
// It deliberately does not require the referenced evidence to still be current:
// a historical completion stays readable after an invalidation.
func validateCompletionProofShape(proof CompletionProof) error {
	if strings.TrimSpace(proof.Verdict) != "COMPLETED" {
		return fmt.Errorf("completion verdict %q", proof.Verdict)
	}
	if proof.At.IsZero() {
		return fmt.Errorf("completion proof has no timestamp")
	}
	if proof.Role != "" && !proof.Role.Valid() {
		return fmt.Errorf("completion proof has unknown role %q", proof.Role)
	}
	return nil
}

// CompletionEvidence is the host's completion decision at a turn boundary.
//
// The host owns the evaluator (agent.EvaluateTaskCompletion / ClassifyRun), so
// it supplies the verdict. The task layer independently refuses to record
// PROVEN unless the durable task carries the observations the objective needs.
type CompletionEvidence struct {
	// Complete is the evaluator's verdict.
	Complete bool
	// Reason explains a review verdict.
	Reason string
	// Answered reports a non-empty final answer for an informational
	// objective.
	Answered bool
	// Role is the role that completed the work. Empty uses the live role.
	Role workspace.Workspace
	// VerificationLimitation is the control plane's stated evidence boundary:
	// a mutation completion with no supported check command, or an
	// informational completion whose verdict is a static candidate finding
	// rather than an executed reproduction. Non-empty records
	// ObjectiveCompletedLimited instead of PROVEN. It never substitutes for
	// the requested evidence (a change or an answer).
	VerificationLimitation string
}

// ObjectiveState returns the objective's truthful state.
//
// A COMPLETED task is PROVEN only when its proof is present, its verdict is
// COMPLETED, and every referenced observation still resolves as current
// support. An invalidated check therefore downgrades the projection without
// rewriting the historical lifecycle record.
func (t Task) ObjectiveState() ObjectiveState {
	switch t.Status {
	case StatusPending, StatusRunning:
		if t.Contract == nil {
			return ObjectiveBlocked
		}
		return ObjectiveActive
	case StatusPaused:
		return ObjectiveInterrupted
	case StatusNeedsReview:
		if t.Contract == nil {
			return ObjectiveBlocked
		}
		return ObjectiveNeedsReview
	case StatusBlockedEnvironment:
		return ObjectiveBlockedEnvironment
	case StatusFailed:
		return ObjectiveBlocked
	case StatusCancelled:
		return ObjectiveCancelled
	case StatusUndone:
		return ObjectiveUndone
	case StatusCompleted:
		if t.proofCurrent() {
			if t.Completion != nil && strings.TrimSpace(t.Completion.Limitation) != "" {
				return ObjectiveCompletedLimited
			}
			return ObjectiveProven
		}
		return ObjectiveCompletedUnproven
	default:
		return ""
	}
}

// Proven reports whether the objective is currently backed by a valid proof.
func (t Task) Proven() bool { return t.ObjectiveState() == ObjectiveProven }

// Completion returns the recorded proof, if any.
func (t Task) CompletionProof() (CompletionProof, bool) {
	if t.Completion == nil {
		return CompletionProof{}, false
	}
	return t.Completion.Clone(), true
}

// proofCurrent reports whether the recorded proof still supports completion.
//
// The check is deliberately conservative. A proof is current only while every
// observation it names still resolves as current support, no current
// contradiction targets a conclusion the proof depends on, and the proof's
// own evidence kind still meets the contract. An unrelated contradiction does
// not invalidate an otherwise sound proof.
func (t Task) proofCurrent() bool {
	proof := t.Completion
	if proof == nil || t.Status != StatusCompleted {
		return false
	}
	if strings.TrimSpace(proof.Verdict) != "COMPLETED" || proof.At.IsZero() {
		return false
	}
	if proof.Role != "" && !proof.Role.Valid() {
		return false
	}
	for _, id := range proof.EvidenceIDs {
		record, ok := t.Context.evidenceByID(id)
		if !ok || !isSupporting(record) {
			return false
		}
	}
	if t.proofMateriallyContradicted(proof) {
		return false
	}
	switch {
	case t.Contract == nil:
		// A legacy completion with a recorded proof is still checked against
		// the evidence it names; no contract means no stronger claim.
		return proof.Answered || len(proof.EvidenceIDs) > 0
	case t.Contract.Kind == contract.ObjectiveInformational:
		return proof.Answered
	case t.Contract.Kind == contract.ObjectiveExecution:
		if t.Contract.ExecutionMode == contract.ExecutionRuntime {
			// A runtime objective is only current while the proof names the
			// live-runtime observation itself. A legacy or stale proof that
			// rests on an unrelated finished command no longer supports it.
			return proof.Executed && t.proofHasRuntimeEvidence(proof)
		}
		return len(proof.EvidenceIDs) > 0 && (proof.Executed || len(proof.Verified) > 0)
	case t.Contract.Kind == contract.ObjectiveMutation:
		if proof.Observed && proof.Limitation != "" {
			// A declared verification limitation still needs the observed
			// change and the evidence that names it; it never stands in for
			// the objective.
			return len(proof.EvidenceIDs) > 0
		}
		if !t.diagnosisProofCurrent(proof) {
			return false
		}
		if t.Contract != nil {
			if reference := contract.ReferenceImage(t.Contract.Objective); reference != "" &&
				!contract.SameReference(proof.Reference, reference) {
				return false
			}
		}
		return proof.Observed && len(proof.Verified) > 0 && len(proof.EvidenceIDs) > 0
	default:
		// An unknown contract kind cannot authorize any completion claim.
		return false
	}
}

// proofHasRuntimeEvidence reports whether at least one observation the proof
// names is still a live-runtime record. A proof whose evidence was superseded
// or invalidated fails this check and stops reporting PROVEN.
func (t Task) proofHasRuntimeEvidence(proof *CompletionProof) bool {
	if proof == nil {
		return false
	}
	for _, id := range proof.EvidenceIDs {
		record, ok := t.Context.evidenceByID(id)
		if !ok || !isSupporting(record) {
			continue
		}
		if isRuntimeEvidence(record) {
			return true
		}
	}
	return false
}

// proofMateriallyContradicted reports whether current evidence disputes a
// conclusion the proof depends on.
//
// A contradiction is material when it targets a claim backed by the proof's
// own evidence, or when it names a proof evidence record directly. An
// unrelated contradiction elsewhere in the task does not invalidate the proof.
func (t Task) proofMateriallyContradicted(proof *CompletionProof) bool {
	if proof == nil || len(proof.EvidenceIDs) == 0 {
		return false
	}
	for _, record := range t.Context.Evidence {
		if record.Validity != EvidenceCurrent || record.Outcome != EvidenceContradicting {
			continue
		}
		if intersects(record.Contradicts, proof.EvidenceIDs) {
			return true
		}
	}
	for _, fact := range t.Context.Facts {
		if fact.Status != FactActive || !intersects(fact.EvidenceIDs, proof.EvidenceIDs) {
			continue
		}
		if len(t.ContradictingEvidence(fact.ID)) > 0 {
			return true
		}
	}
	for _, hypothesis := range t.Context.Hypotheses {
		if hypothesis.Status != HypothesisConfirmed || !intersects(hypothesis.EvidenceIDs, proof.EvidenceIDs) {
			continue
		}
		if len(t.ContradictingEvidence(hypothesis.ID)) > 0 {
			return true
		}
	}
	return false
}

// CompletionSummary renders a bounded explanation of the objective state.
// It says what the runtime observed, never more.
func (t Task) CompletionSummary() string {
	state := t.ObjectiveState()
	switch state {
	case ObjectiveProven:
		proof := t.Completion
		parts := []string{"objective proven"}
		switch {
		case proof.Answered:
			parts = append(parts, "a non-empty answer was produced; answer correctness is not verified")
		case proof.Observed:
			parts = append(parts, "an observed change was verified afterwards")
		case proof.Executed:
			if t.Contract != nil && t.Contract.ExecutionMode == contract.ExecutionRuntime {
				parts = append(parts, "a live project runtime was observed ready and answering a check")
			} else {
				parts = append(parts, "a successful execution was observed")
			}
		}
		if len(proof.Verified) > 0 {
			parts = append(parts, "observed: "+strings.Join(proof.Verified, "; "))
		}
		if len(proof.EvidenceIDs) > 0 {
			parts = append(parts, "evidence:"+strings.Join(proof.EvidenceIDs, ","))
		}
		return truncate(strings.Join(parts, " — "), 520)
	case ObjectiveCompletedUnproven:
		if t.Completion == nil {
			return "completed without a recorded proof; completion is not verified"
		}
		return "completed, but the recorded proof no longer resolves to current evidence"
	case ObjectiveCompletedLimited:
		limitation := "verification is unavailable"
		if t.Completion != nil && strings.TrimSpace(t.Completion.Limitation) != "" {
			limitation = t.Completion.Limitation
		}
		summary := "completed with limited verification — an observed change was recorded; " + limitation
		if t.Contract != nil && t.Contract.Kind == contract.ObjectiveInformational {
			// An informational completion has no change to verify; the
			// limitation is a stated evidence boundary (for example a static
			// SAFE/BUG candidate finding), not a missing check command.
			summary = "completed with a stated limitation — " + limitation
		}
		if t.Completion != nil && len(t.Completion.EvidenceIDs) > 0 {
			summary += " — evidence:" + strings.Join(t.Completion.EvidenceIDs, ",")
		}
		return truncate(summary, 520)
	case ObjectiveBlocked:
		if t.Contract == nil {
			return "blocked: the task has no completion contract; it can be cancelled or replaced, not completed"
		}
		return "blocked: the task failed and cannot be resumed in place"
	case ObjectiveBlockedEnvironment:
		return "blocked by a pre-existing environment defect outside the staged change; staged edits are ready to commit pending the environment fix"
	case ObjectiveUndone:
		return "workspace changes were undone; the task is closed and not resumable"
	default:
		return strings.ToLower(string(state))
	}
}

// CompleteWithEvidence records a completion only when the durable state
// supports it.
//
// The host's evaluator remains the completion authority; this is the durable
// evidence boundary. Each contract kind has an explicit requirement:
//
//   - informational: a non-empty answer. It proves answer production, never
//     answer correctness.
//   - execution: a current attributable execution observation, or the
//     contract's required verification. A final answer alone is refused.
//   - mutation: an observed definite change and a current verification that
//     followed it. A generic successful check with no observed change is
//     refused.
//
// An unsupported contract kind is refused rather than admitted by a permissive
// fallback. A refusal is not a failure: the same task can be completed after
// the missing evidence exists.
//
// The transition is atomic with its checkpoint. On a persistence failure the
// authoritative in-memory task is restored to its prior state, so no
// uncommitted completion proof or completion event can be observed.
//
// The task must be RUNNING. A PAUSED or NEEDS_REVIEW task must first resume
// through Begin; completing it in place would skip the boundary that reconciles
// the live workspace.
func (c *Controller) CompleteWithEvidence(in CompletionEvidence) (Task, error) {
	if err := c.ensureLoaded(); err != nil {
		return Task{}, err
	}
	if c.task.ID == "" || c.task.Status.IsTerminal() {
		return c.task.Clone(), nil
	}
	c.syncTodos()
	// The turn boundary is the evidence boundary: project the just-finished
	// observations into the durable task context before deciding whether the
	// proof exists. Persist would do this later, but the completion check must
	// see the same evidence the projection will write.
	c.projectTaskContext()
	if blocked := c.planBlocksCompletion(); blocked != "" {
		return c.task.Clone(), fmt.Errorf("%w: %s", ErrUnprovenCompletion, blocked)
	}
	if !in.Complete {
		reason := strings.TrimSpace(in.Reason)
		if reason == "" {
			reason = "the runtime did not observe the objective's required result"
		}
		return c.task.Clone(), fmt.Errorf("%w: %s", ErrUnprovenCompletion, reason)
	}
	if c.task.Contract == nil {
		return c.task.Clone(), fmt.Errorf("%w: the task has no completion contract", ErrUnprovenCompletion)
	}
	role := in.Role
	if !role.Valid() {
		role = c.currentRole()
	}
	now := c.now().UTC()
	proof := CompletionProof{
		Verdict:  "COMPLETED",
		Role:     role,
		At:       now,
		Answered: in.Answered,
	}
	switch c.task.Contract.Kind {
	case contract.ObjectiveMutation:
		change, ok := c.latestChangeRecord()
		if !ok {
			return c.task.Clone(), fmt.Errorf("%w: no observed change supports the mutation objective", ErrUnprovenCompletion)
		}
		verified := c.verificationsAfterChange(change)
		candidateID, reference, err := c.checkDiagnosisChain(change, verified)
		if err != nil {
			return c.task.Clone(), err
		}
		limitation := strings.TrimSpace(in.VerificationLimitation)
		switch {
		case len(verified) > 0:
			if !c.verificationsCoverContract(verified) {
				return c.task.Clone(), fmt.Errorf("%w: no current verification covers the contract's required scope", ErrUnprovenCompletion)
			}
			proof.Verified = verificationSummaries(verified)
			proof.Diagnosed, proof.Targets = c.diagnosisProof(change, verified)
			proof.CandidateID = candidateID
			proof.Reference = reference
			for _, record := range verified {
				proof.EvidenceIDs = appendUniqueEvidenceIDs(proof.EvidenceIDs, record)
			}
			// A verified change can still carry a limitation: the behavior was
			// checked, but a requested appearance was never observed. The
			// contract's required classes were already checked above, so this
			// limitation cannot stand in for a required modality.
			if limitation != "" {
				proof.Limitation = limitation
			}
		case limitation != "":
			// A limitation is a statement about the workspace's check tooling,
			// not about an outcome that needs a rendered or measured
			// observation. It cannot stand in for a required modality: the
			// change is not evidence that a page loops, and no later turn could
			// make the missing observation have happened.
			if required := requiredObservation(c.task.Contract); required != "" {
				return c.task.Clone(), fmt.Errorf(
					"%w: the contract requires a %s observation; a verification limitation cannot satisfy it",
					ErrUnprovenCompletion, required)
			}
			// The workspace has no supported check. The change is still the
			// objective's evidence; the proof records what could not be
			// observed instead of pretending a check happened.
			proof.Limitation = limitation
		default:
			return c.task.Clone(), fmt.Errorf("%w: the last observed change has no verification after it", ErrUnprovenCompletion)
		}
		proof.Observed = true
		proof.EvidenceIDs = appendUniqueEvidenceIDs(proof.EvidenceIDs, change)
	case contract.ObjectiveExecution:
		executed := c.executionEvidence()
		verified := c.verificationEvidence()
		runtimeRequired := c.task.Contract.ExecutionMode == contract.ExecutionRuntime
		if runtimeRequired && len(executed) == 0 {
			// executionEvidence is runtime-filtered for this mode, so an empty
			// set means no live runtime was observed even if other commands ran.
			return c.task.Clone(), fmt.Errorf("%w: the objective asked to run the project's runtime and no live runtime observation was recorded", ErrUnprovenCompletion)
		}
		if !runtimeRequired && len(executed) == 0 && len(verified) == 0 {
			return c.task.Clone(), fmt.Errorf("%w: an answer alone cannot prove an execution objective", ErrUnprovenCompletion)
		}
		if len(c.task.Contract.Verification) > 0 && (len(verified) == 0 || !c.verificationsCoverContract(verified)) {
			return c.task.Clone(), fmt.Errorf("%w: no current verification covers the contract's required scope", ErrUnprovenCompletion)
		}
		proof.Executed = len(executed) > 0
		proof.Verified = verificationSummaries(verified)
		for _, record := range executed {
			proof.EvidenceIDs = appendUniqueEvidenceIDs(proof.EvidenceIDs, record)
		}
		for _, record := range verified {
			proof.EvidenceIDs = appendUniqueEvidenceIDs(proof.EvidenceIDs, record)
		}
	case contract.ObjectiveInformational:
		if !in.Answered {
			return c.task.Clone(), fmt.Errorf("%w: the objective asked for an answer but none was recorded", ErrUnprovenCompletion)
		}
		if limitation := strings.TrimSpace(in.VerificationLimitation); limitation != "" {
			// A stated limitation (for example a static-only SAFE/BUG
			// candidate finding) is recorded so the objective reports limited
			// completion instead of PROVEN. It never substitutes for the
			// answer itself.
			proof.Limitation = limitation
		}
	default:
		return c.task.Clone(), fmt.Errorf("%w: unsupported contract kind %q", ErrUnprovenCompletion, c.task.Contract.Kind)
	}

	// Stage the transition, then commit it with its checkpoint. The clone is
	// the rollback point: a failed write must not expose a completed task.
	before := c.task.Clone()
	beforeAction := c.lastAction
	beforeEvidence := c.evidence.Clone()
	if err := c.task.Complete(now); err != nil {
		return c.task.Clone(), err
	}
	c.task.Completion = &proof
	c.task.UpdatedAt = now
	c.task.AppendEvent(TimelineEvent{
		At:      now,
		Kind:    TimelineCompleted,
		Role:    role,
		Status:  string(c.task.ObjectiveState()),
		Summary: completionEventSummary(c.task.Contract.Kind, c.task.Contract.ExecutionMode, proof),
		Refs:    proof.EvidenceIDs,
	})
	c.lastAction = "completed and proven"
	c.noteRoleProgress(c.lastAction)
	if err := c.persist(); err != nil {
		c.task = before
		c.lastAction = beforeAction
		c.evidence = beforeEvidence
		return c.task.Clone(), err
	}
	returned := c.task.Clone()
	c.notifyTaskBoundary(before.ID)
	return returned, nil
}

// diagnosisProofCurrent reports whether a completion of a stated defect or an
// added behavior still carries a pre-change failure on the same target as the
// recovery.
func (t Task) diagnosisProofCurrent(proof *CompletionProof) bool {
	if !requiresDiagnosisChain(t.Contract) {
		return true
	}
	if len(proof.Diagnosed) == 0 || len(proof.Targets) == 0 {
		return false
	}
	for _, target := range proof.Targets {
		for _, diagnosed := range proof.Diagnosed {
			if target == diagnosed {
				return true
			}
		}
	}
	return false
}

// requiresDiagnosisChain reports whether the contract's defect or additive
// behavior and observation class make a pre-change failure mandatory.
func requiresDiagnosisChain(intent *contract.IntentContract) bool {
	if intent == nil || (!intent.DiagnosisRequired && !intent.BaselineRequired) {
		return false
	}
	required := requiredObservation(intent)
	return required != "" && required.Rank() >= contract.ObserveBehavioral.Rank()
}

// checkDiagnosisChain refuses a durable completion whose recovery is not bound
// to a failing observation of the same target before the change.
func (c *Controller) checkDiagnosisChain(change EvidenceRecord, verified []EvidenceRecord) (string, string, error) {
	if !requiresDiagnosisChain(c.task.Contract) {
		return "", "", nil
	}
	required := requiredObservation(c.task.Contract)
	baseline := c.task.Contract.BaselineRequired && !c.task.Contract.DiagnosisRequired
	if !baseline {
		if err := c.checkCandidateArbitration(change, verified, required); err != nil {
			return "", "", err
		}
	}
	diagnoses := c.diagnosesBefore(change)
	// A reference-bound run selects its target; a failing observation of a
	// sibling component is not a second defect the request asked to settle.
	if c.evidence != nil {
		scoped := scopedTaskCandidates(c.task.Contract, c.evidence.Candidates)
		if selected, ok := c.referenceScopedCandidate(change, scoped); ok {
			diagnoses = recordsForCandidate(diagnoses, selected)
		}
	}
	if len(diagnoses) == 0 {
		if baseline {
			return "", "", fmt.Errorf("%w: the request adds a %s behavior but no failing observation of the target preceded the change",
				ErrUnprovenCompletion, strings.ToLower(string(required)))
		}
		return "", "", fmt.Errorf("%w: the request states a defect but no failing %s observation of the target preceded the change",
			ErrUnprovenCompletion, strings.ToLower(string(required)))
	}
	diagnosed := map[string]string{}
	for _, record := range diagnoses {
		if record.Target != "" {
			diagnosed[record.Target] = record.Summary
		}
	}
	if len(diagnosed) > 1 {
		labels := make([]string, 0, len(diagnosed))
		for target := range diagnosed {
			labels = append(labels, target)
		}
		sort.Strings(labels)
		if baseline {
			return "", "", fmt.Errorf("%w: multiple distinct targets lacked the requested behavior before the change (%s); the request does not identify which one to add it to",
				ErrUnprovenCompletion, strings.Join(labels, "; "))
		}
		return "", "", fmt.Errorf("%w: multiple distinct targets failed before the change (%s); the request does not identify which one to repair",
			ErrUnprovenCompletion, strings.Join(labels, "; "))
	}
	reference := contract.ReferenceImage(c.task.Contract.Objective)
	for _, record := range verified {
		if record.Target == "" || !agent.VerificationClass(record.Class).SatisfiesObservation(required) {
			continue
		}
		covered := false
		for target := range diagnosed {
			if agent.TargetKeyCovers(record.Target, target) {
				covered = true
				break
			}
		}
		if !covered {
			continue
		}
		if reference != "" {
			if record.CandidateID == "" {
				return "", "", fmt.Errorf("%w: the reference-bound recovery did not bind an enumerated candidate",
					ErrUnprovenCompletion)
			}
			if !contract.SameReference(record.Reference, reference) {
				return "", "", fmt.Errorf("%w: the reference-bound recovery was not bound to %s",
					ErrUnprovenCompletion, reference)
			}
		}
		return record.CandidateID, record.Reference, nil
	}
	return "", "", fmt.Errorf("%w: the successful %s observation was not on the target observed before the change",
		ErrUnprovenCompletion, strings.ToLower(string(required)))
}

// checkCandidateArbitration mirrors the evaluator's candidate decision in the
// durable boundary. Every enumerated candidate must have a pre-change
// observation, and exactly one must have failed.
func (c *Controller) checkCandidateArbitration(change EvidenceRecord, verified []EvidenceRecord, required contract.Observation) error {
	if c.evidence == nil || len(c.evidence.Candidates) == 0 {
		return nil
	}
	class := agent.ObservationClass(required)
	candidates := scopedTaskCandidates(c.task.Contract, c.evidence.Candidates)
	// The reference image is the request's own disambiguation. The first
	// candidate bound to it is the target; every other enumerated animation
	// is an unrelated observation, not an obligation.
	if selected, ok := c.referenceScopedCandidate(change, candidates); ok {
		candidates = []agent.TargetCandidate{selected}
	}
	var failed, unobserved []string
	for _, candidate := range candidates {
		diagnosed := false
		for _, record := range c.diagnosesBefore(change) {
			if !agent.VerificationClass(record.Class).CoversClass(class) ||
				!recordMatchesCandidate(record, candidate) {
				continue
			}
			diagnosed = true
			break
		}
		passed := false
		if !diagnosed {
			for _, record := range c.verificationsBefore(change) {
				if !agent.VerificationClass(record.Class).CoversClass(class) ||
					!recordMatchesCandidate(record, candidate) {
					continue
				}
				passed = true
				break
			}
		}
		switch {
		case diagnosed:
			failed = append(failed, candidate.Selector)
		case passed:
		default:
			unobserved = append(unobserved, candidate.ID+" "+candidate.Selector)
		}
	}
	if len(unobserved) > 0 {
		return fmt.Errorf("%w: every enumerated candidate must be observed before the change; unobserved: %s",
			ErrUnprovenCompletion, strings.Join(unobserved, ", "))
	}
	if len(failed) == 0 {
		return fmt.Errorf("%w: no enumerated candidate reproduced the defect", ErrUnprovenCompletion)
	}
	if len(failed) > 1 {
		return fmt.Errorf("%w: multiple enumerated candidates reproduced the defect (%s); the request does not identify which one to repair",
			ErrUnprovenCompletion, strings.Join(failed, ", "))
	}
	for _, record := range verified {
		if recordMatchesCandidate(record, agent.TargetCandidate{Selector: failed[0]}) {
			return nil
		}
	}
	return fmt.Errorf("%w: the recovery was not on the only failing candidate %s",
		ErrUnprovenCompletion, failed[0])
}

// scopedTaskCandidates narrows a durable enumeration to the components the
// request names, matching the evaluator's arbitration scope.
func scopedTaskCandidates(intent *contract.IntentContract, candidates []agent.TargetCandidate) []agent.TargetCandidate {
	if intent == nil || intent.Grounding == nil {
		return candidates
	}
	excluded := map[string]bool{}
	for _, name := range contract.ExcludedTargetNames(intent.Objective) {
		excluded[strings.ToLower(name)] = true
	}
	var names []string
	for _, entity := range intent.Grounding.Entities {
		if entity.Optional || entity.Kind != contract.EntityTopic {
			continue
		}
		name := strings.ToLower(strings.TrimSpace(entity.Value))
		if name != "" && !excluded[name] {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return candidates
	}
	var matching []agent.TargetCandidate
	for _, candidate := range candidates {
		text := candidate.SearchText()
		blocked := false
		for name := range excluded {
			if strings.Contains(text, name) {
				blocked = true
				break
			}
		}
		if blocked {
			continue
		}
		for _, name := range names {
			if strings.Contains(text, name) {
				matching = append(matching, candidate)
				break
			}
		}
	}
	if len(matching) == 0 {
		return candidates
	}
	return matching
}

// referenceScopedCandidate returns the candidate the first reference-bound
// observation selected before the change. It mirrors the evaluator's
// referenceScope: a reference image is the request's own disambiguation, so a
// later observation of a sibling component is additional evidence, not a
// second obligation.
func (c *Controller) referenceScopedCandidate(change EvidenceRecord, candidates []agent.TargetCandidate) (agent.TargetCandidate, bool) {
	var zero agent.TargetCandidate
	if c.task.Contract == nil || len(candidates) == 0 {
		return zero, false
	}
	reference := contract.ReferenceImage(c.task.Contract.Objective)
	if reference == "" {
		return zero, false
	}
	changeSeq, changeSeqOK := c.observationSeq(change)
	var selected agent.TargetCandidate
	found := false
	bestSeq := 0
	var bestAt time.Time
	for _, record := range c.task.Context.Evidence {
		if record.Validity != EvidenceCurrent || record.Reference == "" ||
			!contract.SameReference(record.Reference, reference) {
			continue
		}
		if record.ID == change.ID {
			continue
		}
		seq := 0
		if changeSeqOK {
			resolved, ok := c.observationSeq(record)
			if !ok || resolved >= changeSeq {
				continue
			}
			seq = resolved
		} else if !record.At.Before(change.At) {
			continue
		}
		candidate, matched := candidateForRecord(candidates, record)
		if !matched {
			continue
		}
		switch {
		case !found:
			selected, found, bestSeq, bestAt = candidate, true, seq, record.At
		case changeSeqOK && seq < bestSeq:
			selected, bestSeq = candidate, seq
		case !changeSeqOK && record.At.Before(bestAt):
			selected, bestAt = candidate, record.At
		}
	}
	return selected, found
}

// candidateForRecord returns the candidate an observation bound. The explicit
// candidate id is authoritative; a selector match is the fallback for a check
// that named only the rendered target.
func candidateForRecord(candidates []agent.TargetCandidate, record EvidenceRecord) (agent.TargetCandidate, bool) {
	for _, candidate := range candidates {
		if recordMatchesCandidate(record, candidate) {
			return candidate, true
		}
	}
	return agent.TargetCandidate{}, false
}

// recordsForCandidate keeps the observations bound to one candidate.
func recordsForCandidate(records []EvidenceRecord, candidate agent.TargetCandidate) []EvidenceRecord {
	out := make([]EvidenceRecord, 0, len(records))
	for _, record := range records {
		if recordMatchesCandidate(record, candidate) {
			out = append(out, record)
		}
	}
	return out
}

func recordMatchesCandidate(record EvidenceRecord, candidate agent.TargetCandidate) bool {
	if record.CandidateID != "" && candidate.ID != "" && record.CandidateID == candidate.ID {
		return true
	}
	return candidate.Selector != "" &&
		strings.Contains(strings.ToLower(record.Target), strings.ToLower(candidate.Selector))
}

// verificationsBefore returns current supporting checks recorded before the
// change they are meant to compare with.
func (c *Controller) verificationsBefore(change EvidenceRecord) []EvidenceRecord {
	changeSeq, changeSeqOK := c.observationSeq(change)
	var out []EvidenceRecord
	for _, record := range c.task.Context.Evidence {
		if record.ID == change.ID || record.Validity != EvidenceCurrent ||
			!isVerificationEvidence(record) || record.Diagnosis || !isSupporting(record) {
			continue
		}
		if changeSeqOK {
			if seq, ok := c.observationSeq(record); ok && seq < changeSeq {
				out = append(out, record)
			}
			continue
		}
		if record.At.Before(change.At) {
			out = append(out, record)
		}
	}
	return out
}

// diagnosesBefore returns current failed observations of the change's target
// that were observed before the change.
func (c *Controller) diagnosesBefore(change EvidenceRecord) []EvidenceRecord {
	changeSeq, changeSeqOK := c.observationSeq(change)
	var out []EvidenceRecord
	for _, record := range c.task.Context.Evidence {
		if !record.Diagnosis || record.Validity != EvidenceCurrent || record.Target == "" {
			continue
		}
		if changeSeqOK {
			if seq, ok := c.observationSeq(record); ok {
				if seq < changeSeq {
					out = append(out, record)
				}
				continue
			}
		}
		if record.At.Before(change.At) {
			out = append(out, record)
		}
	}
	return out
}

// diagnosisProof records the diagnosed and recovered target identities for
// audit and revalidation.
func (c *Controller) diagnosisProof(change EvidenceRecord, verified []EvidenceRecord) ([]string, []string) {
	diagnosed := []string{}
	for _, record := range c.diagnosesBefore(change) {
		diagnosed = appendUniqueString(diagnosed, record.Target)
	}
	targets := []string{}
	for _, record := range verified {
		if record.Target != "" {
			targets = appendUniqueString(targets, record.Target)
		}
	}
	return diagnosed, targets
}

func appendUniqueString(values []string, value string) []string {
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}

// completionEventSummary states what the proof actually established. It never
// claims more evidence than the proof carries.
func completionEventSummary(kind contract.ObjectiveKind, mode contract.ExecutionMode, proof CompletionProof) string {
	switch kind {
	case contract.ObjectiveInformational:
		return "objective completed: a non-empty answer was produced (answer correctness is not verified)"
	case contract.ObjectiveExecution:
		if mode == contract.ExecutionRuntime {
			return "objective completed: the project runtime was observed ready and answering a check"
		}
		return "objective completed: a successful execution was observed"
	case contract.ObjectiveMutation:
		return "objective completed: an observed change was verified afterwards"
	default:
		return "objective completed"
	}
}

// HasCurrentChange reports whether the durable task carries a current observed
// change. It is a read-only projection for the turn evaluator: a resumed turn
// may verify a change a prior run already recorded without repeating it.
//
// It never establishes completion by itself. The task layer still requires the
// verification to follow that change and to cover the contract, so this only
// lets the runtime ask the durable completion boundary instead of refusing at
// the per-run gate.
func (c *Controller) HasCurrentChange() bool {
	if err := c.ensureLoaded(); err != nil {
		return false
	}
	_, ok := c.latestChangeRecord()
	return ok
}

// latestChangeRecord returns the newest current, supporting change observation.
func (c *Controller) latestChangeRecord() (EvidenceRecord, bool) {
	// The user asked for further work after the newest change. That change
	// answered an earlier request, so it is not the current work and cannot
	// be the change a verification is measured against. History stays in the
	// ledger; only its completion role is superseded.
	if c.evidence != nil && c.evidence.ReworkOpen() {
		return EvidenceRecord{}, false
	}
	if c.evidence != nil {
		bestID, bestSeq := "", -1
		for _, item := range c.evidence.Items {
			if !isMutationObservation(item) || item.Status != cognition.StatusKnown {
				continue
			}
			if item.Seq > bestSeq {
				bestID, bestSeq = item.ID, item.Seq
			}
		}
		if bestID != "" {
			for i := len(c.task.Context.Evidence) - 1; i >= 0; i-- {
				record := c.task.Context.Evidence[i]
				if record.Artifact == "cognition:"+bestID && isSupporting(record) {
					return record, true
				}
			}
		}
	}
	// A host may record the change directly. Fall back to the newest current
	// change record the task itself carries.
	var best EvidenceRecord
	found := false
	for _, record := range c.task.Context.Evidence {
		if !isChangeEvidence(record) || !isSupporting(record) {
			continue
		}
		if !found || record.At.After(best.At) {
			best, found = record, true
		}
	}
	return best, found
}

// verificationsAfterChange returns current supporting checks recorded after the
// change they are meant to cover. The runtime's observation order is the
// ordering authority when both records resolve to cognition items; the durable
// record timestamp is the fallback for host-recorded evidence.
func (c *Controller) verificationsAfterChange(change EvidenceRecord) []EvidenceRecord {
	changeSeq, changeSeqOK := c.observationSeq(change)
	var out []EvidenceRecord
	for _, record := range c.task.Context.Evidence {
		if record.ID == change.ID || record.Validity != EvidenceCurrent || !isVerificationEvidence(record) {
			continue
		}
		if !isSupporting(record) {
			continue
		}
		if changeSeqOK {
			if seq, ok := c.observationSeq(record); ok {
				// A single tool outcome can hold both the staged change and the
				// check that verified it. The outcome sequence cannot order the
				// two operations inside one command, so same-sequence
				// verification is accepted when the evaluator accepted it.
				if seq >= changeSeq {
					out = append(out, record)
				}
				continue
			}
			// An unordered record cannot be shown to follow the change.
			continue
		}
		if record.At.After(change.At) {
			out = append(out, record)
		}
	}
	return out
}

// observationSeq maps a task evidence record to the runtime observation order
// of the cognition item it references, when that item is still retained.
func (c *Controller) observationSeq(record EvidenceRecord) (int, bool) {
	if c.evidence == nil || !strings.HasPrefix(record.Artifact, "cognition:") {
		return 0, false
	}
	id := strings.TrimPrefix(record.Artifact, "cognition:")
	for _, item := range c.evidence.Items {
		if item.ID == id {
			return item.Seq, true
		}
	}
	return 0, false
}

// verificationEvidence returns current check observations, newest first.
func (c *Controller) verificationEvidence() []EvidenceRecord {
	var out []EvidenceRecord
	for i := len(c.task.Context.Evidence) - 1; i >= 0; i-- {
		record := c.task.Context.Evidence[i]
		if record.Validity != EvidenceCurrent || !isVerificationEvidence(record) {
			continue
		}
		if isSupporting(record) {
			out = append(out, record)
		}
	}
	return out
}

// executionEvidence returns current observations of a successful execution.
//
// A runtime objective narrows the set to live-runtime observations. A
// successful command is execution evidence, but it is not the requested
// execution when the request asked to run the project itself.
func (c *Controller) executionEvidence() []EvidenceRecord {
	runtimeRequired := c.task.Contract != nil &&
		c.task.Contract.ExecutionMode == contract.ExecutionRuntime
	var out []EvidenceRecord
	for i := len(c.task.Context.Evidence) - 1; i >= 0; i-- {
		record := c.task.Context.Evidence[i]
		if !isSupporting(record) {
			continue
		}
		if !isExecutedEvidence(record) {
			continue
		}
		if runtimeRequired && !isRuntimeEvidence(record) {
			continue
		}
		out = append(out, record)
	}
	return out
}

// isVerificationEvidence reports whether a task record is a check observation.
func isVerificationEvidence(record EvidenceRecord) bool {
	return record.Kind == EvidenceTest || strings.Contains(record.Source, "check:")
}

// requiredObservation returns the strongest observation class the contract
// requires and this runtime can measure, or "" when every requirement accepts
// any successful check.
//
// A performance requirement is deliberately excluded: no capability samples
// timing or frame cost, so it can never be satisfied by a recorded check. It is
// the completion's stated limitation, not a missing mandatory modality.
func requiredObservation(intent *contract.IntentContract) contract.Observation {
	if intent == nil {
		return ""
	}
	best := contract.Observation("")
	for _, requirement := range intent.Verification {
		if requirement.Observation == contract.ObservePerformance {
			continue
		}
		if requirement.Observation.Rank() > best.Rank() {
			best = requirement.Observation
		}
	}
	return best
}

// verificationsCoverContract reports whether every verification requirement
// the contract declares is met by at least one current check. It is a coarse
// durable check, not a replacement for the evaluator's target and behavioural
// analysis: it verifies that a check of the required kind reported coverage of
// the required scope, and refuses a generic check that covers neither.
func (c *Controller) verificationsCoverContract(records []EvidenceRecord) bool {
	if c.task.Contract == nil {
		return true
	}
	requirements := c.task.Contract.Verification
	if len(requirements) == 0 {
		return true
	}
	for _, requirement := range requirements {
		if requirement.Observation == contract.ObservePerformance {
			// No capability measures timing or frame cost, so this requirement
			// can never be covered by a recorded check. It is recorded as the
			// completion's limitation instead of refusing a proof the runtime
			// cannot produce.
			continue
		}
		covered := false
		for _, record := range records {
			if verificationCovers(record, requirement) {
				covered = true
				break
			}
		}
		if !covered {
			return false
		}
	}
	return true
}

// verificationCovers reports whether one check meets one requirement.
func verificationCovers(record EvidenceRecord, requirement contract.VerificationRequirement) bool {
	if requirement.Observation != "" &&
		!agent.VerificationClass(record.Class).SatisfiesObservation(requirement.Observation) {
		// A recorded check must have observed the required modality. The
		// evaluator already applies this rule; repeating it here keeps the
		// durable proof from accepting evidence the evaluator refused.
		return false
	}
	if check := requirement.EffectiveCheck(); check != contract.CheckAny && check != "" {
		if !strings.Contains(record.Source, "check:"+string(check)) {
			return false
		}
	}
	// A requirement that names no scope accepts any coverage; the evaluator
	// still bounds a wildcard behavioural objective to the changed packages.
	if strings.TrimSpace(requirement.Scope) == "" {
		return true
	}
	want := normalizeVerificationScope(requirement.Scope)
	if want == "*" {
		return true
	}
	got := normalizeVerificationScope(record.Scope)
	if got == "" {
		// A check whose scope was not recorded cannot be shown to cover a
		// named requirement.
		return false
	}
	if got == "*" || got == want {
		return true
	}
	return strings.HasPrefix(got, want+"/")
}

func normalizeVerificationScope(scope string) string {
	scope = strings.TrimSpace(scope)
	if scope == "*" {
		return "*"
	}
	scope = strings.TrimPrefix(scope, "./")
	scope = strings.TrimSuffix(scope, "/")
	if scope == "" {
		return "."
	}
	return scope
}

// isChangeEvidence reports whether a task record describes a definite change.
func isChangeEvidence(record EvidenceRecord) bool {
	return record.Kind == EvidenceArtifact
}

func appendUniqueEvidenceIDs(ids []string, record EvidenceRecord) []string {
	for _, existing := range ids {
		if existing == record.ID {
			return ids
		}
	}
	return append(ids, record.ID)
}

func intersects(values []string, candidates []string) bool {
	for _, value := range values {
		for _, candidate := range candidates {
			if value == candidate {
				return true
			}
		}
	}
	return false
}

func verificationSummaries(records []EvidenceRecord) []string {
	const limit = 8
	out := make([]string, 0, limit)
	for _, record := range records {
		if len(out) >= limit {
			break
		}
		out = append(out, boundText(record.Summary, maxEvidenceSummaryBytes))
	}
	return out
}
