package agent

import (
	"strings"

	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// ProjectionRequest is the runtime state a projection may use to build the next
// model request.
//
// The field set is deliberately narrow. A projector sees the full live
// conversation, the completed turns, the tool surface, and the current system
// blocks. It does not see authority decisions, budget internals, or the
// security policy: it may narrow the action space, never authorize it.
type ProjectionRequest struct {
	// Messages is the complete live conversation for this run, including the
	// current user turn and every tool result. A projector must not mutate it.
	Messages []Message
	// Turns are the completed turns, in order.
	Turns []Turn
	// Turn is how many turns have completed before this request.
	Turn int
	// Tools is every tool the loop was constructed with.
	Tools []Tool
	// System is the base system prompt for this request.
	System []ai.SystemPromptBlock
	// ForceAnswer asks for the answer boundary even when the task shape would
	// otherwise keep probing. The loop sets it after repeated refusal-only
	// turns: every proposed action was withheld, so no proposal can make
	// progress and the only remaining output is prose. The projector should
	// close the tool surface and say so; it must not widen authority.
	ForceAnswer bool
	// Correcting reports that the previous answer failed the answer-level
	// review and this request may gather the missing evidence. The loop
	// reopens the constructed tool set for exactly this turn, so the runtime
	// block must describe that same surface: a stale "no tool is available"
	// verdict next to a live tool block tells the model contradictory facts.
	// It never widens authority; every call still crosses grounding and the
	// security gate.
	Correcting bool
	// CorrectionBudget is the number of actions this correction may still
	// execute. It is a control-plane fact, not a hint: the loop refuses
	// actions beyond it, while read-only observations remain available. The
	// projector states the consequence of an exhausted window and never
	// narrates the remaining count, so the model reasons about the evidence
	// instead of the scheduler.
	CorrectionBudget int
	// PlanGateArmed reports that the pre-prose answer-plan gate is still open:
	// the loop will offer the answer-plan tool when this projection reaches
	// the answer boundary. Without the flag the projector closes the surface
	// and tells the model no tool is available while the request still offers
	// prepare_answer.
	PlanGateArmed bool
	// PlanEvidenceOpen reports that the loop reopened the evidence surface
	// after a refused plan. The runtime block must describe those evidence
	// tools instead of the closed answer boundary the projector would
	// otherwise render beside a live tool block.
	PlanEvidenceOpen bool
	// ProtocolRetry reports that the previous request produced no completed
	// turn because its streamed tool call was incomplete or malformed. The
	// loop is repeating the same request with a corrective directive, not
	// advancing the task; the projector must not charge turn-based windows
	// or close the action surface as if the model had spent a turn observing.
	ProtocolRetry bool
}

// ProjectionResult is the view of the next request a projector returns.
//
// It is a view, never state: the loop keeps the full live conversation and the
// full tool set, and applies the projection only to the request it is about to
// send. A projector that returns nil Messages or nil Tools leaves that field
// unchanged; an empty, non-nil slice means "none". System blocks are appended
// after the base prompt.
type ProjectionResult struct {
	// Messages replaces the live conversation for this request when non-nil.
	Messages []Message
	// Tools replaces the offered tool set for this request when non-nil.
	Tools []Tool
	// Runtime is appended as the request's final runtime-state message, after
	// every cached message. It is the projection's briefing: current stage,
	// sufficiency, offered actions, and the evidence it rests on. A projector
	// must not return it as a system block, because a volatile system block
	// precedes the whole conversation and would invalidate the cached prefix on
	// every request.
	Runtime []string
	// Refusals maps a call signature (agent.CallSignature) to the runtime
	// reason it must not execute again. It is how the control plane's failure
	// memory reaches the execution boundary: a repeated failed proposal is
	// refused before any tool runs, while a different proposal stays possible.
	// A refusal narrows the action space and never grants authority.
	Refusals map[string]string
	// ToolChoice constrains this request's tool use when non-zero. A projector
	// uses it only for a capability it already offered; it cannot name a tool
	// outside the projected surface, and it never grants authority.
	ToolChoice ai.ToolChoice
	// Report describes what the projection did, for audit.
	Report ProjectionReport
}

// ProjectionReport is the explainable record of one projection.
//
// It answers the questions a context audit needs: which tool results were
// elided and why, which tools were offered or withheld, how large the request
// was before and after, and what evidence state supported the decision.
type ProjectionReport struct {
	// Applied reports whether a projector ran.
	Applied bool `json:"applied"`
	// Turn is the completed-turn index the projection preceded.
	Turn int `json:"turn"`
	// Reason explains a no-op or fallback.
	Reason string `json:"reason,omitempty"`
	// ElidedToolResults counts tool results replaced by bounded evidence.
	ElidedToolResults int `json:"elided_tool_results"`
	// ElidedBytes is the projected request size reclaimed by those elisions.
	// It makes context efficiency measurable instead of inferred from a count.
	ElidedBytes int `json:"elided_bytes,omitempty"`
	// KeptToolResults counts tool results sent verbatim.
	KeptToolResults int `json:"kept_tool_results"`
	// StateBlockBytes is the size of the appended runtime state block.
	StateBlockBytes int `json:"state_block_bytes,omitempty"`
	// Messages is the number of messages in the projected request.
	Messages int `json:"messages,omitempty"`
	// BytesBefore and BytesAfter are the estimated message bytes.
	BytesBefore int `json:"bytes_before"`
	BytesAfter  int `json:"bytes_after"`
	// ToolNames is the offered tool set.
	ToolNames []string `json:"tool_names,omitempty"`
	// Excluded names the tools withheld and why.
	Excluded []CandidateExclusion `json:"excluded,omitempty"`
	// Redundant names offered capabilities that cannot close the current gap.
	// They stay in the request's tool block so its cached prefix survives: a
	// narrowed tool set invalidates every cached token behind it, and an
	// effectiveness verdict is not worth that. A redundant capability is
	// continuation after an answer, never new evidence.
	Redundant []CandidateExclusion `json:"redundant,omitempty"`
	// Sufficiency is the evidence-sufficiency verdict.
	Sufficiency string `json:"sufficiency,omitempty"`
	// Stage is the projected task stage.
	Stage string `json:"stage,omitempty"`
	// Conversational reports that the request needs no capability because it
	// is ordinary conversation: the projection has withheld every tool and
	// omitted the evidence briefing. The loop swaps in its configured chat
	// prompt and omits reasoning for that request; a host may use the fact to
	// keep the turn out of work-oriented lifecycle state.
	Conversational bool `json:"conversational,omitempty"`
	// Progress classifies how the last completed turn changed the task:
	// "advancing", "stalled", or empty when the run has not been judged yet.
	// It is audit data for the semantic no-progress bound, never authority.
	Progress string `json:"progress,omitempty"`
	// NoProgressTurns is the number of consecutive completed turns that did
	// not advance the task boundary. It resets on any meaningful transition.
	// Waiting at the verification boundary is counted by VerificationTurns
	// instead, so this counter does not close that wait first.
	NoProgressTurns int `json:"no_progress_turns,omitempty"`
	// TrajectoryLiveness is the graduated liveness verdict derived from the
	// same completed turns, normalized strategy identities, repeated failures,
	// and state/evidence transitions. It is audit/telemetry evidence, never a
	// second authority path.
	TrajectoryLiveness *TrajectoryLiveness `json:"trajectory_liveness,omitempty"`
	// ExplorationTurns is the number of projections spent acquiring pre-action
	// evidence for a change or execution, across the explore and act stages. It
	// is the semantic budget that bounds a search which keeps finding something
	// new; the window is a share of the remaining turn grant, not a constant.
	ExplorationTurns int `json:"exploration_turns,omitempty"`
	// VerificationTurns is the number of projections spent waiting for the
	// check a change requires. It is the sole bound at that boundary and
	// restarts on a new change; a workspace without a check command settles as
	// a limitation instead of consuming this budget.
	VerificationTurns int `json:"verification_turns,omitempty"`
	// VerificationActionTurns counts non-action turns after the runtime has
	// supplied a selector verification candidate and the check path. It is a
	// convergence bound, not the verification budget: a real check attempt or
	// a change resets it.
	VerificationActionTurns int `json:"verification_action_turns,omitempty"`
	// RepairTurns counts edit/repair mutations after a failed verification
	// attempt. It is a phase budget separate from VerificationTurns; when it
	// is spent the surface hands over to a final verification pass instead of
	// letting repairs starve the check.
	RepairTurns int `json:"repair_turns,omitempty"`
	// DegradedMode reports that the model's execution envelope is small, so
	// design-level evidence depth is reduced while safety invariants
	// (mutation scope, verification, failure handling, cleanup) remain in
	// force.
	DegradedMode bool `json:"degraded_mode,omitempty"`
	// ProofPlan is the change-class and diff-scoped proof ledger for this
	// projection. It is audit and briefing data, never a completion claim.
	ProofPlan *contract.ProofPlan `json:"proof_plan,omitempty"`
	// FinalEvidence is the bounded final evidence pass (HTTP statuses, exit
	// codes, console errors, diff summary) captured before a conclusion.
	FinalEvidence *FinalEvidence `json:"final_evidence,omitempty"`
	// AnswerEligible reports that the runtime already holds the evidence an
	// informational objective requires. The next visible assistant text is a
	// candidate final answer, so tool calls emitted alongside it are
	// continuation after the answer, not new evidence. The loop refuses those
	// calls instead of executing them.
	AnswerEligible bool `json:"answer_eligible,omitempty"`
	// ActionRequired reports that the task still owes a repository change or
	// execution before an informational answer may close its tool surface.
	// The answer-plan preflight must not close action tools while this is true.
	ActionRequired bool `json:"action_required,omitempty"`
	// Terminal reports that the runtime has closed the task. The loop must not
	// start another unrestricted reasoning cycle after the current request.
	Terminal bool `json:"terminal,omitempty"`
	// SurfaceClosedBy names the invariant or gate that withdrew every tool
	// from this request, empty when a capability stayed offered. It is audit
	// data that distinguishes a runtime closure from a model refusal.
	SurfaceClosedBy string `json:"surface_closed_by,omitempty"`
	// SurfaceClosureReason is the deciding gate's bounded explanation when
	// SurfaceClosedBy is set.
	SurfaceClosureReason string `json:"surface_closure_reason,omitempty"`
	// ObjectiveComplete reports that the objective's evidence conditions are
	// satisfied (the projection's complete stage). It is narrower than
	// AnswerEligible: a closed surface can be answer-only because the model
	// kept proposing refused calls, while a complete objective will still be
	// true evidence if the model never answers. The loop uses this to end the
	// run with the completed turns instead of reporting a block that would
	// erase a satisfied objective.
	ObjectiveComplete bool `json:"objective_complete,omitempty"`
	// StopReason explains a terminal verdict in evidence terms.
	StopReason string `json:"stop_reason,omitempty"`
	// TerminalOwner names the boundary that closed the run, for example
	// "verification_window" or "trajectory_liveness". It keeps audit and
	// benchmark data from collapsing a bounded verification wait into a model
	// loop (or vice versa).
	TerminalOwner string `json:"terminal_owner,omitempty"`
	// FailureClass carries the normalized repeated failure class when the
	// terminal owner is the trajectory breaker, for example transport_failure.
	FailureClass string `json:"failure_class,omitempty"`
	// Conclusion is the terminal semantic outcome when the runtime cannot
	// continue this run. It is set with a terminal verdict, so a host can
	// report UNRESOLVED and publish an authoritative explanation even when the
	// model produced no closing answer. It never completes or fails a task.
	Conclusion *RunConclusion `json:"conclusion,omitempty"`
	// Quarantine is non-nil while a timing-sensitive verification stall is held
	// open for a bounded read-only probe window instead of closing the whole
	// tool surface. Mutation and side-effecting capabilities are withheld; the
	// observation and probe surface stays offered. It never widens authority or
	// completes the task: once the probe budget is spent the stall escalates to
	// the same terminal review boundary.
	Quarantine *QuarantineState `json:"quarantine,omitempty"`
	// Missing names the unresolved requirements the projection withheld an
	// action for. It is audit data and the correction request's vocabulary:
	// a premature answer must name the evidence frontier it did not close.
	Missing []string `json:"missing,omitempty"`
	// Acceptance is the proof ledger mapping contract criteria to current
	// evidence or the exact remaining proof. It is audit and model-facing
	// briefing data, never a completion claim.
	Acceptance []string `json:"acceptance,omitempty"`
	// Unresolved names requirements the runtime checked and established
	// cannot be satisfied by this repository. They are reported limitations,
	// not reasons for another search.
	Unresolved []string `json:"unresolved,omitempty"`
	// UnresolvedFacets names the evidence facets the runtime established are
	// unobtainable from the offered capabilities (for example an interface
	// method selector whose concrete dispatch cannot be bound). Completion
	// reads this projection-time fact so an answer that states the facet as
	// UNKNOWN is the completed limitation rather than a review. It is runtime
	// state, never model text.
	UnresolvedFacets []string `json:"unresolved_facets,omitempty"`
	// VerificationLimited is non-empty when the objective requires a check and
	// the workspace has no supported command. The observed change is complete;
	// its verification is unavailable, so completion is limited rather than
	// pending.
	VerificationLimited string `json:"verification_limited,omitempty"`
	// Facets is the required-facet verdict for a relationship-shaped task,
	// formatted as "facet=STATE". Empty when the task declares no facets.
	Facets []string `json:"facets,omitempty"`
	// FacetCoverage is the satisfied/total facet count, e.g. "2/4".
	FacetCoverage string `json:"facet_coverage,omitempty"`
	// Provenance summarizes what kind of evidence the answer may rely on:
	// observed implementation, documentation, or external content. Completion
	// uses it to keep documentation claims distinguishable from observed facts.
	Provenance EvidenceProvenance `json:"provenance,omitempty"`
	// RecordedVerdict is the verdict of the latest complete investigation
	// conclusion, when the control plane recorded one. It is durable state, not
	// model text, and gives answer review a reference to prevent reversal.
	RecordedVerdict string `json:"recorded_verdict,omitempty"`
	// Shape is a one-line task-shape summary.
	Shape string `json:"shape,omitempty"`
	// Evidence is a bounded evidence-state summary.
	Evidence string `json:"evidence,omitempty"`
	// Elisions records each replaced tool result.
	Elisions []ProjectionElision `json:"elisions,omitempty"`
	// RetentionPolicy describes the bounds that decided what stayed exact.
	RetentionPolicy string `json:"retention_policy,omitempty"`
	// ExperienceApplied names the promoted experience records that influenced
	// this projection, for audit. It is never authority.
	ExperienceApplied []string `json:"experience_applied,omitempty"`
	// ExperienceHints are the bounded advisory lines appended to the runtime
	// state block. They are guidance, never a capability or completion claim.
	ExperienceHints []string `json:"experience_hints,omitempty"`
	// RequiredCapabilities names the capabilities the objective needs, in
	// shape order. It is derived from the completion contract, never from
	// model output.
	RequiredCapabilities []string `json:"required_capabilities,omitempty"`
	// AvailableOperations names what the constructed tool set can perform.
	// It is the availability fact the preflight compared against.
	AvailableOperations []string `json:"available_operations,omitempty"`
	// MissingCapabilities names the required capabilities the runtime cannot
	// perform. Non-empty means the loop must not send this request: the
	// objective cannot be executed, and a model turn would only discover it.
	MissingCapabilities []string `json:"missing_capabilities,omitempty"`
}

// ProjectionElision is one tool-result replacement in a projection.
type ProjectionElision struct {
	CallID string `json:"call_id"`
	Tool   string `json:"tool"`
	Policy string `json:"policy"`
	Before int    `json:"before_bytes"`
	After  int    `json:"after_bytes"`
}

// EvidenceReview converts a projection's sufficiency verdict into a
// completion veto. An empty string means the runtime had enough evidence for
// the request it sent; any other verdict means a model that answered anyway
// did so without the evidence the task required.
//
// The mapping lives here, on the report both the UI and headless paths already
// carry, so no host has to parse audit text or duplicate the vocabulary.
func (r ProjectionReport) EvidenceReview() string {
	// A terminal projection carries the runtime's own reason for closing the
	// task. It is more specific than the sufficiency category, and it is the
	// reason a review must preserve (a stalled run must not be reported as a
	// generic evidence gap or as a resource limit).
	if r.Terminal && strings.TrimSpace(r.StopReason) != "" {
		return r.StopReason
	}
	switch r.Sufficiency {
	case "", "SUFFICIENT":
		return ""
	}
	review := "runtime evidence was not sufficient for the objective"
	if r.Sufficiency != "" {
		review += " (" + r.Sufficiency + ")"
	}
	if r.Stage != "" {
		review += " at stage " + r.Stage
	}
	if len(r.Missing) > 0 {
		missing := r.Missing
		if len(missing) > 4 {
			missing = missing[:4]
		}
		review += "; missing: " + strings.Join(missing, "; ")
	}
	return review
}

// CandidateExclusion is one tool withheld from the model, with the runtime
// reason. It is audit data, never authority: the security boundary still
// evaluates every call that remains.
type CandidateExclusion struct {
	Tool   string `json:"tool"`
	Reason string `json:"reason"`
}

// QuarantineState describes the bounded read-only probe window that replaces
// a hard tool-surface lock when a verification stall is a timing flake.
//
// The scope is the mutation in progress: side-effecting capabilities stay
// withheld while observation and probe capabilities remain offered. It is
// audit and model-facing state, never authority: the offered surface is still
// intersected with the loop's built capability set, and every call still
// crosses the ordinary authorization gates.
type QuarantineState struct {
	// Cause is the classified missing-proof reason that opened the quarantine.
	Cause PauseCause `json:"cause,omitempty"`
	// ProbeBudget is the configured read-only probe bound.
	ProbeBudget int `json:"probe_budget,omitempty"`
	// ProbesRemaining counts the read-only probe requests left, including the
	// request this projection describes.
	ProbesRemaining int `json:"probes_remaining,omitempty"`
	// Scope names the changed paths whose mutation is paused while the
	// timing-sensitive check is re-probed.
	Scope []string `json:"scope,omitempty"`
	// QuarantinedTools names the side-effecting capabilities withheld for the
	// probe window (for example edit, write, delete, bash).
	QuarantinedTools []string `json:"quarantined_tools,omitempty"`
}

// DocumentationConflict is one observed version disagreement between prose and
// a dependency manifest. It is audit data, never authority: the answer must
// name both observed sources and versions instead of silently choosing one.
type DocumentationConflict struct {
	// Dependency is the manifest dependency name.
	Dependency string `json:"dependency"`
	// DocumentedVersion and DeclaredVersion are the version tokens as written.
	DocumentedVersion string `json:"documented_version"`
	DeclaredVersion   string `json:"declared_version"`
	// DocumentationPath and DocumentationLine locate the prose claim.
	DocumentationPath string `json:"documentation_path"`
	DocumentationLine int    `json:"documentation_line,omitempty"`
	// ManifestPath locates the declaring manifest.
	ManifestPath string `json:"manifest_path"`
	// DocumentedMajor and DeclaredMajor are the parsed major versions.
	DocumentedMajor int `json:"documented_major"`
	DeclaredMajor   int `json:"declared_major"`
}

// EvidenceProvenance is what a task's evidence can truthfully support.
//
// The distinction is load-bearing: a README is evidence of what the project
// says about itself, while a source read is evidence of what the implementation
// does. DocumentationTerms are the answer terms that appear in documentation
// but not in any observed implementation, so a completion check can require
// attribution instead of silently presenting a README claim as a repository
// fact. Nothing here is authority or proof by itself.
type EvidenceProvenance struct {
	// RequireAttribution reports that the objective is a broad repository
	// account, so documentation-only claims must be attributed.
	RequireAttribution bool `json:"require_attribution,omitempty"`
	// HasImplementation reports at least one observed source-content fact. A
	// manifest, configuration file, README, directory listing, or structural
	// inventory does not satisfy it: none of them proves execution.
	HasImplementation bool `json:"has_implementation,omitempty"`
	// HasConfiguration reports at least one configuration or manifest
	// observation. It declares intended topology or dependencies.
	HasConfiguration bool `json:"has_configuration,omitempty"`
	// HasDocumentation reports at least one documentation observation.
	HasDocumentation bool `json:"has_documentation,omitempty"`
	// HasRuntimeObservation reports a live runtime observation: a service
	// reached readiness and answered a check while alive. A finished build or
	// test is not a runtime observation.
	HasRuntimeObservation bool `json:"has_runtime_observation,omitempty"`
	// StructuralScope is COMPLETE, PARTIAL, or empty when no structural
	// observation exists.
	StructuralScope string `json:"structural_scope,omitempty"`
	// TestInventory is COMPLETE, PARTIAL, or NOT_QUERIED.
	TestInventory string `json:"test_inventory,omitempty"`
	// TestFiles is the observed snapshot test-file count, when known.
	TestFiles int `json:"test_files,omitempty"`
	// TestFilesKnown distinguishes an observed zero from an unknown count.
	TestFilesKnown bool `json:"test_files_known,omitempty"`
	// TestTotal is the observed test-symbol count, when known.
	TestTotal int `json:"test_total,omitempty"`
	// TestTotalKnown distinguishes an observed zero from an unknown count.
	TestTotalKnown bool `json:"test_total_known,omitempty"`
	// ImplementationPaths, ConfigurationPaths, and DocumentationPaths are
	// bounded coordinates for the observed claim classes.
	ImplementationPaths []string `json:"implementation_paths,omitempty"`
	ConfigurationPaths  []string `json:"configuration_paths,omitempty"`
	DocumentationPaths  []string `json:"documentation_paths,omitempty"`
	// ExternalRequired reports that the request explicitly needs external
	// knowledge.
	ExternalRequired bool `json:"external_required,omitempty"`
	// ExternalObserved reports at least one successful external observation.
	ExternalObserved bool `json:"external_observed,omitempty"`
	// DocumentationTerms are bounded lower-case answer terms that appear only
	// in documentation evidence. They are audit data, never authority.
	DocumentationTerms []string `json:"documentation_terms,omitempty"`
	// DocumentationConflicts are version disagreements between observed prose
	// and manifests. Each one must be stated with both sources in the answer.
	DocumentationConflicts []DocumentationConflict `json:"documentation_conflicts,omitempty"`
}
