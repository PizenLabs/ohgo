package agent

import (
	"strings"
	"testing"
)

// Session 295: a metadata survey read a manifest, a README-shaped requirement
// doc, two route files, and directory listings, then attributed a build-time
// search index to lib/search.ts and lib/content.ts. Neither file was opened;
// the citations made an inference look inspected. The answer was marked
// proven.
func TestCitedPathRequiresSourceObservation(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimListing(".", "app/\ncomponents/\ncontent/\nlib/\nstore/\npackage.json\n"),
		claimRead("package.json", `{"dependencies":{"flexsearch":"^0.8.212","next":"16.2.4"}}`, 92),
		claimRead("docs/requirement.md", "Final Tech Stack\n\nCore Framework\n\n* Next.js\n", 222),
		claimRead("app/page.tsx", "export default function HomePage() { return null }\n", 14),
	}}}
	answer := strings.Join([]string{
		"anxng is a personal blog built as a Next.js 16 static site.",
		"State: Zustand (store/ui.ts) for UI mode and selection.",
		"Search: FlexSearch with a build-time prebuilt index (lib/search.ts, lib/content.ts).",
	}, "\n\n")

	assessment := AssessGrounding(claimContract(), turns, answer)
	if assessment.Pass() {
		t.Fatal("citations of unopened source files were accepted as evidence")
	}
	found := false
	for _, issue := range assessment.Issues {
		if issue.Code == "unsupported_source_citation" {
			found = true
		}
	}
	if !found {
		t.Fatalf("issues = %+v, want unsupported_source_citation", assessment.Issues)
	}
	reason := strings.ToLower(assessment.Reason())
	for _, want := range []string{"lib/search.ts", "never opened"} {
		if !strings.Contains(reason, want) {
			t.Fatalf("reason = %q, want %q", assessment.Reason(), want)
		}
	}
	if verdict := claimVerdict(turns, answer); verdict.Complete() {
		t.Fatal("an answer citing unopened files completed")
	}
}

// The same sentence is supported once the cited file is opened: the audit
// gates the citation, not the topic.
func TestCitedPathWithSourceReadCompletes(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimListing(".", "lib/\npackage.json\n"),
		claimRead("package.json", `{"dependencies":{"flexsearch":"^0.8.212"}}`, 92),
		claimRead("lib/search.ts",
			"\"use client\"\n\nlet index = null\n\nexport function initSearchIndex(docs) { index = new FlexSearch.Document({}) }\n",
			60),
	}}}
	answer := "Search uses FlexSearch, with the index built in the browser (lib/search.ts)."
	if issues := AssessGrounding(claimContract(), turns, answer).Issues; len(issues) != 0 {
		t.Fatalf("a citation backed by the file's source was reviewed: %+v", issues)
	}
	if verdict := claimVerdict(turns, answer); !verdict.Complete() {
		t.Fatalf("a supported citation was reviewed: %s", verdict.Reason)
	}
}

// A route table, a directory, or a path mentioned in prose stays out of the
// review when the sentence makes no content claim about it: those are
// inventory statements, and forcing them to be read would turn every survey
// answer into a review. A sentence that asserts where behavior lives ("search
// lives in lib/search.ts") is not an inventory statement — a listing cannot
// establish it — so it now needs the file, citation form or not.
func TestProsePathMentionIsNotACitation(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimListing(".", "app/\ncomponents/\nlib/\npackage.json\n"),
		claimRead("package.json", `{"dependencies":{"next":"16.2.4"}}`, 92),
		claimRead("app/page.tsx", "export default function Page() { return null }\n", 14),
	}}}
	routes := "Routes: / (app/page.tsx), /posts/[slug], and /info."
	if issues := AssessGrounding(claimContract(), turns, routes).Issues; len(issues) != 0 {
		t.Fatalf("inventory prose mentions were treated as citations: %+v", issues)
	}

	// A behavior-location claim needs the file even without the citation form.
	located := "Search lives in lib/search.ts."
	if issues := AssessGrounding(claimContract(), turns, located).Issues; len(issues) == 0 {
		t.Fatal("a behavior-location claim about an unopened path passed")
	}
	opened := []Turn{{Results: append(turns[0].Results, ToolOutcome{
		ToolName: "read",
		Args:     map[string]any{"path": "lib/search.ts"},
		Result:   Result{Text: "export function search() {}\n"},
	})}}
	if issues := AssessGrounding(claimContract(), opened, located).Issues; len(issues) != 0 {
		t.Fatalf("an opened file did not support the location claim: %+v", issues)
	}
}

// A source file paged through a shell content reader was opened. Treating the
// `sed` observation as a listing forced a false review even though the cited
// path's contents were in the run.
func TestBashSourceReadSupportsCitation(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{{
		ToolName: "bash",
		Args:     map[string]any{"command": "cd backend && sed -n 200,400p checkout/app/checkout.go"},
		Result:   Result{Text: "package app\n\nfunc Place() {}\n"},
	}}}}
	if issue := citationClaimIssue("Place calls Reserve before Save (checkout/app/checkout.go).", turns); issue != nil {
		t.Fatalf("a shell source read was treated as an unopened citation: %+v", issue)
	}
	// A command that only lists the path does not count.
	listing := []Turn{{Results: []ToolOutcome{{
		ToolName: "bash",
		Args:     map[string]any{"command": "ls checkout/app/checkout.go"},
		Result:   Result{Text: "checkout/app/checkout.go\n"},
	}}}}
	if issue := citationClaimIssue("Place calls Reserve before Save (checkout/app/checkout.go).", listing); issue == nil {
		t.Fatal("a listing was treated as a source observation")
	}
}

// A grep hit is a source observation of the matched lines. The model traced an
// event through `grep -rn "OrderPaid"`, cited the file with the line range the
// search reported, and was told the file was never opened. When the cited
// window contains an observed match, the citation is supported; a listing, a
// match outside the window, or a bare path still is not.
func TestGrepLineMatchSupportsCitation(t *testing.T) {
	grep := []Turn{{Results: []ToolOutcome{{
		ToolName: "bash",
		Args:     map[string]any{"command": "cd backend && grep -rn \"OrderPaid\" --include=*.go ."},
		Result: Result{
			Text: "./fulfillment/app/service.go:490:\t\t\ts.publisher.Publish(ctx, integration.OrderShipped{\n" +
				"./fulfillment/app/service.go:497:\t\t\ts.publisher.Publish(ctx, integration.OrderDelivered{\n",
			Executes: true, Finished: true,
		},
	}}}}
	sentence := "Fulfillment publishes OrderShipped and OrderDelivered (`fulfillment/app/service.go:490-502`)."
	if issue := citationClaimIssue(sentence, grep); issue != nil {
		t.Fatalf("an observed grep window was treated as an unopened citation: %+v", issue)
	}

	// A listing names the path but observes no line.
	listing := []Turn{{Results: []ToolOutcome{{
		ToolName: "bash",
		Args:     map[string]any{"command": "find backend -name service.go"},
		Result:   Result{Text: "backend/fulfillment/app/service.go\n", Executes: true, Finished: true},
	}}}}
	if issue := citationClaimIssue(sentence, listing); issue == nil {
		t.Fatal("a listing was accepted as a source observation")
	}

	// The observed match is outside the cited window.
	outside := "Fulfillment publishes events (`fulfillment/app/service.go:600-610`)."
	if issue := citationClaimIssue(outside, grep); issue == nil {
		t.Fatal("a match outside the cited line window supported the citation")
	}
}

// A path named to say it was not opened is a limitation, not a citation. The
// corrected deep answer listed the next files to inspect and was reviewed as if
// it had presented them as evidence.
func TestUnopenedPathIsNotACitation(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{claimListing("lib", "app.ts\n")}}}
	limitation := "The orchestrator (`lib/app.ts`) was not opened either."
	if issue := citationClaimIssue(limitation, turns); issue != nil {
		t.Fatalf("an explicit limitation was treated as a citation: %+v", issue)
	}
	claim := "Search lives in lib/app.ts (lib/app.ts)."
	if issue := citationClaimIssue(claim, turns); issue == nil {
		t.Fatal("a real citation of an unopened path was accepted")
	}
}

// Session 1336: the answer listed files the run had observed through a
// directory listing and cited each name in parentheses. A listing proves the
// path exists, so a sentence that claims only presence is supported by it. The
// same citation attached to a role or behavior claim still requires the file's
// content, and an existence claim about a path no listing named is unsupported.
func TestPlannedPathPointerIsNotCitation(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{claimListing(".", ".\n")}}}
	for _, sentence := range []string{
		"The proposed `js/track.js` is a planned path that does not exist in the workspace yet and owns geometry.",
		"The proposed new files include `js/audio.js` for synthesized sound.",
		"The file `js/ui.js` is an unverified pointer until BUILD creates it.",
	} {
		if issue := citationClaimIssue(sentence, turns); issue != nil {
			t.Fatalf("planned path sentence was treated as a citation: %+v (%s)", issue, sentence)
		}
	}
}

func TestListingSupportsExistenceCitation(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimListing(".", "benchmark.py\ninstall.sh\nlib/search.ts\n"),
	}}}
	cases := []struct {
		name      string
		sentence  string
		wantIssue bool
	}{
		{
			name:     "presence only",
			sentence: "The repository root contains the automation files (install.sh, benchmark.py).",
		},
		{
			name:      "role claim",
			sentence:  "The repository root contains a search wrapper (lib/search.ts).",
			wantIssue: true,
		},
		{
			name:      "behavior claim",
			sentence:  "The repository root includes a wrapper that uses FlexSearch (lib/search.ts).",
			wantIssue: true,
		},
		{
			name:      "unlisted path",
			sentence:  "The repository root contains the release tooling (release.sh).",
			wantIssue: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			issue := citationClaimIssue(tc.sentence, turns)
			if tc.wantIssue && issue == nil {
				t.Fatalf("citation %q was accepted without reading the file", tc.sentence)
			}
			if !tc.wantIssue && issue != nil {
				t.Fatalf("listing-backed existence claim %q was reviewed: %+v", tc.sentence, issue)
			}
		})
	}
}

// The structural index binds a callee to its declaration coordinate from real
// source. Treating that edge as "the file was never opened" forced the model
// to re-read evidence the run already held (session 3069: MatchItem ->
// buildResult at src/result.go:32 was bound by a refs call and still audited
// as an unopened citation).
func TestStructuralEdgeSupportsCitation(t *testing.T) {
	refs := []Turn{{Results: []ToolOutcome{{
		ToolName: "refs",
		Args:     map[string]any{"query": "callees Pattern.MatchItem"},
		Result: Result{
			Text: "status: ok\nedges:\n" +
				"  - caller: MatchItem\n    caller_path: src/pattern.go\n    caller_line: 429\n" +
				"    callee: buildResult\n    callee_path: src/result.go\n    callee_line: 32\n" +
				"    call: src/pattern.go:432:9\n    certainty: static\n",
		},
	}}}}
	sentence := "MatchItem delegates the match to buildResult (src/result.go:32)."
	if issue := citationClaimIssue(sentence, refs); issue != nil {
		t.Fatalf("a statically bound callee edge was treated as an unopened citation: %+v", issue)
	}

	// The same output naming the path without a line binding is a name, not
	// content.
	nameOnly := []Turn{{Results: []ToolOutcome{{
		ToolName: "refs",
		Result:   Result{Text: "module: example.com/repo\nreferences:\n  - path: src/result.go\n"},
	}}}}
	if issue := citationClaimIssue(sentence, nameOnly); issue == nil {
		t.Fatal("a path named without a line binding supported a content citation")
	}
}

// The repository's grouped grep renderer puts the path on a header line and
// the matched lines underneath. The audit's earlier single-line parser never
// saw those matches, so a grep-backed citation was flagged as unopened even
// though the matched lines were in the run.
func TestGroupedGrepSupportsCitation(t *testing.T) {
	grep := []Turn{{Results: []ToolOutcome{{
		ToolName: "grep",
		Result: Result{
			Text: "src/options.go:\n" +
				"  744: DefaultFuzzyAlgo = algo.FuzzyMatchV2\n" +
				"  960: return algo.FuzzyMatchV1\n" +
				"  962: return algo.FuzzyMatchV2\n",
		},
	}}}}
	sentence := "The default algorithm is FuzzyMatchV2 (src/options.go:744)."
	if issue := citationClaimIssue(sentence, grep); issue != nil {
		t.Fatalf("a grouped grep observation was treated as an unopened citation: %+v", issue)
	}

	// A line bound outside the cited window is not evidence for it.
	outside := "The default algorithm is FuzzyMatchV2 (src/options.go:100-110)."
	if issue := citationClaimIssue(outside, grep); issue == nil {
		t.Fatal("a grouped grep match outside the cited window supported the citation")
	}
}

// Recognition is content-based: any observation carrying an exact path:line
// coordinate counts, whatever tool produced it.
func TestInlineCoordinateFromAnyToolSupportsCitation(t *testing.T) {
	structure := []Turn{{Results: []ToolOutcome{{
		ToolName: "structure",
		Result:   Result{Text: "src/result.go:32: func buildResult(item *Item, offset Offset, bonus int) Result\n"},
	}}}}
	if issue := citationClaimIssue("The match result is built at (src/result.go:32).", structure); issue != nil {
		t.Fatalf("an exact coordinate was treated as an unopened citation: %+v", issue)
	}

	// A longer path containing the cited name is not the cited path.
	prefix := []Turn{{Results: []ToolOutcome{{
		ToolName: "grep",
		Result:   Result{Text: "src/myresult.go:32: func other() {}\n"},
	}}}}
	if issue := citationClaimIssue("The match result is built at (src/result.go:32).", prefix); issue == nil {
		t.Fatal("a longer path's coordinate supported a citation of a different path")
	}
}

// The plan preflight and the prose audit must judge the same claim the same
// way. Session 3084's plan claimed "src/pattern.go defines Pattern.Match at
// lines 343-361" (accepted, symbols-backed), then the prose presented the same
// path as observed behavior and was refused. The citation rule now keys on the
// sentence's substance — a content predicate about the path — not on whether
// the model happened to wrap the path in parentheses, so both audits agree and
// the plan refuses the claim before any prose is written.
func TestCitationSubstanceNotFormatting(t *testing.T) {
	// A bare mention with a content predicate is evidence-pointing: the plan
	// claim and the parenthesized prose form get the same refusal.
	claim := "src/pattern.go defines Pattern.Match at lines 343-361."
	if issue := citationClaimIssue(claim, nil); issue == nil {
		t.Fatal("a bare content claim about an unopened path was accepted")
	}
	prose := "`Pattern.Match` in `src/pattern.go:343-361` calls `matchChunk` at line 355."
	if issue := citationClaimIssue(prose, nil); issue == nil {
		t.Fatal("a bare behavior mention of an unopened path was accepted")
	}
	if issue := citationClaimIssue("`Pattern.Match` in (`src/pattern.go:343-361`) does bitmap cache `Lookup`/`Search`.", nil); issue == nil {
		t.Fatal("the parenthesized form of the same behavior mention was accepted")
	}

	// The claim is satisfied by an opened file.
	opened := []Turn{{Results: []ToolOutcome{{
		ToolName: "read",
		Args:     map[string]any{"path": "src/pattern.go"},
		Result:   Result{Text: "343\tfunc (p *Pattern) Match"},
	}}}}
	if issue := citationClaimIssue(claim, opened); issue != nil {
		t.Fatalf("an opened file did not support the content claim: %+v", issue)
	}

	// Honest capability reports, headings, and inventories carry no content
	// predicate about the path and stay exempt.
	exempt := []string{
		"The symbols capability returned exact line ranges for Pattern.Match in src/pattern.go.",
		"### `src/pattern.go`",
		"The src inventory lists matcher.go, result.go, chunklist.go, and pattern.go.",
	}
	for _, s := range exempt {
		if issue := citationClaimIssue(s, nil); issue != nil {
			t.Fatalf("a non-content path mention %q was forced into a review: %+v", s, issue)
		}
	}
}

// A glob describes a class of files rather than a file the run could open.
// "Go test files (*_test.go) sit alongside the source" is an inventory note,
// not a citation of a file literally named "_test.go".
func TestGlobPatternIsNotACitedPath(t *testing.T) {
	sentence := "Go test files (*_test.go) sit alongside the source across the packages."
	if issue := citationClaimIssue(sentence, nil); issue != nil {
		t.Fatalf("a glob pattern was treated as a cited path: %+v", issue)
	}
}

// A test fixture that embeds a production coordinate is not an observation of
// the production file. A "According to <test>" preface must not bypass the
// claim audit, and a rendered search hit owned by the test file must not bind
// the production coordinate it mentions.
func TestTestFixtureContentCannotSupportProductionCitation(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimRead("internal/agent/fixture_test.go",
			"79\t// internal/example/config.go:500 defines the fallback.\n", 1),
	}}}
	answer := "According to internal/agent/fixture_test.go, which cites internal/example/config.go:500, the built-in fallback is example/model."
	issues := claimScopeIssues(answer, turns)
	if len(issues) == 0 {
		t.Fatal("test-fixture attribution bypassed the claim audit")
	}
	found := false
	for _, issue := range issues {
		if issue.Code == "unsupported_source_citation" {
			found = true
		}
	}
	if !found {
		t.Fatalf("issues = %+v, want unsupported_source_citation", issues)
	}

	// A production file naming the same path is a legitimate related-content
	// observation, and an opened production file satisfies the citation.
	productionRelation := []Turn{{Results: []ToolOutcome{
		claimRead("internal/example/wiring.go",
			"// internal/example/config.go defines the fallback used by the service.\n", 1),
	}}}
	if issues := claimScopeIssues("internal/example/config.go defines the fallback used by the service.", productionRelation); len(issues) != 0 {
		t.Fatalf("production related content was rejected: %+v", issues)
	}
	opened := []Turn{{Results: []ToolOutcome{
		claimRead("internal/example/config.go",
			"500\tconst DefaultBinding = \"example/model\"\n", 1),
	}}}
	if issues := claimScopeIssues("internal/example/config.go:500 defines the built-in fallback.", opened); len(issues) != 0 {
		t.Fatalf("opened production source was rejected: %+v", issues)
	}
}
