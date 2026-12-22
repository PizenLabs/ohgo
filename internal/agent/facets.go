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
}

// LimitsFromReport extracts the projection-time limitations from one report.
func LimitsFromReport(report ProjectionReport) GroundingLimits {
	return GroundingLimits{UnresolvedFacets: append([]string(nil), report.UnresolvedFacets...)}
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
	if answerFacetItems(facet, answer) == 0 {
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
	observed := observedFacetItems(facet, turns)
	if observed <= 1 {
		return ""
	}
	named := answerFacetItems(facet, answer)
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

// observedFacetItems returns the largest item count a trusted structural
// observation reported for the facet. A subject named by the request must be
// present in the observation, so another symbol's count is never reused.
func observedFacetItems(facet contract.RequiredFacet, turns []Turn) int {
	largest := 0
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			if outcome.Result.IsError || outcome.Refused() {
				continue
			}
			details, ok := outcome.Result.Details.(map[string]any)
			if !ok {
				continue
			}
			if facet.Subject != "" &&
				!strings.Contains(strings.ToLower(outcome.Result.Text), strings.ToLower(facet.Subject)) &&
				!strings.Contains(strings.ToLower(detailValueString(details, "symbol")), strings.ToLower(facet.Subject)) {
				continue
			}
			count := 0
			switch outcome.ToolName {
			case "refs":
				relation := detailValueString(details, "relation")
				switch facet.Facet {
				case contract.FacetCallers:
					if relation == "callers" {
						count = detailValueInt(details, "total_edges")
					} else {
						count = detailValueInt(details, "total_references")
					}
				case contract.FacetReferences, contract.FacetCallSites:
					count = detailValueInt(details, "total_references")
				}
			case "structure":
				if detailValueString(details, "view") != "impact" {
					continue
				}
				switch facet.Facet {
				case contract.FacetCallers:
					count = detailValueListLen(details, "callers")
				case contract.FacetReferences, contract.FacetCallSites:
					count = detailValueListLen(details, "references")
				case contract.FacetTests:
					count = detailValueListLen(details, "tests")
				}
			default:
				continue
			}
			if count > largest {
				largest = count
			}
		}
	}
	return largest
}

// answerFacetItems counts the distinct coordinates or test names an answer
// presents for a facet.
func answerFacetItems(facet contract.RequiredFacet, answer string) int {
	seen := map[string]bool{}
	for _, match := range answerSitePattern.FindAllStringSubmatch(answer, -1) {
		if len(match) > 2 {
			seen[strings.ToLower(match[1])+":"+match[2]] = true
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
// count plus a bounded example list is a summary, not a silent omission.
func answerReportsCount(answer string, count int) bool {
	pattern := regexp.MustCompile(`\b` + strconv.Itoa(count) + `\b`)
	return pattern.MatchString(answer)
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
