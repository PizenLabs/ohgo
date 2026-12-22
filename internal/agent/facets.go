package agent

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// Required-facet evaluation is the answer-side completion contract.
//
// A fluent answer can satisfy every run-shape rule and still omit a field the
// user explicitly asked for, or admit that the field is unverified. The
// previous completion policy accepted that as COMPLETED because it judged the
// answer's form, not its deliverables. This file checks the deterministic
// facets the user named ("report the callers, the tests, and affected
// packages") against what the answer actually established.
//
// An explicitly unverified facet is still a gap, with one exception: when the
// run observed no positive item for the facet and its own structural lookup
// established that the selector cannot be bound (an interface method selector).
// Then the UNKNOWN statement is the honest result the capability supports, not
// a claim the model declined to verify. The exception is stated in the answer's
// own words; it never accepts silence, a different subject, or a facet the run
// could have answered.
//
// The checks are narrow on purpose. A passing mention of a topic is not a
// request for its inventory; workspace.BuildIntentContract only records a
// facet when the user's own clause asks for it. An uncertainty is material
// only when it qualifies the requested facet. Nothing here authorizes an
// action or invents evidence.

// GroundingLimits is the runtime's projection-time limitation set. It is
// carried into the answer audit so an explicitly unverified facet the runtime
// established is unobtainable is the completed limitation, not a review.
//
// The keys are evidence-facet keys ("facet:relationship", "facet:flow"),
// written by the control plane from the sufficiency verdict. They are runtime
// state: a model cannot add a limit, and an observed positive item still keeps
// the facet a review.
type GroundingLimits struct {
	// UnresolvedFacets names the evidence facets the offered capabilities
	// could not establish.
	UnresolvedFacets []string
	// RecordedVerdict is the durable terminal verdict of an investigation,
	// when one exists. Answer and plan review reject an explicit contradictory
	// verdict declaration.
	RecordedVerdict contract.ConclusionVerdict
}

// LimitsFromReport extracts the projection-time limitations from one report.
func LimitsFromReport(report ProjectionReport) GroundingLimits {
	return GroundingLimits{
		UnresolvedFacets: append([]string(nil), report.UnresolvedFacets...),
		RecordedVerdict:  contract.ConclusionVerdict(report.RecordedVerdict),
	}
}

// Allows reports whether an answer facet inherits a runtime-established
// structural limitation. Call sites, callers, references, importers,
// dependencies, and impact all rest on an edge; an unresolved relationship or
// flow facet is the one observation that makes an UNKNOWN answer honest.
func (l GroundingLimits) Allows(facet contract.Facet) bool {
	if !facetDependsOnStructuralEdge(facet) {
		return false
	}
	for _, key := range l.UnresolvedFacets {
		switch key {
		case "facet:relationship", "facet:flow":
			return true
		}
	}
	return false
}

var facetTermPatterns = map[contract.Facet]*regexp.Regexp{
	contract.FacetCallers:    regexp.MustCompile(`(?i)\b(?:callers?|called\s+by|inbound\s+call\s+graph|call\s+relationships?|call\s+flow)\b`),
	contract.FacetReferences: regexp.MustCompile(`(?i)\b(?:refs?|references?|usages?|reference\s+sites?|call(?:/reference)?\s+relationships?)\b`), // "call/reference relationship" is the request's own combined phrasing; a call relationship is a reference report, mirroring the callers-side acceptance.
	contract.FacetCallSites:  regexp.MustCompile(`(?i)\b(?:call|invocation)\s+sites?\b`),
	contract.FacetImporters:  regexp.MustCompile(`(?i)\b(?:importers?|imported\s+by)\b`),
	contract.FacetDependencies: regexp.MustCompile(
		`(?i)\b(?:dependencies|depends?\s+on|dependents?)\b`),
	contract.FacetTests: regexp.MustCompile(
		`(?i)\b(?:tests|test\s+files?|test\s+suite|test\s+cases?|test\s+functions?)\b`),
	contract.FacetTestTooling: regexp.MustCompile(
		`(?i)\b(?:test\s+(?:script|command|tooling|runner|framework)|npm\s+test|go\s+test|make\s+test|pnpm\s+test|yarn\s+test)\b`),
	contract.FacetPackages: regexp.MustCompile(`(?i)\b(?:packages?|modules?)\b`),
	contract.FacetEntrypoints: regexp.MustCompile(
		`(?i)\b(?:entry[ -]?points?|main\s+(?:function|package)|bootstrap)\b`),
	contract.FacetArchitecture: regexp.MustCompile(
		`(?i)\b(?:architecture|major\s+components?|components?|structure)\b`),
	contract.FacetImpact: regexp.MustCompile(
		`(?i)\b(?:impact|affected|downstream|ripple|what\s+else\s+(?:breaks|changes))\b`),
	contract.FacetFlow: regexp.MustCompile(
		`(?i)\b(?:flow|hops?|call\s+path|call\s+chain|steps?)\b`),
}

// facetUnresolvableByRun reports whether the run established that the requested
// answer facet cannot be acquired from the offered structural evidence.
//
// The accepted shape is narrow: a structural lookup of the facet's subject
// reported that the selector is a method on an interface. Interface methods are
// not separate indexed symbols (they have no concrete receiver), so the static
// tools can identify the type and its references but cannot bind the concrete
// call site. Requiring a further observation that the capability itself says is
// impossible turns an honest answer into an endless review.
func facetUnresolvableByRun(facet contract.RequiredFacet, turns []Turn) bool {
	if !facetDependsOnStructuralEdge(facet.Facet) {
		return false
	}
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			if outcome.Refused() || outcome.Result.IsError {
				continue
			}
			details, ok := outcome.Result.Details.(map[string]any)
			if !ok {
				continue
			}
			baseFound, _ := details["base_found"].(bool)
			if !baseFound || detailValueString(details, "base_kind") != "interface" {
				continue
			}
			if truncated, _ := details["truncated"].(bool); truncated {
				continue
			}
			if detailValueInt(details, "parse_failures") > 0 {
				continue
			}
			if !facetSubjectMatchesOutcome(facet.Subject, outcome) {
				continue
			}
			return true
		}
	}
	return false
}

// facetDependsOnStructuralEdge reports the answer facets whose evidence is a
// structural call, reference, import, dependency, or impact edge. Only these
// can inherit the interface-selector limitation; a test inventory or an entry
// point list is acquired by a different capability.
func facetDependsOnStructuralEdge(facet contract.Facet) bool {
	switch facet {
	case contract.FacetCallSites, contract.FacetCallers, contract.FacetReferences,
		contract.FacetImporters, contract.FacetDependencies, contract.FacetImpact,
		contract.FacetFlow:
		return true
	default:
		return false
	}
}

// facetSubjectMatchesOutcome reports whether one structural negative is about
// the facet's subject. An absent subject does not narrow the facet, so any
// qualifying selector negative applies.
func facetSubjectMatchesOutcome(subject string, outcome ToolOutcome) bool {
	subject = strings.ToLower(strings.TrimSpace(subject))
	if subject == "" {
		return true
	}
	symbol, _ := outcome.Args["symbol"].(string)
	symbol = strings.ToLower(strings.TrimSpace(symbol))
	if symbol == "" {
		return false
	}
	return symbol == subject ||
		strings.HasSuffix(symbol, "."+subject) ||
		strings.HasSuffix(subject, "."+symbol)
}

// facetUncertaintyPattern marks a sentence that explicitly leaves its subject
// unresolved. "No callers were found" is a result; "callers remain unverified"
// is a gap. Only the second is a completion veto.
var facetUncertaintyPattern = regexp.MustCompile(
	`(?i)\b(?:unverified|not\s+verified|cannot\s+verify|can't\s+verify|could\s+not\s+verify|couldn't\s+verify|` +
		`not\s+establish(?:ed|es)?|did\s+not\s+establish|does\s+not\s+establish|` +
		`not\s+confirmed|not\s+determined|undetermined|unknown|unclear|no\s+data|` +
		`not\s+inspected|not\s+checked|not\s+probed|not\s+queried|not\s+evaluated|` +
		`(?:can't|cannot|could\s+not|couldn't|unable\s+to)\s+(?:trace|access|read|inspect)|` +
		`\b(?:paste|provide|share)\s+(?:the\s+)?(?:relevant\s+)?(?:files?|code|source)\b|` +
		`\bno\s+(?:repository\s+)?(?:tools?|access|codebase)\b|` +
		`insufficient\s+evidence|unable\s+to\s+(?:verify|determine|establish|inspect)|` +
		`remain(?:s|ed)?\s+(?:unverified|unknown|unclear|open)|` +
		`only\s+\d+\s+of\s+\d+|not\s+individually|not\s+fully\s+(?:expanded|listed|reported|identified|verified)|` +
		`not\s+exhaustive|incomplete|not\s+all|` +
		`rest\s+(?:were|was)\s+not|(?:were|was)\s+not\s+retrieved)\b`)

// facetCapabilityLimitationPattern matches a sentence whose subject is a
// capability or provider query rather than the answer's own evidence claim. A
// report that a structural lookup returned not_found or a provider's symbol
// resolution was incomplete is an honest tool limitation, not an unverified
// deliverable.
var facetCapabilityLimitationPattern = regexp.MustCompile(
	`(?i)\b(?:queries|query|lookups?|searches?|tools?|provider|providers|structural|structure|symbols?|index|indexer|server|adapter|capabilit(?:y|ies)|resolution|refs?)\b`)

// facetSourceRecoveryPattern matches a sentence stating that the relationship
// or declaration was established from source rather than the failed lookup.
var facetSourceRecoveryPattern = regexp.MustCompile(
	`(?i)\b(?:confirmed|verified|established|validated|corroborated|recovered|rest(?:s|ed)?|supported)\b` +
		`[^;\n]{0,160}\b(?:source|directly|read|reads|reading|grep|file|files|call\s+sites?|declarations?)\b|` +
		`\b(?:read|reads|reading|grep|source\s+(?:reads?|code|content))\b[^;\n]{0,100}\b(?:confirmed|verified|established|recovered)\b|` +
		`\b(?:limited\s+to|based\s+on|derived\s+from)\b[^;\n]{0,80}\b(?:directly\s+read|read\s+(?:call\s+)?sites?|source\s+reads?|observed\s+source)\b`)

// facetCapabilityLineContext allows a semicolon-separated clause to inherit the
// capability report from the sentence that contains it: a bullet that starts
// "refs:" may then say the remaining caller edges are limited to directly read
// sites. A separate sentence on the same line does not lend its capability.
func facetCapabilityLineContext(answer, mention string) bool {
	for _, line := range strings.Split(answer, "\n") {
		for _, sentence := range facetSentencePeriodBoundary.Split(line, -1) {
			if strings.Contains(sentence, mention) && facetCapabilityLimitationPattern.MatchString(sentence) {
				return true
			}
		}
	}
	return false
}

var facetSentencePeriodBoundary = regexp.MustCompile(`[.!?]+[ \t]+`)

// facetClauseBoundary splits a sentence into the clauses an uncertainty can be
// attributed to. A causal explanation gives the reason an earlier statement
// holds, so its subject is usually another path or a capability: "src/protector
// was not inspected because no matching-pipeline reference to it was observed"
// reports an unrelated path, with the facet word inside the explanation — it
// does not claim the references deliverable is unverified. Semicolons separate
// independent reports.
var facetClauseBoundary = regexp.MustCompile(
	`(?i)\b(?:because|since|due\s+to|owing\s+to|as\s+a\s+result(?:\s+of)?|so\s+that)\b|;`)

// facetProcessNarrationPattern marks a sentence that narrates the run's own
// work instead of asserting the facet's state. "Verifying callers and reading
// the truncated flow tails the prior draft left incomplete" reports progress
// and the previous draft's condition; it never claims the callers or flow
// facet is unverified. The vocabulary is bounded on purpose: a deliverable
// assertion does not open with a process participle.
var facetProcessNarrationPattern = regexp.MustCompile(
	`(?i)^\s*(?:now\s+|next,?\s+|then,?\s+)?` +
		`(?:verifying|checking|re-?verifying|re-?checking|reading|repairing|` +
		`gathering|running|invoking|investigating|exploring|waiting|applying|` +
		`updating|reviewing|completing)\b`)

// facetAbsencePattern marks a sentence that asserts the requested relationship
// does not exist. It is only used to detect a contradiction with a positive
// observation; a supported absence remains a valid answer.
var facetAbsencePattern = regexp.MustCompile(
	`(?i)\b(?:no|zero|0)\s+(?:direct\s+|indirect\s+|static\s+)?(?:callers?|references?|call\s+sites?|importers?|tests?|dependencies)\b|` +
		`\b(?:callers?|references?|call\s+sites?|importers?|tests?|dependencies)\s*[:=]\s*0\b`)

// facetExecutionOnlyAbsencePattern separates "no tests were executed" from
// "no tests exist". The first is a statement about the run's actions, not about
// the repository inventory, so a positive test count does not contradict it.
var facetExecutionOnlyAbsencePattern = regexp.MustCompile(
	`(?i)\b(?:no|zero|0)\s+(?:direct\s+|indirect\s+|static\s+)?(?:tests?|call\s+sites?|references?)\s+` +
		`(?:were|was|are|is|have|has|had)?\s*(?:executed|run|performed|invoked)\b`)

// facetReportedZeroPattern marks a zero count the answer attributes to a
// specific tool result or observation ("the query reported 0 callers"). That
// is a truthful report of one capability's output, not a repository-wide
// absence conclusion; a positive count from a different query or subject does
// not contradict it.
var facetReportedZeroPattern = regexp.MustCompile(
	`(?i)\b(?:reported|reports?|returned|returns?|showed|shows?|observed|observes?|measured|yielded)\b` +
		`[^;\n]{0,120}\b(?:no|zero|0)\s+(?:direct\s+|indirect\s+|static\s+)?` +
		`(?:callers?|references?|call\s+sites?|importers?|tests?|dependencies)\b`)

// facetCountPattern extracts a positive relationship count from tool output.
var facetCountPattern = regexp.MustCompile(
	`(?i)\b(?:callers?|references?|call\s+sites?|importers?|tests?|dependencies)\s*[:=]\s*(\d[\d,]*)|` +
		`\b(\d[\d,]*)\s+(?:direct\s+|indirect\s+|static\s+)?(?:callers?|references?|call\s+sites?|importers?|tests?|dependencies)\b`)

// AssessRequiredFacets checks the answer against the facets the request named.
//
// It returns a REVIEW when a requested facet is absent from the answer, left
// explicitly unverified, or flatly contradicted by a positive observation. It
// returns PASS for an empty facet set, so an ordinary overview is unaffected.
func AssessRequiredFacets(intent contract.IntentContract, turns []Turn, answer string) contract.GroundingAssessment {
	return AssessRequiredFacetsWithLimits(intent, turns, answer, GroundingLimits{})
}

// AssessRequiredFacetsWithLimits is AssessRequiredFacets with the runtime's
// projection-time limitations. The turn-derived interface negative remains a
// fallback for callers that do not project; the limits are the canonical path.
func AssessRequiredFacetsWithLimits(intent contract.IntentContract, turns []Turn, answer string, limits GroundingLimits) contract.GroundingAssessment {
	assessment := contract.GroundingAssessment{Verdict: contract.GroundingPass}
	facets := intent.RequiredFacets
	if intent.Kind != contract.ObjectiveInformational || len(facets) == 0 {
		return assessment
	}
	answer = strings.TrimSpace(answer)
	if answer == "" {
		// Empty answers are already a completion veto; naming each missing
		// facet would crowd the review reason with duplicates.
		return assessment
	}
	addIssue := func(issue contract.GroundingIssue) {
		for _, existing := range assessment.Issues {
			if existing.Code == issue.Code && existing.Detail == issue.Detail {
				return
			}
		}
		assessment.Issues = append(assessment.Issues, issue)
		assessment.Reasons = append(assessment.Reasons, issue.Detail)
		assessment.Verdict = contract.GroundingReview
	}
	add := func(code, detail string, claim ...string) {
		issue := contract.GroundingIssue{Code: code, Detail: detail}
		if len(claim) > 0 {
			issue.Claim = claim[0]
		}
		switch code {
		case "required_facet_missing", "required_facet_unverified",
			"required_facet_incomplete_list", "required_facet_contradicted":
			issue.Category = "facet"
			issue.Requirement = "the requested facet's evidence"
			issue.Action = "report the facet from observed evidence or state it as unverified"
		}
		addIssue(issue)
	}
	for _, facet := range facets {
		pattern := facetTermPatterns[facet.Facet]
		if pattern == nil {
			continue
		}
		mentions := facetSentences(pattern, answer)
		label := facet.Facet.Label()
		if facet.Subject != "" {
			label += " of " + facet.Subject
		}
		if len(mentions) == 0 {
			add("required_facet_missing",
				fmt.Sprintf("the request asked for %s, but the answer does not report it", label), label)
			continue
		}
		if facetMentionsIncomplete(pattern, mentions) {
			// An explicitly unverified facet is a completion gap unless the run
			// itself established that the offered evidence cannot establish it.
			// The only accepted shape today is an interface method selector:
			// the index carries the interface type, not the selector, so no
			// direct call-site binding exists. The answer must still name the
			// facet; silence is never accepted. This is a reported limitation,
			// not a manufactured absence: an asserted edge still fails the
			// claim audit, and a facet the runtime could acquire stays REVIEW.
			// A projection-time relationship or flow limitation is runtime
			// state: the offered structural capabilities established that the
			// remaining edges cannot be bound. An answer that names the
			// observed items and marks the unbound remainder unverified is the
			// complete result, not a partial list; the claim audit still
			// refuses any asserted edge. The selector exception below is
			// narrower because it is inferred from turn history and must not
			// excuse ignoring positive evidence.
			if limits.Allows(facet.Facet) ||
				(observedFacetItems(facet, turns) == 0 && facetUnresolvableByRun(facet, turns)) ||
				facetLimitationResolvedInAnswer(facet, answer) {
				continue
			}
			add("required_facet_unverified",
				fmt.Sprintf("the request asked for %s, but the answer explicitly leaves it unverified or incomplete; establish it or the task is not complete", label), label)
			continue
		}
		if issue := facetListOmission(facet, answer, turns); issue != "" {
			add("required_facet_incomplete_list", issue, label)
			continue
		}
		if contradiction := facetContradiction(facet, answer, turns); contradiction != "" {
			add("required_facet_contradicted", contradiction, label)
		}
	}
	return assessment
}

// facetSentences returns the answer sentences that mention a facet.
func facetSentences(pattern *regexp.Regexp, answer string) []string {
	var out []string
	for _, raw := range claimSentenceBoundary.Split(strings.TrimSpace(answer), -1) {
		sentence := strings.TrimSpace(raw)
		if sentence == "" || !pattern.MatchString(sentence) {
			continue
		}
		out = append(out, sentence)
	}
	return out
}

// facetLimitationResolvedInAnswer reports a capability limitation the answer
// resolves from source. A model may report that a structural lookup returned
// not_found or its symbol resolution was incomplete while establishing the
// requested relationship from directly read call sites and cited coordinates.
// That is a complete, truthful answer; a direct statement that the facet
// itself remains unverified is still a gap.
func facetLimitationResolvedInAnswer(facet contract.RequiredFacet, answer string) bool {
	if answerSourceCoordinates(facet, answer) == 0 {
		return false
	}
	pattern := facetTermPatterns[facet.Facet]
	if pattern == nil {
		return false
	}
	// Only uncertainties that qualify the facet can excuse the run: a
	// capability limitation is honest scope reporting, and the same clause and
	// narration scoping that decides materiality decides exemption.
	sawLimitation := false
	for _, mention := range facetQualifyingUncertainty(pattern, facetSentences(pattern, answer)) {
		if !facetCapabilityLimitationPattern.MatchString(mention) &&
			!facetCapabilityLineContext(answer, mention) {
			return false
		}
		sawLimitation = true
	}
	if !sawLimitation {
		return false
	}
	for _, raw := range claimSentenceBoundary.Split(strings.TrimSpace(answer), -1) {
		if facetSourceRecoveryPattern.MatchString(strings.TrimSpace(raw)) {
			return true
		}
	}
	return false
}

// facetQualifyingUncertainty returns the facet sentences whose uncertainty
// qualifies the facet itself. An uncertainty is material only when it shares a
// clause with the facet term: "references remain unverified" is a gap claim
// about the deliverable, while a facet word inside a causal explanation of an
// unrelated subject is not. Process narration states work in progress, not
// the facet's state, and never qualifies.
func facetQualifyingUncertainty(pattern *regexp.Regexp, sentences []string) []string {
	var out []string
	for _, sentence := range sentences {
		if facetProcessNarrationPattern.MatchString(sentence) {
			continue
		}
		for _, clause := range facetClauseBoundary.Split(sentence, -1) {
			if pattern.MatchString(clause) && facetUncertaintyPattern.MatchString(clause) {
				out = append(out, sentence)
				break
			}
		}
	}
	return out
}

// facetMentionsIncomplete reports whether any sentence that mentions the facet
// also marks it as unverified or incomplete. A heading with a complete list and
// a separate caveat about another facet is not rejected: the caveat sentence
// does not mention this facet. A partial list that admits it is partial is a
// material gap for a deliverable the user asked for. The check is clause-
// scoped: an uncertainty qualifies the facet only when it shares a clause with
// the facet term, and process narration never does.
func facetMentionsIncomplete(pattern *regexp.Regexp, sentences []string) bool {
	return len(facetQualifyingUncertainty(pattern, sentences)) > 0
}

// facetListOmission reports an answer that names fewer observed items than the
// run actually found without reporting the total. This is the difference
// between a bounded summary ("13 callers, including …") and a partial list that
// reads as the complete answer.
func facetListOmission(facet contract.RequiredFacet, answer string, turns []Turn) string {
	switch facet.Facet {
	case contract.FacetCallers, contract.FacetReferences, contract.FacetCallSites, contract.FacetTests:
	default:
		return ""
	}
	observed := facetListTotal(facet, turns)
	if observed <= 1 {
		return ""
	}
	named := answerFacetItems(facet, answer, turns)
	if named >= observed {
		return ""
	}
	if answerReportsCount(answer, observed) {
		return ""
	}
	label := facet.Facet.Label()
	if facet.Subject != "" {
		label += " of " + facet.Subject
	}
	return fmt.Sprintf(
		"the answer lists %d %s but the run observed %d; report the complete list or state the observed total",
		named, label, observed)
}

// facetListTotal returns the observed item total a completeness check may
// attribute to the requested facet. A subject named by the request must be
// present in the observation, so another symbol's count is never reused. When
// the request names no subject, observations about distinct symbols are
// separate inventories: the largest query is not one facet total, so no count
// is attributable (session 3090 attributed FuzzyMatchV2's 9-edge query to a
// subjectless callers facet after queries for other symbols). A single
// observed subject still carries a total.
func facetListTotal(facet contract.RequiredFacet, turns []Turn) int {
	counts := observedFacetCounts(facet, turns)
	if facet.Subject == "" && len(counts) > 1 {
		return 0
	}
	largest := 0
	for _, count := range counts {
		if count > largest {
			largest = count
		}
	}
	return largest
}

// observedFacetItems returns the largest item count a trusted structural
// observation reported for the facet. It answers whether any positive
// evidence exists; completeness attribution uses facetListTotal.
func observedFacetItems(facet contract.RequiredFacet, turns []Turn) int {
	largest := 0
	for _, count := range observedFacetCounts(facet, turns) {
		if count > largest {
			largest = count
		}
	}
	return largest
}

// facetObservation is one trusted structural outcome that reported a count for
// the facet, grouped by the queried subject. The items are the entries the
// outcome itself returned alongside the count; a totals-only render carries
// none, and the answer counter falls back to the coordinates it presents.
type facetObservation struct {
	subject string
	count   int
	items   []facetObservedItem
}

// facetObservedItem is one item a trusted structural observation reported for
// a facet. An answer names it by a coordinate (the caller declaration or the
// call site), its path, or its symbol/test name; counting one rendering
// measured the answer's formatting instead of the evidence it presented.
type facetObservedItem struct {
	key         string
	coordinates []string
	paths       []string
	symbols     []string
}

// observedFacetCounts returns the largest item count per observation subject
// for the facet. The map key is the query's symbol (empty for a
// repository-scoped observation such as the test inventory).
func observedFacetCounts(facet contract.RequiredFacet, turns []Turn) map[string]int {
	counts := map[string]int{}
	for _, observation := range facetObservations(facet, turns) {
		previous, seen := counts[observation.subject]
		if !seen || observation.count > previous {
			counts[observation.subject] = observation.count
		}
	}
	return counts
}

// facetObservations collects the trusted structural outcomes that report a
// count for the facet. The count semantics are the contract: refs callers
// count bound call edges, refs references count reference sites, and the
// structural impact view counts its own lists. Every other outcome is not a
// facet observation.
func facetObservations(facet contract.RequiredFacet, turns []Turn) []facetObservation {
	var out []facetObservation
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			if outcome.Result.IsError || outcome.Refused() {
				continue
			}
			details, ok := outcome.Result.Details.(map[string]any)
			if !ok {
				continue
			}
			subject := detailValueString(details, "symbol")
			if facet.Subject != "" &&
				!strings.Contains(strings.ToLower(outcome.Result.Text), strings.ToLower(facet.Subject)) &&
				!strings.Contains(strings.ToLower(subject), strings.ToLower(facet.Subject)) {
				continue
			}
			observation := facetObservation{subject: subject}
			switch outcome.ToolName {
			case "refs":
				relation := detailValueString(details, "relation")
				switch facet.Facet {
				case contract.FacetCallers:
					if relation == "callers" {
						observation.count = detailValueInt(details, "total_edges")
						observation.items = facetItemsFromCallGraph(details)
					} else {
						observation.count = detailValueInt(details, "total_references")
						observation.items = facetItemsFromReferences(details)
					}
				case contract.FacetReferences, contract.FacetCallSites:
					observation.count = detailValueInt(details, "total_references")
					observation.items = facetItemsFromReferences(details)
				}
			case "structure":
				if detailValueString(details, "view") != "impact" {
					continue
				}
				switch facet.Facet {
				case contract.FacetCallers:
					observation.count = detailValueListLen(details, "callers")
					observation.items = facetItemsFromCallEdges(detailValueMaps(details, "callers"))
				case contract.FacetReferences, contract.FacetCallSites:
					observation.count = detailValueListLen(details, "references")
					observation.items = facetItemsFromReferenceMaps(detailValueMaps(details, "references"))
				case contract.FacetTests:
					observation.count = detailValueListLen(details, "tests")
					observation.items = facetItemsFromTestAssociations(detailValueMaps(details, "tests"))
				}
			default:
				continue
			}
			out = append(out, observation)
		}
	}
	return out
}

// observedFacetItemsForAnswer returns the observed items a completeness check
// may count against the answer. Items follow the total's attribution: a
// subjectless facet whose queries span several symbols owns no single list,
// and a subject with only a total returns no items so the answer counter falls
// back to the coordinates it presents.
func observedFacetItemsForAnswer(facet contract.RequiredFacet, turns []Turn) []facetObservedItem {
	observations := facetObservations(facet, turns)
	if len(observations) == 0 {
		return nil
	}
	subjects := map[string]bool{}
	for _, observation := range observations {
		subjects[observation.subject] = true
	}
	if facet.Subject == "" && len(subjects) > 1 {
		return nil
	}
	target := ""
	largest := -1
	for _, observation := range observations {
		if observation.count > largest {
			largest = observation.count
			target = observation.subject
		}
	}
	seen := map[string]bool{}
	var items []facetObservedItem
	for _, observation := range observations {
		if observation.subject != target {
			continue
		}
		for _, item := range observation.items {
			if item.key == "" || seen[item.key] {
				continue
			}
			seen[item.key] = true
			items = append(items, item)
		}
	}
	return items
}

// facetItemsFromCallGraph returns the caller items a refs call-graph result
// reported. Edges are the direct/traversed caller calls; nodes are the
// callers reached, used only when the edge page is empty.
func facetItemsFromCallGraph(details map[string]any) []facetObservedItem {
	if items := facetItemsFromCallEdges(detailValueMaps(details, "edges")); len(items) > 0 {
		return items
	}
	return facetItemsFromCallNodes(detailValueMaps(details, "nodes"))
}

func facetItemsFromCallEdges(edges []map[string]any) []facetObservedItem {
	items := make([]facetObservedItem, 0, len(edges))
	for _, edge := range edges {
		caller, _ := edge["caller"].(map[string]any)
		callPath := detailValueString(edge, "call_path")
		callLine := detailValueInt(edge, "call_line")
		var callCoordinates []string
		if callPath != "" && callLine > 0 {
			callCoordinates = append(callCoordinates, facetCoordinate(callPath, callLine))
		}
		item := facetNodeItem(caller)
		item.coordinates = append(item.coordinates, callCoordinates...)
		if callPath != "" && !facetPathListed(item.paths, callPath) {
			item.paths = append(item.paths, callPath)
		}
		item.key = facetItemKey(item)
		if item.key != "" {
			items = append(items, item)
		}
	}
	return items
}

func facetItemsFromCallNodes(nodes []map[string]any) []facetObservedItem {
	items := make([]facetObservedItem, 0, len(nodes))
	for _, node := range nodes {
		item := facetNodeItem(node)
		if item.key == "" {
			continue
		}
		items = append(items, item)
	}
	return items
}

// facetNodeItem builds an item from a declaration-shaped map (caller, callee,
// call node, or test). The coordinate is the declaration; the symbol and its
// package-qualified spelling are the names an answer may use.
func facetNodeItem(node map[string]any) facetObservedItem {
	var item facetObservedItem
	if node == nil {
		return item
	}
	path := detailValueString(node, "path")
	line := detailValueInt(node, "line")
	if path != "" && line > 0 {
		item.coordinates = append(item.coordinates, facetCoordinate(path, line))
	}
	if path != "" {
		item.paths = append(item.paths, path)
	}
	symbol := detailValueString(node, "symbol")
	if symbol != "" {
		item.symbols = append(item.symbols, symbol)
		if qualified := detailValueString(node, "qualified_name"); qualified != "" && qualified != symbol {
			item.symbols = append(item.symbols, qualified)
		}
		if pkg := detailValueString(node, "package"); pkg != "" && !strings.HasPrefix(symbol, pkg+".") {
			item.symbols = append(item.symbols, pkg+"."+symbol)
		}
	}
	item.key = facetItemKey(item)
	return item
}

func facetItemsFromReferences(details map[string]any) []facetObservedItem {
	return facetItemsFromReferenceMaps(detailValueMaps(details, "references"))
}

func facetItemsFromReferenceMaps(references []map[string]any) []facetObservedItem {
	items := make([]facetObservedItem, 0, len(references))
	for _, reference := range references {
		path := detailValueString(reference, "path")
		line := detailValueInt(reference, "line")
		if path == "" || line <= 0 {
			continue
		}
		coordinate := facetCoordinate(path, line)
		items = append(items, facetObservedItem{
			key:         coordinate,
			coordinates: []string{coordinate},
			paths:       []string{path},
		})
	}
	return items
}

func facetItemsFromTestAssociations(associations []map[string]any) []facetObservedItem {
	items := make([]facetObservedItem, 0, len(associations))
	for _, association := range associations {
		test, _ := association["test"].(map[string]any)
		item := facetNodeItem(test)
		if path := detailValueString(association, "path"); path != "" {
			if line := detailValueInt(association, "line"); line > 0 {
				item.coordinates = append(item.coordinates, facetCoordinate(path, line))
			}
			if !facetPathListed(item.paths, path) {
				item.paths = append(item.paths, path)
			}
		}
		item.key = facetItemKey(item)
		if item.key == "" {
			continue
		}
		items = append(items, item)
	}
	return items
}

func facetCoordinate(path string, line int) string {
	return strings.ToLower(path) + ":" + strconv.Itoa(line)
}

func facetPathListed(paths []string, want string) bool {
	for _, path := range paths {
		if strings.EqualFold(path, want) {
			return true
		}
	}
	return false
}

func facetItemKey(item facetObservedItem) string {
	if len(item.coordinates) > 0 {
		return item.coordinates[0]
	}
	if len(item.symbols) > 0 {
		return strings.ToLower(strings.Join(item.paths, ",")) + "|" + item.symbols[0]
	}
	if len(item.paths) > 0 {
		return strings.ToLower(item.paths[0])
	}
	return ""
}

// answerFacetItems counts the distinct observed items of the facet that the
// answer names. An item counts when the answer names it by coordinate (the
// caller declaration or the call site), by its path, or by its symbol/test
// name: a complete list rendered as paths or symbols is the same evidence as
// one rendered as path:line coordinates, and the previous coordinate-only
// count read the formatting instead of the evidence. When the observation
// carries only a total and no item identities, the count falls back to the
// concrete coordinates the answer presents.
func answerFacetItems(facet contract.RequiredFacet, answer string, turns []Turn) int {
	items := observedFacetItemsForAnswer(facet, turns)
	if len(items) == 0 {
		return answerSourceCoordinates(facet, answer)
	}
	return answerNamedObservedItems(items, answer)
}

func answerNamedObservedItems(items []facetObservedItem, answer string) int {
	coordinates := map[string]bool{}
	for _, match := range answerSitePattern.FindAllStringSubmatch(answer, -1) {
		if len(match) < 3 {
			continue
		}
		line, err := strconv.Atoi(match[2])
		if err != nil {
			continue
		}
		coordinates[facetCoordinate(match[1], line)] = true
	}
	named := 0
	for _, item := range items {
		if facetItemNamedInAnswer(item, answer, coordinates) {
			named++
		}
	}
	return named
}

func facetItemNamedInAnswer(item facetObservedItem, answer string, coordinates map[string]bool) bool {
	for _, coordinate := range item.coordinates {
		if coordinates[coordinate] {
			return true
		}
	}
	for _, symbol := range item.symbols {
		if containsIdentifier(answer, symbol) {
			return true
		}
	}
	for _, path := range item.paths {
		if contentMentionsPath(answer, path) {
			return true
		}
	}
	return false
}

// containsIdentifier reports an exact identifier token in the answer, never a
// substring of a longer identifier ("Match" does not match "MatchItem").
func containsIdentifier(text, identifier string) bool {
	if identifier == "" {
		return false
	}
	for offset := 0; ; {
		index := strings.Index(text[offset:], identifier)
		if index < 0 {
			return false
		}
		index += offset
		offset = index + len(identifier)
		if index > 0 && identifierByte(text[index-1]) {
			continue
		}
		if offset < len(text) && identifierByte(text[offset]) {
			continue
		}
		return true
	}
}

func identifierByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '_'
}

// answerSourceCoordinates counts the distinct source coordinates or test names
// the answer presents. It is the concrete-coordinate evidence requirement for
// a capability limitation resolved from source, and the completeness fallback
// when an observation reports only a total.
func answerSourceCoordinates(facet contract.RequiredFacet, answer string) int {
	seen := map[string]bool{}
	for _, match := range answerSitePattern.FindAllStringSubmatch(answer, -1) {
		if len(match) > 2 {
			line, err := strconv.Atoi(match[2])
			if err != nil {
				continue
			}
			seen[facetCoordinate(match[1], line)] = true
		}
	}
	if facet.Facet == contract.FacetTests {
		for _, match := range answerTestNamePattern.FindAllString(answer, -1) {
			seen[strings.ToLower(match)] = true
		}
	}
	return len(seen)
}

// answerReportsCount reports whether the answer names the observed total. A
// count plus a bounded example list is a summary, not a silent omission. The
// total may be written as digits or as a number word: "nine callers" states
// the same total as "9 callers".
func answerReportsCount(answer string, count int) bool {
	digits := strconv.Itoa(count)
	for offset := 0; ; {
		index := strings.Index(answer[offset:], digits)
		if index < 0 {
			break
		}
		index += offset
		offset = index + len(digits)
		if numberCountToken(answer, index, offset) {
			return true
		}
	}
	for _, field := range strings.FieldsFunc(answer, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z')
	}) {
		if wordCounts[strings.ToLower(field)] == count {
			return true
		}
	}
	return false
}

// numberCountToken rejects a digit run that belongs to a coordinate, path, or
// longer number: "backend/a_test.go:13" and "130" do not state the total 13.
func numberCountToken(answer string, start, end int) bool {
	if start > 0 && numberTokenByte(answer[start-1]) {
		return false
	}
	if end < len(answer) && numberTokenByte(answer[end]) {
		return false
	}
	if end+1 < len(answer) && answer[end] == '.' &&
		answer[end+1] >= '0' && answer[end+1] <= '9' {
		return false
	}
	return true
}

func numberTokenByte(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' ||
		b == '_' || b == ':' || b == '.' || b == '/' || b == '-'
}

var answerSitePattern = regexp.MustCompile(
	`([A-Za-z0-9_./-]+\.(?:go|ts|tsx|js|jsx|mjs|cjs|java|cs|rs|kt|kts|rb|c|cc|cpp|h|hpp)):(\d+)`)

var answerTestNamePattern = regexp.MustCompile(`\bTest[A-Za-z0-9_]+\b`)

// detailValueListLen reads the length of a structured list from tool details.
func detailValueListLen(details map[string]any, key string) int {
	switch value := details[key].(type) {
	case []any:
		return len(value)
	case []map[string]any:
		return len(value)
	case []string:
		return len(value)
	default:
		return 0
	}
}

// detailValueMaps reads a structured list of maps from tool details. A
// tool-defined list holds []map[string]any; a decoded JSON payload holds
// []any of map[string]any. Anything else contributes no items.
func detailValueMaps(details map[string]any, key string) []map[string]any {
	switch value := details[key].(type) {
	case []map[string]any:
		return value
	case []any:
		out := make([]map[string]any, 0, len(value))
		for _, entry := range value {
			if item, ok := entry.(map[string]any); ok {
				out = append(out, item)
			}
		}
		return out
	default:
		return nil
	}
}

// facetContradiction reports an absence claim the run's own tool output
// contradicts. It is limited to facets with a countable observation and to
// sentences that assert zero. A subject named by the request must appear in
// the observation, so a count for another symbol is not reused.
func facetContradiction(facet contract.RequiredFacet, answer string, turns []Turn) string {
	pattern := facetTermPatterns[facet.Facet]
	if pattern == nil {
		return ""
	}
	claimedAbsent := false
	for _, sentence := range facetSentences(pattern, answer) {
		if facetExecutionOnlyAbsencePattern.MatchString(sentence) ||
			facetReportedZeroPattern.MatchString(sentence) {
			continue
		}
		if facetAbsencePattern.MatchString(sentence) && !facetUncertaintyPattern.MatchString(sentence) {
			claimedAbsent = true
			break
		}
	}
	if !claimedAbsent {
		return ""
	}
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			if outcome.Result.IsError || outcome.Refused() {
				continue
			}
			switch outcome.ToolName {
			case "refs", "graph", "structure", "symbols", "grep":
			default:
				continue
			}
			text := outcome.Result.Text
			if facet.Subject != "" && !strings.Contains(strings.ToLower(text), strings.ToLower(facet.Subject)) {
				continue
			}
			if count := positiveFacetCount(text); count > 0 {
				label := facet.Facet.Label()
				if facet.Subject != "" {
					label += " of " + facet.Subject
				}
				return fmt.Sprintf(
					"the answer says there are no %s, but an observation in this run reports %d; correct the absence claim or cite the observation",
					label, count)
			}
		}
	}
	return ""
}

// positiveFacetCount returns the largest positive count a tool observation
// reports. A zero count is not a positive observation and does not contradict
// an absence claim.
func positiveFacetCount(text string) int {
	largest := 0
	for _, match := range facetCountPattern.FindAllStringSubmatch(text, -1) {
		for _, raw := range match[1:] {
			if raw == "" {
				continue
			}
			value, err := strconv.Atoi(strings.ReplaceAll(raw, ",", ""))
			if err == nil && value > largest {
				largest = value
			}
		}
	}
	return largest
}
