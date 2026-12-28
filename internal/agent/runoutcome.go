package agent

import (
	"context"
	"errors"
	"strings"

	"github.com/PizenLabs/ohgo/internal/control/budget"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// RunVerdict is the terminal classification of a finished run, independent of
// the vocabulary a particular shell reports it in.
//
// The stateless runner and the durable TUI observe the same run and must not
// disagree about *why* it stopped: a budget stop that is PAUSED in one place
// and COMPLETED in the other would let the same evidence produce two
// contradictory transcripts. The classification therefore lives here, next to
// the evaluators it delegates to, and each shell only projects a verdict into
// its own types. Vocabularies stay separate; the decision does not.
type RunVerdict int

// RunVerdicts and their classes.
const (
	// RunCompleted means the contract was satisfied by observed evidence.
	RunCompleted RunVerdict = iota
	// RunNeedsReview means the run stopped without enough evidence to call the
	// objective complete. It is not a failure and not a completion.
	RunNeedsReview
	// RunPaused means a resource stop or a turn limit ended the run before a
	// verdict could be reached.
	RunPaused
	// RunFailed means an execution or provider failure ended the run.
	RunFailed
	// RunCancelled means the user interrupted the run. It is distinct from
	// RunPaused because a shell may report it differently (a process exit
	// status, or a transcript marked interrupted), but neither may treat it as
	// success.
	RunCancelled
	// RunBlocked means the objective cannot be executed by this runtime: a
	// required capability is unavailable or the live authority forbids it. It
	// is not a model failure and not a review: nothing ran, and repeating the
	// turn cannot change the outcome until the human changes the runtime or
	// the objective.
	RunBlocked
	// RunCompletedLimited means the objective's observed result exists and the
	// workspace has no supported verification command. It is a completion, not
	// a review: the missing observation is a property of the workspace, and
	// another turn cannot produce it.
	RunCompletedLimited
	// RunFailedInfrastructure means the run could not start any model work
	// because the provider environment failed (rate limit, authentication,
	// unknown model, unreachable endpoint, or transport timeout). Nothing
	// executed, so the task state is untouched and remains resumable once the
	// provider is reachable; it is distinct from a failed task verdict.
	RunFailedInfrastructure
)

// String returns the machine-readable class of the verdict.
//
// It is the vocabulary durable records and diagnostics carry, so a shell never
// has to re-invent the class name or parse a reason string. A blocked capability
// is `CAPABILITY_UNAVAILABLE`, which is deliberately not the same word as a
// failed run or a review.
func (v RunVerdict) String() string {
	switch v {
	case RunCompleted:
		return "COMPLETED"
	case RunNeedsReview:
		return "NEEDS_REVIEW"
	case RunPaused:
		return "PAUSED"
	case RunFailed:
		return "FAILED"
	case RunCancelled:
		return "CANCELLED"
	case RunBlocked:
		return "CAPABILITY_UNAVAILABLE"
	case RunCompletedLimited:
		return "COMPLETED_LIMITED_VERIFICATION"
	case RunFailedInfrastructure:
		return "FAILED_INFRASTRUCTURE"
	}
	return "UNKNOWN"
}

// RunClassification is one run's terminal classification: why it stopped and
// what the runtime actually established.
//
// Verdict and Proof are deliberately separate. A run whose change was
// implemented and behaviorally verified can still end in NEEDS_REVIEW because
// the publication gate refused the answer. Verdict answers "may this be called
// complete?"; Proof answers "what did the work establish?". A host that
// collapses the two reports verified work as unchecked, which is the exact
// projection failure a review boundary must not create.
type RunClassification struct {
	// Verdict is the terminal run class.
	Verdict RunVerdict
	// Reason explains a non-completed verdict.
	Reason string
	// Issues are the machine-readable claims behind a review verdict.
	Issues []contract.GroundingIssue
	// Proof is the evidence the runtime observed, independent of the verdict.
	// It is zero when the stop happened before any completion evaluation
	// (cancellation, deadline, blocked capability).
	Proof Proof
	// Advisory is a non-blocking task-creation hint carried only when the run
	// completed. It never turns a completion into review.
	Advisory string
}

// ClassifyRun maps a finished run's error and evidence to one verdict, its
// evidence reason, and the machine-readable claims behind a review.
//
// The order is load-bearing: cancellation and resource stops are decided first
// because evaluating evidence after a stop would perform a filesystem walk the
// user already cancelled. A resource stop is not success by itself — every
// completion rule still runs, via EvaluateBudgetCompletion, and only observed
// evidence can upgrade it to RunCompleted.
//
// deadlineExpired covers the deadline stop the loop reports as a nil error,
// because a wall-clock bound is still authoritative. A caller that has already
// normalised the deadline into context.DeadlineExceeded passes false and gets
// identical behaviour through the error branch.
//
// The issues are non-empty only when the verdict is a review produced by the
// deterministic answer audits; every other review (lifecycle and resource
// conditions) has no claim list to carry. Callers that need the work proof use
// ClassifyRunOutcome; both share one implementation.
func ClassifyRun(err error, input CompletionInput, deadlineExpired bool) (RunVerdict, string, []contract.GroundingIssue) {
	out := ClassifyRunOutcome(err, input, deadlineExpired)
	return out.Verdict, out.Reason, out.Issues
}

// ClassifyRunOutcome classifies a finished run and carries the evidence proof
// alongside the verdict.
func ClassifyRunOutcome(err error, input CompletionInput, deadlineExpired bool) RunClassification {
	switch {
	case errors.Is(err, context.Canceled):
		return RunClassification{Verdict: RunCancelled, Reason: "interrupted"}
	case errors.Is(err, context.DeadlineExceeded):
		return budgetVerdict(input, "deadline reached")
	case errors.Is(err, budget.ErrExhausted):
		reason := "budget exhausted"
		var exhausted *budget.ExhaustedError
		if errors.As(err, &exhausted) {
			reason = exhausted.Error()
		}
		return budgetVerdict(input, reason)
	case errors.Is(err, ErrTurnLimit):
		return RunClassification{Verdict: RunPaused, Reason: "turn limit reached"}
	case errors.Is(err, ErrTaskBlocked):
		reason := strings.TrimSpace(strings.TrimPrefix(err.Error(), ErrTaskBlocked.Error()+": "))
		if reason == "" {
			reason = "the runtime closed the task because no further action can make progress"
		}
		return RunClassification{Verdict: RunNeedsReview, Reason: reason}
	case errors.Is(err, ErrCapabilityUnavailable):
		// The control plane refused the turn before the provider was called.
		// Nothing executed and no model output exists, so this is neither a
		// model failure nor a review of work: the objective is unreachable in
		// this runtime until a capability or the objective changes.
		reason := strings.TrimSpace(strings.TrimPrefix(err.Error(), ErrCapabilityUnavailable.Error()+": "))
		if reason == "" {
			reason = "a required capability is unavailable in this runtime"
		}
		return RunClassification{Verdict: RunBlocked, Reason: reason}
	case errors.Is(err, ErrStaticOverhead):
		// Nothing was compacted because nothing could be: the window is
		// smaller than the fixed per-request cost. The task stays resumable
		// on a model that can hold it.
		reason := strings.TrimSpace(strings.TrimPrefix(err.Error(), "agent: "))
		return RunClassification{Verdict: RunNeedsReview, Reason: reason}
	case errors.Is(err, ErrContextOverflow):
		// The task state is intact; the runtime could not construct a request
		// that fits this model window. Report review rather than completion or
		// a terminal failure, so a larger model or a narrower objective can
		// continue the same task.
		reason := strings.TrimSpace(strings.TrimPrefix(err.Error(), ErrContextOverflow.Error()+": "))
		if reason == "" {
			reason = "the context could not be reduced to fit the model window"
		}
		return RunClassification{Verdict: RunNeedsReview, Reason: reason}
	case errors.Is(err, ErrNoModelOutput), errors.Is(err, ErrExecutionIntentWithoutTool),
		errors.Is(err, ErrRepetitiveOutput),
		errors.Is(err, ErrToolNormalizationFailed), errors.Is(err, ErrToolCallIncomplete),
		errors.Is(err, ErrOutputTruncated),
		errors.Is(err, ErrProviderStalled), errors.Is(err, ai.ErrStreamStalled):
		// These are model/protocol/transport lifecycle failures before any
		// requested action executed. They are non-terminal: the task identity,
		// evidence, and authority remain valid, so the human can retry the
		// turn and earlier mutations stay authoritative. A stalled compaction
		// summary reaches here wrapped by the compaction layer, which is why
		// the provider-level sentinel is checked too.
		return RunClassification{
			Verdict: RunNeedsReview,
			Reason:  strings.TrimPrefix(err.Error(), "agent: "),
		}
	case errors.Is(err, ErrProviderRequest), errors.Is(err, ErrProviderStream):
		// After at least one completed turn, the task is not failed: real work
		// and possibly a mutation exist, and marking them FAILED would make a
		// resumable interruption look unrecoverable. Review preserves the
		// checkpoint and the truthful reason.
		if len(input.Turns) > 0 || input.Mutations.Captured {
			return RunClassification{Verdict: RunNeedsReview, Reason: strings.TrimPrefix(err.Error(), "agent: ")}
		}
		// Nothing ran before the provider failed. A rate limit, credential
		// rejection, unknown model, or unreachable endpoint is an
		// infrastructure failure, not a task verdict: the task state is
		// untouched and a later attempt can start from the same checkpoint.
		return RunClassification{
			Verdict: RunFailedInfrastructure,
			Reason:  strings.TrimPrefix(err.Error(), "agent: "),
		}
	case err != nil:
		return RunClassification{Verdict: RunFailed, Reason: err.Error()}
	}
	if deadlineExpired {
		return budgetVerdict(input, "deadline reached")
	}
	completion := EvaluateTaskCompletion(input)
	out := RunClassification{
		Reason:   completion.Reason,
		Issues:   completion.Issues,
		Proof:    completion.Proof,
		Advisory: completion.Advisory,
	}
	if completion.Complete() {
		// A completion's reason is the limitation it declares, never a review
		// reason: the verdict is complete and the text says what could not be
		// observed.
		out.Reason = completion.Limitation
		if completion.State == CompletionCompletedLimited {
			out.Verdict = RunCompletedLimited
		} else {
			out.Verdict = RunCompleted
		}
		return out
	}
	out.Verdict = RunNeedsReview
	return out
}

// budgetVerdict applies the budget-completion rule to a resource stop: already
// complete evidence remains authoritative, and everything else stays paused
// under the caller's reason.
func budgetVerdict(input CompletionInput, reason string) RunClassification {
	completion := EvaluateBudgetCompletion(input, true)
	if completion.Complete() {
		if completion.State == CompletionCompletedLimited {
			return RunClassification{Verdict: RunCompletedLimited, Reason: completion.Limitation, Proof: completion.Proof, Advisory: completion.Advisory}
		}
		return RunClassification{Verdict: RunCompleted, Reason: completion.Limitation, Proof: completion.Proof, Advisory: completion.Advisory}
	}
	return RunClassification{Verdict: RunPaused, Reason: reason}
}
