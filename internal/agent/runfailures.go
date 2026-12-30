package agent

import (
	"errors"
	"strings"

	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// Run-stage sentinels. They name the stage that failed before the generic
// completion verdict is formed, so a shell can report whether anything
// executed at all. They deliberately do not grant authority or carry evidence:
// an error is a stop, never a successful observation.
var (
	// ErrNoModelOutput means the provider produced no tool call and no visible
	// assistant text, so there is nothing to dispatch and nothing to answer.
	ErrNoModelOutput = errors.New("agent: NO_MODEL_OUTPUT")
	// ErrOutputTruncated means the provider stopped at the completion budget
	// before the model produced a complete tool call or visible answer. It is
	// distinct from ErrNoModelOutput: the model did produce output, but the
	// runtime cut it off, so the cause is the configured budget or a single
	// turn that exceeds the model's own output ceiling — not a silent model.
	ErrOutputTruncated = errors.New("agent: OUTPUT_TRUNCATED")
	// ErrExecutionIntentWithoutTool means the model announced an action it was
	// about to take but emitted no tool call, even after the bounded protocol
	// recovery request. The prose is never executed.
	ErrExecutionIntentWithoutTool = errors.New("agent: EXECUTION_INTENT_WITHOUT_TOOL")
	// ErrRepetitiveOutput means the model repeated the same status text
	// instead of taking the offered action: either verbatim inside one stream,
	// or across consecutive tool-free turns. The turn produced no result and
	// changed no task state, so the run stops at a review boundary rather than
	// spending further requests on the loop.
	ErrRepetitiveOutput = errors.New("agent: REPETITIVE_OUTPUT")
	// ErrToolNormalizationFailed means provider tool-call syntax could not be
	// normalized into canonical calls after the bounded recovery request.
	ErrToolNormalizationFailed = errors.New("agent: TOOL_NORMALIZATION_FAILED")
	// ErrToolCallIncomplete means a streamed tool call closed with incomplete
	// or malformed argument JSON. The call was never dispatched; the task and
	// any earlier mutation remain valid, so the stop is recoverable.
	ErrToolCallIncomplete = errors.New("agent: TOOL_CALL_INCOMPLETE")
	// ErrProviderStalled means a provider stream produced no event for the
	// configured inactivity bound. No tool from that request executed, so the
	// stop is a recoverable transport failure rather than a failed task.
	ErrProviderStalled = errors.New("agent: PROVIDER_STALLED")
	// ErrProviderRequest means the provider request could not be opened at all.
	// It is recoverable in the task sense: nothing ran, and earlier turns and
	// mutations remain authoritative, so a later attempt can continue.
	ErrProviderRequest = errors.New("agent: PROVIDER_REQUEST_FAILED")
	// ErrProviderStream means an open provider stream failed before its
	// canonical message completed. No call from that turn was dispatched.
	ErrProviderStream = errors.New("agent: PROVIDER_STREAM_FAILED")
	// ErrInvalidProviderContext means the assembled outbound conversation
	// violates the provider-independent canonical contract. It is an internal
	// construction/serialization failure, not a provider or model failure: the
	// request never leaves the runtime, and the message names the offending
	// index, role, provenance, and shape so the constructing stage is
	// identifiable. See ai.ValidateMessages.
	ErrInvalidProviderContext = errors.New("agent: INVALID_PROVIDER_CONTEXT")
)

// Failure classes attached to Result.FailureClass. They are strings because a
// tool result crosses the durable evidence boundary, but the constants keep
// the vocabulary from drifting into prose-matching.
const (
	ToolFailureUnsupported   = "tool_unsupported"
	ToolFailureAuthorization = "tool_authorization_denied"
	// ToolFailureGuarded is a call the live workspace held back to protect its
	// boundary. Nothing ran and no capability failed; the model receives the
	// guard directive as a refusal, not as an execution error.
	ToolFailureGuarded  = "workspace_guarded"
	ToolFailureDispatch = "tool_dispatch_failed"
	ToolFailureStart    = "tool_start_failed"
	ToolFailureRuntime  = "tool_runtime_failed"
	// ToolFailureCommand is a command that ran to completion and returned a
	// non-zero exit status. The process started, produced output, and reported
	// a result; nothing about the runtime is broken. It is a negative
	// observation the model reads and adapts to, not a capability failure, so
	// it must not be refused on retry or veto completion. A recognised check
	// that exits non-zero is ToolFailureVerification instead, because it
	// contradicts the final state the proof depends on.
	ToolFailureCommand         = "command_failed"
	ToolFailureTimeout         = "tool_timeout"
	ToolFailureCancelled       = "tool_cancelled"
	ToolFailureVerification    = "verification_failed"
	ToolFailureInsufficient    = "verification_insufficient"
	ToolFailureInvalidArgument = "tool_invalid_arguments"
	// ToolFailureInvalidSelector is the request-level failure of a valid tool
	// asked to use a selector its selected operation does not accept.
	ToolFailureInvalidSelector = "tool_invalid_selector"
	// ToolFailureInvalidTarget is a request-level failure of a valid tool
	// asked to act on a coordinate it cannot use: a directory where a file is
	// required, a binary read as text, an unreadable path. The capability is
	// healthy and other targets remain eligible.
	ToolFailureInvalidTarget = "tool_invalid_target"
	// ToolFailureInvocationRejected is the class the loop assigns to a tool
	// error result the tool did not classify. A capability that ran and
	// answered with an error has rejected this invocation; it has not
	// reported itself broken. The class is request-level so one bad argument
	// cannot poison capability health or veto completion, while the failure
	// ledger still refuses the identical bytes.
	ToolFailureInvocationRejected = "tool_invocation_rejected"
	// ToolFailureUnknownTool is a proposal for a name the runtime does not
	// register. It is discovery feedback for the model, not capability health.
	ToolFailureUnknownTool = "tool_unknown_tool"
	// ToolFailureExecutionFailed is an execution that started and did not
	// complete. It never implies that retrying is safe.
	ToolFailureExecutionFailed = "tool_execution_failed"
	// ToolFailureTransport is a network transport that failed before a
	// response existed. It is a capability fault, retryable within the
	// ledger's bound, and never a rejected invocation.
	ToolFailureTransport = "tool_transport_failed"
	// ToolFailureOutsideWorkspace is a command refused before execution
	// because its own syntax names a persistent write outside the authorized
	// workspace. Nothing ran, so this is a control decision, not a failed
	// action.
	ToolFailureOutsideWorkspace = "outside_workspace"
	// ToolFailureCorrectionBudget is the answer-correction window refusing a
	// call beyond its small per-repair allowance. Nothing ran; the model must
	// answer from evidence it already has.
	ToolFailureCorrectionBudget = "correction_budget_exhausted"
	// ToolFailureAnswerPlan is the pre-prose claim audit refusing a plan.
	// Nothing ran and nothing was observed; the model must gather the missing
	// evidence or weaken the claim. It is a control decision, not a failed
	// action, so completion must not treat it as pending failure.
	ToolFailureAnswerPlan = "answer_plan_refused"
	// ToolFailureEnvironmentUnavailable is a capability that exists in the
	// runtime but cannot start because its required local tooling is missing
	// (for example no browser runner). It is an environment blocker, not a
	// request error.
	ToolFailureEnvironmentUnavailable = "environment_unavailable"
	// ToolFailureCapabilityUnavailable is a proposal for a capability the task
	// surface does not offer. Nothing ran. It is discovery feedback for the
	// model, distinct from an execution failure, and the control plane blocks
	// the task before this can happen for a *required* capability.
	ToolFailureCapabilityUnavailable = "tool_capability_unavailable"
	// ToolFailureSecretBlocked is content the secret boundary refused under
	// BLOCKED visibility. The secret was detected and withheld; the capability
	// itself did not fail.
	ToolFailureSecretBlocked = "secret_blocked"
	// ToolFailureSecretScan is a scanner/policy failure. It is fail-closed and
	// must never be reported as a clean scan or an ordinary invocation error.
	ToolFailureSecretScan = "secret_scan_failed"
)

// ProviderFailureReason classifies an error chain as a provider availability
// or transport failure. It returns "" for task, tool, and authority failures.
// The child writes this classification into its structured result so the
// parent does not have to infer a provider outage from prose.
func ProviderFailureReason(err error) string {
	if err == nil {
		return ""
	}
	if reason := contract.ProviderFailureReason(err.Error()); reason != "" {
		return reason
	}
	switch {
	case errors.Is(err, ErrProviderRequest):
		return "provider request failed"
	case errors.Is(err, ErrProviderStream):
		return "provider stream failed"
	case errors.Is(err, ErrProviderStalled):
		return "provider stalled"
	}
	return ""
}

// normalizationFailureReason renders structured normalization evidence without
// exposing the raw provider payload in an error string.
func normalizationFailureReason(failures []ai.ToolNormalizationFailure) string {
	if len(failures) == 0 {
		return "provider tool-call syntax could not be normalized"
	}
	first := failures[0]
	parts := []string{string(first.Status)}
	if first.Protocol != "" {
		parts = append(parts, first.Protocol)
	}
	if first.Reason != "" {
		parts = append(parts, first.Reason)
	}
	return strings.Join(parts, ": ")
}
