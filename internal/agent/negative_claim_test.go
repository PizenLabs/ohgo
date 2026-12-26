package agent

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// An answer that calls a path missing while the run listed it must be reported
// as a contradiction. The observed session said "no portfolio file exists
// anywhere under app/" after `ls app` returned app/portfolio.tsx: reporting
// "absence unproven" instead left the reader unable to see which claim was
// wrong, and the review named the bare noun "file" rather than the file.
func TestNegativeClaimIsContradictedByAnObservedPath(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		{
			CallID: "ls-1", ToolName: "ls", Args: map[string]any{"path": "app"},
			Result: Result{
				Text: "app\n   15086  favicon.ico\n      97  page.tsx\n    6457  portfolio.tsx\n",
				Details: map[string]any{
					"path": "app", "entries": 3, "depth": 0, "truncated": false,
					"paths": []string{"app/favicon.ico", "app/page.tsx", "app/portfolio.tsx"},
				},
			},
		},
	}}}
	answer := "Entry point: app/page.tsx renders <Portfolio />. " +
		"Notable finding: no portfolio file exists anywhere under app/, so the component file is missing."

	assessment := AssessGrounding(claimContractFor("analyze what this project is about"), turns, answer)
	// A correction may name several independent absent subjects. The contract
	// is that the contradicting observation is reported, not that it is the
	// only issue.
	found := false
	for _, issue := range assessment.Issues {
		if issue.Code != "unsupported_negative_conclusion" {
			continue
		}
		if strings.Contains(issue.Detail, "app/portfolio.tsx") && strings.Contains(issue.Detail, "portfolio") {
			found = true
		}
	}
	if !found {
		t.Fatalf("issues = %+v, want the contradicting observation named", assessment.Issues)
	}
}

// A build artifact match under out/ or a TypeScript build-info file is not
// project source. It must not refute an absence claim about the repository's
// authored files, while an actual source match still contradicts the claim.
func TestBuildArtifactMatchDoesNotContradictAbsence(t *testing.T) {
	artifactTurns := []Turn{{Results: []ToolOutcome{{
		CallID: "ls-1", ToolName: "ls", Args: map[string]any{"path": "."},
		Result: Result{
			Text: "out\n  proxy.html\ntsconfig.tsbuildinfo\nREADME.md\n",
			Details: map[string]any{
				"path": ".", "entries": 3,
				"paths": []string{"out/proxy.html", "tsconfig.tsbuildinfo", "README.md"},
			},
		},
	}}}}
	answer := "There is no proxy file anywhere in the repository."
	assessment := AssessGrounding(claimContractFor("analyze what this project is about"), artifactTurns, answer)
	for _, issue := range assessment.Issues {
		if strings.Contains(issue.Detail, "out/proxy.html") ||
			strings.Contains(issue.Detail, "tsconfig.tsbuildinfo") {
			t.Fatalf("build artifact contradicted an authored-file absence: %+v", issue)
		}
	}

	sourceTurns := []Turn{{Results: []ToolOutcome{{
		CallID: "ls-2", ToolName: "ls", Args: map[string]any{"path": "src"},
		Result: Result{
			Text: "src\n  proxy.go\n",
			Details: map[string]any{
				"path": "src", "entries": 1, "paths": []string{"src/proxy.go"},
			},
		},
	}}}}
	assessment = AssessGrounding(claimContractFor("analyze what this project is about"), sourceTurns, answer)
	found := false
	for _, issue := range assessment.Issues {
		if issue.Code == "unsupported_negative_conclusion" && strings.Contains(issue.Detail, "src/proxy.go") {
			found = true
		}
	}
	if !found {
		t.Fatalf("a real source match did not contradict the absence: %+v", assessment.Issues)
	}
}

// A claim the run cannot refute keeps the coverage wording: the audit must not
// invent an observation to make its message stronger.
func TestNegativeClaimWithoutContradictionKeepsCoverageWording(t *testing.T) {
	// A run that never listed the tree cannot refute anything; the wording
	// must stay the coverage verdict rather than inventing an observation.
	var turns []Turn
	answer := "There is no payment module anywhere in this project, so nothing charges a card."
	assessment := AssessGrounding(claimContractFor("analyze what this project is about"), turns, answer)
	var detail string
	for _, issue := range assessment.Issues {
		if issue.Code == "unsupported_negative_conclusion" {
			detail = issue.Detail
		}
	}
	if detail == "" {
		t.Fatalf("issues = %+v, want unsupported_negative_conclusion", assessment.Issues)
	}
	if strings.Contains(detail, "observed") {
		t.Fatalf("detail = %q, want no invented observation", detail)
	}
}

// claimContractFor builds the contract a plain informational request produces,
// so a test states only the request and the answer it judges.
func claimContractFor(text string) contract.IntentContract {
	return informationalContract(&contract.IntentGrounding{Objective: text})
}

// The observed session-361 answer declined to read the component it had just
// listed: "the ./portfolio module ... was not in the inspected file set (the
// scope is partial — at least one source file was excluded), so I couldn't read
// its contents". The excluded file was the generated next-env.d.ts; the module
// was listed twice and `read` could open it. The review must name the path it
// declines to read, because "reports an inability to find evidence" points the
// reader at the repository when the missing call is the answer's.
func TestUnreadObservedPathIsNamedInTheReview(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		{
			CallID: "ls-2", ToolName: "ls", Args: map[string]any{"path": "app"},
			Result: Result{
				Text: "app\n   15086  favicon.ico\n      25  globals.css\n     755  layout.tsx\n      97  page.tsx\n    6457  portfolio.tsx\n",
				Details: map[string]any{
					"path": "app", "entries": 5,
					"paths": []string{
						"app/favicon.ico", "app/globals.css", "app/layout.tsx",
						"app/page.tsx", "app/portfolio.tsx",
					},
				},
			},
		},
	}}}
	answer := "This is a Next.js 16.4.6 project (React 19, TypeScript). The root page renders a single component. " +
		"However, the ./portfolio module it imports was not in the inspected file set (the scope is partial), " +
		"so I couldn't read its contents to describe the actual portfolio sections."

	assessment := AssessGrounding(claimContractFor("check this project and analyze what this project is about?"), turns, answer)
	var detail string
	for _, issue := range assessment.Issues {
		if issue.Code == "unverified_negative_result" {
			detail = issue.Detail
		}
	}
	if detail == "" {
		t.Fatalf("issues = %+v, want unverified_negative_result", assessment.Issues)
	}
	if !strings.Contains(detail, "app/portfolio.tsx") {
		t.Fatalf("detail = %q, want the path the answer declines to read", detail)
	}
}

// A reply about the user's own terminal output is a scope limitation, not an
// unverified repository negative result. The recorded session withheld a reply
// to "make" because the audit matched "cannot see" and demanded an observation
// no ASK capability could make.
func TestExternalObservationLimitationIsNotARepositoryNegative(t *testing.T) {
	intent := claimContractFor("how to run this project?")
	for _, answer := range []string{
		"I cannot see the output of the make command you ran; please paste it.",
		"I could not find the output of make.",
		"I cannot read the terminal output you saw.",
		"No build was executed and I cannot read the terminal output you saw.",
	} {
		if assessment := AssessGrounding(intent, nil, answer); !assessment.Pass() {
			t.Errorf("external observation %q was reviewed: %+v", answer, assessment.Issues)
		}
	}
	// A repository-evidence limitation keeps the audit: the exemption is only
	// for observations outside every runtime capability.
	repo := AssessGrounding(intent, nil, "I could not find the project's test suite anywhere in the repository.")
	if repo.Pass() {
		t.Fatal("a repository evidence limitation was exempted as an external observation")
	}
}

// A code-token absence scoped to a source coordinate is judged against that
// file's observed content, not against a repository inventory or another file.
func TestScopedSourceTokenClaimUsesNamedCoordinate(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		{
			ToolName: "read", Args: map[string]any{"path": "src/terminal.go"},
			Result: Result{Text: "7454\tif len(t.proxyScript) > 0 {\n7455\t\tdata := becomeRecords(command, t.environ())\n7456\t\tos.WriteFile(t.proxyScript+becomeSuffix, []byte(data), 0600)\n7457\t\treq(reqBecome)\n7458\t}\n"},
		},
		{
			ToolName: "read", Args: map[string]any{"path": "src/proxy.go"},
			Result: Result{Text: "249\t// pre-create the become file\n250\tbecomeF, err := os.OpenFile(becomeFile, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)\n"},
		},
	}}}
	intent := claimContractFor("investigate potential dangerous bugs")
	scoped := "There is no O_EXCL at src/terminal.go:7456."
	if assessment := AssessGrounding(intent, turns, scoped); !assessment.Pass() {
		t.Fatalf("a scoped claim supported by the read was reviewed: %+v", assessment.Issues)
	}
	contradicted := "There is no O_EXCL at src/proxy.go:250."
	assessment := AssessGrounding(intent, turns, contradicted)
	if assessment.Pass() {
		t.Fatal("a scoped claim contradicted by the observed source was accepted")
	}
	if got := assessment.Issues[0].Detail; !strings.Contains(got, "src/proxy.go") || !strings.Contains(got, "O_EXCL") {
		t.Fatalf("contradiction detail = %q, want the observed path and token", got)
	}
	unobserved := "There is no O_EXCL at src/unknown.go:1."
	assessment = AssessGrounding(intent, turns, unobserved)
	if assessment.Pass() {
		t.Fatal("a scoped claim with no observation of its file was accepted")
	}
	detail := assessment.Issues[0].Detail
	if !strings.Contains(detail, "the observed source of src/unknown.go:1 does not show O_EXCL") {
		t.Fatalf("detail = %q, want the accepted replacement wording", detail)
	}
}

// A command the runtime cannot run is not a repository absence. The check
// tool reports discovery only; "no supported test/build command" describes what
// the runtime can execute, not what the project contains. Treating it as an
// absence claim blocked the answer even though the discovery was observed.
func TestSupportedCommandDiscoveryIsNotARepositoryAbsence(t *testing.T) {
	answer := "Done. Updated .gitignore. No supported test/build command exists in this workspace, so verification is limited to git check-ignore."
	if claims := negativeClaims(answer); len(claims) != 0 {
		t.Fatalf("claims = %+v, want the discovery result excluded", claims)
	}
	assessment := AssessGrounding(claimContractFor("update gitignore in this project"), nil, answer)
	for _, issue := range assessment.Issues {
		if issue.Code == "unsupported_negative_conclusion" {
			t.Fatalf("issue = %+v, want no absence review for a discovery result", issue)
		}
	}
	// The same noun list with a repository predicate remains an absence claim:
	// the exemption must not swallow "no supported tests exist".
	claims := negativeClaims("There are no supported tests in this project.")
	if len(claims) == 0 {
		t.Fatal("repository-wide test absence was swallowed by the discovery exemption")
	}
	// A qualifier between "supported" and the noun is still the runtime's
	// discovery result, not a claim that the project contains no tests. The
	// reported draft used this exact wording and was withdrawn as absence.
	qualified := "Verification limitation: No supported project test, static-analysis, or build command was discovered for this static workspace, so the runtime check tool could not provide a successful verification result."
	if claims := negativeClaims(qualified); len(claims) != 0 {
		t.Fatalf("claims = %+v, want the scoped discovery result excluded", claims)
	}
}

// An anaphoric reference to a previously named absent coordinate is not a
// second absence claim. Auditing "it" or "such file" separately refused an
// answer that already named the concrete path.
func TestAnaphoricNegativeSubjectIsNotAuditedSeparately(t *testing.T) {
	answer := "src/proxy.go does not exist in this repository. It is not present, and there is no such file to inspect."
	var subjects []string
	for _, claim := range negativeClaims(answer) {
		subjects = append(subjects, claim.Subject)
	}
	foundTarget := false
	for _, subject := range subjects {
		if subject == "it" || strings.HasPrefix(subject, "such ") {
			t.Fatalf("anaphoric reference became an absence subject: %v", subjects)
		}
		if subject == "src/proxy.go" {
			foundTarget = true
		}
	}
	if !foundTarget {
		t.Fatalf("the concrete absent target was dropped: %v", subjects)
	}
}

// An explicit evidence gap is not a repository absence. The answer says the
// run did not observe runtime or configuration evidence; it does not claim the
// project has no runtime or configuration.
func TestEvidenceGapIsNotANegativeRepositoryClaim(t *testing.T) {
	answer := "Structural evidence only: no source contents were read, so there is no runtime or configuration evidence."
	if claims := negativeClaims(answer); len(claims) != 0 {
		t.Fatalf("claims = %+v, want the evidence gap excluded", claims)
	}
}

// A truthful limitation phrased as what the run observed is not a claim that
// the subject cannot exist. "No new tests ... were observed" must not be
// refused as an unsupported absence conclusion; a repository-scoped statement
// remains an absence claim.
func TestObservedNegativeReportIsNotARepositoryAbsence(t *testing.T) {
	answer := "Incomplete — verification missing. - No new tests covering the key name or Kitty sequence were observed"
	if claims := negativeClaims(answer); len(claims) != 0 {
		t.Fatalf("claims = %+v, want the observation limitation excluded", claims)
	}
	claims := negativeClaims("No tests covering the feature exist anywhere in the repository.")
	if len(claims) == 0 {
		t.Fatal("repository-scoped absence was swallowed by the observation exemption")
	}
}

// A complete recursive root inventory whose every file was read supports a
// broad architecture absence. A partial read of the same inventory does not.
func TestCompleteFileReviewSupportsConceptAbsence(t *testing.T) {
	ls := ToolOutcome{
		ToolName: "ls",
		Args:     map[string]any{"path": ".", "depth": 2},
		Result: Result{
			Text: "index.html\nscript.js\ndocs/\ndocs/ARCHITECTURE.md\n",
			Details: map[string]any{
				"path": ".", "depth": 2, "truncated": false, "ignored": 0, "excluded": 0,
				"paths": []string{"index.html", "script.js", "docs/", "docs/ARCHITECTURE.md"},
			},
		},
	}
	turns := []Turn{{Results: []ToolOutcome{
		ls,
		claimRead("index.html", "<main></main>", 3),
		claimRead("script.js", "const notes = [];", 1),
		claimRead("docs/ARCHITECTURE.md", "# Architecture\nBrowser-only.", 2),
	}}}
	answer := "There is no server or backend in this repository."
	if verdict := claimVerdict(turns, answer); !verdict.Complete() {
		t.Fatalf("complete source review did not support concept absence: %s", verdict.Reason)
	}
	partial := []Turn{{Results: []ToolOutcome{ls, claimRead("index.html", "<main></main>", 3)}}}
	if verdict := claimVerdict(partial, answer); verdict.Complete() {
		t.Fatal("partial source review supported concept absence")
	}
}

// A complete recursive glob is the same complete inventory as a recursive
// root listing when every returned file was read.
func TestCompleteFileReviewAcceptsRecursiveGlobInventory(t *testing.T) {
	glob := ToolOutcome{
		ToolName: "glob",
		Args:     map[string]any{"pattern": "**/*"},
		Result: Result{
			Text: "index.html\nstyle.css\nscript.js\n",
			Details: map[string]any{
				"pattern": "**/*", "ignored": 0, "excluded": 0, "truncated": false,
				"paths": []string{"index.html", "style.css", "script.js"},
			},
		},
	}
	turns := []Turn{{Results: []ToolOutcome{
		glob,
		claimRead("index.html", "<main></main>", 3),
		claimRead("style.css", "body{}", 1),
		claimRead("script.js", "const notes = [];", 1),
	}}}
	if verdict := claimVerdict(turns, "There are no test files in the workspace."); !verdict.Complete() {
		t.Fatalf("recursive glob complete review did not support test absence: %s", verdict.Reason)
	}
}

// A presentation asset absent from the read set does not make the source
// inventory incomplete for architecture/test absence.
func TestCompleteFileReviewIgnoresUnreadPresentationAsset(t *testing.T) {
	ls := ToolOutcome{
		ToolName: "ls",
		Args:     map[string]any{"path": ".", "depth": 2},
		Result: Result{
			Text: "index.html\nstyle.css\nscript.js\nlogs/huge.log\n",
			Details: map[string]any{
				"path": ".", "depth": 2, "truncated": false, "ignored": 0, "excluded": 0,
				"paths": []string{"index.html", "style.css", "script.js", "logs/huge.log"},
			},
		},
	}
	turns := []Turn{{Results: []ToolOutcome{
		ls,
		claimRead("index.html", "<main></main>", 3),
		claimRead("script.js", "const notes = [];", 1),
	}}}
	if verdict := claimVerdict(turns, "There is no backend and no tests in this repository."); !verdict.Complete() {
		t.Fatalf("unread presentation/log asset blocked complete source review: %s", verdict.Reason)
	}
}

// The structured files view is a complete inventory when its provenance says
// so. It supports file/test-file absence even before every file is read.
func TestStructureFilesViewIsCompleteInventory(t *testing.T) {
	files := ToolOutcome{
		ToolName: "structure",
		Args:     map[string]any{"view": "files", "limit": 100},
		Result: Result{
			Details: map[string]any{
				"view": "files", "total": 2, "returned": 2, "truncated": false,
				"scope_complete": true, "inventory_complete": true,
				"excluded_roots": []any{}, "excluded_source_files": 0,
				"files": []any{
					map[string]any{"path": "index.html"},
					map[string]any{"path": "script.js"},
				},
			},
		},
	}
	turns := []Turn{{Results: []ToolOutcome{files}}}
	if verdict := claimVerdict(turns, "There are no test files in the workspace."); !verdict.Complete() {
		t.Fatalf("structure files inventory did not support test-file absence: %s", verdict.Reason)
	}
}

// Sentence boundaries and relative "other" scopes are not repository absence
// claims. "no reason. Per the docs" must not become "no docs".
func TestNegativePatternDoesNotCrossSentenceOrRelativeScope(t *testing.T) {
	for _, answer := range []string{
		"Formats Tool, or just Tool when there's no reason. Per the docs it is used by tooling.",
		"The repository has docs/ARCHITECTURE.md. No other docs, no .gitignore.",
	} {
		if claims := negativeClaims(answer); len(claims) != 0 {
			t.Fatalf("%q produced negative claims: %+v", answer, claims)
		}
	}
}

// A test-file absence is supported by a complete source review that found no
// test path, and refuted when the inventory contains one.
func TestCompleteFileReviewSupportsTestAbsenceOnlyWithoutTests(t *testing.T) {
	ls := ToolOutcome{
		ToolName: "ls",
		Args:     map[string]any{"path": ".", "depth": 2},
		Result: Result{
			Text: "main.go\n",
			Details: map[string]any{
				"path": ".", "depth": 2, "truncated": false, "ignored": 0, "excluded": 0,
				"paths": []string{"main.go"},
			},
		},
	}
	turns := []Turn{{Results: []ToolOutcome{ls, claimRead("main.go", "package main", 1)}}}
	if verdict := claimVerdict(turns, "No tests exist in this repository."); !verdict.Complete() {
		t.Fatalf("complete review without test files rejected test absence: %s", verdict.Reason)
	}
	withTest := ToolOutcome{
		ToolName: "ls",
		Args:     map[string]any{"path": ".", "depth": 2},
		Result: Result{
			Text: "main.go\nmain_test.go\n",
			Details: map[string]any{
				"path": ".", "depth": 2, "truncated": false, "ignored": 0, "excluded": 0,
				"paths": []string{"main.go", "main_test.go"},
			},
		},
	}
	turns = []Turn{{Results: []ToolOutcome{withTest,
		claimRead("main.go", "package main", 1),
		claimRead("main_test.go", "package main", 1),
	}}}
	if verdict := claimVerdict(turns, "No tests exist in this repository."); verdict.Complete() {
		t.Fatal("complete review containing a test file accepted test absence")
	}
}

// A mutation answer is judged by target and verification evidence; a side
// sentence about the project's overall tests must not reopen completion.
func TestMutationAnswerSkipsInformationalNegativeAudit(t *testing.T) {
	intent := contract.IntentContract{
		Objective: "write README.md",
		Kind:      contract.ObjectiveMutation,
		Grounding: &contract.IntentGrounding{
			Objective:      "write README.md",
			MutationIntent: true,
			Action:         contract.GroundingMutate,
			Actions:        []contract.GroundingAction{contract.GroundingMutate},
		},
	}
	assessment := AssessGrounding(intent, nil, "Wrote README.md. No tests exist in this repository.")
	if !assessment.Pass() {
		t.Fatalf("mutation answer was reviewed by informational negative audit: %s", assessment.Reason())
	}
}

// A log file has a concrete line count and must keep its path binding.
func TestObservedLogLineCountStaysBound(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimRead("logs/huge.log", "heartbeat\n", 6000),
		claimRead("index.html", "<main></main>", 23),
	}}}
	answer := "- `logs/huge.log` (~400 KB, ~6000 lines): repetitive synthetic heartbeats."
	if issue := lineCountClaimIssue(answer, turns); issue != nil {
		t.Fatalf("observed log line count was rejected: %+v", issue)
	}
}
