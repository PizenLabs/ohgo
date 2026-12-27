package tools

import (
	"fmt"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
)

func analysisFixture(t *testing.T) *StructureTool {
	t.Helper()
	root := structureFixture(t, map[string]string{
		"api/api.go":      "package api\n\nimport \"example.com/app/service\"\n\nfunc Handle() { service.Serve() }\n",
		"api/api_test.go": "package api\n\nimport \"testing\"\n\nfunc TestHandle(t *testing.T) { Handle() }\n",
		"service/svc.go":  "package service\n\nimport \"example.com/app/store\"\n\nfunc Serve() { store.Get() }\n",
		"store/store.go":  "package store\n\nfunc Get() {}\n",
	})
	return NewStructureTool(NewStructuralSource(root))
}

// TestStructureAnalysisIsIntentAware pins that the capability routes an
// architecture question to the graph-backed plan and reports its evidence.
func TestStructureAnalysisIsIntentAware(t *testing.T) {
	tool := analysisFixture(t)
	result := tool.Execute(testContext(), map[string]any{
		"view": "analysis", "intent": "architecture",
	})
	if result.IsError {
		t.Fatalf("analysis failed: %s", result.Text)
	}
	if !strings.Contains(result.Text, "architecture: layered") {
		t.Fatalf("architecture inference missing:\n%s", result.Text)
	}
	if !strings.Contains(result.Text, "dependency-graph") {
		t.Fatalf("plan did not select the dependency graph:\n%s", result.Text)
	}
	details := structureDetails(t, result)
	if details["view"] != "analysis" {
		t.Fatalf("view = %v", details["view"])
	}
	coverage, ok := details["coverage"].(map[string]any)
	if !ok || coverage["dependencies_seen"] != true {
		t.Fatalf("coverage = %v", details["coverage"])
	}
	plan, ok := details["plan"].(map[string]any)
	if !ok {
		t.Fatalf("plan = %T", details["plan"])
	}
	steps, ok := plan["selected"].([]map[string]any)
	if !ok || len(steps) == 0 {
		t.Fatalf("plan steps = %v", plan["selected"])
	}
	// Provenance must remain the shared vocabulary so existing evidence
	// grounding still reads these results.
	if _, ok := details["structural_complete"]; !ok {
		t.Error("analysis result is missing structural provenance")
	}
	if _, ok := details["test_files"]; !ok {
		t.Error("analysis result is missing the inventory test count")
	}
}

// A targeted analysis must allow the symbol-neighborhood strategy. The default
// package level used to exclude it, so impact and flow returned no focus.
func TestStructureAnalysisRunsFocusAtDefaultLevel(t *testing.T) {
	tool := analysisFixture(t)
	result := tool.Execute(testContext(), map[string]any{
		"view": "analysis", "intent": "impact", "symbol": "Serve",
	})
	if result.IsError {
		t.Fatalf("analysis failed: %s", result.Text)
	}
	if !strings.Contains(result.Text, "focus: Serve") {
		t.Fatalf("analysis omitted the focus report:\n%s", result.Text)
	}
	details := structureDetails(t, result)
	if _, ok := details["focus_report"]; !ok {
		t.Fatalf("details omitted focus_report: %v", details)
	}
}

// TestStructureAnalysisProjectStaysMetadataFirst pins the cheap default: an
// orientation request does not parse the repository.
func TestStructureAnalysisProjectStaysMetadataFirst(t *testing.T) {
	tool := analysisFixture(t)
	result := tool.Execute(testContext(), map[string]any{"view": "analysis"})
	if result.IsError {
		t.Fatalf("analysis failed: %s", result.Text)
	}
	if !strings.Contains(result.Text, "dependencies: not analyzed") {
		t.Fatalf("project analysis built dependencies:\n%s", result.Text)
	}
	if !strings.Contains(result.Text, "architecture: not analyzed") {
		t.Fatalf("project analysis claimed an architecture:\n%s", result.Text)
	}
	details := structureDetails(t, result)
	coverage, ok := details["coverage"].(map[string]any)
	if !ok || coverage["dependencies_seen"] != false {
		t.Fatalf("coverage = %v", details["coverage"])
	}
	if details["complete"] != false {
		t.Errorf("metadata analysis claimed completeness: %v", details["complete"])
	}
}

// TestStructureExpandListsDirectChildren pins progressive disclosure: the
// analysis returns node ids, and expansion returns only that node's children.
func TestStructureExpandListsDirectChildren(t *testing.T) {
	tool := analysisFixture(t)
	analysis := tool.Execute(testContext(), map[string]any{
		"view": "analysis", "intent": "architecture",
	})
	if analysis.IsError {
		t.Fatalf("analysis failed: %s", analysis.Text)
	}
	details := structureDetails(t, analysis)
	nodes, ok := details["nodes"].([]map[string]any)
	if !ok || len(nodes) == 0 {
		t.Fatalf("nodes = %v", details["nodes"])
	}
	nodeID, _ := nodes[0]["id"].(string)
	if nodeID == "" {
		t.Fatalf("node has no id: %v", nodes[0])
	}

	expanded := tool.Execute(testContext(), map[string]any{"view": "expand", "node": nodeID})
	if expanded.IsError {
		t.Fatalf("expand failed: %s", expanded.Text)
	}
	if !strings.Contains(expanded.Text, "node: "+nodeID) {
		t.Fatalf("expand did not name the node:\n%s", expanded.Text)
	}
	childDetails := structureDetails(t, expanded)
	children, ok := childDetails["children"].([]map[string]any)
	if !ok || len(children) == 0 {
		t.Fatalf("children = %v", childDetails["children"])
	}
	for _, child := range children {
		if child["parent"] != nodeID {
			t.Fatalf("expand returned a non-child %v for parent %s", child["id"], nodeID)
		}
	}
}

// TestStructureExpandByPath pins the path selector, which is the form a model
// uses when it has not called analysis first.
func TestStructureExpandByPath(t *testing.T) {
	tool := analysisFixture(t)
	result := tool.Execute(testContext(), map[string]any{"view": "expand", "path": "api"})
	if result.IsError {
		t.Fatalf("expand failed: %s", result.Text)
	}
	details := structureDetails(t, result)
	node, ok := details["node"].(map[string]any)
	if !ok || node["path"] != "api" {
		t.Fatalf("node = %v", details["node"])
	}
}

// TestStructureAnalysisRejectsMismatchedSelectors pins request-shape errors
// instead of silently ignoring an argument the caller believed was applied.
func TestStructureAnalysisRejectsMismatchedSelectors(t *testing.T) {
	tool := analysisFixture(t)
	cases := []struct {
		args  map[string]any
		class string
	}{
		{map[string]any{"view": "analysis", "intent": "impact"}, agent.ToolFailureInvalidArgument},
		{map[string]any{"view": "analysis", "path": "api"}, agent.ToolFailureInvalidSelector},
		{map[string]any{"view": "analysis", "package": "api"}, agent.ToolFailureInvalidSelector},
		{map[string]any{"view": "overview", "intent": "architecture"}, agent.ToolFailureInvalidArgument},
		{map[string]any{"view": "expand"}, agent.ToolFailureInvalidArgument},
		{map[string]any{"view": "analysis", "intent": "nonsense"}, agent.ToolFailureInvalidSelector},
		{map[string]any{"view": "analysis", "node": "dir:api"}, agent.ToolFailureInvalidArgument},
		{map[string]any{"view": "analysis", "skip": 5}, agent.ToolFailureInvalidArgument},
		{map[string]any{"view": "expand", "node": "dir:api", "intent": "project"}, agent.ToolFailureInvalidArgument},
		{map[string]any{"view": "analysis", "level": "planet"}, agent.ToolFailureInvalidSelector},
	}
	for _, testCase := range cases {
		result := tool.Execute(testContext(), testCase.args)
		if !result.IsError {
			t.Errorf("%v was accepted: %s", testCase.args, result.Text)
			continue
		}
		if string(result.FailureClass) != testCase.class {
			t.Errorf("%v class = %q, want %q", testCase.args, result.FailureClass, testCase.class)
		}
		if !result.Rejected() {
			t.Errorf("%v was not marked request-level", testCase.args)
		}
	}
}

// TestStructureAnalysisRejectsOverviewActivationForGraphIntent pins the
// activation floor: an architecture question cannot be answered from metadata,
// so the request is refused instead of being silently upgraded.
func TestStructureAnalysisRejectsOverviewActivationForGraphIntent(t *testing.T) {
	tool := analysisFixture(t)
	result := tool.Execute(testContext(), map[string]any{
		"view": "analysis", "intent": "architecture", "activation": "overview",
	})
	if !result.IsError || result.FailureClass != agent.ToolFailureInvalidArgument {
		t.Fatalf("result = %+v", result)
	}
}

// The analysis header and details must not claim completeness when the focus
// report itself carries a disclosed static gap. A consumer reads `complete` to
// decide whether an absence or count is authoritative.
func TestStructureAnalysisDoesNotClaimCompletenessForPartialFocus(t *testing.T) {
	tool := NewStructureTool(NewStructuralSource(structureFixture(t, map[string]string{
		"api/api.go": "package api\n\nfunc Handle() { Missing() }\n",
	})))
	result := tool.Execute(testContext(), map[string]any{
		"view": "analysis", "intent": "impact", "symbol": "Handle",
	})
	if result.IsError {
		t.Fatalf("analysis failed: %s", result.Text)
	}
	details := structureDetails(t, result)
	focus, ok := details["focus_report"].(map[string]any)
	if !ok {
		t.Fatalf("focus_report = %T", details["focus_report"])
	}
	evidence, ok := focus["evidence"].(map[string]any)
	if !ok || evidence["state"] != "PARTIALLY_OBSERVED" {
		t.Fatalf("focus evidence = %v, want PARTIALLY_OBSERVED", focus["evidence"])
	}
	if details["complete"] != false {
		t.Fatalf("partial focus analysis claimed completeness: %v", details["complete"])
	}
}

// An ambiguous focus must name distinct coordinates. Two identical qualified
// names left a consumer unable to choose the declaration it meant.
func TestStructureAnalysisNamesAmbiguousCandidateCoordinates(t *testing.T) {
	tool := NewStructureTool(NewStructuralSource(structureFixture(t, map[string]string{
		"alpha/alpha.go": "package alpha\n\nfunc Dup() {}\n",
		"beta/beta.go":   "package beta\n\nfunc Dup() {}\n",
	})))
	result := tool.Execute(testContext(), map[string]any{
		"view": "analysis", "intent": "impact", "symbol": "Dup",
	})
	if result.IsError {
		t.Fatalf("analysis failed: %s", result.Text)
	}
	for _, path := range []string{"alpha/alpha.go", "beta/beta.go"} {
		if !strings.Contains(result.Text, path) {
			t.Fatalf("ambiguous candidates omitted %s:\n%s", path, result.Text)
		}
	}
	details := structureDetails(t, result)
	focus, ok := details["focus_report"].(map[string]any)
	if !ok {
		t.Fatalf("focus_report = %T", details["focus_report"])
	}
	if candidates, ok := focus["candidates"].([]string); !ok || len(candidates) != 2 {
		t.Fatalf("candidates = %v, want two coordinates", focus["candidates"])
	}
}

// A targeted analysis must render the coordinates the focus strategy already
// resolved: the declaration target, the bounded call edges, and the importer
// directories. Counts alone made the model call a second tool or read files
// just to learn which coordinate the analysis meant.
func TestStructureAnalysisRendersActionableFocusNeighborhood(t *testing.T) {
	tool := analysisFixture(t)
	result := tool.Execute(testContext(), map[string]any{
		"view": "analysis", "intent": "flow", "symbol": "Serve",
	})
	if result.IsError {
		t.Fatalf("analysis failed: %s", result.Text)
	}
	for _, want := range []string{
		"target: service.Serve at service/svc.go:5",
		"caller: api.Handle at api/api.go:5",
		"callee: store.Get at service/svc.go:5",
		"importers: api",
	} {
		if !strings.Contains(result.Text, want) {
			t.Fatalf("analysis output omitted %q:\n%s", want, result.Text)
		}
	}
	details := structureDetails(t, result)
	focus, ok := details["focus_report"].(map[string]any)
	if !ok {
		t.Fatalf("focus_report = %T", details["focus_report"])
	}
	targets, ok := focus["target_locations"].([]map[string]any)
	if !ok || len(targets) != 1 || targets[0]["path"] != "service/svc.go" {
		t.Fatalf("target_locations = %v, want the Serve declaration coordinate", focus["target_locations"])
	}
	coords, ok := details["coordinates"].([]map[string]any)
	if !ok {
		t.Fatalf("coordinates = %T", details["coordinates"])
	}
	wantCoords := map[string]bool{
		"impact_target|service/svc.go": true,
		"caller|api/api.go":            true,
		"call|service/svc.go":          true,
		"importer|api":                 true,
	}
	for _, coord := range coords {
		key := coord["kind"].(string) + "|" + coord["path"].(string)
		delete(wantCoords, key)
	}
	if len(wantCoords) != 0 {
		t.Fatalf("coordinates missed %v: %v", wantCoords, coords)
	}
}

// A symbol with more callees than the bounded call projection must still show
// its callers. Filling the call bound from the callee list first hid every
// inbound caller, which is the opposite of what a caller question needs.
func TestStructureAnalysisKeepsCallersWhenCalleesExceedBound(t *testing.T) {
	files := map[string]string{
		"api/api.go": `package api

import "example.com/app/service"

func Handle() { service.Serve() }
`,
		"service/svc.go":     "package service\n\nfunc Serve() { ",
		"service/callees.go": "package service\n",
	}
	for i := 0; i < 15; i++ {
		name := fmt.Sprintf("F%02d", i)
		files["service/callees.go"] += "\nfunc " + name + "() {}\n"
		files["service/svc.go"] += name + "(); "
	}
	files["service/svc.go"] += "}\n"
	tool := NewStructureTool(NewStructuralSource(structureFixture(t, files)))
	result := tool.Execute(testContext(), map[string]any{
		"view": "analysis", "intent": "flow", "symbol": "Serve",
	})
	if result.IsError {
		t.Fatalf("analysis failed: %s", result.Text)
	}
	if !strings.Contains(result.Text, "caller: api.Handle at api/api.go:5") {
		t.Fatalf("focus call bound hid the caller:\n%s", result.Text)
	}
	details := structureDetails(t, result)
	focus, ok := details["focus_report"].(map[string]any)
	if !ok {
		t.Fatalf("focus_report = %T", details["focus_report"])
	}
	calls, ok := focus["calls"].([]map[string]any)
	if !ok || len(calls) != 12 {
		t.Fatalf("calls = %v, want the bounded 12", focus["calls"])
	}
	callers := 0
	for _, call := range calls {
		if call["direction"] == "caller" {
			callers++
		}
	}
	if callers == 0 {
		t.Fatalf("bounded calls kept no caller direction: %v", calls)
	}
	if focus["truncated"] != true || focus["reason"] != "focus_call_limit" {
		t.Fatalf("truncation = %v/%v, want true/focus_call_limit", focus["truncated"], focus["reason"])
	}
}

// A top-level directory path has no slash or extension. Guessing the focus
// kind from the string treated "api" as a symbol, so a path-scoped locate
// analysis reported found=false even though the directory exists.
func TestStructureAnalysisTreatsTopLevelDirectoryPathAsPath(t *testing.T) {
	tool := analysisFixture(t)
	result := tool.Execute(testContext(), map[string]any{
		"view": "analysis", "intent": "locate", "path": "api",
	})
	if result.IsError {
		t.Fatalf("analysis failed: %s", result.Text)
	}
	details := structureDetails(t, result)
	focus, ok := details["focus_report"].(map[string]any)
	if !ok {
		t.Fatalf("focus_report = %T", details["focus_report"])
	}
	if focus["selector_kind"] != "path" || focus["found"] != true {
		t.Fatalf("focus = %+v, want a found path selector", focus)
	}
	if !strings.Contains(result.Text, "  target: ") {
		t.Fatalf("path analysis rendered no target coordinates:\n%s", result.Text)
	}
}

// A file path can carry many declarations. The bounded target list must lead
// with exported coordinates instead of spending every line on unexported
// helpers that appear first in file order.
func TestStructureAnalysisPrioritizesExportedFocusTargets(t *testing.T) {
	tool := NewStructureTool(NewStructuralSource(structureFixture(t, map[string]string{
		"api/api.go": `package api

type helperOne struct{}
type helperTwo struct{}
type helperThree struct{}
type helperFour struct{}

func Run() {}
`,
	})))
	result := tool.Execute(testContext(), map[string]any{
		"view": "analysis", "intent": "locate", "path": "api",
	})
	if result.IsError {
		t.Fatalf("analysis failed: %s", result.Text)
	}
	if !strings.Contains(result.Text, "target: api.Run at api/api.go:8") {
		t.Fatalf("bounded target list did not lead with the exported function:\n%s", result.Text)
	}
}
