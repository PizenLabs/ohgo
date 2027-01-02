package agent

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// claimContract is the informational contract shape used by the practical
// repository-analysis case. It carries grounding so AssessGrounding runs.
func claimContract() contract.IntentContract {
	return contract.IntentContract{
		Objective: "check this project and analyze what this project is about?",
		Kind:      contract.ObjectiveInformational,
		Grounding: &contract.IntentGrounding{
			Objective:  "check this project and analyze what this project is about?",
			Action:     contract.GroundingRead,
			Actions:    []contract.GroundingAction{contract.GroundingRead},
			Confidence: contract.GroundingConfidenceHigh,
		},
	}
}

func claimRead(path, text string, totalLines int) ToolOutcome {
	details := map[string]any{"path": path}
	if totalLines > 0 {
		details["totalLines"] = totalLines
		details["offset"] = 1
		details["limit"] = 2000
	}
	return ToolOutcome{
		ToolName: "read",
		Args:     map[string]any{"path": path},
		Result:   Result{Text: text, Details: details},
	}
}

func claimListing(path, text string) ToolOutcome {
	return ToolOutcome{
		ToolName: "ls",
		Args:     map[string]any{"path": path},
		Result:   Result{Text: text, Details: map[string]any{"path": path}},
	}
}

func claimGlob(pattern, text string) ToolOutcome {
	return ToolOutcome{
		ToolName: "glob",
		Args:     map[string]any{"pattern": pattern},
		Result:   Result{Text: text},
	}
}

func claimVerdict(turns []Turn, answer string) Completion {
	return EvaluateTaskCompletion(CompletionInput{
		Turns:    append(turns, answerTurnNoTools(answer)),
		Contract: claimContract(),
	})
}

// The practical failure: a bounded report about what the probes surfaced is an
// observation about this run, not a repository-wide absence conclusion. It must
// complete; the same sentence with a global scope must not.
func TestBoundedProbeReportIsNotAnAbsenceClaim(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimListing(".", "README.md\npackage.json\nbackend\nsrc\nsupabase\n"),
		claimRead("README.md", "# E-commerce Microservices Platform", 333),
		claimRead("package.json", `{"dependencies":{"react":"18"}}`, 35),
		claimRead("backend/go.mod", "module ecommerce", 52),
		claimRead("backend/docker-compose.yml", "services:\n  postgres:\n    image: postgres:15-alpine\n", 266),
	}}}
	verdict := claimVerdict(turns,
		"No test files or CI configuration were surfaced in the probes — worth verifying if you want to assess maturity.")
	if !verdict.Complete() {
		t.Fatalf("a bounded probe report was reviewed: %s", verdict.Reason)
	}
}

// A global absence conclusion from a root listing is still a review boundary.
func TestBoundedProbePhraseDoesNotExcuseGlobalAbsence(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimListing(".", "README.md\npackage.json\nbackend\nsrc\nsupabase\n"),
	}}}
	verdict := claimVerdict(turns,
		"No test files were found in the repository by the probes.")
	if verdict.Complete() {
		t.Fatal("a repository-wide absence conclusion was accepted from a bounded probe phrase")
	}
	if !strings.Contains(verdict.Reason, "intent grounding") {
		t.Fatalf("reason = %q, want a grounding boundary", verdict.Reason)
	}
}

// A complete recursive scan of every Go file that contains no _test.go file
// proves the language-qualified test-file claim. The same scan with a test
// file, a pruned scan, or a bare "no tests" claim does not.
func TestCompleteGoScanProvesNoGoTestFiles(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimGlob("**/*.go", "backend/cmd/main.go\nbackend/internal/order/order.go\n"),
	}}}
	if verdict := claimVerdict(turns, "No Go test files are present."); !verdict.Complete() {
		t.Fatalf("a complete Go scan did not prove the narrowed absence: %s", verdict.Reason)
	}

	withTest := []Turn{{Results: []ToolOutcome{
		claimGlob("**/*.go", "backend/cmd/main.go\nbackend/internal/order/order_test.go\n"),
	}}}
	if verdict := claimVerdict(withTest, "No Go test files are present."); verdict.Complete() {
		t.Fatal("a scan containing a Go test file was accepted as proof of absence")
	}

	pruned := []Turn{{Results: []ToolOutcome{
		claimGlob("**/*.go", "backend/cmd/main.go\n\n[4 paths were excluded by .gitignore]"),
	}}}
	if verdict := claimVerdict(pruned, "No Go test files are present."); verdict.Complete() {
		t.Fatal("a pruned Go scan was accepted as proof of absence")
	}
}

func claimStructureOverview(testFiles int, scopeComplete, truncated bool) ToolOutcome {
	return ToolOutcome{
		ToolName: "structure",
		Args:     map[string]any{"view": "overview"},
		Result: Result{
			Text: "status: ok\nview: overview\ntests: 0 (test_files: 0)\n",
			Details: map[string]any{
				"view":                "overview",
				"graph_state":         "CURRENT",
				"truncated":           truncated,
				"scope_complete":      scopeComplete,
				"inventory_complete":  true,
				"structural_complete": true,
				"test_files":          testFiles,
				"total":               0,
			},
		},
	}
}

func claimStructureTests(testFiles int, scopeComplete bool) ToolOutcome {
	return ToolOutcome{
		ToolName: "structure",
		Args:     map[string]any{"view": "tests"},
		Result: Result{
			Text: "status: ok\nview: tests\ntests: 0\n",
			Details: map[string]any{
				"view":                "tests",
				"graph_state":         "CURRENT",
				"truncated":           false,
				"scope_complete":      scopeComplete,
				"inventory_complete":  true,
				"structural_complete": true,
				"test_files":          testFiles,
				"total":               0,
			},
		},
	}
}

func claimEmptyStructureOverview(files, testFiles int, complete bool) ToolOutcome {
	return ToolOutcome{
		ToolName: "structure",
		Args:     map[string]any{"view": "overview"},
		Result: Result{
			Text: "status: ok\nview: overview\n",
			Details: map[string]any{
				"view":                  "overview",
				"graph_state":           "CURRENT",
				"complete":              complete,
				"truncated":             false,
				"scope_complete":        complete,
				"inventory_complete":    complete,
				"structural_complete":   complete,
				"completeness":          "COMPLETE",
				"test_files":            testFiles,
				"excluded_source_files": 0,
				"excluded_roots":        []any{},
				"files":                 []any{},
				"snapshot": map[string]any{
					"files":      files,
					"tests":      0,
					"test_files": testFiles,
				},
			},
		},
	}
}

// A complete overview that enumerated zero files already proves the empty
// inventory. A category absence ("no documentation", "no tests") needs no
// second structure view for a workspace in which no file exists.
func TestCompleteEmptyOverviewSupportsConceptAbsence(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimEmptyStructureOverview(0, 0, true),
	}}}
	if assessment := AssessGrounding(claimContract(), turns,
		"The repository contains no documentation and no tests."); !assessment.Pass() {
		t.Fatalf("empty complete overview did not support the bounded absence: %s", assessment.Reason())
	}

	incomplete := []Turn{{Results: []ToolOutcome{
		claimEmptyStructureOverview(0, 0, false),
	}}}
	if assessment := AssessGrounding(claimContract(), incomplete,
		"The repository contains no documentation and no tests."); assessment.Pass() {
		t.Fatal("an incomplete overview proved concept absence")
	}

	nonEmpty := []Turn{{Results: []ToolOutcome{
		claimEmptyStructureOverview(2, 0, true),
	}}}
	if assessment := AssessGrounding(claimContract(), nonEmpty,
		"The repository contains no documentation."); assessment.Pass() {
		t.Fatal("a non-empty inventory proved documentation absent")
	}
}

// An absence the answer itself reports as unproven is an honest limitation,
// not a repository-wide conclusion. The observed positive test inventory must
// not turn that sentence into a claim that tests are absent elsewhere.
func TestUnprovenAbsenceIsNotANegativeClaim(t *testing.T) {
	answer := "Go tests are present in backend/internal/order/ (confirmed via structure inventory); I did not run them and did not perform a complete repo-wide test inventory, so absence of tests elsewhere is unproven."
	turns := []Turn{{Results: []ToolOutcome{claimStructureTests(5, true)}}}
	if claims := negativeClaims(answer); len(claims) != 0 {
		t.Fatalf("unproven absence produced claims: %+v", claims)
	}
	if codes := evidenceCodes(t, turns, answer); codes["unsupported_negative_conclusion"] {
		t.Fatalf("unproven absence was reviewed as a negative conclusion: %v", codes)
	}
}

// A stale snapshot is not a current absence proof, even when its four
// completeness axes were complete when it was taken.
func TestStaleTestInventoryDoesNotProveAbsence(t *testing.T) {
	stale := claimStructureTests(0, true)
	details, ok := stale.Result.Details.(map[string]any)
	if !ok {
		t.Fatalf("details = %T, want map[string]any", stale.Result.Details)
	}
	details["graph_state"] = "STALE"
	turns := []Turn{{Results: []ToolOutcome{stale}}}
	if verdict := claimVerdict(turns, "No Go test files are present."); verdict.Complete() {
		t.Fatal("a stale test inventory was accepted as current absence proof")
	}
}

// A complete structural test inventory is equivalent to a complete recursive
// scan for the narrow Go test-file claim. A scope exclusion or an observed test
// file must still block it.
func TestCompleteStructuralTestInventoryProvesNoGoTestFiles(t *testing.T) {
	complete := []Turn{{Results: []ToolOutcome{claimStructureTests(0, true)}}}
	if verdict := claimVerdict(complete, "No Go test files are present."); !verdict.Complete() {
		t.Fatalf("a complete structural test inventory did not prove absence: %s", verdict.Reason)
	}

	scoped := []Turn{{Results: []ToolOutcome{claimStructureTests(0, false)}}}
	if verdict := claimVerdict(scoped, "No Go test files are present."); verdict.Complete() {
		t.Fatal("a structural test inventory with an excluded root proved absence")
	}

	present := []Turn{{Results: []ToolOutcome{claimStructureTests(1, true)}}}
	if verdict := claimVerdict(present, "No Go test files are present."); verdict.Complete() {
		t.Fatal("a structural test inventory containing a test file proved absence")
	}
}

// A language name that merely contains "go" is not a Go test claim.
func TestUnrelatedLanguageNameDoesNotBecomeGoTestProof(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimGlob("**/*.go", "backend/cmd/main.go\n"),
	}}}
	if verdict := claimVerdict(turns, "No Django test files are present."); verdict.Complete() {
		t.Fatal("a Django test claim was accepted from a Go scan")
	}
}

// A bare "no tests" claim is still a concept absence: a complete Go scan does
// not cover frontend tests.
func TestBareTestAbsenceStillNeedsCoverage(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimGlob("**/*.go", "backend/cmd/main.go\n"),
	}}}
	if verdict := claimVerdict(turns, "No test files are present."); verdict.Complete() {
		t.Fatal("a bare test-file absence was accepted from a Go-only scan")
	}
}

// Frontend test naming is convention-based, so a complete .tsx scan does not
// prove that TypeScript tests are absent. Go's mandatory _test.go suffix is
// the narrow exception above.
func TestFrontendTestAbsenceStaysReview(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimGlob("**/*.ts", "src/main.ts\n"),
		claimGlob("**/*.tsx", "src/App.tsx\n"),
	}}}
	if verdict := claimVerdict(turns, "No TypeScript test files are present."); verdict.Complete() {
		t.Fatal("convention-based frontend test absence was accepted from file scans")
	}
}

// Compose declares service topology. It does not prove that cart validates
// against product, that order consumes cart, or that delivery fulfills.
func TestConfigurationTopologyDoesNotProveRuntimeBehavior(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimListing(".", "backend\nsrc\n"),
		claimRead("backend/docker-compose.yml",
			"services:\n  cart-service:\n    depends_on:\n      - product-service\n  order-service:\n    depends_on:\n      - cart-service\n", 266),
	}}}
	verdict := claimVerdict(turns,
		"This points to a synchronous gRPC design: cart validates against product, order consumes cart and publishes events, delivery fulfills.")
	if verdict.Complete() {
		t.Fatal("configuration topology was accepted as proof of runtime behavior")
	}
	if !strings.Contains(verdict.Reason, "validates") && !strings.Contains(verdict.Reason, "runtime behavior") {
		t.Fatalf("reason = %q, want the unsupported behavior claim", verdict.Reason)
	}
}

// The practical Phase 9 regression: a broad analysis read documentation,
// manifests, a Makefile, a Compose file, and a truncated structural overview,
// then asserted a listening port as code behavior and a Go test-file absence.
// Neither claim is supported by the observed evidence classes.
func TestProjectAnalysisRejectsConfigBehaviorAndOverviewAbsence(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimListing(".", "README.md\npackage.json\nbackend\nsrc\n"),
		claimRead("README.md", "# E-commerce Microservices Platform", 333),
		claimRead("package.json", `{"dependencies":{"react":"18"}}`, 35),
		claimRead("backend/go.mod", "module ecommerce", 52),
		claimRead("backend/go.work", "go 1.24.4", 3),
		claimRead("backend/Makefile", "build:\n\tgo build ./...\n", 134),
		claimRead("backend/docker-compose.yml",
			"services:\n  cart-service:\n    ports:\n      - \"8082:8080\"\n", 266),
		claimStructureOverview(0, false, true),
	}}}
	answer := strings.Join([]string{
		"Known issues flagged in README",
		"Compose port mismatches for stub services (mapped to container 8080 but code listens on :8082–:8085).",
		"No Go test files are present.",
		"No tests exist yet.",
	}, "\n\n")

	assessment := AssessGrounding(claimContract(), turns, answer)
	if assessment.Pass() {
		t.Fatal("configuration-derived behavior and overview-derived absence were accepted")
	}
	codes := map[string]bool{}
	for _, issue := range assessment.Issues {
		codes[issue.Code] = true
	}
	if !codes["unsupported_implementation_claim"] {
		t.Fatalf("issues = %+v, want unsupported_implementation_claim", assessment.Issues)
	}
	if !codes["unsupported_negative_conclusion"] {
		t.Fatalf("issues = %+v, want unsupported_negative_conclusion", assessment.Issues)
	}

	verdict := claimVerdict(turns, answer)
	if verdict.Complete() {
		t.Fatal("the practical project analysis completed")
	}
	for _, want := range []string{"listens", "test"} {
		if !strings.Contains(strings.ToLower(verdict.Reason), want) {
			t.Fatalf("reason = %q, want %q", verdict.Reason, want)
		}
	}
}

// "Executes" is the same active behavior class as "listens" and "connects":
// a Compose service declaration or a Makefile target is not execution evidence.
func TestExecutionClaimNeedsSourceObservation(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimRead("backend/docker-compose.yml",
			"services:\n  worker:\n    image: worker:latest\n", 266),
	}}}
	if verdict := claimVerdict(turns, "The worker executes the job every night."); verdict.Complete() {
		t.Fatal("a Compose service declaration supported an execution claim")
	}

	withSource := []Turn{{Results: []ToolOutcome{
		claimRead("backend/internal/worker/worker.go",
			"func (w *Worker) Run(job Job) { w.executor.Execute(job) }", 40),
	}}}
	if verdict := claimVerdict(withSource, "The worker executes the job every night."); !verdict.Complete() {
		t.Fatalf("a source-backed execution claim was reviewed: %s", verdict.Reason)
	}
}

// A source observation is the evidence class that can support a behavior
// claim. The check must not reject behavior categorically.
func TestSourceObservationCanSupportBehaviorClaim(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimRead("backend/internal/cart/service/service.go",
			"func (s *Service) ValidateProduct(id string) error { return nil }", 40),
	}}}
	verdict := claimVerdict(turns, "cart validates against product.")
	if !verdict.Complete() {
		t.Fatalf("a source-supported behavior claim was reviewed: %s", verdict.Reason)
	}
}

// A source line citation after a behavior verb is not a network port. A
// call flow cites `terminal.go:2124`; treating 2124 as a port rejected a
// source-supported behavior sentence.
func TestClaimedPortsIgnoreSourceLineCitations(t *testing.T) {
	if ports := claimedPorts("Loop publishes EvtSearchFin (src/matcher.go:151) → terminal.go:2124."); len(ports) != 0 {
		t.Fatalf("source line citations were read as ports: %v", ports)
	}
	cases := map[string][]string{
		"The cart service listens on :8082.":            {"8082"},
		"The cart service listens on port 8082.":        {"8082"},
		"The cart service connects to localhost:8082.":  {"8082"},
		"The viewer connects to http://localhost:8082.": {"8082"},
	}
	for sentence, want := range cases {
		got := claimedPorts(sentence)
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Fatalf("claimedPorts(%q) = %v, want %v", sentence, got, want)
		}
	}
}

// An answer may describe an internal Go event as "publishes EvtSearchFin"
// while the source call is eventBox.Set(EvtSearchFin, result). The source
// observation backs the claim even though the English stem does not appear.
func TestPublicationBehaviorClaimUsesObservedSourceCall(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimRead("src/matcher.go", "func (m *Matcher) Loop() {\n\tm.eventBox.Set(EvtSearchFin, result)\n}\n", 200),
		claimRead("src/terminal.go", "func (t *Terminal) UpdateList() {\n\tt.merger = merger\n}\n", 2200),
	}}}
	answer := "Loop publishes EvtSearchFin (src/matcher.go:151) → terminal.UpdateList sets t.merger = merger (src/terminal.go:2124)."
	for _, issue := range AssessGrounding(claimContract(), turns, answer).Issues {
		if issue.Code == "unsupported_implementation_claim" {
			t.Fatalf("a source-observed event publication was reviewed: %+v", issue)
		}
	}

	// A declaration alone is not an emission mechanism.
	declaration := []Turn{{Results: []ToolOutcome{
		claimRead("src/constants.go", "const EvtSearchFin = 64\n", 80),
	}}}
	if issue := behaviorClaimIssue("Loop publishes EvtSearchFin.", declaration); issue == nil {
		t.Fatal("a declaration without an emission call supported a publication claim")
	}
}

// A source-supported behavior claim with a port still requires the port in
// source; the publication fallback must not bypass that check.
func TestPublicationClaimResolutionDoesNotSkipPortEvidence(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimRead("src/matcher.go", "m.eventBox.Set(EvtSearchFin, result)\n", 200),
	}}}
	if issue := behaviorClaimIssue("Loop publishes EvtSearchFin on :9090.", turns); issue == nil {
		t.Fatal("a publication claim named an unobserved port and was accepted")
	}
}

// A source read of one service does not prove another service's port. The
// claim must name a port the same source observation actually contains.
func TestBehaviorClaimRequiresObservedPort(t *testing.T) {
	wrongService := []Turn{{Results: []ToolOutcome{
		claimRead("backend/cmd/product-service/main.go",
			"func main() { http.ListenAndServe(\":8081\", nil) }", 20),
	}}}
	verdict := claimVerdict(wrongService, "The cart service listens on :8082.")
	if verdict.Complete() {
		t.Fatal("a product-service read was accepted as proof of cart's port")
	}
	if !strings.Contains(strings.ToLower(verdict.Reason), "8082") {
		t.Fatalf("reason = %q, want the unobserved port", verdict.Reason)
	}

	rightService := []Turn{{Results: []ToolOutcome{
		claimRead("backend/cmd/cart-service/main.go",
			"func main() { http.ListenAndServe(\":8082\", nil) }", 20),
	}}}
	if verdict := claimVerdict(rightService, "The cart service listens on :8082."); !verdict.Complete() {
		t.Fatalf("the observed cart port was reviewed: %s", verdict.Reason)
	}
	// A preceding container mapping is not the listener's port. Only the
	// clause after the behavior verb is checked.
	if verdict := claimVerdict(rightService,
		"The container is mapped to port 8080 but the code listens on :8082."); !verdict.Complete() {
		t.Fatalf("the observed listener port was rejected because of the container mapping: %s", verdict.Reason)
	}
}

// A live runtime observation of the named port is the other accepted evidence
// class for a listener claim. It must be the same port, not merely a running
// process.
func TestRuntimeObservationSupportsNamedPort(t *testing.T) {
	runtimeTurn := func(url string) []Turn {
		return []Turn{{Results: []ToolOutcome{{
			ToolName: "verify",
			Result: Result{
				Text: "runtime ready",
				// The runtime's own command is the component coordinate. A
				// bare address does not say which service is listening.
				Runtime: &RuntimeEvidence{
					Command: "go run ./backend/cmd/cart-service",
					URL:     url,
					Checks:  1,
				},
			},
		}}}}
	}
	if verdict := claimVerdict(runtimeTurn("http://localhost:8082"), "The cart service listens on :8082."); !verdict.Complete() {
		t.Fatalf("the observed runtime port was reviewed: %s", verdict.Reason)
	}
	if verdict := claimVerdict(runtimeTurn("http://localhost:8083"), "The cart service listens on :8082."); verdict.Complete() {
		t.Fatal("a runtime observation on a different port supported the claim")
	}
}

// Attributing a behavior claim to the documentation is a documentation claim,
// not an observed implementation fact.
func TestDocumentationAttributionIsNotAnObservedBehaviorClaim(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimRead("README.md", "cart validates against product", 333),
	}}}
	verdict := claimVerdict(turns, "According to the README, cart validates against product.")
	if !verdict.Complete() {
		t.Fatalf("an attributed documentation claim was reviewed: %s", verdict.Reason)
	}
}

// An explicitly unverified behavior claim uses the lower-assertion option and
// is not presented as an observation.
func TestExplicitlyUnverifiedBehaviorIsNotAnObservation(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimRead("backend/docker-compose.yml", "services:\n  cart-service:\n    depends_on:\n      - product-service\n", 266),
	}}}
	verdict := claimVerdict(turns,
		"Compose declares the topology; cart validates against product is not verified.")
	if !verdict.Complete() {
		t.Fatalf("an explicitly unverified behavior claim was reviewed: %s", verdict.Reason)
	}
}

// Separate Compose services are not independent deployment boundaries.
func TestComposeTopologyDoesNotProveIndependentDeployment(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimRead("backend/docker-compose.yml",
			"services:\n  product-service:\n    build:\n      dockerfile: docker/product-service/Dockerfile\n  cart-service:\n    build:\n      dockerfile: docker/cart-service/Dockerfile\n", 266),
	}}}
	verdict := claimVerdict(turns,
		"This is a backend composed of multiple independently-deployed microservices.")
	if verdict.Complete() {
		t.Fatal("Compose service declarations were accepted as independent deployment")
	}
	if !strings.Contains(verdict.Reason, "deployment") {
		t.Fatalf("reason = %q, want the deployment boundary", verdict.Reason)
	}
}

// A Dockerfile read is a deployment artifact observation.
func TestDeploymentArtifactSupportsIndependentDeploymentClaim(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimRead("backend/docker/product-service/Dockerfile", "FROM golang:1.23-alpine AS build", 20),
	}}}
	verdict := claimVerdict(turns, "The services are independently deployed.")
	if !verdict.Complete() {
		t.Fatalf("an observed deployment artifact was not accepted: %s", verdict.Reason)
	}
}

// The practical hallucination: a byte size printed by ls was promoted to a
// line count for a file the run never read.
func TestUnobservedLineCountIsReviewed(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimListing("src", "src\nadmin/\nclient/\ncomponents/\ncontexts/\n    1202  App.tsx\n"),
	}}}
	verdict := claimVerdict(turns,
		"Entry: src/main.tsx → src/App.tsx (~1200 LOC, likely containing most routes/pages).")
	if verdict.Complete() {
		t.Fatal("an unobserved line count was accepted")
	}
	if !strings.Contains(verdict.Reason, "App.tsx") || !strings.Contains(verdict.Reason, "line") {
		t.Fatalf("reason = %q, want the line-count boundary", verdict.Reason)
	}
}

// A read total that contradicts the claimed count is a truthfulness failure,
// not a rounding difference.
func TestContradictedLineCountIsReviewed(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimRead("src/App.tsx", "import React from 'react';\nexport default App;", 40),
	}}}
	verdict := claimVerdict(turns, "src/App.tsx is about 1200 lines.")
	if verdict.Complete() {
		t.Fatal("a line count contradicted by the observed read was accepted")
	}
	if !strings.Contains(verdict.Reason, "40") || !strings.Contains(verdict.Reason, "1200") {
		t.Fatalf("reason = %q, want the claimed and observed counts", verdict.Reason)
	}
}

// A line count measured by the read is allowed.
func TestObservedLineCountCompletes(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimRead("README.md", "# E-commerce Microservices Platform", 333),
	}}}
	verdict := claimVerdict(turns, "README.md is 333 lines.")
	if !verdict.Complete() {
		t.Fatalf("an observed line count was reviewed: %s", verdict.Reason)
	}
}

// A component-set coordinate in a table row scopes the count to the files under
// those components. The extractor's file was read whole, so the count is
// supported even though the sentence names the component set rather than the
// file.
func TestObservedLineCountWithinNamedComponentCompletes(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimRead("internal/parser/golang/parser.go", "package golang", 1009),
		claimRead("internal/parser/treesitter/parser.go", "package treesitter", 321),
	}}}
	answer := "| Parsing | `internal/parser/{golang,treesitter,contracts}` | `go/ast` extractor (1009 lines), Tree-sitter extractor |"
	if verdict := claimVerdict(turns, answer); !verdict.Complete() {
		t.Fatalf("a line count observed under the named component was reviewed: %s", verdict.Reason)
	}
}

// A component-set coordinate still fails truthfulness when the observed file
// under that component reports a different total.
func TestContradictedLineCountWithinNamedComponentIsReviewed(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimRead("internal/parser/golang/parser.go", "package golang", 42),
	}}}
	answer := "| Parsing | internal/parser/{golang,treesitter} | go/ast extractor (1009 lines) |"
	verdict := claimVerdict(turns, answer)
	if verdict.Complete() {
		t.Fatal("a component-scoped line count contradicted by the observed read was accepted")
	}
	if !strings.Contains(verdict.Reason, "42") {
		t.Fatalf("reason = %q, want the observed total", verdict.Reason)
	}
}

// A bare count with no coordinate still cannot borrow an unrelated file's
// measurement. Component scoping must not become "some read in the run had this
// number".
func TestUnscopedLineCountStillRequiresACoordinate(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimRead("internal/parser/golang/parser.go", "package golang", 1009),
	}}}
	if verdict := claimVerdict(turns, "The project is 1009 lines in total."); verdict.Complete() {
		t.Fatal("an unscoped line count was accepted from an unrelated read")
	}
}

// Compose mounting the migrations directory into the PostgreSQL init hook is
// the configuration evidence that supports an auto-apply claim. A Compose file
// without that hook does not.
func TestAutoAppliedMigrationNeedsTheObservedMechanism(t *testing.T) {
	withHook := []Turn{{Results: []ToolOutcome{
		claimRead("backend/docker-compose.yml",
			"postgres:\n  volumes:\n    - ./migrations:/docker-entrypoint-initdb.d\n", 266),
	}}}
	answer := "backend/migrations/ contains SQL migrations auto-applied by Postgres init."
	if verdict := claimVerdict(withHook, answer); !verdict.Complete() {
		t.Fatalf("the observed init hook was not accepted: %s", verdict.Reason)
	}

	withoutHook := []Turn{{Results: []ToolOutcome{
		claimRead("backend/docker-compose.yml", "postgres:\n  image: postgres:15-alpine\n", 266),
	}}}
	if verdict := claimVerdict(withoutHook, answer); verdict.Complete() {
		t.Fatal("an auto-apply claim without the observed mechanism was accepted")
	}
}

// A path-scoped inference about content the run only listed is speculation,
// not an observed fact. An inference supported by the path's observed content
// is accepted.
func TestSpeculationAboutUninspectedPathIsReviewed(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimListing("supabase", "supabase\nmigrations/\n"),
	}}}
	verdict := claimVerdict(turns,
		"supabase/ — Supabase config (likely schema/edge functions or an alternative data layer).")
	if verdict.Complete() {
		t.Fatal("path-scoped speculation was accepted as an observed fact")
	}
	if !strings.Contains(verdict.Reason, "supabase") {
		t.Fatalf("reason = %q, want the speculated path", verdict.Reason)
	}

	supported := []Turn{{Results: []ToolOutcome{
		claimListing("supabase", "supabase\nmigrations/\n"),
	}}}
	if verdict := claimVerdict(supported, "supabase/ likely contains migrations."); !verdict.Complete() {
		t.Fatalf("a speculation supported by the path's listing was reviewed: %s", verdict.Reason)
	}
}

// A general inference with no path reference is not path-scoped speculation;
// it is left to the evidence and provenance gates.
func TestUnscopedInferenceIsNotClaimScopeReview(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimRead("backend/go.mod", "module ecommerce\nrequire gorm.io/gorm v1.25.5", 52),
	}}}
	verdict := claimVerdict(turns, "The backend likely uses PostgreSQL for persistence.")
	if !verdict.Complete() {
		t.Fatalf("an unscoped inference was reviewed: %s", verdict.Reason)
	}
}

// The practical repository-analysis answer mixed observed manifests and
// Compose topology with an unobserved line count, an independent-deployment
// conclusion, runtime behavior, and path-scoped speculation. All of those are
// review boundaries; the bounded test/CI report is not.
func TestPracticalRepositoryAnalysisReviewsTheUnsupportedClaims(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimListing(".", ".\nbackend/\nnode_modules/\nsrc/\nsupabase/\n   19701  README.md\n     868  package.json\n"),
		claimListing("src", "src\nadmin/\nclient/\ncomponents/\ncontexts/\n    1202  App.tsx\n     234  main.tsx\n"),
		claimListing("backend", "backend\ncmd/\ndocker/\ninternal/\nk8s/\nmigrations/\npkg/\n"),
		claimRead("README.md", "# E-commerce Microservices Platform", 333),
		claimRead("package.json", `{"dependencies":{"react":"18"}}`, 35),
		claimListing("supabase", "supabase\nmigrations/\n"),
		claimListing("backend/internal", "backend/internal\norder/\nproduct/\n"),
		claimRead("backend/go.mod", "module ecommerce\nrequire github.com/gin-gonic/gin v1.9.1", 52),
		claimRead("backend/docker-compose.yml",
			"services:\n  product-service:\n    ports:\n      - \"8081:8080\"\n  cart-service:\n    depends_on:\n      - product-service\n  order-service:\n    depends_on:\n      - cart-service\n", 266),
		claimListing("backend/cmd", "backend/cmd\napi-gateway/\ncart-service/\ndelivery-service/\nnotification-service/\norder-service/\nproduct-service/\n"),
	}}}
	answer := strings.Join([]string{
		"This is an E-commerce Microservices Platform with a React frontend and a Go backend composed of multiple independently-deployed microservices.",
		"Entry: src/main.tsx → src/App.tsx (~1200 LOC, likely containing most routes/pages).",
		"This points to a synchronous gRPC + asynchronous RabbitMQ design: cart validates against product, order consumes cart and publishes events, delivery fulfills.",
		"supabase/ — Supabase config (likely schema/edge functions or an alternative data layer).",
		"No test files or CI configuration were surfaced in the probes — worth verifying if you want to assess maturity.",
	}, "\n\n")

	assessment := AssessGrounding(claimContract(), turns, answer)
	if assessment.Pass() {
		t.Fatal("the practical answer's unsupported claims were accepted")
	}
	reason := strings.ToLower(assessment.Reason())
	for _, want := range []string{"independently-deployed", "app.tsx", "validates"} {
		if !strings.Contains(reason, want) {
			t.Fatalf("reason = %q, want %q", assessment.Reason(), want)
		}
	}
	if strings.Contains(reason, "test files") || strings.Contains(reason, "ci configuration") {
		t.Fatalf("the bounded probe report was still treated as an absence claim: %q", assessment.Reason())
	}

	// The completion boundary uses the bounded reason. The key behavior and
	// deployment classes must survive that bound, not only the direct
	// assessment.
	verdict := claimVerdict(turns, answer)
	if verdict.Complete() {
		t.Fatal("the practical answer completed")
	}
	for _, want := range []string{"validates", "independently-deployed", "app.tsx"} {
		if !strings.Contains(strings.ToLower(verdict.Reason), want) {
			t.Fatalf("completion reason = %q, want %q", verdict.Reason, want)
		}
	}
	if strings.Contains(strings.ToLower(verdict.Reason), "test files") {
		t.Fatalf("completion reason retained the bounded probe report: %q", verdict.Reason)
	}
}

// A claim inside a quoted code block is not a prose assertion.
func TestClaimAuditIgnoresFencedCode(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimRead("README.md", "# E-commerce Microservices Platform", 333),
	}}}
	answer := "The observed output was:\n```\nsrc/App.tsx (~1200 LOC)\n```\nThe README describes the project."
	verdict := claimVerdict(turns, answer)
	if !verdict.Complete() {
		t.Fatalf("a quoted code block was treated as a claim: %s", verdict.Reason)
	}
}

// session276Overview reproduces the structural overview the observed session
// received: a Go-only build over a TypeScript project. Every navigation count
// is unobservable and the inventory is complete.
func session276Overview() ToolOutcome {
	return ToolOutcome{
		ToolName: "structure",
		Args:     map[string]any{"view": "overview"},
		Result: Result{
			Text: "status: truncated\nview: overview\ngraph_state: CURRENT\n" +
				"scope: PARTIAL\ninventory: COMPLETE\nstructural: UNSUPPORTED\n" +
				"result: TRUNCATED (files 10 of 14)\n",
			Details: map[string]any{
				"view":                  "overview",
				"graph_state":           "CURRENT",
				"truncated":             true,
				"reason":                "file_limit",
				"scope_complete":        false,
				"excluded_source_files": 1,
				"inventory_complete":    true,
				"structural_complete":   false,
				"completeness":          "UNSUPPORTED",
				"parsed_files":          0,
				"pending_files":         0,
				"failed_files":          0,
				"test_files":            0,
				"files":                 14,
				"unsupported_languages": []map[string]any{{"extension": ".tsx", "files": 3}},
				"complete":              false,
			},
		},
	}
}

// The observed session-276 answer: the survey was grounded in real source
// reads and bounded its negatives to what it inspected. The negative
// conclusion check reviewed it anyway, so the run ended needs_review with no
// recap and nothing to act on.
func TestSurveyAnswerBoundedToInspectedScopeIsNotAnAbsenceClaim(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		session276Overview(),
		claimListing(".", "AGENTS.md\nREADME.md\napp\nnext.config.ts\npackage.json\nstyles.css\ntsconfig.json\n"),
		claimGlob("app/**/*", "app/page.tsx\napp/portfolio.tsx\napp/globals.css\napp/layout.tsx\napp/favicon.ico\n"),
		claimRead("README.md", "# Getting Started\n\nRun `npm run dev`.\n", 36),
		claimRead("package.json", `{"dependencies":{"next":"16.4.6","react":"19.3.0"},"devDependencies":{"typescript":"^5","tailwindcss":"^4.3.3"}}`, 26),
		claimRead("app/page.tsx", "import Portfolio from \"./portfolio\";\n\nexport default function Page() {\n  return <Portfolio />;\n}\n", 5),
		claimRead("app/layout.tsx", "export const metadata = { title: \"John Martin — AI & Agent Developer\" };\n", 28),
		claimRead("app/portfolio.tsx", "export default function Portfolio() {\n  return <main>About Skills Projects Contact</main>;\n}\n", 204),
	}}}
	answer := strings.Join([]string{
		"This is a Next.js 16 / React 19 single-page portfolio site (\"web-test5\"), bootstrapped from create-next-app.",
		"What it is:",
		"- A client-rendered animated portfolio for \"John Martin — AI & Agent Developer\" (app/layout.tsx metadata; app/portfolio.tsx).",
		"- The home route (app/page.tsx) renders the Portfolio component, which is a single-screen interactive experience.",
		"Tech details:",
		"- Next.js 16.4.6, React 19.3.0, TypeScript 5, Tailwind CSS 4.3.3.",
		"- UI behavior: pill navigation between sections, animated metric counter, dynamic --hue CSS variable theming per section.",
		"- No API routes, no database, no tests detected in inspected scope (test inventory not queried), no additional pages beyond /.",
		"Evidence gaps: the test inventory wasn't queried, and portfolio.tsx was partially truncated in the read output.",
	}, "\n")

	assessment := AssessGrounding(claimContract(), turns, answer)
	for _, issue := range assessment.Issues {
		if issue.Code == "unsupported_negative_conclusion" {
			t.Fatalf("bounded survey answer was treated as an absence claim: %s", issue.Detail)
		}
	}
	verdict := claimVerdict(turns, answer)
	if !verdict.Complete() {
		t.Fatalf("grounded survey was not completed: %s", verdict.Reason)
	}
}

func claimBash(command, text string) ToolOutcome {
	return ToolOutcome{
		ToolName: "bash",
		Args:     map[string]any{"command": command},
		Result:   Result{Text: text, Executes: true, Finished: true},
	}
}

// A model pages a large file with sed instead of the read tool. The answer's
// "first ~90 lines" names the excerpt it used, not the file's total length; the
// audit must not turn that into a byte-size-to-line-count failure.
func TestShellReadWindowIsNotATotalLineCount(t *testing.T) {
	text := strings.Repeat("func wiring() {}\n", 90)
	turns := []Turn{{Results: []ToolOutcome{
		claimBash("cd backend && sed -n '1,90p' layout/bounded_context.go", text),
	}}}
	verdict := claimVerdict(turns,
		"The contexts are wired in backend/layout/bounded_context.go (first ~90 lines).")
	if !verdict.Complete() {
		t.Fatalf("a documented read window was reviewed: %s", verdict.Reason)
	}
}

// A whole-file shell read reports the same total as the read tool, so a total
// line count from it is an observed measurement.
func TestShellWholeFileLineCountCompletes(t *testing.T) {
	text := strings.Repeat("line\n", 40)
	turns := []Turn{{Results: []ToolOutcome{
		claimBash("cat src/App.tsx", text),
	}}}
	verdict := claimVerdict(turns, "src/App.tsx is 40 lines.")
	if !verdict.Complete() {
		t.Fatalf("a whole-file shell read was not accepted: %s", verdict.Reason)
	}
}

// A paged read is not a whole-file measurement. Claiming the page length as
// the file total stays a review boundary.
func TestShellPagedReadIsNotATotalLineCount(t *testing.T) {
	text := strings.Repeat("line\n", 90)
	turns := []Turn{{Results: []ToolOutcome{
		claimBash("sed -n '1,90p' src/App.tsx", text),
	}}}
	verdict := claimVerdict(turns, "src/App.tsx is 90 lines.")
	if verdict.Complete() {
		t.Fatal("a paged shell read was accepted as a file total")
	}
	if !strings.Contains(verdict.Reason, "page") {
		t.Fatalf("reason = %q, want the paged-read boundary", verdict.Reason)
	}
}

func TestShellSourceReadsTrackWorkingDirectoryAndPages(t *testing.T) {
	reads := ShellSourceReads("cd backend && sed -n '1,90p' layout/bounded_context.go")
	if len(reads) != 1 || reads[0].Path != "backend/layout/bounded_context.go" || reads[0].WholeFile {
		t.Fatalf("paged read = %+v", reads)
	}
	reads = ShellSourceReads("cat backend/Readme.md")
	if len(reads) != 1 || reads[0].Path != "backend/Readme.md" || !reads[0].WholeFile {
		t.Fatalf("whole-file read = %+v", reads)
	}
}

func TestShellSourceReadsIgnoreRedirections(t *testing.T) {
	reads := ShellSourceReads("cat README.md 2>/dev/null | head -100")
	if len(reads) != 1 || reads[0].Path != "README.md" || reads[0].WholeFile {
		t.Fatalf("redirected read = %+v", reads)
	}
}

// The exact review shape from the ecommerce run: a listing prints a byte
// size, the model pages the file with sed, and the answer describes that page.
// The listing is not a line count, but the sed read is a real observation.
func TestShellPageAgainstListingCompletes(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimListing("backend/layout", "3901  bounded_context.go\n"),
		claimBash("cd backend && sed -n '1,90p' layout/bounded_context.go",
			strings.Repeat("func wiring() {}\n", 90)),
	}}}
	verdict := claimVerdict(turns,
		"Composition lives in backend/layout/bounded_context.go (first ~90 lines).")
	if !verdict.Complete() {
		t.Fatalf("a shell-paged source file was reviewed: %s", verdict.Reason)
	}
}

func TestTruncatedShellCaptureIsNotATotalLineCount(t *testing.T) {
	text := strings.Repeat("line\n", 40) + "\n[output truncated at 30000 bytes]\n"
	turns := []Turn{{Results: []ToolOutcome{
		claimBash("cat src/App.tsx", text),
	}}}
	verdict := claimVerdict(turns, "src/App.tsx is 40 lines.")
	if verdict.Complete() {
		t.Fatal("a truncated shell capture was accepted as a file total")
	}
}

// A count inside a parenthetical annotation belongs to the path that
// introduces it. The completion audit bound "97 lines" to the *next* file in
// the sentence ("order.go", read at 413 lines) and rejected a corrected answer
// that had already clarified the attribution.
func TestParentheticalLineCountBindsToItsOwnFile(t *testing.T) {
	sentence := "**`backend/checkout/domain/order_factory.go`** (read in full, 97 lines) and " +
		"**`backend/checkout/domain/order.go`** (read, 413 lines, first ~125 lines observed in detail; " +
		"the 97-line count belongs to `order_factory.go`)."
	turns := []Turn{{Results: []ToolOutcome{
		claimRead("backend/checkout/domain/order_factory.go", "1\tx\n", 97),
		claimRead("backend/checkout/domain/order.go", "1\tx\n", 413),
	}}}
	if issue := lineCountClaimIssue(sentence, turns); issue != nil {
		t.Fatalf("a parenthetical count was bound to the wrong file: %+v", issue)
	}
}

// A terminal answer conclusion is a control observation, not a proof. When the
// answer itself makes an unsupported absence claim, the run is a review even if
// the model already recorded ANSWERED.
func TestTerminalAnswerConclusionCannotOverrideGroundingVeto(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimListing(".", "README.md\npackage.json\nbackend\nsrc\nsupabase\n"),
		{
			CallID:   "conclude-1",
			ToolName: "conclude",
			Args: map[string]any{
				"verdict": "ANSWERED", "status": "FINAL",
				"evidence": "the repository root was listed",
			},
			Result: Result{
				Text: "answer: ANSWERED\nthe repository root was listed",
				Details: map[string]any{
					"verdict": "ANSWERED", "status": "FINAL", "mode": "answer",
					"evidence": "the repository root was listed",
				},
			},
		},
	}}}
	verdict := claimVerdict(turns, "No test files were found in the repository by the probes.")
	if verdict.Complete() {
		t.Fatal("a terminal answer conclusion overrode the grounding veto")
	}
	if !strings.Contains(verdict.Reason, "intent grounding") {
		t.Fatalf("reason = %q, want the grounding boundary", verdict.Reason)
	}
}

// A `wc -l <path>` measurement is an observed line count for that path. A
// directory listing's byte size is not; neither is another file's count.
func TestCommandLineCountForNamedPath(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{{
		ToolName: "bash",
		Args:     map[string]any{"command": "wc -l backend/layout/bounded_context.go"},
		Result:   Result{Text: "314 backend/layout/bounded_context.go\n", Executes: true},
	}}}}
	if issue := lineCountClaimIssue("layout: backend/layout/bounded_context.go (314 lines)", turns); issue != nil {
		t.Fatalf("a measured line count was reviewed: %+v", issue)
	}
	mismatch := "layout: backend/layout/bounded_context.go (40 lines)"
	if issue := lineCountClaimIssue(mismatch, turns); issue == nil || !strings.Contains(issue.Detail, "314") {
		t.Fatalf("a contradicted count = %+v, want the observed 314", issue)
	}
	other := "cart: backend/cart/bounded_context.go (314 lines)"
	if issue := lineCountClaimIssue(other, turns); issue == nil {
		t.Fatal("another file's measurement satisfied the count")
	}
}

// A capability list names CLI surfaces. The item "test-impact selection/
// publishing" is a label, not a runtime-behavior sentence about the earlier
// "search" capability. The source observation for the CLI must be able to
// support the label without being filtered by an unrelated earlier component.
func TestCapabilityListBehaviorLabelUsesSourceObservation(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimRead("crates/gry-cli/src/main.rs",
			"fn run_test_impact() { test_impact::publish(); }", 1561),
	}}}
	answer := "Capabilities (observed in CLI command surface)\n" +
		"Indexing (full/incremental/async/watch), status/projects, search (symbol + source text with graph context), trace (callers/callees/paths), snippets, file outlines, schema, read-only Cypher queries, architecture summaries, coverage, change impact, bounded task context (3 profiles: context/scout/auditor), lifecycle hooks, ADR management, runtime trace ingestion, snapshot comparison, test-impact selection/publishing, config, MCP client install/uninstall (18 supported harnesses), skill install, update, doctor."
	verdict := claimVerdict(turns, answer)
	if !verdict.Complete() {
		t.Fatalf("a capability list was reviewed: %s", verdict.Reason)
	}
}

// The label handling must not turn a capability label into an unverified
// freebie: without a source observation carrying the behavior, the claim still
// reviews.
func TestCapabilityLabelWithoutObservationStillReviews(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimRead("crates/gry-cli/src/main.rs", "fn main() {}", 1),
	}}}
	verdict := claimVerdict(turns,
		"Capabilities: search, test-impact selection/publishing, config.")
	if verdict.Complete() {
		t.Fatal("a capability label without source evidence completed")
	}
	if !strings.Contains(strings.ToLower(verdict.Reason), "publishing") {
		t.Fatalf("reason = %q, want the unobserved behavior", verdict.Reason)
	}
}

// A documentation sentence reports what the README says; it is not a claim
// that the repository lacks the subject. The same sentence without the
// attribution is a world absence and still needs coverage.
func TestDocumentationAttributedAbsenceIsNotAWorldClaim(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{claimRead("README.md", "There is no hosted service.", 20)}}}
	attributed := "The README states there is no hosted service, API key, or telemetry."
	if claims := negativeClaims(attributed); len(claims) != 0 {
		t.Fatalf("attributed absence produced world claims: %+v", claims)
	}
	if codes := evidenceCodes(t, turns, attributed); codes["unsupported_negative_conclusion"] {
		t.Fatalf("attributed absence was reviewed as a world absence: %v", codes)
	}

	world := "There is no hosted service."
	if claims := negativeClaims(world); len(claims) == 0 {
		t.Fatal("an unattributed hosted-service absence was not audited")
	}
	if codes := evidenceCodes(t, turns, world); !codes["unsupported_negative_conclusion"] {
		t.Fatalf("unattributed absence was accepted: %v", codes)
	}
}

// The singular "document" form is the same attribution as "README": it reports
// the document's statement, not a world absence. Missing it audited a truthful
// documentary sentence as an unsupported negative conclusion.
func TestDocumentAttributionIsNotAWorldClaim(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimRead("docs/CAPABILITIES.md", "There is no external LSP runtime.", 10),
	}}}
	answer := "The document states there is no external LSP runtime (LANG-06, LANG-10, Known limits)."
	if claims := negativeClaims(answer); len(claims) != 0 {
		t.Fatalf("document attribution produced world claims: %+v", claims)
	}
	if codes := evidenceCodes(t, turns, answer); codes["unsupported_negative_conclusion"] {
		t.Fatalf("document attribution was reviewed as a world absence: %v", codes)
	}
}

// A contrast after the attribution turns the sentence back into a world
// conclusion; the documentation cannot lend its evidence to the second clause.
func TestAttributedAbsenceContrastRemainsAWorldClaim(t *testing.T) {
	answer := "The README states there is no hosted service, so the project has no hosted service."
	claims := negativeClaims(answer)
	if len(claims) == 0 {
		t.Fatal("contrast absence was excused by an earlier attribution")
	}
	found := false
	for _, claim := range claims {
		if strings.Contains(strings.ToLower(claim.Subject), "hosted") {
			found = true
		}
	}
	if !found {
		t.Fatalf("claims = %+v, want the hosted-service conclusion", claims)
	}
}

// A list item under a documentation-attributed section is a report of that
// section, not an independently evidenced world absence.
func TestAttributedAbsenceSectionScopesItsBullets(t *testing.T) {
	answer := "**Interfaces and storage (per README — documentation claim)**\n- Local SQLite only; no hosted service, API key, or telemetry."
	if claims := negativeClaims(answer); len(claims) != 0 {
		t.Fatalf("section-attributed absence produced world claims: %+v", claims)
	}
}

// A source file's own documentation says what the file claims; the audit must
// treat that as attribution, not as an unsupported implementation claim.
func TestDocumentedSourceClaimIsAttribution(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimRead("crates/gry-store/src/lib.rs", "//! SQLite persistence for the gry knowledge graph.", 2317),
	}}}
	answer := "crates/gry-store/src/lib.rs line 1 documents the crate as SQLite persistence for the knowledge graph."
	if issues := claimScopeIssues(answer, turns); len(issues) != 0 {
		t.Fatalf("documented source claim was audited as an implementation claim: %+v", issues)
	}
}

// A read window that shows the SQL call is a concrete source operation for the
// SQLite dependency, even when the alias appears in a different line of the
// same file.
func TestSQLiteOperationIsCreditedFromSQLCall(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimRead("crates/gry-store/src/schema.rs", "use rusqlite::Connection;\nconn.execute_batch(\"CREATE TABLE nodes (id INTEGER)\");", 80),
	}}}
	answer := "gry-store performs SQLite database operations over the nodes table."
	if issues := claimScopeIssues(answer, turns); len(issues) != 0 {
		t.Fatalf("a concrete SQL operation was not credited: %+v", issues)
	}

	importOnly := []Turn{{Results: []ToolOutcome{
		claimRead("crates/gry-store/src/schema.rs", "use rusqlite::Connection;", 80),
	}}}
	if issues := claimScopeIssues(answer, importOnly); len(issues) == 0 {
		t.Fatal("an import was credited as an operation")
	}
}

// A deliberate wc -l measurement is authoritative for the named file; a
// same-named partial read from another crate must not override it.
func TestMeasuredLineCountBeatsASameNamedRead(t *testing.T) {
	command := ToolOutcome{
		ToolName: "bash",
		Args:     map[string]any{"command": "wc -l crates/gry-store/src/lib.rs"},
		Result:   Result{Text: "2317 crates/gry-store/src/lib.rs\n", Executes: true},
	}
	turns := []Turn{{Results: []ToolOutcome{
		claimRead("crates/gry-parse/src/lib.rs", "pub mod config;", 23),
		command,
	}}}
	answer := "gry-store keeps its graph in one large `lib.rs`, measured at 2317 lines by `wc -l` in this session."
	if issues := claimScopeIssues(answer, turns); len(issues) != 0 {
		t.Fatalf("the measured total was overridden by a partial read: %+v", issues)
	}
}

// A complete recursive inventory with no authored files proves generic file
// absence, including design notes like "no separate audio asset files". The
// redaction-free empty scan must not be refused because VCS/runtime metadata
// directories exist alongside the empty project tree.
func TestEmptyCompleteInventorySupportsFileAbsence(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{{
		ToolName: "glob",
		Args:     map[string]any{"pattern": "**/*", "gitignore": true, "hidden": true},
		Result: Result{
			Text: "No files matched.",
			Details: map[string]any{
				"matches": 0, "pattern": "**/*", "path": "", "ignored": 0,
				"excluded": 0, "gitignore": true, "paths": []string{},
			},
		},
	}}}}
	turns[0].Results = append(turns[0].Results, ToolOutcome{
		ToolName: "ls",
		Args:     map[string]any{"path": ".", "hidden": true},
		Result: Result{
			Text: ".git/\n.ohgo/\n",
			Details: map[string]any{
				"path": ".", "entries": 2, "depth": 0, "truncated": false,
				"paths": []string{".git/", ".ohgo/"}, "ignored": 0, "excluded": 0,
			},
		},
	})
	answer := "The inspected workspace contains no project source files — only .git/ and .ohgo/. " +
		"This design needs no separate audio asset files."
	verdict := claimVerdict(turns, answer)
	if !verdict.Complete() {
		t.Fatalf("complete empty inventory rejected file absence: %s", verdict.Reason)
	}
}
