package workspace

import (
	"regexp"
	"strings"
	"unicode"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// Intent is the semantic capability a user request asks for.
//
// Intent is not grammar. A question can carry execution intent ("can you run
// the tests?") and an imperative can be informational ("tell me what this
// does"). The runtime classifies the requested capability, not the sentence
// form, because natural language does not encode authority reliably (§6).
type Intent string

// The three semantic intents.
const (
	// IntentRead asks to understand: inspect, explain, compare, summarise.
	IntentRead Intent = "read"
	// IntentExecute asks to change or run something: implement, fix, run.
	IntentExecute Intent = "execute"
	// IntentInvestigate asks to probe, reproduce, or challenge behaviour.
	IntentInvestigate Intent = "investigate"
)

// Handler returns the workspace whose semantics answer the intent.
//
// The mapping is the authority contract: READ is answered by ASK, INVESTIGATE
// by FUZZ, EXECUTE by BUILD. It is a lower bound, never a licence — Route
// decides whether the request's active workspace permits reaching it.
func (i Intent) Handler() Workspace {
	switch i {
	case IntentExecute:
		return Build
	case IntentInvestigate:
		return Fuzz
	default:
		return Ask
	}
}

// Strength is how much evidence supports a prediction.
//
// It is a level, not a probability: the classifier has no calibrated score, so
// a caller must never render it as a percentage (§4, I12). The levels are
// ordered, and the ordering is the policy's only confidence input.
type Strength string

// The evidence levels, weakest first.
const (
	// StrengthAmbiguous means no signal matched (the classifier fell back to
	// READ's safety default) or a rival intent matched with evidence at least
	// as strong as the winner. Neither is a licence to act.
	StrengthAmbiguous Strength = "ambiguous"
	// StrengthModerate means exactly one intent matched, through a
	// corroborating phrase rather than a leading verb.
	StrengthModerate Strength = "moderate"
	// StrengthStrong means the winning intent matched through the request's
	// leading verb, uncontested. It is the separation a transition proposal
	// requires (§7).
	StrengthStrong Strength = "strong"
)

// AtLeast reports whether s carries at least the evidence of floor. The levels
// are totally ordered (ambiguous < moderate < strong), so a policy can state
// its threshold explicitly and a test can pin it.
func (s Strength) AtLeast(floor Strength) bool {
	return strengthRank(s) >= strengthRank(floor)
}

// strengthRank orders the levels. An unknown strength is ambiguous: a value
// the policy cannot place must not clear a threshold.
func strengthRank(s Strength) int {
	switch s {
	case StrengthStrong:
		return 2
	case StrengthModerate:
		return 1
	}
	return 0
}

// Prediction is the classifier's full result for one request.
//
// It separates what the request appears to ask for (Intent) from how strongly
// the classifier believes it (Strength). The caller decides what to do with
// that; the classifier itself never changes authority and never routes (§5).
type Prediction struct {
	// Intent is the classified capability, identical to Classify's result.
	Intent Intent
	// Strength is the evidence behind Intent.
	Strength Strength
	// Competing is the strongest intent other than Intent that produced any
	// signal, or "" when none did. It is a weaker signal unless Strength is
	// StrengthAmbiguous, where it names the contest.
	Competing Intent
}

// evidence is the tier of a single matched signal.
type evidence int

const (
	evidenceNone evidence = iota
	// evidencePhrase is a whole-word phrase match anywhere in the request.
	evidencePhrase
	// evidenceHead is a match on the request's leading verb.
	evidenceHead
)

// Classify returns the intent a request asks for.
//
// It is deterministic and deliberately small: no model, no embeddings (§7).
// A leading question word resolves to READ first, so "why does this use
// run()?" is informational even though it contains an execution verb.
//
// Ambiguity resolves downward. A request the classifier cannot place becomes
// READ, the lowest-authority interpretation, so a misclassification can only
// reduce authority, never raise it (§17). An explicit investigative signal
// wins over an execution verb, because a request that asks for both
// ("reproduce and fix") is safer served by FUZZ than by BUILD.
func Classify(text string) Intent { return ClassifyPrediction(text).Intent }

// ClassifyPrediction returns the intent and the evidence behind it.
//
// The precedence is Classify's contract; this function only adds the strength
// of the signal that decided it. A leading verb counts as strong evidence, a
// corroborating phrase as moderate, and no match at all as ambiguous — the
// READ fallback is a safety default, not a reading of the request.
func ClassifyPrediction(text string) Prediction {
	// A command line is an execution request regardless of prose verb
	// vocabulary: its first token is a program, not a request head.
	if IsShellCommand(text) {
		return Prediction{Intent: IntentExecute, Strength: StrengthStrong}
	}
	request := stripPoliteness(normalizeRequest(text))
	if request == "" {
		return Prediction{Intent: IntentRead, Strength: StrengthAmbiguous}
	}
	clauses := requestClauses(request)

	// The evidence each intent actually has, independent of precedence.
	// A request is evaluated as a whole objective, not only by its first
	// verb: a leading read/discovery clause must not mask a later explicit
	// mutation clause ("check this project and write README.md"). Clause
	// heads are therefore considered for the mutation/investigation intents,
	// while a read signal is taken only from the leading clause so an
	// informational opener is not fabricated from a later noun phrase. The one
	// exception is a leading whole-change prohibition: it is a constraint, not
	// an objective, so a later explicit read verb is the requested effect (see
	// the NoMutationRequested branch below).
	read := evidenceNone
	if len(clauses) > 0 {
		head := clauseHead(clauses[0].text)
		switch {
		case interrogativeHeads[head]:
			// The request opens a question about an operation. Asking what
			// something does is a request to understand it.
			read = evidenceHead
		case headMatches(readHeads, head):
			read = evidenceHead
			if headMatches(ambiguousReadHeads, head) {
				read = evidencePhrase
			}
		case clauses[0].asked:
			// A first-person question frame ("I want to ask if ...") carries
			// no verb the classifier recognises, but it is still a question.
			read = evidencePhrase
		}
	}
	// A whole-change prohibition is a constraint, not the objective. When it
	// opens the request, a later read verb is the requested effect even if a
	// discourse word or a sentence boundary keeps it out of the head position
	// ("Actually don't change anything. Explain the architecture."). Without
	// this, the READ fallback left a request that explicitly forbids mutation
	// as an ambiguous BUILD turn instead of offering the ASK boundary.
	if read == evidenceNone && contract.NoMutationRequested(request) {
		if laterReadRequest(request) {
			read = evidenceHead
		}
	}
	// A later clause with an unambiguous read head can strengthen a leading
	// read signal. "Check this project and analyze what it is about" opens with
	// the ambiguous verb "check"; the later "analyze" clause is the objective's
	// verb and makes the prediction strong.
	//
	// It must not turn an investigative opener into a contested READ:
	// "investigate this project and analyze what it is about" asks for an
	// investigation whose deliverable is an explanation. Treating the
	// explanatory clause as a rival read objective made the prediction both
	// READ and ambiguous, so BUILD kept the turn and never handed off to FUZZ.
	leadingInvestigation := len(clauses) > 0 && clauseInvestigates(clauses[0].text)
	if leadingInvestigation {
		// "Analyze how ..." is both a read verb and an investigative
		// construction. The complement decides its effect, so it must not
		// leave a READ signal that contests its own investigation.
		read = evidenceNone
	}
	if !leadingInvestigation {
		for i, entry := range clauses {
			if i == 0 || entry.asked {
				continue
			}
			head := clauseHead(entry.text)
			if headMatches(readHeads, head) && !headMatches(ambiguousReadHeads, head) &&
				!headMatches(investigateHeads, head) && !headMatches(executeHeads, head) {
				read = evidenceHead
				break
			}
		}
	}
	investigateHead := false
	investigateVerb := false
	executeHead := false
	// executeClause records a mutation-bearing phrase in a later clause. A
	// read opener must not hide "inspect X and make sure Y": the phrase is the
	// only mutation signal in that clause, so a head-only rule would drop it.
	executeClause := false
	// Only clauses that request an effect can supply imperative evidence. A
	// verb inside a question describes what is being asked about, not what the
	// runtime must do; treating it as an imperative is what escalated
	// "does this update GitHub?" into BUILD authority.
	var requested []string
	for i, entry := range clauses {
		if entry.asked {
			continue
		}
		// Plan authoring names the plan as the deliverable, not a process to
		// run or a repository edit to apply. "write a plan to proceed with
		// fixes" otherwise carries the execute/mutate head "write", turning
		// an investigation-and-plan request into a mutation objective that
		// cannot complete without a repository change.
		if planAuthoringRequest(entry.text) {
			continue
		}
		token := clauseHead(entry.text)
		requested = append(requested, entry.text)
		// "…, using structural evidence" is a participial modifier of the
		// read request, not a second imperative. A leading "using npx …"
		// remains execute evidence because that clause is the objective.
		//
		// A leading participial form has the same meaning when it names an
		// evidence source: "Using read-only structural evidence, report the
		// callers…" asks for the report, not for a process. The classifier
		// used to read "using" as the gerund of "use" and force FUZZ before
		// the model saw the read-only request. Only an evidence-scoped,
		// execution-free clause is skipped; a command, server, or package
		// runner keeps the execute reading.
		if token == "using" && (i > 0 || participateUsingModifier(entry.text, len(clauses) > 1)) {
			continue
		}
		if useInstrumentModifier(entry.text, len(clauses) > 1) {
			continue
		}
		if clauseInvestigates(entry.text) {
			investigateHead = true
		}
		if clauseInvestigatesVerb(entry.text) {
			investigateVerb = true
		}
		if headMatches(executeHeads, token) && !attributiveParticipleHead(entry.text) {
			executeHead = true
		}
		if i > 0 && !headMatches(readHeads, token) && containsPhrase(entry.text, executePhrases) {
			executeClause = true
		}
		// A mutation signal in the leading clause is still the objective. A
		// desire frame ("I want it to …") has no imperative head, so without
		// this the eligible change would be read as the READ fallback and the
		// runtime would refuse to perform the change it was asked for.
		if clauseRequestsMutation(entry) {
			executeClause = true
		}
	}
	if visualMutationRequest(request) {
		// The verb and surface noun may sit in different comma-separated
		// clauses ("make the cards have a subtle, soft-edged appearance").
		executeClause = true
	}
	if artifactLinkPlacement(text) {
		executeClause = true
	}
	if planExecutionRequest(request) {
		executeClause = true
	}
	requestedText := strings.Join(requested, " ")
	investigate := phraseEvidence(investigateHead, containsPhrase(requestedText, investigatePhrases) || investigateVerb)
	execute := phraseEvidence(executeHead, containsPhrase(requestedText, executePhrases) || executeClause)

	// Precedence: investigate before execute (FUZZ is the lower authority
	// when a request asks for both); an explicit mutation clause overrides a
	// leading read/discovery clause, but a read opener still beats a merely
	// corroborating execution phrase; an unmatched request narrows to READ.
	winner := evidenceNone
	intent := IntentRead
	// Precedence combines the authority rules without a cycle: an explicit
	// mutation clause beats a leading read/discovery clause, but a mixed
	// investigate signal still lowers authority to FUZZ; a read opener with
	// no mutation clause keeps READ, even over an incidental investigative
	// phrase such as "edge case".
	switch {
	case executeHead:
		if investigate != evidenceNone {
			intent, winner = IntentInvestigate, investigate
		} else {
			intent, winner = IntentExecute, execute
		}
	case read != evidenceNone && !executeClause:
		intent, winner = IntentRead, read
	case executeClause:
		if investigate != evidenceNone {
			intent, winner = IntentInvestigate, investigate
		} else {
			intent, winner = IntentExecute, execute
		}
	case read != evidenceNone:
		intent, winner = IntentRead, read
	case investigate != evidenceNone:
		intent, winner = IntentInvestigate, investigate
	case execute != evidenceNone:
		intent, winner = IntentExecute, execute
	}

	// The strongest rival signal. A prediction is contested when a rival is
	// at least as strong as the winner, and a contested prediction is never
	// strong enough to justify asking about.
	competing := Intent("")
	rival := evidenceNone
	for _, candidate := range []Intent{IntentRead, IntentInvestigate, IntentExecute} {
		if candidate == intent {
			continue
		}
		tier := read
		switch candidate {
		case IntentInvestigate:
			tier = investigate
		case IntentExecute:
			tier = execute
		}
		if tier > rival {
			rival, competing = tier, candidate
		}
	}
	if rival == evidenceNone {
		competing = ""
	}

	// A read verb in the same request does not contest an explicit execution
	// clause: "check this project and create the missing files" asks for the
	// mutation, not for a decision between reading and executing it.
	decisiveMutation := intent == IntentExecute && (executeHead || executeClause) && competing == IntentRead

	// A leading investigative objective is the current phase, not a rival to
	// a later change: "investigate and fix the checkout failure" starts in
	// FUZZ and hands the confirmed change to BUILD. The reverse order
	// ("fix it and then try to break it") remains ambiguous because there the
	// leading objective is the change and the investigation may be its
	// verification.
	decisiveInvestigation := intent == IntentInvestigate && leadingInvestigation && winner == evidenceHead

	prediction := Prediction{Intent: intent, Competing: competing}
	switch {
	case winner == evidenceNone || (rival >= winner && !decisiveMutation && !decisiveInvestigation):
		prediction.Strength = StrengthAmbiguous
	case winner == evidenceHead:
		prediction.Strength = StrengthStrong
	default:
		prediction.Strength = StrengthModerate
	}
	return prediction
}

// phraseEvidence ranks a leading-verb match above a phrase match.
func phraseEvidence(head, phrase bool) evidence {
	if head {
		return evidenceHead
	}
	if phrase {
		return evidencePhrase
	}
	return evidenceNone
}

// Outcome is whether a turn may run under its handler authority.
type Outcome string

// Outcomes.
const (
	// Allow means the turn runs under the active workspace.
	Allow Outcome = "allow"
	// Require means the request needs an authority the active workspace does
	// not hold, so it must be refused until the user changes workspace
	// explicitly (§3, §18).
	Require Outcome = "require_authority"
)

// Route is the authority decision for one turn.
//
// The active workspace is the turn's authority. Intent can refuse an operation
// that exceeds ASK or FUZZ, but it cannot silently narrow BUILD into another
// workspace (§3, §11).
type Route struct {
	// Active is the session's authoritative workspace. A route never changes
	// it; only an explicit user switch does.
	Active Workspace
	// Intent is the classified request.
	Intent Intent
	// Outcome is whether the turn may run.
	Outcome Outcome
	// Required names the workspace the request needs when Outcome is Require.
	Required Workspace
}

// Allowed reports whether the turn may run.
func (r Route) Allowed() bool { return r.Outcome == Allow }

// Message is the user-facing explanation of a refused route.
func (r Route) Message() string {
	if r.Allowed() {
		return ""
	}
	if !r.Required.Valid() {
		return "no workspace authority is in force for this session"
	}
	return "this request needs " + r.Required.Label() +
		" authority; switch with /" + r.Required.String() + " and resend it"
}

// RouteTurn derives the authority decision for a request in the active
// workspace.
//
// The guard is capability-based, not intent-handler equality:
//
//	ACTIVE   REQUIREMENT                    RESULT
//	ASK      READ                           ASK (read-only)
//	ASK      EXECUTE / MUTATE               refused -> BUILD
//	ASK      INVESTIGATE                    refused -> FUZZ
//	BUILD    READ / EXECUTE / INVESTIGATE   BUILD
//	BUILD    MUTATE                         BUILD
//	FUZZ     READ / EXECUTE / INVESTIGATE   FUZZ
//	FUZZ     MUTATE                         refused -> BUILD
//
// BUILD may inspect and investigate; the transition policy decides whether a
// narrower workspace is a better surface. It may not mutate from FUZZ because
// the capability is absent, not because the intent handler differs. Workspace
// changes remain explicit or control-plane decisions; this guard only prevents
// an authority from performing work outside its contract.
func RouteTurn(active Workspace, text string) Route {
	return RouteRequirement(active, AnalyzeRequest(text))
}

// RouteRequirement is RouteTurn for a requirement already derived through the
// context-aware router. It validates the live authority against that one
// requirement instead of reclassifying the prompt with less context.
func RouteRequirement(active Workspace, requirement Requirement) Route {
	route := Route{Active: active, Intent: requirement.Intent, Outcome: Allow}
	if !active.Valid() {
		// An unresolved workspace is denied, never defaulted to one of the
		// three (see Workspace's doc comment).
		route.Outcome = Require
		return route
	}
	if requirement.Capability == CapabilityRead && requirement.Strength == StrengthAmbiguous {
		return route
	}
	switch active {
	case Ask:
		switch requirement.Capability {
		case CapabilityMutate, CapabilityExecute:
			route.Outcome, route.Required = Require, Build
		case CapabilityInvestigate:
			route.Outcome, route.Required = Require, Fuzz
		}
	case Fuzz:
		if requirement.Capability == CapabilityMutate {
			route.Outcome, route.Required = Require, Build
		}
	}
	return route
}

// IsConversationalAcknowledgement identifies short acknowledgements that are
// not workspace work. They can be answered within the selected workspace
// without routing the session into ASK.
func IsConversationalAcknowledgement(text string) bool {
	switch normalizeRequest(text) {
	case "hi", "hello", "hey", "good morning", "good afternoon", "good evening", "thanks", "thank you":
		return true
	default:
		return false
	}
}

// trimTrailingDirectives removes a discourse tail that adds urgency but no
// objective ("fix it now", "continue please"). Continuation vocabulary is a
// closed set, so without this the same request becomes a new task merely
// because the user appended a word. A bare directive is left intact: the
// helper never reduces a request to nothing.
func trimTrailingDirectives(request string) string {
	request = strings.TrimSpace(request)
	for {
		trimmed := request
		for _, suffix := range []string{
			" right now", " now", " please", " asap", " immediately",
		} {
			if strings.HasSuffix(request, suffix) {
				candidate := strings.TrimSpace(strings.TrimSuffix(request, suffix))
				if candidate != "" {
					trimmed = candidate
					break
				}
			}
		}
		if trimmed == request {
			return request
		}
		request = trimmed
	}
}

// IsContinuation reports whether a request explicitly continues work already
// in progress rather than stating a new objective.
//
// A continuation is task-local. It carries no new intent for the classifier to
// place, so treating it as the READ fallback would force a workspace change or
// refusal for a turn the active task already owns. This predicate is vocabulary,
// not a grant: the turn still runs under the current authority, and every action
// remains subject to the security gate.
func IsContinuation(text string) bool {
	normalized := trimTrailingDirectives(strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(text))), " "))
	switch normalized {
	case "continue", "continue.", "go on", "keep going", "resume", "resume.",
		"retry", "retry.", "try again", "finish", "finish it", "carry on",
		"verify", "verify the fix", "verify the change", "run the check",
		"run the verification", "run the tests", "run the test":
		return true
	}
	words := strings.Fields(normalized)
	if len(words) == 0 {
		return false
	}
	// A continuation verb is a request head, not an incidental word. "update my
	// resume" and "compare this with the previous task" are new objectives even
	// though they contain continuation vocabulary.
	switch strings.Trim(words[0], ".,!?;:") {
	case "continue", "continues", "resume", "resumes", "resuming",
		"retry", "retries", "retrying", "finish", "finishes", "finishing":
		return true
	}
	for _, phrase := range []string{"try again", "keep going", "go on", "carry on"} {
		if strings.HasPrefix(normalized, phrase) {
			return true
		}
	}
	return strings.Contains(normalized, "where we left off")
}

// IsTaskFollowUp reports whether a short request refers to the open task's own
// object rather than naming a new objective.
//
// It is narrower than continuation vocabulary. "Fix it" and "implement the
// fix" have no target of their own; they inherit the open task's result and
// evidence. "Fix the checkout bug" names a subject and is a new objective even
// if it is related. The predicate decides attachment only; it grants no
// authority, and the capability gate still evaluates every action.
func IsTaskFollowUp(text string) bool {
	normalized := stripPoliteness(normalizeRequest(text))
	if isTaskFollowUpCore(normalized) {
		return true
	}
	// A follow-up may append its own verification ("implement the fix and
	// verify it"). The head still refers to the open task's result; a named
	// subject ("fix the checkout bug and run tests") does not.
	for _, separator := range []string{" and ", " then "} {
		if index := strings.LastIndex(normalized, separator); index > 0 {
			if isTaskFollowUpCore(strings.TrimSpace(normalized[:index])) {
				return true
			}
		}
	}
	return false
}

// IsExecutionFollowUp reports whether a short request asks to perform the open
// task's execution again, rather than to check the task's result.
//
// "Run it" or "open it" after "run this project" is a new attempt at the
// action, not a verification of the old one. It must attach to an open
// execution task so the request is not refused as a new conflicting objective;
// a finished task does not own it, so the attempt starts fresh and must produce
// its own observation. The launch verbs matter because an execution task's
// deliverable may be a window, not a process.
func IsExecutionFollowUp(text string) bool {
	// An acknowledgement may prefix the imperative ("ok, open it"). Strip it
	// here rather than in politenessPrefixes: the general classifier reads the
	// head verb, and dropping "ok" there also dropped the head of a new
	// objective such as "ok, convert this project".
	normalized := normalizeRequest(text)
	for _, prefix := range []string{"ok", "okay", "alright"} {
		if normalized == prefix {
			return false
		}
		if strings.HasPrefix(normalized, prefix+" ") {
			normalized = strings.TrimSpace(normalized[len(prefix):])
			break
		}
	}
	normalized = strings.TrimSpace(strings.TrimPrefix(normalized, ", "))
	if normalized == "" {
		return false
	}
	switch stripPoliteness(trimTrailingDirectives(normalized)) {
	case "run it", "run this", "run that", "run it again", "run this again",
		"start it", "start this", "start that", "start it again",
		"launch it", "launch this", "launch that", "launch it again",
		"open it", "open this", "open that", "open it again", "open this again",
		"open the website", "open the site", "open the page", "open the app":
		return true
	default:
		return false
	}
}

// IsDepthFollowUp reports whether a bare request deepens the open task's
// own subject instead of naming a new objective.
//
// "More info" after an informational answer asks for more of the same
// understanding: routing it as a new objective archives the live task with
// its facts and starts an empty one, which repeats the investigation the
// user asked to extend. The vocabulary is deliberately bare — a request that
// names any subject ("more info about the auth flow") states a new objective
// and builds its own contract. Like the other follow-up predicates this
// decides attachment only; it grants no authority, and the gate still
// admits every tool.
func IsDepthFollowUp(text string) bool {
	switch normalizeRequest(text) {
	case "more", "more info", "more information", "more detail", "more details",
		"tell me more", "go deeper", "dig deeper", "elaborate", "elaborate on that",
		"expand on that", "say more", "keep explaining", "continue explaining":
		return true
	default:
		return false
	}
}

// isTaskFollowUpCore reports a short request whose object is the open task's
// own result.
func isTaskFollowUpCore(normalized string) bool {
	normalized = trimTrailingDirectives(normalized)
	switch normalized {
	case "do it", "go ahead", "proceed", "make it so",
		"fix it", "fix this", "fix that", "fix the issue", "fix the bug",
		"fix the failure", "fix the problem", "resolve it", "resolve the issue",
		"implement it", "implement that", "implement the fix", "apply it",
		"apply the fix", "make the change", "make the fix", "correct it",
		"patch it", "reproduce it", "reproduce that", "investigate it",
		"verify it", "verify the fix", "verify the change", "check it",
		"check the fix", "test it", "address it",
		// A rework follow-up refers to the open task's own object. It is a
		// continuation of a task that owns a result, never a licence to
		// reinterpret an informational task as a mutation one.
		"redesign it", "redesign this", "redesign that",
		"rework it", "revamp it", "restyle it", "redo it",
		"overhaul it", "modernize it", "modernise it":
		return true
	}
	return false
}

// IsVerificationContradiction reports whether the user reports observed
// behavior that contradicts previously verified work.
//
// It is a continuation classifier, not a truth judgement: it recognizes the
// shape of a correction ("it does not move", "still broken", "not fixed") so
// the task layer can record an explicit verification conflict and investigate
// the reported behavior instead of silently restarting discovery. The caller
// must still establish that an open task owns a current verification; outside
// that context this vocabulary is an ordinary new request.
func IsVerificationContradiction(text string) bool {
	normalized := normalizeRequest(text)
	if normalized == "" {
		return false
	}
	for _, pattern := range verificationContradictionPatterns {
		if pattern.MatchString(normalized) {
			return true
		}
	}
	return stateContradiction(normalized)
}

// persistenceContradictionPattern names a copula carrying a persistence or
// negation marker: "is still …", "looks not …", "remains no longer …".
//
// It is a semantic shape, not a subject list. The request reports the current
// state of an existing result ("it is still asymmetrical", "the layout is not
// centered") rather than naming a new objective. The caller has already
// established that an open task owns a current result, so the report is a
// correction of that result.
var persistenceContradictionPattern = regexp.MustCompile(
	`(?i)\b(?:(?:is|are|was|were|looks?|seems?|feels?|remains?|stays?|` +
		`it's|that's)\s+(?:still|not|never|no\s+longer)|` +
		`(?:isn't|aren't|wasn't|weren't))\b`)

// negativeStatePattern names an explicit negation. A negated state is a
// contradiction report even when the sentence also contains a positive word
// ("still not working").
var negativeStatePattern = regexp.MustCompile(
	`(?i)\b(?:not|never|no\s+longer|wrong|incorrect|broken|off)\b`)

// positiveStatePattern names a state that is itself the desired outcome. A
// persistence marker on it reports success ("the server is still running"),
// not a contradiction.
var positiveStatePattern = regexp.MustCompile(
	`(?i)\b(?:running|up|ready|live|serving|working|passing|green|fixed|correct|` +
		`aligned|centered|symmetric(?:al|ally)?)\b`)

// stateContradiction reports a clause that states the existing result is still
// or no longer in the condition the previous work established.
//
// A question is not a report; a positive persisted state ("is still running")
// is an observation, not a dispute. The clause boundary matters: a later clause
// may name a new subject, and only the clause carrying the copula is judged.
func stateContradiction(normalized string) bool {
	for _, entry := range requestClauses(normalized) {
		if entry.asked {
			continue
		}
		loc := persistenceContradictionPattern.FindStringIndex(entry.text)
		// A fragment beginning with the copula ("is not a bug") is not a state
		// report about an existing result; it needs a subject.
		if loc == nil || loc[0] == 0 {
			continue
		}
		if negativeStatePattern.MatchString(entry.text) {
			return true
		}
		if !positiveStatePattern.MatchString(entry.text) {
			return true
		}
	}
	return false
}

var verificationContradictionPatterns = []*regexp.Regexp{
	// A negated behavior verb: "doesn't move", "is not scrolling", "still
	// doesn't loop". The bounded gap allows a subject or adverb between the
	// auxiliary and verb but not an unrelated clause.
	regexp.MustCompile(`(?i)\b(?:does not|doesn't|is not|isn't|not|never|no longer|still does not|still doesn't|still is not|still isn't)\s+(?:[a-z0-9_'-]+\s+){0,4}(?:work|works|working|move|moves|moving|scroll|scrolls|scrolling|loop|loops|looping|animat(?:e|es|ed|ing|ion|ions)|slide(?:s|d|ing)?|show|shows|showing|shown|display|displays|displaying|displayed|render|renders|rendering|rendered|play|plays|playing|appear|appears|appearing|load|loads|loading|loaded|respond|responds|responding|update|updates|updating|changed|changes|change|fix|fixed|fixes)\b`),
	// A short verdict rather than a negated verb phrase.
	regexp.MustCompile(`(?i)\b(?:still broken|not fixed|isn't fixed|is not fixed|no movement|no motion|no change|nothing (?:happens|happened|changed|changes|moves|moved)|wrong direction|wrong way|backwards|opposite direction)\b`),
	// "but ... doesn't ..." is the recorded correction shape; the negated verb
	// pattern above already covers it, while this catches a bare report after
	// a claim.
	regexp.MustCompile(`(?i)\b(?:you said|it says|claimed)\b[^.]{0,120}\b(?:but|yet|however)\b`),
}

// IsVerificationContinuation reports whether a request asks whether work
// already in progress now holds, rather than naming a new subject to inspect.
//
// It is the natural-language companion to IsContinuation: "check whether the
// fix worked" refers to the existing change, while "check the authentication
// flow" names a new READ request. That distinction needs both a check/question
// cue and a reference to the result of existing work; either half alone is not
// enough. Like IsContinuation this is vocabulary, not authority: the caller
// still decides whether an open task owns the turn, and the gate still admits
// every tool.
func IsVerificationContinuation(text string) bool {
	// Verification wording inside a new mutation request is part of that
	// objective, not a continuation of the old one. "implement the fix and
	// verify it" must still route as BUILD work requiring approval. A pure
	// check/run request is allowed: "run the verification" names the existing
	// contract, not a new change.
	if RequestsMutation(text) {
		return false
	}
	normalized := normalizeRequest(text)
	if normalized == "" {
		return false
	}
	// The check and the reference must be in the same clause. A pronoun in a
	// later clause can refer to a new subject the request named, not to the
	// task's result: in "check this project and analyze what it is about", the
	// check has no result reference and "it" belongs to the new analysis.
	for _, entry := range requestClauses(normalized) {
		if !hasExistingResultReference(entry.text) {
			continue
		}
		if hasVerificationAction(entry.text) {
			return true
		}
		if hasOutcomeQuestion(entry.text) && hasOutcomeWord(entry.text) {
			return true
		}
	}
	return false
}

// hasVerificationAction reports an explicit check request.
//
// Launch verbs are deliberately absent. "Run it" asks to execute the task's
// object again; treating it as verification let a finished task answer
// "already proven" instead of running, and made a new execution request
// indistinguishable from a check of old work. A question about whether it is
// running is still verification: hasOutcomeWord names that state, and
// hasOutcomeQuestion supplies the question frame.
func hasVerificationAction(normalized string) bool {
	padded := " " + normalized + " "
	for _, phrase := range []string{
		"check", "checks", "checking", "recheck", "re check",
		"verify", "verifies", "verifying", "verification",
		"confirm", "confirms", "confirming", "validate", "validates", "validating",
		"test", "retest", "re test",
		"see", "prove", "proves",
	} {
		if strings.Contains(padded, " "+phrase+" ") {
			return true
		}
	}
	return false
}

// hasOutcomeQuestion reports a yes/no question about the result of work.
func hasOutcomeQuestion(normalized string) bool {
	words := strings.Fields(normalized)
	if len(words) == 0 {
		return false
	}
	switch strings.Trim(words[0], ".,!?;:") {
	case "did", "does", "do", "is", "are", "was", "were", "has", "have",
		"can", "could", "should", "will", "would":
		return true
	}
	return false
}

// hasOutcomeWord reports language that names a result state rather than a new
// subject. It is used only with a question head, so "are the tests flaky?"
// stays a new investigation while "are the tests passing?" is verification.
func hasOutcomeWord(normalized string) bool {
	padded := " " + normalized + " "
	for _, phrase := range []string{
		"work", "works", "worked", "working",
		"fix", "fixed", "fixes", "change", "changed", "changes",
		"pass", "passes", "passed", "passing", "green",
		"running", "listening",
		"fail", "fails", "failed", "failing",
		"compile", "compiles", "compiled", "build", "builds", "built",
		"succeed", "succeeds", "succeeded", "success", "successful",
		"done", "landed", "ready", "proven",
	} {
		if strings.Contains(padded, " "+phrase+" ") {
			return true
		}
	}
	return false
}

// hasExistingResultReference reports a reference to work already in progress:
// an anaphor ("it", "that") or the generic outcome of a task ("the fix", "the
// change", "the tests"). A new named subject does not qualify.
func hasExistingResultReference(normalized string) bool {
	padded := " " + normalized + " "
	for _, phrase := range []string{
		"it", "the fix", "this fix", "that fix",
		"the change", "this change", "that change", "the changes", "these changes",
		"the work", "this work", "that work",
		"the task", "this task", "that task",
		"the test", "the tests", "this test", "these tests",
		"the test suite", "the suite", "the build", "this build",
		"the verification", "the check", "the result", "the results",
		"the outcome", "tests", "verification",
	} {
		if strings.Contains(padded, " "+phrase+" ") {
			return true
		}
	}
	return false
}

// sentenceBoundaryPattern matches terminal punctuation followed by space.
// It is applied before normalization so a new sentence starts a new clause.
var sentenceBoundaryPattern = regexp.MustCompile(`\.[ \t]+`)

// normalizeRequest lowercases a request and collapses every run of
// non-word characters to a single space, so phrase matching is not defeated
// by trailing punctuation, code syntax, or doubled whitespace.
func normalizeRequest(text string) string {
	// A sentence boundary is a clause boundary. Dropping it merged "Run go
	// test to reproduce" into the preceding declarative sentence; the clause
	// head became the article "a", the execution verb was never seen, and an
	// explicit FUZZ reproduction was narrowed to ASK. Split first, then keep
	// the existing comma tokenizer. A period inside a filename or version is
	// not followed by whitespace, so it survives as one token.
	text = sentenceBoundaryPattern.ReplaceAllString(text, " , ")
	var b strings.Builder
	b.Grow(len(text))
	space := false
	for _, r := range strings.ToLower(text) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			b.WriteRune(r)
			space = false
			continue
		}
		if r == '\'' && !space {
			// Keep an intra-word apostrophe so "what's" stays one token.
			b.WriteRune(r)
			continue
		}
		if r == ',' {
			// A comma is a clause boundary, not decoration. Keeping it as a
			// token is what lets "check the project, write README.md" expose
			// the mutation clause instead of collapsing both objectives into
			// one read-headed sentence.
			b.WriteString(" , ")
			space = true
			continue
		}
		if !space {
			b.WriteByte(' ')
			space = true
		}
	}
	return strings.TrimSpace(b.String())
}

// stripPoliteness removes leading request wrappers so the first token is the
// verb that carries the intent ("can you run the tests" → "run the tests").
// It strips repeatedly, because wrappers stack ("please can you ...").
func stripPoliteness(request string) string {
	for {
		// normalizeRequest turns a comma into its own clause token. A
		// discourse opener ("ok, proceed to ...") leaves that separator at the
		// front after the opener is stripped, so remove it before matching the
		// next wrapper.
		stripped := strings.TrimSpace(strings.TrimLeft(request, ", "))
		for _, prefix := range politenessPrefixes {
			if strings.HasPrefix(stripped, prefix+" ") {
				stripped = strings.TrimSpace(strings.TrimLeft(stripped[len(prefix)+1:], ", "))
				break
			}
		}
		if stripped == request {
			return request
		}
		request = stripped
	}
}

// containsPhrase reports whether phrase occurs in text as a whole word
// sequence. Text and phrase are already normalized to space-separated words.
func containsPhrase(text string, phrases []string) bool {
	padded := " " + text + " "
	for _, phrase := range phrases {
		if strings.Contains(padded, " "+phrase+" ") {
			return true
		}
	}
	return false
}

// politenessPrefixes are request wrappers stripped before classification.
//
// The question frames ("I want to ask", "I'd like to know") are wrappers too:
// stripping them leaves the complement clause that carries the actual question,
// so its interrogative head decides the effect. They never remove a request.
var politenessPrefixes = []string{
	"can you", "could you", "would you", "will you", "please",
	"i want you to", "i'd like you to", "i would like you to",
	"i need you to", "go ahead and", "help me",
	"i want to ask", "i'd like to ask", "i would like to ask",
	"i want to know", "i'd like to know", "i would like to know",
	"i'm asking", "i am asking", "i was wondering", "i'm wondering", "i wonder",
	"ok", "okay", "alright", "sure",
	"go ahead", "proceed to", "proceed and", "continue to", "continue and",
	"now", "then",
}

// readHeads are leading tokens that mark an informational request. Over-
// including here is safe: a false READ only narrows authority.
var readHeads = map[string]bool{
	"what": true, "what's": true, "whats": true,
	"why": true, "why's": true,
	"how": true, "how's": true,
	"explain": true, "describe": true, "summarize": true, "summarise": true,
	"summary": true, "compare": true, "comparison": true,
	"show": true, "list": true, "where": true, "where's": true,
	"when": true, "which": true, "who": true, "who's": true, "whose": true,
	"is": true, "are": true, "was": true, "were": true,
	"does": true, "did": true, "can": true, "could": true,
	"would": true, "should": true, "will": true,
	"tell": true, "walk": true, "define": true, "clarify": true,
	"outline": true, "review": true, "analyze": true, "analyse": true,
	"inspect": true, "check": true, "discuss": true, "elaborate": true,
	"understand": true, "read": true, "give": true, "help": true,
	// "Trace the request flow" asks for an account of existing structure, not
	// for a reproduction or a probe. Treating it as investigation refused a
	// pure read under ASK and forced a workspace switch.
	"trace":    true,
	"explicar": true, "expliquer": true, "erklären": true,
	"leer": true, "lire": true, "lesen": true, "leggi": true,
	"analizar": true, "analyser": true, "revisar": true, "réviser": true,
}

// ambiguousReadHeads are verbs whose meaning depends on whether the user
// wants an explanation, an investigation, or an action. They are useful
// signals, but not enough to silently choose a narrower workspace.
var ambiguousReadHeads = map[string]bool{
	"check": true, "inspect": true, "review": true,
}

// readRequestWords are explicit read verbs and question words that can name
// the objective after a leading whole-change prohibition. The set is narrower
// than readHeads: auxiliaries and generic nouns ("is", "can", "build") would
// make an ordinary statement look like a request for understanding.
var readRequestWords = map[string]bool{
	"what": true, "what's": true, "whats": true,
	"why": true, "how": true, "where": true, "when": true, "which": true,
	"who": true, "whose": true,
	"explain": true, "describe": true, "summarize": true, "summarise": true,
	"compare": true, "outline": true, "tell": true, "walk": true,
	"define": true, "clarify": true, "show": true, "list": true,
	"review": true, "analyze": true, "analyse": true, "inspect": true,
	"examine": true, "discuss": true, "elaborate": true, "explore": true,
	"read": true, "check": true,
}

// laterReadRequest reports whether the request contains a read-request word
// anywhere after its leading constraint.
func laterReadRequest(request string) bool {
	for _, token := range strings.Fields(request) {
		token = strings.Trim(token, ".,!?;:'\"")
		if headMatches(readRequestWords, token) {
			return true
		}
	}
	return false
}

// investigateHeads are leading verbs that ask to probe, trace, or reproduce
// rather than to understand or to change. They map to FUZZ semantics.
var investigateHeads = map[string]bool{
	"reproduce": true, "repro": true, "probe": true, "fuzz": true,
	"stress": true, "benchmark": true, "challenge": true, "break": true,
	"test": true, "attack": true, "exploit": true,
	// Diagnostic and discovery verbs. "Investigate why this fails" asks for
	// exploration, not for a repository change; mapping it to READ would let
	// the runtime answer from configuration without ever observing the
	// failure. "Explore" asks for the same active evidence gathering rather
	// than a summary of what is already known. "Trace" is deliberately not
	// here: tracing a flow is a read of existing structure.
	"investigate": true, "diagnose": true, "troubleshoot": true,
	"explore": true,
}

// investigativeHeadPhrases open a clause with an inquiry whose object is a
// cause, relation, or unknown rather than a summary. They are head evidence,
// not corroborating phrases: "analyze how this subsystem is connected" asks for
// active investigation, while "analyze what this project is about" asks for an
// explanation. The distinction is the complement, not the verb alone.
var investigativeHeadPhrases = []string{
	"find why", "find where", "find how", "find whether",
	"analyze how", "analyse how", "analyze why", "analyse why",
	"analyze where", "analyse where", "analyze whether", "analyse whether",
}

// participateUsingModifier reports whether a leading "using …" clause is a
// participial modifier rather than an execution objective.
//
// The rule is deliberately narrow: the clause must name an evidence or
// analysis source and must not name a command, package runner, server, or
// executable. "Using npx live-server" stays an execution objective; "Using
// read-only structural evidence" describes how the following report is
// produced. A one-clause request has no following objective, so it is not a
// modifier.
func participateUsingModifier(clause string, hasFollowing bool) bool {
	if !hasFollowing {
		return false
	}
	return namesEvidenceSource(clause) && !namesRuntimeAction(clause)
}

// useInstrumentModifier reports whether an imperative "use <source>" clause is
// an instrument for a following request rather than the execution objective.
//
// "Use the repository structure inventory to survey this project" names a
// read capability and asks for understanding; "use npx live-server test this
// project" names a runtime and stays execution. The clause must name an
// evidence or inventory source and must not name a command, package runner,
// server, or executable.
func useInstrumentModifier(clause string, hasFollowing bool) bool {
	if !hasFollowing || clauseHead(clause) != "use" {
		return false
	}
	return namesEvidenceSource(clause) && !namesRuntimeAction(clause)
}

func namesEvidenceSource(clause string) bool {
	lower := strings.ToLower(clause)
	return containsAnyWord(lower,
		"read-only", "read only", "structural evidence", "source evidence",
		"static evidence", "the evidence", "existing evidence", "analysis",
		"inspection", "the inventory", "inventory", "the snapshot", "snapshot",
		"the index", "structure")
}

func namesRuntimeAction(clause string) bool {
	lower := strings.ToLower(clause)
	for _, marker := range []string{
		"npx", "npm ", "pnpm ", "yarn ", "bun ", "live-server", "live server",
		"dev server", "server", "docker", "make ", "go run", "go test",
		"python", "node ", "curl", "bash", "sh ", "command", "exec",
		"subprocess", "serve ", "launch", "start ",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// containsAnyWord reports whether text contains one of the markers.
func containsAnyWord(text string, markers ...string) bool {
	for _, marker := range markers {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

// clauseInvestigates reports whether a clause opens with an investigative
// objective. The head verb and the head construction are separate from the
// corroborating phrase set so a later read clause cannot make a leading
// investigation ambiguous.
func clauseInvestigates(clause string) bool {
	head := clauseHead(clause)
	// A plural head is a noun or a third-person verb, not an imperative
	// request. "Run the build and tests. Verify the live page" was split so
	// the object "tests" became the next clause head; matching it as the verb
	// "test" routed a BUILD request to FUZZ. The singular imperative form
	// ("test the parser") still matches.
	if pluralHeadForm(investigateHeads, head) {
		return false
	}
	if headMatches(investigateHeads, head) {
		return true
	}
	for _, phrase := range investigativeHeadPhrases {
		if clause == phrase || strings.HasPrefix(clause, phrase+" ") {
			return true
		}
	}
	return false
}

// clauseInvestigatesVerb reports an investigative verb used mid-clause with
// an object ("look at this and investigate the failure"). A determiner before
// the word marks the noun use ("the investigate tool"), which is not a request
// to investigate. The leading-verb path is clauseInvestigates; this helper only
// adds the corroborating phrase evidence a later clause carries.
func clauseInvestigatesVerb(clause string) bool {
	tokens := strings.Fields(clause)
	for i := 1; i < len(tokens); i++ {
		token := strings.Trim(tokens[i], ",;:!?")
		if token != "investigate" && token != "investigating" {
			continue
		}
		previous := strings.Trim(tokens[i-1], ",;:!?")
		switch previous {
		case "the", "a", "an", "this", "that", "these", "those",
			"our", "your", "my", "their", "its", "his", "her":
			continue
		}
		return true
	}
	return false
}

// pluralHeadForm reports whether token is the plural form of a head in heads.
// The inflector adds "s" and "es"; a pronoun-free imperative request uses the
// singular, so a plural match is a noun or third-person form.
func pluralHeadForm(heads map[string]bool, token string) bool {
	for head := range heads {
		if token == head+"s" || token == head+"es" {
			return true
		}
	}
	return false
}

// executeHeads are leading verbs that ask for a change or a run. They map to
// BUILD semantics.
var executeHeads = map[string]bool{
	"implement": true, "fix": true, "modify": true, "change": true,
	"support": true, "refactor": true, "restructure": true, "create": true, "add": true,
	"remove": true, "delete": true, "rename": true, "move": true, "split": true,
	"apply": true, "run": true, "execute": true, "call": true, "invoke": true, "abort": true, "write": true,
	"patch": true, "edit": true, "update": true, "upgrade": true,
	"build": true, "rebuild": true, "install": true, "uninstall": true,
	"migrate": true, "commit": true, "revert": true, "replace": true,
	"introduce": true, "generate": true, "rewrite": true, "drop": true,
	"merge": true, "publish": true, "deploy": true, "bump": true,
	"wire": true, "format": true, "lint": true, "configure": true,
	"enable": true, "disable": true, "reset": true, "clean": true,
	"init": true, "initialize": true, "bootstrap": true, "scaffold": true,
	"vendor": true, "pin": true, "port": true, "convert": true,
	"seed": true, "compile": true, "bundle": true, "connect": true,
	"disconnect": true, "set": true, "tidy": true, "ensure": true,
	"organize": true, "organise": true,
	// Layout changes name the desired geometry. They are changes, not
	// questions about it.
	"limit": true, "constrain": true, "align": true,
	// Running a service is execution, not understanding. "use", "serve",
	// "start", and "launch" are how a request names a long-running capability
	// ("use npx live-server test this project"); without them the classifier
	// fallback made the turn read-only, so the exact action the user asked for
	// was refused before the model could propose it.
	"use": true, "serve": true, "start": true, "launch": true,
	"spin": true, "boot": true, "host": true,
	// Rework verbs ask to make an existing object over. They carry a change,
	// not a request to describe one: "redesign it" after a design turn is the
	// implementation follow-up, and classifying it as the READ fallback let
	// the runtime answer with another plan and prove an informational contract
	// the user never asked for.
	"redesign": true, "rework": true, "revamp": true, "restyle": true,
	"redo": true, "overhaul": true, "modernize": true, "modernise": true,
	"redraw": true, "reimplement": true, "rearchitect": true,
	// Common imperative verbs in widely used non-English/mixed prompts. They
	// are routing evidence only; authority still comes from the live gate.
	"crear": true, "créer": true, "cree": true, "crée": true, "crea": true,
	"erstelle": true, "erstellen": true, "criar": true,
	"construir": true, "construire": true, "bauen": true, "costruire": true,
	"escribir": true, "écrire": true, "schreiben": true, "scrivere": true,
	"modifier": true, "modificar": true, "modifie": true, "modifica": true,
	"cambiar": true, "changer": true, "ändern": true, "cambia": true,
	"diviser": true, "dividir": true, "teilen": true, "dividere": true,
	"corriger": true, "arreglar": true, "corregir": true, "réparer": true,
	"exécuter": true, "ejecutar": true, "ausführen": true, "eseguire": true,
	"ajouter": true, "añadir": true, "hinzufügen": true, "aggiungere": true,
	"supprimer": true, "eliminar": true, "entfernen": true, "rimuovere": true,
	"actualiser": true, "actualizar": true, "aktualisieren": true, "aggiornare": true,
	// Sizing verbs in the same Latin-script languages.
	"agrandir": true, "redimensionner": true, "élargir": true, "elargir": true, "réduire": true, "reduire": true,
	"ampliar": true, "redimensionar": true, "ensanchar": true, "reducir": true,
	"vergrößern": true, "vergroessern": true, "verkleinern": true, "erweitern": true, "anpassen": true,
	"ingrandire": true, "ridimensionare": true, "allargare": true, "ridurre": true,
	"agrandis": true, "redimensionne": true, "élargis": true, "elargis": true, "réduis": true,
	"amplía": true, "amplia": true, "redimensiona": true, "ensancha": true,
	"vergrößere": true, "vergroessere": true, "verkleinere": true, "erweitere": true,
	"ingrandisci": true, "ridimensiona": true, "allarga": true, "riduci": true,
}

// investigatePhrases are multi-word investigative signals that may appear
// anywhere in a non-question request ("the tests fail, try to reproduce it").
var investigatePhrases = []string{
	"try to break", "try breaking", "attempt to break",
	"try to reproduce", "attempt to reproduce", "reproduce the", "reproduces the",
	"find bugs", "find a bug", "find the bug",
	"dangerous bug", "dangerous bugs",
	"find edge cases", "find the edge cases", "find failure modes",
	"edge case", "edge cases", "corner case", "corner cases",
	"failure mode", "failure modes",
	"stress test", "stress testing", "race condition", "race conditions",
	"race detector", "malformed input", "invalid input", "fuzz test",
	"make it fail", "make it crash", "make it panic",
	"see if it breaks", "see if it fails", "see if it crashes", "see if it panics",
	"break the", "break this", "breaks the", "challenge the", "probe the",
	"benchmark the", "security review", "threat model",
	"exploit", "vulnerability", "vulnerabilities", "hardening",
}

// executePhrases are multi-word execution signals that may appear anywhere in
// a non-question request. They are narrower than the leading verbs so an
// informational sentence that merely names an action is not promoted.
var executePhrases = []string{
	"run the tests", "run the test", "run tests", "run the suite",
	"call the", "invoke the", "abort the", "execute the", "run the tx", "tx commit", "tx abort",
	"run the build", "run the command", "run it", "run this", "run them",
	"fix it", "fix this", "fix that", "fix the", "fix a", "fix my",
	"implement the", "implement a", "implement it", "implement this",
	"refactor the", "refactor this",
	"add a", "add the", "add it", "add support", "support for",
	"remove the", "remove it", "delete the", "delete it",
	"rename the", "move the", "apply the", "apply it", "apply this",
	"write the", "write a", "write it", "create a", "create the", "create it",
	"update the", "update it", "change the", "change it", "change this",
	"make the change", "make the fix", "make it work",
	"commit the", "revert the", "replace the", "replace it", "patch the",
	"bump the", "compile the", "build the", "install the", "migrate the",
	"make sure", "tidy up", "clean up",
	// Long-running service requests are execution even when the head token is
	// a generic connective ("please use live-server and check the page").
	"use the server", "use live-server", "use npx", "serve the", "serve this",
	"start the server", "start the dev server", "start the development server",
	"start the app", "start the application", "start it", "launch the",
	"launch this", "launch it", "spin up", "boot the",
	// A layout request often wraps the change in "I want to ...", so the head
	// token is not a verb. These phrases keep the change visible without
	// promoting a question, which the clause model already filters.
	"limit the", "limit this", "limit it",
	"constrain the", "constrain this", "constrain it",
	"align the", "align this", "align it",
	// An anaphoric sizing clause ("the content is cut off; expand it") follows
	// a description, so the head token is the description's article. The
	// phrase exposes the sizing change without splitting the sentence at a
	// semicolon, which would promote optional guidance ("use them if relevant")
	// into an action.
	"expand it", "enlarge it", "resize it", "widen it", "shrink it", "grow it",
	"make it wider", "make it bigger", "make it larger", "make it smaller",
	"make it taller", "make it shorter",
	// Re work framing ("I want to redesign the page", "we should revamp it")
	// puts a non-verb token at the head. The phrase keeps the change visible
	// without promoting a question, which the clause model already filters.
	"redesign the", "redesign this", "redesign that", "redesign it",
	"rework the", "rework this", "rework it",
	"revamp the", "revamp this", "revamp it",
	"restyle the", "restyle this", "restyle it",
	"redo the", "redo this", "redo it",
	"overhaul the", "overhaul this", "overhaul it",
	"modernize the", "modernize this", "modernize it",
	"modernise the", "modernise this", "modernise it",
	"redraw the", "redraw this", "redraw it",
	"reimplement the", "reimplement this", "reimplement it",
	"rearchitect the", "rearchitect this", "rearchitect it",
}

// mutationHeads are the leading verbs that ask for a repository change rather
// than merely execution. The set is deliberately narrower than executeHeads:
// "run the tests" is EXECUTE for routing but not a mutation objective, while
// "fix the tests" is both.
var mutationHeads = map[string]bool{
	"implement": true, "fix": true, "modify": true, "change": true,
	"support": true, "refactor": true, "restructure": true, "create": true, "make": true, "add": true,
	"remove": true, "delete": true, "rename": true, "move": true, "split": true,
	"apply": true, "write": true, "patch": true, "edit": true,
	"update": true, "upgrade": true, "install": true, "uninstall": true,
	"migrate": true, "commit": true, "revert": true, "replace": true,
	"introduce": true, "generate": true, "rewrite": true, "drop": true,
	"merge": true, "publish": true, "deploy": true, "bump": true,
	"append": true, "prepend": true, "insert": true,
	"wire": true, "format": true, "configure": true, "enable": true,
	"disable": true, "reset": true, "clean": true, "tidy": true,
	"init": true, "initialize": true, "bootstrap": true, "scaffold": true,
	"vendor": true, "pin": true, "port": true, "convert": true,
	"seed": true, "set": true, "organize": true, "organise": true,
	"ensure": true,
	// Geometry verbs change an existing object rather than describing it:
	// "limit the marquee to the content width" is a change.
	"limit": true, "constrain": true, "align": true,
	// Sizing verbs ask for a rendered surface to change size. "expand on X" is
	// an explanation request, not a resize, and clauseMutationHead excludes it.
	"expand": true, "enlarge": true, "resize": true, "widen": true, "shrink": true,
	// The rework family changes the existing object rather than describing it.
	"redesign": true, "rework": true, "revamp": true, "restyle": true,
	"redo": true, "overhaul": true, "modernize": true, "modernise": true,
	"redraw": true, "reimplement": true, "rearchitect": true,
	"crear": true, "créer": true, "cree": true, "crée": true, "crea": true,
	"erstelle": true, "erstellen": true, "criar": true,
	"construir": true, "construire": true, "bauen": true, "costruire": true,
	"escribir": true, "écrire": true, "schreiben": true, "scrivere": true,
	"modifier": true, "modificar": true, "modifie": true, "modifica": true,
	"cambiar": true, "changer": true, "ändern": true, "cambia": true,
	"diviser": true, "dividir": true, "teilen": true, "dividere": true,
	"corriger": true, "arreglar": true, "corregir": true, "réparer": true,
	"exécuter": true, "ejecutar": true, "ausführen": true, "eseguire": true,
	"ajouter": true, "añadir": true, "hinzufügen": true, "aggiungere": true,
	"supprimer": true, "eliminar": true, "entfernen": true, "rimuovere": true,
	"actualiser": true, "actualizar": true, "aktualisieren": true, "aggiornare": true,
	// Sizing verbs in the same Latin-script languages.
	"agrandir": true, "redimensionner": true, "élargir": true, "elargir": true, "réduire": true, "reduire": true,
	"ampliar": true, "redimensionar": true, "ensanchar": true, "reducir": true,
	"vergrößern": true, "vergroessern": true, "verkleinern": true, "erweitern": true, "anpassen": true,
	"ingrandire": true, "ridimensionare": true, "allargare": true, "ridurre": true,
	"agrandis": true, "redimensionne": true, "élargis": true, "elargis": true, "réduis": true,
	"amplía": true, "amplia": true, "redimensiona": true, "ensancha": true,
	"vergrößere": true, "vergroessere": true, "verkleinere": true, "erweitere": true,
	"ingrandisci": true, "ridimensiona": true, "allarga": true, "riduci": true,
}

// clauseMutationHead reports whether a clause's leading verb asks for a
// repository change.
//
// "make" is a creation verb ("make a game"), but a "make sure <observed>
// works" clause is a verification outcome, not a change, and a bare "make"
// names the build tool. "build" is creation only when it names the artifact
// being produced ("build a site"); "build the project" is a compile request.
// "expand" is a resize only when it names an object; "expand on that" and
// "expand further" ask for explanation.
func clauseMutationHead(text string) bool {
	head := clauseHead(text)
	switch head {
	case "make":
		return makeMutationClause(text)
	case "build":
		return buildArtifactClause(text)
	case "expand":
		return !expandElaboration(text)
	}
	return headMatches(mutationHeads, head)
}

// expandElaboration reports whether an "expand" clause asks for more detail
// rather than for an object to grow.
func expandElaboration(text string) bool {
	fields := strings.Fields(text)
	if len(fields) < 2 {
		return true
	}
	switch strings.ToLower(fields[1]) {
	case "on", "upon", "further", "more":
		return true
	}
	return false
}

// makeMutationClause reports whether a "make" clause asks for a deliverable
// ("make a game") rather than naming the make tool, confirming an observable
// outcome ("make sure the page loads"), or asking for an underspecified change
// to a deictic object ("make this better"). A known mutation phrase such as
// "make it work" still carries the clause through mutationPhrases.
func makeMutationClause(text string) bool {
	if verificationObservationPhrase(text) {
		return false
	}
	fields := strings.Fields(text)
	if len(fields) < 2 {
		return false
	}
	switch fields[1] {
	case "this", "that", "it", "these", "those", "them":
		return false
	}
	return true
}

// buildArtifactPattern names the creation frame "build a/an <artifact>". The
// indefinite article is what separates producing something new from compiling
// the existing project ("build the project").
var buildArtifactPattern = regexp.MustCompile(`(?i)^\s*build\s+(?:(?:me|us)\s+)?(?:a|an)\s+\w`)

// buildArtifactClause reports whether a "build" clause creates an artifact
// rather than compiling the existing project.
func buildArtifactClause(text string) bool {
	return buildArtifactPattern.MatchString(text)
}

// quantifiedMutationPattern names a change verb followed by a counted or
// indefinite object ("add 3 social icons", "insert two rows"). The phrase list
// cannot enumerate every noun, but the verb plus a determiner is the signal.
var quantifiedMutationPattern = regexp.MustCompile(
	`(?i)\b(?:add|insert|create|remove|delete|update|change|replace|move|rename|append|prepend|introduce|set)\s+` +
		`(?:\d+|one|two|three|four|five|six|seven|eight|nine|ten|a|an|the|new|more|some|another)\b`)

// mutationPhrases are the multi-word forms that carry a change request even
// when their head is not a mutation verb ("make sure", "tidy up").
var mutationPhrases = []string{
	"make sure", "tidy up", "clean up",
	"fix it", "fix this", "fix that", "fix the", "fix a", "fix my",
	"implement the", "implement a", "implement it", "implement this",
	"refactor the", "refactor this",
	"add a", "add the", "add it", "add support", "support for",
	"remove the", "remove it", "delete the", "delete it",
	"rename the", "move the", "apply the", "apply it", "apply this",
	"write the", "write a", "write it", "create a", "create the", "create it",
	"update the", "update it", "change the", "change it", "change this",
	"make the change", "make the fix", "make it work",
	"commit the", "revert the", "replace the", "replace it", "patch the",
	"bump the", "install the", "migrate the",
	"split the", "split this", "split it", "split into",
	// A layout request often wraps the change in "I want to ...", so the head
	// token is not a verb. The phrase is the only mutation signal in that
	// clause, and the clause model keeps questions out.
	"limit the", "limit this", "limit it",
	"constrain the", "constrain this", "constrain it",
	"align the", "align this", "align it",
	// An anaphoric sizing clause ("the content is cut off; expand it") follows
	// a description, so the head token is the description's article. The
	// phrase exposes the sizing change without splitting the sentence at a
	// semicolon, which would promote optional guidance ("use them if relevant")
	// into an action.
	"expand it", "enlarge it", "resize it", "widen it", "shrink it", "grow it",
	"make it wider", "make it bigger", "make it larger", "make it smaller",
	"make it taller", "make it shorter",
	// A rework phrase after a non-verb head ("I want to…", "we should…")
	// still requests the change; the clause model keeps questions out.
	"redesign the", "redesign this", "redesign that", "redesign it",
	"rework the", "rework this", "rework it",
	"revamp the", "revamp this", "revamp it",
	"restyle the", "restyle this", "restyle it",
	"redo the", "redo this", "redo it",
	"overhaul the", "overhaul this", "overhaul it",
	"modernize the", "modernize this", "modernize it",
	"modernise the", "modernise this", "modernise it",
	"redraw the", "redraw this", "redraw it",
	"reimplement the", "reimplement this", "reimplement it",
	"rearchitect the", "rearchitect this", "rearchitect it",
}

// desiredStatePhrases name a required behaviour through a first-person desire
// frame instead of an imperative verb. "I want it to loop" is a change
// request even though its head is a pronoun; without the frame the
// classifier falls back to READ, sets mutation=forbidden, and the runtime
// refuses to perform the change the user asked for.
//
// The frame is deliberately narrow. A bare "I want to …" also introduces
// epistemic requests ("I want to understand …"), while naming the object and
// its infinitive ("I want it to …") asks for a different behaviour of that
// object. The clause model still marks questions as asked, and a read-headed
// clause is not promoted by a phrase alone.
var desiredStatePhrases = []string{
	"i want it to", "i want this to", "i want that to", "i want them to",
	"i'd like it to", "i would like it to", "i need it to", "i need them to",
	"we want it to", "we need it to",
}

// clauseDesiresChange reports whether one clause states a required behaviour
// through a first-person desire frame.
func clauseDesiresChange(clause string) bool {
	return containsPhrase(clause, desiredStatePhrases)
}

// changeNeedPattern names a required change whose subject is the object, not
// the speaker: "it needs to be expanded and adjusted", "the screen should be
// enlarged". The clause head is a pronoun or noun rather than a verb, so the
// head vocabulary cannot see the request; the participle whitelist keeps
// epistemic needs ("needs to be explained") out.
var changeNeedPattern = regexp.MustCompile(`(?i)\b(?:needs?|requires?|must|should|has\s+to|have\s+to|ought\s+to)\s+(?:to\s+)?(?:be\s+)?(?:made\s+(?:bigger|larger|smaller|wider|taller|shorter|roomier)|expanded|enlarged|resized|adjusted|scaled|widened|narrowed|shortened|heightened|reduced|increased|refined|improved|fixed|corrected|balanced|centered|aligned|moved|split|reworked|redesigned|restructured|simplified|repositioned|realigned|rescaled|grown|shrunk|expanding|enlarging|resizing|adjusting|widening|shrinking)\b`)

// visualMutationPattern names the change frame around appearance vocabulary.
// The frame is required: "the edge is soft" describes the current state, while
// "make the edge soft" and "I would like the panels to have a soft edge" ask
// for a change. A read-headed clause is still excluded later, so "explain the
// soft edge" stays informational.
var visualMutationPattern = regexp.MustCompile(`(?i)(?:` +
	`\b(?:i|we)(?:'d| would| want)\b[^.]{0,90}\b(?:to\s+(?:have|look|feel|appear)|should\s+(?:look|feel|appear|have))\b` +
	`|\b(?:make|add|remove|reduce|increase|soften|sharpen|round|adjust|tweak|refine|update|restyle|apply|give)\b[^.]{0,70}\b(?:appearance|visual|soft(?:er|ly)?|subtle|rounded|edge(?:s|d)?|border|shadow|glow|gradient|fade|opacity|transparen(?:t|cy)|contrast|colou?r|corner)\b` +
	`)`)

// visualMutationRequest reports an appearance clause with an explicit change
// frame. It is a contract-kind signal only; authority still comes from the
// route and the live gate.
func visualMutationRequest(text string) bool {
	return contract.VisualAppearanceObjective(text) && visualMutationPattern.MatchString(text)
}

// layoutMutationPattern names the change frame around layout vocabulary.
//
// The frame is required: "the hero is above the install section" describes the
// current state, while "I would like the hero to occupy its own space above the
// install section" asks for a change. The recalled failure classified the
// latter as informational, so BUILD exposed only observation tools and the
// agent could not make the requested layout change.
var layoutMutationPattern = regexp.MustCompile(`(?i)(?:` +
	`\b(?:i|we)(?:'d| would| want| need)\b[^.]{0,160}\b(?:screens?|pages?|sections?|hero|headers?|footers?|main|content|layouts?|panels?|cards?|sidebars?|regions?|band|install|navigation|nav|viewports?|rows?|grids?)\b[^.]{0,160}\bto\s+(?:occupy|sit|span|start|begin|be\s+(?:placed|positioned|separated|detached|attached|stacked|aligned|centered|moved)|have\s+(?:its|their|a|an|the)?\s*(?:own\s+)?(?:space|room|width|band|row|column)|take\s+(?:its|their)\s+own\s+(?:space|room)|fill\s+the\s+(?:width|viewport|row))\b` +
	`|\bshould\s+(?:occupy|sit|span|start|begin|be\s+(?:placed|positioned|separated|detached|attached|stacked|aligned|centered|moved))\b` +
	`|\b(?:move|place|position|split|separate|extract|detach|attach|stack|align|center|span|make|adjust|tweak|refine|balance|fix|correct|even|reorder|restructure|resize|widen|narrow|push|pull|give|expand|enlarge|shrink|grow|increase|reduce|decrease|rescale)\b[^.]{0,90}\b(?:layouts?|space|spacing|position|placement|band|sections?|hero|headers?|footers?|columns?|rows?|grids?|viewports?|widths?|heights?|margins?|padding|gap|screens?|pages?|windows?|canvases|panels?|cards?|dialogs?|modals?|sidebars?|containers?|contents?|ui|interfaces?)\b` +
	`)`)

// layoutMutationRequest reports a layout outcome with an explicit change frame.
// A passive requirement frame ("it needs to be expanded") states the same
// change from the object's side, so it pairs with the layout outcome too. A
// Han sizing verb is itself the frame ("调整游戏界面"), because Han text has no
// whitespace boundary for the head-token vocabulary. It is a contract-kind
// signal only; authority still comes from the route and the live gate.
func layoutMutationRequest(text string) bool {
	return contract.LayoutObjective(text) &&
		(layoutMutationPattern.MatchString(text) || changeNeedPattern.MatchString(text) ||
			hanSizingChangePattern.MatchString(text))
}

// hanSizingChangePattern names a sizing change verb in Han text.
var hanSizingChangePattern = regexp.MustCompile(`(?:调整|扩大|放大|增大|缩小|加宽|调宽|调大|调小|拉宽|重排)`)

// behavioralDefectReport names reported malfunctioning behaviour: a freeze,
// hang, crash, stall, or a capability that does not respond. A flat statement
// of observed failure is a repair request even when it names no imperative verb
// ("the game hangs when I hook an old boot"). Questions and read-headed clauses
// stay informational; the caller excludes them before consulting this pattern.
var behavioralDefectReportPattern = regexp.MustCompile(`(?i)(?:` +
	`\b(?:won'?t|will\s+not|doesn'?t|does\s+not|can'?t|cannot|fails?\s+to)\s+(?:[a-z][a-z0-9_-]*\s+){0,2}(?:hang|freeze|crash|stall|start|load|open|close|respond|work|play|run|advance|proceed|continue|finish|move|update|render|display|show|stop|hook|catch|reel)\b` +
	`|\b(?:hang(?:s|ing)?|hung|freez(?:e|es|ing)|froze|frozen|crash(?:es|ing|ed)?|stall(?:s|ing|ed)?|unresponsive|unusable|soft-?lock(?:s|ed)?|goes?\s+blank|goes?\s+into\s+an?\s+infinite\s+loop|stops?\s+(?:responding|working|moving|updating|loading)|not\s+responding)\b` +
	`|\b(?:sticks?|stuck)\b[^.!?]{0,48}\b(?:when|whenever|after|while|during|on)\b` +
	`)`)

// behavioralDefectReport reports whether text states an observed behavioural
// malfunction rather than a neutral description. The result is a contract-kind
// signal only; authority still comes from the route and the live gate.
func behavioralDefectReport(text string) bool {
	return behavioralDefectReportPattern.MatchString(text)
}

// RequestsMutation reports whether a request clearly contains a clause that
// asks for a repository change.
//
// It is a finite, deterministic contract, not natural-language understanding.
// A clause whose head is a read verb is not promoted by a phrase alone, so
// "explain how to make sure the tests pass" stays informational while
// "inspect X and make sure Y" does not lose its change request. Ambiguous
// wording is false: completion must not invent an objective the user did not
// state.
func RequestsMutation(text string) bool {
	request := stripPoliteness(normalizeRequest(text))
	if request == "" {
		return false
	}
	// Plan operations are classified as one vocabulary: execution asks for a
	// change, while reference, discussion, and plan editing do not. This runs
	// before the clause scan so "change step 2 of the plan" cannot be promoted
	// to a repository mutation by the edit verb.
	if operation := classifyPlanOperation(request, false); operation != "" {
		return operation == PlanOperationExecute
	}
	// A whole-change prohibition is an authority limit on this turn. It must
	// also suppress mutation extraction from any nested task text, or routing
	// would still classify the same request as a direct mutation.
	if contract.NoMutationRequested(text) && !ConditionalWorkflow(text) {
		return false
	}
	for _, entry := range requestClauses(request) {
		if clauseRequestsMutation(entry) {
			return true
		}
	}
	if artifactLinkPlacement(text) {
		// "use this link for the avatar" supplies the link as content to
		// embed. The leading "use" is an execution head, so without this the
		// contract reads as EXECUTE with mutation forbidden and write/edit are
		// withheld from the change the user explicitly asked for.
		return true
	}
	if planExecutionRequest(request) {
		// The user approved the plan and asked to carry it out. The request
		// may name no file or imperative verb of its own ("ok, let's do this
		// game with the plan laid out"), so the plan reference plus the
		// action cue is the mutation signal. Without it the classifier fell
		// back to READ and ASK kept the turn read-only while the user
		// repeated the instruction.
		return true
	}
	// A visual change can put its verb and its surface noun in different
	// clauses: "make the cards have a subtle, soft-edged appearance". The
	// clause model must not lose the change because the comma split the
	// adjective list. Layout changes stay clause-scoped: the geometry nouns
	// ("position", "row") are also ordinary read objects, so the whole-request
	// fallback would turn "describe the position…" into a mutation.
	return visualMutationRequest(request)
}

// IsPlanExecutionRequest reports whether a request asks to carry out an
// existing plan rather than review or discuss it. It is a vocabulary
// predicate for task and workspace routing; it grants no authority by itself.
func IsPlanExecutionRequest(text string) bool {
	return planExecutionRequest(stripPoliteness(normalizeRequest(text)))
}

// planExecutionRequest recognizes the affirmative execution shapes that refer
// to a plan: "let's do this ... with the plan laid out", "let's build it from
// the plan", "follow the plan", "use the plan", "go ahead with the plan".
// Planning requests ("make a plan", "write a plan", "review the plan") are
// excluded: the plan itself is the object, not work to execute.
func planExecutionRequest(request string) bool {
	return classifyPlanOperation(request, false) == PlanOperationExecute
}

var planExecutionActions = []string{
	"use", "follow", "implement", "execute", "apply", "do", "build",
	"create", "write", "go ahead with", "proceed with", "carry out",
	"work", "run",
}

var planExecutionPhrases = []string{
	"let's do this", "let us do this", "let's do that", "let us do that",
	"let's do it", "let us do it", "let's do the plan", "let us do the plan",
	"let's build", "let us build", "let's write", "let us write",
	"let's create", "let us create", "let's implement", "let us implement",
	"let's make", "let us make", "let's execute", "let us execute",
	"let's apply", "let us apply", "let's follow", "let us follow",
	"go ahead with", "proceed with", "carry out", "carry out the plan",
	"execute the plan", "implement the plan", "apply the plan",
	"follow the plan", "use the plan", "do the plan", "run the plan",
	"build the plan", "write the plan", "work the plan", "according to the plan",
}

// artifactPlacementVerbPattern names verbs that place a supplied artifact link
// into a rendered artifact rather than inspecting the link's content.
var artifactPlacementVerbPattern = regexp.MustCompile(`\b(?:us(?:e|es|ed|ing)|put|puts|putting|place|places|placed|placing|set|sets|setting|embed|embeds|embedded|embedding|insert|inserts|inserted|inserting|apply|applies|applied|applying|attach|attaches|attached|attaching|swap|swaps|swapped|swapping|point|points|pointed|pointing|replace|replaces|replaced|replacing|change|changes|changed|changing|add|adds|added|adding|show|shows|showed|showing|display|displays|displayed|displaying|render|renders|rendered|rendering)\b`)

// artifactPlacementTargetPattern names rendered artifacts a supplied link can
// fill. Link and URL nouns are deliberately excluded: "use this link URL to
// inspect the site" must stay an observation, not a placement.
var artifactPlacementTargetPattern = regexp.MustCompile(`\b(?:avatars?|images?|photos?|pictures?|logos?|favicons?|icons?|thumbnails?|banners?|portraits?|headshots?|illustrations?|graphics?|badges?|buttons?|anchors?|backgrounds?|covers?)\b`)

// artifactLinkPlacement reports whether the request places a link the user
// supplied as content into a named rendered artifact ("use this link for the
// avatar"). Question, prohibition, and read-head rules are the same as for
// every other mutation signal.
func artifactLinkPlacement(text string) bool {
	links := contract.InputArtifactLinks(text)
	if len(links) == 0 {
		return false
	}
	// Mask the links before looking for the placement target: a URL path such
	// as /avatar.png is not a request to place the link into an avatar.
	masked := text
	for _, link := range links {
		masked = strings.ReplaceAll(masked, link, " ")
	}
	request := stripPoliteness(normalizeRequest(masked))
	if request == "" {
		return false
	}
	for _, entry := range requestClauses(request) {
		if entry.asked || negatedClause(entry.text) {
			continue
		}
		if headMatches(readHeads, clauseHead(entry.text)) {
			continue
		}
		if artifactPlacementVerbPattern.MatchString(entry.text) &&
			artifactPlacementTargetPattern.MatchString(entry.text) {
			return true
		}
	}
	return false
}

// instrumentalMutationClause reports whether a "use/using <tool or command>
// to <change>" clause asks for a repository change through an instrument head.
//
// "Use one bash command to modify main.go" is a mutation request even though
// its leading verb is the execution instrument "use". The instrument head must
// still be explicit and the infinitive must name a mutation verb, so
// "Use live-server to check the page" and "Use bash to run go test ./..." stay
// execution/investigation requests rather than acquiring mutation authority.
func instrumentalMutationClause(clause string) bool {
	head := strings.ToLower(clauseHead(clause))
	if head != "use" && head != "using" {
		return false
	}
	fields := strings.Fields(strings.ToLower(clause))
	for i := 0; i+1 < len(fields); i++ {
		if fields[i] != "to" {
			continue
		}
		remainder := strings.TrimSpace(strings.Join(fields[i+1:], " "))
		if remainder != "" && clauseMutationHead(remainder) {
			return true
		}
	}
	return false
}

// clauseRequestsMutation reports whether one parsed clause asks for a
// repository change.
//
// The clause is the unit because a question about a change is not a request for
// it, and a read-headed clause is not promoted by a mutation phrase alone. The
// helper is shared with the conditional-workflow analysis so the two cannot
// disagree about which clause carries the change.
func clauseRequestsMutation(entry clause) bool {
	if entry.asked || negatedClause(entry.text) {
		// A question about a change ("does this update GitHub?") does not
		// request the change. Stating it as a mutation objective would make
		// completion demand evidence the user never asked for.
		return false
	}
	if planAuthoringRequest(entry.text) {
		// "write a plan to proceed with fixes" asks for a plan document or
		// answer, not a repository edit. Treating its "write" verb as a
		// mutation clause made a completed investigation-and-plan answer end
		// in NEEDS_REVIEW for lacking a change.
		return false
	}
	if instrumentalMutationClause(entry.text) {
		return true
	}
	head := clauseHead(entry.text)
	if clauseMutationHead(entry.text) && !attributiveParticipleHead(entry.text) {
		return true
	}
	if !headMatches(readHeads, head) && quantifiedMutationPattern.MatchString(entry.text) {
		// "I want to add 3 social icons to the contact section" has a desire
		// head, not the mutation verb. The counted object is still a concrete
		// repository change, not an unclassified delta that may inherit an
		// unrelated open task.
		return true
	}
	if visualMutationRequest(entry.text) {
		// A visual change often has a desire head ("I would like the panels
		// to have…") or a "make" head that is not in mutationHeads. The
		// appearance vocabulary plus an explicit change frame is a change
		// request, not a description.
		return true
	}
	if layoutMutationRequest(entry.text) && !headMatches(readHeads, head) {
		// Layout requests use the same desire/imperative frames but geometry
		// vocabulary ("occupy its own space", "full-width", "above"). The head
		// is often a pronoun ("I would like the main screen…"), so the clause
		// model would otherwise fall back to READ. A read-headed clause is
		// excluded: "describe the position of the hero" names geometry without
		// asking to change it.
		return true
	}
	if changeNeedPattern.MatchString(entry.text) && !headMatches(readHeads, head) {
		// "it needs to be expanded and adjusted" states the required change
		// with the object as the subject, so no verb heads the clause. The
		// read-headed exclusion keeps "explain what needs to be expanded" a
		// question about the work rather than a request for it.
		return true
	}
	if behavioralDefectReport(entry.text) && !headMatches(readHeads, head) {
		// A flat defect report ("the game hangs when I hook an old boot") has
		// no imperative head but states a malfunction to repair. Questions were
		// filtered above, and a read-headed clause ("explain why it hangs")
		// stays a request to understand rather than a request to change.
		return true
	}
	if verificationObservationPhrase(entry.text) {
		// "make sure the site works" after starting a service is a
		// verification of observable behaviour, not a request to change the
		// repository. The same phrase still carries a change when it names an
		// effect ("make sure the timeout is applied").
		return false
	}
	return !headMatches(readHeads, head) &&
		(containsPhrase(entry.text, mutationPhrases) || clauseDesiresChange(entry.text))
}

// verificationObservationPhrases name observable behaviour a check can
// confirm. They disambiguate "make sure" so a serve-and-verify request is not
// misclassified as a mutation objective.
var verificationObservationPhrases = []string{
	"works", "working", "loads", "renders", "responds", "serves",
	"passes", "passing", "is ready", "is running", "starts correctly",
	"loads correctly", "works correctly",
}

func verificationObservationPhrase(text string) bool {
	if !containsPhrase(text, []string{"make sure"}) {
		return false
	}
	return containsPhrase(text, verificationObservationPhrases)
}

// RequestsServiceExecution reports whether the request asks to run or serve a
// process whose result must be observed, even if an investigation verb also
// appears. It shares the runtime-object boundary with RequestsRuntimeExecution
// so a check command inside an investigation ("run go test ./...") stays a
// probe, not a service-execution deliverable. It is a contract-kind signal
// only; authority still comes from the route and the live gate.
func RequestsServiceExecution(text string) bool {
	request := stripPoliteness(normalizeRequest(text))
	if request == "" {
		return false
	}
	for _, entry := range requestClauses(request) {
		if entry.asked {
			continue
		}
		if runtimeExecutionClause(entry.text) {
			return true
		}
	}
	return false
}

// RequestsRuntimeExecution reports whether the request asks to run the
// project's own long-running runtime: the application, server, site, or
// service, rather than a one-shot command or a named check.
//
// The distinction is the completion contract's, not the router's. "Run the
// tests" and "run the build" are execution objectives that a successful
// command proves. "Run this project" is not: a finished environment probe is
// an execution, but it is not the requested execution, so completion must
// require the runtime itself to be observed alive and answering a check.
//
// The classifier is deliberately finite. An explicit service phrase
// ("live-server", "dev server", "localhost") settles the question; otherwise a
// launch verb must name a runtime object or a deictic result ("run it"). A
// named check or artifact object vetoes the runtime reading, so "run the tests
// again" cannot demand a server.
func RequestsRuntimeExecution(text string) bool {
	request := stripPoliteness(normalizeRequest(text))
	if request == "" {
		return false
	}
	for _, entry := range requestClauses(request) {
		if entry.asked {
			continue
		}
		if runtimeExecutionClause(entry.text) {
			return true
		}
	}
	return false
}

// runtimeExecutionClause reports whether one clause asks for a live runtime.
func runtimeExecutionClause(clause string) bool {
	// An explicit service phrase overrides the rest of the clause: "test this
	// project with npx live-server" still needs the server observed, even
	// though its head verb is investigative.
	if containsPhrase(clause, explicitRuntimePhrases) {
		return true
	}
	if containsPhrase(clause, nonRuntimeObjects) {
		return false
	}
	head := clauseHead(clause)
	if !runtimeExecutionHeads[head] {
		return false
	}
	if containsPhrase(clause, runtimeObjects) {
		return true
	}
	return deicticExecutionObject(clause, head)
}

// deicticExecutionObject reports a launch verb whose whole object is a
// reference to the task's own result ("run it", "run this again"). The object
// is not named in the clause, so the veto list above is the only thing that can
// disagree; a named object would have matched runtimeObjects.
func deicticExecutionObject(clause, head string) bool {
	fields := strings.Fields(clause)
	index := 0
	for index < len(fields) && fields[index] != head {
		index++
	}
	rest := fields[index+1:]
	if len(rest) == 0 || len(rest) > 3 {
		return false
	}
	for _, token := range rest {
		token = strings.Trim(token, ".,!?;:'\"")
		switch token {
		case "it", "this", "that", "these", "those", "one", "again", "now", "please":
		default:
			return false
		}
	}
	return true
}

// runtimeExecutionHeads are the launch verbs whose object is a runtime.
//
// "Use" belongs to the broader service-execution vocabulary but not here: "use
// this project structure" names an object, not a process to start. An explicit
// service phrase still covers "use the dev server".
var runtimeExecutionHeads = map[string]bool{
	"run": true, "start": true, "serve": true, "launch": true,
	"host": true, "boot": true, "spin": true,
}

// explicitRuntimePhrases name a live service regardless of the clause's head
// verb or its other objects.
var explicitRuntimePhrases = []string{
	"live-server", "live server", "dev server", "development server",
	"local server", "web server", "http server", "preview server",
	"localhost", "serve the site", "serve the app", "serve this",
	// Package-manager start/dev scripts are long-running by convention. A
	// configuration read cannot prove them from an exit code, so they get the
	// live-runtime requirement even though the request names a command.
	"npm start", "npm run start", "npm run dev", "npm run serve", "npm run preview",
	"yarn start", "yarn dev", "pnpm start", "pnpm dev", "bun start", "bun dev",
	"docker compose up", "docker-compose up",
	"make run", "make serve", "make dev",
	"runserver", "uvicorn", "gunicorn",
}

// runtimeObjects name the project runtime a launch verb can start.
var runtimeObjects = []string{
	"project", "repository", "repo", "app", "application", "site", "website",
	"web app", "web application", "server", "service", "program", "process",
	"runtime", "preview", "dashboard", "backend", "frontend", "blog",
}

// nonRuntimeObjects name what a launch verb executes without starting a
// service. They veto the runtime reading even when the clause also names the
// project ("run the project tests").
var nonRuntimeObjects = []string{
	"test", "tests", "suite", "unit", "integration", "e2e", "test suite",
	"build", "compile", "bundle", "lint", "vet", "typecheck", "types",
	"format", "formatter", "check", "checks", "migration", "migrations",
	"install", "upgrade", "update", "setup", "seed", "deploy", "publish",
	"release", "version", "benchmark", "benchmarks", "command", "commands",
}

// attributiveParticipleHead reports whether the clause opens with a past
// participle used as a noun modifier ("supported languages", "generated files")
// rather than an imperative or a finite verb ("support the parser", "fixed the
// bug"). Imperative English uses the base verb, so a participle followed by a
// bare noun is an inventory item, not a change request.
func attributiveParticipleHead(clause string) bool {
	fields := strings.Fields(strings.ToLower(clause))
	if len(fields) < 2 {
		return false
	}
	head := strings.Trim(fields[0], ".,;:!?\"'()[]")
	if len(head) < 4 || !strings.HasSuffix(head, "ed") {
		return false
	}
	next := strings.Trim(fields[1], ".,;:!?\"'()[]")
	if next == "" || clauseObjectWords[next] {
		return false
	}
	return true
}

// clauseObjectWords are determiners, pronouns, and particles that make the
// following token an object or complement rather than a noun modifier.
var clauseObjectWords = map[string]bool{
	"the": true, "a": true, "an": true, "this": true, "that": true,
	"these": true, "those": true, "it": true, "them": true, "him": true,
	"her": true, "my": true, "our": true, "your": true, "its": true,
	"their": true, "all": true, "any": true, "some": true, "to": true,
	"for": true, "by": true, "with": true, "from": true, "as": true,
}

// headMatches reports whether token is a recognised head verb, including
// common inflected forms (plurals, past tense, gerunds/participles) of the
// heads in the set. The inflections are derived, not enumerated, so a new
// head verb gains its forms automatically and no verb is special-cased.
func headMatches(heads map[string]bool, token string) bool {
	if heads[token] {
		return true
	}
	for head := range heads {
		for _, form := range headForms(head) {
			if form == token {
				return true
			}
		}
	}
	return false
}

// headForms returns the inflected forms of a head verb that the classifier
// treats as the same intent-bearing verb.
func headForms(head string) []string {
	forms := []string{head}
	forms = append(forms, head+"s", head+"es")
	forms = append(forms, head+"ed", head+"d")
	forms = append(forms, head+"ing")
	if strings.HasSuffix(head, "e") && len(head) > 1 {
		forms = append(forms, head[:len(head)-1]+"ing")
	}
	// Double the final consonant for short vowel-consonant verbs such as
	// run -> running, so gerund objectives are not missed.
	if len(head) >= 3 {
		last := head[len(head)-1]
		mid := head[len(head)-2]
		if isVowel(mid) && !isVowel(last) && last != 'w' && last != 'x' && last != 'y' {
			forms = append(forms, head+string(last)+"ing")
		}
	}
	return forms
}

func isVowel(r byte) bool {
	switch r {
	case 'a', 'e', 'i', 'o', 'u':
		return true
	}
	return false
}

// clause is one objective in a normalized request.
//
// Answering and requesting are different effects, so the text alone is not
// enough: asked reports that the clause is part of a question or a condition
// rather than a request. A verb in an asked clause describes what the user is
// asking about; it is not evidence that the user asked the runtime to do it.
type clause struct {
	text  string
	asked bool
}

// requestClauses splits a normalized request into its objectives and marks the
// ones the user is asking about instead of asking for.
//
// The unit is the comma part, itself split on coordinators, because a comma is
// the only boundary normalizeRequest preserves. A part that opens with a
// coordinator ("or", "and", "but") continues the clause before it; any other
// part starts a new main clause, which ends a question. That is what keeps
// "if the tests fail, fix them" imperative while
// "does this run, or do I run it myself?" stays a question.
//
// A question opens when the leading clause is interrogative or when a
// non-imperative clause carries a complement opener ("I want to ask if ...").
// It continues through coordinated and alternative parts until a new main
// clause begins.
func requestClauses(request string) []clause {
	if strings.TrimSpace(request) == "" {
		return nil
	}
	var out []clause
	asked := false
	for partIndex, part := range strings.Split(request, " , ") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		continues := partIndex > 0 && opensWithContinuation(part)
		if continues {
			// The coordinator belongs to the boundary, not to the clause: it
			// must not survive as a clause head and hide the clause's verb
			// ("review the package, and ensure it compiles").
			part = stripLeadingCoordinator(part)
		} else {
			asked = false
		}
		for subIndex, sub := range coordinatedClauses(part) {
			sub = strings.TrimSpace(sub)
			if sub == "" {
				continue
			}
			if subIndex == 0 && !continues {
				asked = opensQuestion(sub)
			}
			out = append(out, clause{text: sub, asked: asked})
		}
	}
	if len(out) == 0 {
		return []clause{{text: request}}
	}
	return out
}

// coordinatedClauses breaks one comma part into the clauses joined by an
// explicit coordinator. A sequencing word left at the head of a clause is
// dropped so "inspect X and then add Y" exposes "add Y" as the objective.
func coordinatedClauses(part string) []string {
	joined := part
	for _, separator := range []string{" and also ", " also ", " and ", " then ", " plus ", " & "} {
		joined = strings.ReplaceAll(joined, separator, " ,, ")
	}
	parts := strings.Split(joined, " ,, ")
	out := make([]string, 0, len(parts))
	for _, sub := range parts {
		sub = strings.TrimSpace(sub)
		for _, prefix := range []string{"then ", "also "} {
			sub = strings.TrimSpace(strings.TrimPrefix(sub, prefix))
		}
		if sub != "" {
			out = append(out, sub)
		}
	}
	return out
}

// opensWithContinuation reports whether a comma part is joined to the clause
// before it rather than starting a new main clause.
func opensWithContinuation(part string) bool {
	switch firstToken(part) {
	case "or", "nor", "and", "but", "so", "yet":
		return true
	}
	return false
}

// stripLeadingCoordinator removes the boundary word from a continuation part.
func stripLeadingCoordinator(part string) string {
	for _, coordinator := range []string{"or", "nor", "and", "but", "so", "yet"} {
		if part == coordinator {
			return ""
		}
		if strings.HasPrefix(part, coordinator+" ") {
			return strings.TrimSpace(part[len(coordinator)+1:])
		}
	}
	return part
}

// opensQuestion reports whether a clause frames what follows as something the
// user is asking about rather than something they asked for.
func opensQuestion(clause string) bool {
	if interrogativeHeads[clauseHead(clause)] {
		return true
	}
	// A clause that opens with a request verb is an instruction; an embedded
	// "if" in it is a condition on the action, not the request's frame.
	if requestsAction(clause) {
		return false
	}
	return containsPhrase(clause, complementOpeners)
}

// requestsAction reports whether a clause opens with a form that asks the
// runtime to do something.
func requestsAction(clause string) bool {
	head := clauseHead(clause)
	if headMatches(readHeads, head) || headMatches(executeHeads, head) ||
		clauseInvestigates(clause) {
		return true
	}
	for _, phrase := range requestPhraseHeads {
		if clause == phrase || strings.HasPrefix(clause, phrase+" ") {
			return true
		}
	}
	return false
}

// firstToken returns the first whitespace-delimited token of a normalized
// clause.
func firstToken(clause string) string {
	fields := strings.Fields(clause)
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

// complementOpeners introduce the thing a question is about. They are
// load-bearing: without them "I want to ask if this runs" has no verb the
// classifier recognises and would fall back to a workspace choice.
var complementOpeners = []string{"if", "whether"}

// requestPhraseHeads are multi-word request forms whose head token is not one of
// the classifier's verbs.
//
// "see if" is a directive to determine something, not a question about the
// world: the investigative phrase vocabulary already treats "see if it fails"
// as a probe, so it must not be swallowed by the "if" complement opener.
var requestPhraseHeads = []string{"make sure", "tidy up", "clean up", "see if", "see whether"}

// interrogativeHeads are clause heads that open a question about an operation.
// They are a subset of readHeads plus the auxiliaries that only appear in
// questions ("do", "am") and the complement openers.
var interrogativeHeads = map[string]bool{
	"what": true, "what's": true, "whats": true,
	"why": true, "why's": true,
	"how": true, "how's": true,
	"where": true, "where's": true,
	"when": true, "which": true, "who": true, "who's": true, "whose": true,
	"is": true, "are": true, "was": true, "were": true,
	"does": true, "did": true, "do": true, "has": true, "have": true,
	"can": true, "could": true, "would": true, "should": true, "will": true,
	"am": true, "if": true, "whether": true,
}

// clauseHead skips command and discourse wrappers that do not change the
// requested operation. In particular, "git commit" is execution intent, but
// "tell me how to git commit" remains informational because its clause starts
// with "tell".
func clauseHead(clause string) string {
	fields := strings.Fields(clause)
	if len(fields) == 0 {
		return ""
	}
	if fields[0] == "git" && len(fields) > 1 {
		return fields[1]
	}
	return fields[0]
}
