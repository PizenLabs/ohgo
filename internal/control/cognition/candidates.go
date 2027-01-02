package cognition

import (
	"fmt"
	"sort"
	"strings"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// CandidateSet is the tool surface offered for one model request.
//
// It is a narrowing, never a grant. Every tool that remains still passes the
// loop's security boundary, and every removal is explained so the decision can
// be audited. The loop enforces the set at dispatch, so a model cannot call a
// withheld tool by naming it.
type CandidateSet struct {
	// Tools is the offered surface, in the loop's original order.
	Tools []agent.Tool
	// Excluded names every withheld tool and why.
	Excluded []agent.CandidateExclusion
	// Redundant names capabilities that stay offered but cannot close the
	// current gap.
	//
	// They are reported instead of removed because removing one rewrites the
	// request's tool block, and a provider cache matches a prefix: the
	// invalidation is every cached token behind the tool block, paid again at
	// each narrowing and never recovered for that request. The surface is
	// therefore reserved for capability and authority verdicts, and an
	// effectiveness verdict travels in the runtime briefing, where changing it
	// costs only the tail it already occupies.
	Redundant []agent.CandidateExclusion
	// Notices are bounded summaries for the audit and the runtime state block.
	Notices []string
	// AnswerOnly reports that the runtime closed the action surface because no
	// accepted proposal can make progress. The next output must be prose.
	AnswerOnly bool
}

// informationalEvidenceBoundary reports whether an informational objective has
// all the evidence its projection can use. The verdict is the required-evidence
// boundary: execution availability is not itself a missing observation. A FUZZ
// investigation may keep an executable surface while it still needs a probe,
// but once its required knowledge is satisfied (including any explicit
// execution_result requirement), another command is optional exploration, not a
// license to keep the surface open forever. The same predicate drives both the
// candidate surface and AnswerEligible so the two cannot disagree.
func informationalEvidenceBoundary(shape TaskShape, suff Sufficiency) bool {
	if shape.Kind != contract.ObjectiveInformational {
		return false
	}
	if suff.Stage != StageAnswer && suff.Stage != StageComplete {
		return false
	}
	// A deferred mutation's investigation phase is not the deliverable: the
	// same task may still need to probe before the BUILD branch. Keep the
	// executable surface for that phase; an ordinary investigation closes on
	// its required evidence.
	if shape.Phase && shape.NeedsExecution && shape.Authority.ExecutionAllowed {
		return false
	}
	return shape.RepositoryScope || len(shape.RequiredKnowledge) > 0
}

// actionAnswerBoundary reports that an action objective has reached its answer
// stage with every measurable requirement satisfied.
//
// The only current path here is a performance requirement the runtime cannot
// measure: sufficiency is Sufficient and the model must state the limitation.
// Leaving observation tools offered let the model keep reading and planning
// after it could no longer improve the task, and the progress breaker then
// ended the run as NEEDS_REVIEW without ever asking for that answer.
func actionAnswerBoundary(shape TaskShape, suff Sufficiency) bool {
	if suff.State != Sufficient || suff.Stage != StageAnswer {
		return false
	}
	return shape.Kind == contract.ObjectiveMutation || shape.Kind == contract.ObjectiveExecution
}

// correctionCandidates reopens the surface a failed answer review needs.
//
// It is Candidates with the answer-boundary closure removed, nothing else:
// mutation authority, scope, language, external requirement, and budget still
// exclude what they excluded. The correction turn is evidence gathering for an
// answer the runtime already asked for, so a tool the task shape permits is
// available again; a tool the shape forbids stays withheld.
func correctionCandidates(shape TaskShape, execution ExecutionState, tools []agent.Tool, facts RepositoryFacts, suff Sufficiency) ([]agent.Tool, []agent.CandidateExclusion) {
	open := suff
	open.Stage = StageExplore
	open.Kind = BlockNone
	offered := make([]agent.Tool, 0, len(tools))
	var excluded []agent.CandidateExclusion
	for _, tool := range tools {
		if reason, closed := candidateExclusion(shape, execution, tool, facts, open); closed {
			excluded = append(excluded, agent.CandidateExclusion{Tool: tool.Name(), Reason: reason})
			continue
		}
		offered = append(offered, tool)
	}
	return offered, excluded
}

// Candidates narrows a tool surface to what the task shape can use.
//
// The policy is deliberately conservative. It removes a tool only when its
// declared class, language, operation, or the active authority makes it
// provably irrelevant:
//
//   - a mutating tool when the shape does not permit mutation;
//   - an external-knowledge tool when the task does not require external
//     knowledge;
//   - an execution tool when the task needs no process;
//   - a structural tool when no supported source exists, the task needs no
//     code navigation, or the selected structural depth is NONE;
//   - a create-only task's edit/delete tools;
//   - a background-wait tool before any background job exists;
//   - every tool once the evidence lifecycle is complete.
//
// It never removes a tool because a model "probably would not need it", and it
// never adds one. A tool that declares no metadata falls back to its approval
// tier, so an unrecognised tool remains available.
func Candidates(shape TaskShape, evidence *EvidenceState, execution ExecutionState, tools []agent.Tool, facts RepositoryFacts, suff Sufficiency) CandidateSet {
	// A conversation needs no capability. Offering the still-narrowed read
	// surface billed its schemas on every greeting and left the model to
	// decide, from prose, whether a tool was needed; an empty surface makes
	// the same decision structurally.
	if shape.Conversational() {
		// Non-nil: nil means "leave the loop's tool set unchanged".
		return CandidateSet{Tools: []agent.Tool{}}
	}
	var set CandidateSet
	set.Tools = make([]agent.Tool, 0, len(tools))
	counts := map[string]int{}
	addNotice := func(reason string) {
		counts[reason]++
	}
	exclude := func(tool agent.Tool, reason string) {
		set.Excluded = append(set.Excluded, agent.CandidateExclusion{Tool: tool.Name(), Reason: reason})
		addNotice(reason)
	}

	// When external knowledge is the only missing requirement, local
	// observation cannot close the gap. Offering it anyway let a model spend
	// turns re-reading files after the runtime already had every local fact,
	// then propose tools the action surface had withdrawn. The only useful
	// action is the external capability the request named.
	externalOnly := onlyExternalRemains(shape, suff)
	sourceRedundant := sourceOnlyRemains(shape, evidence, suff)
	structureUnavailable := structuralAdapterUnavailable(facts, evidence)
	for _, tool := range tools {
		if externalOnly && !agent.HasActionClass(tool, agent.ActionExternal) {
			exclude(tool, "the remaining evidence requires the external capability the request named")
			continue
		}
		if evidence != nil && evidence.FinalConclusionRecorded() && tool.Name() == "todo" {
			// Bookkeeping is guidance, not evidence, and a recorded terminal
			// conclusion already decided the outcome. Leaving the todo list
			// offered here produced whole loops of state transitions after the
			// verdict, ending in a false progress-stall review.
			exclude(tool, "the investigation conclusion is already recorded; task bookkeeping cannot change the outcome; write the final answer")
			continue
		}
		inventoryRedundant := sourceRedundant && inventoryOnlyTool(tool)
		structureRedundant := structureUnavailable && structuralQueryTool(tool)
		if inventoryRedundant || structureRedundant {
			// Reported, not withdrawn: "Withheld" must stay true to its word.
			reason := redundantStructureReason
			if inventoryRedundant {
				reason = redundantInventoryReason
			}
			set.Redundant = append(set.Redundant, agent.CandidateExclusion{
				Tool: tool.Name(), Reason: reason,
			})
		}
		if reason, excluded := candidateExclusion(shape, execution, tool, facts, suff); excluded {
			exclude(tool, reason)
			continue
		}
		set.Tools = append(set.Tools, tool)
	}

	reasons := make([]string, 0, len(counts))
	for reason := range counts {
		reasons = append(reasons, reason)
	}
	sort.Strings(reasons)
	for _, reason := range reasons {
		set.Notices = append(set.Notices, fmt.Sprintf("%s (%d tool(s))", reason, counts[reason]))
	}
	return set
}

// redundantInventoryReason explains why a listing cannot close a source gap.
const redundantInventoryReason = "the remaining evidence requires source content; another inventory cannot satisfy it"

// redundantStructureReason explains why structural queries cannot add useful
// parsed evidence once the snapshot reported that no adapter supports the
// repository's source.
const redundantStructureReason = "the structural snapshot established that no parser is available for this repository's source; another structural query cannot close the gap"

// structuralQueryTool reports a capability that reads the parsed structural
// snapshot. Once the snapshot is UNSUPPORTED, another query cannot produce
// declarations or relationships.
func structuralQueryTool(tool agent.Tool) bool {
	switch tool.Name() {
	case "structure", "symbols", "graph", "refs":
		return true
	default:
		return false
	}
}

// structuralAdapterUnavailable reports a structural observation established
// that the repository's source languages have no adapter in this runtime.
func structuralAdapterUnavailable(facts RepositoryFacts, evidence *EvidenceState) bool {
	if evidence == nil || !facts.HasSourceCode() {
		return false
	}
	summary := evidence.ClaimSummary()
	return summary.StructuralCompleteness == "UNSUPPORTED" && summary.UnsupportedSources > 0
}

// sourceOnlyRemains reports a broad repository account whose inventory is
// already known but whose implementation content is missing. A glob or
// directory listing cannot resolve that gap: another path list is not source
// content. The verdict does not withdraw the capability — see
// CandidateSet.Redundant — it marks the call as unable to advance the task.
func sourceOnlyRemains(shape TaskShape, evidence *EvidenceState, suff Sufficiency) bool {
	if shape.Kind != contract.ObjectiveInformational || !shape.RepositoryScope ||
		!shape.BroadRepositoryAnalysis || suff.State != Insufficient {
		return false
	}
	if !containsString(suff.Missing, "repository_survey") {
		return false
	}
	summary := evidence.ClaimSummary()
	if summary.HasImplementation || !summary.HasInventory {
		return false
	}
	// Mark inventory tools redundant only when there is a concrete component
	// to inspect. Treating every ls/glob as redundant as soon as a root listing
	// exists would also dismiss the path discovery that identifies those
	// components.
	for _, component := range summary.Components {
		if component.Structural && !component.SourceContent {
			return true
		}
	}
	return false
}

// inventoryOnlyTool reports a capability that can only add paths, listings,
// or structural/lexical navigation. None of them can produce the source
// content the missing repository survey requires.
func inventoryOnlyTool(tool agent.Tool) bool {
	switch tool.Name() {
	case "glob", "ls", "structure", "retrieve", "investigate":
		return true
	default:
		return false
	}
}

// onlyExternalRemains reports that the request explicitly requires external
// knowledge and every other declared requirement is already satisfied.
//
// The check reads the sufficiency verdict rather than re-deriving missing
// evidence: sufficiency owns the requirement rules, including verification and
// post-mutation target state. A blocked shape is left to its own rule so this
// narrowing never masks a scope or budget verdict.
func onlyExternalRemains(shape TaskShape, suff Sufficiency) bool {
	if !shape.External.Required || suff.Kind != BlockNone || len(suff.Missing) == 0 {
		return false
	}
	for _, missing := range suff.Missing {
		if missing != "external_observation" {
			return false
		}
	}
	return true
}

// hasExternalCapability reports whether the constructed tool set contains any
// tool that can acquire external knowledge. Configured MCP tools carry the
// external class, so a provider-backed capability counts without naming it.
func hasExternalCapability(tools []agent.Tool) bool {
	for _, tool := range tools {
		if agent.HasActionClass(tool, agent.ActionExternal) {
			return true
		}
	}
	return false
}

// quarantinedCapability reports whether a capability must stay withheld while
// a timing flake's verification stall is held in scoped quarantine.
//
// The rule is the declared action class, not the tool name: a capability that
// declares mutation, delegation, an external surface, or a dual-use configured
// surface can change state outside the probe window. Observation, structural,
// and pure-probe execution capabilities (verify, check, the live browser
// probe) declare none of those and stay offered, bounded by the quarantine
// budget. The shell declares both execution and mutation, so it stays withheld.
func quarantinedCapability(tool agent.Tool) bool {
	for _, class := range agent.ToolActionClasses(tool) {
		switch class {
		case agent.ActionMutate, agent.ActionDelegate, agent.ActionExternal, agent.ActionConfigured:
			return true
		}
	}
	return false
}

// quarantineExclusionReason is the single withheld reason the model is given
// while the mutation is quarantined for a timing-flake verification stall.
const quarantineExclusionReason = "the mutation is quarantined while a timing-sensitive verification check is re-probed; only read-only probes are offered"

// repairExclusionReason is the single withheld reason given once the
// edit/repair phase budget is spent and only the final verification pass
// remains.
const repairExclusionReason = "the edit/repair phase is over; mutation is withheld for the final verification pass"

// repairSurface removes mutation-class capabilities while keeping observation,
// execution, and check capabilities available for the final evidence pass. It
// never widens authority and records each exclusion once.
func repairSurface(tools []agent.Tool, excluded []agent.CandidateExclusion) ([]agent.Tool, []agent.CandidateExclusion) {
	kept := make([]agent.Tool, 0, len(tools))
	recorded := make(map[string]bool, len(excluded))
	for _, entry := range excluded {
		recorded[entry.Tool] = true
	}
	for _, tool := range tools {
		if tool == nil {
			continue
		}
		if !agent.HasActionClass(tool, agent.ActionMutate) {
			kept = append(kept, tool)
			continue
		}
		if !recorded[tool.Name()] {
			excluded = append(excluded, agent.CandidateExclusion{
				Tool:   tool.Name(),
				Reason: repairExclusionReason,
			})
			recorded[tool.Name()] = true
		}
	}
	return kept, excluded
}

// quarantineSurface re-asserts the quarantine scope after any path assembles or
// reopens the candidate surface. It removes side-effecting capabilities and
// records each exclusion once, so the model is never told a withheld
// capability is offered and the projection cannot contradict itself.
func quarantineSurface(tools []agent.Tool, excluded []agent.CandidateExclusion) ([]agent.Tool, []agent.CandidateExclusion) {
	kept := make([]agent.Tool, 0, len(tools))
	recorded := make(map[string]bool, len(excluded))
	for _, entry := range excluded {
		recorded[entry.Tool] = true
	}
	for _, tool := range tools {
		if tool == nil {
			continue
		}
		if quarantinedCapability(tool) {
			if !recorded[tool.Name()] {
				excluded = append(excluded, agent.CandidateExclusion{
					Tool:   tool.Name(),
					Reason: quarantineExclusionReason,
				})
				recorded[tool.Name()] = true
			}
			continue
		}
		kept = append(kept, tool)
	}
	return kept, excluded
}

// candidateExclusion returns the reason a tool is not offered, if any.
func candidateExclusion(shape TaskShape, execution ExecutionState, tool agent.Tool, facts RepositoryFacts, suff Sufficiency) (string, bool) {
	if suff.Quarantine != nil && quarantinedCapability(tool) {
		// Scoped quarantine: the mutation in progress is isolated while a
		// timing flake is re-probed. Observation and pure-probe capabilities
		// stay offered; anything that can change the repository, delegate
		// work, reach an external surface, or is a dual-use configured
		// capability stays withheld.
		return quarantineExclusionReason, true
	}
	// A completed evidence lifecycle has nothing left for a tool to do. This is
	// the deterministic stop for "exploration continued because the model could
	// think of one more file": the proof is complete, so the next turn is for
	// the model's report, not another call.
	//
	// An informational objective reaches the equivalent boundary at StageAnswer:
	// the evidence its contract requires is known, so the next request is for
	// the answer. Continuing to offer read/search tools there let a model observe
	// a whole repository after the runtime already had enough to answer, and
	// burn the turn budget without ever producing one.
	if suff.Stage == StageComplete || actionAnswerBoundary(shape, suff) || informationalEvidenceBoundary(shape, suff) {
		// The ASK plan artifact is control metadata, not evidence. The
		// projector owns its single boundary turn after the evidence closes,
		// so the model can record the plan the user asked for without reopening
		// the observation surface.
		if shape.Kind == contract.ObjectiveInformational &&
			(shape.Authority.Workspace == "ask" || shape.Authority.Workspace == "fuzz") &&
			suff.Stage == StageAnswer && tool.Name() == "artifact" {
			return "", false
		}
		return "the objective's evidence is complete; answer without further tools", true
	}
	if shape.Kind == contract.ObjectiveMutation && shape.DiagnosisRequired &&
		contract.ReferenceImage(shape.Objective) == "" {
		required := requiredObservation(shape)
		class := agent.ObservationClass(required)
		if (!execution.DiagnosedClass(class) || len(execution.DiagnosisTargetsFor(class)) > 1) &&
			required != contract.ObservePerformance &&
			required.Rank() >= contract.ObserveBehavioral.Rank() &&
			(agent.HasActionClass(tool, agent.ActionMutate) || agent.HasActionClass(tool, agent.ActionDelegate)) {
			return "the request states a defect; reproduce it with a failing " + string(required) +
				" observation on the target before changing the repository", true
		}
	}
	if shape.Kind == contract.ObjectiveMutation && shape.BaselineRequired {
		required := requiredObservation(shape)
		class := agent.ObservationClass(required)
		if required != contract.ObservePerformance &&
			required.Rank() >= contract.ObserveBehavioral.Rank() &&
			(!execution.DiagnosedClassBeforeMutation(class) ||
				len(execution.DiagnosisTargetsBeforeMutation(class)) > 1) &&
			(agent.HasActionClass(tool, agent.ActionMutate) || agent.HasActionClass(tool, agent.ActionDelegate)) {
			return "the request adds a new " + string(required) +
				" behavior; choose a static target that currently lacks it (the target list names elements that already move), observe it with a failing check, then change the repository", true
		}
	}
	if targetlessDefect(shape) && containsString(suff.Missing, "hypothesis") &&
		(agent.HasActionClass(tool, agent.ActionDelegate) ||
			(agent.HasActionClass(tool, agent.ActionMutate) &&
				!agent.HasActionClass(tool, agent.ActionExecute) &&
				!agent.HasActionClass(tool, agent.ActionObserve))) {
		// A pure mutation capability is withheld until the hypothesis is
		// reproduced. The shell stays available because a failing test or
		// probe is executed through it; the runtime still authorizes every
		// mutating invocation.
		return "the request states a defect without a confirmed target; reproduce the defect on a specific file or symbol before editing", true
	}
	if suff.Stage == StageBlocked && (suff.Kind == BlockCandidateAmbiguity || suff.Kind == BlockNoDefectReproduced) {
		return "candidate evidence is terminal; report the ambiguity or the absent defect and require review", true
	}
	if shape.Kind == contract.ObjectiveMutation && shape.DiagnosisRequired &&
		(agent.HasActionClass(tool, agent.ActionMutate) || agent.HasActionClass(tool, agent.ActionDelegate)) {
		if arbitration := assessCandidateArbitration(shape, execution); arbitration.Issue != "" && !arbitration.ReferenceReview {
			return arbitration.Issue, true
		}
	}
	if suff.Stage == StageBlocked && suff.Kind == BlockCapabilityFailure {
		// The failed capability cannot make progress, and the remaining tools
		// cannot acquire the evidence the task requires. Keeping any tool here
		// is what let a model spend a whole turn grant rediscovering the same
		// failure; the next request is for an answer or a review report.
		return "a required capability failed; answer from the evidence already established", true
	}
	if suff.Stage == StageBlocked && suff.Kind == BlockActionRefused {
		// Every attempted change was refused or failed. Offering read, edit,
		// or shell again would repeat the same non-action; the next output is
		// a report naming the refusal and the recovery action.
		return "the requested change was not applied; report the refused or failed edit and the recovery action instead of another attempt", true
	}
	if suff.Stage == StageBlocked && suff.Kind == BlockVerificationStalled {
		// The change exists but its check did not establish the requirement.
		// Another observation cannot close it; the next output is a report of
		// the change and the missing verification.
		return "verification did not establish the requested behavior; report the change and the missing check", true
	}
	if suff.Stage == StageBlocked && suff.Kind == BlockProgressStalled {
		// The last several turns did not change the task boundary. Another
		// observation would repeat the same non-progress, so the next output
		// is a report for review rather than another tool call.
		//
		// A missing baseline is the exception: the check tool is the action
		// that can still satisfy it, and a failed attempt may be a URL,
		// service, or selector error rather than a semantic dead end. Keep
		// the check surface available for that one requirement while every
		// pure observation stays closed.
		if tool.Name() != "verify" || !missingBaseline(suff.Missing) || execution.Mutated {
			return "no meaningful progress; report the remaining gap instead of repeating the observation", true
		}
	}
	if suff.VerificationConflict && agent.HasActionClass(tool, agent.ActionMutate) {
		// The user says the verified behavior is wrong. Another change before
		// a behavioral observation would repeat the work whose result is in
		// dispute. Read and verification capabilities stay available.
		return "the last verification is contradicted; investigate the reported behavior before another change", true
	}
	if suff.Stage == StageBlocked && agent.HasActionClass(tool, agent.ActionMutate) &&
		(!agent.HasActionClass(tool, agent.ActionExecute) || agent.HasActionClass(tool, agent.ActionConfigured)) {
		// Do not allow more mutation after a scope violation, but keep the
		// observation and check surface so the model can verify what happened
		// and report it truthfully. A configured MCP tool is dual-use, so it
		// is not exempt: the candidate layer cannot tell an execute call from
		// a mutation before the model proposes one.
		return "the evidence boundary is blocked; do not mutate further", true
	}
	if shape.Budget.Exhausted() {
		return "the root grant is exhausted", true
	}

	if agent.HasActionClass(tool, agent.ActionStructure) &&
		shape.StructuralDepth == StructuralNone {
		return "the task does not require structural analysis", true
	}
	if languages := agent.ToolRequiredLanguages(tool); len(languages) > 0 {
		supported := false
		for _, language := range languages {
			if facts.HasLanguage(language) {
				supported = true
				break
			}
		}
		if !supported {
			return "the repository has none of the tool's supported source languages", true
		}
		if !shape.NeedsCodeNavigation {
			return "the task does not need structural navigation", true
		}
	}
	if agent.HasActionClass(tool, agent.ActionExternal) &&
		!agent.HasActionClass(tool, agent.ActionConfigured) &&
		!shape.External.Required {
		// Configured capabilities (MCP servers) are exempt: a human already
		// decided they belong in this agent's action space. The security gate
		// still decides whether any particular call is authorized.
		return "the task does not require external knowledge", true
	}
	if agent.HasActionClass(tool, agent.ActionRelationship) && !shape.NeedsRelationshipNavigation {
		return "the task does not ask a relationship question", true
	}
	if agent.HasActionClass(tool, agent.ActionMutate) {
		// A dual-use tool (a shell) must remain available for an execution
		// task even when the repository shape forbids mutation. The security
		// boundary enforces read-only execution; candidate selection must not
		// make an execution objective impossible by hiding its only capability.
		executionCapable := agent.HasActionClass(tool, agent.ActionExecute) &&
			shape.NeedsExecution && shape.Authority.ExecutionAllowed
		if !shape.Mutation.Allowed && !executionCapable {
			return "the task shape does not permit repository mutation", true
		}
		operations := agent.ToolMutationOperations(tool)
		if shape.Mutation.Explicit && !operationsIntersect(shape.Mutation.Operations, operations) {
			return "the requested change operations do not include this tool's operation", true
		}
		if onlyOperation(operations, contract.ChangeDelete) && !shape.Mutation.DeleteRequested {
			return "the request did not ask to delete a path", true
		}
		if (modifyOnly(operations) || agent.HasActionClass(tool, agent.ActionRequiresExisting)) &&
			allExplicitPathsAbsent(shape.Mutation) && !allExplicitPathsMutated(shape.Mutation, execution) {
			return "the requested target is absent; this tool requires an existing file", true
		}
	}
	if agent.HasActionClass(tool, agent.ActionExecute) &&
		(!shape.NeedsExecution || !shape.Authority.ExecutionAllowed) {
		// A configured MCP mutation capability is dual-use: the same tool runs
		// an execute-class remote operation or a mutation/interaction. It must
		// stay available for a mutation objective even though that objective
		// does not require local process execution. A non-configured dual-use
		// tool (a shell) keeps the original execution-only rule.
		configuredMutation := agent.HasActionClass(tool, agent.ActionConfigured) &&
			agent.HasActionClass(tool, agent.ActionMutate) &&
			shape.Mutation.Allowed && shape.Authority.ExecutionAllowed
		if !configuredMutation {
			if !shape.Authority.ExecutionAllowed {
				return "the active authority cannot execute a process", true
			}
			return "the task does not require execution", true
		}
	}
	if agent.HasActionClass(tool, agent.ActionBackground) && !execution.BackgroundStarted {
		return "no background job has been started", true
	}
	// Delegation is never hidden by task kind. A subagent can be the cheapest
	// way to explore a large repository, and the Phase 5 depth/budget bounds
	// already make it safe. Hiding it would be a workflow choice the shape
	// cannot justify.
	return "", false
}

// onlyOperation reports whether a tool declares exactly one operation.
func onlyOperation(operations []contract.ChangeOp, want contract.ChangeOp) bool {
	return len(operations) == 1 && operations[0] == want
}

// modifyOnly reports whether a tool can only change an existing file.
func modifyOnly(operations []contract.ChangeOp) bool {
	if len(operations) == 0 {
		return false
	}
	for _, operation := range operations {
		switch operation {
		case contract.ChangeCreate, contract.ChangeDelete, contract.ChangeAny:
			return false
		}
	}
	for _, operation := range operations {
		if operation == contract.ChangeModify {
			return true
		}
	}
	return false
}

// allExplicitPathsAbsent reports whether every named path target was observed
// absent before the run. Unknown existence is not absence.
func allExplicitPathsAbsent(scope MutationScope) bool {
	if len(scope.Paths) == 0 || len(scope.AbsentPaths) != len(scope.Paths) {
		return false
	}
	for _, path := range scope.Paths {
		found := false
		for _, absent := range scope.AbsentPaths {
			if absent == path {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// allExplicitPathsMutated reports whether the run has already created or
// changed every named path, which makes an existing-file tool relevant even
// when the pre-run state said the path was absent.
func allExplicitPathsMutated(scope MutationScope, execution ExecutionState) bool {
	if len(scope.Paths) == 0 {
		return false
	}
	for _, path := range scope.Paths {
		if !containsString(execution.MutatedPaths, path) {
			return false
		}
	}
	return true
}

// operationsIntersect reports whether a requested operation set can be served
// by a tool. An empty tool set means the tool did not declare its surface, so
// it is not excluded on an operation mismatch.
func operationsIntersect(requested, provided []contract.ChangeOp) bool {
	if len(provided) == 0 {
		return true
	}
	for _, want := range requested {
		for _, have := range provided {
			if want == contract.ChangeAny || have == contract.ChangeAny || want == have {
				return true
			}
		}
	}
	return false
}

// missingBaseline reports whether the remaining gap is a pre-change baseline
// rather than a post-change verification. Only the former still has a check
// action that a recoverable tool error may have hidden.
func missingBaseline(missing []string) bool {
	for _, item := range missing {
		if strings.HasPrefix(item, "baseline:") {
			return true
		}
	}
	return false
}

// CandidateSummary renders the offered set for a state block.
func (s CandidateSet) CandidateSummary(limit int) string {
	names := make([]string, 0, len(s.Tools))
	for _, tool := range s.Tools {
		names = append(names, tool.Name())
	}
	text := strings.Join(names, ", ")
	if limit > 0 && len(text) > limit {
		text = text[:limit] + "…"
	}
	if text == "" {
		return "none"
	}
	return text
}
