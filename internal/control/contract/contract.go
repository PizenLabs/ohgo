// Package contract defines the bounded completion contract a user request
// implies, together with the small explicit vocabulary that names its limits.
//
// The package is data and vocabulary only. It never executes, authorizes, or
// decides completion; workspace builds the contract from user text, and agent
// consumes it as evidence about what would make a completion claim truthful.
// A constraint recognizer preserves the user's own words; it never decides
// whether an action is permitted.
package contract

import "strings"

// ObjectiveKind is the completion contract a request implies.
//
// It is deliberately coarser than routing intent: routing asks which authority
// the request needs, while completion asks what evidence would prove the
// request was satisfied. A read can complete with an answer; an execution can
// complete by running the requested check; a mutation needs an observed target
// change.
type ObjectiveKind string

// Completion objective kinds.
const (
	// ObjectiveInformational asks for an answer, not an action.
	ObjectiveInformational ObjectiveKind = "informational"
	// ObjectiveExecution asks for a process or check, not a repository change.
	ObjectiveExecution ObjectiveKind = "execution"
	// ObjectiveMutation asks for a repository change.
	ObjectiveMutation ObjectiveKind = "mutation"
)

// ExecutionMode says which observation proves an execution objective.
//
// ObjectiveExecution alone only says "something must run". That is too weak
// when the request asks to run the project itself: a successful environment
// probe ("node -v && npm -v") is an execution, but it is not the requested
// execution. The mode keeps the distinction deterministic, so completion can
// require the observation the request actually named.
type ExecutionMode string

// Execution modes.
const (
	// ExecutionCommand means the objective is a process or check that runs to a
	// successful terminal state. A named check, a build, or a one-shot command
	// proves it. It is the zero value so older checkpoints keep their meaning.
	ExecutionCommand ExecutionMode = ""
	// ExecutionRuntime means the objective is a long-running project or
	// service. A finished unrelated command is not proof: the runtime must be
	// launched and observed reaching a ready state and answering at least one
	// check while it stays alive.
	ExecutionRuntime ExecutionMode = "runtime"
)

// ChangeOp is the expected direction of one target change.
type ChangeOp string

// Target change operations.
const (
	// ChangeAny accepts any observed change to the target.
	ChangeAny ChangeOp = "change"
	// ChangeCreate requires the target to be absent before and present after.
	ChangeCreate ChangeOp = "create"
	// ChangeModify requires the target to exist before and differ after.
	ChangeModify ChangeOp = "modify"
	// ChangeDelete requires the target to exist before and be absent after.
	ChangeDelete ChangeOp = "delete"
)

// TargetKind names the kind of object a target addresses.
//
// A target is not always a repository coordinate. A migration names a
// technology, a request can name a command, and a report can address a
// resource. Keeping the kind explicit is what stops a semantic name such as
// "Next.js" from being mistaken for the file "Next.js".
type TargetKind string

// Target kinds.
const (
	// TargetPath is a repository-relative file or directory path.
	TargetPath TargetKind = "path"
	// TargetSymbol is a Go symbol name, optionally package-qualified.
	TargetSymbol TargetKind = "symbol"
	// TargetPackage is a Go package name.
	TargetPackage TargetKind = "package"
	// TargetTechnology is a technology, framework, or language the request
	// names as an objective ("convert this project to Next.js"). It is a
	// semantic target: it says what the result should be, never where the
	// files are.
	TargetTechnology TargetKind = "technology"
	// TargetRepository is the workspace itself ("this project", "the
	// repository"). It is a mutation scope, never a filesystem coordinate.
	TargetRepository TargetKind = "repository"
	// TargetCommand is a command the request names as an operation.
	TargetCommand TargetKind = "command"
	// TargetResource is a named non-code artifact or class ("documentation",
	// "configuration", "tests", "JSON"). It is a semantic target.
	TargetResource TargetKind = "resource"
)

// Filesystem reports whether the target addresses a concrete filesystem
// coordinate that structural evidence can check.
func (k TargetKind) Filesystem() bool {
	return k == TargetPath || k == TargetSymbol || k == TargetPackage
}

// MaxTargetLookupMisses bounds how many definitive structural lookups may
// report a named coordinate absent before the runtime treats it as not
// applicable.
//
// A target extracted from a request's wording is a hypothesis about where the
// work lives. A structural lookup that answers not_found is a positive
// observation of absence from the repository index, not a failed attempt: the
// index has looked and the name is not there. One such observation is enough
// to stop treating the wording as an obligation; keeping it blocking is what
// turns a wording heuristic into unbounded exploration.
//
// The bound is shared by the evidence layer and the completion evaluator so the
// two cannot disagree about when a target stopped being an obligation.
const MaxTargetLookupMisses = 1

// Target is one object named by the request.
type Target struct {
	// Kind is how Value is interpreted.
	Kind TargetKind
	// Value is the user's name for the target, after trimming path
	// punctuation. For a technology it is the technology name. For a
	// repository target it is a canonical label, not a path.
	Value string
	// Directory reports that a path target names a directory rather than one
	// file. It is meaningless for other kinds.
	Directory bool `json:"directory,omitempty"`
}

// MutationScopeKind says what a mutation objective may change.
type MutationScopeKind string

// Mutation scope kinds.
const (
	// MutationScopeUnspecified means the contract predates the explicit
	// scope. The evaluator falls back to the captured target snapshot.
	MutationScopeUnspecified MutationScopeKind = ""
	// MutationScopeWorkspace means the objective may change any path inside
	// the authorized workspace. A technology migration or a behavioural
	// objective ("fix the failing tests") normally has this scope.
	MutationScopeWorkspace MutationScopeKind = "workspace"
	// MutationScopePaths means the objective is bounded to the named files
	// and directories.
	MutationScopePaths MutationScopeKind = "paths"
)

// MutationScope is the explicit persistent mutation scope of an objective.
//
// It is deliberately separate from Targets: a target describes the desired
// result (a technology, a symbol, a file), while the scope describes where a
// persistent change is allowed. Deriving a path scope from a technology name
// would turn "convert to Next.js" into "change the file Next.js".
type MutationScope struct {
	// Kind is the scope class.
	Kind MutationScopeKind `json:"kind,omitempty"`
	// Files are the exact repository-relative files the objective may change.
	Files []string `json:"files,omitempty"`
	// Directories are repository-relative directories whose contents the
	// objective may change.
	Directories []string `json:"directories,omitempty"`
}

// Workspace reports whether the objective may change the whole workspace.
func (s MutationScope) Workspace() bool {
	return s.Kind == MutationScopeWorkspace
}

// ExplicitPaths reports whether the objective named a filesystem scope. A
// semantic or behavioural objective with no named path is not an explicit
// path scope even though it has targets.
func (s MutationScope) ExplicitPaths() bool {
	return s.Kind == MutationScopePaths && (len(s.Files) > 0 || len(s.Directories) > 0)
}

// ExpectedChange binds a target to the operation the request asks for.
//
// It is separate from Target so the scope list stays unique while a compound
// request can still carry per-target operations. OperationFor is the only
// lookup, so the two lists cannot drift at a call site.
type ExpectedChange struct {
	// Target is the coordinate the change applies to.
	Target Target
	// Operation is the direction the request asks for, or ChangeAny when the
	// request names a location without naming a direction.
	Operation ChangeOp
}

// VerificationKind says how a behavioural requirement is expressed.
type VerificationKind string

// Verification requirement kinds.
const (
	// VerifyAny requires a successful recognised check, with no target scope.
	VerifyAny VerificationKind = "any"
	// VerifyScope requires a successful check covering Scope.
	VerifyScope VerificationKind = "scope"
)

// VerificationCheck says what kind of check a requirement or command is.
//
// A passing build is not a passing test, and a passing test in another package
// is not a passing test here. The check kind is part of the evidence, not a
// decoration: completion matches it against the requirement.
type VerificationCheck string

// VerificationTier groups a verification requirement by the kind of evidence
// that can establish it.
//
// The tiers are evidence classes, not confidence levels:
//
//	INVARIANT    a stable state independent of time: file/diff integrity,
//	             schema shape, counters, persistent data, a passing check.
//	TEMPORAL     a property established over an explicit bounded observation
//	             window: a polled state transition, waiting for an async
//	             result, or a value that must settle within a declared bound.
//	             A single discrete assertion is not temporal evidence.
//	ADVERSARIAL  a negative property proved by trying to violate it: no secret
//	             leakage, no scope creep, no mutation outside a transaction.
type VerificationTier string

// Verification tiers.
const (
	// TierInvariant is evidence of a stable state independent of time. It is
	// the default for requirements that do not name a stronger tier, so legacy
	// contracts keep their ordinary check semantics.
	TierInvariant VerificationTier = "invariant"
	// TierTemporal is evidence gathered within a bounded polling or waiting
	// window whose end state settled. A discrete assertion outside a window
	// cannot satisfy it.
	TierTemporal VerificationTier = "temporal"
	// TierAdversarial is negative evidence: the check attempted the forbidden
	// condition (leak, scope creep, out-of-transaction mutation) and observed
	// it absent.
	TierAdversarial VerificationTier = "adversarial"
)

// Valid reports whether the tier is one this build defines.
func (t VerificationTier) Valid() bool {
	switch t {
	case TierInvariant, TierTemporal, TierAdversarial:
		return true
	default:
		return false
	}
}

// AdversarialKind names the negative property an adversarial requirement
// proves. Empty and any mean the requirement accepts any passed adversarial
// check; a specific kind binds the evidence to that property.
type AdversarialKind string

// Adversarial kinds.
const (
	// AdversarialAny accepts any passed adversarial check.
	AdversarialAny AdversarialKind = "any"
	// AdversarialSecrets proves no secret, credential, or token leaked into
	// the observed surface.
	AdversarialSecrets AdversarialKind = "secrets"
	// AdversarialScope proves no mutation occurred outside the requested
	// mutation scope.
	AdversarialScope AdversarialKind = "scope"
	// AdversarialTransaction proves no mutation occurred outside an active
	// transaction.
	AdversarialTransaction AdversarialKind = "transaction"
	// AdversarialNegative proves a negative assertion (an element is absent,
	// hidden, unchecked, or text does not contain a forbidden value).
	AdversarialNegative AdversarialKind = "negative"
)

// Valid reports whether the kind is one this build defines.
func (k AdversarialKind) Valid() bool {
	switch k {
	case AdversarialAny, AdversarialSecrets, AdversarialScope, AdversarialTransaction, AdversarialNegative:
		return true
	default:
		return false
	}
}

// Verification checks.
const (
	// CheckAny accepts any recognised successful check.
	CheckAny VerificationCheck = "any"
	// CheckTest is a test run.
	CheckTest VerificationCheck = "test"
	// CheckBuild is a build or compile check.
	CheckBuild VerificationCheck = "build"
	// CheckVet is a static analysis check.
	CheckVet VerificationCheck = "vet"
)

// Observation is the weakest observation modality that can establish a
// requirement.
//
// A check kind (test, build, vet) says what command ran; an observation says
// what the command could actually see. A static build cannot establish that a
// rendered page loops, and a single rendered snapshot cannot establish motion.
// The contract records the modality the user's stated outcome requires, so
// completion cannot accept a check that proves a different property merely
// because it exited zero.
type Observation string

// Observation classes, ordered from weakest to strongest.
const (
	// ObserveTest requires code to have run: a test run or a live
	// observation. It is the minimum for a stated value, a crash that must
	// stop, or any other outcome a static build cannot establish.
	ObserveTest Observation = "test"
	// ObserveBehavioral requires a live service or browser observation of the
	// rendered result. A build or an isolated unit test does not observe it.
	ObserveBehavioral Observation = "behavioral"
	// ObserveInteraction requires a real state transition: a live interaction
	// (click, type, toggle) followed by an observation of the resulting state,
	// established either by the runtime's live browser assertion or by a
	// declared deterministic scripted check (Playwright/Node/shell with an
	// explicit interaction assertion). Geometry, appearance, and a rendered
	// snapshot prove what the page looks like, not that a control did anything.
	// It is a distinct property, so only an interaction observation covers it.
	ObserveInteraction Observation = "interaction"
	// ObserveVisual requires an observation of the rendered appearance: the
	// resolved compositing a visitor sees (an edge fade, opacity, border, or
	// color). A behavioural observation proves the page rendered and ran; it
	// does not prove how a surface looked. Appearance is an independent
	// property, so only a visual observation establishes it.
	ObserveVisual Observation = "visual"
	// ObserveMotion requires a property sampled across an animation timeline.
	// A single rendered snapshot cannot establish movement.
	ObserveMotion Observation = "motion"
	// ObserveLoop requires a complete motion cycle: the advance over one
	// iteration was measured against the repeated unit, or the sampled state
	// returned to its start. Only this class can support a continuity claim.
	ObserveLoop Observation = "loop"
	// ObserveCoverage requires a complete motion cycle plus spatial coverage:
	// at every sampled phase the repeated items cover the viewport and no gap
	// exceeds the declared tolerance. A mathematically closed cycle can still
	// leave a visible hole, so a loop measurement alone is not enough for a
	// gap/empty-space outcome.
	ObserveCoverage Observation = "coverage"
	// ObservePerformance requires a timing or resource measurement: frame
	// timing, latency, or load cost. No current capability produces it, so a
	// requirement that names it is unmeasurable rather than merely unmet. A
	// motion sample or a rendered snapshot must never imply it.
	ObservePerformance Observation = "performance"
)

// Rank orders observations by strength. The empty observation requires no
// modality and ranks zero.
func (o Observation) Rank() int {
	switch o {
	case ObservePerformance:
		return 7
	case ObserveCoverage:
		return 6
	case ObserveLoop:
		return 5
	case ObserveMotion:
		return 4
	case ObserveVisual:
		return 3
	case ObserveInteraction:
		// Interaction is a distinct property rather than a stronger rendering
		// sample; Covers special-cases it. The numeric rank only keeps it above
		// a static/test check for callers that compare strength.
		return 3
	case ObserveBehavioral:
		return 2
	case ObserveTest:
		return 1
	default:
		return 0
	}
}

// Covers reports whether this observation can establish the required one.
//
// Timing is a different property, not a stronger motion observation: a
// measured cycle says nothing about frame cost, and a performance measurement
// says nothing about whether the rendered result loops. Every other class
// implies the weaker ones (a measured cycle is also a movement sample and a
// live observation; a covered cycle is also a loop).
func (o Observation) Covers(required Observation) bool {
	if required == Observation("") {
		return true
	}
	if required == ObserveVisual {
		// Appearance is a distinct property: a motion sample, a loop
		// measurement, or a rendered behavioral check says the page ran, not
		// how its surface looked. Only a visual observation covers it.
		return o == ObserveVisual
	}
	if required == ObserveInteraction || o == ObserveInteraction {
		// Interaction is likewise distinct: geometry, appearance, motion, and a
		// rendered snapshot prove the page rendered, not that a control caused
		// a state transition. Only an interaction observation covers it.
		return o == required
	}
	if o == ObservePerformance || required == ObservePerformance {
		return o == required
	}
	return o.Rank() >= required.Rank()
}

// VerificationRequirement is one behavioural check the request asks for.
type VerificationRequirement struct {
	// Kind is any-check or scope-check.
	Kind VerificationKind
	// Scope is a repository-relative directory, "." for the module root, or
	// "*" for every package (or, for a behavioural objective with no named
	// target, every package the run changed).
	Scope string
	// Check is the kind of check that satisfies the requirement. The zero
	// value means CheckAny.
	Check VerificationCheck
	// Observation is the weakest observation class that satisfies the
	// requirement. Empty accepts any successful check. It is additive and
	// serialized so a resumed task keeps the modality its objective required.
	Observation Observation `json:"observation,omitempty"`
	// Tier is the evidence tier the requirement demands. Empty means
	// TierInvariant, preserving the ordinary check semantics for legacy
	// contracts.
	Tier VerificationTier `json:"tier,omitempty"`
	// Adversarial names the negative property a TierAdversarial requirement
	// proves. Empty or AdversarialAny accepts any passed adversarial check.
	Adversarial AdversarialKind `json:"adversarial,omitempty"`
}

// EffectiveTier returns Tier, or TierInvariant when the field is unset.
func (r VerificationRequirement) EffectiveTier() VerificationTier {
	if r.Tier == "" {
		return TierInvariant
	}
	return r.Tier
}

// EffectiveAdversarial returns Adversarial, or AdversarialAny when unset.
func (r VerificationRequirement) EffectiveAdversarial() AdversarialKind {
	if r.Adversarial == "" {
		return AdversarialAny
	}
	return r.Adversarial
}

// VerificationTiers is the three-tier decomposition of a verification contract.
//
// Decomposition is a view, not a second contract: the original requirements
// keep their order and fields, and the dated task or review reason can name
// which tier is still missing.
type VerificationTiers struct {
	// Invariant holds stable-state requirements (including untiered legacy
	// requirements).
	Invariant []VerificationRequirement
	// Temporal holds bounded observation-window requirements.
	Temporal []VerificationRequirement
	// Adversarial holds negative-evidence requirements.
	Adversarial []VerificationRequirement
}

// DecomposeVerification separates requirements into the invariant, bounded
// temporal, and adversarial evidence tiers. Unknown tier values are treated as
// invariant so a corrupted persisted value cannot silently drop a requirement
// from the mandatory set.
func DecomposeVerification(requirements []VerificationRequirement) VerificationTiers {
	var out VerificationTiers
	for _, requirement := range requirements {
		switch requirement.EffectiveTier() {
		case TierTemporal:
			out.Temporal = append(out.Temporal, requirement)
		case TierAdversarial:
			out.Adversarial = append(out.Adversarial, requirement)
		default:
			out.Invariant = append(out.Invariant, requirement)
		}
	}
	return out
}

// AcceptanceKind names how an inferred acceptance condition is proved.
type AcceptanceKind string

// Inferred acceptance condition kinds.
const (
	// AcceptanceContains requires the named literal value to appear in at
	// least one source file the run changed.
	AcceptanceContains AcceptanceKind = "contains"
)

// AcceptanceRequirement is one concrete acceptance condition inferred from a
// well-defined request that named no file target or behavioural check.
//
// It is the minimal default contract: completion must observe the artifact the
// user supplied (for example the exact link URL) in the changed source, in
// addition to a successful check after the change. It never names a path or
// grants authority; a truly ambiguous request still leaves Ambiguous set.
type AcceptanceRequirement struct {
	// Kind is how the value is proved.
	Kind AcceptanceKind `json:"kind,omitempty"`
	// Value is the exact literal from the request.
	Value string `json:"value,omitempty"`
	// Label is the user's name for the artifact ("discord"), used in review
	// and acceptance-ledger wording. It is descriptive, never a target.
	Label string `json:"label,omitempty"`
}

// Describe names the requirement in user-facing evidence terms.
func (r AcceptanceRequirement) Describe() string {
	label := strings.TrimSpace(r.Label)
	value := strings.TrimSpace(r.Value)
	switch {
	case label != "" && value != "":
		return label + " (" + value + ")"
	case value != "":
		return value
	default:
		return label
	}
}

// EffectiveCheck returns Check, or CheckAny when the field is unset.
func (r VerificationRequirement) EffectiveCheck() VerificationCheck {
	if r.Check == "" {
		return CheckAny
	}
	return r.Check
}

// IntentContract is the bounded, inspectable completion contract for one
// user request.
//
// It is extracted deterministically from the user's text. It is never built
// from model output, and it never grants authority: it only tells the runtime
// what evidence would make the request's completion claim truthful.
type IntentContract struct {
	// Objective is the user's request, trimmed. It is carried for the task
	// record and for the assessment rationale, never parsed as a command.
	Objective string
	// Kind is the completion objective.
	Kind ObjectiveKind
	// ExecutionMode refines an ObjectiveExecution: a one-shot command or check
	// versus the project's own long-running runtime. It is meaningless for any
	// other kind and stays empty (ExecutionCommand) for legacy contracts.
	ExecutionMode ExecutionMode
	// Targets are the unique objects the request names.
	Targets []Target
	// ExpectedChanges binds each target to its requested direction.
	ExpectedChanges []ExpectedChange
	// MutationScope is where a persistent change is allowed. It is separate
	// from Targets so a semantic target such as a technology never becomes a
	// filesystem scope.
	MutationScope MutationScope `json:"mutationScope,omitempty"`
	// Verification lists the behavioural checks the request asks for. A
	// mutation objective always has at least one requirement, because Phase 3
	// already requires a check after a change.
	Verification []VerificationRequirement
	// PlannedFiles are the repository-relative paths a human-approved plan
	// expects to change. They order implementation before verification; they
	// are not mutation authority and do not create pre-action target reads.
	PlannedFiles []string `json:"plannedFiles,omitempty"`
	// BehavioralObjective reports that the request's own success condition is
	// a named check ("fix the failing tests"), so no explicit target is needed
	// to assess alignment.
	BehavioralObjective bool
	// LayoutOutcomes are the rendered layout effects a layout mutation names
	// (grow, shrink, fit). Each needs measured geometry evidence that proves
	// the effect; a containment-only check of an unrelated element cannot
	// satisfy an expansion. Empty for non-layout objectives.
	LayoutOutcomes []LayoutOutcome `json:"layoutOutcomes,omitempty"`
	// Acceptance lists the minimal concrete acceptance conditions inferred from
	// a well-defined request that named no file target or behavioural check
	// (for example "add discord with link: https://…": the changed source must
	// contain that URL). It is populated only together with BehavioralObjective
	// and never replaces a named check or target. Empty means no inference
	// applied.
	Acceptance []AcceptanceRequirement `json:"acceptance,omitempty"`
	// Ambiguous reports that a mutation objective has no verifiable target and
	// no behavioural success condition. It is the only field that downgrades a
	// run before any execution happens; it never grants anything.
	Ambiguous bool
	// DiagnosisRequired reports that the request states a defect to repair, so
	// a successful result is not enough: the runtime must have observed the
	// target failing before the change and the same target recovering after it.
	// It is set from the request's own defect wording and never grants
	// authority. A feature request ("add a carousel") is not a diagnosis.
	DiagnosisRequired bool `json:"diagnosisRequired,omitempty"`
	// BaselineRequired reports that the request asks to add a behavior that
	// was not there. A passing observation after the change is then not enough:
	// the same target must have been observed unable to satisfy the behavior
	// before it, or the runtime cannot distinguish the requested addition from
	// a behavior that already existed. It is set from the request's own
	// additive wording and never grants authority.
	BaselineRequired bool `json:"baselineRequired,omitempty"`
	// Deferred reports that this informational contract is the readable phase
	// of an objective whose active authority cannot perform the full effect.
	// It is context for a phase review, not a standalone action directive.
	Deferred bool `json:"deferred,omitempty"`
	// DirectCommand reports that the objective is a shell command line, not
	// prose. Its completion evidence is the command's observed result; URL
	// arguments are endpoints, not external knowledge, and file-shaped
	// arguments are command targets, not repository coordinates the answer
	// must inspect. The field never grants authority: the security boundary
	// still evaluates the command.
	DirectCommand bool `json:"directCommand,omitempty"`
	// ConditionalMutation reports that the request stages an investigation or
	// understanding phase before a conditional future change ("investigate
	// first; if the issue is confirmed, fix it"). Kind remains Mutation so the
	// change remains authorized and grounded when the branch is reached, but
	// completion must not require the change until it is observed. The field is
	// additive and false for an unconditional mutation request.
	ConditionalMutation bool
	// Grounding is the structured semantic reading of the request: action,
	// entities, scope, assumptions, and ambiguities. It is the reference the
	// runtime validates a model proposal and final answer against. It is
	// extracted from user text, never from model output, and grants nothing.
	Grounding *IntentGrounding
	// RequiredFacets are the answer fields the request explicitly asked for.
	// They are extracted only from the user's own wording ("report the callers
	// and the tests"), never from model output. An informational answer that
	// omits one, or explicitly leaves it unverified, has not satisfied the
	// request even when the rest of the prose is correct.
	RequiredFacets []RequiredFacet
	// Issues are deterministic extraction notes, used in the review reason.
	Issues []string
}

// Facet is one requested answer field.
//
// A facet is a deliverable, not a topic: "the tests" mentioned in passing does
// not require a test inventory, while "report the tests" does. The extractor
// therefore requires an explicit request verb near the noun.
type Facet string

// Requested answer facets.
const (
	// FacetCallers is the set of symbols that call the named symbol.
	FacetCallers Facet = "callers"
	// FacetReferences is the set of reference sites for the named symbol.
	FacetReferences Facet = "references"
	// FacetCallSites is the set of concrete invocation sites.
	FacetCallSites Facet = "call_sites"
	// FacetImporters is the set of packages or files that import the target.
	FacetImporters Facet = "importers"
	// FacetDependencies is the set of packages or modules the target uses.
	FacetDependencies Facet = "dependencies"
	// FacetTests is the test files or test symbols associated with the target.
	FacetTests Facet = "tests"
	// FacetTestTooling is how the project runs its tests (script or command).
	FacetTestTooling Facet = "test_tooling"
	// FacetPackages is the package/module inventory in scope.
	FacetPackages Facet = "packages"
	// FacetEntrypoints is the set of application entry points.
	FacetEntrypoints Facet = "entrypoints"
	// FacetArchitecture is the architecture or component structure.
	FacetArchitecture Facet = "architecture"
	// FacetImpact is the direct and indirect effect of a change.
	FacetImpact Facet = "impact"
	// FacetFlow is an observed call or reference chain between named hops.
	FacetFlow Facet = "flow"
)

// RequiredFacet is one facet with the subject the request named, when any.
type RequiredFacet struct {
	// Facet is the requested answer field.
	Facet Facet
	// Subject is the code coordinate the request named for this facet, or ""
	// when the request did not name one.
	Subject string
}

// Label is the human-facing name of a facet, used in review reasons.
func (f Facet) Label() string {
	switch f {
	case FacetCallSites:
		return "call sites"
	case FacetTestTooling:
		return "test tooling"
	case FacetEntrypoints:
		return "entry points"
	case FacetDependencies:
		return "dependencies"
	case FacetFlow:
		return "flow"
	default:
		return string(f)
	}
}

// InformationalPhase returns the contract evaluated as the informational or
// investigation phase of a deferred objective.
//
// The objective, targets, and grounding stay attached so task identity and the
// eventual mutation branch survive. Mutation-only completion requirements are
// removed: the current authority or conditional branch cannot satisfy them
// yet, and judging the phase against them would report a false evidence gap.
func (c IntentContract) InformationalPhase() IntentContract {
	phase := c
	phase.Kind = ObjectiveInformational
	phase.Deferred = true
	phase.ExecutionMode = ExecutionCommand
	phase.Verification = nil
	phase.BehavioralObjective = false
	phase.Acceptance = nil
	phase.Ambiguous = false
	phase.DiagnosisRequired = false
	phase.BaselineRequired = false
	phase.Issues = nil
	return phase
}

// OperationFor returns the requested operation for a target.
func (c IntentContract) OperationFor(target Target) ChangeOp {
	for _, change := range c.ExpectedChanges {
		if change.Target == target {
			return change.Operation
		}
	}
	return ChangeAny
}
