package workspace

import (
	"regexp"
	"strings"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// The grounding extractor is deterministic and finite. It does not try to
// understand the request; it preserves what the user explicitly named so the
// runtime can reject a model proposal that silently replaces it. Natural
// language interpretation remains the model's job; this file only builds the
// reference the model is checked against.

// pluralListPattern matches a request that names its projects/entities as a
// list: "the additional projects are k8s and opencode". The plural subject is
// load-bearing: "the project is a Go service" is a description, not a list.
var pluralListPattern = regexp.MustCompile(
	`(?is)\b(?:(?:additional|other|these|those|the)\s+)?(?:projects?|repos?|repositories|services?|modules?|components?|apps?|applications?|targets?)\s+(?:are|include|includes)\s+([^.;\n]+)`)

// colonListPattern matches "additional projects: k8s, opencode".
var colonListPattern = regexp.MustCompile(
	`(?is)\b(?:projects?|repos?|repositories|services?|modules?|components?|apps?|applications?|targets?)\s*:\s*([^.;\n]+)`)

// requestedListPattern matches a request whose object is a list:
// "check k8s and opencode as additional projects".
var requestedListPattern = regexp.MustCompile(
	`(?is)^\s*(?:please\s+)?(?:check|inspect|review|test|use|look at|investigate|work on|verify|explore|scan|examine)\s+(.+)$`)

// groundingInvestigateHeads are diagnostic verbs that ask for investigation
// without being in the router's mutation set. They are local to grounding: the
// router's authority classification is deliberately left unchanged.
var groundingInvestigateHeads = map[string]bool{
	"find": true, "diagnose": true, "debug": true, "troubleshoot": true,
	"investigate": true,
}

// unresolvedReferencePhrases mark a scope the request does not resolve. The
// runtime must not invent which repositories "the other two" means.
var unresolvedReferencePhrases = []string{
	"the other two", "the other project", "the other projects",
	"the other repo", "the other repos", "the other repository",
	"the other repositories", "the remaining", "those projects",
	"those repos", "those repositories", "these projects", "these repos",
	"these repositories",
}

// buildGrounding derives the structured semantic contract from the user's own
// request. It runs after the completion contract's kind and targets are known.
func buildGrounding(text string, intent contract.IntentContract) *contract.IntentGrounding {
	grounding := &contract.IntentGrounding{
		Objective:      strings.TrimSpace(text),
		MutationIntent: intent.Kind == contract.ObjectiveMutation,
		Action:         contract.GroundingUnknown,
	}
	actions := groundingActions(text)
	if IsShellCommand(text) {
		// The command line is the action. Treating it as an actionless request
		// marked the execution as ungrounded observation and let a correct
		// command narrative be refused by the answer audit.
		actions = []contract.GroundingAction{contract.GroundingExecute}
	}
	// An execution directive can explicitly name a mutating control action
	// ("call tx commit", "call tx abort"). The completion contract stays
	// ObjectiveExecution because the requested deliverable is the observed
	// execution result, while the grounding must still admit the mutating
	// tool call those commands require.
	if hasGroundingAction(actions, contract.GroundingMutate) && !contract.NoMutationRequested(text) {
		grounding.MutationIntent = true
	}
	if len(actions) == 0 && grounding.MutationIntent {
		actions = append(actions, contract.GroundingMutate)
	}
	grounding.Actions = actions
	grounding.Action = primaryGroundingAction(actions, grounding.MutationIntent, intent.ConditionalMutation)

	grounding.Entities = groundingEntities(text, intent)
	grounding.Scope = groundingScope(text, grounding.Entities)
	grounding.Constraints = groundingConstraints(text)
	if !intent.ConditionalMutation && containsConstraint(grounding.Constraints, "no_mutation") {
		// A whole-change prohibition can contain a nested task description
		// naming mutation verbs ("the engineering agent should fix..."). Those
		// clauses describe work this session must not perform, so they cannot
		// ground a direct mutate action.
		filtered := actions[:0]
		for _, action := range actions {
			if action != contract.GroundingMutate {
				filtered = append(filtered, action)
			}
		}
		actions = filtered
		grounding.Actions = actions
		grounding.Action = primaryGroundingAction(actions, false, false)
	}
	if intent.ConditionalMutation {
		// "Investigate without changing anything; if the issue is confirmed,
		// fix it" scopes the no-change limit to the investigation phase. The
		// phase runs under ASK or FUZZ authority, so the gate already enforces
		// it; carrying it as a global task constraint would veto the later
		// BUILD branch the user explicitly requested.
		grounding.Constraints = withoutConstraints(grounding.Constraints, "no_mutation", "no_creation")
	}
	grounding.ExpectedOutcome = groundingOutcome(grounding)

	if grounding.Action == contract.GroundingUnknown {
		grounding.Ambiguities = append(grounding.Ambiguities, contract.Ambiguity{
			Kind:     "unknown_action",
			Detail:   "the request names no actionable verb",
			Material: true,
		})
		grounding.Assumptions = append(grounding.Assumptions, contract.Assumption{
			Text:  "the request expects a concrete action",
			Kind:  contract.AssumptionUnsupported,
			Basis: "the request contains no actionable verb",
		})
	}
	if unresolvedReference(text) {
		grounding.Ambiguities = append(grounding.Ambiguities, contract.Ambiguity{
			Kind:     "unresolved_reference",
			Detail:   "the request refers to entities it does not name",
			Material: true,
		})
	}
	// An unresolved alternative is a choice between two actionable approaches,
	// not any "vs"/"either" occurrence. A titled comparison ("success vs
	// optimality") or a one-word contrast is prose, not a decision left to the
	// user, and treating it as an ambiguity refuses a valid report.
	if _, _, ok := splitAlternatives(text); ok {
		grounding.Ambiguities = append(grounding.Ambiguities, contract.Ambiguity{
			Kind:     "unresolved_alternative",
			Detail:   "the request names competing approaches without choosing",
			Material: true,
		})
	}
	if len(grounding.Entities) > 0 {
		grounding.Assumptions = append(grounding.Assumptions, contract.Assumption{
			Text:  "the request names the preserved entities",
			Kind:  contract.AssumptionGrounded,
			Basis: "named explicitly in the request",
		})
	}
	if grounding.MutationIntent && len(intent.Targets) == 0 {
		grounding.Assumptions = append(grounding.Assumptions, contract.Assumption{
			Text:  "the requested object is a repository change area",
			Kind:  contract.AssumptionInferred,
			Basis: "the request asks for a change without naming a file",
		})
	}

	switch {
	case grounding.Action == contract.GroundingUnknown:
		grounding.Confidence = contract.GroundingConfidenceLow
	case grounding.HasMaterialAmbiguity():
		grounding.Confidence = contract.GroundingConfidenceMedium
	default:
		grounding.Confidence = contract.GroundingConfidenceHigh
	}
	return grounding
}

// groundingActions returns every action the request appears to ask for, in
// clause order, with duplicates removed.
//
// A clause that asks about an operation grounds READ, not the operation. The
// semantic contract must agree with the router here: if "does this update
// GitHub?" grounded MUTATE, semantic admission would consider a mutating call
// permitted under a question.
func groundingActions(text string) []contract.GroundingAction {
	request := stripPoliteness(normalizeRequest(text))
	if request == "" {
		return nil
	}
	var out []contract.GroundingAction
	add := func(action contract.GroundingAction) {
		for _, existing := range out {
			if existing == action {
				return
			}
		}
		out = append(out, action)
	}
	for _, entry := range requestClauses(request) {
		if negatedClause(entry.text) {
			// "Do not create it" constrains the request; it is not an action
			// the model should perform.
			continue
		}
		clauseText := stripNegatedTail(entry.text)
		if entry.asked {
			add(contract.GroundingRead)
			continue
		}
		if planAuthoringRequest(clauseText) {
			// "write a plan to proceed with fixes" is an informational
			// deliverable, not a repository change. Leaving it to the generic
			// mutation head marked Grounding.MutationIntent true while the
			// contract was informational, so preflight blocked the turn as a
			// contract conflict before any model request.
			add(contract.GroundingRead)
			continue
		}
		head := clauseHead(clauseText)
		switch {
		case instrumentalMutationClause(clauseText):
			add(contract.GroundingMutate)
		case clauseMutationHead(clauseText):
			add(contract.GroundingMutate)
		case !verificationObservationPhrase(clauseText) && containsPhrase(clauseText, mutationPhrases):
			add(contract.GroundingMutate)
		case !headMatches(readHeads, head) && clauseDesiresChange(clauseText):
			add(contract.GroundingMutate)
		case headMatches(investigateHeads, head), groundingInvestigateHeads[head],
			containsPhrase(clauseText, investigatePhrases):
			add(contract.GroundingInvestigate)
		case headMatches(executeHeads, head), containsPhrase(clauseText, executePhrases):
			add(contract.GroundingExecute)
			if contract.ImperativeActionRequested(clauseText) && groundingMutatingExecution(clauseText) {
				add(contract.GroundingMutate)
			}
		case headMatches(readHeads, head):
			add(contract.GroundingRead)
		}
	}
	if artifactLinkPlacement(text) {
		add(contract.GroundingMutate)
	}
	return out
}

// groundingMutatingExecution reports whether an execution clause names a
// transaction control action that writes or discards workspace state. The
// phrase is normalized so backticks around a command do not hide it.
func groundingMutatingExecution(clause string) bool {
	normalized := " " + normalizeRequest(clause) + " "
	for _, phrase := range []string{
		"tx commit", "tx abort", "tx rollback", "tx checkpoint", "tx begin",
		"tx run", "tx exec", "agent tx commit", "agent tx abort",
		"agent tx rollback", "agent tx checkpoint", "agent tx begin",
	} {
		if strings.Contains(normalized, " "+phrase+" ") {
			return true
		}
	}
	return false
}

// hasGroundingAction reports whether an action list contains action.
func hasGroundingAction(actions []contract.GroundingAction, action contract.GroundingAction) bool {
	for _, candidate := range actions {
		if candidate == action {
			return true
		}
	}
	return false
}

// negatedClause reports a clause that forbids an action rather than requesting
// one. The constraint is recorded separately; it must not become an action.
func negatedClause(clause string) bool {
	fields := strings.Fields(strings.ToLower(clause))
	if len(fields) == 0 {
		return false
	}
	switch fields[0] {
	case "do":
		return len(fields) > 1 && fields[1] == "not"
	case "don't", "dont", "never", "without":
		return true
	}
	return false
}

// stripNegatedTail removes a trailing prohibition from one clause so
// "tell me whether to create it, do not create it" does not carry the
// prohibition's verb into the action list.
func stripNegatedTail(clause string) string {
	lower := strings.ToLower(clause)
	cut := len(clause)
	for _, marker := range []string{" do not ", " don't ", " dont ", " never ", " without "} {
		if index := strings.Index(lower, marker); index >= 0 && index < cut {
			cut = index
		}
	}
	return strings.TrimSpace(clause[:cut])
}

// primaryGroundingAction chooses the action that governs the current phase. A
// mutation wins because it carries the strongest authority requirement; a
// compound request still keeps the other actions in Actions. A staged
// conditional mutation starts in investigation: the change is still grounded
// through Actions and MutationIntent, but it is not presented as the action to
// perform before the condition is evaluated.
func primaryGroundingAction(actions []contract.GroundingAction, mutation, staged bool) contract.GroundingAction {
	if mutation && !staged {
		return contract.GroundingMutate
	}
	if staged {
		for _, action := range actions {
			if action == contract.GroundingInvestigate {
				return action
			}
		}
		for _, action := range actions {
			if action == contract.GroundingRead {
				return action
			}
		}
		return contract.GroundingMutate
	}
	for _, action := range actions {
		if action == contract.GroundingMutate {
			// A non-mutation contract cannot select a direct mutation action;
			// the nested verb belongs to delegated work, not this turn.
			continue
		}
		if action == contract.GroundingInvestigate {
			return action
		}
	}
	for _, action := range actions {
		if action == contract.GroundingInvestigate {
			return action
		}
	}
	if len(actions) > 0 {
		return actions[0]
	}
	return contract.GroundingUnknown
}

// groundingEntities returns the named entities the request contains. It
// combines the contract's repository coordinates with explicitly listed
// projects; it never invents a project from a generic noun.
func groundingEntities(text string, intent contract.IntentContract) []contract.Entity {
	var out []contract.Entity
	seen := map[string]bool{}
	add := func(value string, kind contract.EntityKind, optional bool) {
		value = cleanEntity(value)
		if value == "" {
			return
		}
		key := strings.ToLower(value)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, contract.Entity{Value: value, Kind: kind, Optional: optional})
	}

	for _, target := range intent.Targets {
		switch target.Kind {
		case contract.TargetPath:
			add(target.Value, contract.EntityPath, false)
		case contract.TargetSymbol:
			add(target.Value, contract.EntitySymbol, false)
		case contract.TargetPackage:
			add(target.Value, contract.EntityPackage, false)
		case contract.TargetTechnology:
			add(target.Value, contract.EntityTechnology, false)
		case contract.TargetRepository:
			add(target.Value, contract.EntityRepository, false)
		case contract.TargetCommand:
			add(target.Value, contract.EntityCommand, false)
		case contract.TargetResource:
			add(target.Value, contract.EntityResource, false)
		}
	}

	// A concept fills the semantic gap only when the request names no explicit
	// coordinate. "Read order/checkout.go and explain the checkout flow" is a
	// path request; "understand how the order/checkout flow works" is a topic.
	if len(intent.Targets) == 0 {
		for _, value := range extractConceptTopics(text) {
			add(value, contract.EntityTopic, false)
		}
	}

	optional := conditionalRelevance(text)
	for _, value := range listedEntities(text) {
		add(value, contract.EntityProject, optional)
	}
	return out
}

// listedEntities extracts names from an explicit list construct.
func listedEntities(text string) []string {
	var lists []string
	for _, pattern := range []*regexp.Regexp{pluralListPattern, colonListPattern} {
		for _, match := range pattern.FindAllStringSubmatch(text, -1) {
			if len(match) > 1 {
				lists = append(lists, match[1])
			}
		}
	}
	if match := requestedListPattern.FindStringSubmatch(text); match != nil {
		// A requested object is only a list when it contains a coordinator and
		// no coordinated clause. "check k8s and opencode" is a list; "check
		// the API issue and update the documentation" is two clauses.
		if (listSeparatorPattern.MatchString(match[1]) || strings.Contains(match[1], ",")) &&
			!coordinatedClause(match[1]) {
			lists = append(lists, match[1])
		}
	}

	var out []string
	for _, list := range lists {
		for _, item := range splitEntityList(list) {
			// "files and lines you inspected" is a directive, not a list of
			// named entities. A relative pronoun or auxiliary verb makes the
			// item a clause; requiring the answer to preserve it as a project
			// name turns an instruction into an entity-loss review.
			if listItemIsClause(item) {
				continue
			}
			out = appendUnique(out, item)
		}
	}
	return out
}

// listItemIsClause reports a list item that is a relative clause rather than a
// name.
func listItemIsClause(item string) bool {
	for _, field := range strings.Fields(strings.ToLower(item)) {
		if listClauseWords[field] {
			return true
		}
	}
	return false
}

var listClauseWords = map[string]bool{
	"you": true, "we": true, "i": true, "they": true, "it": true,
	"that": true, "which": true, "who": true, "whom": true, "whose": true,
	"is": true, "are": true, "was": true, "were": true,
	"has": true, "have": true, "had": true,
	"can": true, "could": true, "should": true, "would": true, "will": true,
	"may": true, "might": true, "do": true, "does": true, "did": true,
	"inspected": true, "read": true, "named": true, "seen": true,
}

// coordinatedClause reports whether a captured object is really two clauses
// joined by a coordinator. The second clause beginning with a verb is the
// signal: "k8s and opencode" is a list, "the API issue and update ..." is not.
func coordinatedClause(value string) bool {
	parts := listSeparatorPattern.Split(value, -1)
	for i := 1; i < len(parts); i++ {
		words := strings.Fields(strings.TrimSpace(parts[i]))
		if len(words) == 0 {
			continue
		}
		if entityVerbHead(words[0]) {
			return true
		}
	}
	for _, part := range strings.Split(value, ",") {
		words := strings.Fields(strings.TrimSpace(part))
		if len(words) == 0 {
			continue
		}
		if entityVerbHead(words[0]) {
			return true
		}
	}
	return false
}

// entityVerbHead reports whether word heads a request clause rather than naming
// a thing. A coordinated phrase whose second part starts with a clause head is
// two objectives, not a list ("investigate the bottleneck and evaluate" does
// not name a project called "evaluate").
//
// The vocabulary is the router's own head sets plus analysis verbs the router
// does not classify. Keeping it derived prevents the drift that let "evaluate"
// become a required project entity while "fix" did not.
func entityVerbHead(word string) bool {
	word = strings.ToLower(strings.Trim(word, ".,;:!?\"'"))
	if word == "" {
		return false
	}
	return readHeads[word] || investigateHeads[word] || executeHeads[word] ||
		mutationHeads[word] || extractorHeads[word]
}

// extractorHeads are clause-leading words the entity extractor must reject as
// names but that no router head set contains: evaluation verbs ("evaluate",
// "assess") and the list-request verbs the router leaves unclassified ("use",
// "look", "work"). They begin a second objective, never a named thing.
var extractorHeads = map[string]bool{
	"evaluate": true, "assess": true, "measure": true, "profile": true,
	"audit": true, "determine": true, "identify": true, "quantify": true,
	"estimate": true, "calculate": true, "recommend": true, "suggest": true,
	"optimize": true, "optimise": true, "improve": true, "validate": true,
	"verify": true, "examine": true, "explore": true, "scan": true,
	"trace": true, "monitor": true, "look": true, "work": true, "use": true,
}

// listSeparatorPattern splits a list on its coordinator without depending on
// the user's casing.
var listSeparatorPattern = regexp.MustCompile(`(?i)\s+(?:and|&)\s+`)

// splitEntityList splits one list expression into validated entity names.
func splitEntityList(list string) []string {
	list = strings.TrimSpace(list)
	for _, suffix := range []string{
		" as additional projects", " as additional project",
		" as additional repos", " as additional repositories",
		" as well", " too", " also",
	} {
		if strings.HasSuffix(strings.ToLower(list), suffix) {
			list = strings.TrimSpace(list[:len(list)-len(suffix)])
		}
	}
	replaced := listSeparatorPattern.ReplaceAllString(list, ",")
	var out []string
	for _, item := range strings.Split(replaced, ",") {
		item = cleanEntity(item)
		if !validEntityName(item) {
			continue
		}
		out = append(out, item)
	}
	return out
}

// cleanEntity trims scaffolding without changing the user's wording.
func cleanEntity(value string) string {
	value = strings.TrimSpace(value)
	value = strings.Trim(value, "`'\"()[]{}")
	value = strings.Trim(value, " .,;:!?—–-")
	value = strings.Join(strings.Fields(value), " ")
	lower := strings.ToLower(value)
	for _, prefix := range []string{"the ", "a ", "an "} {
		if strings.HasPrefix(lower, prefix) {
			value = strings.TrimSpace(value[len(prefix):])
			lower = strings.ToLower(value)
			break
		}
	}
	for _, suffix := range []string{
		" too", " as well", " also", " if relevant", " if needed",
		" as additional projects", " as additional project",
		" as additional repos", " as additional repositories",
	} {
		if strings.HasSuffix(lower, suffix) {
			value = strings.TrimSpace(value[:len(value)-len(suffix)])
			lower = strings.ToLower(value)
		}
	}
	return value
}

// validEntityName rejects fragments that are not a named thing.
func validEntityName(value string) bool {
	if value == "" || len(value) > 64 {
		return false
	}
	words := strings.Fields(value)
	if len(words) == 0 || len(words) > 4 {
		return false
	}
	head := strings.ToLower(strings.Trim(words[0], ".,;:!?\"'"))
	if entityVerbHead(head) {
		return false
	}
	lower := strings.ToLower(value)
	if entityStopWords[lower] {
		return false
	}
	if strings.HasPrefix(lower, "other ") || strings.HasPrefix(lower, "remaining ") ||
		strings.HasPrefix(lower, "all ") || strings.HasPrefix(lower, "both ") ||
		strings.HasPrefix(lower, "some ") || strings.HasPrefix(lower, "any ") ||
		strings.HasPrefix(lower, "each ") || strings.HasPrefix(lower, "every ") ||
		strings.HasPrefix(lower, "this ") || strings.HasPrefix(lower, "that ") ||
		strings.HasPrefix(lower, "these ") || strings.HasPrefix(lower, "those ") ||
		strings.HasPrefix(lower, "our ") || strings.HasPrefix(lower, "your ") ||
		strings.HasPrefix(lower, "my ") {
		return false
	}
	// An entity must contain a letter or digit. Punctuation-only fragments
	// come from a malformed list and would poison completion.
	hasValue := false
	for _, r := range value {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			hasValue = true
			break
		}
	}
	return hasValue
}

// entityStopWords are generic list scaffolding, never a named entity.
var entityStopWords = map[string]bool{
	"project": true, "projects": true, "repo": true, "repos": true,
	"repository": true, "repositories": true, "service": true, "services": true,
	"module": true, "modules": true, "component": true, "components": true,
	"app": true, "apps": true, "application": true, "applications": true,
	"target": true, "targets": true, "them": true, "they": true, "it": true,
	"this": true, "that": true, "these": true, "those": true, "other": true,
	"additional": true, "current": true, "relevant": true, "same": true,
	"if": true, "use": true, "too": true, "also": true,
}

// groundingScope records the breadth the request establishes.
//
// A topic is repository context, not a named project scope. Promoting it to
// ScopeNamed would let a flow answer look like a claim about an external named
// entity set, which is a different contract.
func groundingScope(text string, entities []contract.Entity) contract.GroundingScope {
	scope := contract.GroundingScope{Kind: contract.ScopeUnknown}
	repository := false
	for _, entity := range entities {
		switch entity.Kind {
		case contract.EntityTopic, contract.EntitySymbol, contract.EntityPath,
			contract.EntityPackage, contract.EntityCommand, contract.EntityTechnology:
			// A code coordinate, package, command or technology is inside the
			// repository, not a named external scope. Promoting it made the
			// answer review treat "only this repository was inspected" as
			// narrowing the request's scope.
			continue
		case contract.EntityRepository:
			repository = true
		default:
			scope.Values = append(scope.Values, entity.Value)
		}
	}
	switch {
	case repository:
		scope.Kind = contract.ScopeRepository
	case len(scope.Values) > 0:
		scope.Kind = contract.ScopeNamed
	}
	normalized := " " + normalizeRequest(text) + " "
	for _, phrase := range []string{
		" this project ", " the project ", " this repository ", " the repository ",
		" this repo ", " the repo ", " this codebase ", " the codebase ",
		" this code ", " the code ", " this workspace ", " the workspace ",
	} {
		if strings.Contains(normalized, phrase) {
			if scope.Kind == contract.ScopeUnknown {
				scope.Kind = contract.ScopeRepository
			}
			break
		}
	}
	scope.Conditional = conditionalRelevance(text)
	return scope
}

// conditionalRelevance reports that the user made the named entities optional.
func conditionalRelevance(text string) bool {
	lower := strings.ToLower(text)
	for _, phrase := range []string{
		"if relevant", "if needed", "if applicable", "where relevant",
		"as needed", "use them if", "use it if", "only if",
	} {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	return false
}

// unresolvedReference reports a scope the request leaves unnamed.
func unresolvedReference(text string) bool {
	lower := strings.ToLower(text)
	for _, phrase := range unresolvedReferencePhrases {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	return false
}

// groundingConstraints extracts explicit limits the request states.
func groundingConstraints(text string) []string {
	normalized := " " + normalizeRequest(text) + " "
	var out []string
	add := func(key string, phrases ...string) {
		for _, phrase := range phrases {
			if strings.Contains(normalized, " "+phrase+" ") {
				out = appendUnique(out, key)
				return
			}
		}
	}
	if contract.NoMutationRequested(text) {
		out = appendUnique(out, "no_mutation")
	}
	// "Do not create a new task" is a continuity instruction, not a repository
	// limit. Only object-shaped creation limits become constraints.
	add("no_creation", "do not create it", "do not create the file",
		"do not create any file", "do not create files", "do not create new files")
	add("no_external", "do not use the web", "do not browse", "no external")
	return out
}

// containsConstraint reports whether a constraint key is present.
func containsConstraint(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

// withoutConstraints removes named constraints from a list, preserving order.
func withoutConstraints(values []string, drop ...string) []string {
	if len(values) == 0 {
		return values
	}
	removed := make(map[string]bool, len(drop))
	for _, key := range drop {
		removed[key] = true
	}
	out := values[:0]
	for _, value := range values {
		if !removed[value] {
			out = append(out, value)
		}
	}
	return out
}

// groundingOutcome states what a truthful completion would demonstrate.
func groundingOutcome(grounding *contract.IntentGrounding) string {
	switch {
	case grounding.Action == contract.GroundingInvestigate:
		return "an answer grounded in observed evidence, without a global negative conclusion"
	case grounding.MutationIntent:
		return "the named targets changed and a successful check followed"
	case grounding.Action == contract.GroundingExecute:
		return "the requested process reached a successful terminal state"
	case grounding.Action == contract.GroundingRead:
		return "an answer grounded in observed evidence that preserves the named entities"
	default:
		return "a clarification of the intended action, or an acknowledgement that preserves the named entities"
	}
}
