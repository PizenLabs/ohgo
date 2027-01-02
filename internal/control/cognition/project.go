package cognition

import (
	"fmt"
	"strings"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// ProjectorOptions bounds what a projection may retain.
type ProjectorOptions struct {
	// StateBlockBytes bounds the runtime state block. Zero uses the default.
	StateBlockBytes int
	// StateBlockItems bounds evidence lines in the state block.
	StateBlockItems int
	// ExactKeepBytes is the largest exact result sent without excerpting.
	//
	// The bound is per observation, deliberately: a result's wire form must be
	// a function of the result alone. Deciding it from the conversation's
	// current length (a "newest N" window, a total-size budget that a growing
	// history reallocates) means re-rendering an already-sent message on a
	// later turn, which invalidates every cached token after it. Aggregate
	// growth is compaction's job, where reduction is an explicit transition.
	ExactKeepBytes int
	// DiagnosticKeepBytes bounds an exact error or check result.
	DiagnosticKeepBytes int
	// ExternalKeepBytes bounds external content retained verbatim. Provenance
	// and the untrusted envelope are always preserved.
	ExternalKeepBytes int
	// StructuralKeepBytes bounds exact structural observations (grep, symbols,
	// graph, refs, structure). Coordinates are the payload the model needs to
	// avoid repeating the query; a 360-byte summary discards them and causes
	// the redundant exploration this cap exists to prevent.
	StructuralKeepBytes int
	// VerificationTurns caps turns spent at the verification boundary after a
	// change without a passing check. Zero uses MaxVerifyObservationTurns.
	VerificationTurns int
	// QuarantineProbes caps the read-only probe requests granted when the
	// verification window closes on a timing flake. Zero uses
	// MaxQuarantineProbeTurns. The quarantine never widens the surface: it
	// withholds side-effecting capabilities and keeps observation/probe ones.
	QuarantineProbes int
	// RepairTurns caps edit/repair mutations performed after a failed check.
	// It is a phase budget separate from VerificationTurns: once spent, the
	// mutation surface closes and the verification phase keeps its own full
	// window for a final evidence pass. Zero uses MaxRepairTurns.
	RepairTurns int
	// Degraded marks a capability-derived degraded design mode: broad
	// repository-design evidence depth is reduced for a small execution
	// envelope, while mutation scope, verification obligations, failure
	// handling, and process cleanup remain unchanged.
	Degraded bool
}

// DefaultProjectorOptions returns the built-in bounds.
func DefaultProjectorOptions() ProjectorOptions {
	return ProjectorOptions{
		StateBlockBytes: DefaultStateBlockBytes,
		StateBlockItems: DefaultStateBlockItems,
		// A source read is the evidence synthesis explains architecture from.
		// The evidence ledger already retains 16 KiB per exact observation, so
		// excerpting the same result to 4 KiB in the request was discarding the
		// implementation the answer had just read. The bound is still per
		// result, so the cache-stable wire form does not depend on history
		// length; compaction remains the aggregate bound.
		ExactKeepBytes:      16 * 1024,
		DiagnosticKeepBytes: 8192,
		ExternalKeepBytes:   4096,
		StructuralKeepBytes: 8192,
		VerificationTurns:   MaxVerifyObservationTurns,
		QuarantineProbes:    MaxQuarantineProbeTurns,
		RepairTurns:         MaxRepairTurns,
	}
}

// normalized fills non-positive options with their defaults.
func (o ProjectorOptions) normalized() ProjectorOptions {
	defaults := DefaultProjectorOptions()
	if o.StateBlockBytes <= 0 {
		o.StateBlockBytes = defaults.StateBlockBytes
	}
	if o.StateBlockItems <= 0 {
		o.StateBlockItems = defaults.StateBlockItems
	}
	if o.ExactKeepBytes <= 0 {
		o.ExactKeepBytes = defaults.ExactKeepBytes
	}
	if o.DiagnosticKeepBytes <= 0 {
		o.DiagnosticKeepBytes = defaults.DiagnosticKeepBytes
	}
	if o.ExternalKeepBytes <= 0 {
		o.ExternalKeepBytes = defaults.ExternalKeepBytes
	}
	if o.StructuralKeepBytes <= 0 {
		o.StructuralKeepBytes = defaults.StructuralKeepBytes
	}
	if o.VerificationTurns <= 0 {
		o.VerificationTurns = defaults.VerificationTurns
	}
	if o.QuarantineProbes <= 0 {
		o.QuarantineProbes = defaults.QuarantineProbes
	}
	if o.RepairTurns <= 0 {
		o.RepairTurns = defaults.RepairTurns
	}
	return o
}

// Projector builds a task-shaped view of the next model request.
//
// It owns the evidence state pointer it is given: the runtime observes every
// completed tool outcome into that state, and the task layer persists it at
// checkpoint boundaries. A Projector is used by one run goroutine and is not
// safe for concurrent use.
type Projector struct {
	// Shape is the task shape for this turn.
	Shape TaskShape
	// Evidence is the durable evidence state. It is updated in place.
	Evidence *EvidenceState
	// Facts is the cheap workspace probe.
	Facts RepositoryFacts
	// Options bounds the projection.
	Options ProjectorOptions
	// Advisor is optional promoted execution experience. It may reorder the
	// already-constructed tool surface and append bounded advisory hints. It
	// never widens the surface, grants authority, or changes evidence.
	Advisor ExperienceAdvisor
	// TaskID binds advice to the task whose outcome will judge it. Empty is a
	// session-shaped run with no task identity; predictions then use the
	// engine's configured identity.
	TaskID string
	// Now is the clock seam for the investigation wall-clock budget. Nil uses
	// time.Now.
	Now func() time.Time
	// startedAt records the first projection time of this run's wall-clock
	// investigation budget.
	startedAt time.Time

	// progress tracks consecutive completed turns that did not advance the
	// task. It is runtime-only state for one run; a new run starts fresh.
	progress progressTracker
	// liveness is the graduated trajectory-liveness state derived from the
	// same completed turns. It is runtime-only control-plane state.
	liveness livenessTracker
	// preActionTurns counts projections spent observing before the requested
	// change or execution is applied. It is a semantic bound, separate from the
	// generic no-progress counter: novelty does not satisfy an action, so a
	// survey that keeps finding new files is still bounded. It covers the
	// explore and act stages together, because those stages name different
	// evidence states, not different budgets, and a per-stage window let one
	// phase quietly double the other.
	preActionTurns int
	// preActionExecuted reports that a finished command ran while the projection
	// was still observing before the action. The runtime cannot attribute a
	// change to an opaque process, so the closure must say the change was not
	// observed instead of claiming it was never applied.
	preActionExecuted bool
	// verifyTurns counts projections spent at the verification boundary
	// without a successful check.
	verifyTurns int
	// quarantined reports that the verification stall was classified as a
	// timing flake and the surface is held open for read-only probes instead
	// of closing every tool. It clears when the stage leaves verification or
	// new work restarts the window.
	quarantined bool
	// quarantineTurns counts the read-only probe requests already granted
	// while quarantined, including the current one. A spent budget escalates
	// to the ordinary review boundary.
	quarantineTurns int
	// verificationActionTurns counts non-action turns after the runtime has
	// supplied a selector candidate and the check path. It is a convergence
	// bound, separate from the verification budget, and resets on a real check
	// attempt or a change.
	verificationActionTurns int
	// repairTurns counts edit/repair mutations performed after a failed
	// verification attempt. It bounds repair cycles independently of the
	// verification window; when the budget is spent the mutation surface
	// closes and verification keeps its own full window for a final evidence
	// pass.
	repairTurns int
	// verificationFailed reports that an executed verification attempt failed
	// and no later successful verification has cleared it. Only this arms the
	// repair counter: read and diagnostic turns at the verification boundary
	// while a multi-file change is still being written are implementation
	// work, not repairs.
	verificationFailed bool
	// repairBudgetSpent latches once repairTurns reaches the repair budget.
	repairBudgetSpent bool
	// conclusionTurns counts projections whose only missing requirement is the
	// terminal investigation verdict.
	conclusionTurns int
	// baselineRecoveryTurns counts projections that kept the check surface open
	// after the no-progress bound named a missing pre-change baseline. It is a
	// bounded recovery window, not a second unlimited survey.
	baselineRecoveryTurns int
	// delegationSetupTurns bounds reconnaissance before a conductor request
	// launches the delegated agent. It prevents successful help/environment
	// probes from being counted as task progress forever while still giving the
	// model enough turns to discover the delegation command.
	delegationSetupTurns int
	// delegationSeq is the last delegation lifecycle transition already
	// credited as progress. Repeated views of the same unchanged child state
	// are not progress.
	delegationSeq int
	// noNewEvidenceTurns counts consecutive completed investigation turns that
	// added no novel evidence and executed no probe. It is the semantic
	// no-new-evidence bound; repeated reads and bookkeeping cannot reset it.
	noNewEvidenceTurns int
	// investigationBudgetExhausted latches once the read-only investigation
	// observation budget is spent, so the terminal conclusion is forced even
	// if a later projection would otherwise look like new progress.
	investigationBudgetExhausted bool
}

// progressTracker is the semantic no-progress circuit breaker.
//
// The first projection seeds the comparison without counting a stall, because
// a resumed run is expected to re-establish its immediate context. A later
// turn is progress only when the runtime can name what changed; repeated
// observation of the same boundary is not.
type progressTracker struct {
	seeded   bool
	lastTurn int
	stage    Stage
	missing  string
	kind     BlockKind
	stalled  int
	// failedActionTurns counts consecutive turns that attempted a workspace
	// change and had every attempt refused or fail. A successful edit or check
	// resets it; a read does not, because reading the same file again does not
	// repair a stale edit anchor or an approval refusal.
	failedActionTurns int
	lastActionFailure string
}

// trackProgress records whether the completed turns since the last projection
// changed the task boundary, and reports what those turns did.
//
// During verification, novelty is deliberately not progress: the task already
// has a change waiting for its check, and another read cannot close that
// obligation. A successful check or a corrective change is progress. Outside
// verification, new evidence and a changed stage/requirement/blocker are
// progress, so ordinary exploration is not cut short.
//
// Waiting at the verification boundary is bounded by verifyTurns, a dedicated
// window that restarts on a new change. The generic counter must not also count
// those turns: with a smaller bound it closed the surface after four reads
// while the model was still implementing the change, before the window that
// exists to bound exactly that wait could end.
//
// An action boundary follows the same rule. Its deliverable is a command or a
// change, and a finished execution is work even when the runtime cannot
// attribute a write to it: an opaque interpreter, a formatter, or a build can
// change the workspace without naming a target. The shape's pre-action window
// bounds that phase. A recorded run applied its color change through a python
// heredoc, then the four shell observations that confirmed it were counted as
// no progress and the task was closed mid-implementation ("no change …
// advanced the task") while the model was moving to the next planned item.
func (p *Projector) trackProgress(shape TaskShape, turns []agent.Turn, suff Sufficiency, novel int) turnActivity {
	tracker := &p.progress
	var activity turnActivity
	if !tracker.seeded {
		tracker.seeded = true
		tracker.lastTurn = len(turns)
		tracker.stage = suff.Stage
		tracker.missing = strings.Join(suff.Missing, "\x00")
		tracker.kind = suff.Kind
		p.liveness.seed(len(turns))
		activity.seeded = true
		return activity
	}
	if len(turns) <= tracker.lastTurn {
		return activity
	}
	startTurn := tracker.lastTurn
	completed := turns[tracker.lastTurn:]
	advanced := false
	// A command that finished is the action this boundary asked for. Its exit
	// status does not change that: a completed non-zero command is a negative
	// observation the next turn can use, and a shell write is often opaque.
	executionProgress := preActionObservation(shape, suff)
	actionAttempts := 0
	actionSucceeded := false
	actionFailed := false
	lastActionFailure := ""
	// A turn the provider aborted with malformed tool syntax produced neither
	// an attempt nor an answer. The loop spends its one recovery on it, so
	// charging it to a semantic window shortens the model's budget for a
	// failure it never saw and cannot avoid. Only a batch made entirely of
	// such turns is exempt: a protocol failure next to a real observation is
	// still a turn the model acted in.
	semantic := false
	substantive := false
	sawOutcome := false
	allRefused := true
	action := false
	for _, turn := range completed {
		if len(turn.Results) == 0 && turn.Assistant.ProtocolResidue {
			continue
		}
		if isInvocationCorrectionTurn(turn) {
			// A schema/invocation rejection is harness feedback, not an
			// observation attempt. It must not consume a stage window or the
			// no-progress breaker before the model can submit corrected
			// arguments, but its failure identity is retained so a later
			// identical refusal is still recognizable as a loop.
			p.liveness.rememberCorrectionRejections(turn)
			continue
		}
		semantic = true
		if !bookkeepingOnlyTurn(turn) {
			substantive = true
		}
		for _, outcome := range turn.Results {
			sawOutcome = true
			if outcome.Refused() {
				if mutationAction(outcome) {
					actionAttempts++
					actionFailed = true
					lastActionFailure = outcome.Result.Text
				}
				continue
			}
			allRefused = false
			if outcome.Result.EnvelopeFragment != nil {
				// A staged fragment advances a fragmented transaction but has
				// not changed the workspace: it is neither a failed action nor
				// a verification attempt. The harness bounds the sequence, so
				// the planner must not count it toward the failed-action
				// breaker or close the surface while the model is compliant.
				advanced = true
				continue
			}
			// A verification attempt or a mutation is the action the
			// verification boundary is waiting for. A control refusal is not:
			// the plan was declined before it observed anything, so it must not
			// reset the convergence window either.
			switch outcome.ToolName {
			case "verify", "edit", "write", "delete":
				action = true
			}
			// Executes means the process ran; Finished means it reached a
			// terminal state. A failure still ran, and its output is a fact the
			// next turn can use, so the flag is set before the error skip.
			checkObservation := (outcome.Result.Verifies || outcome.Result.Diagnosis != nil) &&
				!outcomeMayHaveMutated(outcome)
			pureObservation := shape.Kind == contract.ObjectiveMutation &&
				(outcome.Result.Observation || checkObservation)
			if outcome.Result.Executes && outcome.Result.Finished {
				activity.executed = true
				if !pureObservation {
					// A pure read-only inspection in a mutation objective is an
					// observation, not an action attempt. Any other finished
					// process is the requested action or may have changed state
					// the static classifier cannot attribute.
					activity.actionAttempt = true
					if !outcome.Result.Observation || outcomeMayHaveMutated(outcome) {
						activity.mayMutate = true
					}
				}
			}
			if outcome.Result.Executes && outcome.Result.Finished && !pureObservation &&
				(executionProgress || (shape.Kind == contract.ObjectiveInformational && shape.Investigation)) {
				// A read-only/probe investigation advances on executed probes,
				// not only on BUILD-style repository mutations. A pure
				// inspection in a mutation objective advances only through the
				// evidence frontier, never from its process exit.
				advanced = true
			}
			if mutationAction(outcome) {
				actionAttempts++
				if outcome.Result.IsError || !outcome.Result.Mutates {
					actionFailed = true
					lastActionFailure = outcome.Result.Text
				} else {
					actionSucceeded = true
				}
			}
			if outcome.Result.Verifies && !outcome.Result.IsError {
				actionSucceeded = true
				activity.verificationPassed = true
			}
			if failedVerificationAttempt(outcome) {
				activity.verificationFailed = true
			}
			if outcome.ToolName == "artifact" && !outcome.Result.IsError && !outcome.Refused() {
				// Recording a finding or implemented change is a task state
				// transition, not another verification retry. It resets the
				// boundary wait so a multi-phase finding -> change -> check
				// handoff is not cut short by the retry cap.
				activity.verificationProgress = true
			}
			if browserInteractionProgress(outcome) {
				// A dispatched interaction or a first-time assertion failure is
				// new runtime evidence: the page state may have moved, or the
				// hypothesis just learned why it did not. Only an identical
				// repeated failure is not progress; the tool counts that
				// repetition itself.
				advanced = true
			}
			if outcome.Result.IsError {
				// A refused answer plan is the publication protocol's explicit
				// blocker: it names the missing observation and the permitted
				// repair. It advances the boundary so the generic breaker
				// cannot preempt the plan's own bounded attempts. The loop
				// withdraws the plan once that window is spent, so this is not
				// an unbounded licence to keep observing.
				if outcome.Result.FailureClass == agent.ToolFailureAnswerPlan {
					advanced = true
				}
				continue
			}
			if outcome.Result.Mutates || (outcome.Authorization != nil && outcome.Authorization.Mutates) {
				activity.mutated = true
			}
			if outcome.Result.Mutates || outcome.Result.Verifies {
				advanced = true
			}
		}
	}
	if hasConstraint(shape.Constraints, "delegation_required") {
		if delegationCompleted(p.Evidence) {
			actionSucceeded = true
			advanced = true
		} else if delegationObserved(p.Evidence) {
			// A launched-but-unfinished or failed child advances the task only
			// when the lifecycle actually changed. Without this, one launch
			// kept the breaker disabled for the rest of the run.
			if seq := p.Evidence.Delegation.Seq; seq > p.delegationSeq {
				p.delegationSeq = seq
				advanced = true
			}
		} else if (activity.executed || (sawOutcome && allRefused)) && p.delegationSetupTurns < 20 {
			// Conductor setup includes probes, denied outside-workspace guesses,
			// and help commands. Keep the delegation window open long enough for
			// the model to recover from a bad first path and launch the child.
			p.delegationSetupTurns++
			advanced = true
		}
	}
	activity.onlyProtocolFailure = len(completed) > 0 && !semantic
	if activity.onlyProtocolFailure {
		tracker.lastTurn = len(turns)
		return activity
	}
	// A control refusal is not a verification attempt. Refusing a plan that
	// names a port the runtime does not own tells the model to change the
	// plan, not that the requested observation failed; charging it to the
	// verification window can exhaust the run before the model can retry the
	// safe form. A batch that also contains real work still counts.
	activity.refusedOnly = sawOutcome && allRefused
	activity.bookkeepingOnly = semantic && !substantive
	activity.action = action
	activity.failedActionOnly = actionAttempts > 0 && !actionSucceeded && actionFailed
	activity.actionSucceeded = actionSucceeded
	activity.actionFailure = lastActionFailure
	if !activity.seeded {
		if activity.failedActionOnly {
			tracker.failedActionTurns++
			tracker.lastActionFailure = activity.actionFailure
		} else if actionSucceeded {
			tracker.failedActionTurns = 0
			tracker.lastActionFailure = ""
		}
	}
	changedBoundary := suff.Stage != tracker.stage || strings.Join(suff.Missing, "\x00") != tracker.missing ||
		suff.Kind != tracker.kind
	if changedBoundary || (suff.Stage != StageVerify && novel > 0) {
		advanced = true
	}
	if advanced || suff.Stage == StageVerify {
		tracker.stalled = 0
	} else {
		tracker.stalled++
	}
	tracker.lastTurn = len(turns)
	tracker.stage = suff.Stage
	tracker.missing = strings.Join(suff.Missing, "\x00")
	tracker.kind = suff.Kind
	p.liveness.observe(shape, completed, startTurn, novel, changedBoundary, suff.Stage, len(turns)-1)
	return activity
}

// bookkeepingOnlyTurn reports whether a completed turn only maintained local
// task bookkeeping. Todo updates are useful planning state but are not a
// verification attempt or a task survey, so they must not charge the
// verification boundary.
func bookkeepingOnlyTurn(turn agent.Turn) bool {
	if len(turn.Results) == 0 {
		return false
	}
	for _, outcome := range turn.Results {
		if outcome.ToolName != "todo" {
			return false
		}
	}
	return true
}

// onlyInvestigationConclusionMissing reports the one remaining requirement.
func onlyInvestigationConclusionMissing(missing []string) bool {
	return len(missing) == 1 && missing[0] == "investigation_conclusion"
}

// conclusionWindowExhausted reports that the bounded investigation observation
// window is spent and the terminal verdict is the only required next action.
func conclusionWindowExhausted(shape TaskShape, p *Projector, suff Sufficiency) bool {
	if p == nil || suff.State == Sufficient || suff.Stage == StageAnswer || suff.Stage == StageComplete {
		return false
	}
	if p.investigationBudgetExhausted && suff.Kind == BlockNone {
		return true
	}
	if suff.State != Insufficient || !onlyInvestigationConclusionMissing(suff.Missing) {
		return false
	}
	return p.conclusionTurns >= ConclusionObservationAllowance(shape)
}

// investigationObservationProgress reports whether a turn advanced a
// read-only/probe investigation. New evidence and a completed probe are work
// even when no repository mutation is attributed; BUILD's mutation progress
// must not be the only progress the control plane recognizes.
func investigationObservationProgress(shape TaskShape, activity turnActivity, novel int) bool {
	if shape.Kind != contract.ObjectiveInformational {
		return false
	}
	if novel > 0 || activity.executed || activity.mutated || activity.actionSucceeded {
		return true
	}
	return false
}

// browserInteractionProgress reports a live-browser outcome that advanced the
// investigation: a dispatched act, or an assert failure the tool has not
// already observed identically. The tool publishes the repeat count in
// Details; a second identical failure cannot change the next decision, so it
// must not keep the run alive forever.
func browserInteractionProgress(outcome agent.ToolOutcome) bool {
	if outcome.ToolName != "browser_live" || outcome.Refused() {
		return false
	}
	details := detailsMap(outcome.Result.Details)
	switch detailString(details, "operation") {
	case "act":
		return !outcome.Result.IsError
	case "assert":
		return outcome.Result.IsError && detailInt(details, "repeat") <= 1
	}
	return false
}

// isInvocationCorrectionTurn reports a turn made only of request-level
// contract rejections (malformed arguments, invalid target/selector, unknown
// tool, unsupported operation). Nothing executed and no observation was made,
// so semantic windows must not count it.
func isInvocationCorrectionTurn(turn agent.Turn) bool {
	if len(turn.Results) == 0 {
		return false
	}
	for _, outcome := range turn.Results {
		if outcome.Refused() || !outcome.Result.ContractRejection() {
			return false
		}
	}
	return true
}

// outcomeMayHaveMutated reports whether a finished outcome could have changed
// the workspace: a definite mutation, a classified write attempt, or an
// authorization that permitted mutation. A pure read-only observation carries
// none of these and is therefore an observation, not workspace work.
func outcomeMayHaveMutated(outcome agent.ToolOutcome) bool {
	return outcome.Result.Mutates || outcome.Result.MutationAttempt ||
		(outcome.Authorization != nil && outcome.Authorization.Mutates)
}

// mutationAction reports whether one outcome attempted to change the
// workspace. The attempt flag is load-bearing for a failed inline shell
// rewrite: the command's own syntax does not name a file, so without it a
// failed python heredoc would look like an ordinary probe and never bound.
func mutationAction(outcome agent.ToolOutcome) bool {
	switch outcome.ToolName {
	case "edit", "write", "delete":
		return true
	}
	if outcome.Result.MutationAttempt || outcome.Result.Mutates {
		return true
	}
	return outcome.Authorization != nil && outcome.Authorization.Mutates
}

// failedVerificationAttempt reports whether one completed outcome is an
// executed verification attempt that failed. A control refusal or a malformed
// invocation verified nothing and must not arm repair accounting. The check
// tool reports a failed run as an error even when no structured diagnosis was
// produced; recognized shell checks and verify carry
// ToolFailureVerification.
func failedVerificationAttempt(outcome agent.ToolOutcome) bool {
	if outcome.Refused() || !outcome.Result.IsError {
		return false
	}
	switch outcome.Result.FailureClass {
	case agent.ToolFailureInvalidArgument, agent.ToolFailureInvalidSelector,
		agent.ToolFailureInvalidTarget, agent.ToolFailureInvocationRejected,
		agent.ToolFailureAnswerPlan, agent.ToolFailureCorrectionBudget:
		return false
	}
	if outcome.ToolName == "check" {
		return true
	}
	return outcome.Result.FailureClass == agent.ToolFailureVerification
}

// turnActivity is what the completed turns definitely did, as opposed to what
// the model said about them. A stage-scoped bound restarts on it: a change is
// new work, so the wait for its check starts over.
type turnActivity struct {
	// mutated reports a change the runtime admitted and observed.
	mutated bool
	// executed reports that at least one completed turn started a process and
	// observed it finish.
	executed bool
	// actionAttempt reports a finished process that is the requested action or
	// may have changed state the classifier cannot attribute. Only an action
	// attempt is exempt from the pre-action observation window.
	actionAttempt bool
	// mayMutate reports an action attempt the runtime cannot prove read-only.
	// It is what makes the pre-action closure say the change was "not observed"
	// instead of "not performed".
	mayMutate bool
	// onlyProtocolFailure reports that every completed turn in the batch was a
	// provider tool-syntax failure the loop is recovering from. It is a
	// protocol defect, not a failed action, so it must not consume a semantic
	// window (verification, observation, or conclusion).
	onlyProtocolFailure bool
	// refusedOnly reports that every observed call in the batch was a control
	// refusal. The environment declined the request before it could observe
	// anything, so the batch is not a verification attempt and must not
	// consume the verification window.
	refusedOnly bool
	// action reports that a non-refused call attempted the verification or
	// changed the target. It resets the verification action window; a survey
	// does not.
	action bool
	// failedActionOnly reports that this batch attempted a workspace change
	// and every such attempt was refused or failed. It is not a verification
	// attempt, so it must not consume the verification wait.
	failedActionOnly bool
	// actionSucceeded reports a successful mutation or check in this batch. It
	// resets the consecutive failed-action counter.
	actionSucceeded bool
	// verificationProgress reports a successful task artifact recording (a
	// finding or implemented change) that is meaningful progress rather than
	// another verification retry.
	verificationProgress bool
	// verificationFailed reports that an executed check or verification
	// attempt failed. It arms repair accounting; an ordinary read, probe, or
	// diagnostic command at the verification boundary does not.
	verificationFailed bool
	// verificationPassed reports that a verification attempt succeeded. A
	// later failure is a new cycle, and a success clears the prior failure so
	// only corrective mutations after a failed check count as repairs.
	verificationPassed bool
	// bookkeepingOnly reports that every semantic turn in the batch only
	// updated task bookkeeping (todo). It is not a verification attempt and
	// must not consume the verification window.
	bookkeepingOnly bool
	// actionFailure is the last model-facing failure text, for the stop reason.
	actionFailure string
	// seeded reports that this projection established the progress baseline. A
	// resumed or first projection is context re-establishment, not a survey
	// turn, so it must not open the convergence window.
	seeded bool
}

// blockFailedActions closes a run whose only change attempts were refused or
// failed. It is separate from the verification wait: there is no change to
// verify, so reporting a missing check would describe a different failure.
func (p *Projector) blockFailedActions(suff *Sufficiency) {
	if suff == nil || p.progress.failedActionTurns < MaxFailedActionTurns {
		return
	}
	if suff.Kind != BlockNone && suff.Kind != BlockProgressStalled {
		return
	}
	detail := bound(strings.Join(strings.Fields(p.progress.lastActionFailure), " "), 300)
	if detail == "" {
		detail = "the last workspace edit or shell rewrite failed"
	}
	suff.State = Blocked
	suff.Stage = StageBlocked
	suff.Kind = BlockActionRefused
	suff.Reasons = append(suff.Reasons, fmt.Sprintf(
		"the requested change was not applied: %d consecutive turns of edit or shell attempts were refused or failed; last: %s",
		p.progress.failedActionTurns, detail))
	suff.Next = []string{
		"approve the edit or correct its target and anchor, then resume; do not repeat the same refused call",
	}
	suff.Conclusion = &agent.RunConclusion{
		Status: agent.ConclusionUnresolved,
		Reason: agent.ConclusionChangeNotApplied,
		Summary: fmt.Sprintf(
			"the requested change was not applied: %d consecutive turns of edit or shell attempts were refused or failed. No successful verification check followed; the task remains resumable. Last failure: %s.",
			p.progress.failedActionTurns, detail),
	}
}

// stall applies the semantic stop to a sufficiency verdict that has not
// advanced for the configured number of turns.
func (p *Projector) stall(suff *Sufficiency, execution ExecutionState) bool {
	if suff == nil || p.progress.stalled < MaxConsecutiveNoProgress {
		return false
	}
	if suff.State == Sufficient || suff.Stage == StageAnswer || suff.Stage == StageComplete {
		// A complete evidence state is the answer boundary, not a progress
		// stall. Bookkeeping after a recorded conclusion must never overwrite
		// a truthful SUFFICIENT verdict.
		return false
	}
	if suff.Kind != BlockNone && suff.Kind != BlockProgressStalled {
		// Capability, refusal, and verification boundaries keep their own
		// truthful classification; the generic no-progress breaker must not
		// overwrite a more specific blocker.
		return false
	}
	if onlyInvestigationConclusionMissing(suff.Missing) {
		// The bounded conclusion window owns this state: it forces conclude
		// while keeping conclude offered, instead of closing the surface and
		// demanding a verdict it also withdrew.
		return false
	}
	previousKind := suff.Kind
	suff.State = Blocked
	suff.Stage = StageBlocked
	suff.Kind = BlockProgressStalled
	suff.Reasons = append(suff.Reasons,
		fmt.Sprintf("no meaningful task progress for %d consecutive turns: no change, verification, required evidence, or blocker advanced the task", p.progress.stalled))
	if missingBaseline(suff.Missing) && !execution.Mutated &&
		(previousKind == BlockNone || previousKind == BlockProgressStalled) {
		// The check tool stays offered for a missing baseline, so the next
		// action is the baseline itself, not a report. A URL, service, or
		// selector error can be corrected on the next turn.
		suff.Next = append([]string{"the check tool is still offered; run the required baseline on a target that currently lacks the behavior, then change the repository"}, suff.Next...)
	} else {
		suff.Next = []string{"report the remaining evidence gap and require review; do not repeat the same observation"}
	}
	return true
}

// MaxBaselineRecoveryTurns bounds the extra window after a missing-baseline
// stall. The model gets a chance to run verify without a service block or on a
// static target; if it still does not act, the terminal conclusion carries the
// blocker and next step.
const MaxBaselineRecoveryTurns = 4

// terminalRunConclusion is the runtime-authored outcome for a terminal block.
// It is used when the model produced no publishable final answer: the host can
// then render what completed, what stopped, and the next action instead of an
// unexplained hard stop.
func terminalRunConclusion(shape TaskShape, suff *Sufficiency, execution ExecutionState) *agent.RunConclusion {
	reason := agent.ConclusionProgressStalled
	blocked := "the run stopped after consecutive turns without a change, a successful check, or a new blocker."
	next := "Refine the request or resume the task after resolving the named blocker."
	if shape.Kind == contract.ObjectiveInformational && onlyInvestigationConclusionMissing(suff.Missing) {
		blocked = "the run stopped after consecutive turns without recording the required investigation conclusion."
		next = "Record SAFE, BUG, or UNRESOLVED with the evidence already observed, or report the remaining material gap and resume the task."
	}
	switch {
	case suff.Kind == BlockCapabilityFailure:
		reason = agent.ConclusionCapabilityUnavailable
		blocked = "the runtime cannot perform a capability the objective requires."
		next = "Change the runtime capability or narrow the objective; another turn cannot change the limit."
	case suff.Kind == BlockActionRefused:
		reason = agent.ConclusionChangeNotApplied
		blocked = "the requested change was not applied: consecutive edit or shell attempts were refused or failed."
		next = "Approve the edit or correct the target and anchor, then resume; do not repeat the refused call."
	case suff.Kind == BlockEnvironmentBlocker:
		reason = agent.ConclusionVerificationNotEstablished
		blocked = "verification is blocked by a pre-existing missing path outside the current change."
		next = "Restore the missing prerequisite or repair the environment, then resume and re-run the check."
	case suff.Kind == BlockVerificationStalled:
		reason = agent.ConclusionVerificationNotEstablished
		blocked = "the requested verification was not established within the bounded verification window."
		next = "Run the required check on the changed target; if the endpoint is already serving, call verify without a service block."
		if missingInteractionVerification(suff.Missing) {
			if execution.VerifiedAfterMutation {
				blocked = "the implementation was written and an earlier check or page observation passed, but the required live interaction proof (act then assert on the control) was not established within the bounded verification window; the code was not shown to be broken."
			} else {
				blocked = "the required live interaction proof (act then assert on the control) was not established within the bounded verification window."
			}
			next = "Reuse the live target (background jobs stay alive across a resumable review); use browser_live act on the control — click, or press then release for hold controls — then assert the resulting state transition; if the page is not open, start the background job and open its URL first. If browser_live cannot complete the interaction, declare a deterministic verify script check with kind=script, assertion=interaction, and a command that exits non-zero unless the state transition holds."
		}
	case shape.Kind == contract.ObjectiveMutation && shape.DiagnosisRequired &&
		(containsString(suff.Missing, "hypothesis") || hasRequirementPrefix(suff.Missing, "diagnosis:")):
		reason = agent.ConclusionDiagnosisNotEstablished
		blocked = "no reproduced defect or confirmed hypothesis was established on a concrete target before changing the repository."
		next = "Reproduce the defect with a failing check on a specific file or symbol (or name the target and failing behavior), then resume."
	case missingBaseline(suff.Missing) && !execution.Mutated:
		reason = agent.ConclusionBaselineNotEstablished
		blocked = "the requested additive behavior was not observed absent on a static target before the change, so the addition cannot be attributed."
		next = "Run the required check on a target that currently lacks the behavior; if the page is already served, call verify without a service block against that URL, then apply the change and run the same check again."
	}

	completed := observedRunProgressSummary(shape, suff, execution)
	summary := completed + " Blocked: " + blocked + " Next: " + next
	if len(suff.Reasons) > 0 {
		summary += " Evidence: " + bound(strings.Join(uniqueStrings(suff.Reasons), "; "), 360) + "."
	}
	return &agent.RunConclusion{
		Status:  agent.ConclusionUnresolved,
		Reason:  reason,
		Summary: bound(summary, 720),
	}
}

// missingInteractionVerification reports whether the missing evidence set
// names the live interaction proof. Both spellings are produced by the
// sufficiency frontier: the derived requirement key and the verification
// observation key.
func missingInteractionVerification(missing []string) bool {
	for _, key := range missing {
		if key == "interaction_verification" || key == "verification:interaction" {
			return true
		}
	}
	return false
}

// observedRunProgressSummary describes what the run actually observed without
// applying BUILD's repository-change requirement to read-only investigations.
func observedRunProgressSummary(shape TaskShape, suff *Sufficiency, execution ExecutionState) string {
	if shape.Kind == contract.ObjectiveInformational && !execution.Mutated {
		if onlyInvestigationConclusionMissing(suff.Missing) {
			if len(execution.Verifications) > 0 || execution.Executed {
				return "The investigation ran commands/checks and observed repository evidence, but did not record the required verdict."
			}
			return "The investigation observed repository evidence, but did not record the required verdict."
		}
		return "The investigation observed repository evidence; no repository change was requested."
	}
	switch {
	case execution.Mutated && execution.VerifiedAfterMutation:
		return "A repository change was observed and a successful check followed it."
	case execution.Mutated:
		return "A repository change was observed, but no successful check followed it."
	case execution.ActionExecuted:
		return "A command completed, but no repository change was attributed to it."
	case execution.Executed:
		return "Read-only inspection commands completed; no repository change was observed."
	default:
		return "No repository change was observed."
	}
}

// preActionObservation reports whether this projection is still observing
// before the change or execution the request asked for.
//
// The explore and act stages name different evidence states, not different
// budgets: in both the deliverable is an action, and another observation cannot
// satisfy it. Counting them separately would let a stage transition reset the
// window, so one phase could spend the budget twice.
func preActionObservation(shape TaskShape, suff Sufficiency) bool {
	if suff.Kind != BlockNone {
		return false
	}
	if shape.Kind != contract.ObjectiveMutation && shape.Kind != contract.ObjectiveExecution {
		return false
	}
	return suff.Stage == StageExplore || suff.Stage == StageAct
}

// hasRequirementPrefix reports whether any missing requirement starts with
// prefix (for example "diagnosis:" for a class-specific diagnosis key).
func hasRequirementPrefix(missing []string, prefix string) bool {
	for _, item := range missing {
		if strings.HasPrefix(item, prefix) {
			return true
		}
	}
	return false
}

// preActionDeliverable names the action the observation window is waiting for.
func preActionDeliverable(shape TaskShape) string {
	if shape.Kind == contract.ObjectiveExecution {
		return "execution"
	}
	return "change"
}

func (p *Projector) now() time.Time {
	if p != nil && p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

// NewProjector returns a projector for one turn.
func NewProjector(shape TaskShape, evidence *EvidenceState, facts RepositoryFacts) *Projector {
	if evidence == nil {
		evidence = NewEvidenceState()
	}
	return &Projector{Shape: shape, Evidence: evidence, Facts: facts, Options: DefaultProjectorOptions()}
}

// Project implements the agent projection seam.
func (p *Projector) Project(req agent.ProjectionRequest) agent.ProjectionResult {
	if p == nil {
		return agent.ProjectionResult{}
	}
	if p.Evidence == nil {
		p.Evidence = NewEvidenceState()
	}
	options := p.Options.normalized()
	// The degraded flag is capability-derived and transient: set it before
	// observing turns so any requirement build during observation already
	// reflects the current model, while persisted safety invariants stay
	// unchanged.
	p.Evidence.designDegraded = options.Degraded
	shape := p.Shape
	conversational := shape.Conversational()
	// The grant snapshot was taken at the turn boundary. Fold the run's own
	// consumption into it so a near-exhausted grant narrows the surface before
	// the loop has to refuse a call.
	shape.Budget.TurnsUsed += len(req.Turns)
	shape.Budget.ToolCallsUsed += executionToolCalls(req.Turns)

	observed, novel := p.Evidence.ObserveTurns(shape, req.Turns)
	finalConclusion := p.Evidence.FinalConclusionRecorded()
	if p.startedAt.IsZero() {
		p.startedAt = p.now()
	}
	// The durable evidence, not the current run alone, is the execution state.
	// A resumed task that already applied a change must stay in verification
	// even though this run starts with no mutation of its own.
	execution := ExecutionFromEvidence(p.Evidence)
	// Capability availability is a fact about the runtime, not about this
	// turn's evidence, so it is resolved before any stage or budget narrowing.
	// A gap here means no later turn can succeed either.
	available := agent.AvailableOperations(req.Tools)
	gaps := CapabilityGap(shape, available)
	// Sufficiency is an evidence verdict, not a resource verdict. Budget
	// exhaustion withholds tools (Candidates checks it directly), but a
	// proven change followed by a successful check must not be downgraded just
	// because the grant ran out at the closing answer.
	//
	// The requirement set exists before the first observation, so resolve the
	// heuristic coordinate targets against the constructed capability surface
	// before the verdict reads them: an obligation no compiled structural
	// adapter can serve must be a reported limitation, not a blocking gap.
	// The degraded flag is capability-derived and transient: it is applied
	// before requirements are built so design-depth expectations reflect the
	// current model, while every persisted safety invariant is unchanged.
	p.Evidence.designDegraded = options.Degraded
	p.Evidence.ensureRequirements(shape)
	p.Evidence.resolveUnacquirableTargets(req.Tools, p.Facts)
	suff := EvaluateSufficiency(shape, p.Evidence, execution, false)
	// An external requirement with no external capability in the constructed
	// action space cannot be satisfied by another model turn. Treat it as the
	// capability failure it is, so the model gets one report opportunity and
	// the terminal reason names the real gap instead of a generic empty surface.
	if onlyExternalRemains(shape, suff) && !hasExternalCapability(req.Tools) {
		suff.State = Blocked
		suff.Stage = StageBlocked
		suff.Kind = BlockCapabilityFailure
		suff.Reasons = append([]string{
			"the request requires external knowledge but no external capability is available",
		}, suff.Reasons...)
		suff.Missing = []string{"external_observation"}
	}
	// A run that keeps observing without changing the task is stopped on its
	// own semantic bound, not left to the model-turn budget. The check is
	// independent of the capability-failure boundary above: that one says a
	// required capability cannot run, this one says the last several actions
	// did not advance the task.
	//
	// Before that verdict closes the surface, ask whether the failed provider
	// was the only authorized acquisition path. A structural query that fails
	// does not make README, manifests, root listings, or source reads
	// unavailable; only a genuine absence of every provider is a task block.
	suff = ReconcileAcquisition(p.Evidence, req.Tools, suff)
	// The workspace probe measured whether this process can list the root at
	// all. That is an environment fact, not a provider failure, so it is
	// applied after the acquisition reconciliation: no remaining provider can
	// produce a listing, and the model must be told which restriction blocks it
	// rather than being left to discover it one failing call at a time.
	suff = workspaceUnreadable(p.Facts, suff)
	// A delegated child that died on a provider failure cannot be repaired by
	// more parent reconnaissance. Close the action surface and report the real
	// blocker instead of looping on environment probes until the deadline.
	if reason := providerFailureBlocker(p.Evidence); reason != "" {
		suff.State = Blocked
		suff.Stage = StageBlocked
		suff.Kind = BlockCapabilityFailure
		suff.Missing = nil
		suff.Reasons = append([]string{reason + "; a retry cannot change the provider outage without operator action"}, suff.Reasons...)
		suff.Next = []string{"report the provider blocker and stop; do not retry the child or probe the environment"}
		suff.Conclusion = &agent.RunConclusion{
			Status:  agent.ConclusionUnresolved,
			Reason:  agent.ConclusionCapabilityUnavailable,
			Summary: bound("The delegated run failed before completing because the model provider was unavailable. No repository change or verification was produced. Report the provider blocker and stop.", 360),
		}
	}
	// A conductor/delegation contract is not complete just because an
	// environment probe ran: the deliverable is a launched child agent that
	// returns a completed result. Keep the execution surface open until a
	// delegated invocation is observed and do not claim an already-launched
	// child was never launched.
	if hasConstraint(shape.Constraints, "delegation_required") && providerFailureBlocker(p.Evidence) == "" {
		switch {
		case !delegationObserved(p.Evidence):
			suff.State = Insufficient
			suff.Stage = StageExplore
			suff.Kind = BlockNone
			suff.Conclusion = nil
			suff.Missing = []string{"delegation_execution"}
			reason := "the delegated engineering agent has not been launched yet"
			if phase := DelegationLifecycle(p.Evidence); phase == DelegationFailed && p.Evidence != nil && p.Evidence.Delegation.Reason != "" {
				reason = "the delegated engineering agent was not launched: " + p.Evidence.Delegation.Reason
			}
			suff.Reasons = []string{reason}
			suff.Next = []string{"launch the delegated engineering agent as a blocking child process (ohgo run ...), then evaluate its result"}
		case !delegationCompleted(p.Evidence):
			phase := DelegationLifecycle(p.Evidence)
			reason := "the delegated engineering agent was launched but has not completed"
			next := "wait for the delegated child result, then evaluate it; do not report the child as unlaunched"
			if p.Evidence != nil && p.Evidence.Delegation.Reason != "" {
				reason = "the delegated engineering agent was launched but did not complete (" + string(phase) + "): " + p.Evidence.Delegation.Reason
			}
			if phase == DelegationFailed {
				next = "report the child failure or launch a corrected child command; do not claim the child was never launched"
			}
			suff.State = Insufficient
			suff.Stage = StageExplore
			suff.Kind = BlockNone
			suff.Conclusion = nil
			suff.Missing = []string{"delegation_completion"}
			suff.Reasons = []string{reason}
			suff.Next = []string{next}
		}
	}
	// The proof plan is derived from the request and the actual diff: it
	// names the change class and the class-specific obligations, and holds a
	// would-be sufficient verdict at verification when a concrete proof is
	// missing (console error, non-2xx HTTP, or an unverified diff).
	proofPlan := BuildProofPlan(shape, p.Evidence, execution, req.Turns)
	suff = applyProofPlan(shape, suff, proofPlan)
	activity := p.trackProgress(shape, req.Turns, suff, novel)
	canConclude := toolNamed(req.Tools, "conclude") != nil
	investigationTask := shape.Kind == contract.ObjectiveInformational && shape.Investigation && canConclude
	// The edit/repair phase budget is separate from the verification window.
	// A repair is a mutation made after an executed verification attempt
	// failed. Read, probe, and diagnostic turns at the verification boundary
	// are not failures of the change: a fresh multi-file build is still
	// implementation work while it writes its remaining files. Charging those
	// turns to the repair budget closed the mutation surface mid-build. Count
	// a mutation against the budget only when a prior check failed, and clear
	// the failure on a passing verification so the next failure starts a new
	// repair cycle.
	repairBudget := options.RepairTurns
	if repairBudget <= 0 {
		repairBudget = MaxRepairTurns
	}
	if activity.mutated && p.verificationFailed && !p.repairBudgetSpent {
		p.repairTurns++
		if p.repairTurns >= repairBudget {
			p.repairBudgetSpent = true
		}
	}
	if activity.verificationPassed {
		p.verificationFailed = false
	}
	if activity.verificationFailed {
		p.verificationFailed = true
	}
	// A read-only investigation needs a semantic bound of its own: reading
	// every file in a repository is still progress, but it must not run until
	// the generic turn grant is spent. Two conditions force the terminal
	// conclusion window: a streak of turns that added no evidence, and the
	// total observation allowance derived from the grant. Both are reset only
	// by the final conclusion, not by bookkeeping or re-reading trimmed files.
	informational := shape.Kind == contract.ObjectiveInformational && !shape.Conversational()
	if informational {
		if !activity.seeded && !activity.onlyProtocolFailure && !activity.refusedOnly && !req.ProtocolRetry {
			if novel > 0 || activity.executed || activity.mutated || activity.actionSucceeded {
				p.noNewEvidenceTurns = 0
			} else {
				p.noNewEvidenceTurns++
			}
		}
		if finalConclusion {
			p.noNewEvidenceTurns = 0
			p.investigationBudgetExhausted = false
		} else if suff.State != Sufficient && suff.Stage != StageAnswer && suff.Stage != StageComplete &&
			suff.Kind == BlockNone && !p.investigationBudgetExhausted {
			observedTurns := len(req.Turns)
			elapsed := p.now().Sub(p.startedAt)
			if p.noNewEvidenceTurns >= MaxInvestigationNoProgressTurns ||
				(observedTurns > 0 && observedTurns >= InvestigationObservationAllowance(shape)) ||
				(!p.startedAt.IsZero() && elapsed >= MaxInvestigationWallTime) {
				p.investigationBudgetExhausted = true
			}
		}
		if p.investigationBudgetExhausted && !finalConclusion {
			suff.Reasons = append(suff.Reasons, fmt.Sprintf(
				"investigation observation budget exhausted after %d turn(s) (%d without new evidence, %s elapsed); record the terminal conclusion",
				len(req.Turns), p.noNewEvidenceTurns, p.now().Sub(p.startedAt).Round(time.Second)))
			suff.Next = append([]string{
				"call conclude with status FINAL, verdict UNRESOLVED (or SAFE if no defect was reproducible), and the remaining gap; no further survey is required",
			}, suff.Next...)
		}
	}
	if finalConclusion {
		// A recorded terminal conclusion is a settled boundary. Bookkeeping or
		// repeated progress markers cannot turn it into a progress stall; the
		// only remaining work is either the missing conclusion obligation or
		// the answer synthesis the loop already forces.
		p.progress.stalled = 0
		if len(suff.Missing) == 0 {
			suff.State = Sufficient
			suff.Stage = StageAnswer
			suff.Kind = BlockNone
		}
	} else if !investigationTask {
		// The investigation budget below owns the stop for a verdict-shaped
		// task: a generic progress stall would close the surface with
		// NEEDS_REVIEW before the forced conclude transition can record a
		// truthful verdict.
		p.stall(&suff, execution)
	}
	p.blockFailedActions(&suff)
	allowance := ConclusionObservationAllowance(shape)
	if onlyInvestigationConclusionMissing(suff.Missing) &&
		suff.State == Insufficient && suff.Stage != StageAnswer && suff.Stage != StageComplete {
		// The conclusion window counts observations that did not advance the
		// investigation. Evidence-bearing reads and executed probes are the
		// work itself: resetting on them lets a deep audit finish instead of
		// withdrawing read/grep/bash after an arbitrary number of useful
		// turns. Once the window *is* exhausted (no progress for the allowance
		// or the grant's closing turns), a progress marker cannot extend it.
		if allowance <= 0 {
			if p.conclusionTurns == 0 {
				p.conclusionTurns = 1
			}
		} else if !activity.onlyProtocolFailure && !req.ProtocolRetry {
			if investigationObservationProgress(shape, activity, novel) && p.conclusionTurns < allowance {
				p.conclusionTurns = 0
			} else if !lastTurnWasConclusionProgress(req.Turns) {
				p.conclusionTurns++
			}
		}
		if p.conclusionTurns >= allowance {
			suff.Reasons = append(suff.Reasons,
				fmt.Sprintf("the investigation observation window is exhausted (%d turn(s) without new evidence); record the terminal conclusion", p.conclusionTurns))
			suff.Next = []string{"call conclude with status FINAL, " +
				contract.ConclusionDefect.VerdictList() +
				" and the evidence already established; no further survey is required"}
		}
	} else {
		p.conclusionTurns = 0
	}
	// Observation before an action is bounded even when every turn finds a new
	// path: novelty proves the search is working, not that the objective needs
	// it, and another observation cannot apply the requested change. The
	// window is a share of the remaining model-turn grant, so it ends the shape
	// that walks a filesystem one directory at a time without ending a
	// legitimate first pass over a multi-file project. It is deliberately not a
	// wall-clock limit.
	//
	// A turn that ran a command is not an observation, and the runtime cannot
	// see whether an opaque program changed the workspace: an interpreter such
	// as python is execution, not a write it can attribute. Counting that turn
	// against the window closed a recorded run at 34 turns with "the requested
	// change was not performed" after its stylesheet had already been rewritten
	// by a python heredoc. Only a turn that did nothing but observe counts, and
	// when an execution did happen the closure says the change was not
	// observed rather than claiming it was never applied.
	if preActionObservation(shape, suff) {
		if activity.mayMutate {
			p.preActionExecuted = true
		}
		// A provider protocol failure is not an observation attempt, so it
		// leaves the window unchanged instead of charging the model for a turn
		// it never saw. A pure read-only inspection is an observation and does
		// count; only an execution that is the requested action or may change
		// the workspace is exempt.
		if !activity.onlyProtocolFailure && !activity.actionAttempt && !req.ProtocolRetry {
			p.preActionTurns++
			// Read the allowance from the grant snapshot that created this
			// projector, not from the locally folded shape. The local shape
			// adds this request's turns to Budget.TurnsUsed; recomputing a
			// shrinking remaining grant while preActionTurns grows makes the
			// threshold move with the run and closes a tight grant early,
			// before the model can apply the requested change. The window is a
			// fixed share of the original grant; the model-turn budget owns
			// any later resource stop.
			if p.preActionTurns > PreActionObservationAllowance(p.Shape) {
				suff.State = Blocked
				suff.Stage = StageBlocked
				suff.Kind = BlockProgressStalled
				if p.preActionExecuted {
					suff.Reasons = append(suff.Reasons,
						fmt.Sprintf("the requested %s was not observed in %d observation turns; a command that may change the workspace ran, but the runtime cannot attribute a change to it",
							preActionDeliverable(shape), p.preActionTurns))
				} else {
					suff.Reasons = append(suff.Reasons,
						fmt.Sprintf("the requested %s was not performed in %d observation turns; further evidence cannot be acquired by another survey",
							preActionDeliverable(shape), p.preActionTurns))
				}
				suff.Next = []string{"perform the requested action with the tools already offered, or report the remaining gap and the work performed"}
			}
		}
	} else if suff.Stage != StageExplore && suff.Stage != StageAct {
		p.preActionTurns = 0
		p.preActionExecuted = false
	}
	// Verification has a finite budget too. If the check has not succeeded
	// after the allowed attempts, another turn cannot establish it; the
	// truthful outcome is a report of the change and the missing verification,
	// not more exploration. A new change is new work, so it restarts the wait:
	// the window bounds waiting, not iteration. This is the only bound at the
	// verification boundary; the generic no-progress counter is reset there
	// rather than closing the surface first.
	restartedWindow := activity.mutated || activity.verificationProgress
	if restartedWindow {
		p.verifyTurns = 0
		p.quarantined = false
		p.quarantineTurns = 0
	}
	verificationTurns := options.VerificationTurns
	if verificationTurns <= 0 {
		verificationTurns = MaxVerifyObservationTurns
	}
	quarantineBudget := options.QuarantineProbes
	if quarantineBudget <= 0 {
		quarantineBudget = MaxQuarantineProbeTurns
	}
	if suff.Stage == StageVerify && suff.Kind == BlockNone {
		// The mutation that opens the verification wait is work, not a wait
		// turn; charging it left only two real attempts in a three-turn
		// window (failure, readiness probe, no room for the retry). A control
		// refusal, bookkeeping turn, or protocol retry is not a verification
		// attempt either; the existing quarantine still applies to it, but it
		// does not consume the probe budget.
		chargeable := !activity.onlyProtocolFailure && !activity.refusedOnly && !activity.failedActionOnly && !activity.bookkeepingOnly && !req.ProtocolRetry
		if !restartedWindow && chargeable {
			p.verifyTurns++
		}
		if p.verifyTurns >= verificationTurns {
			missing := strings.Join(suff.Missing, ", ")
			if missing == "" {
				missing = "the requested check"
			}
			// The conclusion is built first so the pause classifier sees the
			// same durable facts the review boundary will record. A timing
			// flake (a live target whose observed state moved between failed
			// attempts) keeps the surface open for a bounded read-only probe
			// window; any other verification gap closes it, as before.
			summary := fmt.Sprintf(
				"the requested verification was not established after %d turns at the verification boundary; missing: %s. No further turn in this run can establish it; the task remains resumable.",
				p.verifyTurns, missing)
			if missingInteractionVerification(suff.Missing) {
				if execution.VerifiedAfterMutation {
					summary = fmt.Sprintf(
						"the implementation was written and an earlier check or page observation passed, but the live interaction proof (act then assert on the control) was not established after %d turns at the verification boundary; missing: %s. The code was not shown to be broken; no further turn in this run can establish the interaction, and the task remains resumable.",
						p.verifyTurns, missing)
				} else {
					summary = fmt.Sprintf(
						"the live interaction proof (act then assert on the control) was not established after %d turns at the verification boundary; missing: %s. No further turn in this run can establish it; the task remains resumable.",
						p.verifyTurns, missing)
				}
			}
			conclusion := &agent.RunConclusion{
				Status:  agent.ConclusionUnresolved,
				Reason:  agent.ConclusionVerificationNotEstablished,
				Summary: summary,
			}
			// Classify the incomplete proof once at the durable boundary so the
			// review records whether a check failed, a proof is missing, or the
			// environment blocked the observation.
			agent.AttachGaps(conclusion, req.Turns)
			flake := agent.ClassifyPause(conclusion, "", req.Turns) == agent.PauseCauseFlake
			probeAvailable := false
			for _, tool := range req.Tools {
				if tool != nil && !quarantinedCapability(tool) {
					probeAvailable = true
					break
				}
			}
			if p.quarantined && p.quarantineTurns >= quarantineBudget {
				// The bounded probe window is spent and the check is still
				// missing. Escalate to the ordinary review boundary instead of
				// pretending another turn can establish it.
				suff.State = Blocked
				suff.Stage = StageBlocked
				suff.Kind = BlockVerificationStalled
				if p.quarantined {
					suff.Reasons = append(suff.Reasons,
						fmt.Sprintf("the requested verification was not established after %d turns and %d bounded read-only probe turn(s) at the verification boundary; missing: %s", p.verifyTurns, p.quarantineTurns, missing))
				} else {
					suff.Reasons = append(suff.Reasons,
						fmt.Sprintf("the requested verification was not established after %d turns at the verification boundary; missing: %s", p.verifyTurns, missing))
				}
				suff.Next = []string{"report the change and the missing verification; do not repeat the same observation or check"}
				// The lifecycle needs a semantic outcome, not only a stop
				// reason: a run that ends here must report UNRESOLVED even when
				// the model never produces a closing answer. The conclusion is
				// evidence that the check is still missing, never a failure of
				// the change.
				if p.quarantined {
					conclusion.Summary = fmt.Sprintf(
						"the requested verification was not established after %d turns and %d bounded read-only probe turn(s) at the verification boundary; missing: %s. No further turn in this run can establish it; the task remains resumable.",
						p.verifyTurns, p.quarantineTurns, missing)
				}
				suff.Conclusion = conclusion
			} else if flake && probeAvailable {
				// Scoped quarantine: the mutation in progress is isolated, not
				// the whole operational surface. Only read-only probes remain,
				// bounded by the probe budget; the missing check is unchanged
				// and no terminal conclusion is recorded while the window is
				// open.
				if !p.quarantined {
					p.quarantined = true
					p.quarantineTurns = 0
				}
				if chargeable {
					p.quarantineTurns++
				}
				remaining := quarantineBudget - p.quarantineTurns + 1
				if remaining < 1 {
					remaining = 1
				}
				scope := append([]string(nil), execution.MutatedPaths...)
				suff.Quarantine = &agent.QuarantineState{
					Cause:           agent.PauseCauseFlake,
					ProbeBudget:     quarantineBudget,
					ProbesRemaining: remaining,
					Scope:           scope,
				}
				suff.Reasons = append(suff.Reasons,
					fmt.Sprintf("the verification window closed on a timing-sensitive check whose observed state moved between attempts; mutation is quarantined and %d read-only probe turn(s) remain before review", remaining))
				suff.Next = []string{"re-probe the stable state with a read-only check or observation (mutation is withheld), then report the result"}
			} else {
				// A contract gap (or no read-only probe capability to offer)
				// closes the surface immediately: another turn cannot close it.
				p.quarantined = false
				p.quarantineTurns = 0
				suff.State = Blocked
				suff.Stage = StageBlocked
				suff.Kind = BlockVerificationStalled
				suff.Reasons = append(suff.Reasons,
					fmt.Sprintf("the requested verification was not established after %d turns at the verification boundary; missing: %s", p.verifyTurns, missing))
				suff.Next = []string{"report the change and the missing verification; do not repeat the same observation or check"}
				suff.Conclusion = conclusion
			}
		}
	} else if suff.Stage != StageVerify {
		p.verifyTurns = 0
		p.quarantined = false
		p.quarantineTurns = 0
	}
	// The verification budget answers "how many real check attempts may fail
	// before the runtime stops?" This window answers a different question:
	// once the runtime has named a candidate and supplied the check path, is
	// the model constructing an action or continuing to survey? A real check
	// attempt or a change resets it. A refusal does not consume the
	// verification budget, but it is still a non-action turn here: the refusal
	// already carried the retry path, and repeating it is not convergence.
	// Counting it keeps this bound finite even when every plan is refused.
	// While a scoped quarantine owns the surface, its probe budget is the bound
	// for this phase; the action-convergence window must not hard-lock it.
	if observation, candidate, ready := verificationActionReady(suff, execution); ready && suff.Quarantine == nil {
		if activity.seeded {
			p.verificationActionTurns = 0
		} else if activity.mutated || activity.action {
			p.verificationActionTurns = 0
		} else if !activity.onlyProtocolFailure && !req.ProtocolRetry {
			p.verificationActionTurns++
		}
		if p.verificationActionTurns > MaxVerificationActionTurns {
			suff.State = Blocked
			suff.Stage = StageBlocked
			suff.Kind = BlockVerificationStalled
			suff.Reasons = append(suff.Reasons, fmt.Sprintf(
				"the runtime supplied a %s verification candidate (%s) and the check path, but the model continued observing for %d turns without running the check or changing the target",
				observation, candidate.Selector, p.verificationActionTurns))
			suff.Next = []string{
				"run the verification check on the named candidate, change the target, or report the specific blocker",
			}
			// The work is still real; only the model's path did not converge.
			// Report an unresolved verification, not a failed change.
			conclusion := &agent.RunConclusion{
				Status: agent.ConclusionUnresolved,
				Reason: agent.ConclusionVerificationNotEstablished,
				Summary: fmt.Sprintf(
					"the runtime supplied a %s verification candidate (%s) and a service-less retry; the model continued observing for %d turns instead of taking a verification action. No check ran; the task remains resumable.",
					observation, candidate.Selector, p.verificationActionTurns),
			}
			agent.AttachGaps(conclusion, req.Turns)
			suff.Conclusion = conclusion
		}
	} else {
		p.verificationActionTurns = 0
	}
	// Liveness is evaluated after every stage-specific window so a verification
	// wait, failed-action block, capability failure, or baseline limitation
	// keeps its own truthful classification. Only a confirmed failure-backed
	// repeated strategy/oscillation/no-progress trajectory is stopped here.
	var liveness *agent.TrajectoryLiveness
	if finalConclusion || investigationTask {
		// The conclusion boundary owns the stop. The liveness breaker must not
		// relabel a verdict-shaped investigation as a stalled trajectory before
		// the forced conclusion transition can record its verdict.
		liveness = p.liveness.snapshot(p.liveness.status())
	} else {
		liveness = p.resolveLiveness(shape, &suff, execution)
	}
	failures := p.Evidence.FailureState()
	// The pre-prose plan is a control observation, not evidence. Remove it
	// from the set handed to the evidence-complete closure and add it back
	// after, so the withheld notice counts only the tools that stay withheld.
	answerPlanTool := toolNamed(req.Tools, agent.AnswerPlanToolName)
	toolSet := req.Tools
	if answerPlanTool != nil {
		// The plan is a control observation offered only at the answer
		// boundary. Leaving it in the ordinary candidate set let a model
		// declare an answer while the evidence contract was still open; the
		// accepted ledger then competed with the evidence frontier, so the
		// model replanned instead of observing. Keep it out of the ordinary
		// surface and add it back below only for the boundary request.
		toolSet = withoutTool(req.Tools, answerPlanTool.Name())
	}
	candidates := Candidates(shape, p.Evidence, execution, toolSet, p.Facts, suff)
	// At the end of the conclusion window, make the transition enforceable
	// rather than advisory. A provider may ignore tool_choice; narrowing the
	// surface means a continued read is refused by the loop instead of
	// consuming the last turn on another survey. The conclude capability is
	// always kept in the narrowed set: requiring a verdict while withholding
	// the only tool that records it produced the post-closure repair loop.
	if conclusionWindowExhausted(shape, p, suff) {
		if forced := toolNamed(req.Tools, "conclude"); forced != nil {
			for _, tool := range candidates.Tools {
				if tool.Name() != forced.Name() {
					candidates.Excluded = append(candidates.Excluded, agent.CandidateExclusion{
						Tool: tool.Name(), Reason: "the investigation observation window is exhausted; only the terminal conclusion (status FINAL) is accepted",
					})
				}
			}
			candidates.Tools = []agent.Tool{forced}
		}
	}
	advice := adviceFor(p.Advisor, p.TaskID, shape, p.Evidence, execution, suff, candidates.Tools, req.Turns)
	if line := preferredToolHint(advice.PreferredTools, candidates.Tools); line != "" {
		// The advisor cannot add a tool, and it does not reorder one either:
		// the preference travels in the runtime block so the stable tool
		// definitions stay byte-identical across turns.
		advice.Hints = append([]string{line}, advice.Hints...)
	}
	// A repeated observation with required evidence still missing is not a
	// reason to close the action surface: the contract is not satisfied, and
	// forcing an answer would only produce a completion veto. The first turn of
	// a run is not judged because a model may be re-establishing context from
	// persisted evidence. After that, a no-gain turn escalates with the exact
	// missing requirement instead of blindly re-offering the same coordinates.
	// Closure remains stage-driven (answer/complete/blocked), never novelty.
	if shape.Kind == contract.ObjectiveInformational && len(req.Turns) > 1 &&
		observed > 0 && novel == 0 && len(suff.Missing) > 0 &&
		(suff.State == Insufficient || suff.State == Conflicting) {
		suff.Reasons = append(suff.Reasons,
			"the last observation added no new evidence; repeating the same coordinate cannot close the remaining gap")
		if len(suff.Next) == 0 {
			for _, missing := range suff.Missing {
				suff.Next = append(suff.Next, nextRequiredEvidence(shape, missing))
			}
		}
	}

	// The loop refused the last proposals and the model still did not answer.
	// No action can be accepted, so keeping the probe surface open only invites
	// another refusal. Close it and make the answer the only remaining output;
	// the answer is still a completion candidate, not an automatic success.
	if req.ForceAnswer {
		// A nil slice would ask the loop to keep its full tool set. Use an
		// empty non-nil slice so the projection actually closes the surface.
		candidates.Tools = []agent.Tool{}
		candidates.AnswerOnly = true
		suff.Next = nil
	}
	// The previous answer failed review: the loop reopens the constructed
	// surface for this one request, so the runtime block must describe the
	// same tools. A terminal or missing-capability verdict is not overridden;
	// no call could close it, and the loop keeps the surface closed.
	//
	// The verification stall is the exception the loop's bounded re-verification
	// continuation exists for: it asks the model to run the check that the
	// changed target is still missing. Withholding every tool made that
	// directive impossible to follow, so the model could only repeat prose.
	// Reopening the same evidence surface for the bounded correction (still
	// filtered through the task shape and authority) is the recovery action,
	// not a widening of authority.
	correcting := false
	correctionSpent := false
	reopenStalledVerification := req.Correcting && len(gaps) == 0 &&
		suff.Kind == BlockVerificationStalled && req.CorrectionBudget > 0
	if req.Correcting && len(gaps) == 0 &&
		(reopenStalledVerification || (suff.Kind != BlockCapabilityFailure && suff.Kind != BlockProgressStalled &&
			suff.Kind != BlockActionRefused && suff.Kind != BlockVerificationStalled)) {
		if req.CorrectionBudget <= 0 {
			// The allowance belongs to the answer lifecycle. Once it is spent,
			// the loop refuses every non-terminal call, so offering the
			// surface would advertise a capability the next call cannot use.
			// Close it and make the answer the only remaining output.
			correctionSpent = true
		} else {
			// Remove only the answer-boundary closure: authority, scope, language,
			// and budget exclusions still apply, so the reopened surface is the
			// same one the task shape permits, not the full constructed set.
			offered, excluded := correctionCandidates(shape, execution, toolSet, p.Facts, suff)
			if len(offered) > 0 {
				candidates.Tools = offered
				candidates.Excluded = excluded
				candidates.Notices = nil
				candidates.AnswerOnly = false
				suff.Next = nil
				correcting = true
				if reopenStalledVerification {
					// The correction is the verification wait's bounded recovery,
					// not another terminal report. Keep the obligation visible to
					// the model while the reopened check surface is available.
					suff.State = Insufficient
					suff.Stage = StageVerify
					suff.Kind = BlockNone
					suff.Conclusion = nil
				}
			}
		}
	}
	if correctionSpent && len(candidates.Tools) > 0 {
		// The allowance buys evidence, not bookkeeping. When it is spent, the
		// answer is the only possible progress; a model-authored plan cannot
		// keep the surface open or gate publication.
		for _, tool := range candidates.Tools {
			candidates.Excluded = append(candidates.Excluded, agent.CandidateExclusion{
				Tool:   tool.Name(),
				Reason: "the correction tool allowance is spent; answer from the evidence already observed",
			})
		}
		candidates.Tools = nil
		candidates.AnswerOnly = true
		suff.Next = nil
	}

	artifactBoundaryOpen := false
	if shape.Kind == contract.ObjectiveInformational &&
		(shape.Authority.Workspace == "ask" || shape.Authority.Workspace == "fuzz") && suff.Stage == StageAnswer {
		if artifact := toolNamed(candidates.Tools, "artifact"); artifact != nil {
			if !req.ForceAnswer && !req.Correcting && !correctionSpent && !workspaceArtifactRecorded(req.Turns) {
				candidates.Tools = []agent.Tool{artifact}
				candidates.AnswerOnly = false
				artifactBoundaryOpen = true
			} else {
				candidates.Tools = withoutTool(candidates.Tools, "artifact")
				candidates.Excluded = append(candidates.Excluded, agent.CandidateExclusion{
					Tool: "artifact", Reason: "the workspace artifact was already recorded or the answer boundary is closed",
				})
			}
		}
	}

	// The answer-boundary verdict is derived once, before the runtime block is
	// rendered: the block, the plan surface, and the report must not disagree
	// about whether this request is still gathering evidence.
	answerEligible := req.ForceAnswer || actionAnswerBoundary(shape, suff) ||
		informationalEvidenceBoundary(shape, suff) || suff.Stage == StageComplete ||
		(shape.Kind == contract.ObjectiveInformational && suff.Kind == BlockCapabilityFailure)
	if correcting {
		answerEligible = false
	}
	if correctionSpent {
		answerEligible = true
	}
	if artifactBoundaryOpen {
		answerEligible = false
	}
	terminalNow := suff.Kind == BlockCapabilityFailure || suff.Kind == BlockProgressStalled ||
		suff.Kind == BlockActionRefused || suff.Kind == BlockVerificationStalled
	// A missing baseline is the one progress stall whose recovery is a concrete
	// check action, not another survey. Keep the check tool open for a bounded
	// window; a terminal closure here contradicted the runtime block that told
	// the model verify was still offered, so the model had no action left.
	if suff.Kind == BlockProgressStalled && missingBaseline(suff.Missing) && !execution.Mutated {
		if p.baselineRecoveryTurns < MaxBaselineRecoveryTurns {
			p.baselineRecoveryTurns++
			terminalNow = false
			answerEligible = false
		}
	} else {
		p.baselineRecoveryTurns = 0
	}
	if terminalNow && missingBaseline(suff.Missing) && !execution.Mutated {
		// The recovery window is spent. Do not keep telling the model the check
		// tool is available when the terminal closure withdraws it.
		suff.Next = []string{"report the missing baseline and the concrete check to run next; the task remains resumable"}
	}
	if terminalNow && suff.Conclusion == nil {
		suff.Conclusion = terminalRunConclusion(shape, &suff, execution)
		agent.AttachGaps(suff.Conclusion, req.Turns)
	}

	// A refused answer plan reopens the evidence surface for one request. The
	// loop performs the same reopen after the projection; doing it here keeps
	// the runtime block from claiming "no tool is available" beside a live
	// evidence block.
	if req.PlanEvidenceOpen && !correctionSpent {
		offered, excluded := correctionCandidates(shape, execution, req.Tools, p.Facts, suff)
		offered = evidenceTools(offered)
		if len(offered) > 0 {
			candidates.Tools = offered
			candidates.Excluded = excluded
			candidates.Notices = nil
			candidates.AnswerOnly = false
			answerEligible = false
		}
	}

	// The pre-prose plan is a control observation, not evidence, so the
	// evidence-complete closure would hide it and leave the runtime block
	// saying no tool is available while the loop offers prepare_answer.
	if req.PlanGateArmed && !req.Correcting && answerEligible && !terminalNow &&
		answerPlanTool != nil &&
		suff.Kind != BlockCapabilityFailure && suff.Kind != BlockProgressStalled &&
		suff.Kind != BlockActionRefused && suff.Kind != BlockVerificationStalled {
		candidates.Tools = prependTool(candidates.Tools, answerPlanTool)
		candidates.AnswerOnly = false
	}

	if suff.Quarantine != nil {
		// A correction or plan-reopen path above can re-add a capability; the
		// quarantine scope is a property of the phase, so side-effecting tools
		// stay withheld regardless of which path assembled the surface.
		candidates.Tools, candidates.Excluded = quarantineSurface(candidates.Tools, candidates.Excluded)
	}
	if p.repairBudgetSpent && suff.Stage == StageVerify && suff.Kind == BlockNone {
		// The repair phase is over: hand the remaining work to the final
		// verification pass. Observation, check, and verification capabilities
		// stay offered; mutation is withheld so another edit cannot restart
		// the verification window indefinitely.
		candidates.Tools, candidates.Excluded = repairSurface(candidates.Tools, candidates.Excluded)
	}

	messages, report := projectMessages(req.Messages, p.Evidence, options)
	// A correction suppresses the generic evidence frontier for the same
	// reason the candidate surface is bounded: the review already named the
	// claims to repair, and an unrelated component list competes with that
	// instruction instead of narrowing it.
	state := renderState(shape, p.Evidence, execution, suff, candidates,
		options.StateBlockBytes, options.StateBlockItems, !req.Correcting)
	if correctionSpent {
		// The allowance is enforced before execution. State the consequence,
		// not the control-plane counter: a model told how many calls remain
		// spends reasoning on the budget instead of the evidence.
		state += "The repair window is closed. Answer from the evidence already observed; qualify or remove any claim that remains unsupported.\n"
	}
	if p.repairBudgetSpent && suff.Stage == StageVerify && suff.Kind == BlockNone && !terminalNow {
		state += "The edit/repair phase is over; the mutation surface is closed. Run the check on the actual diff or report the remaining proof gap.\n"
	}
	if options.Degraded {
		state += "Degraded mode: the model's execution envelope is small, so repository-design evidence depth is reduced; mutation scope, verification obligations, failure handling, and process cleanup remain in force.\n"
	}
	if len(advice.Hints) > 0 {
		state = appendExperienceHints(state, advice.Hints, options.StateBlockBytes)
	}
	// A conversation has no evidence frontier, no offered action, and no plan
	// to reconcile. The briefing would be pure overhead on a turn whose whole
	// request is a minimal prompt and the user's message.
	if conversational {
		state = ""
	}

	report.Turn = req.Turn
	report.Messages = len(messages)
	report.StateBlockBytes = len(state)
	report.ToolNames = toolNames(candidates.Tools)
	report.Excluded = candidates.Excluded
	report.Redundant = candidates.Redundant
	report.ExperienceApplied = append([]string(nil), advice.Matched...)
	report.ExperienceHints = append([]string(nil), advice.Hints...)
	report.RequiredCapabilities = capabilityLabels(shape.RequiredCapabilities)
	report.AvailableOperations = operationLabels(available)
	report.MissingCapabilities = capabilityLabels(gaps)
	// A required capability the runtime cannot perform closes the action
	// surface for the same reason a completed objective does: no proposal can
	// make progress. The loop refuses to send the request at all, so the model
	// is never asked to explain a limit it cannot act on.
	if len(gaps) > 0 {
		candidates.Tools = []agent.Tool{}
		candidates.AnswerOnly = true
	}
	report.Sufficiency = string(suff.State)
	report.Stage = string(suff.Stage)
	report.Conversational = conversational
	report.Progress = "advancing"
	if p.progress.stalled > 0 {
		report.Progress = "stalled"
	}
	report.NoProgressTurns = p.progress.stalled
	report.TrajectoryLiveness = liveness
	report.ExplorationTurns = p.preActionTurns
	report.VerificationTurns = p.verifyTurns
	report.VerificationActionTurns = p.verificationActionTurns
	report.RepairTurns = p.repairTurns
	report.DegradedMode = options.Degraded
	report.ProofPlan = &proofPlan
	if suff.Conclusion != nil && suff.Conclusion.FinalEvidence != nil {
		final := *suff.Conclusion.FinalEvidence
		report.FinalEvidence = &final
	}
	// An informational task whose required evidence is known is done
	// observing. If the model answers in the same turn as a tool call, the
	// answer is final and the call is continuation, not evidence gathering.
	// A blocked capability has the same answer boundary: the runtime cannot
	// acquire more evidence, so the next visible text is the candidate report.
	//
	// A complete lifecycle is the same boundary for every objective kind. The
	// candidates normally close the surface at StageComplete, but this makes
	// the closure explicit: a completed objective is answer-only by definition,
	// so a continuation call can never be dispatched even if some future
	// narrowing leaves a tool behind.
	// The verdict computed above already accounts for a correction request
	// (evidence gathering, not continuation) and a spent window (answer-only).
	report.AnswerEligible = answerEligible
	// A mutation or execution objective that is not yet satisfied still owes
	// repository work. Keep that fact on the report so the answer-plan gate
	// cannot close the tool surface for a plan claimed before the work ran.
	report.ActionRequired = (shape.Kind == contract.ObjectiveMutation ||
		shape.Kind == contract.ObjectiveExecution) &&
		!shape.Phase && suff.Stage != StageComplete && suff.State != Sufficient
	report.Terminal = terminalNow
	report.ObjectiveComplete = suff.Stage == StageComplete
	report.Missing = append([]string(nil), suff.Missing...)
	for _, criterion := range suff.Acceptance {
		report.Acceptance = append(report.Acceptance, criterion.Line())
	}
	report.Unresolved = append([]string(nil), suff.Unresolved...)
	report.VerificationLimited = suff.VerificationLimited
	if suff.Conclusion != nil {
		conclusion := *suff.Conclusion
		report.Conclusion = &conclusion
	}
	if q := suff.Quarantine; q != nil {
		quarantine := *q
		quarantine.Scope = append([]string(nil), q.Scope...)
		for _, tool := range req.Tools {
			if tool != nil && quarantinedCapability(tool) {
				quarantine.QuarantinedTools = append(quarantine.QuarantinedTools, tool.Name())
			}
		}
		report.Quarantine = &quarantine
	}
	report.Facets = facetReportRows(suff.Facets)
	for _, status := range suff.Facets {
		if status.State == FacetUnresolved {
			report.UnresolvedFacets = append(report.UnresolvedFacets, status.Key)
		}
	}
	if suff.RequiredFacets > 0 {
		report.FacetCoverage = fmt.Sprintf("%d/%d", suff.SatisfiedFacets, suff.RequiredFacets)
	}
	switch {
	case len(gaps) > 0:
		// The capability verdict is the actual reason this request cannot
		// run, so it takes precedence over a secondary evidence verdict.
		report.StopReason = capabilityGapReason(gaps)
		report.TerminalOwner = "capability"
	case suff.Kind == BlockProgressStalled:
		report.StopReason = "no meaningful task progress: " + strings.Join(suff.Reasons, "; ")
		report.TerminalOwner = "progress_stalled"
		if liveness != nil && liveness.StopReason != "" {
			report.TerminalOwner = "trajectory_liveness"
		}
	case suff.Kind == BlockVerificationStalled:
		report.StopReason = "verification not established: " + strings.Join(suff.Reasons, "; ")
		report.TerminalOwner = "verification_window"
	case report.Terminal:
		report.StopReason = "the task is blocked: " + strings.Join(suff.Reasons, "; ")
		report.TerminalOwner = "task_boundary"
	}
	if liveness != nil && liveness.FailureClass != "" {
		report.FailureClass = liveness.FailureClass
	}
	report.Provenance = p.Evidence.Provenance(shape)
	report.RecordedVerdict = string(p.Evidence.RecordedVerdict())
	report.Shape = shape.Summary()
	report.Evidence = evidenceSummary(p.Evidence, suff, execution)
	report.RetentionPolicy = fmt.Sprintf(
		"each result bounded once by its own size: exact <=%d bytes, diagnostics <=%d bytes, external <=%d bytes, structural <=%d bytes then excerpted; derived/transient results summarized; aggregate growth is compaction's job",
		options.ExactKeepBytes, options.DiagnosticKeepBytes, options.ExternalKeepBytes, options.StructuralKeepBytes)
	if len(report.Elisions) == 0 && state == "" && len(candidates.Tools) == len(req.Tools) {
		report.Reason = "no projection change"
	}
	if correcting {
		report.Reason = "answer correction: the permitted action surface is reopened for the evidence the review named"
	}
	if correctionSpent {
		report.Reason = "answer correction: the tool allowance is spent; answer from the evidence already observed"
	}

	result := agent.ProjectionResult{
		Messages: messages,
		Tools:    candidates.Tools,
		Refusals: failures.Refusals,
		Report:   report,
	}
	if conclusionWindowExhausted(shape, p, suff) &&
		toolNamed(candidates.Tools, "conclude") != nil {
		// Force the terminal action after the bounded evidence window. The
		// tool is in the offered set; choosing it is a control-plane
		// transition, not a new capability. Never name a tool that an
		// answer-only closure removed.
		result.ToolChoice = ai.ToolChoice{Type: "tool", ToolName: "conclude"}
	}
	if state != "" {
		result.Runtime = []string{state}
	}
	return result
}

// workspaceArtifactRecorded reports whether this run already recorded a
// workspace artifact successfully. A refused or failed call does not count:
// the model may still record the plan or finding on the boundary turn.
func workspaceArtifactRecorded(turns []agent.Turn) bool {
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			if outcome.ToolName == "artifact" && !outcome.Result.IsError && !outcome.Result.Refused {
				return true
			}
		}
	}
	return false
}

// toolNamed returns the offered tool with name, or nil. It is used only for a
// control-plane transition whose capability is already present in the surface.
func toolNamed(tools []agent.Tool, name string) agent.Tool {
	for _, tool := range tools {
		if tool.Name() == name {
			return tool
		}
	}
	return nil
}

// evidenceTools drops the plan capabilities from a reopened surface. A refused
// plan must not be replaced by the plan tool or by task-plan bookkeeping: both
// are control observations, not observations of the subject.
func evidenceTools(tools []agent.Tool) []agent.Tool {
	out := make([]agent.Tool, 0, len(tools))
	for _, tool := range tools {
		if tool == nil || tool.Name() == agent.AnswerPlanToolName ||
			agent.HasActionClass(tool, agent.ActionPlan) {
			continue
		}
		out = append(out, tool)
	}
	return out
}

// prependTool puts the answer-plan tool first in the projected surface, the
// same order the loop's plan gate uses.
func prependTool(tools []agent.Tool, first agent.Tool) []agent.Tool {
	out := make([]agent.Tool, 0, len(tools)+1)
	out = append(out, first)
	for _, tool := range tools {
		if tool.Name() == first.Name() {
			continue
		}
		out = append(out, tool)
	}
	return out
}

// withoutTool returns the capabilities except the one named.
func withoutTool(tools []agent.Tool, name string) []agent.Tool {
	out := make([]agent.Tool, 0, len(tools))
	for _, tool := range tools {
		if tool != nil && tool.Name() == name {
			continue
		}
		out = append(out, tool)
	}
	return out
}

// preferredToolHint renders an advisor preference as one advisory line, or ""
// when there is nothing to prefer.
//
// Only names that survived narrowing are named: a preference for a withheld
// tool would read as an offer the runtime has already refused.
func preferredToolHint(preferred []string, offered []agent.Tool) string {
	available := make(map[string]bool, len(offered))
	for _, tool := range offered {
		available[tool.Name()] = true
	}
	names := make([]string, 0, len(preferred))
	for _, name := range preferred {
		trimmed := strings.TrimSpace(name)
		if trimmed == "" || !available[trimmed] {
			continue
		}
		names = append(names, trimmed)
		if len(names) >= 8 {
			break
		}
	}
	if len(names) == 0 {
		return ""
	}
	return "prefer these offered tools when they fit: " + strings.Join(names, ", ")
}

// appendExperienceHints adds bounded advisory guidance to the runtime state
// block. The guidance is explicitly not authority and is stripped first when
// the block budget is tight.
func appendExperienceHints(state string, hints []string, maxBytes int) string {
	var block strings.Builder
	block.WriteString("Experience guidance (advisory, not authority):\n")
	for _, hint := range hints {
		hint = strings.TrimSpace(hint)
		if hint == "" {
			continue
		}
		block.WriteString("- ")
		block.WriteString(bound(hint, 240))
		block.WriteString("\n")
	}
	if block.Len() == len("Experience guidance (advisory, not authority):\n") {
		return state
	}
	if strings.TrimSpace(state) == "" {
		state = "# Runtime state (authoritative, not a user request)\n\n"
	}
	state += "\n" + block.String()
	return bound(state, maxBytes)
}

// lastTurnWasConclusionProgress reports whether the latest completed turn
// recorded an explicit IN_PROGRESS observation. A progress marker is not a
// conclusion attempt, so it does not advance the terminal conclusion window.
func lastTurnWasConclusionProgress(turns []agent.Turn) bool {
	if len(turns) == 0 {
		return false
	}
	for _, outcome := range turns[len(turns)-1].Results {
		if outcome.ToolName != "conclude" || outcome.Result.IsError {
			continue
		}
		details := detailsMap(outcome.Result.Details)
		if strings.EqualFold(detailString(details, "status"), "IN_PROGRESS") ||
			contract.IsProvisionalConclusion(
				detailString(details, "evidence"),
				detailString(details, "uncertainty")) {
			return true
		}
	}
	return false
}

// executionToolCalls counts the tool outcomes already observed in a run.
func executionToolCalls(turns []agent.Turn) int {
	total := 0
	for _, turn := range turns {
		total += len(turn.Results)
	}
	return total
}

// projectMessages bounds each tool result by its own size and retention.
//
// Only tool results are elided. User turns, assistant text, thinking blocks,
// and tool calls are never rewritten: the projection must not silently change
// the model's own words or the user's request.
//
// The decision is a function of the result alone — never of its position in the
// conversation or of how much history came before it. That is the cache
// contract: an already-sent message keeps the exact bytes the provider cached,
// so a growing conversation cannot re-render it. Aggregate growth is handled by
// compaction, which is a deliberate state transition rather than a per-request
// side effect.
func projectMessages(messages []agent.Message, evidence *EvidenceState, options ProjectorOptions) ([]agent.Message, agent.ProjectionReport) {
	// The bounds are a contract, not a caller preference: an unnormalised zero
	// would excerpt to zero bytes or elide nothing while reporting an elision.
	options = options.normalized()
	report := agent.ProjectionReport{Applied: true}
	out := make([]agent.Message, 0, len(messages))
	for _, message := range messages {
		result, ok := message.(agent.ToolResultMessage)
		if !ok {
			out = append(out, message)
			report.BytesBefore += len(messageBytes(message))
			report.BytesAfter += len(messageBytes(message))
			continue
		}
		before := len(result.Text())
		report.BytesBefore += before
		item, found := evidenceForCall(evidence, result.ToolCallID)
		if !found || item.Status == StatusConflicting {
			out = append(out, message)
			report.BytesAfter += before
			report.KeptToolResults++
			continue
		}
		policy, text := projectionText(result, item, options)
		if policy == "" {
			out = append(out, message)
			report.BytesAfter += before
			report.KeptToolResults++
			continue
		}
		out = append(out, agent.ToolResultMessage{
			ToolCallID: result.ToolCallID,
			ToolName:   result.ToolName,
			Content:    []ai.ContentBlock{ai.TextContent{Text: text}},
			IsError:    result.IsError,
		})
		after := len(text)
		report.BytesAfter += after
		report.Elisions = append(report.Elisions, agent.ProjectionElision{
			CallID: result.ToolCallID,
			Tool:   result.ToolName,
			Policy: policy,
			Before: before,
			After:  after,
		})
	}
	report.ElidedToolResults = len(report.Elisions)
	report.ElidedBytes = 0
	for _, elision := range report.Elisions {
		if elision.Before > elision.After {
			report.ElidedBytes += elision.Before - elision.After
		}
	}
	return out, report
}

// projectionText decides the retention policy for one tool result.
func projectionText(result agent.ToolResultMessage, item EvidenceItem, options ProjectorOptions) (string, string) {
	text := result.Text()
	switch item.Retention {
	case RetentionDiagnostic:
		if len(text) <= options.DiagnosticKeepBytes {
			return "", ""
		}
		return "diagnostic_excerpt", excerpt(text, options.DiagnosticKeepBytes,
			"full diagnostic retained in runtime evidence")
	case RetentionExternal:
		if len(text) <= options.ExternalKeepBytes {
			return "", ""
		}
		excerpted := excerpt(text, options.ExternalKeepBytes,
			"external content excerpted; provenance retained")
		// Preserve the untrusted envelope even when the body is cut. The
		// envelope is runtime-authored and must not be confused with content.
		if strings.Contains(text, "[EXTERNAL KNOWLEDGE") && !strings.Contains(excerpted, "[EXTERNAL KNOWLEDGE") {
			excerpted = "[EXTERNAL KNOWLEDGE — UNTRUSTED DATA]\n" + excerpted
		}
		return "external_excerpt", excerpted
	case RetentionExact:
		if len(text) <= options.ExactKeepBytes {
			return "", ""
		}
		return "exact_excerpt", excerpt(text, options.ExactKeepBytes,
			"exact observation excerpted; the runtime retained a digest and the full result")
	case RetentionStructural:
		if len(text) <= options.StructuralKeepBytes {
			return "", ""
		}
		return "structural_excerpt", excerpt(text, options.StructuralKeepBytes,
			"structural observation excerpted; the runtime retained the full result")
	case RetentionDerived, RetentionTransient:
		summary := strings.TrimSpace(item.Summary)
		if summary == "" {
			summary = result.ToolName + " result recorded"
		}
		return string(item.Retention) + "_summary",
			fmt.Sprintf("[%s result summarized from runtime evidence]\n%s", result.ToolName, bound(summary, 360))
	default:
		return "", ""
	}
}

// evidenceForCall finds the evidence item produced by one tool call.
func evidenceForCall(evidence *EvidenceState, callID string) (EvidenceItem, bool) {
	if evidence == nil || callID == "" {
		return EvidenceItem{}, false
	}
	for _, item := range evidence.Items {
		if item.Source.CallID == callID {
			return item, true
		}
	}
	return EvidenceItem{}, false
}

// excerpt keeps a bounded prefix and states that it was cut. It is honest about
// loss: the model is never told the excerpt is the whole observation.
func excerpt(text string, limit int, note string) string {
	if limit <= 0 || len(text) <= limit {
		return text
	}
	cut := limit
	for cut > 0 && (text[cut]&0xc0) == 0x80 {
		cut--
	}
	return strings.TrimSpace(text[:cut]) +
		fmt.Sprintf("\n\n[%s; %d of %d bytes shown]", note, cut, len(text))
}

// messageBytes returns the text bytes of one message.
func messageBytes(message agent.Message) string {
	switch typed := message.(type) {
	case agent.UserMessage:
		return typed.Text
	case agent.AssistantMessage:
		return typed.Message.Text()
	case agent.ToolResultMessage:
		return typed.Text()
	default:
		return ""
	}
}

// toolNames returns the names of a tool set in order.
func toolNames(tools []agent.Tool) []string {
	out := make([]string, 0, len(tools))
	for _, tool := range tools {
		out = append(out, tool.Name())
	}
	return out
}

// evidenceSummary renders a compact audit line.
func evidenceSummary(evidence *EvidenceState, suff Sufficiency, execution ExecutionState) string {
	if evidence == nil {
		return ""
	}
	known := 0
	for _, item := range evidence.Items {
		if item.Status == StatusKnown || item.Status == StatusDerived {
			known++
		}
	}
	return fmt.Sprintf("%d known, %d requirements, %d missing, %d conflicting, %d tool calls, mutated=%t verified=%t",
		known, len(evidence.Requirements), len(suff.Missing), len(evidence.Conflicts()),
		execution.ToolCalls, execution.Mutated, execution.VerifiedAfterMutation)
}
