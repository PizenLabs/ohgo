package cognition

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// structureTestOutcome builds one structural observation with the exact
// completeness axes the claim projection must respect.
func structureTestOutcome(id, view string, details map[string]any) agent.ToolOutcome {
	args := map[string]any{"view": view}
	if path, ok := details["path"].(string); ok {
		args["path"] = path
	}
	return agent.ToolOutcome{
		CallID: id, ToolName: "structure", Args: args,
		Result: agent.Result{Text: view + " observation", Details: details},
	}
}

func claimState(t *testing.T, shape TaskShape, outcomes ...agent.ToolOutcome) *EvidenceState {
	t.Helper()
	state := NewEvidenceState()
	state.ObserveTurns(shape, []agent.Turn{{Results: outcomes}})
	return state
}

func frontierText(summary ClaimSummary) string {
	return strings.Join(summary.EvidenceFrontier(), "\n")
}

// A documentation-only observation establishes documentation and nothing
// stronger. The frontier names what would change that.
func TestClaimFrontierDocumentationOnly(t *testing.T) {
	shape := broadShape(RepositoryFacts{Go: true})
	state := claimState(t, shape, readEvidenceForTest("read-1", "README.md", "# Project"))
	summary := state.ClaimSummary()
	if !summary.HasDocumentation || summary.HasImplementation || summary.HasConfiguration {
		t.Fatalf("documentation-only summary = %+v", summary)
	}
	rendered := RenderState(shape, state, SummarizeExecution(nil),
		Sufficiency{State: Insufficient, Stage: StageExplore}, CandidateSet{}, 0, 0)
	if !strings.Contains(rendered, "documented=OBSERVED") ||
		!strings.Contains(rendered, "implementation=NOT_OBSERVED") {
		t.Fatalf("state block did not keep documentation separate:\n%s", rendered)
	}
}

// Configuration establishes what is declared. It does not establish an
// implementation observation, and its dependency signal is DECLARED only.
func TestClaimFrontierConfigurationOnly(t *testing.T) {
	shape := broadShape(RepositoryFacts{Go: true})
	state := claimState(t, shape,
		readEvidenceForTest("read-1", "backend/go.mod", "module ecommerce\nrequire github.com/redis/go-redis/v9 v9.5.0"),
		readEvidenceForTest("read-2", "backend/docker-compose.yml", "services:\n  redis:\n    image: redis:7"),
	)
	summary := state.ClaimSummary()
	if !summary.HasConfiguration || summary.HasImplementation {
		t.Fatalf("configuration summary = %+v", summary)
	}
	if summary.DependencyLevel != "DECLARED" {
		t.Fatalf("dependency level = %q, want DECLARED", summary.DependencyLevel)
	}
	frontier := frontierText(summary)
	if !strings.Contains(frontier, "SOURCE_CONTENT missing") {
		t.Fatalf("frontier = %q, want implementation source missing", frontier)
	}
}

// A directory listing is inventory. It proves names exist; it is not source
// content and not a source-path-only observation.
func TestClaimFrontierInventoryOnly(t *testing.T) {
	shape := broadShape(RepositoryFacts{Go: true})
	state := claimState(t, shape, agent.ToolOutcome{
		CallID: "ls-1", ToolName: "ls", Args: map[string]any{"path": "backend/internal"},
		Result: agent.Result{Text: "backend/internal\norder/\nproduct/\n",
			Details: map[string]any{"path": "backend/internal", "entries": 2}},
	})
	summary := state.ClaimSummary()
	if !summary.HasInventory || summary.HasImplementation || summary.HasSourcePath {
		t.Fatalf("inventory summary = %+v", summary)
	}
	frontier := frontierText(summary)
	if !strings.Contains(frontier, "component order") ||
		!strings.Contains(frontier, "SOURCE_CONTENT missing") {
		t.Fatalf("frontier = %q, want the component source gap", frontier)
	}
	if !strings.Contains(frontier, "read backend/internal/order") {
		t.Fatalf("frontier = %q, want a concrete acquisition coordinate", frontier)
	}
}

// A glob returns source coordinates, not source content. The frontier names
// the component whose content is still missing.
func TestClaimFrontierSourcePathWithoutContent(t *testing.T) {
	shape := broadShape(RepositoryFacts{Go: true})
	state := claimState(t, shape, agent.ToolOutcome{
		CallID: "glob-1", ToolName: "glob", Args: map[string]any{"pattern": "**/*.go"},
		Result: agent.Result{
			Text: "backend/internal/product/service.go\n",
			Details: map[string]any{
				"pattern": "**/*.go", "matches": 1, "ignored": 0, "excluded": 0,
				"gitignore": true,
			},
		},
	})
	summary := state.ClaimSummary()
	if summary.HasImplementation || !summary.HasSourcePath {
		t.Fatalf("glob summary = %+v, want source path without implementation", summary)
	}
	if !strings.Contains(frontierText(summary), "component product") {
		t.Fatalf("frontier = %q, want product source missing", frontierText(summary))
	}
}

// Source content for one component is implementation evidence for that
// component only. A second component remains a gap.
func TestClaimFrontierSourceContentIsComponentScoped(t *testing.T) {
	shape := broadShape(RepositoryFacts{Go: true})
	state := claimState(t, shape,
		agent.ToolOutcome{
			CallID: "ls-1", ToolName: "ls", Args: map[string]any{"path": "backend/internal"},
			Result: agent.Result{Text: "backend/internal\norder/\nproduct/\n",
				Details: map[string]any{"path": "backend/internal", "entries": 2}},
		},
		readEvidenceForTest("read-1", "backend/internal/product/service.go", "package product"),
	)
	summary := state.ClaimSummary()
	if !summary.HasImplementation {
		t.Fatalf("source read was not implementation: %+v", summary)
	}
	components := map[string]ComponentEvidence{}
	for _, component := range summary.Components {
		components[component.Name] = component
	}
	if !components["product"].SourceContent {
		t.Fatalf("components = %+v, want product source content", summary.Components)
	}
	if components["order"].SourceContent {
		t.Fatalf("components = %+v, product source leaked to order", summary.Components)
	}
	frontier := frontierText(summary)
	if !strings.Contains(frontier, "component order") {
		t.Fatalf("frontier = %q, want order source missing", frontier)
	}
	if strings.Contains(frontier, "component product") {
		t.Fatalf("frontier = %q, product should not be a gap", frontier)
	}
}

// An imported dependency is weaker than a source operation. The state block
// must say so before the model writes "uses".
func TestClaimFrontierDependencyStrength(t *testing.T) {
	shape := broadShape(RepositoryFacts{Go: true})
	importOnly := claimState(t, shape,
		readEvidenceForTest("read-1", "backend/internal/product/cache.go",
			"package product\nimport \"github.com/redis/go-redis/v9\""),
	)
	summary := importOnly.ClaimSummary()
	if summary.DependencyLevel != "IMPORTED" {
		t.Fatalf("dependency level = %q, want IMPORTED", summary.DependencyLevel)
	}
	if !strings.Contains(frontierText(summary), "IMPORTED only") {
		t.Fatalf("frontier = %q, want the import/use distinction", frontierText(summary))
	}

	used := claimState(t, shape,
		readEvidenceForTest("read-1", "backend/internal/product/cache.go",
			"package product\nimport \"github.com/redis/go-redis/v9\"\nfunc New(){ r := redis.NewClient(nil) }\nfunc Get(){ r.Get(ctx, k) }"),
	)
	if got := used.ClaimSummary().DependencyLevel; got != "USED_IN_SOURCE" {
		t.Fatalf("dependency level = %q, want USED_IN_SOURCE", got)
	}
}

// A live runtime is its own evidence class. It does not become a dependency
// signal unless the observation names the dependency and a readiness/operation.
func TestClaimFrontierRuntimeEvidence(t *testing.T) {
	shape := broadShape(RepositoryFacts{Go: true})
	plain := claimState(t, shape, agent.ToolOutcome{
		CallID: "verify-1", ToolName: "verify",
		Result: agent.Result{
			Text: "runtime ready",
			Runtime: &agent.RuntimeEvidence{
				Command: "go run ./backend/cmd/product-service",
				URL:     "http://localhost:8081",
				Checks:  1,
			},
		},
	})
	summary := plain.ClaimSummary()
	if !summary.HasRuntime {
		t.Fatalf("runtime observation was not recorded: %+v", summary)
	}
	if summary.DependencyLevel == "RUNTIME" {
		t.Fatalf("a runtime without a dependency name became a dependency signal: %+v", summary)
	}

	withDependency := claimState(t, shape, agent.ToolOutcome{
		CallID: "verify-2", ToolName: "verify",
		Result: agent.Result{
			Text: "redis ping ok",
			Runtime: &agent.RuntimeEvidence{
				Command: "go run ./backend/cmd/product-service",
				URL:     "http://localhost:8081",
				Checks:  1,
			},
		},
	})
	if got := withDependency.ClaimSummary().DependencyLevel; got != "RUNTIME" {
		t.Fatalf("dependency level = %q, want RUNTIME", got)
	}
}

// A complete current test inventory is the only state that permits the
// absence claim; a partial or stale one keeps the frontier open.
func TestClaimFrontierTestInventoryStates(t *testing.T) {
	completeDetails := map[string]any{
		"view": "tests", "graph_state": "CURRENT", "complete": true,
		"partial": false, "truncated": false, "scope_complete": true,
		"inventory_complete": true, "structural_complete": true,
		"completeness": "COMPLETE", "test_files": 0, "total": 0,
	}
	shape := broadShape(RepositoryFacts{Go: true})
	complete := claimState(t, shape, structureTestOutcome("tests-1", "tests", completeDetails))
	summary := complete.ClaimSummary()
	if summary.TestInventory != "COMPLETE" {
		t.Fatalf("complete inventory = %q", summary.TestInventory)
	}
	if strings.Contains(frontierText(summary), "test absence") {
		t.Fatalf("complete inventory frontier = %q, want no test gap", frontierText(summary))
	}

	partialDetails := map[string]any{
		"view": "tests", "graph_state": "CURRENT", "complete": false,
		"partial": true, "truncated": false, "scope_complete": false,
		"inventory_complete": true, "structural_complete": true,
		"completeness": "COMPLETE", "test_files": 0, "total": 0,
	}
	partial := claimState(t, shape, structureTestOutcome("tests-1", "tests", partialDetails))
	if got := partial.ClaimSummary().TestInventory; got != "PARTIAL" {
		t.Fatalf("partial inventory = %q, want PARTIAL", got)
	}
	if !strings.Contains(frontierText(partial.ClaimSummary()), "test absence") {
		t.Fatalf("partial frontier = %q, want the test gap", frontierText(partial.ClaimSummary()))
	}

	staleDetails := cloneMap(completeDetails)
	staleDetails["graph_state"] = "STALE"
	stale := claimState(t, shape, structureTestOutcome("tests-1", "tests", staleDetails))
	if got := stale.ClaimSummary().TestInventory; got != "PARTIAL" {
		t.Fatalf("stale inventory = %q, want PARTIAL", got)
	}
}

// A complete overview that observed zero files has already settled the test
// inventory: there is no file in which a test could live. A non-empty overview
// still needs the semantic tests view because test naming is convention-based.
func TestEmptyCompleteOverviewSettlesTestInventory(t *testing.T) {
	shape := broadShape(RepositoryFacts{Go: true})
	emptyDetails := map[string]any{
		"view": "overview", "graph_state": "CURRENT", "complete": true,
		"partial": false, "truncated": false, "scope_complete": true,
		"inventory_complete": true, "structural_complete": true,
		"completeness": "COMPLETE", "test_files": 0, "files": []any{},
		"excluded_roots": []any{}, "excluded_source_files": 0,
		"snapshot": map[string]any{"files": 0, "tests": 0, "test_files": 0},
	}
	state := claimState(t, shape, structureTestOutcome("overview-1", "overview", emptyDetails))
	summary := state.ClaimSummary()
	if got := summary.TestInventory; got != "COMPLETE" {
		t.Fatalf("empty overview test inventory = %q, want COMPLETE", got)
	}
	if !summary.InventoryEmpty {
		t.Fatal("empty overview did not report an empty inventory")
	}
	if !state.Satisfied("test_inventory", ExecutionState{}) {
		t.Fatal("an empty complete overview did not satisfy the test inventory requirement")
	}
	if frontier := frontierText(summary); strings.Contains(frontier, "SOURCE_CONTENT missing") {
		t.Fatalf("empty inventory frontier = %q, want no implementation gap", frontier)
	}
	rendered := RenderState(shape, state, SummarizeExecution(nil),
		Sufficiency{State: Sufficient, Stage: StageAnswer}, CandidateSet{}, 0, 0)
	if strings.Contains(rendered, "implementation -> SOURCE_CONTENT missing") {
		t.Fatalf("state block demanded implementation from an empty inventory:\n%s", rendered)
	}

	nonEmptyDetails := cloneMap(emptyDetails)
	nonEmptyDetails["files"] = []any{map[string]any{"path": "main.go"}}
	nonEmptyDetails["snapshot"] = map[string]any{"files": 1, "tests": 0, "test_files": 0}
	nonEmpty := claimState(t, shape, structureTestOutcome("overview-2", "overview", nonEmptyDetails))
	if got := nonEmpty.ClaimSummary().TestInventory; got == "COMPLETE" {
		t.Fatalf("a non-empty overview settled the test inventory: %+v", nonEmpty.ClaimSummary())
	}
}

// A truncated or partially scoped inventory is a disclosed gap, not a complete
// repository account.
func TestClaimFrontierScopeAndTruncation(t *testing.T) {
	shape := broadShape(RepositoryFacts{Go: true})
	details := map[string]any{
		"view": "overview", "graph_state": "CURRENT", "complete": false,
		"partial": true, "truncated": true, "scope_complete": false,
		"inventory_complete": true, "structural_complete": false,
		"completeness": "UNPARSED", "test_files": 1, "total": 0,
		"excluded_source_files": 2,
		"excluded_roots": []map[string]any{
			{"path": "vendor", "reason": "repository scope"},
		},
		"unsupported_languages": []map[string]any{
			{"extension": ".tsx", "files": 3},
		},
	}
	state := claimState(t, shape, structureTestOutcome("overview-1", "overview", details))
	summary := state.ClaimSummary()
	if summary.StructuralScope != "PARTIAL" || summary.ExcludedRoots != 1 ||
		summary.ExcludedSourceFiles != 2 || summary.UnsupportedSources != 3 || !summary.Truncated {
		t.Fatalf("scope summary = %+v", summary)
	}
	frontier := frontierText(summary)
	for _, want := range []string{"scope -> PARTIAL", "TRUNCATED", "unsupported source"} {
		if !strings.Contains(frontier, want) {
			t.Fatalf("frontier = %q, want %q", frontier, want)
		}
	}
}

// An unsupported source language is inventoried but not structurally
// observed. The state block must not present it as covered.
func TestClaimFrontierUnsupportedSource(t *testing.T) {
	shape := broadShape(RepositoryFacts{Go: true, TypeScript: true})
	state := claimState(t, shape, structureTestOutcome("overview-1", "overview", map[string]any{
		"view": "overview", "graph_state": "CURRENT", "complete": true,
		"scope_complete": true, "inventory_complete": true,
		"structural_complete": true, "completeness": "COMPLETE",
		"test_files": 0, "total": 0,
		"unsupported_languages": []map[string]any{{"extension": ".tsx", "files": 4}},
	}))
	summary := state.ClaimSummary()
	if summary.UnsupportedSources != 4 {
		t.Fatalf("unsupported sources = %d, want 4", summary.UnsupportedSources)
	}
	if !strings.Contains(frontierText(summary), "unsupported source") {
		t.Fatalf("frontier = %q, want the unsupported source gap", frontierText(summary))
	}
}

// A broad overview question that names tests acquires the complete inventory
// requirement; an ordinary targeted question does not.
func TestTestInventoryRequirementIsClaimDriven(t *testing.T) {
	_, broad := regressionShape("Analyze this project's test coverage.", RepositoryFacts{Go: true})
	requireNeed(t, broad, "test_inventory", true)

	_, targeted := regressionShape("Read order/checkout.go", RepositoryFacts{Go: true})
	requireNeed(t, targeted, "test_inventory", false)
}

// A test-coverage request acquires the complete inventory requirement and the
// sufficiency layer names the exact acquisition when it is missing.
func TestTestInventoryRequirementDrivesSufficiency(t *testing.T) {
	_, shape := regressionShape("Analyze this project's test coverage.", RepositoryFacts{Go: true})
	empty := NewEvidenceState()
	suff := EvaluateSufficiency(shape, empty, ExecutionState{}, false)
	if suff.State != Insufficient {
		t.Fatalf("empty evidence = %s, want INSUFFICIENT", suff.State)
	}
	if !containsString(suff.Missing, "test_inventory") {
		t.Fatalf("missing = %v, want test_inventory", suff.Missing)
	}
	if !strings.Contains(strings.Join(suff.Next, " "), "structure") {
		t.Fatalf("next = %v, want the structure tests acquisition", suff.Next)
	}

	state := claimState(t, shape,
		readEvidenceForTest("read-1", "README.md", "# Demo"),
		structureTestOutcome("tests-1", "tests", map[string]any{
			"view": "tests", "graph_state": "CURRENT", "complete": true,
			"partial": false, "truncated": false, "scope_complete": true,
			"inventory_complete": true, "structural_complete": true,
			"completeness": "COMPLETE", "test_files": 0, "total": 0,
		}),
	)
	suff = EvaluateSufficiency(shape, state, ExecutionState{}, false)
	if suff.State != Sufficient {
		t.Fatalf("complete inventory + overview = %s/%s, want SUFFICIENT: %v",
			suff.State, suff.Stage, suff.Missing)
	}
}

// cloneMap copies a small details map so a test can vary one axis.
func cloneMap(input map[string]any) map[string]any {
	out := make(map[string]any, len(input))
	for key, value := range input {
		out[key] = value
	}
	return out
}

// Once the inventory is known and the missing requirement is implementation
// content, glob/ls cannot make progress. The runtime says so and keeps them
// offered: removing them would rewrite the request's tool block, and a provider
// cache matches a prefix, so the verdict would cost every cached token behind
// the block on every request that follows.
func TestSourceAcquisitionMarksInventoryToolsRedundant(t *testing.T) {
	shape := broadShape(RepositoryFacts{Go: true})
	projector := NewProjector(shape, NewEvidenceState(), shape.RepositoryFacts)
	result := projector.Project(agent.ProjectionRequest{
		Messages: []agent.Message{agent.UserMessage{Text: shape.Objective}},
		Turns: []agent.Turn{{Results: []agent.ToolOutcome{
			readEvidenceForTest("read-1", "README.md", "# Project"),
			{
				CallID: "ls-1", ToolName: "ls", Args: map[string]any{"path": "backend/cmd"},
				Result: agent.Result{Text: "backend/cmd\napi-gateway/\norder-service/\n",
					Details: map[string]any{"path": "backend/cmd", "entries": 2}},
			},
		}}},
		Tools: []agent.Tool{
			testTool{name: "read", tier: agent.TierRead},
			testTool{name: "glob", tier: agent.TierRead},
			testTool{name: "ls", tier: agent.TierRead},
			testTool{name: "structure", tier: agent.TierRead},
			testTool{name: "retrieve", tier: agent.TierRead},
			testTool{name: "investigate", tier: agent.TierRead},
		},
	})
	names := map[string]bool{}
	for _, tool := range result.Tools {
		names[tool.Name()] = true
	}
	for _, want := range []string{"read", "glob", "ls", "structure", "retrieve", "investigate"} {
		if !names[want] {
			t.Fatalf("offered tools = %+v, want %s still offered", names, want)
		}
	}
	for _, exclusion := range result.Report.Excluded {
		switch exclusion.Tool {
		case "glob", "ls", "structure", "retrieve", "investigate":
			t.Fatalf("withheld %q: an effectiveness verdict must not change the tool block", exclusion.Tool)
		}
	}
	redundantReasons := map[string]string{}
	for _, redundant := range result.Report.Redundant {
		redundantReasons[redundant.Tool] = redundant.Reason
	}
	for _, want := range []string{"glob", "ls", "structure", "retrieve", "investigate"} {
		if !strings.Contains(redundantReasons[want], "source content") {
			t.Fatalf("%s redundancy reason = %q, want the source-content requirement", want, redundantReasons[want])
		}
	}
	briefing := strings.Join(result.Runtime, "\n")
	if !strings.Contains(briefing, "cannot close the gap") {
		t.Fatalf("runtime briefing does not state the redundancy:\n%s", briefing)
	}
}

// Once a structure result establishes that no adapter can parse the
// repository's source, further structure/symbol/graph queries cannot close the
// evidence gap. The runtime reports the redundancy without withdrawing tools
// and breaking the cached prefix.
func TestUnsupportedStructuralSnapshotMarksStructuralToolsRedundant(t *testing.T) {
	shape := broadShape(RepositoryFacts{Rust: true})
	state := claimState(t, shape, structureTestOutcome("structure-1", "overview", map[string]any{
		"status": "ok", "view": "overview", "completeness": "UNSUPPORTED",
		"graph_state": "CURRENT", "complete": false, "structural_complete": false,
		"scope_complete": true, "inventory_complete": true,
		"unsupported_languages": []map[string]any{{"language": "rust", "files": 3}},
	}))
	if summary := state.ClaimSummary(); summary.StructuralCompleteness != "UNSUPPORTED" || summary.UnsupportedSources != 3 {
		t.Fatalf("structural summary = %+v, want UNSUPPORTED with 3 unsupported sources", summary)
	}
	result := NewProjector(shape, state, shape.RepositoryFacts).Project(agent.ProjectionRequest{
		Messages: []agent.Message{agent.UserMessage{Text: shape.Objective}},
		Turns:    []agent.Turn{{Results: []agent.ToolOutcome{}}},
		Tools: []agent.Tool{
			testTool{name: "read", tier: agent.TierRead},
			testTool{name: "structure", tier: agent.TierRead},
			testTool{name: "symbols", tier: agent.TierRead},
		},
	})
	names := map[string]bool{}
	for _, tool := range result.Tools {
		names[tool.Name()] = true
	}
	for _, want := range []string{"read", "structure", "symbols"} {
		if !names[want] {
			t.Fatalf("offered tools = %v, want %s still offered", names, want)
		}
	}
	reasons := map[string]string{}
	for _, redundant := range result.Report.Redundant {
		reasons[redundant.Tool] = redundant.Reason
	}
	for _, tool := range []string{"structure", "symbols"} {
		if !strings.Contains(reasons[tool], "parser") {
			t.Fatalf("%s redundancy reason = %q, want the missing-parser explanation", tool, reasons[tool])
		}
	}
}

// A failed or empty search is not a source-path observation. It may be
// inventory context, but the state block must not present it as a coordinate
// the run observed.
func TestEmptyGlobIsNotSourcePathEvidence(t *testing.T) {
	shape := broadShape(RepositoryFacts{Go: true})
	state := claimState(t, shape, agent.ToolOutcome{
		CallID: "glob-empty", ToolName: "glob", Args: map[string]any{"pattern": "src/**/*.tsx"},
		Result: agent.Result{
			Text: "No files matched. 4 paths were excluded by .gitignore; pass \"gitignore\": false to include ignored paths.",
			Details: map[string]any{
				"pattern": "src/**/*.tsx", "matches": 0, "ignored": 4,
				"excluded": 0, "gitignore": true,
			},
		},
	})
	summary := state.ClaimSummary()
	if summary.HasSourcePath || summary.HasImplementation {
		t.Fatalf("empty glob summary = %+v, want neither source path nor implementation", summary)
	}
	if summary.HasInventory {
		t.Fatalf("empty glob summary = %+v, want no inventory claim from a failed search", summary)
	}
}

// A source-scoped grep that matched nothing is not source content. Its notice
// text cannot satisfy an implementation observation.
func TestEmptySourceGrepIsNotImplementation(t *testing.T) {
	shape := broadShape(RepositoryFacts{Go: true})
	state := claimState(t, shape, agent.ToolOutcome{
		CallID: "grep-empty", ToolName: "grep",
		Args: map[string]any{"pattern": "checkout", "path": "backend/internal/product"},
		Result: agent.Result{
			Text: "No matches found.",
			Details: map[string]any{
				"pattern": "checkout", "path": "backend/internal/product",
				"matches": 0, "files": 0,
			},
		},
	})
	summary := state.ClaimSummary()
	if summary.HasImplementation || summary.HasSourcePath {
		t.Fatalf("empty grep summary = %+v, want neither implementation nor source path", summary)
	}
	if state.Satisfied("repository_survey", ExecutionState{}) {
		t.Fatal("an empty source grep satisfied the repository survey")
	}
}

// The claim block must remain within the state-block budget while carrying
// the actionable frontier.
func TestClaimBlockStaysWithinStateBudget(t *testing.T) {
	shape := broadShape(RepositoryFacts{Go: true})
	state := claimState(t, shape,
		agent.ToolOutcome{
			CallID: "ls-1", ToolName: "ls", Args: map[string]any{"path": "backend/cmd"},
			Result: agent.Result{Text: "backend/cmd\napi-gateway/\ncart-service/\norder-service/\n",
				Details: map[string]any{"path": "backend/cmd", "entries": 3}},
		},
		readEvidenceForTest("read-1", "README.md", "# Project"),
		readEvidenceForTest("read-2", "package.json", `{"dependencies":{"react":"18"}}`),
	)
	rendered := RenderState(shape, state, SummarizeExecution(nil),
		Sufficiency{State: Insufficient, Stage: StageExplore}, CandidateSet{}, 0, 0)
	if len(rendered) > DefaultStateBlockBytes {
		t.Fatalf("state block = %d bytes, budget %d", len(rendered), DefaultStateBlockBytes)
	}
	if !strings.Contains(rendered, "Evidence frontier:") {
		t.Fatalf("state block lost the actionable frontier:\n%s", rendered)
	}
}

// The state block must not describe a source path or inventory as observed
// implementation content.
func TestClaimEvidenceBlockNeverUpgradesEvidenceClass(t *testing.T) {
	shape := broadShape(RepositoryFacts{Go: true})
	state := claimState(t, shape,
		agent.ToolOutcome{
			CallID: "glob-1", ToolName: "glob", Args: map[string]any{"pattern": "**/*.go"},
			Result: agent.Result{Text: "backend/internal/product/service.go\n",
				Details: map[string]any{"pattern": "**/*.go", "ignored": 0, "excluded": 0}},
		},
		agent.ToolOutcome{
			CallID: "tests-1", ToolName: "structure", Args: map[string]any{"view": "tests"},
			Result: agent.Result{Text: "tests: 0 (test_files: 0)",
				Details: map[string]any{
					"view": "tests", "graph_state": "CURRENT", "complete": true,
					"scope_complete": true, "inventory_complete": true,
					"structural_complete": true, "completeness": "COMPLETE",
					"test_files": 0, "total": 0,
				}},
		},
	)
	rendered := RenderState(shape, state, SummarizeExecution(nil),
		Sufficiency{State: Insufficient, Stage: StageExplore}, CandidateSet{}, 0, 0)
	if !strings.Contains(rendered, "implementation=NOT_OBSERVED") {
		t.Fatalf("glob path was promoted to implementation:\n%s", rendered)
	}
	if !strings.Contains(rendered, "source_paths=OBSERVED") {
		t.Fatalf("glob path was not classified as a source path:\n%s", rendered)
	}
	if !strings.Contains(rendered, "inventory=OBSERVED") {
		t.Fatalf("structural inventory was not recorded:\n%s", rendered)
	}
	if strings.Contains(rendered, "implementation=OBSERVED") {
		t.Fatalf("path/inventory evidence was promoted to implementation:\n%s", rendered)
	}
}

// The state block is deterministic: the same observations produce the same
// bytes, independent of map iteration order.
func TestClaimStateIsDeterministic(t *testing.T) {
	shape := broadShape(RepositoryFacts{Go: true})
	outcomes := []agent.ToolOutcome{
		{
			CallID: "ls-1", ToolName: "ls", Args: map[string]any{"path": "backend/cmd"},
			Result: agent.Result{Text: "backend/cmd\norder-service/\napi-gateway/\n",
				Details: map[string]any{"path": "backend/cmd", "entries": 2}},
		},
		readEvidenceForTest("read-1", "backend/internal/product/service.go", "package product"),
	}
	first := claimState(t, shape, outcomes...)
	second := claimState(t, shape, outcomes...)
	one := RenderState(shape, first, SummarizeExecution(nil),
		Sufficiency{State: Insufficient, Stage: StageExplore}, CandidateSet{}, 0, 0)
	two := RenderState(shape, second, SummarizeExecution(nil),
		Sufficiency{State: Insufficient, Stage: StageExplore}, CandidateSet{}, 0, 0)
	if one != two {
		t.Fatalf("state block is not deterministic:\n%s\n---\n%s", one, two)
	}
}

// The task shape must stay read-only for an informational repository request.
func TestInformationalShapeStaysReadOnly(t *testing.T) {
	shape := BuildShape(contract.IntentContract{
		Objective: "check this project and analyze what this project is about?",
		Kind:      contract.ObjectiveInformational,
	}, ShapeParams{Authority: "ask", Intent: "read"})
	if shape.Mutation.Allowed || !shape.Authority.ReadOnly {
		t.Fatalf("informational shape allowed mutation: %+v", shape.Authority)
	}
	if shape.Authority.ExecutionAllowed {
		t.Fatal("ASK shape allowed execution")
	}
}

// Tests are high-information evidence once discovered. A file count or a test
// name names a coordinate; the frontier must send the model into a test rather
// than another inventory.
func TestClaimFrontierTestBehaviorOutranksFilenames(t *testing.T) {
	shape := broadShape(RepositoryFacts{Go: true})
	tests := structureTestOutcome("tests-1", "tests", map[string]any{
		"view": "tests", "graph_state": "CURRENT", "complete": true,
		"partial": false, "truncated": false, "scope_complete": true,
		"inventory_complete": true, "structural_complete": true,
		"completeness": "COMPLETE", "test_files": 2, "total": 2,
		"coordinates": []map[string]any{
			{"path": "backend/internal/order/handler/http_test.go", "line": 25, "symbol": "handler.TestCreateOrderValidation", "kind": "test"},
			{"path": "backend/internal/order/handler/zz_probe_test.go", "line": 42, "symbol": "handler.TestProbe_CrossUserReplay", "kind": "test"},
		},
	})
	state := claimState(t, shape, tests)
	summary := state.ClaimSummary()
	if summary.TestSourceObserved {
		t.Fatal("a test declaration was treated as test source")
	}
	if len(summary.TestPaths) != 2 || len(summary.TestNames) != 2 {
		t.Fatalf("test coordinates = paths %v names %v", summary.TestPaths, summary.TestNames)
	}
	frontier := frontierText(summary)
	for _, want := range []string{
		"test behavior -> 2 tests in 2 files",
		"TestCreateOrderValidation",
		"read backend/internal/order/handler/http_test.go",
	} {
		if !strings.Contains(frontier, want) {
			t.Fatalf("frontier = %q, want %q", frontier, want)
		}
	}

	state.ObserveOutcome(readEvidenceForTest("read-doc", "backend/tests/README.md", "# Test fixtures"))
	if state.ClaimSummary().TestSourceObserved {
		t.Fatal("test-directory documentation was treated as test source")
	}

	state.ObserveOutcome(readEvidenceForTest("read-1",
		"backend/internal/order/handler/http_test.go", "package handler\nfunc TestCreateOrderValidation(t *testing.T) {}\n"))
	summary = state.ClaimSummary()
	if !summary.TestSourceObserved {
		t.Fatal("reading a test file did not establish test source")
	}
	if strings.Contains(frontierText(summary), "test behavior ->") {
		t.Fatalf("frontier kept a resolved test gap: %q", frontierText(summary))
	}
}

// A broad survey that asks about tests owes one test read once the semantic
// inventory names tests. The request, not a metadata count, creates the debt.
func TestTestBehaviorRequirementKeepsBroadSurveyOpen(t *testing.T) {
	shape := broadShape(RepositoryFacts{Go: true})
	shape.Objective = "analyze this project and describe its test suite"
	state := NewEvidenceState()
	observeReads(state, shape,
		readEvidenceForTest("read-1", "README.md", "# Project\n\nA service."),
		readEvidenceForTest("read-2", "backend/cmd/product/main.go", "package main\nfunc main() {}\n"),
		readEvidenceForTest("read-3", "backend/internal/product/service.go", "package product\nfunc Serve() {}\n"),
	)
	state.ObserveOutcome(testSuiteOutcome("tests-1"))

	suff := EvaluateSufficiency(shape, state, ExecutionState{}, false)
	if suff.State != Insufficient || !containsString(suff.Missing, "test_behavior") {
		t.Fatalf("completed inventory without test source = %s/%s missing %v, want INSUFFICIENT with test_behavior",
			suff.State, suff.Stage, suff.Missing)
	}
	if !strings.Contains(strings.Join(suff.Next, " "), "test") {
		t.Fatalf("next = %v, want a test read", suff.Next)
	}

	state.ObserveOutcome(readEvidenceForTest("read-4",
		"backend/internal/product/service_test.go", "package product\nfunc TestServe(t *testing.T) {}\n"))
	suff = EvaluateSufficiency(shape, state, ExecutionState{}, false)
	if suff.State != Sufficient || suff.Stage != StageAnswer {
		t.Fatalf("after test source = %s/%s missing %v, want SUFFICIENT/answer", suff.State, suff.Stage, suff.Missing)
	}
}

// An overview test-file count is enough to advertise the semantic inventory,
// but not enough to require a test read: it names no test and may come from a
// snapshot whose test files did not parse. The absence line must yield to the
// test-behavior line instead of asking for absence proof when tests exist.
func TestClaimFrontierOverviewTestCountRequestsSemanticInventory(t *testing.T) {
	shape := broadShape(RepositoryFacts{Go: true})
	state := claimState(t, shape, structureTestOutcome("overview-1", "overview", map[string]any{
		"view": "overview", "graph_state": "CURRENT", "complete": true,
		"partial": false, "truncated": false, "scope_complete": true,
		"inventory_complete": true, "structural_complete": true,
		"completeness": "COMPLETE", "test_files": 5, "total": 0,
	}))
	summary := state.ClaimSummary()
	frontier := frontierText(summary)
	if !strings.Contains(frontier, "tests -> 5 test files discovered") ||
		!strings.Contains(frontier, "query structure view=tests") {
		t.Fatalf("frontier = %q, want the semantic test-inventory acquisition", frontier)
	}
	if strings.Contains(frontier, "test absence ->") {
		t.Fatalf("frontier = %q, a known test-file count must not read as absence", frontier)
	}
	if summary.TestInventory == "COMPLETE" {
		t.Fatalf("an overview count was promoted to a complete test inventory: %+v", summary)
	}
	if _, ok := testBehaviorRequirement(shape, state); ok {
		t.Fatal("an overview count alone required a test read without naming a test")
	}
}

// A general project account does not owe a test story. The overview count is
// advertised in the frontier, but it neither blocks the answer nor makes a
// voluntary suite query incur a read debt the request never asked for.
func TestGeneralProjectAccountDoesNotOweTestSurvey(t *testing.T) {
	shape := broadShape(RepositoryFacts{Go: true})
	state := NewEvidenceState()
	observeReads(state, shape,
		readEvidenceForTest("read-1", "README.md", "# Project"),
		readEvidenceForTest("read-2", "backend/cmd/product/main.go", "package main\nfunc main() {}\n"),
		readEvidenceForTest("read-3", "backend/internal/product/service.go", "package product\nfunc Serve() {}\n"),
	)
	state.ObserveOutcome(structureTestOutcome("overview-1", "overview", map[string]any{
		"view": "overview", "graph_state": "CURRENT", "complete": true,
		"partial": false, "truncated": false, "scope_complete": true,
		"inventory_complete": true, "structural_complete": true,
		"completeness": "COMPLETE", "test_files": 2, "total": 0,
	}))

	suff := EvaluateSufficiency(shape, state, ExecutionState{}, false)
	if containsString(suff.Missing, "test_inventory_observed") ||
		containsString(suff.Missing, "test_behavior") {
		t.Fatalf("a general project account owed test evidence: %v", suff.Missing)
	}
	if suff.State != Sufficient || suff.Stage != StageAnswer {
		t.Fatalf("after the project survey = %s/%s missing %v, want SUFFICIENT/answer",
			suff.State, suff.Stage, suff.Missing)
	}

	state.ObserveOutcome(testSuiteOutcome("tests-1"))
	suff = EvaluateSufficiency(shape, state, ExecutionState{}, false)
	if containsString(suff.Missing, "test_inventory_observed") ||
		containsString(suff.Missing, "test_behavior") {
		t.Fatalf("a voluntary suite query created test debt: %v", suff.Missing)
	}
}

// testSuiteOutcome is a complete semantic test inventory naming one test.
func testSuiteOutcome(id string) agent.ToolOutcome {
	return structureTestOutcome(id, "tests", map[string]any{
		"view": "tests", "graph_state": "CURRENT", "complete": true,
		"partial": false, "truncated": false, "scope_complete": true,
		"inventory_complete": true, "structural_complete": true,
		"completeness": "COMPLETE", "test_files": 2, "total": 1,
		"coordinates": []map[string]any{
			{"path": "backend/internal/product/service_test.go", "line": 10, "symbol": "product.TestServe", "kind": "test"},
		},
	})
}
