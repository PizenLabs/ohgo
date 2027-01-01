package workspace

import (
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// The contract vocabulary lives in package contract so the execution engine can
// consume it without importing the authority layer (which already imports
// agent). These aliases keep the builder's call surface in workspace, where
// request classification lives.
type (
	ObjectiveKind           = contract.ObjectiveKind
	ChangeOp                = contract.ChangeOp
	TargetKind              = contract.TargetKind
	Target                  = contract.Target
	ExpectedChange          = contract.ExpectedChange
	VerificationKind        = contract.VerificationKind
	VerificationCheck       = contract.VerificationCheck
	VerificationRequirement = contract.VerificationRequirement
	AcceptanceRequirement   = contract.AcceptanceRequirement
	AcceptanceKind          = contract.AcceptanceKind
	Observation             = contract.Observation
	IntentContract          = contract.IntentContract
	RequiredFacet           = contract.RequiredFacet
	Facet                   = contract.Facet
	Operation               = contract.Operation
	Capability              = contract.Capability
	CapabilityNeed          = contract.CapabilityNeed
)

const (
	// Request capabilities.
	CapabilityRead        = contract.CapabilityRead
	CapabilityExecute     = contract.CapabilityExecute
	CapabilityInvestigate = contract.CapabilityInvestigate
	CapabilityMutate      = contract.CapabilityMutate
)

const (
	OpRead    = contract.OpRead
	OpSearch  = contract.OpSearch
	OpInspect = contract.OpInspect
	OpExec    = contract.OpExec
	OpWrite   = contract.OpWrite
	OpPatch   = contract.OpPatch
	OpDelete  = contract.OpDelete
	OpMove    = contract.OpMove
)

const (
	ObjectiveInformational = contract.ObjectiveInformational
	ObjectiveExecution     = contract.ObjectiveExecution
	ObjectiveMutation      = contract.ObjectiveMutation

	ExecutionCommand = contract.ExecutionCommand
	ExecutionRuntime = contract.ExecutionRuntime

	ChangeAny    = contract.ChangeAny
	ChangeCreate = contract.ChangeCreate
	ChangeModify = contract.ChangeModify
	ChangeDelete = contract.ChangeDelete

	TargetPath       = contract.TargetPath
	TargetSymbol     = contract.TargetSymbol
	TargetPackage    = contract.TargetPackage
	TargetTechnology = contract.TargetTechnology
	TargetRepository = contract.TargetRepository
	TargetCommand    = contract.TargetCommand
	TargetResource   = contract.TargetResource

	MutationScopeWorkspace = contract.MutationScopeWorkspace
	MutationScopePaths     = contract.MutationScopePaths

	VerifyAny   = contract.VerifyAny
	VerifyScope = contract.VerifyScope

	CheckAny   = contract.CheckAny
	CheckTest  = contract.CheckTest
	CheckBuild = contract.CheckBuild
	CheckVet   = contract.CheckVet

	ObserveTest        = contract.ObserveTest
	ObserveBehavioral  = contract.ObserveBehavioral
	ObserveInteraction = contract.ObserveInteraction
	ObserveVisual      = contract.ObserveVisual
	ObserveMotion      = contract.ObserveMotion
	ObserveLoop        = contract.ObserveLoop
	ObserveCoverage    = contract.ObserveCoverage
	ObservePerformance = contract.ObservePerformance

	AcceptanceContains = contract.AcceptanceContains
)

const (
	FacetCallers      = contract.FacetCallers
	FacetReferences   = contract.FacetReferences
	FacetCallSites    = contract.FacetCallSites
	FacetFlow         = contract.FacetFlow
	FacetImporters    = contract.FacetImporters
	FacetDependencies = contract.FacetDependencies
	FacetTests        = contract.FacetTests
	FacetTestTooling  = contract.FacetTestTooling
	FacetPackages     = contract.FacetPackages
	FacetEntrypoints  = contract.FacetEntrypoints
	FacetArchitecture = contract.FacetArchitecture
	FacetImpact       = contract.FacetImpact
)

// BuildIntentContract extracts a completion contract from a user request.
//
// The extraction is finite and deliberately conservative. It preserves what
// the user explicitly named and never invents a target. When a mutation
// objective names neither a target nor a behavioural check, Ambiguous is set so
// the completion evaluator can return NEEDS_REVIEW instead of guessing.
func BuildIntentContract(text string) IntentContract {
	objective := strings.TrimSpace(text)
	directCommand := IsShellCommand(objective)
	actionDirective := contract.ImperativeActionRequested(objective)
	noMutation := contract.NoMutationRequested(objective)
	contract := IntentContract{Objective: objective, DirectCommand: directCommand}

	if objective == "" {
		contract.Kind = ObjectiveInformational
		contract.Ambiguous = true
		contract.Issues = append(contract.Issues, "the request is empty")
		contract.Grounding = buildGrounding(objective, contract)
		return contract
	}

	intent := Classify(objective)
	// A whole-change prohibition is an authority boundary, not a hidden
	// mutation request. The regular classifier already excludes negated
	// clauses; this guard also covers phrasings such as "do not create a fix"
	// and "investigation only" that name the change as a class.
	mutation := RequestsMutation(objective)
	if noMutation && !ConditionalWorkflow(objective) {
		mutation = false
	}
	// Plan operations have one contract shape each: execution is a mutation,
	// while reference, discussion, and plan editing are informational even
	// when the sentence contains an execution-looking verb ("use the plan as
	// reference only", "change step 2 of the plan").
	switch planOperation := ClassifyPlanOperation(objective); planOperation {
	case PlanOperationReference, PlanOperationEdit, PlanOperationDiscuss:
		mutation = false
		noMutation = true
		actionDirective = false
		intent = IntentRead
	case PlanOperationExecute:
		mutation = true
		intent = IntentExecute
	}
	// A staged conditional request keeps the change as its objective so the
	// semantics, targets, and verification survive for the branch, but records
	// that the change is deferred until the investigation finds a reason for it.
	contract.ConditionalMutation = mutation && ConditionalWorkflow(objective)
	contract.DiagnosisRequired = mutation && defectRepairRequest(objective)
	switch {
	case mutation:
		contract.Kind = ObjectiveMutation
	case directCommand:
		// A command line asks for the program's observed result, even when its
		// text contains no natural-language execution verb. The completion
		// contract must require execution or the projection withholds the
		// very surface the request needs.
		contract.Kind = ObjectiveExecution
	case actionDirective:
		// An imperative directed at an operation ("call the tx commit
		// subcommand") asks for the operation to happen, not merely for a
		// report about it. A model-authored answer that admits the action was
		// never observed must not certify this objective as complete.
		contract.Kind = ObjectiveExecution
	case intent == IntentRead:
		contract.Kind = ObjectiveInformational
	case RequestsServiceExecution(objective):
		// Starting a service is an execution deliverable even when the request
		// also says to test it: the process and its readiness must be observed,
		// so an answer alone cannot complete the objective.
		contract.Kind = ObjectiveExecution
	case intent == IntentInvestigate:
		// Investigation is an informational deliverable even though it runs
		// under FUZZ and may execute to acquire evidence. Mapping it to an
		// execution objective made any successful process (the first `ls`, for
		// example) satisfy the contract, which withdrew the tool surface while
		// the model was still gathering evidence. The answer is what the user
		// asked for; the commands are how it is established.
		contract.Kind = ObjectiveInformational
	default:
		contract.Kind = ObjectiveExecution
	}
	if contract.Kind == ObjectiveExecution && RequestsRuntimeExecution(objective) {
		// Running the project is not proven by any finished process. The
		// contract must name the stronger observation before the model can
		// satisfy it with an environment probe such as "node --version".
		contract.ExecutionMode = ExecutionRuntime
	}

	contract.Verification = verificationRequirements(objective, contract.Kind)
	// A rendered-appearance request is targetless in the path sense but not
	// unbounded: the named surface property is its oracle. Without this flag a
	// correct visual fix was reported as "no verifiable target" before the
	// visual observation was even considered.
	visualOracle := visualAppearanceObjective(objective)
	layoutOracle := layoutObjective(objective)
	contract.BehavioralObjective = contract.Kind == ObjectiveMutation &&
		(behavioralMutationObjective(objective) || visualOracle || layoutOracle)
	// An issue-selection task names its target through the repository's issue
	// tracker, so its verification is bounded by the issue it selected rather
	// than a wildcard scope over every changed package. Its alignment oracle is
	// the observed change followed by successful verification.
	issueSelection := contract.Kind == ObjectiveMutation && issueSelectionObjective(objective)

	// Command arguments are not mutation targets: "./tools" in
	// "go test ./tools" is the verification scope, not the file to change.
	commandSpans := verificationArgumentSpans(objective)

	// Semantic targets are extracted first so a technology name such as
	// "Next.js" can never be re-read as a file path: the extension test that
	// recognises source files would otherwise classify it as one.
	//
	// A quoted "@" reference is attached context, not a coordinate the request
	// asks to change. Masking it before extraction keeps a screenshot or other
	// attachment name out of the mutation target set while an ordinary
	// unquoted "@path" still names a file.
	targetText := maskQuotedMentions(objective)
	if directCommand {
		// A command's arguments are program inputs, not repository
		// coordinates. "http://127.0.0.1:8765/" used to yield a directory
		// target "8765", which then demanded target content the request never
		// named.
		targetText = strings.Repeat(" ", len(targetText))
	}
	semantic := extractSemanticTargets(targetText)
	paths := extractPathTargets(targetText, commandSpans, semantic.values())
	symbols := extractSymbolTargets(targetText)
	packages := extractPackageTargets(targetText)

	add := func(target Target) {
		for _, existing := range contract.Targets {
			if existing == target {
				return
			}
		}
		// A request that names dozens of coordinates cannot be verified with a
		// small evidence set. Refuse to pretend otherwise.
		if len(contract.Targets) >= 8 {
			issue := "the request names more than 8 targets"
			seen := false
			for _, existing := range contract.Issues {
				if existing == issue {
					seen = true
					break
				}
			}
			if !seen {
				contract.Issues = append(contract.Issues, issue)
			}
			return
		}
		contract.Targets = append(contract.Targets, target)
		contract.ExpectedChanges = append(contract.ExpectedChanges, ExpectedChange{
			Target:    target,
			Operation: changeForAt(objective, target, targetStart(objective, target.Value)),
		})
	}
	for _, target := range semantic.all() {
		add(target)
	}
	for _, path := range paths {
		add(Target{Kind: TargetPath, Value: path.value, Directory: path.directory})
	}
	for _, value := range symbols {
		target := Target{Kind: TargetSymbol, Value: value}
		// A symbol introduced after a location or value connector is context for
		// the change, not the declaration being changed. "Change Save to reject
		// empty values with ErrEmpty" names ErrEmpty as the result the edit must
		// produce; requiring ErrEmpty's own declaration to change makes a correct
		// edit unsatisfiable. A direct mutation verb still wins: "Fix the issue
		// with Store.Save" derives ChangeModify and keeps Store.Save.
		// Every occurrence must be context: a phrase may introduce the same
		// symbol first as the subject of reproduction ("Reproduce the TestAdd
		// failure") and later as the result of the edit ("so TestAdd passes").
		if symbolMentionsAreContextOnly(objective, value) {
			continue
		}
		add(target)
	}
	for _, value := range packages {
		add(Target{Kind: TargetPackage, Value: value})
	}
	contract.MutationScope = mutationScopeFor(contract)
	contract.Grounding = buildGrounding(objective, contract)
	contract.RequiredFacets = requiredFacets(objective, contract.Kind)

	// A conditional change may be scoped by a named repository concept and an
	// explicit check rather than by a literal path: "understand the checkout
	// flow; if the issue is confirmed, fix it and run the tests". The concept
	// is not a filesystem target, but it is a scope and the named check is the
	// oracle, so the branch is not unbounded. This must be decided from the
	// request's own verification, before the mutation default adds VerifyAny.
	conceptOracle := !issueSelection && len(contract.Targets) == 0 && len(contract.Verification) > 0 &&
		contract.Grounding.HasConcept()
	// A request that states the expected outcome ("... so it equals unit price
	// times quantity") names the oracle even when it names no path. The wrong
	// value in the report and the expected value are the check the run must
	// establish, so the objective is assessable from observed evidence.
	expectedOracle := expectedOutcomeObjective(objective)

	if contract.Kind == ObjectiveMutation {
		// Phase 3 already requires a successful check after a change. Making it
		// explicit here lets the behavioural evaluator attach the target scope.
		if len(contract.Verification) == 0 {
			contract.Verification = []VerificationRequirement{{Kind: VerifyAny}}
		}
		if conceptOracle || expectedOracle {
			contract.BehavioralObjective = true
		}

		// A behavioural objective with no target has no package to scope the
		// check to. Requiring a repo-wide check is the only way to establish
		// that "the failing tests" are actually fixed; a narrow pass in an
		// unrelated package is not evidence for an unbounded oracle.
		//
		// An expected-outcome clause is different: it binds the check to the
		// behaviour the request described, and the evaluator bounds a
		// targetless behavioural objective by the packages the run changed.
		// Forcing a repo-wide check there would reject a correct local fix
		// because unrelated packages were not re-tested.
		if contract.BehavioralObjective && len(contract.Targets) == 0 &&
			!hasVerificationScope(contract.Verification) && !expectedOracle && !visualOracle && !layoutOracle &&
			!issueSelection {
			contract.Verification = []VerificationRequirement{{
				Kind:  VerifyScope,
				Scope: "*",
				Check: proseCheck(objective),
			}}
		}
		if issueSelection {
			contract.BehavioralObjective = true
		}
		if len(contract.Targets) == 0 && !contract.BehavioralObjective {
			if acceptance := inferredAcceptance(objective); len(acceptance) > 0 {
				// A concrete artifact ("add discord with link: https://…")
				// bounds acceptance even though it names no file or check: the
				// changed source must contain that value, and the ordinary check
				// after the change must pass. Leaving this open forced the model
				// to ask the user to invent a scope a simple link addition does
				// not need.
				contract.Acceptance = acceptance
				contract.BehavioralObjective = true
			} else {
				contract.Ambiguous = true
				contract.Issues = append(contract.Issues,
					"the request does not name a verifiable target or behavioural check")
			}
		}
		if contract.Ambiguous && quantifiedMutationPattern.MatchString(objective) &&
			uiAdditionSurface(objective) {
			// "I want to add 3 social icons to the contact section" is a
			// concrete rendered addition even though no file is named. Treating
			// it as an unknown READ made an open paused task claim it as an
			// implementation refinement, so the new request inherited a closed
			// evidence boundary and never reached the write surface.
			contract.Ambiguous = false
			contract.BehavioralObjective = true
			contract.Issues = removeIssue(contract.Issues,
				"the request does not name a verifiable target or behavioural check")
		}
	}
	// A bare mutation follow-up ("ok, fix it", "do it") refers to an earlier
	// result the request does not restate. A static syntax/build check cannot
	// establish that such a change worked: require at least a test-strength
	// observation so a one-line edit followed by a parse check is reported as
	// incomplete verification instead of proven work.
	if contract.Kind == ObjectiveMutation && contract.Ambiguous && IsTaskFollowUp(objective) {
		contract = addOutcomeObservations(contract, []Observation{ObserveTest})
	}
	// The stated outcome decides what the check must observe, not merely that
	// one ran. This applies to an execution objective too: "run the site and
	// confirm the carousel loops" needs a measured cycle, not just a live
	// process. An informational request has no result to observe.
	if contract.Kind != ObjectiveInformational && expectedOracle {
		contract = addOutcomeObservations(contract, expectedOutcomeObservations(objective))
	}
	// An execution request that explicitly sequences a browser interaction
	// with an assertion ("click #start, assert #hud is visible") asks for the
	// transition to be verified, not merely for the page to open. Browser
	// open is behavioral-level evidence with page modality; only an assertion
	// following the dispatched action satisfies the interaction observation.
	if contract.Kind == ObjectiveExecution && interactionVerificationRequested(objective) {
		contract = addOutcomeObservations(contract, []Observation{ObserveInteraction})
	}
	// An explicit visual-verification request is the one appearance case that
	// is a hard obligation. A plain appearance request ("make the edge soft")
	// only asks for the result; the evaluator records a limited proof when the
	// rendered surface was not observed instead of refusing a correct change.
	if contract.Kind != ObjectiveInformational && visualVerificationRequested(objective) {
		contract = addVisualObservation(contract)
	}
	// A rendered layout change is a geometry outcome. A static build or source
	// check establishes that the files exist, not where the regions sit; only a
	// live observation of the rendered result can establish the requested
	// layout. The change frame is required, so discussing a layout stays READ.
	if contract.Kind == ObjectiveMutation && layoutMutationRequest(objective) &&
		renderedLayoutObjective(objective) {
		contract = addOutcomeObservations(contract, []Observation{ObserveBehavioral})
		contract.LayoutOutcomes = deriveLayoutOutcomes(objective)
	}
	// An additive behavioral request is a claim that the behavior did not
	// exist before. A passing observation after the change cannot distinguish
	// the addition from a pre-existing effect, so the runtime must observe the
	// same target lacking it first. A defect request already carries the
	// equivalent obligation through DiagnosisRequired.
	if contract.Kind == ObjectiveMutation && !contract.DiagnosisRequired &&
		!greenfieldObjective(objective) &&
		additiveBehaviorObjective(objective) && behavioralObservationRequired(contract.Verification) {
		contract.BaselineRequired = true
	}
	if tierRequirements := verificationTierRequirements(objective, contract.Kind, contract.Verification); len(tierRequirements) > 0 {
		contract.Verification = append(contract.Verification, tierRequirements...)
	}
	return normalizeDelegatedContract(contract, noMutation, objective)
}

// issueSelectionObjective reports a task whose target is deliberately
// discovered from the repository's reported issues before implementation. The
// target is not absent from the request: the request names issue selection as
// the first phase, so the contract is not ambiguous as long as the observed
// change is followed by verification.
func issueSelectionObjective(objective string) bool {
	lower := strings.ToLower(objective)
	for _, phrase := range []string{
		"open bug", "open issue", "reported bug", "reported issue",
		"issue tracker", "issue tracking", "bug tracker",
	} {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	return false
}

// normalizeDelegatedContract strips nested-task coordinates from a conductor
// request while preserving its execution objective and no-mutation limit.
func normalizeDelegatedContract(c IntentContract, noMutation bool, objective string) IntentContract {
	if !noMutation || !contract.DelegatedExecutionRequested(objective) {
		return c
	}
	c.Kind = ObjectiveExecution
	c.Targets = nil
	c.ExpectedChanges = nil
	c.Verification = nil
	c.BehavioralObjective = false
	c.Acceptance = nil
	c.DiagnosisRequired = false
	c.BaselineRequired = false
	c.RequiredFacets = nil
	c.Ambiguous = false
	c.Issues = removeIssue(c.Issues, "the request does not name a verifiable target or behavioural check")
	if c.Grounding != nil {
		c.Grounding.Action = contract.GroundingExecute
		c.Grounding.Actions = []contract.GroundingAction{contract.GroundingExecute}
		c.Grounding.Entities = nil
		c.Grounding.Ambiguities = nil
	}
	return c
}

// uiAdditionSurface reports a named rendered surface for a quantified
// addition. It is a bounded scope: a page, section, header, footer, nav, card,
// button, icon set, or the site itself. A quantified change with no such
// surface still needs an explicit target or check.
func uiAdditionSurface(text string) bool {
	lower := strings.ToLower(text)
	for _, noun := range []string{
		"section", "page", "site", "header", "footer", "nav", "navbar",
		"menu", "hero", "card", "button", "icon", "form", "panel", "modal",
		"sidebar", "contact", "layout", "ui",
	} {
		if strings.Contains(lower, noun) {
			return true
		}
	}
	return false
}

// inferredAcceptance returns the minimal acceptance condition for a mutation
// request that names a concrete link but no file target or behavioural check.
//
// It applies only when the link is unambiguous: the request names an artifact
// (a link, URL, button, or similar), exactly one distinct link, and no
// competing alternatives. Two links, a choice between approaches, or a URL
// mentioned only as a source stay ambiguous so the runtime asks the human
// instead of guessing which artifact is the accepted result. The requirement
// is checked against the changed source by completion; it names no path and
// grants no authority.
func inferredAcceptance(text string) []contract.AcceptanceRequirement {
	if _, _, competing := splitAlternatives(text); competing {
		return nil
	}
	values := contract.ArtifactLinks(text)
	if len(values) != 1 || len(values[0]) > maxAcceptanceLinkBytes {
		return nil
	}
	value := values[0]
	return []contract.AcceptanceRequirement{{
		Kind:  contract.AcceptanceContains,
		Value: value,
		Label: acceptanceLabel(text, value),
	}}
}

// maxAcceptanceLinkBytes bounds the literal a lexical acceptance check binds.
// A longer token is not an artifact a bounded source scan should carry.
const maxAcceptanceLinkBytes = 2048

// acceptanceLabel names the artifact the request asks to add ("discord" in
// "add discord with link: …", "avatar" in "use this link … for avatar"). It
// looks before the link first and after it when the request only places the
// link into a named artifact. It returns "" when no meaningful word names the
// artifact; the requirement value still identifies it.
func acceptanceLabel(text, value string) string {
	index := strings.Index(text, value)
	if index < 0 {
		return ""
	}
	tokenize := func(part string) []string {
		return strings.FieldsFunc(part, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '_'
		})
	}
	tokens := tokenize(text[:index])
	for len(tokens) > 0 {
		last := strings.ToLower(tokens[len(tokens)-1])
		if !acceptanceLabelStopWords[last] {
			return last
		}
		tokens = tokens[:len(tokens)-1]
	}
	for _, token := range tokenize(text[index+len(value):]) {
		lower := strings.ToLower(token)
		if !acceptanceLabelStopWords[lower] {
			return lower
		}
	}
	return ""
}

// acceptanceLabelStopWords are request scaffolding and link nouns that do not
// name the artifact by themselves.
var acceptanceLabelStopWords = map[string]bool{
	"add": true, "adding": true, "include": true, "including": true,
	"put": true, "create": true, "insert": true, "with": true, "and": true,
	"to": true, "at": true, "in": true, "on": true, "a": true, "an": true,
	"the": true, "that": true, "which": true, "link": true, "links": true,
	"linking": true, "href": true, "url": true, "anchor": true, "button": true,
	"please": true, "opens": true, "opening": true, "points": true,
	"pointing": true, "goes": true, "going": true, "has": true, "having": true,
	"use": true, "using": true, "set": true, "place": true, "embed": true,
	"show": true, "display": true, "render": true, "this": true,
	"these": true, "those": true, "it": true, "for": true, "as": true, "of": true,
	"from": true, "into": true, "by": true,
}

// visualVerificationRequested delegates to the contract vocabulary without
// shadowing the package with the local IntentContract value.
func visualVerificationRequested(text string) bool {
	return contract.VisualVerificationRequested(text)
}

// visualAppearanceObjective delegates to the contract vocabulary without
// shadowing the package with the local IntentContract value.
func visualAppearanceObjective(text string) bool {
	return contract.VisualAppearanceObjective(text)
}

// deriveLayoutOutcomes delegates the rendered layout outcome vocabulary. It
// exists outside BuildIntentContract because that function's local contract
// value shadows the package name.
func deriveLayoutOutcomes(text string) []contract.LayoutOutcome {
	return contract.DeriveLayoutOutcomes(text)
}

// layoutObjective delegates to the contract vocabulary without shadowing the
// package with the local IntentContract value.
func layoutObjective(text string) bool {
	return contract.LayoutObjective(text)
}

// renderedLayoutObjective delegates to the contract vocabulary without
// shadowing the package with the local IntentContract value.
func renderedLayoutObjective(text string) bool {
	return contract.RenderedLayoutObjective(text)
}

// addVisualObservation attaches a required appearance observation. It lives
// outside BuildIntentContract because the local IntentContract value shadows
// the contract package identifier there.
func addVisualObservation(intent IntentContract) IntentContract {
	return addOutcomeObservations(intent, []contract.Observation{contract.ObserveVisual})
}

// StrengthenObservation adds one observation requirement to a contract without
// changing its objective, kind, targets, or authority.
//
// A correction can state a behavior the original request did not name ("it is
// still asymmetrical"). Strengthening the completion boundary keeps the new
// requirement durable across a resume, while the task identity and its scope
// stay untouched. The change only adds evidence obligations; it never grants
// execution or mutation authority.
func StrengthenObservation(intent IntentContract, observation contract.Observation) (IntentContract, bool) {
	if observation == "" {
		return intent, false
	}
	before := append([]VerificationRequirement(nil), intent.Verification...)
	updated := addOutcomeObservations(intent, []contract.Observation{observation})
	if slices.Equal(before, updated.Verification) {
		return updated, false
	}
	// The correction names the oracle the original request did not. The stale
	// "no verifiable target" ambiguity is no longer true, and the objective is
	// now behavioral because its completion requires an observed behavior.
	updated.Ambiguous = false
	updated.BehavioralObjective = true
	updated.Issues = removeIssue(updated.Issues, "the request does not name a verifiable target or behavioural check")
	if len(updated.Issues) == 0 {
		updated.Issues = nil
	}
	return updated, true
}

// ReconcileObservation attaches the observation requirements a checkpoint
// written before the field existed is missing.
//
// It re-derives only the stated outcome's modalities from the persisted
// objective. It never removes a verification requirement, changes the
// objective, narrows a scope, or grants authority: the repaired contract can
// only demand a richer observation than the recorded one. It may clear the
// old "no verifiable target" ambiguity when the objective itself names a
// visual oracle, because that oracle now bounds the evidence boundary.
func ReconcileObservation(intent IntentContract) (IntentContract, bool) {
	if intent.Kind == ObjectiveInformational {
		return intent, false
	}
	changed := false
	if intent.Kind == ObjectiveMutation &&
		(visualAppearanceObjective(intent.Objective) || layoutObjective(intent.Objective)) {
		if !intent.BehavioralObjective {
			intent.BehavioralObjective = true
			changed = true
		}
		if intent.Ambiguous {
			intent.Ambiguous = false
			intent.Issues = removeIssue(intent.Issues, "the request does not name a verifiable target or behavioural check")
			changed = true
		}
	}
	required := expectedOutcomeObservations(intent.Objective)
	for _, observation := range required {
		covered := false
		for _, requirement := range intent.Verification {
			if requirementObservation(requirement).Covers(observation) {
				covered = true
				break
			}
		}
		if !covered {
			return addOutcomeObservations(intent, required), true
		}
	}
	if visualVerificationRequested(intent.Objective) {
		for _, requirement := range intent.Verification {
			if requirementObservation(requirement).Covers(contract.ObserveVisual) {
				return intent, changed
			}
		}
		return addOutcomeObservations(intent, []contract.Observation{contract.ObserveVisual}), true
	}
	return intent, changed
}

// removeIssue returns issues without the exact entry.
func removeIssue(issues []string, remove string) []string {
	out := make([]string, 0, len(issues))
	for _, issue := range issues {
		if issue != remove {
			out = append(out, issue)
		}
	}
	return out
}

// behavioralObservationRequired reports whether the contract's outcome needs
// a live observation rather than a static check. Only those outcomes can be
// "added" in the sense that a pre-change baseline distinguishes them from
// behaviour that already existed.
func behavioralObservationRequired(requirements []VerificationRequirement) bool {
	for _, requirement := range requirements {
		switch requirement.Observation {
		case contract.ObserveBehavioral, contract.ObserveVisual, contract.ObserveMotion,
			contract.ObserveLoop, contract.ObserveCoverage:
			return true
		}
	}
	return false
}

// additiveBehaviorPattern names the verbs that ask for a behavior to be
// introduced. "Fix" and "change" are excluded: they already state a defect or
// an existing property and are governed by their own causal rules.
var additiveBehaviorPattern = regexp.MustCompile(
	`(?i)\b(?:add|adding|create|creating|implement|implementing|introduce|introducing|apply|applying|enable|enabling|support|supporting)\b`)

// greenfieldObjective names a build that starts with no implementation to
// observe. A pre-change baseline of a brand-new app is empty by construction;
// requiring it withheld a complete game whose only "addition" was its own
// initial implementation.
func greenfieldObjective(text string) bool {
	return greenfieldPattern.MatchString(text)
}

var greenfieldPattern = regexp.MustCompile(
	`(?i)\b(?:empty|fresh|new)\s+(?:repository|repo|project|workspace|directory)\b|` +
		`\bfrom\s+scratch\b|\bgreenfield\b|\bbuild\s+a\s+complete\b`)

// additiveBehaviorObjective reports whether the request asks to introduce a
// behavior rather than repair an existing one.
func additiveBehaviorObjective(text string) bool {
	return additiveBehaviorPattern.MatchString(text)
}

// ReconcileBaseline attaches the baseline obligation a checkpoint written
// before the field existed is missing.
//
// It only adds the obligation, and only for an additive behavioral objective:
// a repair keeps its diagnosis, and a request that never asked for a new
// behavior is untouched. The repaired contract can therefore demand richer
// evidence, never less.
func ReconcileBaseline(intent IntentContract) (IntentContract, bool) {
	if intent.Kind != ObjectiveMutation || intent.BaselineRequired || intent.DiagnosisRequired {
		return intent, false
	}
	if greenfieldObjective(intent.Objective) ||
		!additiveBehaviorObjective(intent.Objective) || !behavioralObservationRequired(intent.Verification) {
		return intent, false
	}
	intent.BaselineRequired = true
	return intent, true
}

// ReconcileDiagnosis marks a checkpoint written before the diagnosis field
// existed when its objective states a defect. It only adds the obligation: a
// contract that already recorded the flag keeps it, and a feature request is
// not turned into a defect.
func ReconcileDiagnosis(intent IntentContract) (IntentContract, bool) {
	if intent.Kind != ObjectiveMutation || intent.DiagnosisRequired {
		return intent, false
	}
	if !defectRepairRequest(intent.Objective) {
		return intent, false
	}
	intent.DiagnosisRequired = true
	return intent, true
}

// PhaseContract returns the contract the active authority can actually satisfy
// for this turn, and whether the persisted objective is deferred to a later
// authority.
//
// A task's completion contract describes the whole objective, which may need
// BUILD even though the current turn runs under ASK or FUZZ. Judging that turn
// against the mutation requirement would report a failed repository change for
// work the authority never permitted; the investigation or understanding phase
// would be mislabelled as an evidence gap. The phase contract is informational:
// it asks whether the turn produced a substantive answer, not whether it
// changed the repository. The caller must keep the task active rather than
// complete it, because the persisted objective is still outstanding.
//
// The original contract is returned unchanged when the active authority can
// perform it, including a mutation under BUILD and an execution under FUZZ or
// BUILD. An invalid authority cannot perform a mutation or execution objective,
// so that contract is deferred rather than silently treated as BUILD.
func PhaseContract(intent IntentContract, active Workspace) (IntentContract, bool) {
	canPerform := false
	switch intent.Kind {
	case ObjectiveInformational:
		return intent, false
	case ObjectiveMutation:
		canPerform = active == Build
	case ObjectiveExecution:
		canPerform = active == Fuzz || active == Build
	default:
		// An unset or unknown objective kind is not a phase. The completion
		// evaluator must review the unsupported contract instead of treating it
		// as an answer.
		return intent, false
	}
	if canPerform {
		return intent, false
	}
	return intent.InformationalPhase(), true
}

// hasVerificationScope reports whether a requirement names a package scope.
func hasVerificationScope(requirements []VerificationRequirement) bool {
	for _, requirement := range requirements {
		if requirement.Kind == VerifyScope {
			return true
		}
	}
	return false
}

// targetStart finds the first occurrence of a target value in the request, for
// operation extraction. A miss returns 0, which yields ChangeAny: a target the
// parser cannot place must not acquire a guessed direction.
func targetStart(text, value string) int {
	if value == "" {
		return 0
	}
	if index := strings.Index(strings.ToLower(text), strings.ToLower(value)); index >= 0 {
		return index
	}
	return 0
}

// changeForAt derives the requested operation from the clause immediately
// before a target.
//
// A verb separated from the target by a preposition names the target's
// location, not the target itself ("add a timeout in server.go"), so the
// operation is ChangeAny. This keeps a create request from rejecting an edit
// to an existing file that merely contains the new code.
func changeForAt(text string, target Target, start int) ChangeOp {
	if start <= 0 || start > len(text) {
		return ChangeAny
	}
	prefix := strings.ToLower(text[:start])
	cut := 0
	for _, separator := range []string{",", ";", "\n", " and ", " then ", " plus ", " so ", " & "} {
		if index := strings.LastIndex(prefix, separator); index >= 0 {
			if next := index + len(separator); next > cut {
				cut = next
			}
		}
	}
	clause := prefix[cut:]
	fields := strings.Fields(clause)
	for i := len(fields) - 1; i >= 0; i-- {
		op, ok := changeVerb(fields[i], target.Kind)
		if !ok {
			continue
		}
		between := fields[i+1:]
		for _, token := range between {
			if locationPrepositions[token] {
				return ChangeAny
			}
		}
		return op
	}
	return ChangeAny
}

// changeVerb maps a mutation verb to an operation for one target kind.
//
// "Add" creates a symbol but only locates code in a file; "write" overwrites a
// file but does not necessarily create one. Encoding that distinction here
// keeps the strict create/delete checks from firing on ordinary edits.
func changeVerb(verb string, kind TargetKind) (ChangeOp, bool) {
	switch verb {
	case "create", "new":
		return ChangeCreate, true
	case "delete", "remove", "drop", "unlink":
		return ChangeDelete, true
	case "update", "modify", "change", "edit", "fix", "refactor", "rewrite",
		"replace", "rename", "format", "tidy", "clean", "organize", "organise",
		"redesign", "rework", "revamp", "restyle", "redo", "overhaul",
		"modernize", "modernise", "redraw", "reimplement", "rearchitect":
		return ChangeModify, true
	case "add", "introduce", "write", "generate", "implement", "ensure":
		if kind == TargetSymbol {
			return ChangeCreate, true
		}
		return ChangeAny, true
	}
	return ChangeAny, false
}

// locationPrepositions mark a target as the place a change happens rather than
// the thing being changed.
var locationPrepositions = map[string]bool{
	"in": true, "inside": true, "into": true, "within": true, "under": true,
	"to": true, "from": true, "on": true, "at": true, "of": true, "for": true,
}

// verificationCommand matches the command forms whose arguments carry a
// package or path scope.
var verificationCommand = regexp.MustCompile(`(?i)\bgo\s+(test|build|vet)\b`)

// verificationArgumentSpans returns byte spans of arguments that belong to a
// Go verification command.
func verificationArgumentSpans(text string) [][2]int {
	var spans [][2]int
	for _, match := range verificationCommand.FindAllStringIndex(text, -1) {
		position := match[1]
		for position < len(text) {
			for position < len(text) && (text[position] == ' ' || text[position] == '\t') {
				position++
			}
			if position >= len(text) {
				break
			}
			if text[position] == ',' || text[position] == ';' || text[position] == '\n' || text[position] == '`' {
				break
			}
			start := position
			for position < len(text) && !strings.ContainsRune(" \t,;\n`", rune(text[position])) {
				position++
			}
			if position == start {
				position++
				continue
			}
			token := text[start:position]
			switch strings.ToLower(token) {
			case "and", "then", "plus", "&", "so":
				// End this command's argument list, but keep scanning later
				// commands in the same request: a failure-then-recovery prompt
				// names the verification command twice.
				position = len(text)
				continue
			}
			if strings.HasPrefix(token, "-") {
				continue
			}
			spans = append(spans, [2]int{start, position})
		}
	}
	return spans
}

// verificationRequirements extracts explicit command scopes and generic check
// language from a request.
func verificationRequirements(text string, kind ObjectiveKind) []VerificationRequirement {
	if kind == ObjectiveInformational {
		return nil
	}
	var out []VerificationRequirement
	addScope := func(scope string, check VerificationCheck) {
		scope = normalizeScope(scope)
		if scope == "" {
			return
		}
		for _, existing := range out {
			if existing.Kind == VerifyScope && existing.Scope == scope && existing.EffectiveCheck() == check {
				return
			}
		}
		out = append(out, VerificationRequirement{Kind: VerifyScope, Scope: scope, Check: check})
	}
	for _, match := range verificationCommand.FindAllStringSubmatchIndex(text, -1) {
		check := commandCheck(text[match[2]:match[3]])
		base := commandWorkingDirectory(text[:match[0]])
		scopes := commandScopes(text[match[1]:])
		if len(scopes) == 0 {
			addScope(scopeUnder(base, "."), check)
			continue
		}
		for _, scope := range scopes {
			addScope(scopeUnder(base, scope), check)
		}
	}
	prose := proseCheck(text)
	if len(out) == 0 && mentionsCheck(text) {
		out = append(out, VerificationRequirement{Kind: VerifyAny, Check: prose})
	}
	if scope := proseVerificationScope(text); scope != "" {
		addScope(scope, prose)
	}
	return out
}

// commandWorkingDirectory returns the directory named by a `cd <dir> &&`
// prefix immediately before a verification command. Multi-module repositories
// commonly write "cd backend && go test ./..."; without the prefix the parser
// treats "./..." as the repository root and demands coverage the command never
// claimed.
func commandWorkingDirectory(prefix string) string {
	segment := prefix
	if index := strings.LastIndexAny(segment, ";\n"); index >= 0 {
		segment = segment[index+1:]
	}
	fields := strings.Fields(segment)
	for index := len(fields) - 1; index >= 0; index-- {
		token := strings.Trim(fields[index], "'\"")
		if !strings.EqualFold(token, "cd") || index+1 >= len(fields) {
			continue
		}
		dir := strings.Trim(fields[index+1], "'\"")
		dir = strings.TrimSpace(dir)
		if dir == "" || dir == "&&" || strings.HasPrefix(dir, "/") || strings.Contains(dir, "..") {
			return ""
		}
		return strings.Trim(dir, "/")
	}
	return ""
}

// scopeUnder places a parsed command scope under its working directory.
func scopeUnder(base, scope string) string {
	if base == "" {
		return scope
	}
	switch scope {
	case "", "*", ".":
		return base
	}
	if strings.HasPrefix(scope, "/") || strings.Contains(scope, "..") {
		return ""
	}
	return path.Join(base, scope)
}

// commandCheck maps a Go verification subcommand to the check it performs.
func commandCheck(subcommand string) VerificationCheck {
	switch strings.ToLower(subcommand) {
	case "test":
		return CheckTest
	case "build":
		return CheckBuild
	case "vet":
		return CheckVet
	default:
		return CheckAny
	}
}

// proseCheck derives the check kind from the request's own words. It is
// deliberately coarse: "tests" is stronger evidence than "build", and a
// request that only says "verify" accepts any recognised check.
func proseCheck(text string) VerificationCheck {
	normalized := " " + normalizeRequest(text) + " "
	switch {
	case containsPhrase(normalized, []string{
		"tests", "test suite", "unit tests", "integration tests", "pytest",
		"run test", "run tests", "the test", "this test", "that test",
		"failing test", "failing tests", "npm test", "yarn test", "pnpm test",
		"cargo test", "go test",
	}):
		return CheckTest
	case containsPhrase(normalized, []string{"build", "builds", "compile", "compiles"}):
		return CheckBuild
	case containsPhrase(normalized, []string{"vet", "staticcheck", "lint"}):
		return CheckVet
	default:
		// A bare "test this project" names a verification outcome, not a
		// particular test-runner kind. HTTP/browser behaviour checks are valid
		// evidence for it; requiring a code-test check would reject the exact
		// serve-and-test workflow the runtime supports.
		return CheckAny
	}
}

// proseVerificationScope reads a package named as the place a check runs
// ("fix the failing tests in tools"). It is narrow on purpose: a generic word
// such as "production" or "the repository" is not a package coordinate.
var proseVerificationScopePattern = regexp.MustCompile(
	`(?i)\b(?:tests?|test suite|build)\s+(?:in|for|under)\s+(?:the\s+)?([a-z][a-z0-9_]*)\b`)

func proseVerificationScope(text string) string {
	match := proseVerificationScopePattern.FindStringSubmatch(text)
	if match == nil {
		return ""
	}
	value := strings.ToLower(match[1])
	switch value {
	case "the", "a", "an", "this", "that", "repository", "repo", "project",
		"code", "ci", "production", "general", "same", "package":
		return ""
	}
	return value
}

// commandScopes reads package/path arguments from the text after a Go
// verification subcommand. Only explicit path-like arguments are accepted;
// flags and their values are deliberately not guessed at.
func commandScopes(after string) []string {
	var scopes []string
	for _, field := range strings.FieldsFunc(after, func(r rune) bool {
		switch r {
		case ' ', '\t', ',', ';', '\n', '`':
			return true
		}
		return false
	}) {
		if strings.HasPrefix(field, "-") {
			continue
		}
		if field == "and" || field == "then" || field == "so" || field == "&" {
			break
		}
		if !strings.HasPrefix(field, ".") && !strings.Contains(field, "/") && !strings.HasSuffix(field, "...") {
			continue
		}
		scope := normalizeScope(field)
		if scope != "" {
			scopes = append(scopes, scope)
		}
	}
	return scopes
}

// normalizeScope maps a command argument to a repository-relative directory.
func normalizeScope(value string) string {
	value = strings.TrimSpace(strings.Trim(value, "`'\""))
	value = strings.TrimSuffix(value, ",")
	value = strings.TrimSuffix(value, ";")
	if value == "" {
		return ""
	}
	if value == "..." || value == "./..." {
		return "*"
	}
	value = strings.TrimPrefix(value, "./")
	value = strings.TrimSuffix(value, "/...")
	value = strings.TrimSuffix(value, "...")
	value = strings.Trim(value, "/")
	if value == "" || value == "." {
		return "."
	}
	if strings.Contains(value, "..") {
		return ""
	}
	return value
}

// mentionsCheck reports whether the request names a check without spelling out
// a command.
func mentionsCheck(text string) bool {
	normalized := " " + normalizeRequest(text) + " "
	for _, phrase := range []string{
		" test ", " tests ", " suite ", " build ", " compile ", " vet ",
		" verify ", " verification ", " passes ", " passing ", " pass ",
	} {
		if strings.Contains(normalized, phrase) {
			return true
		}
	}
	return false
}

// expectedOutcomeObjective reports whether the request states the result the
// change must produce: an expected-value clause ("so it equals 40.00 USD"),
// a normative outcome ("should show 40.00"), or an explicitly expected result.
//
// It is not a target. It is the oracle a targetless mutation needs: without it
// the runtime cannot tell "something changed" from "the reported behaviour is
// fixed", and the objective must stay reviewable.
func expectedOutcomeObjective(text string) bool {
	normalized := strings.TrimSpace(text)
	if behavioralDefectReport(normalized) {
		return true
	}
	for _, entry := range expectedOutcomePatterns {
		if entry.pattern.MatchString(normalized) {
			return true
		}
	}
	return false
}

// expectedOutcomeObservations returns every observation modality the stated
// outcome requires, strongest first and without duplicates.
//
// The request's wording is the only source: "display continuously in a closed
// loop" asks for a measured cycle, "without a gap" asks for a rendered layout
// observation, and "so it equals 40.00" asks for code to have run. Multiple
// properties need multiple observations; a timing requirement is not implied
// by a cycle measurement.
func expectedOutcomeObservations(text string) []contract.Observation {
	// A negative instruction is not a requested outcome. "Do not claim a
	// continuous loop" used to add a loop requirement, so an honest answer that
	// stated the missing cycle as a limitation still stopped at NEEDS_REVIEW.
	normalized := strings.TrimSpace(positiveRequestText(text))
	found := map[contract.Observation]bool{}
	for _, entry := range expectedOutcomePatterns {
		if entry.pattern.MatchString(normalized) {
			found[entry.observation] = true
		}
	}
	if behavioralDefectReport(normalized) {
		found[contract.ObserveTest] = true
	}
	out := make([]contract.Observation, 0, len(found))
	for observation := range found {
		out = append(out, observation)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Rank() > out[j].Rank() })
	return out
}

// positiveRequestText keeps the non-negated, non-question clauses of a
// request. Observation patterns are about the result the user asked for, not a
// result they explicitly forbade or a question they asked.
func positiveRequestText(text string) string {
	request := stripPoliteness(normalizeRequest(text))
	if request == "" {
		return text
	}
	var b strings.Builder
	for _, entry := range requestClauses(request) {
		if entry.asked || negatedClause(entry.text) {
			continue
		}
		clause := strings.TrimSpace(stripProhibitionTail(entry.text))
		if clause == "" {
			continue
		}
		b.WriteString(clause)
		b.WriteString(". ")
	}
	if b.Len() == 0 {
		return ""
	}
	return b.String()
}

// stripProhibitionTail removes a trailing "do not"/"never" instruction. It
// deliberately keeps "without": "loop without a gap" and "scroll without lag"
// state the required outcome, not a prohibition.
func stripProhibitionTail(clause string) string {
	lower := strings.ToLower(clause)
	cut := len(clause)
	for _, marker := range []string{" do not ", " don't ", " dont ", " never "} {
		if index := strings.Index(lower, marker); index >= 0 && index < cut {
			cut = index
		}
	}
	return strings.TrimSpace(clause[:cut])
}

// interactionVerificationRequested reports an explicit, non-negated
// execution request that both acts on a control and asserts a result. A bare
// page open cannot establish a click/type/select transition; the request's own
// wording names the interaction observation the completion contract needs.
var (
	interactionActionPattern    = regexp.MustCompile(`(?i)\b(?:click(?:s|ing)?|press(?:es|ing)?|tap(?:s|ping)?|toggl(?:e|es|ing)|submit(?:s|ting)?|fill(?:s|ing)?|type(?:s|d|ing)?|select(?:s|ing)?|choos(?:e|es|ing)|drag(?:s|ging)?)\b\s+(\w+)`)
	interactionAssertionPattern = regexp.MustCompile(`(?i)\bassert(?:s|ed|ing)?\b`)
	interactionOutcomePattern   = regexp.MustCompile(`(?i)\b(?:verify|verifies|verified|confirm|confirms|confirmed|check|checks|expect|expects)\b[^.]{0,80}\b(?:visible|hidden|appears?|disappears?|opens?|closes?|changes?|becomes?|shows?|displays?|present|absent|enabled|disabled|checked|unchecked|text|value|works?|behav(?:e|es|ed))\b`)
)

// interactionActionNounSuffix keeps source-feature prose ("click handler",
// "type check", "select event") from reading as an instruction to operate the
// page. The action still needs an imperative object and an assertion below.
var interactionActionNounSuffix = map[string]bool{
	"handler": true, "handlers": true, "listener": true, "listeners": true,
	"event": true, "events": true, "function": true, "functions": true,
	"method": true, "methods": true, "bug": true, "bugs": true,
	"behavior": true, "behaviour": true, "code": true, "implementation": true,
	"logic": true, "path": true, "error": true, "errors": true, "check": true,
	"checks": true, "test": true, "tests": true,
}

func interactionVerificationRequested(text string) bool {
	request := positiveRequestText(text)
	if request == "" {
		return false
	}
	acted := false
	for _, match := range interactionActionPattern.FindAllStringSubmatch(request, -1) {
		if len(match) < 2 {
			continue
		}
		if !interactionActionNounSuffix[strings.ToLower(match[1])] {
			acted = true
			break
		}
	}
	if !acted {
		return false
	}
	return interactionAssertionPattern.MatchString(request) || interactionOutcomePattern.MatchString(request)
}

// expectedOutcomePattern is one stated-result shape and the observation class
// that can establish it. The pattern names a result, never a file.
type expectedOutcomePattern struct {
	observation contract.Observation
	pattern     *regexp.Regexp
}

// expectedOutcomePatterns name a result, never a file. The clause must carry a
// value, a comparison, or a failure that stops happening: "so it equals unit
// price times quantity" and "so it no longer crashes" are oracles, while a
// subjective "so it is cleaner" is not. The subject is a short noun phrase so
// ordinary prose does not qualify.
var expectedOutcomePatterns = []expectedOutcomePattern{
	// A stated value or comparison needs code to have run; a build cannot
	// establish the reported number.
	{contract.ObserveTest, regexp.MustCompile(`(?i)\bso\s+(?:that\s+)?(?:it|they|the\s+[a-z0-9_ -]{1,40})\s+(?:equals?|shows?|displays?|renders?|returns?)\b[^.]{0,80}?(?:\d|times|equal|same|more\s+than|less\s+than|instead\s+of)`)},
	{contract.ObserveTest, regexp.MustCompile(`(?i)\b(?:should|must)\s+(?:be|equal|show|display|render|return)\b[^.]{0,60}?(?:\d|times|equal|same|instead\s+of)`)},
	{contract.ObserveTest, regexp.MustCompile(`(?i)\b(?:no\s+longer|does\s+not|doesn't|must\s+not|should\s+not|shouldn't|will\s+not|won't|can't|cannot)\s+(?:crash(?:es)?|fail(?:s)?|error(?:s)?|hang(?:s)?|freeze(?:s)?|stall(?:s)?|panic(?:s)?|leak(?:s)?|break(?:s)?|throw(?:s)?)\b`)},
	// A direct report that the running surface hangs, freezes, crashes, or gets
	// stuck is a failure-free outcome request: a build cannot establish the
	// reported condition is gone, so the change needs an executed observation.
	{contract.ObserveTest, regexp.MustCompile(`(?i)\b(?:game|app|application|page|screen|program|server|site|ui|window|browser|it)\b[^.]{0,48}\b(?:hang(?:s|ing)?|hung|freez(?:e|es|ing)|froze|frozen|crash(?:es|ing|ed)?|stall(?:s|ing|ed)?|gets?\s+stuck|is\s+stuck|becomes?\s+unresponsive|unresponsive)\b`)},
	{contract.ObserveTest, regexp.MustCompile(`(?i)\bexpected\s+(?:behaviou?r|result|output|value|outcome)\b`)},
	// A continuous outcome is observable without naming a file: "display
	// continuously in a closed loop", "always fills the row". The seam is a
	// property of a measured cycle, so only a loop observation establishes it.
	{contract.ObserveLoop, regexp.MustCompile(`(?i)\b(?:continuously|endlessly|non-?stop|seamless(?:ly)?|` +
		`closed[\s-]+loop|infinite[\s-]+loop|repeat(?:s|ing)?\s+(?:forever|endlessly)|loop(?:s|ing)?\s+(?:forever|endlessly)|` +
		`never\s+(?:stops|breaks|jumps|resets))\b`)},
	// A requested loop is a continuity outcome even without the word
	// "continuous". The action-verb window and the desire frame keep an
	// incidental mention ("I need to debug the render loop") from becoming a
	// motion obligation.
	{contract.ObserveLoop, regexp.MustCompile(`(?i)\b(?:make|add|create|implement|apply|keep|` +
		`display|show|render)\b[^.]{0,50}\b(?:loop|loops|looping|marquee)\b`)},
	{contract.ObserveLoop, regexp.MustCompile(`(?i)\b(?:want|need|like)\s+(?:it|them|this|that|the\s+[a-z0-9_-]+)\s+to\s+[^.]{0,40}\b(?:loop|loops|looping|marquee)\b`)},
	// A requested animation or effect is a movement property even when the
	// request does not use the word "continuously". The action-verb window and
	// the desire frame keep "remove the animation" and "debug the animation"
	// from becoming motion obligations.
	{contract.ObserveMotion, regexp.MustCompile(`(?i)\b(?:make|add|create|implement|apply|keep|fix|` +
		`display|show|render)\b[^.]{0,50}\b(?:animation|animated|animates?|animating|marquee|motion(?:\s+effects?)?|` +
		`movement|scroll(?:ing)?\s+(?:effect|animation)|slides?|sliding)\b`)},
	{contract.ObserveMotion, regexp.MustCompile(`(?i)\b(?:want|need|like)\s+(?:it|them|this|that|the\s+[a-z0-9_-]+)\s+to\s+[^.]{0,40}\b(?:animation|animated|animate|animating|marquee|scroll|slide|sliding)\b`)},
	// Responsiveness is a rendered-layout property: the same page must adapt
	// across viewport widths. Geometry measured in a live browser establishes
	// it, and it is not a timing measurement.
	{contract.ObserveBehavioral, regexp.MustCompile(`(?i)\b(?:responsive|mobile[- ]friendly|` +
		`adapts?\s+to\s+(?:the\s+)?(?:screen|viewport|mobile|desktop))\b`)},
	// A temporal defect is only observable across time. A single rendered
	// snapshot cannot establish that flicker or a stutter stopped.
	{contract.ObserveMotion, regexp.MustCompile(`(?i)\b(?:no|without|instead\s+of|never|always|does\s+not|doesn't|must\s+not|should\s+not)\b[^.]{0,80}\b(?:flicker|` +
		`stutter|tearing|ghost(?:ing)?|jump)\b`)},
	// Timing and resource use are a different property from motion. No current
	// capability measures them, so a motion or geometry sample must not make
	// this class satisfiable.
	{contract.ObservePerformance, regexp.MustCompile(`(?i)\b(?:no|without|instead\s+of|never|always|does\s+not|doesn't|must\s+not|should\s+not)\b[^.]{0,80}\b(?:lag(?:gy)?|` +
		`jank(?:y)?|jankiness|fps|frame\s+rate|latency|smooth(?:ly)?|performance|fast(?:er)?|slow(?:er)?)\b`)},
	// Smoothness is a timing property only when it describes the result of a
	// moving or running process ("scrolls smoothly"). "Smooth motion effects"
	// is an adjective on the requested motion, not a demand for a frame-time
	// measurement this runtime cannot take.
	{contract.ObservePerformance, regexp.MustCompile(`(?i)\b(?:scroll(?:s|ed|ing)?|run(?:s|ning)?|` +
		`mov(?:e|es|ed|ing)|animat(?:e|es|ed|ing)|load(?:s|ed|ing)?)\b[^.]{0,20}\bsmooth(?:ly)?\b|` +
		`\b(?:fps|frame\s+rate|latency|jank(?:y|iness)?|lag[- ]free|fast(?:er)?|slow(?:er)?|performance)\b`)},
	// A spatial defect is a rendered-layout property: the row must fill, the
	// cards must not overlap, and the seam must not show. Geometry measured in
	// a live browser is the observation that establishes it.
	{contract.ObserveBehavioral, regexp.MustCompile(`(?i)\b(?:no|without|instead\s+of|never|always|does\s+not|doesn't|must\s+not|should\s+not)\b[^.]{0,80}\b(?:gap|overlap|` +
		`blank|clip(?:ped)?|cut\s+off|overflow|misalign(?:ed|ment)?|dead\s+space|whitespace|double\s+scroll)\b`)},
	// A gap in a moving row is a coverage property, not only a cycle property.
	// The animation can advance by exactly one unit and still expose an empty
	// region at some phase, so this class requires sampled coverage. The
	// window needs continuity context: a static "no gap between cards"
	// remains a rendered-layout observation, not a motion sample.
	{contract.ObserveCoverage, regexp.MustCompile(`(?i)\b(?:gap|seam|dead\s+space|blank\s+space|empty\s+space)\b[^.]{0,120}\b(?:loop|scroll|marquee|carousel|animation|continuous(?:ly)?|moving)\b`)},
	{contract.ObserveCoverage, regexp.MustCompile(`(?i)\b(?:loop|scroll|marquee|carousel|animation|continuous(?:ly)?|moving)\b[^.]{0,120}\b(?:gap|seam|dead\s+space|blank\s+space|empty\s+space)\b`)},
	// How a control behaves is a state transition, not a layout property.
	// "Interact with important controls", "the menu opens", and "verify that
	// it behaves correctly" require an act→observe→assert sequence; a geometry
	// or appearance check can pass while the click does nothing.
	{contract.ObserveInteraction, regexp.MustCompile(`(?i)\b(?:interact(?:s|ed|ing)?\s+with|` +
		`click(?:s|ed|ing)?\s+(?:the|a|an|each|important|every)\b[^.]{0,40}\b(?:control|button|link|menu|tab|toggle)|` +
		`(?:menu|nav|navbar|panel|toggle|tab)\b[^.]{0,40}\b(?:opens|closes|expands|collapses|switches)|` +
		`(?:ui|interface|redesign|layout|page|site|menu|button|control)\b[^.]{0,40}\bbehav(?:e|es|ed|ing)\s+(?:correctly|as\s+expected)|` +
		`state\s+transition)\b`)},
}

// requirementObservation returns the observation class a requirement already
// implies. A named test check implies TEST; a build or vet check is static and
// implies no behavioural modality.
func requirementObservation(requirement VerificationRequirement) contract.Observation {
	if requirement.Observation != "" {
		return requirement.Observation
	}
	if requirement.EffectiveCheck() == CheckTest {
		return contract.ObserveTest
	}
	return ""
}

// verificationTierRequestPatterns recognize explicit evidence-tier
// requirements in the request. They are deliberately narrow: a request that
// merely mentions a timeout as code ("add a timeout") is a feature, not a
// requirement to poll; only language that asks for bounded observation or a
// negative property becomes a tier requirement.
var (
	temporalVerificationPattern   = regexp.MustCompile(`(?i)\b(?:wait\s+(?:for|until)\b|eventually\b|poll(?:s|ed|ing)?\b|within\s+\d+\s*(?:ms|milliseconds?|s|sec|secs|seconds?)\b|settles?\b|stable\s+for\b|after\s+a\s+(?:short\s+)?delay\b|state\s+transition\b)`)
	adversarialSecretsPattern     = regexp.MustCompile(`(?i)\b(?:no\s+secrets?\b|(?:must\s+not|should\s+not|never|without|do\s+not|don't)\s+(?:leak|expose|reveal)\b[^.]{0,40}\b(?:secret|credential|token|key|password|api)|\b(?:secret|credential|token|key|password)s?\s+(?:must\s+not|should\s+not|never)\s+(?:leak|be\s+exposed)\b)`)
	adversarialScopePattern       = regexp.MustCompile(`(?i)\b(?:no\s+scope\s+creep\b|no\s+unrelated\s+(?:changes?|edits?|files?)\b|(?:do\s+not|don't|must\s+not|without)\s+(?:change|touch|modify|edit)\b[^.]{0,30}\b(?:other|unrelated)\b|\bonly\s+(?:change|edit|modify|touch)\b)`)
	adversarialTransactionPattern = regexp.MustCompile(`(?i)\b(?:no\s+mutations?\s+outside\b[^.]{0,30}\btransaction\b|outside\s+(?:the\s+|a\s+)?transaction\b|\b(?:mutations?|changes?)\s+(?:only\s+)?(?:inside|within)\s+(?:a\s+|the\s+)?(?:agent-?tx\s+)?transaction\b|\b(?:inside|within)\s+(?:a\s+|the\s+)?transaction\s+only\b)`)
)

// verificationTierRequirements decomposes explicit tier language into
// requirements. The added requirement is deliberately generic on scope and
// check: the tier is the property the request named, and the matching rules
// require evidence that actually belongs to that tier.
func verificationTierRequirements(text string, kind contract.ObjectiveKind, existing []VerificationRequirement) []VerificationRequirement {
	if kind == ObjectiveInformational {
		return nil
	}
	var out []VerificationRequirement
	add := func(tier contract.VerificationTier, adversarial contract.AdversarialKind) {
		wantAdversarial := adversarial
		if wantAdversarial == "" {
			wantAdversarial = contract.AdversarialAny
		}
		for _, req := range existing {
			if req.EffectiveTier() == tier && req.EffectiveAdversarial() == wantAdversarial {
				return
			}
		}
		for _, req := range out {
			if req.EffectiveTier() == tier && req.EffectiveAdversarial() == wantAdversarial {
				return
			}
		}
		out = append(out, VerificationRequirement{
			Kind:        VerifyAny,
			Tier:        tier,
			Adversarial: adversarial,
		})
	}
	if temporalVerificationPattern.MatchString(text) {
		add(contract.TierTemporal, "")
	}
	if adversarialSecretsPattern.MatchString(text) {
		add(contract.TierAdversarial, contract.AdversarialSecrets)
	}
	if adversarialScopePattern.MatchString(text) {
		add(contract.TierAdversarial, contract.AdversarialScope)
	}
	if adversarialTransactionPattern.MatchString(text) {
		add(contract.TierAdversarial, contract.AdversarialTransaction)
	}
	return out
}

// addOutcomeObservations attaches each stated outcome modality to the contract
// without weakening an explicit check.
//
// A named check constrains what must run; the outcome constrains what must be
// seen. "Fix the loop, then run go test ./..." needs both, so a class the
// named check does not imply becomes its own requirement rather than being
// silently satisfied by the check. Observations are processed strongest first
// so the unscoped requirement carries the most demanding property.
func addOutcomeObservations(intent IntentContract, required []contract.Observation) IntentContract {
	for _, observation := range required {
		best := contract.Observation("")
		for _, requirement := range intent.Verification {
			if observed := requirementObservation(requirement); observed.Covers(observation) {
				best = observed
				break
			}
		}
		if best.Covers(observation) {
			continue
		}
		attached := false
		for i := range intent.Verification {
			requirement := &intent.Verification[i]
			if requirement.Observation == "" && requirement.Scope == "" &&
				requirement.EffectiveCheck() == CheckAny {
				requirement.Observation = observation
				attached = true
				break
			}
		}
		if !attached {
			intent.Verification = append(intent.Verification, VerificationRequirement{
				Kind:        VerifyAny,
				Observation: observation,
			})
		}
	}
	return intent
}

// behavioralMutationObjective reports that the request's success condition is
// a check rather than a named repository coordinate.
//
// The vocabulary is the request's own way of naming a check as the outcome:
// "make the tests pass", "fix the failing test", "implement the fix for this
// failing test". A mutation whose success condition is a failing test can be
// verified without guessing a file, so it must not be reported as ambiguous.
func behavioralMutationObjective(text string) bool {
	if behavioralDefectReport(text) {
		return true
	}
	normalized := " " + normalizeRequest(text) + " "
	for _, phrase := range []string{
		"fix the failing tests", "fix the failing test", "fix failing tests",
		"fix the tests", "fix the test", "fix tests", "fix the build",
		"fix this failing test", "fix this failing tests", "fix that failing test",
		"fix the failing suite", "fix the failing build",
		"implement the fix for this failing test", "implement the fix for the failing test",
		"implement the fix for this failing tests", "implement the fix for the failing tests",
		"implement the fix for the failing build", "implement the fix for this failing build",
		"implement the fix for this broken test", "resolve the failing test",
		"resolve the failing tests",
		"make the tests pass", "make tests pass", "make the test pass",
		"get the tests passing", "get tests passing", "get the test passing",
		"so the tests pass", "so tests pass", "so the test passes",
		"make the build pass", "make it compile", "make the project compile",
		"ensure the tests pass", "ensure tests pass", "ensure the test passes",
		"keep the tests passing",
		"verify the tests pass", "verify tests pass", "verify the test passes",
		"confirm the tests pass", "confirm tests pass", "confirm the test passes",
		"the tests fail", "the tests are failing", "tests fail", "tests are failing",
		"the test fails", "the test is failing", "test fails", "test is failing",
	} {
		if strings.Contains(normalized, phrase) {
			return true
		}
	}
	// Creating a concrete runnable artifact can be judged by observed changes
	// followed by a repository-level check even when the user did not name a
	// filename (for example, a portfolio website in an empty workspace).
	return behavioralCreationObjective.MatchString(strings.TrimSpace(normalized))
}

var behavioralCreationObjective = regexp.MustCompile(
	`\b(?:create|build|scaffold|generate|implement|write)\b.{0,64}\b(?:website|web site|web app|web application|landing page|portfolio site)\b`)

func createsVerifiableArtifact(text string) bool {
	return behavioralCreationObjective.MatchString(normalizeRequest(text))
}

// pathToken matches one candidate path-like token. It stops at punctuation so
// a sentence comma is not part of the path. The optional leading dot keeps a
// dotfile (".gitignore", ".env") one token instead of matching only its stem.
var pathToken = regexp.MustCompile(`\.?[A-Za-z0-9_][A-Za-z0-9_./-]*`)

// urlToken matches a URL as one unit. Its port and trailing slash are URL
// syntax, not a repository path: "http://127.0.0.1:8765/" must not yield a
// directory target "8765".
var urlToken = regexp.MustCompile(`(?i)\b(?:https?|ftp)://[^\s"'<>()]+`)

// extensionToken matches a filename extension with at least one letter.
var extensionToken = regexp.MustCompile(`\.([A-Za-z][A-Za-z0-9]{0,7})$`)

// knownFileExtensions are the extensions the extractor treats as a file path.
// A qualified symbol also contains dots, so accepting every dotted token would
// turn "tools.GrepTool.Execute" into a path.
var knownFileExtensions = map[string]bool{
	"go": true, "mod": true, "sum": true, "md": true, "txt": true,
	"json": true, "yaml": true, "yml": true, "toml": true, "xml": true,
	"rs": true, "py": true, "ts": true, "tsx": true, "js": true, "jsx": true,
	"css": true, "html": true, "sh": true, "sql": true, "proto": true,
	"cfg": true, "ini": true, "env": true, "lock": true, "csv": true,
	"log": true, "diff": true, "patch": true, "make": true, "mk": true,
}

// knownFileNames are extensionless files a request can name directly.
var knownFileNames = map[string]bool{
	"makefile": true, "dockerfile": true, "license": true, "readme": true,
	"changelog": true,
}

// knownDotfileNames maps the bare name people type to the repository dotfile it
// means. Without this, "update gitignore" parsed as a concept rather than a
// concrete target: the mutation became ambiguous, completion could not attribute
// the change, and a targetless run demanded an implementation observation the
// file cannot supply.
var knownDotfileNames = map[string]string{
	"gitignore":     ".gitignore",
	"gitattributes": ".gitattributes",
	"dockerignore":  ".dockerignore",
}

// canonicalDotfileName maps a bare, well-known dotfile name to its real
// repository path. Only a bare name in its own token is mapped; a path segment
// such as "config/gitignore" keeps the meaning the request gave it.
func canonicalDotfileName(value string) string {
	if strings.Contains(value, "/") || strings.HasPrefix(value, ".") {
		return value
	}
	if canonical, ok := knownDotfileNames[strings.ToLower(value)]; ok {
		return canonical
	}
	return value
}

// looksLikeFile reports whether value ends in a recognised file extension or
// is one of the extensionless filenames the runtime recognises.
func looksLikeFile(value string) bool {
	base := value
	if index := strings.LastIndex(value, "/"); index >= 0 {
		base = value[index+1:]
	}
	if knownFileNames[strings.ToLower(base)] {
		return true
	}
	if len(base) > 1 && base[0] == '.' {
		// A dotfile is a filename, not a sentence fragment: ".gitignore",
		// ".env", ".prettierrc". A numeric remainder (".5") is prose.
		if c := base[1]; c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			return true
		}
	}
	match := extensionToken.FindStringSubmatch(base)
	if match == nil {
		return false
	}
	return knownFileExtensions[strings.ToLower(match[1])]
}

// semanticTargets are the non-filesystem objectives a request names.
//
// They are extracted before path targets because a technology name can look
// like a filename ("Next.js", "Node.js"). The semantic reading is the stronger
// one: a migration objective describes the result it wants, not a file to
// create.
type semanticTargets struct {
	technologies []string
	resources    []string
	repositories []string
}

// values returns the lower-case spellings that path extraction must not
// reinterpret as files.
func (s semanticTargets) values() map[string]bool {
	out := map[string]bool{}
	for _, value := range append(append(append([]string(nil), s.technologies...), s.resources...), s.repositories...) {
		if value != "" {
			out[strings.ToLower(value)] = true
		}
	}
	return out
}

// all returns the contract targets in a stable order.
func (s semanticTargets) all() []Target {
	var out []Target
	for _, value := range s.technologies {
		out = append(out, Target{Kind: TargetTechnology, Value: value})
	}
	for _, value := range s.resources {
		out = append(out, Target{Kind: TargetResource, Value: value})
	}
	for _, value := range s.repositories {
		out = append(out, Target{Kind: TargetRepository, Value: value})
	}
	return out
}

// technologyNames are technology-shaped words that are unambiguous even
// without a migration verb. A bare language name ("go", "rust") is
// deliberately absent: it is ordinary English in "go test" and only becomes a
// technology target when a migration verb names it as the destination.
var technologyNames = map[string]bool{
	"next.js": true, "nextjs": true, "node.js": true, "nodejs": true,
	"vue.js": true, "vuejs": true, "nuxt.js": true, "react.js": true,
	"express.js": true, "solid.js": true, "sveltekit": true,
	"d3.js": true, "three.js": true, "chart.js": true, "ember.js": true,
	"backbone.js": true, "socket.io": true, "tailwindcss": true,
	"nestjs": true, "astro.build": true,
	// Unambiguous language and protocol names. Unlike "go" or "rust", these
	// are not ordinary English verbs or nouns, so the stack a request
	// describes ("TypeScript client + Node/WebSocket server") is a semantic
	// target rather than an identifier to locate. Treating them as symbols
	// demanded a declaration lookup that cannot exist and blocked a review.
	"typescript": true, "javascript": true, "websocket": true,
}

// contextOnlyName reports whether a proper noun is context that describe the environment, stack, or
// document surface of a request rather than a repository coordinate. The set
// is data; it is not a model or provider special case.
func contextOnlyName(lower string) bool {
	return symbolStopWords[lower] || technologyNames[lower] ||
		migrationTechnologyNames[lower] || resourceNames[lower]
}

// migrationTechnologyNames are bare names that are technologies only in a
// migration destination. The set is data; it is not a model or provider
// special case.
var migrationTechnologyNames = map[string]bool{
	"react": true, "angular": true, "vue": true, "svelte": true,
	"solid": true, "typescript": true, "javascript": true, "python": true,
	"rust": true, "golang": true, "go": true, "java": true, "kotlin": true,
	"swift": true, "php": true, "ruby": true, "rails": true, "django": true,
	"flask": true, "fastapi": true, "spring": true, "dotnet": true,
	".net": true, "c#": true, "c++": true, "tailwind": true,
	"bootstrap": true, "vite": true, "webpack": true, "deno": true,
	"bun": true, "pnpm": true, "npm": true, "yarn": true,
}

// resourceNames are non-code objectives that must not become paths either.
var resourceNames = map[string]bool{
	"documentation": true, "docs": true, "readme": true, "markdown": true,
	"configuration": true, "config": true, "tests": true, "test suite": true,
	"json": true, "yaml": true, "toml": true, "csv": true, "xml": true,
	"unit tests": true, "integration tests": true,
}

// migrationDestination captures the object of a migration or conversion verb.
// The gap is bounded and excludes sentence punctuation so the capture cannot
// reach across clauses.
var migrationDestination = regexp.MustCompile(
	`(?i)\b(?:convert|migrate|port|rewrite|transition|upgrade|move|switch)\b[^.;\n]{0,80}?\b(?:to|into|onto)\s+(?:the\s+)?([A-Za-z][A-Za-z0-9.+#_-]*)`)

// repositoryReference matches an explicit reference to the workspace itself.
var repositoryReference = regexp.MustCompile(
	`(?i)\b(?:this|the|our|my|current)\s+(?:project|repository|repo|codebase|workspace|app|application)\b`)

// repositoryOperation matches a project-level operation whose facts several
// files carry. A version bump is the canonical example: the version is a
// project fact, not a coordinate, so naming one file that happens to carry it
// ("update the version and changelog.json") does not bound the change to that
// file. The same reading already applies to a technology migration.
var repositoryOperation = regexp.MustCompile(
	`(?i)\b(?:bump|update|set|change|cut|publish|release|increment)\b[^.\n]{0,48}\b(?:version|release)\b|` +
		`\b(?:version|release)\b[^.\n]{0,48}\b(?:bump|update|set|change|cut|publish|increment)\b`)

// migrationDestinationStopWords are grammar words that can follow "to" without
// naming a technology.
var migrationDestinationStopWords = map[string]bool{
	"the": true, "a": true, "an": true, "it": true, "this": true,
	"that": true, "these": true, "those": true, "be": true, "use": true,
	"using": true, "match": true, "work": true, "build": true,
	"run": true, "pass": true,
}

// extractSemanticTargets reads the semantic objective a request names.
//
// It is deliberately finite: a technology is recognised from an unambiguous
// technology-shaped spelling or from a migration destination. It never invents
// a target from an ordinary noun, and it never produces a filesystem path.
func extractSemanticTargets(text string) semanticTargets {
	var out semanticTargets
	addTechnology := func(value string) {
		if value != "" {
			out.technologies = appendUnique(out.technologies, value)
		}
	}
	addResource := func(value string) {
		if value != "" {
			out.resources = appendUnique(out.resources, value)
		}
	}
	for _, match := range pathToken.FindAllStringIndex(text, -1) {
		value := strings.TrimRight(text[match[0]:match[1]], ".,;:!?()")
		if technologyNames[strings.ToLower(value)] {
			addTechnology(value)
		}
	}
	for _, match := range migrationDestination.FindAllStringSubmatch(text, -1) {
		value := strings.Trim(match[1], ".,;:!?`'\"()")
		lower := strings.ToLower(value)
		switch {
		case technologyNames[lower], migrationTechnologyNames[lower]:
			addTechnology(value)
		case resourceNames[lower]:
			addResource(value)
		case migrationDestinationStopWords[lower]:
		case strings.Contains(value, "/") || strings.Contains(value, "..") || looksLikeFile(value):
			// A converted file keeps its filesystem semantics: "convert this
			// to main.js" is a path target, not a technology.
		case hasUpper(value) && !strings.ContainsAny(value, " \t"):
			// A proper-noun destination with no path shape is the technology
			// the request wants ("convert this to SvelteKit").
			addTechnology(value)
		}
	}
	if len(out.technologies) > 0 || len(out.resources) > 0 {
		if repositoryReference.MatchString(text) {
			out.repositories = append(out.repositories, "current workspace")
		}
	}
	return out
}

// mutationScopeFor derives the explicit persistent mutation scope.
//
// A semantic objective (a technology or the repository itself) defaults to the
// whole workspace: "convert this project to Next.js" describes the result, not
// a file. Only a named filesystem coordinate narrows the scope.
func mutationScopeFor(intent IntentContract) contract.MutationScope {
	if intent.Kind != ObjectiveMutation {
		return contract.MutationScope{}
	}
	// A repository objective ("convert this project to Next.js") is scoped to
	// the workspace even when the request also names a file it expects to
	// change. The named file is part of the migration, not the whole scope.
	for _, target := range intent.Targets {
		if target.Kind == TargetRepository {
			return contract.MutationScope{Kind: MutationScopeWorkspace}
		}
	}
	// A project-level operation is not bounded by the file it happens to name.
	// Keeping a version bump inside "changelog.json" would forbid the version
	// markers and release notes the same objective necessarily updates, and
	// the model would have to re-litigate the scope on every turn.
	if repositoryOperation.MatchString(intent.Objective) {
		return contract.MutationScope{Kind: MutationScopeWorkspace}
	}
	var files, dirs []string
	for _, target := range intent.Targets {
		if target.Kind != TargetPath {
			continue
		}
		if target.Directory {
			dirs = appendUnique(dirs, target.Value)
		} else {
			files = appendUnique(files, target.Value)
		}
	}
	if len(files) > 0 || len(dirs) > 0 {
		return contract.MutationScope{Kind: MutationScopePaths, Files: files, Directories: dirs}
	}
	return contract.MutationScope{Kind: MutationScopeWorkspace}
}

// maskQuotedMentions blanks the bytes of @"…" references while preserving
// length, so position-based checks keep working. The token rule mirrors the
// composer: a reference begins at the start of the text or after whitespace.
func maskQuotedMentions(text string) string {
	if !strings.Contains(text, `@"`) {
		return text
	}
	masked := []byte(text)
	for i := 0; i < len(text); i++ {
		if text[i] != '@' || (i > 0 && !isSpaceByte(text[i-1])) {
			continue
		}
		if i+1 >= len(text) || text[i+1] != '"' {
			continue
		}
		end := strings.IndexByte(text[i+2:], '"')
		if end < 0 || end == 0 {
			continue
		}
		end += i + 2
		for j := i; j <= end; j++ {
			masked[j] = ' '
		}
		i = end
	}
	return string(masked)
}

// extractPathTargets returns explicit file paths in the request.
//
// A slash alone is not proof of a coordinate. "order/checkout flow" names a
// concept; "order/checkout.go", "the order/checkout directory", and
// "fix it in order/checkout" name filesystem objects. The distinction is
// load-bearing: a literal target demands target_state/target_content, while a
// concept is answered from the implementing files.
func extractPathTargets(text string, commandSpans [][2]int, semantic map[string]bool) []pathTarget {
	var out []pathTarget
	urlMatches := urlToken.FindAllStringIndex(text, -1)
	urls := make([][2]int, len(urlMatches))
	for i, span := range urlMatches {
		urls[i] = [2]int{span[0], span[1]}
	}
	for _, match := range pathToken.FindAllStringIndex(text, -1) {
		if insideAnySpan(match[0], commandSpans) || insideAnySpan(match[0], urls) {
			continue
		}
		value := strings.TrimRight(text[match[0]:match[1]], ".-")
		if value == "" || strings.Contains(value, "..") {
			continue
		}
		value = canonicalDotfileName(value)
		if cssSelectorToken(text, match[0], match[1], value) {
			continue
		}
		if semantic[strings.ToLower(value)] {
			// "Next.js" and "Node.js" end in a source-file extension but name
			// a technology. The semantic reading wins; a path target demands
			// that exact file change and would reject the migration.
			continue
		}
		lower := strings.ToLower(value)
		if strings.HasPrefix(lower, "http") || strings.HasPrefix(lower, "www.") {
			continue
		}
		if !strings.Contains(value, "/") && !looksLikeFile(value) {
			continue
		}
		// A slash compound whose every segment is an all-caps acronym is a
		// concept pair, not a filesystem coordinate. "FUZZ/BUILD" and
		// "HTML/CSS/JS" name modes and technologies; treating them as target
		// paths made the completion contract demand files that cannot exist
		// and scoped a redesign away from the site's own source files.
		if allCapsCompound(value) {
			continue
		}
		if genericSlashConcept(value) {
			continue
		}
		if !literalPathTarget(text, match[0], match[1], value) {
			continue
		}
		directory := strings.HasSuffix(value, "/") || !looksLikeFile(value)
		value = strings.TrimPrefix(value, "./")
		value = strings.TrimSuffix(value, "/")
		if value == "" || value == "." || value == "..." {
			continue
		}
		out = appendPathTarget(out, pathTarget{value: value, directory: directory})
	}
	return out
}

// genericSlashConcept reports pairs like "bug/issue" or "feature/request"
// that name a kind of work, not a repository path. Treating them as target
// paths made an open-issue task search for a file that cannot exist and then
// report the task stalled on the fictional coordinate's absence.
func genericSlashConcept(value string) bool {
	parts := strings.Split(strings.ToLower(value), "/")
	if len(parts) < 2 {
		return false
	}
	for _, part := range parts {
		switch part {
		case "bug", "bugs", "issue", "issues", "bugfix", "bugfixes",
			"feature", "features", "request", "requests", "task", "tasks",
			"problem", "problems", "defect", "defects", "enhancement",
			"enhancements", "fix", "fixes", "todo", "fixme":
		default:
			return false
		}
	}
	return true
}

// cssSelectorToken reports a CSS selector, not a repository path. A class
// selector begins with a dot and no slash, and is either BEM-shaped
// (.hero__title--accent) or appears in animation/style context. Treating it as
// a dotfile made a rendered motion target a mandatory source path: the runtime
// waited for a file named ".brand__accent" that can never exist.
func cssSelectorToken(text string, start, end int, value string) bool {
	if !strings.HasPrefix(value, ".") || strings.Contains(value, "/") {
		return false
	}
	if strings.Contains(value, "__") || strings.Contains(value, "--") {
		return true
	}
	lo := start - 80
	if lo < 0 {
		lo = 0
	}
	hi := end + 80
	if hi > len(text) {
		hi = len(text)
	}
	context := strings.ToLower(text[lo:hi])
	for _, cue := range []string{
		"selector", "css", "animation", "animated", "motion", "keyframe",
		"transition", "hover", "class ", "class=", "element", "style",
		"palette", "color", "colour",
	} {
		if strings.Contains(context, cue) {
			return true
		}
	}
	return false
}

// pathTarget is one filesystem coordinate with its directory hint. The hint
// comes from the request's own spelling; capture also detects an existing
// directory, so a trailing slash is not the only evidence.
type pathTarget struct {
	value     string
	directory bool
}

func appendPathTarget(values []pathTarget, value pathTarget) []pathTarget {
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}

// pathObjectNouns name a filesystem object in a request.
var pathObjectNouns = map[string]bool{
	"file": true, "files": true, "directory": true, "directories": true,
	"folder": true, "folders": true, "path": true, "paths": true,
	"dir": true, "dirs": true,
}

// pathCueVerbs are verbs that directly introduce a filesystem coordinate.
var pathCueVerbs = map[string]bool{
	"read": true, "open": true, "inspect": true, "browse": true, "list": true,
	"view": true, "cat": true, "show": true, "examine": true, "edit": true,
	"write": true, "create": true, "delete": true, "remove": true,
	"update": true, "modify": true, "change": true, "fix": true,
	"patch": true, "refactor": true, "add": true, "move": true,
	"rename": true, "copy": true, "run": true, "execute": true, "test": true,
	"build": true, "format": true, "check": true, "review": true,
	"explain": true, "describe": true, "understand": true,
}

// pathCuePrepositions locate a change or observation at a coordinate.
var pathCuePrepositions = map[string]bool{
	"in": true, "inside": true, "into": true, "within": true, "under": true,
	"at": true, "from": true, "to": true, "on": true, "of": true, "for": true,
}

// pathDeterminers may sit between a cue and the coordinate ("read the
// order/checkout"). The cue check looks through only one determiner.
var pathDeterminers = map[string]bool{
	"the": true, "a": true, "an": true, "this": true, "that": true,
	"these": true, "those": true, "our": true, "its": true, "your": true,
}

// allCapsCompound reports a slash-separated token whose every segment is an
// all-caps acronym of at least two letters ("FUZZ/BUILD", "HTML/CSS/JS").
//
// The path extractor cannot know the workspace, so it needs a shape test: a
// real repository coordinate almost always carries a lowercase segment or a
// file extension. A pure acronym compound names modes, protocols, or
// technologies in prose, and a path target built from it can never be
// satisfied.
func allCapsCompound(value string) bool {
	if !strings.Contains(value, "/") || looksLikeFile(value) {
		return false
	}
	for _, segment := range strings.Split(value, "/") {
		segment = strings.TrimSpace(segment)
		if len(segment) < 2 {
			return false
		}
		for _, r := range segment {
			if r < 'A' || r > 'Z' {
				return false
			}
		}
	}
	return true
}

// literalPathTarget reports whether a slash token is a filesystem coordinate
// rather than a conceptual compound.
func literalPathTarget(text string, start, end int, value string) bool {
	if looksLikeFile(value) || strings.HasSuffix(value, "/") {
		return true
	}
	if backtickedAt(text, start, end) {
		return true
	}
	next := nextSentenceWord(text, end)
	if pathObjectNouns[next] {
		return true
	}
	// A concept noun is stronger than a preceding path verb: "fix the
	// order/checkout flow" names the flow, while "fix order/checkout" names a
	// location.
	if repositoryConceptNouns[next] {
		return false
	}
	cue := previousCueWord(text, start)
	return pathCueVerbs[cue] || pathCuePrepositions[cue] || pathObjectNouns[cue]
}

// backtickedAt reports whether the token at [start,end) is backticked.
func backtickedAt(text string, start, end int) bool {
	return start > 0 && end < len(text) && text[start-1] == '`' && text[end] == '`'
}

// nextSentenceWord returns the word immediately after end, or "" when
// punctuation intervenes. Only a direct modifier position is evidence.
func nextSentenceWord(text string, end int) string {
	i := end
	for i < len(text) && isSpaceByte(text[i]) {
		i++
	}
	if i >= len(text) {
		return ""
	}
	start := i
	for i < len(text) && isWordByte(text[i]) {
		i++
	}
	if i == start {
		return ""
	}
	return strings.ToLower(text[start:i])
}

// previousCueWord returns the word immediately before start. When that word is
// a determiner, it looks one word further so "read the order/checkout" keeps
// its cue.
func previousCueWord(text string, start int) string {
	i := start
	for i > 0 && isSpaceByte(text[i-1]) {
		i--
	}
	end := i
	for i > 0 && isWordByte(text[i-1]) {
		i--
	}
	word := strings.ToLower(strings.TrimSpace(text[i:end]))
	if !pathDeterminers[word] {
		return word
	}
	i = i - 1
	for i > 0 && isSpaceByte(text[i]) {
		i--
	}
	end = i
	for i > 0 && isWordByte(text[i-1]) {
		i--
	}
	return strings.ToLower(strings.TrimSpace(text[i:end]))
}

func isSpaceByte(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}

func isWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') ||
		(b >= '0' && b <= '9') || b == '_' || b == '-'
}

// repositoryConceptNouns name behaviors or components whose answer lives in
// the implementation. They turn a slash compound into a topic, not a path.
var repositoryConceptNouns = map[string]bool{
	"flow": true, "flows": true, "pipeline": true, "pipelines": true,
	"handler": true, "handlers": true, "service": true, "services": true,
	"module": true, "modules": true, "subsystem": true, "subsystems": true,
	"endpoint": true, "endpoints": true, "controller": true, "controllers": true,
	"worker": true, "workers": true, "middleware": true, "router": true,
	"routers": true, "parser": true, "parsers": true, "validator": true,
	"validators": true, "lifecycle": true, "logic": true, "behavior": true,
	"behaviour": true, "event": true, "events": true, "job": true,
	"jobs": true, "process": true, "processes": true, "workflow": true,
	"workflows": true, "mechanism": true,
}

// extractConceptTopics returns named repository concepts in the request.
//
// It is deliberately conservative. A bare slash compound is not enough: the
// phrase must use a definite/demonstrative reference, an understanding/request
// head, or a following concept noun. General-knowledge framing ("a checkout
// flow", "how do checkout flows work") is not a repository topic.
func extractConceptTopics(text string) []string {
	tokens := conceptTokens(stripPossessives(text))
	var out []string
	add := func(value string) {
		value = cleanEntity(value)
		if value != "" {
			out = appendUnique(out, value)
		}
	}
	for i := 1; i < len(tokens); i++ {
		noun := strings.ToLower(tokens[i])
		if !repositoryConceptNouns[noun] {
			continue
		}
		modifier := strings.ToLower(tokens[i-1])
		before := ""
		if i >= 2 {
			before = strings.ToLower(tokens[i-2])
		}
		if conceptTopicPhrase(modifier, before) {
			add(strings.Join(tokens[i-1:i+1], " "))
		}
	}
	// A slash compound can stand on its own as a definite noun ("explain the
	// order/checkout"). Skip it when a concept noun already consumed it.
	for i, token := range tokens {
		if !conceptSlashStandalone(token) {
			continue
		}
		if i+1 < len(tokens) && repositoryConceptNouns[strings.ToLower(tokens[i+1])] {
			continue
		}
		before := ""
		if i > 0 {
			before = strings.ToLower(tokens[i-1])
		}
		if conceptReferenceWords[before] || conceptRequestHeads[before] {
			add(token)
		}
	}
	return out
}

// conceptTopicPhrase reports whether modifier+noun is a named repository
// concept rather than a generic noun phrase.
func conceptTopicPhrase(modifier, before string) bool {
	if modifier == "" || conceptModifierStopWords[modifier] ||
		conceptStructuralWords[modifier] || conceptRepositoryNouns[modifier] {
		return false
	}
	if strings.Contains(modifier, "/") {
		return conceptSlashModifier(modifier) && !conceptIndefiniteOrAux[before]
	}
	if len(modifier) < 3 {
		return false
	}
	if conceptReferenceWords[before] || conceptRequestHeads[before] ||
		conceptRepositoryNouns[before] || conceptGenericQualifiers[before] ||
		before == "" {
		return true
	}
	return false
}

// conceptGenericQualifiers describe the concept without making it generic.
// "the main checkout flow" still names this repository's flow.
var conceptGenericQualifiers = map[string]bool{
	"main": true, "primary": true, "core": true, "central": true,
	"general": true, "overall": true, "full": true, "complete": true,
	"whole": true, "basic": true, "simple": true, "typical": true,
	"normal": true, "new": true, "current": true, "existing": true,
	"legacy": true, "old": true,
}

// conceptTokens keeps the user's case and slash compounds intact, so an
// acronym such as TCP/IP stays distinguishable from a repository concept.
func conceptTokens(text string) []string {
	return strings.FieldsFunc(text, func(r rune) bool { return !isConceptByte(r) })
}

func isConceptByte(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
		(r >= '0' && r <= '9') || r == '_' || r == '/'
}

// stripPossessives removes an English possessive so "this project's checkout
// flow" exposes "project checkout flow" to the modifier window.
func stripPossessives(text string) string {
	text = strings.ReplaceAll(text, "'s", "")
	return strings.ReplaceAll(text, "’s", "")
}

// conceptReferenceWords point at a contextually identified object.
var conceptReferenceWords = map[string]bool{
	"the": true, "this": true, "that": true, "these": true, "those": true,
	"our": true, "its": true, "your": true, "their": true, "my": true,
}

// conceptRequestHeads introduce what the user wants to understand or inspect.
var conceptRequestHeads = map[string]bool{
	"how": true, "what": true, "why": true, "when": true, "where": true,
	"which": true, "who": true, "whether": true, "explain": true,
	"explains": true, "explaining": true, "understand": true,
	"understanding": true, "describe": true, "describes": true,
	"analyze": true, "analyse": true, "analyzes": true, "analyses": true,
	"inspect": true, "inspection": true, "investigate": true,
	"investigation": true, "review": true, "read": true, "show": true,
	"list": true, "tell": true, "summarize": true, "summarise": true,
	"summary": true, "outline": true, "walk": true, "check": true,
	"explore": true, "examine": true,
}

// conceptIndefiniteOrAux rejects generic or question framing before a slash
// compound: "a client/server flow" and "how do checkout flows work" are not
// this repository's named concept.
var conceptIndefiniteOrAux = func() map[string]bool {
	words := []string{
		"a", "an", "some", "any", "all", "every", "each", "no", "not",
		"do", "does", "did", "is", "are", "was", "were", "be", "been",
		"being", "can", "could", "will", "would", "should", "may", "might",
		"must", "has", "have", "had",
	}
	out := make(map[string]bool, len(words))
	for _, word := range words {
		out[word] = true
	}
	return out
}()

// conceptModifierStopWords are grammar, generic qualifiers, and verbs that do
// not name a repository concept.
var conceptModifierStopWords = map[string]bool{
	"the": true, "a": true, "an": true, "this": true, "that": true,
	"these": true, "those": true, "our": true, "its": true, "your": true,
	"their": true, "my": true, "main": true, "general": true, "overall": true,
	"full": true, "whole": true, "entire": true, "complete": true,
	"basic": true, "simple": true, "typical": true, "normal": true,
	"new": true, "current": true, "existing": true, "same": true,
	"different": true, "some": true, "any": true, "all": true, "every": true,
	"each": true, "no": true, "not": true, "and": true, "or": true,
	"but": true, "for": true, "with": true, "from": true, "into": true,
	"onto": true, "over": true, "under": true, "about": true, "of": true,
	"to": true, "in": true, "on": true, "at": true, "by": true, "then": true,
	"also": true, "only": true, "just": true, "very": true, "more": true,
	"most": true, "such": true, "than": true, "is": true, "are": true,
	"was": true, "were": true, "be": true, "been": true, "being": true,
	"do": true, "does": true, "did": true, "can": true, "could": true,
	"will": true, "would": true, "should": true, "may": true, "might": true,
	"must": true, "has": true, "have": true, "had": true,
}

// conceptStructuralWords describe the repository as a whole; they must not
// narrow a broad survey into one concept.
var conceptStructuralWords = map[string]bool{
	"architecture": true, "architectural": true, "structure": true,
	"structural": true, "design": true, "component": true, "components": true,
	"stack": true, "technology": true, "technologies": true, "layout": true,
	"organization": true, "organisation": true,
}

// conceptRepositoryNouns are the repository itself, not a modifier of one
// concept. "project flow" is too close to a whole-project question to become a
// narrow topic implicitly.
var conceptRepositoryNouns = map[string]bool{
	"project": true, "repository": true, "repo": true, "codebase": true,
	"workspace": true, "system": true, "application": true, "app": true,
	"program": true, "product": true, "tool": true, "code": true,
}

// nonConceptSlashTokens are common non-repository compounds.
var nonConceptSlashTokens = map[string]bool{
	"and/or": true, "w/o": true, "n/a": true, "km/h": true, "mi/h": true,
	"m/s": true, "ft/s": true, "kb/s": true, "mb/s": true, "gb/s": true,
}

// conceptSlashModifier reports whether a slash token can be a concept modifier.
func conceptSlashModifier(token string) bool {
	if !strings.Contains(token, "/") || token == "/" ||
		strings.Contains(token, "//") || strings.HasPrefix(token, "/") ||
		strings.HasSuffix(token, "/") {
		return false
	}
	lower := strings.ToLower(token)
	if nonConceptSlashTokens[lower] || strings.Contains(lower, "http") ||
		strings.Contains(lower, "www.") {
		return false
	}
	return true
}

// conceptSlashStandalone reports whether a slash token is a definite concept on
// its own. All-uppercase compounds (TCP/IP) and ratios are general knowledge
// unless a concept noun follows them.
func conceptSlashStandalone(token string) bool {
	if !conceptSlashModifier(token) {
		return false
	}
	letters, upper := 0, 0
	for _, r := range token {
		switch {
		case r >= 'a' && r <= 'z':
			letters++
		case r >= 'A' && r <= 'Z':
			letters++
			upper++
		}
	}
	return letters > 0 && upper != letters
}

// extractBackticked returns the contents of single-backtick spans.
func extractBackticked(text string) []string {
	var out []string
	for i := 0; i < len(text); i++ {
		if text[i] != '`' {
			continue
		}
		end := strings.IndexByte(text[i+1:], '`')
		if end < 0 {
			break
		}
		value := strings.TrimSpace(text[i+1 : i+1+end])
		if value != "" && !strings.ContainsAny(value, " \t\n") {
			out = append(out, value)
		}
		i += end + 1
	}
	return out
}

var (
	identifierPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	qualifiedPattern  = regexp.MustCompile(`\b[A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z_][A-Za-z0-9_]*)+\b`)
	qualifiedExact    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z_][A-Za-z0-9_]*)+$`)
	camelCandidate    = regexp.MustCompile(`\b[A-Z][A-Za-z0-9_]*\b`)
	markerCandidate   = regexp.MustCompile(`\$\$[A-Za-z0-9_]+\$\$`)
	contentListCue    = regexp.MustCompile(`(?i)\b(?:featuring|feat\.|such\s+as|showcas(?:e|ing)|highlights?|links?\s+to)\b`)
	packagePattern    = regexp.MustCompile(`\bpackage\s+([a-z][a-z0-9_]*)\b`)
	namedPackage      = regexp.MustCompile(`\b([a-z][a-z0-9_]*)\s+package\b`)
)

// packageStopWords are English words and generic nouns that can follow or
// precede "package" in a question without naming a Go package. A word absent
// from this list remains a candidate, so a real package such as "auth" is not
// lost to over-filtering.
var packageStopWords = map[string]bool{
	"a": true, "an": true, "the": true, "this": true, "that": true,
	"these": true, "those": true, "its": true, "your": true, "our": true,
	"declared": true, "defined": true, "named": true, "called": true,
	"name": true, "names": true, "manager": true, "json": true, "main": true,
	"structure": true, "layout": true, "dependency": true, "dependencies": true,
	"import": true, "imports": true, "path": true, "paths": true,
	"directory": true, "directories": true, "file": true, "files": true,
	"list": true, "version": true, "versions": true, "code": true,
	"source": true, "sources": true, "module": true, "modules": true,
	"function": true, "functions": true, "type": true, "types": true,
	"test": true, "tests": true, "build": true, "builds": true,
	"compile": true, "compiles": true, "documentation": true, "docs": true,
	"readme": true, "root": true, "project": true, "repository": true,
	"repo": true, "package": true, "packages": true,
	"one": true, "two": true, "three": true, "four": true, "five": true,
	"six": true, "seven": true, "eight": true, "nine": true, "ten": true,
	"valid": true, "invalid": true, "malformed": true, "broken": true,
	"existing": true, "same": true, "first": true, "short": true,
	"declaration": true, "declarations": true, "statement": true,
	"statements": true, "keyword": true, "header": true, "line": true,
	"syntax": true, "content": true, "contents": true, "comment": true,
	"comments": true,
}

// symbolStopWords are English words and product names that happen to look like
// identifiers. A hosting platform or product named in a request is a location
// or context, not a repository coordinate: demanding an index hit for "GitHub"
// would make the evidence requirement impossible to satisfy.
var symbolStopWords = map[string]bool{
	"a": true, "an": true, "the": true, "this": true, "that": true,
	"add": true, "apply": true, "build": true, "change": true, "check": true,
	"clean": true, "create": true, "delete": true, "describe": true,
	"edit": true, "ensure": true, "explain": true, "fix": true, "format": true,
	"generate": true, "implement": true, "inspect": true, "introduce": true,
	"make": true, "modify": true, "move": true, "new": true, "organize": true,
	"organise": true, "please": true, "read": true, "refactor": true,
	"remove": true, "rename": true, "replace": true, "review": true,
	"rewrite": true, "run": true, "show": true, "tidy": true, "update": true,
	"write": true, "go": true, "golang": true, "readme": true, "todo": true,
	"ok": true, "cli": true, "tui": true, "api": true, "url": true,
	"json": true, "http": true, "https": true, "id": true, "ast": true,
	"sse": true, "ui": true, "ai": true,
	// Terminal-state vocabulary in an investigation prompt is not a symbol
	// target. "Conclude SAFE, BUG, or UNRESOLVED" must not become an
	// impossible coordinate requirement.
	"safe": true, "bug": true, "bugs": true, "unresolved": true,
	"blocked": true, "pass": true, "fail": true, "failing": true,
	"github": true, "gitlab": true, "bitbucket": true, "npm": true, "pypi": true,
	"dockerhub": true, "openai": true, "anthropic": true, "google": true,
	"microsoft": true, "amazon": true, "aws": true, "azure": true, "gcp": true,
}

// extractSymbolTargets returns Go symbols the user named unambiguously:
// backticked identifiers, qualified names, and CamelCase identifiers.
func extractSymbolTargets(text string) []string {
	var out []string
	// A URL can contain a path segment that looks like a Go identifier
	// ("https://discord.gg/U3ne6GqR4R"), and a secret-boundary marker
	// ("$$SECRET1$$") is a redaction placeholder. Neither is a code
	// coordinate, so no part of either may become a symbol target.
	excluded := make([][2]int, 0, 8)
	for _, match := range urlToken.FindAllStringIndex(text, -1) {
		excluded = append(excluded, [2]int{match[0], match[1]})
	}
	for _, match := range markerCandidate.FindAllStringIndex(text, -1) {
		excluded = append(excluded, [2]int{match[0], match[1]})
	}
	for _, value := range extractBackticked(text) {
		if qualifiedExact.MatchString(value) || identifierPattern.MatchString(value) {
			if !contextOnlyName(strings.ToLower(value)) && !looksLikePath(value) {
				out = appendUnique(out, value)
			}
		}
	}
	var qualifiedSpans [][2]int
	for _, match := range qualifiedPattern.FindAllStringIndex(text, -1) {
		if insideAnySpan(match[0], excluded) {
			continue
		}
		value := text[match[0]:match[1]]
		if looksLikePath(value) || contextOnlyName(strings.ToLower(value)) {
			continue
		}
		if !hasUpper(value) {
			continue
		}
		qualifiedSpans = append(qualifiedSpans, [2]int{match[0], match[1]})
		out = appendUnique(out, value)
	}
	for _, match := range camelCandidate.FindAllStringIndex(text, -1) {
		if insideAnySpan(match[0], qualifiedSpans) || insideAnySpan(match[0], excluded) {
			continue
		}
		value := text[match[0]:match[1]]
		if contextOnlyName(strings.ToLower(value)) || !camelLike(value) {
			continue
		}
		if inContentListContext(text, match[0]) {
			// "featuring OpenCode, Docker, Pi agent, fzf" names page
			// content, not a declaration to locate. Treating a product name
			// in a feature list as a symbol target made a greenfield page
			// impossible to complete.
			continue
		}
		if pathStemAt(text, match[1]) {
			// "CAPABILITIES.md" names the file, not a declaration named
			// CAPABILITIES. The path target already carries the coordinate;
			// adding a symbol target creates an obligation no repository can
			// satisfy.
			continue
		}
		out = appendUnique(out, value)
	}
	return out
}

// pathStemAt reports whether the token ending at end is the stem of a
// recognised file name ("CAPABILITIES" in "CAPABILITIES.md"). The extension is
// the discriminator: a qualified symbol such as "Store.Save" has an unknown
// suffix and is not a path stem.
func pathStemAt(text string, end int) bool {
	if end < 0 || end >= len(text) || text[end] != '.' {
		return false
	}
	extEnd := end + 1
	for extEnd < len(text) {
		c := text[extEnd]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') {
			break
		}
		extEnd++
	}
	if extEnd == end+1 {
		return false
	}
	return knownFileExtensions[strings.ToLower(text[end+1:extEnd])]
}

// contextSymbolConnectors introduce a symbol as a location, result, means, or
// replacement rather than as the declaration the request asks to change. The
// filter applies only when changeForAt could not derive a direct operation, so
// an explicit "fix/update/change <symbol>" is never discarded.
var contextSymbolConnectors = map[string]bool{
	"with": true, "using": true, "use": true, "uses": true, "via": true,
	"by": true, "to": true, "into": true, "from": true, "for": true,
	"as": true, "in": true, "inside": true, "within": true, "under": true,
	"on": true, "at": true, "of": true, "return": true, "returns": true,
	"returning": true, "so": true,
	"the": true, "a": true, "an": true, "this": true, "that": true,
}

// symbolMentionsAreContextOnly reports whether every occurrence of value in
// text is context rather than the declaration the request asks to change. A
// direct mutation verb at any occurrence keeps the symbol as a target.
func symbolMentionsAreContextOnly(text, value string) bool {
	needle := strings.ToLower(strings.TrimSpace(value))
	if needle == "" {
		return false
	}
	lower := strings.ToLower(text)
	found := false
	for offset := 0; offset < len(lower); {
		index := strings.Index(lower[offset:], needle)
		if index < 0 {
			break
		}
		position := offset + index
		offset = position + len(needle)
		if (position > 0 && identifierByte(lower[position-1])) ||
			(offset < len(lower) && identifierByte(lower[offset])) {
			continue
		}
		found = true
		target := Target{Kind: TargetSymbol, Value: value}
		if changeForAt(text, target, position) != ChangeAny {
			return false
		}
		if !contextSymbolConnectors[previousWord(text[:position])] {
			return false
		}
	}
	return found
}

func identifierByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '_'
}

// previousWord returns the last word before a symbol occurrence, skipping
// whitespace, backticks, and punctuation so "with `ErrEmpty`" yields "with".
func previousWord(prefix string) string {
	end := len(prefix)
	for end > 0 {
		r := rune(prefix[end-1])
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' {
			break
		}
		end--
	}
	start := end
	for start > 0 {
		r := rune(prefix[start-1])
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' {
			start--
			continue
		}
		break
	}
	return strings.ToLower(prefix[start:end])
}

// extractPackageTargets returns explicitly named Go packages.
//
// The surrounding words are natural language, not coordinates: "what package
// is declared here?" is a question about a file, not a request to locate a
// package named "declared". The stop list keeps those generic words from
// becoming evidence requirements.
func extractPackageTargets(text string) []string {
	var out []string
	for _, match := range packagePattern.FindAllStringSubmatch(text, -1) {
		value := match[1]
		if packageStopWords[value] {
			continue
		}
		out = appendUnique(out, value)
	}
	for _, match := range namedPackage.FindAllStringSubmatch(text, -1) {
		value := match[1]
		if packageStopWords[value] {
			continue
		}
		out = appendUnique(out, value)
	}
	return out
}

// changeForAt needs the target kind; targetStart is the occurrence used for
// both paths and symbols.
func insideAnySpan(position int, spans [][2]int) bool {
	for _, span := range spans {
		if position >= span[0] && position < span[1] {
			return true
		}
	}
	return false
}

// looksLikePath reports whether a token is a filename or directory, not a
// symbol. A dot is ambiguous; an extension or slash settles it.
func looksLikePath(value string) bool {
	if strings.Contains(value, "/") {
		return true
	}
	return looksLikeFile(value)
}

// inContentListContext reports whether a token starts inside a content list
// introduced by "featuring", "such as", or a similar inclusion cue in the same
// clause. A proper noun there describes what a page or document should contain,
// not a declaration to edit.
func inContentListContext(text string, start int) bool {
	prefix := text[:start]
	if boundary := strings.LastIndexAny(prefix, ".;!?\n"); boundary >= 0 {
		prefix = prefix[boundary+1:]
	}
	return contentListCue.MatchString(prefix)
}

// camelLike reports whether an identifier has the internal shape of a Go
// exported name rather than an ordinary capitalised English word.
func camelLike(value string) bool {
	if value == "" {
		return false
	}
	uppers := 0
	letters := 0
	transition := false
	for i, r := range value {
		switch {
		case r >= 'A' && r <= 'Z':
			uppers++
			letters++
			if i > 0 && value[i-1] >= 'a' && value[i-1] <= 'z' {
				transition = true
			}
		case r >= 'a' && r <= 'z':
			letters++
		}
	}
	if letters > 0 && uppers == letters && !strings.ContainsAny(value, "_0123456789") {
		// JSON, HTTP, API, CAPABILITIES: an acronym or an all-caps word, not a
		// navigation coordinate. Length does not change the shape; treating a
		// long all-caps word as a symbol made a document name an unsatisfiable
		// coordinate requirement. An underscore or digit marks an
		// identifier-shaped constant (MAX_RETRIES, HTTP2), which stays a
		// candidate.
		return false
	}
	return transition || uppers >= 2
}

func hasUpper(value string) bool {
	for _, r := range value {
		if r >= 'A' && r <= 'Z' {
			return true
		}
	}
	return false
}

func appendUnique(values []string, value string) []string {
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}

// requiredFacets extracts the answer fields a request explicitly asked for.
//
// It is intentionally conservative: the noun must appear in a clause with a
// request or question shape, so a passing mention ("the tests are unrelated")
// does not create a completion obligation. The extraction belongs here, next to
// the rest of the contract, because the evaluator must receive the obligation
// as data rather than re-parse the user's sentence at answer time.
func requiredFacets(text string, kind ObjectiveKind) []RequiredFacet {
	// A mutation contract is judged by targets and verification. Its prose may
	// mention callers or tests as context, and requiring those as answer fields
	// would turn a correct edit into a false review.
	if kind != ObjectiveInformational {
		return nil
	}
	normalized := strings.ToLower(strings.TrimSpace(text))
	if normalized == "" {
		return nil
	}
	type rule struct {
		facet   Facet
		pattern *regexp.Regexp
		// noun marks a weak noun that only counts when a request verb is in the
		// same clause. Strong relationship nouns already carry the request.
		noun bool
	}
	rules := []rule{
		{FacetCallSites, regexp.MustCompile(`\b(?:call|invocation)s?[ -]sites?\b`), false},
		// A singular "the caller" is a role in a flow sentence ("the result
		// propagates back to the caller"), not a request to inventory callers.
		// The facet needs the plural set noun or an explicit query shape
		// ("who calls", "called by", "caller of").
		{FacetCallers, regexp.MustCompile(`\b(?:callers|who\s+calls?|called\s+by|caller\s+of)\b`), false},
		{FacetImporters, regexp.MustCompile(`\b(?:importers?|who\s+imports?|imported\s+by)\b`), false},
		// "used by" is ordinary English ("the fallback value used by X"), not
		// proof that the request asks for code-reference sites. Require an
		// explicit reference/usage noun or the code-reference adverb form.
		{FacetReferences, regexp.MustCompile(`\b(?:references?|usages?|used\s+where)\b`), false},
		{FacetDependencies, regexp.MustCompile(`\b(?:dependenc(?:y|ies)|depends?\s+on|dependents?)\b`), false},
		{FacetTestTooling, regexp.MustCompile(`\b(?:test\s+(?:script|command|tooling|runner|framework)|how\s+(?:are|is)\s+.{0,40}tested|how\s+to\s+run\s+(?:the\s+)?tests?)\b`), false},
		{FacetEntrypoints, regexp.MustCompile(`\b(?:entry[ -]?points?|main\s+(?:function|package)|bootstrap)\b`), false},
		{FacetImpact, regexp.MustCompile(`\b(?:impact|affected|downstream|ripple|what\s+else\s+(?:breaks|changes))\b`), false},
		{FacetFlow, regexp.MustCompile(`\b(?:call\s+(?:flow|path|chain)|request\s+flow|data\s+flow|control\s+flow|execution\s+flow|trace\s+(?:the\s+)?flow|flow\s+from|each\s+hop|hop\s+by\s+hop|hops?)\b`), false},
		{FacetTests, regexp.MustCompile(`\b(?:tests?|test\s+files?|test\s+suite|test\s+cases?|test\s+functions?)\b`), true},
	}
	requestVerb := regexp.MustCompile(`\b(?:report|list|identify|find|show|trace|explain|describe|analy[sz]e|which|what|where|give|include|count|how\s+many|map|determine|establish|verify|inspect|tell)\b`)
	// A weak noun ("tests") is a deliverable only when the clause asks for a
	// report of it. "Investigate why the tests fail" names the subject of the
	// investigation, not a request for a test inventory.
	reportVerb := regexp.MustCompile(`\b(?:report|list|identify|which|what|how\s+many|count|find|show|include|map)\b`)
	// A clause that asks what the tests prove, what remains untested, or what
	// test gaps exist is a coverage review. Its answer legitimately reports
	// behavior the suite does not establish; that is the deliverable, not an
	// unfinished inventory.
	testGapAnalysis := regexp.MustCompile(`(?i)\b(?:what\b[^.]{0,80}\b(?:prove|proves|untested|not\s+tested|gaps?|missing)|untested\s+(?:behavio|code|path|area|surface)r?s?|test\s+gaps?|coverage\s+gaps?)\b`)
	var out []RequiredFacet
	seen := map[Facet]bool{}
	for _, clause := range facetClauses(normalized) {
		hasVerb := requestVerb.MatchString(clause) || strings.HasSuffix(clause, " (requested)")
		hasReport := reportVerb.MatchString(clause) || strings.HasSuffix(clause, " (requested)")
		for _, candidate := range rules {
			if !candidate.pattern.MatchString(clause) {
				continue
			}
			// "tests: what they actually prove / what is untested" is a review
			// of the suite, not a request for a test inventory. The facet
			// review would read the answer's own "these tests do not establish
			// X" finding as an unfinished deliverable and refuse the report
			// that asked for it.
			if candidate.facet == FacetTests && testGapAnalysis.MatchString(clause) {
				continue
			}
			if candidate.noun && !hasReport {
				continue
			}
			if !candidate.noun && !hasVerb {
				continue
			}
			if seen[candidate.facet] {
				continue
			}
			seen[candidate.facet] = true
			out = append(out, RequiredFacet{
				Facet:   candidate.facet,
				Subject: facetSubject(text, candidate.facet),
			})
		}
	}
	return out
}

// facetClauses splits a request into sentence- and comma-sized units. A comma
// is a real boundary here: "report the callers, the tests, and affected
// packages" lists three deliverables, and a verb in the first unit must not
// turn an incidental mention in the last one into a requirement.
func facetClauses(text string) []string {
	var out []string
	for _, unit := range regexp.MustCompile(`[.!?;\n]+|,\s*`).Split(text, -1) {
		unit = strings.TrimSpace(unit)
		if unit != "" {
			out = append(out, unit)
		}
	}
	if len(out) == 0 {
		return []string{text}
	}
	// A list item such as "the tests" has no verb of its own. It inherits the
	// request shape of the list's leading clause, which is the only way a
	// natural "report the callers, the tests, and affected packages" is read
	// as three deliverables rather than one.
	verb := false
	for index, unit := range out {
		if regexp.MustCompile(`\b(?:report|list|identify|find|show|trace|explain|describe|analy[sz]e|which|what|where|give|include|count|how\s+many|map|determine|establish|verify|inspect|tell)\b`).MatchString(unit) {
			verb = true
			continue
		}
		if verb {
			out[index] = unit + " (requested)"
		}
	}
	return out
}

// facetSubject extracts the code coordinate a facet request names. It is used
// only to make the review reason specific; an empty subject never weakens the
// facet obligation.
func facetSubject(text string, facet Facet) string {
	lower := strings.ToLower(text)
	needle := ""
	switch facet {
	case FacetCallers:
		// "caller" matches both "callers of X" and "caller of X"; the rest of
		// the scan skips the plural suffix.
		needle = "caller"
	case FacetReferences:
		needle = "references"
	case FacetImporters:
		needle = "importers"
	case FacetCallSites:
		needle = "call sites"
	case FacetDependencies:
		needle = "dependencies"
	case FacetTests:
		needle = "tests"
	}
	if needle == "" {
		return ""
	}
	index := strings.Index(lower, needle)
	if index < 0 {
		return ""
	}
	rest := text[index+len(needle):]
	rest = strings.TrimLeft(rest, " \t:,-")
	// The nearest explicit code-shaped token after the facet noun is the
	// subject. Backticked names are preferred, then a qualified identifier.
	backtick := regexp.MustCompile("`([A-Za-z_][A-Za-z0-9_.]*)`")
	if match := backtick.FindStringSubmatch(rest); match != nil {
		return match[1]
	}
	identifier := regexp.MustCompile(`\b([A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z_][A-Za-z0-9_]*)*)\b`)
	for _, match := range identifier.FindAllStringSubmatch(rest, -1) {
		value := match[1]
		if !codeShapedSubject(value) {
			continue
		}
		switch strings.ToLower(value) {
		case "the", "and", "for", "of", "in", "this", "project", "repository":
			continue
		}
		return value
	}
	return ""
}

// codeShapedSubject reports whether a token is a code coordinate rather than
// an ordinary capitalised word. The nearest token after a facet noun used to be
// accepted whenever it had an initial capital, so the heading "Cover" in a
// review checklist became the subject of a required test facet and completion
// demanded "tests of Cover". An initial capital is sentence grammar, not
// evidence of an identifier; a qualified name, an underscore, or an internal
// capital is.
func codeShapedSubject(value string) bool {
	if strings.ContainsAny(value, "._") {
		return true
	}
	for i := 1; i < len(value); i++ {
		if value[i] >= 'A' && value[i] <= 'Z' {
			return true
		}
	}
	return false
}

// defectRequestPattern matches wording that asks to repair an existing
// condition: "fix", "instead of", "no longer", "broken", "gap". It is
// deliberately narrower than every mutation verb so a feature request ("add a
// carousel that loops") does not require a pre-change failure. The wording is
// the user's own; a model's later prose cannot add the obligation.
var defectRequestPattern = regexp.MustCompile(`(?i)\b(?:fix(?:es|ed|ing)?|repair(?:s|ed|ing)?|resolve(?:s|d|ing)?|` +
	`broken|bug(?:s|gy)?|defect(?:s|ive)?|regression|incorrect|wrong|instead\s+of|` +
	`no\s+longer|not\s+(?:working|displaying|rendering|showing)|currently|remove(?:s|d|ing)?|` +
	`stop(?:s|ped|ping)?|eliminate(?:s|d|ing)?|prevent(?:s|ed|ing)?)\b`)

// nonRepairDefectLanguage names defect words that do not ask to repair the
// existing product: a prohibition ("do not stop at scaffolding") and a report
// category ("anything still broken or risky"). A greenfield build that asks for
// those must not owe a pre-change failure observation.
var nonRepairDefectLanguage = regexp.MustCompile(
	`(?i)\b(?:do\s+not|don't|never)\s+stop(?:\s+at)?\b|` +
		`\b(?:anything|something|what(?:'s|\s+is)?)\s+(?:still\s+)?(?:broken|wrong)\b|` +
		`\bbroken\s+or\s+risky\b`)

// defectRepairRequest reports whether the request asks to repair a stated
// defect, after removing prohibitions and report categories that use the same
// words.
func defectRepairRequest(objective string) bool {
	cleaned := nonRepairDefectLanguage.ReplaceAllString(objective, " ")
	return defectRequestPattern.MatchString(cleaned) || behavioralDefectReport(cleaned)
}
