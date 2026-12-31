// Package agent implements the model/tool loop: it sends a context to a
// provider, dispatches any tool calls the model requests, appends the results,
// and repeats until the model stops calling tools or the caller aborts.
//
// The loop depends on the StreamFn seam rather than a concrete provider, so a
// test can drive it with a scripted sequence of turns and assert on the exact
// messages and results the loop produced.
package agent

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/PizenLabs/ohgo/internal/control/budget"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/jsonschema"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/security"
)

// Tier classifies what a tool can do, for approval purposes.
type Tier string

// Capability tiers.
const (
	// TierRead is side-effect free.
	TierRead Tier = "read"
	// TierWrite mutates files.
	TierWrite Tier = "write"
	// TierExec runs processes.
	TierExec Tier = "exec"
)

// ApprovalPolicy decides how an approval gate treats a tier.
type ApprovalPolicy string

// Approval policies.
const (
	// PolicyAllow auto-approves the call.
	PolicyAllow ApprovalPolicy = "allow"
	// PolicyPrompt asks the user.
	PolicyPrompt ApprovalPolicy = "prompt"
	// PolicyDeny blocks the call.
	PolicyDeny ApprovalPolicy = "deny"
)

// Approval describes when a tool may run without prompting.
//
// The zero value requires a prompt for every call, which is deliberately
// conservative: a tool that forgets to declare approval is never silently
// auto-approved.
type Approval struct {
	// Tier is the capability the call exercises.
	Tier Tier
	// Reason is shown to the user in the approval prompt.
	Reason string
	// Policy overrides the gate's default for this tier when set.
	Policy ApprovalPolicy
	// Preview is the human-readable intended mutation, when available.
	Preview string
	// Diff mirrors Preview.
	Diff string
	// MutationPreview is the structured intended mutation.
	MutationPreview MutationPreview
	// PreviewMutation mirrors MutationPreview.
	PreviewMutation MutationPreview
}

// invalidInvocationAcquiredNoEvidence reports a call the tool refused before
// executing because its arguments did not satisfy the tool contract.
//
// It is request-level: no process started, no file was read, and no repository
// state was observed. Such a refusal cannot be evidence for the correction and
// must not consume the repair window's action allowance; the model has to
// submit a corrected invocation. Executed failures (a failed check, a probe
// that ran and returned an error) are evidence and remain charged.
func invalidInvocationAcquiredNoEvidence(result Result) bool {
	return result.IsError && result.FailureClass == ToolFailureInvalidArgument &&
		!result.Executes && !result.Finished
}

// TransactionOutcome is the lifecycle transition a tool outcome produced in
// an optional workspace transaction.
type TransactionOutcome string

// Transaction lifecycle outcomes.
const (
	// TransactionActive means an active transaction holds the outcome's staged
	// changes (or the call ran inside the active transaction without applying
	// it).
	TransactionActive TransactionOutcome = "active"
	// TransactionApplied means the transaction's staged changes were committed
	// to the host workspace; the outcome is a host mutation.
	TransactionApplied TransactionOutcome = "applied"
	// TransactionDiscarded means the transaction was aborted or its changes
	// were discarded without reaching the host.
	TransactionDiscarded TransactionOutcome = "discarded"
	// TransactionConflict means a commit was refused because host bytes
	// changed concurrently; the transaction remains active.
	TransactionConflict TransactionOutcome = "conflict"
)

// StagedChange is one file change held in an unapplied transaction shadow.
//
// It is runtime evidence from a transaction receipt, not a host mutation:
// Mutates stays false until the transaction is applied. Completion may
// evaluate staged changes against the shadow workspace, but the host
// filesystem and Git history remain unchanged.
type StagedChange struct {
	// Path is repository-relative and slash-separated.
	Path string `json:"path"`
	// Op is the transaction operation: add, modify, or delete.
	Op string `json:"op"`
	// TransactionID names the active transaction holding the change.
	TransactionID string `json:"transaction_id,omitempty"`
	// ShadowRoot is the absolute shadow-workspace root containing the staged
	// post-change bytes.
	ShadowRoot string `json:"shadow_root,omitempty"`
	// TypeChange marks a staged path whose filesystem kind changed relative
	// to the host (for example a symlink materialized as a regular file).
	// Unlike an ordinary add/modify it is a side-effect hazard the completion
	// boundary reports as a hard review reason.
	TypeChange bool `json:"type_change,omitempty"`
}

// IsTypeChange reports whether this staged change is a filesystem type
// change, either flagged by the producer or named by the receipt operation.
func (c StagedChange) IsTypeChange() bool {
	if c.TypeChange {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(c.Op)) {
	case "typechange", "type_change", "type-change", "symlink":
		return true
	default:
		return false
	}
}

// Result is what a tool returns.
type Result struct {
	// Text is the content the model sees.
	Text string
	// Details is the structured payload for UI rendering and logging.
	Details any
	// IsError marks a non-throwing failure.
	IsError bool
	// Mutates reports that the execution definitely changed the workspace. It
	// is set by the tool implementation from what it actually did, never from
	// model text, and is the runtime evidence completion uses to decide whether
	// a change still needs verification.
	Mutates bool
	// MutationAttempt reports that the call was a workspace-change attempt even
	// though it failed or was refused. It is not proof that anything changed:
	// it lets the control plane count consecutive failed edits or shell
	// rewrites and stop a retry loop without treating the attempt as evidence
	// or as a successful mutation.
	MutationAttempt bool
	// AffectedPaths are the repository-relative paths the tool deterministically
	// changed or wrote. A shell command can set this when its own syntax names
	// the targets (a redirect, rm, cp, mv). It is execution evidence, not a
	// model claim, and is empty when the tool cannot establish the paths: a
	// missing value must stay unattributed rather than become a guess.
	AffectedPaths []string `json:"affected_paths,omitempty"`
	// StagedChanges are changes held in an unapplied transaction shadow. They
	// are real edits to the shadow tree, but Mutates remains false because the
	// host workspace was not changed. Completion uses them to verify the
	// staged result without silently applying it.
	StagedChanges []StagedChange `json:"staged_changes,omitempty"`
	// EnvelopeFragment is set when this outcome accepted one fragment of a
	// fragmented tool call and the harness has not executed the logical call
	// yet. Nothing was applied: the field is staged and the runtime hands off
	// the next expected index and transaction key. It is transaction progress
	// for the planner, not repository evidence.
	EnvelopeFragment *EnvelopeFragment `json:"envelope_fragment,omitempty"`
	// TransactionID names the transaction this outcome acted on: the active
	// transaction holding StagedChanges, the transaction whose commit applied
	// changes, or the transaction an abort discarded.
	TransactionID string `json:"transaction_id,omitempty"`
	// TransactionOutcome is the structured lifecycle transition this outcome
	// produced. Empty means the call did not participate in a transaction.
	// It is evidence, not model prose: completion uses it to retire staged
	// changes on commit/abort and to require host verification after commit.
	TransactionOutcome TransactionOutcome `json:"transaction_outcome,omitempty"`
	// Executes reports that the tool started an arbitrary process. Such a
	// process may have changed the workspace even when the runtime cannot prove
	// it, so a mutation objective treats a successful execution as requiring a
	// later verification. It is not a claim that a change happened, and it is
	// not completion evidence on its own: a background spawn is started but
	// unfinished.
	Executes bool
	// Finished reports that the process described by Executes reached a
	// terminal state. For a background job, only the wait result that observes
	// the exit sets it; the spawn does not. Completion requires a finished,
	// successful execution, never merely a started one.
	Finished bool
	// Observation marks a successful result from a capability invocation that
	// was classified as a pure read-only repository inspection (for example a
	// shell git status or grep). The execution ran, but it cannot change the
	// workspace, so progress accounting treats it as an observation rather than
	// an action attempt.
	Observation bool
	// Verifies reports that the execution successfully checked the workspace
	// (tests, build, vet). It is evidence for completion, not authority: a
	// verification cannot grant a capability or stand in for a mutation.
	Verifies bool
	// Verification records what the successful check actually covered. It is
	// nil for a verifying tool that cannot report a command scope (a delegated
	// child, for example), which satisfies a generic requirement but not a
	// target-scoped one.
	Verification *VerificationEvidence
	// Candidates are the plausible targets an enumeration observed. They are
	// evidence for binding, never a selection.
	Candidates []TargetCandidate `json:"candidates,omitempty"`
	// Diagnosis records a failed check that successfully observed a defect.
	// It is separate from Verification because the call failed: it can prove
	// that a target was broken before a change, but it can never satisfy the
	// post-change verification obligation. The target and class are what bind
	// a later recovery to the same object.
	Diagnosis *VerificationEvidence
	// Runtime reports a live project runtime the capability started, observed
	// ready, checked, and confirmed stayed alive. It is nil for a command that
	// merely finished: Verifies alone never proves a runtime objective.
	Runtime *RuntimeEvidence
	// Useless marks a result that adds nothing to context and may be elided by
	// compaction (zero matches, a timeout). Ignored when IsError is set.
	Useless bool
	// Reused marks a successful result that restates an observation already
	// current in this run. It is not a new repository observation: evidence
	// recording must skip it or a reuse notice would look like changed file
	// content and manufacture a conflict.
	Reused bool
	// FailureClass is the provider-agnostic category of an execution failure,
	// when the producer can classify it (a missing credential, an unknown
	// capability, a timeout). Empty means unclassified.
	//
	// It is separate from Error text because the control plane must reason about
	// retryability, not match prose. It narrows nothing and authorizes nothing.
	FailureClass string
	// FailureRetryable reports that another attempt with the same invocation
	// may succeed. It is meaningful only when FailureClass is set; the zero
	// value means non-retryable, which is the conservative default.
	FailureRetryable bool
	// FailureStateDependent reports that the invocation failed because of the
	// current environment or target state rather than its arguments. The same
	// invocation may execute again only after an intervening state-changing or
	// readiness observation, and the failure ledger re-arms it a bounded number
	// of times so a readiness probe cannot become an infinite retry loop.
	FailureStateDependent bool
	// Refused marks a call the tool itself refused on authority or contract
	// grounds. The invocation was well-formed, but the live workspace cannot
	// perform it, so nothing was produced. It is an error for the model, which
	// must choose another kind or action, but it is not an execution failure:
	// completion must not treat it as an unrecovered failed call.
	Refused bool
	// CandidateRejected marks a call the runtime withheld because the task
	// shape's action surface did not include the tool. It is an error for the
	// model, which must choose another action, but it is not an execution
	// failure: nothing ran, so completion must not treat it as a failed call.
	CandidateRejected bool
	// FailureRejected marks a call the runtime refused before execution because
	// the identical capability and arguments already failed and the retry
	// budget for that failure class is spent. Nothing ran; it is a control
	// decision, never an execution failure.
	FailureRejected bool
	// ObservedAbsence marks an error that is itself a successful observation:
	// a probe established that the named path does not exist. The model still
	// sees an error (absence is not a value), but completion must not treat it
	// as an unrecovered execution failure.
	ObservedAbsence bool
	// AnswerRequired marks a withheld call made when the runtime offered no
	// tools at all: the evidence lifecycle asked for an answer, not another
	// action. Nothing ran, and the assistant text in the same turn is the
	// candidate answer, so completion may consider that turn final. Unlike a
	// generic candidate rejection, this is not a request to choose another
	// tool; there is no other tool.
	AnswerRequired bool
	// Exhausted is set when the tool refused work because the root budget
	// could not admit it. The loop records it as a resource stop after the
	// turn, so a budget refusal inside a tool is visible to the root instead
	// of looking like an ordinary tool error.
	Exhausted *budget.ExhaustedError
	// SecretFindings records what the Control Plane secret boundary observed
	// and withheld from this result. It carries classification and position,
	// never a secret value or a reversible encoding.
	SecretFindings []security.SecretFinding
	// SecretVisibility is the visibility the boundary applied to this result.
	SecretVisibility security.SecretVisibility
	// SecretStatus distinguishes clean, redacted, blocked, and scanner-failure
	// outcomes. Empty means the boundary did not run on this result.
	SecretStatus security.SecretScanStatus
}

// NegativeObservation reports an error result that is a completed negative
// observation rather than a failed capability.
//
// It covers two shapes: a probe that established absence (a missing path, a
// search with no match) and a command that ran to completion with a non-zero
// status. In both the runtime performed the call and the output is a fact the
// next turn can use. Completion must not treat either as an unrecovered failed
// call, sufficiency must not count it as a failed action, and the failure
// ledger must not refuse an identical retry. A recognised check that exits
// non-zero keeps ToolFailureVerification, so it is deliberately not covered.
func (r Result) NegativeObservation() bool {
	return r.ObservedAbsence || r.FailureClass == ToolFailureCommand
}

// Rejected reports that the capability never ran the call because its
// arguments or operation shape did not satisfy the capability's own contract.
//
// A malformed invocation is a harness contract error, not an observation about
// the project: it neither establishes nor contradicts anything, and nothing
// executed. Completion must not let a late malformed continuation downgrade a
// proof that real evidence already supports, so it is not pending failure and
// not outstanding work. The failure ledger still counts it, because an
// identical malformed repeat is a loop the runtime must be able to refuse, but
// it records the rejection at request level rather than as capability health.
func (r Result) Rejected() bool {
	switch r.FailureClass {
	case ToolFailureInvalidArgument, ToolFailureInvalidSelector,
		ToolFailureInvalidTarget, ToolFailureInvocationRejected,
		ToolFailureUnknownTool, ToolFailureUnsupported,
		ToolFailureAuthorization, ToolFailureCorrectionBudget,
		ToolFailureAnswerPlan, ToolFailureCapabilityUnavailable,
		ToolFailureOutsideWorkspace, ToolFailureSecretBlocked:
		return true
	}
	return false
}

// ContractRejection reports a request-level contract failure that a corrected
// invocation can avoid without changing the environment. Syntax/selector
// corrections are feedback, not failed strategies; a repeated identical
// rejection is still refused by the failure ledger and eventually contained as
// a loop.
func (r Result) ContractRejection() bool {
	if r.Refused || r.CandidateRejected || r.FailureRejected || r.AnswerRequired {
		return false
	}
	switch r.FailureClass {
	case ToolFailureInvalidArgument, ToolFailureInvalidSelector,
		ToolFailureInvalidTarget, ToolFailureUnknownTool, ToolFailureUnsupported:
		return true
	}
	return false
}

// ErrorResult builds an error result from a formatted message.
func ErrorResult(format string, args ...any) Result {
	return Result{Text: fmt.Sprintf(format, args...), IsError: true}
}

// Context is handed to a tool while it executes.
type Context struct {
	// Ctx is the request-scoped context; it carries the abort and deadline.
	Ctx context.Context
	// CallID is the id of the tool call this execution answers.
	CallID string
	// ToolName is the name of the running tool.
	ToolName string
	// SessionID identifies the owning session, for logging and telemetry.
	SessionID string
	// TaskID identifies the durable task this call belongs to, or "" for an
	// unattached run. Detached work such as a background job is scoped to it
	// so task completion can stop what the task started without touching a
	// concurrent task's processes.
	TaskID string
	// IdempotencyKey is the harness-issued identity of this side-effecting
	// call within the task/session scope. It is empty for pure inspection.
	// A tool may record it with its own effects; the harness uses the same key
	// to replay an already-completed call instead of executing it twice.
	IdempotencyKey string
	// Approve reports whether the caller pre-approved this invocation.
	Approved bool
	// ReadOnly reports that the authorization decision forbids workspace
	// writes. An execution tool must enforce it independently of its
	// arguments, or refuse to run. It is derived from the authority in force,
	// not from a command-text guess.
	ReadOnly bool
	// ConclusionMode is the terminal-outcome vocabulary of the active
	// informational contract. A control tool uses it to reject a verdict the
	// request did not ask for; the empty mode preserves the legacy unrestricted
	// vocabulary for embedders that do not install a contract.
	ConclusionMode contract.ConclusionMode
	// ConclusionFinal reports that the control plane's conclusion window is
	// closed and the terminal verdict is the only remaining action. A progress
	// observation at this boundary cannot satisfy the requirement and would
	// spend the turns the answer needs.
	ConclusionFinal bool
	// EvidenceGap is the control plane's current evidence-frontier review: the
	// requirement that is still unsatisfied, or empty when the contract is
	// met. A control tool reads it so its output never tells the model to
	// answer while the runtime still holds the answer boundary closed.
	EvidenceGap string
	// ExecutionObserved reports that the run has already observed a process
	// execution or check/runtime result, not merely source reads. A defect
	// conclusion without it is a static candidate finding, not a proven
	// production-reachable result.
	ExecutionObserved bool
	// AnswerPlanReview audits the claims of a pre-prose answer plan against
	// the evidence already observed. The loop installs it only for the plan
	// tool and only when the host authorized the preflight; nil means no
	// review is installed, and the tool records the plan without moving the
	// run's answer boundary.
	AnswerPlanReview func(plan AnswerPlan) []contract.GroundingIssue
	// OnProgress lets a long tool publish partial output.
	OnProgress func(Result)
	// Budget is the root-owned grant shared by this execution tree. It is
	// how a tool that starts detached work (a background job) charges that
	// work to the same root as the turn that requested it. Nil means the
	// caller installed no tree budget.
	Budget *budget.Budget
	// Deadline is the effective root deadline, inherited from the budget and
	// the run. Detached work must not be scheduled past it.
	Deadline time.Time
}

// VerificationPlanReporter identifies a verification invocation by the exact
// plan it runs.
//
// It is the runtime's deduplication seam: an identical plan that already
// passed against the current workspace state adds no evidence and must not be
// executed again. The tool owns the signature because only it knows which
// arguments change what the check observes; the runtime supplies the cache and
// the change-state guard. It grants no authority and proves nothing by itself.
type VerificationPlanReporter interface {
	// VerificationSignature returns a stable identity for one verification
	// invocation, or false when the arguments cannot be canonicalised.
	VerificationSignature(args map[string]any) (string, bool)
}

// ObservationReporter lets a capability declare that one invocation is a pure
// read-only observation whose exact result may be reused within a run.
//
// The dedicated repository readers are known by tool name; a general purpose
// capability such as the shell can classify one invocation from its arguments.
// Reuse never grants authority: the loop answers from a result it already
// admitted, and a workspace change invalidates the recorded snapshot.
type ObservationReporter interface {
	// ObservationCall reports whether this invocation only observes the
	// repository state and can be replayed instead of re-executed.
	ObservationCall(args map[string]any) bool
}

// ObservationCacheReporter lets an observation capability veto caching one
// result. An empty, failed, or partial investigation may be retryable once a
// provider recovers, while a factual answer at the same snapshot is reusable.
type ObservationCacheReporter interface {
	// CacheObservation reports whether this observed result may be replayed.
	CacheObservation(result Result) bool
}

// CapabilityReporter lets a tool refine the capability a specific invocation
// exercises, when its declared Approval tier is only the default.
//
// The declared tier answers "what does this tool usually do"; this answers
// "what does this call do". A shell tool is exec by default but writes a file
// when its command redirects output, and the admission layer needs the
// invocation-accurate answer to enforce a mutation boundary.
type CapabilityReporter interface {
	// Capability returns the tier for one invocation.
	Capability(args map[string]any) Tier
}

// MutationPathReporter lets a tool name the canonical workspace paths a call
// may change, so the dispatcher can serialize calls in one batch that overlap
// on a path.
//
// It is optional: a tool that cannot name its targets runs under the normal
// concurrency rules. A tool that reports no paths for malformed arguments is
// not serialized; Execute refuses such a call before it can mutate anything.
type MutationPathReporter interface {
	// MutationPaths returns the deduplicated canonical paths the invocation
	// may change.
	MutationPaths(args map[string]any) []string
}

// RunStateResetter is implemented by a tool that caches workspace state for
// one run. The loop calls ResetRunState at the start of each Run so a new
// prompt never inherits obsolete transaction shadows or staged assumptions
// from an earlier prompt.
type RunStateResetter interface {
	ResetRunState()
}

// Tool is one capability the model can invoke.
type Tool interface {
	// Name is the wire name the model calls.
	Name() string
	// Description is shown to the model.
	Description() string
	// Parameters is the JSON Schema for the arguments.
	Parameters() *jsonschema.Schema
	// Approval declares the capability tier.
	Approval() Approval
	// Exclusive reports whether this tool must run alone, with no other tool
	// call of the same batch in flight. Tools that mutate shared state (git
	// operations, package installs) must declare it; the default is shared.
	//
	// It is resolved from the raw arguments so a tool that is usually
	// side-effect free can opt a specific invocation into exclusivity.
	Exclusive(args map[string]any) bool
	// Execute runs the tool. It must honour ctx cancellation.
	Execute(ctx Context, args map[string]any) Result
}

// Spec renders a tool as the wire-level tool definition.
func Spec(tool Tool) ai.ToolSpec {
	return ai.ToolSpec{
		Name:        tool.Name(),
		Description: tool.Description(),
		Parameters:  tool.Parameters().RawJSON(),
	}
}

// CompactDescriptionBytes bounds one tool description for a local model. The
// schema stays exact; only prose shrinks, because a local model pays the whole
// static prompt in prefill and attends to all of it on every turn.
const CompactDescriptionBytes = 220

// SpecsFor renders every tool for one wire request. compact is the local-model
// view: the parameter schema is unchanged, while a long description is cut at
// its first sentence (or the byte bound) so prefill cost and attention load
// drop without changing what any argument means.
func SpecsFor(tools []Tool, compact bool) []ai.ToolSpec {
	out := make([]ai.ToolSpec, 0, len(tools))
	for _, tool := range tools {
		spec := Spec(tool)
		if compact {
			spec.Description = compactToolDescription(spec.Description)
		}
		out = append(out, spec)
	}
	return out
}

// compactToolDescription keeps the leading sentence a model needs to choose a
// tool and drops the usage essay after it.
func compactToolDescription(text string) string {
	text = strings.TrimSpace(text)
	if len(text) <= CompactDescriptionBytes {
		return text
	}
	// A sentence boundary inside the bound is better than a hard cut: the
	// first sentence states what the tool does, later ones state policy.
	window := text[:CompactDescriptionBytes]
	if i := strings.Index(window, ". "); i >= 20 {
		return window[:i+1]
	}
	cut := CompactDescriptionBytes - len("…")
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + "…"
}

// Specs renders every tool in order.
func Specs(tools []Tool) []ai.ToolSpec {
	out := make([]ai.ToolSpec, 0, len(tools))
	for _, tool := range tools {
		out = append(out, Spec(tool))
	}
	return out
}

// ArgumentValidator is an optional seam for a tool whose parser gives a more
// actionable error than generic JSON Schema validation.
//
// The schema stays machine-readable for the model, including numeric bounds.
// ValidateArgs consults this validator first so an over-limit call still
// reaches the tool's count-aware message instead of a generic branch summary.
type ArgumentValidator interface {
	ValidateArguments(args map[string]any) error
}

// ValidateArgs checks arguments against a tool's schema.
//
// A schema violation is converted into an error Result rather than aborting
// the turn, so the model can correct its own arguments on the next turn.
func ValidateArgs(tool Tool, args map[string]any) error {
	if validator, ok := tool.(ArgumentValidator); ok {
		if err := validator.ValidateArguments(args); err != nil {
			return err
		}
	}
	schema := tool.Parameters()
	if schema == nil {
		return nil
	}
	return schema.Validate(args)
}
