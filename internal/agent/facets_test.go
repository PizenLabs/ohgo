package agent

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

func facetIntent(facets ...contract.Facet) contract.IntentContract {
	intent := contract.IntentContract{Kind: contract.ObjectiveInformational}
	for _, facet := range facets {
		intent.RequiredFacets = append(intent.RequiredFacets, contract.RequiredFacet{Facet: facet})
	}
	return intent
}

func facetTurns(text string, results ...ToolOutcome) []Turn {
	return []Turn{{Assistant: ai.AssistantMessage{Content: []ai.ContentBlock{ai.TextContent{Text: text}}}, Results: results}}
}

// The real failure this contract exists for: the answer lists some findings
// and then says the caller count, test count, and call sites remain
// unverified. That is not a completed impact analysis.
func TestRequiredFacetRejectsExplicitlyUnverifiedDeliverable(t *testing.T) {
	intent := facetIntent(contract.FacetCallers, contract.FacetTests, contract.FacetCallSites)
	answer := "The order flow starts at NewOrder. The caller count, test count, and two call sites remain unverified."
	assessment := AssessRequiredFacets(intent, facetTurns(answer), answer)
	if assessment.Pass() {
		t.Fatal("an explicitly unverified deliverable passed completion")
	}
	if !strings.Contains(assessment.Reason(), "unverified") {
		t.Fatalf("reason = %q, want it to name the unverified facet", assessment.Reason())
	}
}

// A truthful capability limitation does not leave the requested reference
// facet unverified when the answer establishes the relationship from source
// and reports the source coordinates. A direct statement that the references
// themselves remain unverified is still a completion gap.
func TestRequiredFacetAcceptsCapabilityLimitationResolvedFromSource(t *testing.T) {
	intent := facetIntent(contract.FacetReferences)
	answer := "The flow calls Pattern.Match at src/pattern.go:343 and Pattern.MatchItem at src/pattern.go:429.\n\n" +
		"Some structural queries, including symbol lookups and reference queries for Pattern.MatchItem/matchChunk, returned not_found because of the structural provider's incomplete symbol resolution. " +
		"I did not treat those negative results as proof; the corresponding definitions and calls were confirmed directly in source with grep and read."
	if assessment := AssessRequiredFacets(intent, facetTurns(answer), answer); !assessment.Pass() {
		t.Fatalf("a capability limitation resolved from source was reviewed: %s", assessment.Reason())
	}

	unrecovered := "Some structural reference queries returned not_found because of the structural provider's incomplete symbol resolution. " +
		"References remain unverified."
	if assessment := AssessRequiredFacets(intent, facetTurns(unrecovered), unrecovered); assessment.Pass() {
		t.Fatal("an unrecovered reference limitation passed completion")
	}

	explicit := "References remain unverified (src/pattern.go:343). " +
		"Some structural reference queries returned not_found; the definitions were confirmed directly in source with grep."
	if assessment := AssessRequiredFacets(intent, facetTurns(explicit), explicit); assessment.Pass() {
		t.Fatal("an explicit unverified-references statement was excused by a capability limitation")
	}
}

// The request's "call/reference relationship" wording is reported by a call
// flow whose concrete edges are verified from source; "call relationships" is
// the same facet, not a missing caller report.
func TestRequiredFacetAcceptsCallRelationshipsAsCallerReport(t *testing.T) {
	intent := facetIntent(contract.FacetCallers)
	answer := "## Reconstructed call flow\n\n" +
		"`Pattern.MatchItem` calls `extendedMatch` (`src/pattern.go:462`). " +
		"The `refs` query for `Match` returned `not_found`, so `Pattern.Match` call relationships " +
		"were established by grep and direct source reading (`src/pattern.go:404`)."
	if assessment := AssessRequiredFacets(intent, facetTurns(answer), answer); !assessment.Pass() {
		t.Fatalf("a source-verified call flow was reported as a missing caller facet: %s", assessment.Reason())
	}
}

// A capability bullet can put the capability name before a semicolon while
// the bounded remainder and recovery method follow it. The clause inherits the
// line's capability context and a directly-read-sites scope is resolved.
func TestRequiredFacetAcceptsRefsBulletLimitedToReadSites(t *testing.T) {
	intent := facetIntent(contract.FacetCallers)
	answer := "- **`refs`**: `BuildPattern` callers confirmed `Run→BuildPattern`; " +
		"`MatchItem` callers returned **0 bound edges** with many unresolved dynamic calls — incomplete, " +
		"so caller claims are limited to directly read sites in `matchChunk` and streaming filter " +
		"(`src/pattern.go:404`, `src/core.go:282`)."
	if assessment := AssessRequiredFacets(intent, facetTurns(answer), answer); !assessment.Pass() {
		t.Fatalf("a bounded refs report limited to directly read sites was reviewed: %s", assessment.Reason())
	}
}

// A single capability limitation can cover callers, references, and flow at
// once when the answer recovers the relationships by reading cited source.
func TestRequiredFacetAcceptsCombinedLimitationRecoveredByReadingSource(t *testing.T) {
	intent := facetIntent(contract.FacetCallers, contract.FacetReferences, contract.FacetFlow)
	answer := "`refs` (callers of `Pattern.MatchItem`) and the `investigate` flow query returned no bound call edges " +
		"(reported as incomplete/unresolved, not proof of absence). " +
		"I recovered the caller relationship (`matchChunk → MatchItem`, `src/pattern.go:404` and `:419`) by reading the source."
	if assessment := AssessRequiredFacets(intent, facetTurns(answer), answer); !assessment.Pass() {
		t.Fatalf("a combined capability limitation recovered by source was reviewed: %s", assessment.Reason())
	}
}

// A capability limitation recovered by direct source reads is complete even
// when the limitation names the requested caller/reference facet.
func TestRequiredFacetAcceptsCapabilityLimitationRecoveredBySourceReads(t *testing.T) {
	intent := facetIntent(contract.FacetCallers, contract.FacetReferences)
	answer := "`refs` `callers FuzzyMatchV2` returned only test callers; `callers MatchItem` returned `not_found`. " +
		"The `refs` misses are explained by dynamic dispatch; I recovered those edges by reading exact call sites (src/core.go:254, src/pattern.go:387). " +
		"`refs` could not establish production caller edges for the algorithm functions; those relationships rest on source reads."
	if assessment := AssessRequiredFacets(intent, facetTurns(answer), answer); !assessment.Pass() {
		t.Fatalf("a capability limitation recovered by source reads was reviewed: %s", assessment.Reason())
	}
}

// The repository's reference capability is spelled "refs" in tool output. An
// answer that reports its relationship results must satisfy the references
// facet without repeating the full word "references".
func TestRequiredFacetAcceptsRefsCapabilityReport(t *testing.T) {
	intent := facetIntent(contract.FacetReferences)
	answer := "`refs` confirmed `Run` calls `BuildPattern` at src/core.go:254 and `Pattern.MatchItem` calls `buildResult` at src/pattern.go:432.\n\n" +
		"Failure/limitation: refs for callers of MatchItem returned not_found, so I treated that as an incomplete graph result and verified those edges by direct reads instead."
	if assessment := AssessRequiredFacets(intent, facetTurns(answer), answer); !assessment.Pass() {
		t.Fatalf("a refs relationship report was reviewed: %s", assessment.Reason())
	}
}

// A verified mention in the same answer satisfies the facet even when another
// sentence uses a qualified form.
func TestRequiredFacetAcceptsObservedDeliverable(t *testing.T) {
	intent := facetIntent(contract.FacetCallers, contract.FacetTests)
	answer := "Callers: 13 direct callers. Tests: 4 associated test functions."
	if assessment := AssessRequiredFacets(intent, facetTurns(answer), answer); !assessment.Pass() {
		t.Fatalf("observed deliverables were reviewed: %s", assessment.Reason())
	}
}

// An omitted deliverable is a different failure from an explicitly unverified
// one, and the reason must name it.
func TestRequiredFacetRejectsOmittedDeliverable(t *testing.T) {
	intent := facetIntent(contract.FacetTests)
	answer := "This is a Next.js blog with a Markdown content pipeline."
	assessment := AssessRequiredFacets(intent, facetTurns(answer), answer)
	if assessment.Pass() || !strings.Contains(assessment.Reason(), "does not report") {
		t.Fatalf("omitted facet = %+v, want a missing-deliverable review", assessment)
	}
}

// A complete absence result is not uncertainty. The prior policy already
// accepts a bounded observation; the facet contract must not turn it into a
// review merely because the expected count is zero.
func TestRequiredFacetAcceptsBoundedZeroObservation(t *testing.T) {
	intent := facetIntent(contract.FacetTests)
	answer := "No test files were observed in the available inventory; test tooling was not inspected."
	if assessment := AssessRequiredFacets(intent, facetTurns(answer), answer); !assessment.Pass() {
		t.Fatalf("a bounded zero observation was reviewed: %s", assessment.Reason())
	}
}

// A flat absence claim contradicted by the run's own structural count is a
// completion veto, not a stylistic preference.
func TestRequiredFacetRejectsContradictedAbsence(t *testing.T) {
	intent := facetIntent(contract.FacetCallers)
	outcome := ToolOutcome{
		ToolName: "refs",
		Result:   Result{Text: "callers: 13 (direct)"},
	}
	answer := "NewOrder has no callers."
	assessment := AssessRequiredFacets(intent, facetTurns(answer, outcome), answer)
	if assessment.Pass() || !strings.Contains(assessment.Reason(), "reports 13") {
		t.Fatalf("contradicted absence = %+v, want a count contradiction", assessment)
	}
}

// A zero count reported by one tool query is not a repository-wide absence
// conclusion, so a positive count from another query must not contradict it.
func TestRequiredFacetDoesNotContradictReportedToolZero(t *testing.T) {
	intent := facetIntent(contract.FacetCallers, contract.FacetReferences)
	outcome := ToolOutcome{
		ToolName: "refs",
		Result:   Result{Text: "callers: 4 (direct)"},
	}
	answer := "`structure impact` parsed 103 files but reported `fzf.Pattern.MatchItem` with 0 callers/references. " +
		"`refs` confirmed the `BuildPattern` relationship at src/core.go:254."
	assessment := AssessRequiredFacets(intent, facetTurns(answer, outcome), answer)
	for _, issue := range assessment.Issues {
		if issue.Code == "required_facet_contradicted" {
			t.Fatalf("a reported tool zero was contradicted by another query: %+v", issue)
		}
	}
	if !assessment.Pass() {
		t.Fatalf("a truthful reported-zero sentence was reviewed: %s", assessment.Reason())
	}

	// The direct absence claim remains a contradiction.
	direct := facetIntent(contract.FacetCallers)
	directAnswer := "NewOrder has no callers."
	directAssessment := AssessRequiredFacets(direct, facetTurns(directAnswer, outcome), directAnswer)
	if directAssessment.Pass() {
		t.Fatal("a direct absence claim was excused as a reported tool zero")
	}
}

// A partial caller list is not the requested caller analysis. The answer may
// be honest about the gap, but honest incompleteness is still NEEDS_REVIEW.
func TestRequiredFacetRejectsPartialCallerList(t *testing.T) {
	intent := facetIntent(contract.FacetCallers)
	answer := "The search surfaced 13 references; only 3 call sites were named. " +
		"Production callers may exist but were not individually identified."
	assessment := AssessRequiredFacets(intent, facetTurns(answer), answer)
	if assessment.Pass() || !strings.Contains(assessment.Reason(), "incomplete") {
		t.Fatalf("partial caller list = %+v, want an incomplete-deliverable review", assessment)
	}
}

// Naming three of thirteen observed call sites without stating the total is
// the ERNIE failure: the answer reads as the caller analysis while omitting ten
// sites. A summary that states the total is accepted.
func TestRequiredFacetRejectsPartialObservedList(t *testing.T) {
	intent := contract.IntentContract{Kind: contract.ObjectiveInformational}
	intent.RequiredFacets = []contract.RequiredFacet{{Facet: contract.FacetCallers, Subject: "NewOrder"}}
	outcome := ToolOutcome{
		ToolName: "refs",
		Args:     map[string]any{"symbol": "NewOrder"},
		Result: Result{
			Text: "13 references for NewOrder",
			Details: map[string]any{
				"relation":         "references",
				"symbol":           "NewOrder",
				"total_references": 13,
			},
		},
	}
	partial := "Callers of NewOrder: 3 reference sites: backend/a_test.go:1, backend/b_test.go:2, backend/c_test.go:3."
	assessment := AssessRequiredFacets(intent, facetTurns(partial, outcome), partial)
	if assessment.Pass() || !strings.Contains(assessment.Reason(), "observed 13") {
		t.Fatalf("partial list = %+v, want an incomplete-list review", assessment)
	}
	summary := "13 callers, including backend/a_test.go:1 and backend/b_test.go:2."
	if assessment := AssessRequiredFacets(intent, facetTurns(summary, outcome), summary); !assessment.Pass() {
		t.Fatalf("a reported total was reviewed: %s", assessment.Reason())
	}
}

// A static-analysis caveat about dynamic dispatch is a limitation, not a
// partial list. The answer lists every observed static caller and states the
// total; it must not be forced into review for naming what static analysis
// cannot see.
func TestRequiredFacetAcceptsStaticCaveat(t *testing.T) {
	intent := contract.IntentContract{Kind: contract.ObjectiveInformational}
	intent.RequiredFacets = []contract.RequiredFacet{{Facet: contract.FacetCallers, Subject: "NewOrder"}}
	outcome := ToolOutcome{
		ToolName: "refs",
		Args:     map[string]any{"symbol": "NewOrder"},
		Result: Result{
			Text: "13 references for NewOrder",
			Details: map[string]any{
				"relation":         "references",
				"symbol":           "NewOrder",
				"total_references": 13,
			},
		},
	}
	answer := "Callers of NewOrder (13 static direct call sites):\n" +
		"- backend/a_test.go:1\n- backend/b_test.go:2\n- backend/c_test.go:3\n" +
		"Caveat: dynamic and indirect calls may exist but are not captured by static analysis."
	assessment := AssessRequiredFacets(intent, facetTurns(answer, outcome), answer)
	if !assessment.Pass() {
		t.Fatalf("a complete static list with a dispatch caveat was reviewed: %s", assessment.Reason())
	}
}

// A request that names no facet must not acquire obligations. This is the
// guard against turning an ordinary project overview into a checklist.
func TestRequiredFacetIgnoresRequestsWithNoFacet(t *testing.T) {
	intent := contract.IntentContract{Kind: contract.ObjectiveInformational}
	answer := "This project is a blog."
	if assessment := AssessRequiredFacets(intent, facetTurns(answer), answer); !assessment.Pass() {
		t.Fatalf("facet-free answer was reviewed: %s", assessment.Reason())
	}
}

// interfaceSelectorOutcome is the structural negative for a method declared on
// an interface: the selector is not an indexed symbol, but the base type is.
func interfaceSelectorOutcome(symbol string) ToolOutcome {
	return ToolOutcome{
		ToolName: "refs",
		Args:     map[string]any{"symbol": symbol, "relation": "callers"},
		Result: Result{
			Text: "status: not_found\nselector_base_kind: interface\n",
			Details: map[string]any{
				"status":           "not_found",
				"symbol":           symbol,
				"found":            false,
				"complete":         true,
				"truncated":        false,
				"parse_failures":   0,
				"total_edges":      0,
				"total_references": 0,
				"base_found":       true,
				"base_kind":        "interface",
				"base_selector":    "Saver",
				"base_symbol":      "iface.Saver",
			},
		},
	}
}

// An explicitly UNKNOWN requested facet completes when the run itself
// established that no offered structural lookup can bind it. The interface
// method selector is that case: the index carries the interface type, not the
// concrete dispatch.
func TestRequiredFacetAcceptsEstablishedInterfaceLimitation(t *testing.T) {
	intent := facetIntent(contract.FacetCallSites)
	intent.RequiredFacets[0].Subject = "Saver.Save"
	answer := "The call sites for Saver.Save are UNKNOWN; the static evidence resolves the Saver interface type but cannot bind a concrete dispatch."
	assessment := AssessRequiredFacets(intent, facetTurns(answer, interfaceSelectorOutcome("Saver.Save")), answer)
	if !assessment.Pass() {
		t.Fatalf("an established interface limitation was reviewed: %s", assessment.Reason())
	}
}

// The same honest answer without the runtime's negative is still a gap: the
// model cannot escape the facet by saying UNKNOWN on its own.
func TestRequiredFacetRejectsUnverifiedWithoutEstablishedLimitation(t *testing.T) {
	intent := facetIntent(contract.FacetCallSites)
	intent.RequiredFacets[0].Subject = "Saver.Save"
	answer := "The call sites for Saver.Save are UNKNOWN."
	assessment := AssessRequiredFacets(intent, facetTurns(answer), answer)
	if assessment.Pass() || !strings.Contains(assessment.Reason(), "unverified") {
		t.Fatalf("unestablished limitation = %+v, want an unverified-facet review", assessment)
	}
}

// A limitation for a different symbol cannot excuse this facet. The runtime's
// negative must name the subject the request asked about.
func TestRequiredFacetRejectsLimitationForAnotherSubject(t *testing.T) {
	intent := facetIntent(contract.FacetCallSites)
	intent.RequiredFacets[0].Subject = "Saver.Save"
	answer := "The call sites for Saver.Save are UNKNOWN."
	assessment := AssessRequiredFacets(intent,
		facetTurns(answer, interfaceSelectorOutcome("Other.Save")), answer)
	if assessment.Pass() {
		t.Fatal("an unrelated interface negative excused the requested facet")
	}
}

// A non-interface not_found is an absent symbol, not an established
// limitation. It must not make an UNKNOWN answer complete.
func TestRequiredFacetRejectsAbsentSymbolAsLimitation(t *testing.T) {
	intent := facetIntent(contract.FacetCallSites)
	intent.RequiredFacets[0].Subject = "Saver.Save"
	outcome := interfaceSelectorOutcome("Saver.Save")
	details := outcome.Result.Details.(map[string]any)
	details["base_kind"] = "type"
	answer := "The call sites for Saver.Save are UNKNOWN."
	assessment := AssessRequiredFacets(intent, facetTurns(answer, outcome), answer)
	if assessment.Pass() {
		t.Fatal("an absent-symbol result excused the requested facet")
	}
}

// A run that observed a positive call-site item has enough evidence to answer;
// an interface negative elsewhere in the run must not excuse an UNKNOWN answer
// that ignores it.
func TestRequiredFacetDoesNotExcuseUnverifiedWhenEvidenceExists(t *testing.T) {
	intent := facetIntent(contract.FacetCallSites)
	intent.RequiredFacets[0].Subject = "Saver.Save"
	positive := ToolOutcome{
		ToolName: "refs",
		Args:     map[string]any{"symbol": "Saver.Save", "relation": "references"},
		Result: Result{Text: "references: 1", Details: map[string]any{
			"relation": "references", "total_references": 1, "symbol": "Saver.Save",
		}},
	}
	answer := "The call sites for Saver.Save are UNKNOWN."
	assessment := AssessRequiredFacets(intent,
		facetTurns(answer, interfaceSelectorOutcome("Saver.Save"), positive), answer)
	if assessment.Pass() {
		t.Fatal("an observed call site was excused by an unrelated interface negative")
	}
}

// The projection records the runtime limitation at request time. The answer
// audit reads that recorded fact, not the turn history, so a host that projects
// once still accepts the honest UNKNOWN after the evidence is compacted.
func TestRequiredFacetAcceptsProjectedLimitationWithoutTurns(t *testing.T) {
	intent := facetIntent(contract.FacetCallSites)
	intent.RequiredFacets[0].Subject = "Saver.Save"
	answer := "The call sites for Saver.Save are UNKNOWN."
	limits := GroundingLimits{UnresolvedFacets: []string{"facet:relationship"}}
	assessment := AssessRequiredFacetsWithLimits(intent, facetTurns(answer), answer, limits)
	if !assessment.Pass() {
		t.Fatalf("a projected limitation was reviewed: %s", assessment.Reason())
	}
}

// A limit for an unrelated facet does not excuse the requested one.
func TestProjectedLimitationMustCoverTheFacet(t *testing.T) {
	intent := facetIntent(contract.FacetTests)
	answer := "The tests are UNKNOWN."
	limits := GroundingLimits{UnresolvedFacets: []string{"facet:relationship"}}
	assessment := AssessRequiredFacetsWithLimits(intent, facetTurns(answer), answer, limits)
	if assessment.Pass() {
		t.Fatal("a relationship limitation excused a test facet")
	}
}

// A projected relationship limitation covers the unbound remainder of a
// callers list. The answer names the direct caller and states that dynamic
// dispatch remains unobserved; demanding a complete list asks for an edge the
// runtime already established no offered lookup can produce.
func TestProjectedLimitationAcceptsPartialCallerList(t *testing.T) {
	intent := contract.IntentContract{Kind: contract.ObjectiveInformational}
	intent.RequiredFacets = []contract.RequiredFacet{{Facet: contract.FacetCallers, Subject: "NewOrder"}}
	outcome := ToolOutcome{
		ToolName: "refs",
		Args:     map[string]any{"symbol": "NewOrder"},
		Result: Result{
			Text: "1 reference for NewOrder; 10 dynamic calls unresolved",
			Details: map[string]any{
				"relation":      "callers",
				"symbol":        "NewOrder",
				"total_edges":   1,
				"dynamic_calls": 10,
			},
		},
	}
	answer := "Callers of NewOrder include service/order.go:12 but remain unverified for 3 static call sites and 10 dynamic calls."
	limits := GroundingLimits{UnresolvedFacets: []string{"facet:relationship"}}
	assessment := AssessRequiredFacetsWithLimits(intent, facetTurns(answer, outcome), answer, limits)
	if !assessment.Pass() {
		t.Fatalf("a partial caller list with a projected limitation was reviewed: %s", assessment.Reason())
	}
}

// A refusal that asks the user to paste source is not a traced flow. The flow
// deliverable must be reported from observations, not deferred back to the user.
func TestRequiredFlowFacetRejectsAccessRefusal(t *testing.T) {
	intent := facetIntent(contract.FacetFlow)
	answer := "I can't trace that call path in this turn: no repository tools are available here. If you paste the relevant files, I can walk the path hop by hop."
	assessment := AssessRequiredFacets(intent, facetTurns(answer), answer)
	if assessment.Pass() || !strings.Contains(assessment.Reason(), "unverified") {
		t.Fatalf("access refusal = %+v, want an unverified-flow review", assessment)
	}
}

// Session 3080: a scope limitation about an unrelated path used the facet
// word inside its causal explanation. The uncertainty ("was not inspected")
// qualifies src/protector, not the references deliverable, so an answer with
// positive reference reports passes; before the clause scoping the run was
// withheld as an unverified-references answer.
func TestRequiredFacetScopeLimitationAboutAnotherSubjectDoesNotTripTheFacet(t *testing.T) {
	intent := facetIntent(contract.FacetReferences)
	answer := "## Concrete call/reference relationships\n\n" +
		"`main()` calls `fzf.ParseOptions` and `fzf.Run` (`main.go`). " +
		"`patternBuilder` calls `BuildPattern` (`src/core.go`).\n\n" +
		"- **Observed source limitation:** `src/protector`, named in the evidence frontier, was not inspected because no matching-pipeline reference to it was observed in the files read.\n" +
		"- The relationships above were established from observed source call sites."
	if assessment := AssessRequiredFacets(intent, facetTurns(answer), answer); !assessment.Pass() {
		t.Fatalf("a scope limitation about another path was read as an unverified references facet: %s", assessment.Reason())
	}

	// The facet word in the main clause is still a gap claim, causal clause or
	// not.
	gap := "References remain unverified because no matching-pipeline reference was observed."
	if assessment := AssessRequiredFacets(intent, facetTurns(gap), gap); assessment.Pass() {
		t.Fatal("an unverified-references statement in the main clause passed")
	}
}

// Session 3079: repair narration leaked into the answer prose. "Verifying
// callers ... reading the truncated flow tails the prior draft left
// incomplete" narrates work in progress and the previous draft's condition;
// it does not assert that the callers or flow facet is unverified.
func TestRequiredFacetProcessNarrationDoesNotTripTheFacet(t *testing.T) {
	intent := facetIntent(contract.FacetFlow, contract.FacetCallers)
	answer := "## Flow facet — established from observed source call sites\n\n" +
		"The flow, in order, is: `main()` → `fzf.ParseOptions` → `fzf.Run` (`main.go`), then the matcher loop in `src/matcher.go`.\n\n" +
		"## Callers facet — established from observed source call sites\n\n" +
		"- `main()` is the caller of `fzf.ParseOptions` (`main.go`).\n" +
		"- `Matcher.Reset` is the caller of `patternBuilder` (`src/matcher.go`).\n\n" +
		"Verifying callers for the key matching functions and reading the truncated flow tails the prior draft left incomplete."
	if assessment := AssessRequiredFacets(intent, facetTurns(answer), answer); !assessment.Pass() {
		t.Fatalf("process narration was read as an unverified facet: %s", assessment.Reason())
	}

	// A deliverable gap does not open with a participle; the sentence after
	// the narration separator asserts the facet's state in its own clause.
	gap := "Verifying callers next; the remaining callers remain unverified."
	if assessment := AssessRequiredFacets(intent, facetTurns(gap), gap); assessment.Pass() {
		t.Fatal("an unverified-callers statement passed as narration")
	}
}

// Session 3082: the request asked for "call/reference relationship" evidence;
// the answer reported "call relationships" with full coordinates and never
// used the word "reference". The request equates the two, so the answer-side
// references mapping must accept the combined phrasing the callers mapping
// already accepts.
func TestRequiredFacetAcceptsCallRelationshipPhrasingAsReferences(t *testing.T) {
	intent := facetIntent(contract.FacetReferences)
	answer := "## Call/reference relationships\n\n" +
		"- `main()` calls `fzf.ParseOptions` (`main.go:60`).\n" +
		"- `Matcher.Reset` calls `patternBuilder` (`src/matcher.go:210`).\n" +
		"- `MatchItem` calls `extendedMatch` (`src/pattern.go:462`)."
	if assessment := AssessRequiredFacets(intent, facetTurns(answer), answer); !assessment.Pass() {
		t.Fatalf("a call-relationship report was read as a missing references facet: %s", assessment.Reason())
	}

	// Silence is still missing: only the phrasing widened, not the reporting
	// requirement.
	silent := "The pipeline stages are main, core, pattern, and matcher."
	if assessment := AssessRequiredFacets(intent, facetTurns(silent), silent); assessment.Pass() {
		t.Fatal("an answer with no relationship report satisfied the references facet")
	}
}

// A traced chain with source coordinates satisfies the flow deliverable.
func TestRequiredFlowFacetAcceptsObservedChain(t *testing.T) {
	intent := facetIntent(contract.FacetFlow)
	answer := "Flow: Handler.ServeHTTP at api/http.go:17 calls Service.Commit at service/service.go:12, which calls Store.Save at store/store.go:12."
	if assessment := AssessRequiredFacets(intent, facetTurns(answer), answer); !assessment.Pass() {
		t.Fatalf("observed flow was reviewed: %s", assessment.Reason())
	}
}

// "No tests were executed" is a statement about execution, not a claim that the
// repository contains no tests. A run that observed test declarations must not
// turn that limitation into a contradiction.
func TestNoTestsExecutedIsNotATestInventoryAbsence(t *testing.T) {
	intent := facetIntent(contract.FacetTests)
	turns := facetTurns("", ToolOutcome{
		CallID: "structure-1", ToolName: "structure",
		Result: Result{Text: "tests: 12\n", Details: map[string]any{"tests": 12}},
	})
	answer := "No tests were executed (ASK is read-only), so pass/fail is reasoned from source."
	if assessment := AssessRequiredFacets(intent, turns, answer); !assessment.Pass() {
		t.Fatalf("an execution limitation was treated as a test-inventory absence: %s", assessment.Reason())
	}
	absence := "No tests exist in this repository."
	if assessment := AssessRequiredFacets(intent, turns, absence); assessment.Pass() {
		t.Fatal("a false test-inventory absence was accepted")
	}
}

// Session 3090: the request named no symbol, the run queried callers of four
// different symbols (0, 4, 0 and 9 edges), and the answer reported every query
// outcome without enumerating one query's edges. The largest single-symbol
// query was attributed to the facet as "the run observed 9", refusing an
// accurate per-query report as a partial list of a list nobody requested.
func TestRequiredFacetDoesNotAttributeCountAcrossDistinctSymbolQueries(t *testing.T) {
	intent := facetIntent(contract.FacetCallers)
	answer := "- Structural `refs` bound `Run` → `BuildPattern` lexically, but returned **zero edges** for callers of `Pattern.MatchItem` and of `Matcher.Reset`, and only test callers for `FuzzyMatchV2`. " +
		"Those gaps are incomplete evidence, not proof of absence."
	query := func(symbol string, edges int) ToolOutcome {
		return ToolOutcome{
			ToolName: "refs",
			Args:     map[string]any{"relation": "callers", "symbol": symbol},
			Result: Result{
				Text: "query: callers " + symbol + "\ntarget_symbol: " + symbol,
				Details: map[string]any{
					"relation": "callers", "symbol": symbol,
					"total_edges": edges, "total_references": 0,
				},
			},
		}
	}
	turns := facetTurns("",
		query("Pattern.MatchItem", 0),
		query("BuildPattern", 4),
		query("Matcher.Reset", 0),
		query("FuzzyMatchV2", 9),
	)
	if assessment := AssessRequiredFacets(intent, turns, answer); !assessment.Pass() {
		t.Fatalf("distinct symbol queries were attributed to the facet: %s", assessment.Reason())
	}
}

// The narrowing is attribution, not a disabled completeness check: a
// subjectless request whose run observed one subject still owes the full list
// or the total.
func TestRequiredFacetStillCatchesPartialListForSingleObservedSubject(t *testing.T) {
	intent := facetIntent(contract.FacetCallers)
	outcome := ToolOutcome{
		ToolName: "refs",
		Args:     map[string]any{"symbol": "NewOrder", "relation": "callers"},
		Result: Result{
			Text: "query: callers NewOrder\ntarget_symbol: NewOrder",
			Details: map[string]any{
				"relation": "callers", "symbol": "NewOrder", "total_edges": 13,
			},
		},
	}
	answer := "Callers of NewOrder: backend/a_test.go:1, backend/b_test.go:2, backend/c_test.go:3."
	assessment := AssessRequiredFacets(intent, facetTurns(answer, outcome), answer)
	if assessment.Pass() || !strings.Contains(assessment.Reason(), "observed 13") {
		t.Fatalf("single-subject partial list = %+v, want an incomplete-list review", assessment)
	}
}

func facetCallerEdge(path string, line, callLine int, symbol string) map[string]any {
	return map[string]any{
		"caller": map[string]any{
			"path": path, "line": line, "symbol": symbol, "package": "order",
		},
		"call_path": path, "call_line": callLine,
	}
}

func facetCallerOutcome(symbol string, edges ...map[string]any) ToolOutcome {
	return ToolOutcome{
		ToolName: "refs",
		Args:     map[string]any{"relation": "callers", "symbol": symbol},
		Result: Result{
			Text: "query: callers " + symbol + "\ntarget_symbol: " + symbol,
			Details: map[string]any{
				"relation":    "callers",
				"symbol":      symbol,
				"total_edges": len(edges),
				"edges":       edges,
			},
		},
	}
}

// Session 3090: completeness counted the answer's path:line renderings, not
// the items it presented. A complete caller list written as symbols and paths
// (or as bare paths, or at the call-site lines instead of the declaration
// lines) counted as zero and was refused as a partial list.
func TestRequiredFacetCountsCallerItemsInAnyRendering(t *testing.T) {
	intent := contract.IntentContract{Kind: contract.ObjectiveInformational}
	intent.RequiredFacets = []contract.RequiredFacet{{Facet: contract.FacetCallers, Subject: "NewOrder"}}
	outcome := facetCallerOutcome("NewOrder",
		facetCallerEdge("backend/order/create.go", 42, 55, "CreateOrder"),
		facetCallerEdge("backend/order/update.go", 17, 20, "UpdateOrder"),
		facetCallerEdge("backend/order/cancel.go", 9, 12, "CancelOrder"),
	)
	renders := map[string]string{
		"symbol and path": "Callers of NewOrder: `CreateOrder` (backend/order/create.go), `UpdateOrder` (backend/order/update.go), and `CancelOrder` (backend/order/cancel.go).",
		"paths":           "Callers of NewOrder are in backend/order/create.go, backend/order/update.go, and backend/order/cancel.go.",
		"call sites":      "Callers of NewOrder: backend/order/create.go:55, backend/order/update.go:20, backend/order/cancel.go:12.",
		"declarations":    "Callers of NewOrder: backend/order/create.go:42, backend/order/update.go:17, backend/order/cancel.go:9.",
	}
	for name, answer := range renders {
		if assessment := AssessRequiredFacets(intent, facetTurns(answer, outcome), answer); !assessment.Pass() {
			t.Errorf("%s rendering of the complete caller list was reviewed: %s", name, assessment.Reason())
		}
	}
}

// The item-aware count is still a completeness check: a partial list in any
// rendering is reviewed, and unrelated coordinates are not credit for items
// the answer never named.
func TestRequiredFacetPartialCallerRenderingIsStillReviewed(t *testing.T) {
	intent := contract.IntentContract{Kind: contract.ObjectiveInformational}
	intent.RequiredFacets = []contract.RequiredFacet{{Facet: contract.FacetCallers, Subject: "NewOrder"}}
	outcome := facetCallerOutcome("NewOrder",
		facetCallerEdge("backend/order/create.go", 42, 55, "CreateOrder"),
		facetCallerEdge("backend/order/update.go", 17, 20, "UpdateOrder"),
		facetCallerEdge("backend/order/cancel.go", 9, 12, "CancelOrder"),
	)
	partial := "Callers of NewOrder include `CreateOrder` (backend/order/create.go)."
	assessment := AssessRequiredFacets(intent, facetTurns(partial, outcome), partial)
	if assessment.Pass() || !strings.Contains(assessment.Reason(), "observed 3") {
		t.Fatalf("partial caller rendering = %+v, want an incomplete-list review", assessment)
	}
	unrelated := "Callers of NewOrder are described next to backend/other.go:10, backend/other.go:20, backend/other.go:30."
	assessment = AssessRequiredFacets(intent, facetTurns(unrelated, outcome), unrelated)
	if assessment.Pass() || !strings.Contains(assessment.Reason(), "observed 3") {
		t.Fatalf("unrelated coordinates were counted as caller items: %+v", assessment)
	}
}

// "three call sites" states the observed total as clearly as "3 call sites".
func TestRequiredFacetAcceptsSpelledOutObservedTotal(t *testing.T) {
	intent := contract.IntentContract{Kind: contract.ObjectiveInformational}
	intent.RequiredFacets = []contract.RequiredFacet{{Facet: contract.FacetCallers, Subject: "NewOrder"}}
	outcome := facetCallerOutcome("NewOrder",
		facetCallerEdge("backend/order/create.go", 42, 55, "CreateOrder"),
		facetCallerEdge("backend/order/update.go", 17, 20, "UpdateOrder"),
		facetCallerEdge("backend/order/cancel.go", 9, 12, "CancelOrder"),
	)
	summary := "Callers of NewOrder: three call sites, including `CreateOrder` (backend/order/create.go)."
	if assessment := AssessRequiredFacets(intent, facetTurns(summary, outcome), summary); !assessment.Pass() {
		t.Fatalf("a spelled-out total was not recognized: %s", assessment.Reason())
	}
	wrong := "Callers of NewOrder: two call sites, including `CreateOrder` (backend/order/create.go)."
	if assessment := AssessRequiredFacets(intent, facetTurns(wrong, outcome), wrong); assessment.Pass() {
		t.Fatal("a mismatched spelled-out total passed")
	}
}

// A reference list rendered by path is the same evidence as one rendered by
// coordinate; a partial path list is still reviewed.
func TestRequiredFacetCountsReferenceItemsByPathOrCoordinate(t *testing.T) {
	intent := facetIntent(contract.FacetReferences)
	outcome := ToolOutcome{
		ToolName: "refs",
		Args:     map[string]any{"relation": "references", "symbol": "NewOrder"},
		Result: Result{
			Text: "query: references NewOrder\ntarget_symbol: NewOrder",
			Details: map[string]any{
				"relation": "references", "symbol": "NewOrder", "total_references": 2,
				"references": []map[string]any{
					{"path": "backend/a.go", "line": 10},
					{"path": "backend/b.go", "line": 20},
				},
			},
		},
	}
	complete := "References to NewOrder: backend/a.go and backend/b.go."
	if assessment := AssessRequiredFacets(intent, facetTurns(complete, outcome), complete); !assessment.Pass() {
		t.Fatalf("path-rendered references were not counted: %s", assessment.Reason())
	}
	partial := "References to NewOrder: backend/a.go."
	assessment := AssessRequiredFacets(intent, facetTurns(partial, outcome), partial)
	if assessment.Pass() || !strings.Contains(assessment.Reason(), "observed 2") {
		t.Fatalf("partial references = %+v, want an incomplete-list review", assessment)
	}
}

// A coordinate's line number is not a stated total: "backend/a_test.go:13"
// does not report that the run observed 13 callers.
func TestRequiredFacetCoordinateLineDoesNotStateObservedTotal(t *testing.T) {
	intent := contract.IntentContract{Kind: contract.ObjectiveInformational}
	intent.RequiredFacets = []contract.RequiredFacet{{Facet: contract.FacetCallers, Subject: "NewOrder"}}
	outcome := ToolOutcome{
		ToolName: "refs",
		Args:     map[string]any{"symbol": "NewOrder", "relation": "references"},
		Result: Result{
			Text: "query: references NewOrder\ntarget_symbol: NewOrder",
			Details: map[string]any{
				"relation": "references", "symbol": "NewOrder", "total_references": 13,
			},
		},
	}
	answer := "Callers of NewOrder: backend/a_test.go:13."
	assessment := AssessRequiredFacets(intent, facetTurns(answer, outcome), answer)
	if assessment.Pass() || !strings.Contains(assessment.Reason(), "observed 13") {
		t.Fatalf("a coordinate line number was read as the observed total: %+v", assessment)
	}
}
