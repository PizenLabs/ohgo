package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/intelligence/ast"
	"github.com/PizenLabs/ohgo/internal/intelligence/structural"
)

// StructureTool answers bounded project-structure inventory questions.
//
// It is read-only. It shares StructuralSource with symbols, graph, and refs, so
// every answer names the same snapshot generation. It owns no parser and no
// second graph.
type StructureTool struct {
	Base
	// Root bounds every path selector.
	Root string

	source *StructuralSource

	mu           sync.Mutex
	lastOverview string
}

// structureViews is the registered view vocabulary. The schema, dispatch, and
// correction text all read this one list, so a model can never receive guidance
// for a view the tool does not actually accept.
var structureViews = []string{
	"overview", "scope", "languages", "files", "packages", "entrypoints",
	"configs", "tests", "relations", "impact", "analysis", "expand",
}

// structureArgs is the registered argument vocabulary, in schema order.
var structureArgs = []string{
	"view", "path", "package", "symbol", "limit", "skip", "depth", "activation",
	"intent", "level", "node",
}

func structureViewEnum() []any {
	out := make([]any, len(structureViews))
	for i, view := range structureViews {
		out[i] = view
	}
	return out
}

// NewStructureTool returns the inventory tool over source.
func NewStructureTool(source *StructuralSource) *StructureTool {
	root := ""
	if source != nil {
		root = source.Root()
	}
	tool := &StructureTool{Root: root, source: source}
	tool.Base = NewBase("structure",
		"Inventory the shared repository snapshot: languages, files, packages, "+
			"tests, configs, entrypoints, explicit relations, and bounded static "+
			"impact. Choose the view from the question: overview for metadata "+
			"orientation; analysis with intent project, architecture, or drift for "+
			"repository layout, boundaries, architecture, and documentation drift; "+
			"analysis, relations, or impact with a symbol or path for declaration "+
			"coordinates and bounded call or reference edges; files, packages, "+
			"tests, entrypoints, or configs for one scoped inventory. overview "+
			"(the default) takes no selector; files and packages "+
			"take path or package, tests take symbol, path, or package, and "+
			"relations/impact/analysis take path or symbol. overview is "+
			"metadata-first; targeted and impact views parse supported files on "+
			"demand, and a targeted files view with path parses only that path "+
			"(source outside it stays PENDING). Every result names its snapshot, "+
			"generation, activation, and four completeness axes: scope, "+
			"inventory, structural, and result. A zero count is not proof of "+
			"absence unless those axes are COMPLETE and the result is not "+
			"truncated. Test associations are static, not coverage; an entrypoint "+
			"is verified only when an adapter proved it runs. Coordinates are not "+
			"source: read the component before claiming implementation status. "+
			"view=analysis with an intent returns a plan, a multi-resolution "+
			"summary, evidence states, coverage, and issues; view=expand returns "+
			"one node's direct children. Intent drift reports documented paths "+
			"the inventory cannot verify and never treats a README claim as proof. "+
			"Semantic evidence is outside this tool.",
		map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"view": map[string]any{
					"type": "string",
					"enum": structureViewEnum(),
					"description": "Inventory view. Defaults to overview. Per-view arguments: " +
						"overview/scope/entrypoints/configs take none; " +
						"languages takes limit; files/packages take path, package, limit, skip; " +
						"tests takes symbol, path, package, limit, skip; " +
						"relations/impact take symbol or path, depth, limit; " +
						"analysis takes intent, level, path or symbol, limit, activation; " +
						"expand takes node or path, limit.",
				},
				"path": map[string]any{
					"type": "string",
					"description": "File or directory inside the working directory. Valid only with views files, packages, " +
						"tests, relations, impact, analysis, and expand; overview (default), scope, languages, " +
						"entrypoints, and configs reject it. Empty scopes the whole project.",
				},
				"package": map[string]any{
					"type":        "string",
					"minLength":   1,
					"description": "Exact package name for files, packages, or tests views: a Go package clause, or the directory-shaped name the packages view reports for other languages.",
				},
				"symbol": map[string]any{
					"type":        "string",
					"minLength":   1,
					"description": "Exact symbol or qualified name for tests, relations, impact, or analysis views.",
				},
				"limit": map[string]any{
					"type":        "integer",
					"description": "Maximum rows returned.",
					"minimum":     1.0,
					"maximum":     float64(ast.StructureMaxLimit),
				},
				"skip": map[string]any{
					"type":        "integer",
					"description": "Rows to skip, for pagination.",
					"minimum":     0.0,
				},
				"depth": map[string]any{
					"type":        "integer",
					"description": "Caller traversal depth for impact/relations (default 1).",
					"minimum":     1.0,
					"maximum":     float64(ast.RefMaxDepth),
				},
				"activation": map[string]any{
					"type":        "string",
					"enum":        []any{"overview", "targeted", "impact", "semantic"},
					"description": "Requested structural depth. Defaults from the view. Semantic is explicitly unsupported in this build.",
				},
				"intent": map[string]any{
					"type": "string",
					"enum": []any{
						"project", "architecture", "locate", "flow", "impact", "isolation",
						"drift",
					},
					"description": "Analysis intent for view=analysis. It selects the cheapest sufficient strategy portfolio; locate/flow/impact/isolation also need path or symbol. Defaults to project.",
				},
				"level": map[string]any{
					"type": "string",
					"enum": []any{
						"project", "workspace", "module", "package", "file", "symbol", "relationship",
					},
					"description": "Deepest structural resolution the analysis may materialise. Defaults to relationship so a target-shaped intent can run the symbol-neighborhood strategy; pass a shallower level only to bound cost explicitly.",
				},
				"node": map[string]any{
					"type":        "string",
					"minLength":   1,
					"description": "Structural node id for view=expand, as returned by view=analysis details.nodes.",
				},
			},
		},
		agent.Approval{Tier: agent.TierRead},
	)
	tool.SetActionClasses(agent.ActionObserve, agent.ActionStructure)
	return tool
}

func (t *StructureTool) index() (*ast.Index, error) {
	return structuralSourceIndex(t.source, "structure")
}

func (t *StructureTool) workspaceRoot() string {
	if t.source != nil {
		if root := t.source.EffectiveRoot(); root != "" {
			return root
		}
	}
	return t.Root
}

// Source returns the structural source the tool reads.
func (t *StructureTool) Source() *StructuralSource { return t.source }

// Execute implements agent.Tool.
//
// The wrapper stamps the producing mechanism into the structured details. The
// structure tool is always the in-process AST index; the attribution is still
// explicit so an activity log cannot mistake a native inventory for delegated
// structural intelligence.
func (t *StructureTool) Execute(ctx agent.Context, args map[string]any) agent.Result {
	result := t.execute(ctx, args)
	details, _ := result.Details.(map[string]any)
	if details == nil {
		details = map[string]any{}
	}
	details["provider"] = "native"
	if !result.IsError {
		if pathArg, err := strArg(args, "path", ""); err == nil {
			t.annotateExcludedTarget(&result, details, pathArg)
		}
	}
	result.Details = details
	return result
}

// annotateExcludedTarget names an explicitly requested path that the
// repository scope excluded. The scope view already lists every excluded root,
// but a files/impact query can return zero rows without repeating the reason;
// this keeps the targeted answer honest and tells the caller which coordinate
// to read directly instead of retrying the same selector.
func (t *StructureTool) annotateExcludedTarget(result *agent.Result, details map[string]any, pathArg string) {
	pathArg = strings.TrimSpace(pathArg)
	if pathArg == "" {
		return
	}
	pathArg = filepath.Clean(pathArg)
	if filepath.IsAbs(pathArg) {
		if relPath, err := filepath.Rel(t.workspaceRoot(), pathArg); err == nil {
			pathArg = relPath
		}
	}
	pathArg = filepath.ToSlash(pathArg)
	if pathArg == "." || pathArg == "" {
		return
	}

	if roots, ok := details["excluded_roots"].([]map[string]any); ok {
		for _, root := range roots {
			rootPath, _ := root["path"].(string)
			if rootPath == "" {
				continue
			}
			if pathArg != rootPath && !strings.HasPrefix(pathArg, rootPath+"/") {
				continue
			}
			rule, _ := root["rule"].(string)
			result.Text += excludedTargetNotice(pathArg, rootPath, rule)
			result.Useless = false
			details["target_excluded"] = map[string]any{
				"path": pathArg, "excluded_root": rootPath, "rule": rule,
			}
			return
		}
	}
	if files, ok := details["excluded_files"].([]map[string]any); ok {
		for _, file := range files {
			filePath, _ := file["path"].(string)
			if filePath != pathArg {
				continue
			}
			rule, _ := file["rule"].(string)
			result.Text += excludedTargetNotice(pathArg, filePath, rule)
			result.Useless = false
			details["target_excluded"] = map[string]any{
				"path": pathArg, "excluded_file": filePath, "rule": rule,
			}
			return
		}
	}
}

// excludedTargetNotice is the one-line correction shared by root and file
// exclusions.
func excludedTargetNotice(path, excluded, rule string) string {
	notice := fmt.Sprintf(
		"\n\ntarget_excluded: %s is excluded from the repository scope (%s)", path, excluded)
	if rule != "" {
		notice += " by " + rule
	}
	return notice + ". Read the file directly or target a path outside the rule."
}

func (t *StructureTool) execute(ctx agent.Context, args map[string]any) agent.Result {
	if err := checkCancelled(ctx.Ctx); err != nil {
		return agent.ErrorResult("%v", err)
	}
	if err := validateStructureArgs(args); err != nil {
		return requestError(agent.ToolFailureInvalidArgument, "%v; nothing executed.", err)
	}

	view := "overview"
	if raw, ok := args["view"]; ok {
		value, ok := raw.(string)
		if !ok {
			return requestError(agent.ToolFailureInvalidArgument,
				"argument %q must be a string; nothing executed. Valid views: %s.",
				"view", strings.Join(structureViews, ", "))
		}
		view = strings.TrimSpace(value)
		if !validStructureView(view) {
			return requestError(agent.ToolFailureInvalidSelector,
				"unsupported view %q; nothing executed. Valid views: %s. To inspect a path, use view %q with path %q.",
				value, strings.Join(structureViews, ", "), "files", value)
		}
	}

	pathArg, err := strArg(args, "path", "")
	if err != nil {
		return requestError(agent.ToolFailureInvalidArgument, "%v; nothing executed.", err)
	}
	pathArg = strings.TrimSpace(pathArg)
	packageArg, err := strArg(args, "package", "")
	if err != nil {
		return requestError(agent.ToolFailureInvalidArgument, "%v; nothing executed.", err)
	}
	packageArg = strings.TrimSpace(packageArg)
	symbolArg, err := strArg(args, "symbol", "")
	if err != nil {
		return requestError(agent.ToolFailureInvalidArgument, "%v; nothing executed.", err)
	}
	symbolArg = strings.TrimSpace(symbolArg)
	limit, err := intArg(args, "limit", ast.StructureDefaultLimit)
	if err != nil {
		return requestError(agent.ToolFailureInvalidArgument, "%v; nothing executed.", err)
	}
	if limit < 1 || limit > ast.StructureMaxLimit {
		return requestError(agent.ToolFailureInvalidArgument,
			"limit must be between 1 and %d, got %d; nothing executed.", ast.StructureMaxLimit, limit)
	}
	skip, err := intArg(args, "skip", 0)
	if err != nil {
		return requestError(agent.ToolFailureInvalidArgument, "%v; nothing executed.", err)
	}
	if skip < 0 {
		return requestError(agent.ToolFailureInvalidArgument,
			"skip must be >= 0, got %d; nothing executed.", skip)
	}
	intentArg, err := strArg(args, "intent", "")
	if err != nil {
		return requestError(agent.ToolFailureInvalidArgument, "%v; nothing executed.", err)
	}
	intentArg = strings.TrimSpace(intentArg)
	analysisIntent := structural.IntentProject
	if intentArg != "" {
		parsed, ok := structural.ParseIntent(intentArg)
		if !ok {
			return requestError(agent.ToolFailureInvalidSelector,
				"unsupported intent %q; nothing executed. Valid intents: project, architecture, locate, flow, impact, isolation, drift.",
				intentArg)
		}
		analysisIntent = parsed
	}
	levelArg, err := strArg(args, "level", "")
	if err != nil {
		return requestError(agent.ToolFailureInvalidArgument, "%v; nothing executed.", err)
	}
	// The level is a ceiling, not a forced resolution. A target-shaped
	// analysis needs room for the symbol-neighborhood strategy; defaulting to
	// package silently skipped it and returned no focus report.
	analysisLevel := structural.LevelRelationship
	if strings.TrimSpace(levelArg) != "" {
		parsed, ok := structural.ParseLevel(strings.TrimSpace(levelArg))
		if !ok {
			return requestError(agent.ToolFailureInvalidSelector,
				"unsupported level %q; nothing executed. Valid levels: project, workspace, module, package, file, symbol, relationship.",
				levelArg)
		}
		analysisLevel = parsed
	}
	nodeArg, err := strArg(args, "node", "")
	if err != nil {
		return requestError(agent.ToolFailureInvalidArgument, "%v; nothing executed.", err)
	}
	nodeArg = strings.TrimSpace(nodeArg)
	depth, err := intArg(args, "depth", 1)
	if err != nil {
		return requestError(agent.ToolFailureInvalidArgument, "%v; nothing executed.", err)
	}
	if depth < 1 || depth > ast.RefMaxDepth {
		return requestError(agent.ToolFailureInvalidArgument,
			"depth must be between 1 and %d, got %d; nothing executed.", ast.RefMaxDepth, depth)
	}
	switch view {
	case "analysis":
		if nodeArg != "" || argPresent(args, "skip") || argPresent(args, "depth") {
			return requestError(agent.ToolFailureInvalidArgument,
				"view analysis takes intent, level, path or symbol, limit, and activation; node, skip, and depth belong to other views. Remove them.")
		}
		if packageArg != "" {
			return requestError(agent.ToolFailureInvalidSelector,
				"view analysis does not take a package selector; nothing executed. Use path or symbol, or view %q.", "packages")
		}
		if structural.RequiresFocus(analysisIntent) && pathArg == "" && symbolArg == "" {
			return requestError(agent.ToolFailureInvalidArgument,
				"intent %q requires path or symbol; nothing executed. Provide {\"view\":\"analysis\",\"intent\":%q,\"symbol\":\"Name\"} or path.",
				analysisIntent, analysisIntent)
		}
		if !structural.RequiresFocus(analysisIntent) && (pathArg != "" || symbolArg != "") {
			return requestError(agent.ToolFailureInvalidSelector,
				"intent %q is repository-wide and does not take path or symbol; nothing executed. Use intent locate, flow, impact, or isolation for a selector.", analysisIntent)
		}
	case "expand":
		if intentArg != "" || levelArg != "" || argPresent(args, "skip") || argPresent(args, "depth") {
			return requestError(agent.ToolFailureInvalidArgument,
				"view expand takes node or path, and limit; intent, level, skip, and depth belong to analysis or other views. Remove them.")
		}
		if symbolArg != "" || packageArg != "" {
			return requestError(agent.ToolFailureInvalidSelector,
				"view expand takes node or path, not symbol or package; nothing executed.")
		}
		if nodeArg == "" && pathArg == "" {
			return requestError(agent.ToolFailureInvalidArgument,
				"view expand requires node or path; nothing executed. Call view analysis first and use a details.nodes id, or pass path.")
		}
	default:
		if intentArg != "" || levelArg != "" || nodeArg != "" {
			return requestError(agent.ToolFailureInvalidArgument,
				"intent, level, and node belong to views analysis and expand; nothing executed. Remove them or use view %q.", "analysis")
		}
	}
	if (view == "impact" || view == "relations") && symbolArg == "" && pathArg == "" {
		return requestError(agent.ToolFailureInvalidArgument,
			"%s requires symbol or path; nothing executed. Provide {\"view\":%q,\"symbol\":\"Name\"} or {\"view\":%q,\"path\":\"internal/foo\"}.",
			view, view, view)
	}
	activation, err := structureActivation(args, view, analysisIntent)
	if err != nil {
		return requestError(agent.ToolFailureInvalidArgument, "%v; nothing executed.", err)
	}
	if activation == ast.ActivationSemantic {
		return requestError(agent.ToolFailureUnsupported,
			"semantic activation is outside the structure tool: it reports AST facts only; use investigate for language-server evidence. Nothing executed.")
	}
	switch view {
	case "overview", "scope", "entrypoints", "configs":
		if pathArg != "" || packageArg != "" || symbolArg != "" {
			return structureSelectorCorrection(view, pathArg, packageArg, symbolArg)
		}
	}
	// Resolve every model-supplied path through the workspace containment
	// authority before the index sees it.
	if pathArg != "" {
		root := t.workspaceRoot()
		resolved, err := resolvePath(root, pathArg)
		if err != nil {
			return requestError(agent.ToolFailureInvalidArgument,
				"resolve path %q: %v; nothing executed.", pathArg, err)
		}
		if _, err := os.Stat(resolved); err != nil {
			if os.IsNotExist(err) {
				return absenceResult("stat %q: %v", pathArg, err)
			}
			return agent.Result{Text: fmt.Sprintf("stat %q: %v", pathArg, err), IsError: true,
				FailureClass: agent.ToolFailureExecutionFailed}
		}
		rel, err := filepath.Rel(root, resolved)
		if err != nil {
			return requestError(agent.ToolFailureInvalidArgument,
				"relativize %q: %v; nothing executed.", pathArg, err)
		}
		pathArg = filepath.ToSlash(rel)
	}

	idx, err := t.index()
	if err != nil {
		return agent.Result{Text: fmt.Sprintf("build repository index: %v", err), IsError: true,
			FailureClass: agent.ToolFailureExecutionFailed}
	}
	if activation.ParsesSource() {
		if view == "files" && pathArg != "" {
			// A path-scoped file inventory does not need declarations outside
			// the selector. The rest stays PENDING and the snapshot says so.
			if err := idx.EnsureParsedScope(ctx.Ctx, []string{pathArg}); err != nil {
				return agent.Result{Text: fmt.Sprintf("parse repository structure: %v", err), IsError: true,
					FailureClass: agent.ToolFailureExecutionFailed}
			}
		} else if err := idx.EnsureParsed(ctx.Ctx); err != nil {
			return agent.Result{Text: fmt.Sprintf("parse repository structure: %v", err), IsError: true,
				FailureClass: agent.ToolFailureExecutionFailed}
		}
	}
	if err := checkCancelled(ctx.Ctx); err != nil {
		return agent.ErrorResult("%v", err)
	}

	switch view {
	case "overview":
		return t.overview(ctx, idx, limit)
	case "scope":
		return t.scope(ctx, idx)
	case "languages":
		return t.languageView(ctx, idx, limit)
	case "files":
		return t.files(ctx, idx, pathArg, packageArg, limit, skip)
	case "packages":
		return t.packages(ctx, idx, pathArg, packageArg, limit, skip)
	case "entrypoints":
		return t.entrypoints(ctx, idx)
	case "configs":
		return t.configs(ctx, idx)
	case "tests":
		return t.tests(ctx, idx, symbolArg, pathArg, packageArg, limit, skip)
	case "relations":
		return t.relationsView(ctx, idx, symbolArg, pathArg, depth, limit)
	case "impact":
		return t.impact(ctx, idx, symbolArg, pathArg, depth, limit)
	case "analysis":
		focus, focusKind := symbolArg, "symbol"
		if focus == "" {
			focus, focusKind = pathArg, "path"
		}
		if focus == "" {
			focusKind = ""
		}
		return t.analysisView(ctx, idx, analysisIntent, focus, focusKind, analysisLevel, limit)
	case "expand":
		return t.expandView(ctx, idx, nodeArg, pathArg, limit)
	default:
		return agent.ErrorResult("unsupported view %q", view)
	}
}

func (t *StructureTool) languageView(ctx agent.Context, idx *ast.Index, limit int) agent.Result {
	result, err := idx.Overview(ctx.Ctx, limit)
	if err != nil {
		return agent.ErrorResult("languages: %v", err)
	}
	status := "ok"
	if len(result.Languages) == 0 {
		status = "not_found"
	}
	var text strings.Builder
	writeStructureHeader(&text, status, "languages", result.Snapshot, result.Truncated, result.Reason)
	fmt.Fprintf(&text, "languages: %d\n", len(result.Languages))
	for _, language := range result.Languages {
		fmt.Fprintf(&text, "  - language: %s\n", ast.DisplayLanguage(language.Language))
		fmt.Fprintf(&text, "    supported: %v\n", language.Supported)
		fmt.Fprintf(&text, "    coverage: %s\n", language.Coverage)
		fmt.Fprintf(&text, "    files: %d\n", language.Files)
		fmt.Fprintf(&text, "    parsed: %d\n", language.Parsed)
		fmt.Fprintf(&text, "    pending: %d\n", language.Pending)
		fmt.Fprintf(&text, "    failed: %d\n", language.Failed)
		if language.Stale > 0 {
			fmt.Fprintf(&text, "    stale: %d\n", language.Stale)
		}
		fmt.Fprintf(&text, "    symbols: %d\n", language.Symbols)
	}
	if len(result.Unsupported) > 0 {
		text.WriteString("\nunsupported_source:\n")
		for _, item := range result.Unsupported {
			fmt.Fprintf(&text, "  - extension: %s\n    files: %d\n", item.Extension, item.Files)
		}
	}
	if len(result.Frameworks) > 0 {
		fmt.Fprintf(&text, "\nframeworks: %s\n", strings.Join(result.Frameworks, ", "))
	}
	details := map[string]any{
		"status":      status,
		"view":        "languages",
		"snapshot":    snapshotMap(result.Snapshot),
		"languages":   languageMaps(result.Languages),
		"unsupported": unsupportedMaps(result.Unsupported),
		"frameworks":  append([]string(nil), result.Frameworks...),
		"truncated":   result.Truncated,
		"reason":      result.Reason,
	}
	addStructuralProvenance(details, idx, result.Snapshot.StructuralComplete)
	return agent.Result{
		Text:    strings.TrimRight(text.String(), "\n"),
		Details: details,
		Useless: len(result.Languages) == 0,
	}
}

// relationsView exposes the explicit inheritance/call neighbourhood without
// dumping references. It is the IMPACT-level structural surface.
func (t *StructureTool) relationsView(ctx agent.Context, idx *ast.Index, symbolArg, pathArg string, depth, limit int) agent.Result {
	result, err := idx.Impact(ctx.Ctx, ast.ImpactQuery{
		Symbol: symbolArg, Path: pathArg, Depth: depth, Limit: limit,
	})
	if err != nil {
		return agent.ErrorResult("relations: %v", err)
	}
	// A found target with zero edges is a complete answer that reports no
	// relationships, not a miss. `impact` already makes this distinction;
	// `relations` reporting not_found here contradicted its own targets list
	// and made the evidence layer count a real declaration as a failed lookup.
	status := "ok"
	switch {
	case result.Ambiguous:
		status = "ambiguous"
	case !result.Found:
		status = "not_found"
	case result.Truncated:
		status = "truncated"
	}
	var text strings.Builder
	writeStructureHeader(&text, status, "relations", result.Snapshot, result.Truncated, result.Reason)
	fmt.Fprintf(&text, "query: %s %s\n", result.QueryType, result.Selector)
	if result.Ambiguous {
		text.WriteString("ambiguous: true\n")
		for _, candidate := range result.Candidates {
			fmt.Fprintf(&text, "  - %s %s:%d\n", candidate.QualifiedName, candidate.Path, candidate.Line)
		}
	}
	if result.Truncated {
		fmt.Fprintf(&text, "truncated: true\nreason: %s\n", result.Reason)
	}
	fmt.Fprintf(&text, "targets: %d\n", len(result.Targets))
	fmt.Fprintf(&text, "nodes: %d\n", len(result.Nodes))
	fmt.Fprintf(&text, "edges: %d\n", len(result.Edges))
	writeImpactUnknown(&text, result.Unknown)
	if len(result.Targets) > 0 {
		text.WriteString("\ntargets:\n")
		for _, target := range result.Targets {
			fmt.Fprintf(&text, "  - symbol: %s\n", target.QualifiedName)
			fmt.Fprintf(&text, "    path: %s\n", target.Path)
			fmt.Fprintf(&text, "    line: %d\n", target.Line)
			if target.Language != "" {
				fmt.Fprintf(&text, "    language: %s\n", target.Language)
			}
			if target.Canonical != "" {
				fmt.Fprintf(&text, "    canonical_kind: %s\n", target.Canonical)
			}
		}
	}
	if len(result.Edges) > 0 {
		text.WriteString("\nedges:\n")
		for _, edge := range result.Edges {
			fmt.Fprintf(&text, "  - from: %s\n", edge.From)
			fmt.Fprintf(&text, "    to: %s\n", edge.To)
			fmt.Fprintf(&text, "    kind: %s\n", edge.Kind)
			if edge.Resolution != "" {
				fmt.Fprintf(&text, "    resolution: %s\n", edge.Resolution)
			}
			if edge.Language != "" {
				fmt.Fprintf(&text, "    language: %s\n", edge.Language)
			}
			fmt.Fprintf(&text, "    path: %s\n", edge.Source.Path)
			fmt.Fprintf(&text, "    line: %d\n", edge.Source.StartLine)
		}
	}
	details := map[string]any{
		"status":     status,
		"view":       "relations",
		"snapshot":   snapshotMap(result.Snapshot),
		"query_type": result.QueryType,
		"selector":   result.Selector,
		"found":      result.Found,
		"ambiguous":  result.Ambiguous,
		"candidates": refTargetMaps(result.Candidates),
		"targets":    refTargetMaps(result.Targets),
		"nodes":      nodeMaps(result.Nodes),
		"edges":      edgeMaps(result.Edges),
		"truncated":  result.Truncated,
		"reason":     result.Reason,
		"unknown":    unknownMap(result.Unknown),
	}
	addStructuralProvenance(details, idx, result.Found && !result.Truncated && !result.Ambiguous)
	details["coordinates"] = impactCoordinates(result)
	if !result.Found {
		if base := selectorBaseDetails(idx, symbolArg); base != nil {
			applySelectorBase(details, base)
			baseSelector, _ := base["base_selector"].(string)
			baseKind, _ := base["base_kind"].(string)
			basePath, _ := base["base_path"].(string)
			fmt.Fprintf(&text, "selector_base: %s\n", baseSelector)
			fmt.Fprintf(&text, "selector_base_kind: %s\n", baseKind)
			if basePath != "" {
				fmt.Fprintf(&text, "selector_base_path: %s:%v\n", basePath, base["base_line"])
			}
		}
	}
	return agent.Result{
		Text:    strings.TrimRight(text.String(), "\n"),
		Details: details,
		Useless: !result.Found && !result.Ambiguous,
	}
}

func (t *StructureTool) overview(ctx agent.Context, idx *ast.Index, limit int) agent.Result {
	slice := limit
	if slice > 10 {
		slice = 10
	}
	result, err := idx.Overview(ctx.Ctx, slice)
	if err != nil {
		return agent.ErrorResult("overview: %v", err)
	}
	info := result.Snapshot

	// The overview is a bounded orientation, not the full config inventory.
	// A monorepo with dozens of package.json manifests otherwise spent the
	// whole view budget on config paths the `configs` view already owns.
	configs := result.Configs
	if len(configs) > slice {
		configs = configs[:slice]
	}
	truncated := result.Truncated || len(configs) < len(result.Configs)
	reason := result.Reason
	if truncated && reason == "" {
		reason = "config_limit"
	}
	status := "ok"
	if truncated {
		status = "truncated"
	}
	repeated := t.markOverview(info.SnapshotID, slice)
	// The overview slices its own file and package lists; naming the cut is
	// what makes "result: TRUNCATED" attributable to a specific list.
	shown := []structureSliceCount{
		{Label: "files", Shown: len(result.Files), Total: info.Files},
		{Label: "packages", Shown: len(result.Packages), Total: info.Packages},
		{Label: "entrypoints", Shown: len(result.Entrypoints), Total: result.EntrypointsTotal},
		{Label: "configs", Shown: len(configs), Total: len(result.Configs)},
	}
	var text strings.Builder
	writeStructureHeader(&text, status, "overview", info, truncated, reason, shown...)
	if repeated {
		text.WriteString("repeated: true (the same snapshot was already reported)\n")
	}
	// An empty line would read as "no languages", which is a different fact
	// from "an inventoried extension this build cannot name a language for".
	summary := languageSummary(info.Languages)
	if summary == "" {
		summary = "none with an adapter (see unsupported_source)"
	}
	fmt.Fprintf(&text, "languages: %s\n", summary)
	if len(result.Frameworks) > 0 {
		fmt.Fprintf(&text, "frameworks: %s\n", strings.Join(result.Frameworks, ", "))
	}
	// Declaration totals are observations, not inventory: an unparsed or
	// adapter-less snapshot cannot report them as zero without the model
	// reading that zero as absence. The package count is derived from parsed
	// package identity for the same reason.
	state := describeStructural(info)
	fmt.Fprintf(&text, "packages: %s\n", declarationCount(info.Packages, state))
	fmt.Fprintf(&text, "files: %d (go: %d, source: %d, configs: %d)\n", info.Files, info.GoFiles, info.SourceFiles, info.Configs)
	// The file list below the header is bounded, so a metadata-only overview
	// of a multi-crate or monorepo project would otherwise spend its slice on
	// the first paths alphabetically and hide the layout. The top-level summary
	// is derived from the whole snapshot and costs one section.
	if len(result.TopLevel) > 0 {
		text.WriteString("\ntop_level:\n")
		for _, entry := range result.TopLevel {
			if entry.Config != "" {
				fmt.Fprintf(&text, "  - %s (config: %s)\n", entry.Path, entry.Config)
				continue
			}
			fmt.Fprintf(&text, "  - %s/ (%d files)\n", entry.Path, entry.Files)
		}
		if result.TopLevelTruncated {
			text.WriteString("  - ... more top-level entries not shown\n")
		}
	}
	fmt.Fprintf(&text, "symbols: %s\n", declarationCount(info.Symbols, state))
	fmt.Fprintf(&text, "references: %s\n", declarationCount(info.References, state))
	fmt.Fprintf(&text, "calls: %s\n", declarationCount(info.Calls, state))
	fmt.Fprintf(&text, "tests: %s\n", declarationCount(info.Tests, state))
	// test_files is classified from paths at inventory time, so it stays a
	// number even when no adapter can parse the file.
	fmt.Fprintf(&text, "test_files: %d\n", info.TestFiles)
	entrypointNote := ""
	if result.EntrypointsTotal == 0 && state.Label != "COMPLETE" {
		// A zero here is an unobserved count, not a proven absence: Go entry
		// discovery needs a parsed package, and a convention-only discovery
		// covers web routes only.
		entrypointNote = "; not established: source not parsed"
	}
	fmt.Fprintf(&text, "entrypoints: %d (verified: %d, discovered: %d%s)\n",
		result.EntrypointsTotal, result.EntrypointsVerified, result.EntrypointsDiscovered, entrypointNote)
	fmt.Fprintf(&text, "directories: %d\n", info.Directories)
	fmt.Fprintf(&text, "last_parsed_files: %d\n", info.LastParsedFiles)
	fmt.Fprintf(&text, "last_reused_files: %d\n", info.LastReusedFiles)
	fmt.Fprintf(&text, "last_resolution: %s\n", info.LastResolution)
	writeScopeInventory(&text, info)
	if len(result.Packages) > 0 {
		text.WriteString("\npackages:\n")
		for _, pkg := range result.Packages {
			fmt.Fprintf(&text, "  - %s (%s) files=%d tests=%d symbols=%d\n",
				pkg.Dir, displayPackage(pkg), pkg.Files, pkg.TestFiles, pkg.Symbols)
		}
	}
	if len(result.Entrypoints) > 0 {
		text.WriteString("\nentrypoints:\n")
		for _, entry := range result.Entrypoints {
			source := ""
			if !entry.Verified {
				source = " (discovered: filename convention, not proven executed)"
			}
			fmt.Fprintf(&text, "  - %s %s:%d%s\n", entry.QualifiedName, entry.Path, entry.Line, source)
		}
	}
	if len(configs) > 0 {
		text.WriteString("\nconfigs:\n")
		for _, config := range configs {
			fmt.Fprintf(&text, "  - %s (%s)\n", config.Path, config.Kind)
		}
	}

	details := map[string]any{
		"status":              status,
		"view":                "overview",
		"snapshot":            snapshotMap(info),
		"packages":            packageMaps(result.Packages),
		"files":               fileMaps(result.Files),
		"entrypoints":         entrypointMaps(result.Entrypoints),
		"configs":             configMaps(configs),
		"top_level":           topLevelMaps(result.TopLevel),
		"languages":           languageMaps(result.Languages),
		"unsupported":         unsupportedMaps(result.Unsupported),
		"frameworks":          append([]string(nil), result.Frameworks...),
		"truncated":           truncated,
		"top_level_truncated": result.TopLevelTruncated,
		"reason":              reason,
		"repeated":            repeated,
		// bounds mirrors the header's slice counts: which list was cut, how
		// much this result displayed, and the snapshot total it refers to.
		"bounds": sliceCountMaps(shown),
	}
	addStructuralProvenance(details, idx, !truncated)
	details["coordinates"] = overviewCoordinates(result.Packages, result.Entrypoints)
	return agent.Result{Text: strings.TrimRight(text.String(), "\n"), Details: details}
}

// scope is the project-boundary view. It is metadata-only: an excluded root is
// described, never recursively walked or parsed, and an included nested
// repository is already part of the same snapshot.
func (t *StructureTool) scope(ctx agent.Context, idx *ast.Index) agent.Result {
	info, err := idx.Snapshot(ctx.Ctx)
	if err != nil {
		return agent.ErrorResult("scope: %v", err)
	}
	status := "ok"
	var text strings.Builder
	writeStructureHeader(&text, status, "scope", info, false, "")
	if len(info.ExcludedRoots) == 0 {
		text.WriteString("excluded_roots: 0\n")
	}
	writeScopeInventory(&text, info)
	details := map[string]any{
		"status":          status,
		"view":            "scope",
		"snapshot":        snapshotMap(info),
		"excluded_roots":  excludedRootMaps(info.ExcludedRoots),
		"nested_projects": projectBoundaryMaps(info.NestedProjects),
		"scope_complete":  info.ScopeComplete,
	}
	addStructuralProvenance(details, idx, info.ScopeComplete)
	return agent.Result{Text: strings.TrimRight(text.String(), "\n"), Details: details}
}

// excludedFileSuffix names the excluded source files beside their count, so a
// count is never the only thing a reader can act on. The list is bounded by the
// scan and by the display budget, and the truncation is stated rather than
// implied.
func excludedFileSuffix(files []ast.ExcludedFile) string {
	const shown = 3
	if len(files) == 0 {
		return ""
	}
	names := make([]string, 0, shown)
	for i, file := range files {
		if i >= shown {
			break
		}
		names = append(names, file.Path)
	}
	suffix := " (" + strings.Join(names, ", ")
	if len(files) > shown {
		suffix += fmt.Sprintf(", %d more", len(files)-shown)
	}
	return suffix + ")"
}

// writeScopeInventory renders the excluded roots and included nested projects
// that explain why an inventory is or is not repository-wide.
func writeScopeInventory(text *strings.Builder, info ast.SnapshotInfo) {
	if len(info.ExcludedRoots) > 0 {
		fmt.Fprintf(text, "excluded_roots: %d (contents not indexed)\n", len(info.ExcludedRoots))
	}
	const maxScopeRows = 10
	for i, root := range info.ExcludedRoots {
		if i >= maxScopeRows {
			fmt.Fprintf(text, "  - ... %d more excluded roots\n", len(info.ExcludedRoots)-maxScopeRows)
			break
		}
		fmt.Fprintf(text, "  - path: %s\n", root.Path)
		fmt.Fprintf(text, "    reason: %s\n", root.Reason)
		if root.Rule != "" {
			fmt.Fprintf(text, "    rule: %s\n", root.Rule)
		}
		if root.NestedRepository {
			text.WriteString("    nested_repository: true\n")
		}
		if len(root.Markers) > 0 {
			fmt.Fprintf(text, "    markers: %s\n", strings.Join(root.Markers, ", "))
		}
		if len(root.Languages) > 0 {
			fmt.Fprintf(text, "    languages: %s\n", strings.Join(languageStrings(root.Languages), ", "))
		}
	}
	if info.ExcludedSourceFiles > 0 {
		fmt.Fprintf(text, "excluded_source_files: %d (contents not indexed)\n", info.ExcludedSourceFiles)
		shown := 0
		for _, file := range info.ExcludedFiles {
			if shown >= maxScopeRows {
				break
			}
			fmt.Fprintf(text, "  - path: %s\n", file.Path)
			if file.Rule != "" {
				fmt.Fprintf(text, "    rule: %s\n", file.Rule)
			}
			shown++
		}
		if remaining := info.ExcludedSourceFiles - shown; remaining > 0 {
			fmt.Fprintf(text, "  - ... %d more excluded source files\n", remaining)
		}
	}
	if len(info.NestedProjects) > 0 {
		fmt.Fprintf(text, "nested_projects: %d\n", len(info.NestedProjects))
		for i, boundary := range info.NestedProjects {
			if i >= maxScopeRows {
				fmt.Fprintf(text, "  - ... %d more nested projects\n", len(info.NestedProjects)-maxScopeRows)
				break
			}
			fmt.Fprintf(text, "  - path: %s\n", boundary.Path)
			fmt.Fprintf(text, "    included: %v\n", boundary.Included)
			if boundary.ParentScopeRule != "" {
				fmt.Fprintf(text, "    parent_scope_rule: %s\n", boundary.ParentScopeRule)
			}
			if boundary.Reason != "" {
				fmt.Fprintf(text, "    reason: %s\n", boundary.Reason)
			}
			if len(boundary.Markers) > 0 {
				fmt.Fprintf(text, "    markers: %s\n", strings.Join(boundary.Markers, ", "))
			}
			if len(boundary.Languages) > 0 {
				fmt.Fprintf(text, "    languages: %s\n", strings.Join(languageStrings(boundary.Languages), ", "))
			}
		}
	}
}

// markOverview reports whether this exact overview was already returned for
// the same snapshot and page size. It is a presentation hint, never a cache:
// the full result is still rendered so a compacted context can recover it.
func (t *StructureTool) markOverview(snapshotID string, limit int) bool {
	if snapshotID == "" {
		return false
	}
	key := snapshotID + ":" + fmt.Sprintf("%d", limit)
	t.mu.Lock()
	defer t.mu.Unlock()
	repeated := t.lastOverview == key
	t.lastOverview = key
	return repeated
}

func (t *StructureTool) files(ctx agent.Context, idx *ast.Index, pathArg, packageArg string, limit, skip int) agent.Result {
	result, err := idx.Files(ctx.Ctx, ast.FileQuery{
		Path: pathArg, Package: packageArg, Limit: limit, Skip: skip,
	})
	if err != nil {
		return agent.ErrorResult("files: %v", err)
	}
	status := structureStatus(result.Total == 0, result.Truncated)
	var text strings.Builder
	writeStructureHeader(&text, status, "files", result.Snapshot, result.Truncated, result.Reason)
	fmt.Fprintf(&text, "returned: %d\n", len(result.Files))
	fmt.Fprintf(&text, "total: %d\n", result.Total)
	if result.Truncated {
		fmt.Fprintf(&text, "truncated: true\nreason: %s\n", result.Reason)
	}
	if len(result.Files) > 0 {
		text.WriteString("\nfiles:\n")
		for _, file := range result.Files {
			fmt.Fprintf(&text, "  - path: %s\n", file.Path)
			fmt.Fprintf(&text, "    kind: %s\n", file.Kind)
			if file.Package != "" {
				fmt.Fprintf(&text, "    package: %s\n", file.Package)
			}
			if file.Language != "" {
				fmt.Fprintf(&text, "    language: %s\n", file.Language)
			}
			if file.Test {
				text.WriteString("    test: true\n")
			}
			fmt.Fprintf(&text, "    state: %s\n", file.State)
			if file.Reason != "" {
				fmt.Fprintf(&text, "    reason: %s\n", file.Reason)
			}
			fmt.Fprintf(&text, "    symbols: %d\n", file.Symbols)
			fmt.Fprintf(&text, "    size: %d\n", file.Size)
		}
	}
	details := map[string]any{
		"status":    status,
		"view":      "files",
		"snapshot":  snapshotMap(result.Snapshot),
		"files":     fileMaps(result.Files),
		"total":     result.Total,
		"returned":  len(result.Files),
		"truncated": result.Truncated,
		"reason":    result.Reason,
	}
	addStructuralProvenance(details, idx, !result.Truncated)
	details["coordinates"] = fileCoordinates(result.Files)
	return agent.Result{
		Text:    strings.TrimRight(text.String(), "\n"),
		Details: details,
		Useless: result.Total == 0,
	}
}

func (t *StructureTool) packages(ctx agent.Context, idx *ast.Index, pathArg, packageArg string, limit, skip int) agent.Result {
	result, err := idx.Packages(ctx.Ctx, ast.PackageQuery{
		Path: pathArg, Name: packageArg, Limit: limit, Skip: skip,
	})
	if err != nil {
		return agent.ErrorResult("packages: %v", err)
	}
	status := structureStatus(result.Total == 0, result.Truncated)
	var text strings.Builder
	writeStructureHeader(&text, status, "packages", result.Snapshot, result.Truncated, result.Reason)
	fmt.Fprintf(&text, "returned: %d\n", len(result.Packages))
	fmt.Fprintf(&text, "total: %d\n", result.Total)
	if result.Truncated {
		fmt.Fprintf(&text, "truncated: true\nreason: %s\n", result.Reason)
	}
	if len(result.Packages) > 0 {
		text.WriteString("\npackages:\n")
		for _, pkg := range result.Packages {
			fmt.Fprintf(&text, "  - dir: %s\n", pkg.Dir)
			fmt.Fprintf(&text, "    package: %s\n", pkg.Name)
			if pkg.Language != "" {
				fmt.Fprintf(&text, "    language: %s\n", ast.DisplayLanguage(pkg.Language))
			}
			fmt.Fprintf(&text, "    files: %d\n", pkg.Files)
			fmt.Fprintf(&text, "    test_files: %d\n", pkg.TestFiles)
			fmt.Fprintf(&text, "    symbols: %d\n", pkg.Symbols)
			fmt.Fprintf(&text, "    imports: %d\n", pkg.Imports)
			fmt.Fprintf(&text, "    importers: %d\n", pkg.Importers)
			if pkg.Ambiguous {
				fmt.Fprintf(&text, "    ambiguous: true\n    packages: [%s]\n", strings.Join(pkg.Packages, ", "))
			}
		}
	}
	details := map[string]any{
		"status":    status,
		"view":      "packages",
		"snapshot":  snapshotMap(result.Snapshot),
		"packages":  packageMaps(result.Packages),
		"total":     result.Total,
		"returned":  len(result.Packages),
		"truncated": result.Truncated,
		"reason":    result.Reason,
	}
	addStructuralProvenance(details, idx, !result.Truncated)
	details["coordinates"] = packageCoordinates(result.Packages)
	return agent.Result{
		Text:    strings.TrimRight(text.String(), "\n"),
		Details: details,
		Useless: result.Total == 0,
	}
}

func (t *StructureTool) entrypoints(ctx agent.Context, idx *ast.Index) agent.Result {
	result, err := idx.Entrypoints(ctx.Ctx)
	if err != nil {
		return agent.ErrorResult("entrypoints: %v", err)
	}
	status := structureStatus(len(result.Entrypoints) == 0, result.Truncated)
	var text strings.Builder
	writeStructureHeader(&text, status, "entrypoints", result.Snapshot, result.Truncated, result.Reason)
	fmt.Fprintf(&text, "total: %d (verified: %d, discovered: %d)\n",
		result.Total, result.Verified, result.Discovered)
	if len(result.Entrypoints) > 0 {
		text.WriteString("\nentrypoints:\n")
		for _, entry := range result.Entrypoints {
			fmt.Fprintf(&text, "  - symbol: %s\n", entry.QualifiedName)
			fmt.Fprintf(&text, "    path: %s\n", entry.Path)
			fmt.Fprintf(&text, "    verified: %t\n", entry.Verified)
			if !entry.Verified {
				text.WriteString("    source: filename convention (a route module exists; execution is not proven)\n")
			}
			if entry.Language != "" {
				fmt.Fprintf(&text, "    language: %s\n", ast.DisplayLanguage(entry.Language))
			}
			if entry.NativeKind != "" {
				fmt.Fprintf(&text, "    native_kind: %s\n", entry.NativeKind)
			}
			fmt.Fprintf(&text, "    line: %d\n", entry.Line)
			fmt.Fprintf(&text, "    column: %d\n", entry.Column)
		}
	}
	details := map[string]any{
		"status":      status,
		"view":        "entrypoints",
		"snapshot":    snapshotMap(result.Snapshot),
		"entrypoints": entrypointMaps(result.Entrypoints),
		"total":       result.Total,
		"verified":    result.Verified,
		"discovered":  result.Discovered,
		"truncated":   result.Truncated,
		"reason":      result.Reason,
	}
	addStructuralProvenance(details, idx, !result.Truncated)
	details["coordinates"] = entrypointCoordinates(result.Entrypoints)
	return agent.Result{
		Text:    strings.TrimRight(text.String(), "\n"),
		Details: details,
		Useless: len(result.Entrypoints) == 0,
	}
}

func (t *StructureTool) configs(ctx agent.Context, idx *ast.Index) agent.Result {
	result, err := idx.Configs(ctx.Ctx)
	if err != nil {
		return agent.ErrorResult("configs: %v", err)
	}
	status := structureStatus(len(result.Configs) == 0, result.Truncated)
	var text strings.Builder
	writeStructureHeader(&text, status, "configs", result.Snapshot, result.Truncated, result.Reason)
	fmt.Fprintf(&text, "total: %d\n", len(result.Configs))
	if len(result.Configs) > 0 {
		text.WriteString("\nconfigs:\n")
		for _, config := range result.Configs {
			fmt.Fprintf(&text, "  - path: %s\n", config.Path)
			fmt.Fprintf(&text, "    kind: %s\n", config.Kind)
			if config.Language != "" {
				fmt.Fprintf(&text, "    language: %s\n", ast.DisplayLanguage(config.Language))
			}
			if config.Framework != "" {
				fmt.Fprintf(&text, "    framework: %s\n", config.Framework)
			}
			if config.Value != "" {
				fmt.Fprintf(&text, "    value: %s\n", config.Value)
			}
		}
	}
	details := map[string]any{
		"status":    status,
		"view":      "configs",
		"snapshot":  snapshotMap(result.Snapshot),
		"configs":   configMaps(result.Configs),
		"total":     len(result.Configs),
		"truncated": result.Truncated,
		"reason":    result.Reason,
	}
	addStructuralProvenance(details, idx, !result.Truncated)
	details["coordinates"] = configCoordinates(result.Configs)
	return agent.Result{
		Text:    strings.TrimRight(text.String(), "\n"),
		Details: details,
		Useless: len(result.Configs) == 0,
	}
}

func (t *StructureTool) tests(ctx agent.Context, idx *ast.Index, symbolArg, pathArg, packageArg string, limit, skip int) agent.Result {
	result, err := idx.Tests(ctx.Ctx, ast.TestQuery{
		Symbol: symbolArg, Package: packageArg, Path: pathArg, Limit: limit, Skip: skip,
	})
	if err != nil {
		return agent.ErrorResult("tests: %v", err)
	}
	status := structureStatus(result.Total == 0, result.Truncated)
	if result.Ambiguous {
		status = "ambiguous"
	} else if result.Symbol != "" {
		if !result.Found {
			status = "not_found"
		} else if result.Total == 0 && !result.Truncated {
			status = "ok"
		}
	}
	var text strings.Builder
	writeStructureHeader(&text, status, "tests", result.Snapshot, result.Truncated, result.Reason)
	if result.Symbol != "" {
		fmt.Fprintf(&text, "symbol: %s\n", result.Symbol)
	}
	totalTests := result.Total
	if result.Symbol != "" {
		// A symbol query's Total counts associations, not unique tests.
		totalTests = len(result.Tests)
	}
	fmt.Fprintf(&text, "returned: %d\n", len(result.Tests))
	fmt.Fprintf(&text, "total: %d\n", totalTests)
	// A symbol query returns two different lists: unique tests and the static
	// associations that connect them. Folding both into one "returned" count
	// made returned exceed total (8 of 4) and read as an impossible page.
	if result.Symbol != "" {
		fmt.Fprintf(&text, "associations_returned: %d\n", len(result.Associations))
		fmt.Fprintf(&text, "associations_total: %d\n", result.Total)
	}
	text.WriteString("coverage: static_association (not coverage)\n")
	if result.Ambiguous {
		text.WriteString("ambiguous: true\n")
		for _, candidate := range result.Candidates {
			fmt.Fprintf(&text, "  - %s %s:%d\n", candidate.QualifiedName, candidate.Path, candidate.Line)
		}
	}
	if result.Truncated {
		fmt.Fprintf(&text, "truncated: true\nreason: %s\n", result.Reason)
	}
	if len(result.Tests) > 0 {
		text.WriteString("\ntests:\n")
		for _, test := range result.Tests {
			fmt.Fprintf(&text, "  - symbol: %s\n", test.QualifiedName)
			fmt.Fprintf(&text, "    path: %s\n", test.Path)
			if test.Language != "" {
				fmt.Fprintf(&text, "    language: %s\n", ast.DisplayLanguage(test.Language))
			}
			if test.Framework != "" {
				fmt.Fprintf(&text, "    framework: %s\n", test.Framework)
			}
			fmt.Fprintf(&text, "    line: %d\n", test.Line)
			fmt.Fprintf(&text, "    kind: %s\n", test.Kind)
		}
	}
	if len(result.Associations) > 0 {
		text.WriteString("\nassociations:\n")
		for _, association := range result.Associations {
			fmt.Fprintf(&text, "  - test: %s\n", association.Test.QualifiedName)
			fmt.Fprintf(&text, "    path: %s\n", association.Path)
			fmt.Fprintf(&text, "    line: %d\n", association.Line)
			fmt.Fprintf(&text, "    relation: %s\n", association.Relation)
		}
	}
	details := map[string]any{
		"status":             status,
		"view":               "tests",
		"snapshot":           snapshotMap(result.Snapshot),
		"symbol":             result.Symbol,
		"found":              result.Found,
		"ambiguous":          result.Ambiguous,
		"candidates":         refTargetMaps(result.Candidates),
		"tests":              testMaps(result.Tests),
		"associations":       associationMaps(result.Associations),
		"total":              totalTests,
		"returned":           len(result.Tests),
		"association_count":  len(result.Associations),
		"total_associations": result.Total,
		"truncated":          result.Truncated,
		"reason":             result.Reason,
	}
	complete := !result.Truncated
	if result.Symbol != "" {
		complete = result.Found && !result.Ambiguous && !result.Truncated
	}
	addStructuralProvenance(details, idx, complete)
	details["coordinates"] = testCoordinates(result.Tests, result.Associations)
	return agent.Result{
		Text:    strings.TrimRight(text.String(), "\n"),
		Details: details,
		Useless: result.Total == 0 && !result.Ambiguous,
	}
}

func (t *StructureTool) impact(ctx agent.Context, idx *ast.Index, symbolArg, pathArg string, depth, limit int) agent.Result {
	result, err := idx.Impact(ctx.Ctx, ast.ImpactQuery{
		Symbol: symbolArg, Path: pathArg, Depth: depth, Limit: limit,
	})
	if err != nil {
		return agent.ErrorResult("impact: %v", err)
	}
	status := structureStatus(result.Total == 0, result.Truncated)
	if result.Ambiguous {
		status = "ambiguous"
	} else if !result.Found {
		status = "not_found"
	} else if result.Total == 0 && !result.Truncated {
		status = "ok"
	}
	var text strings.Builder
	writeStructureHeader(&text, status, "impact", result.Snapshot, result.Truncated, result.Reason)
	fmt.Fprintf(&text, "query: %s %s\n", result.QueryType, result.Selector)
	if result.Ambiguous {
		text.WriteString("ambiguous: true\n")
		for _, candidate := range result.Candidates {
			fmt.Fprintf(&text, "  - %s %s:%d\n", candidate.QualifiedName, candidate.Path, candidate.Line)
		}
	}
	if result.Truncated {
		fmt.Fprintf(&text, "truncated: true\nreason: %s\n", result.Reason)
	}
	fmt.Fprintf(&text, "references: %d\n", len(result.References))
	fmt.Fprintf(&text, "callers: %d\n", len(result.Callers))
	fmt.Fprintf(&text, "importers: %d\n", len(result.Importers))
	fmt.Fprintf(&text, "tests: %d\n", len(result.Tests))
	writeImpactUnknown(&text, result.Unknown)
	if len(result.Targets) > 0 {
		text.WriteString("\ntargets:\n")
		for _, target := range result.Targets {
			fmt.Fprintf(&text, "  - symbol: %s\n", target.QualifiedName)
			fmt.Fprintf(&text, "    path: %s\n", target.Path)
			fmt.Fprintf(&text, "    line: %d\n", target.Line)
		}
	}
	if len(result.References) > 0 {
		text.WriteString("\nreferences:\n")
		for _, ref := range result.References {
			fmt.Fprintf(&text, "  - path: %s\n", ref.Path)
			fmt.Fprintf(&text, "    line: %d\n", ref.Line)
			fmt.Fprintf(&text, "    column: %d\n", ref.Column)
			if ref.Test {
				text.WriteString("    test: true\n")
			}
		}
	}
	if len(result.Callers) > 0 {
		text.WriteString("\ncallers:\n")
		for _, edge := range result.Callers {
			fmt.Fprintf(&text, "  - caller: %s\n", edge.Caller.QualifiedName())
			fmt.Fprintf(&text, "    caller_path: %s\n", edge.Caller.Path)
			fmt.Fprintf(&text, "    caller_line: %d\n", edge.Caller.Line)
			fmt.Fprintf(&text, "    callee: %s\n", edge.Callee.QualifiedName())
			fmt.Fprintf(&text, "    call: %s:%d\n", edge.CallPath, edge.CallLine)
			fmt.Fprintf(&text, "    certainty: %s\n", edge.Certainty)
		}
	}
	if len(result.Importers) > 0 {
		text.WriteString("\nimporters:\n")
		for _, importer := range result.Importers {
			fmt.Fprintf(&text, "  - %s\n", importer)
		}
	}
	if len(result.Tests) > 0 {
		text.WriteString("\ntest_associations:\n")
		for _, association := range result.Tests {
			fmt.Fprintf(&text, "  - test: %s\n", association.Test.QualifiedName)
			fmt.Fprintf(&text, "    path: %s\n", association.Path)
			fmt.Fprintf(&text, "    line: %d\n", association.Line)
			fmt.Fprintf(&text, "    relation: %s\n", association.Relation)
		}
	}

	details := map[string]any{
		"status":     status,
		"view":       "impact",
		"snapshot":   snapshotMap(result.Snapshot),
		"query_type": result.QueryType,
		"selector":   result.Selector,
		"found":      result.Found,
		"ambiguous":  result.Ambiguous,
		"candidates": refTargetMaps(result.Candidates),
		"targets":    refTargetMaps(result.Targets),
		"references": referenceMaps(result.References),
		"callers":    callEdgeMaps(result.Callers),
		"importers":  append([]string(nil), result.Importers...),
		"tests":      associationMaps(result.Tests),
		"truncated":  result.Truncated,
		"reason":     result.Reason,
		"unknown":    unknownMap(result.Unknown),
		"nodes":      nodeMaps(result.Nodes),
		"edges":      edgeMaps(result.Edges),
	}
	addStructuralProvenance(details, idx, result.Found && !result.Truncated && !result.Ambiguous)
	details["coordinates"] = impactCoordinates(result)
	if !result.Found {
		if base := selectorBaseDetails(idx, symbolArg); base != nil {
			applySelectorBase(details, base)
			baseSelector, _ := base["base_selector"].(string)
			baseKind, _ := base["base_kind"].(string)
			basePath, _ := base["base_path"].(string)
			fmt.Fprintf(&text, "selector_base: %s\n", baseSelector)
			fmt.Fprintf(&text, "selector_base_kind: %s\n", baseKind)
			if basePath != "" {
				fmt.Fprintf(&text, "selector_base_path: %s:%v\n", basePath, base["base_line"])
			}
		}
	}
	return agent.Result{
		Text:    strings.TrimRight(text.String(), "\n"),
		Details: details,
		Useless: !result.Found && !result.Ambiguous,
	}
}

// validateStructureArgs rejects arguments outside the closed schema.
// argPresent reports whether the caller supplied an argument at all, which is
// different from supplying its default value.
func argPresent(args map[string]any, name string) bool {
	_, ok := args[name]
	return ok
}

func validateStructureArgs(args map[string]any) error {
	allowed := make(map[string]bool, len(structureArgs))
	for _, name := range structureArgs {
		allowed[name] = true
	}
	for key := range args {
		if !allowed[key] {
			return fmt.Errorf("unknown structure argument %q; supported arguments: %s",
				key, strings.Join(structureArgs, ", "))
		}
	}
	return nil
}

// validStructureView reports whether view is in the registered vocabulary.
func validStructureView(view string) bool {
	for _, candidate := range structureViews {
		if candidate == view {
			return true
		}
	}
	return false
}

// requestError builds a typed request-level rejection. It is an error
// for the model, never a capability-health event: nothing executed, the tool
// remains available, and a corrected invocation is eligible immediately.
func requestError(class, format string, args ...any) agent.Result {
	return agent.Result{
		Text:         fmt.Sprintf(format, args...),
		IsError:      true,
		FailureClass: class,
	}
}

// structureSelectorCorrection explains which registered views do accept the
// selector the model supplied. It reads structureViews, so the guidance cannot
// name a view the dispatch would reject.
func structureSelectorCorrection(view, pathArg, packageArg, symbolArg string) agent.Result {
	var alternatives []string
	if pathArg != "" {
		alternatives = append(alternatives,
			fmt.Sprintf("for a path-scoped file inventory use view \"files\" with path %q", pathArg))
	}
	if packageArg != "" {
		alternatives = append(alternatives,
			fmt.Sprintf("for a package-scoped inventory use view \"packages\" with package %q", packageArg))
	}
	if symbolArg != "" {
		alternatives = append(alternatives,
			fmt.Sprintf("for a declaration named %q use the symbols tool, or use view \"impact\" with symbol %q", symbolArg, symbolArg))
	}
	hint := "remove the selector"
	if len(alternatives) > 0 {
		hint = strings.Join(alternatives, "; ")
	}
	return requestError(agent.ToolFailureInvalidSelector,
		"%s does not take path, package, or symbol selectors; nothing executed. To inspect that coordinate, %s. Call again with that corrected view; do not repeat this invocation unchanged. Valid views: %s.",
		view, hint, strings.Join(structureViews, ", "))
}

// structureActivation resolves the requested depth and rejects a view that
// would need more than the caller allowed. The default is the smallest depth
// that can answer the view: overview views stay metadata-only.
func structureActivation(args map[string]any, view string, intent structural.Intent) (ast.Activation, error) {
	required := ast.ActivationOverview
	switch view {
	case "overview", "scope", "languages", "files", "configs", "expand":
		required = ast.ActivationOverview
	case "analysis":
		// A project orientation and a documentation comparison are
		// metadata-first; every other intent needs parsed declarations and
		// edges to be answerable at all.
		if intent == structural.IntentProject || intent == structural.IntentDrift {
			required = ast.ActivationOverview
		} else {
			required = ast.ActivationTargeted
		}
	case "packages", "entrypoints", "tests":
		required = ast.ActivationTargeted
	case "relations", "impact":
		required = ast.ActivationImpact
	}
	requested := required
	if raw, ok := args["activation"]; ok {
		value, ok := raw.(string)
		if !ok {
			return "", fmt.Errorf("argument %q must be a string", "activation")
		}
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "overview":
			requested = ast.ActivationOverview
		case "targeted":
			requested = ast.ActivationTargeted
		case "impact":
			requested = ast.ActivationImpact
		case "semantic":
			requested = ast.ActivationSemantic
		default:
			return "", fmt.Errorf("unsupported activation %q", value)
		}
	}
	if requested == ast.ActivationSemantic {
		return requested, nil
	}
	rank := func(level ast.Activation) int {
		switch level {
		case ast.ActivationOverview:
			return 1
		case ast.ActivationTargeted:
			return 2
		case ast.ActivationImpact:
			return 3
		default:
			return 0
		}
	}
	if rank(requested) < rank(required) {
		return "", fmt.Errorf("view %q requires %s activation, got %s", view, required, requested)
	}
	return requested, nil
}

// structureStatus is the shared inventory status vocabulary.
func structureStatus(empty, truncated bool) string {
	switch {
	case empty:
		return "not_found"
	case truncated:
		return "truncated"
	default:
		return "ok"
	}
}

// writeStructureHeader renders the provenance every inventory view shares.
//
// Completeness is four independent axes. A CURRENT snapshot can be
// structurally partial, a structurally complete snapshot can have excluded
// roots, and a complete query can still be truncated by its own page bound.
// Collapsing them into one "partial" flag is what lets an absence claim escape
// a scope it never covered.

// structureSliceCount names one bounded slice and how much of it a view
// displayed. A bare "result: TRUNCATED" cannot be attributed to a specific
// list, so a model cannot tell whether the cut hid a count it already has.
type structureSliceCount struct {
	Label string
	Shown int
	Total int
}

// Cut reports that the view displayed fewer entries than the total it refers
// to. A view can also display more than the snapshot count (conventional
// entrypoints are discovered by the view, not the snapshot); that is not a cut
// and must never render as "2 of 0".
func (s structureSliceCount) Cut() bool {
	return s.Shown < s.Total
}

func writeStructureHeader(text *strings.Builder, status, view string, info ast.SnapshotInfo, resultTruncated bool, reason string, shown ...structureSliceCount) {
	// Provider attribution rides the first line so the collapsed transcript
	// row is truthful too, not only the expanded body.
	fmt.Fprintf(text, "status: %s · provider: native\n", status)
	fmt.Fprintf(text, "view: %s\n", view)
	fmt.Fprintf(text, "snapshot_id: %s\n", info.SnapshotID)
	fmt.Fprintf(text, "generation: %d\n", info.Generation)
	// graph_state is the snapshot's freshness, not a claim about structural
	// knowledge. Naming the scope of CURRENT stops "graph_state: CURRENT" from
	// reading as "the symbol graph is complete".
	if info.StructuralComplete {
		fmt.Fprintf(text, "graph_state: %s (snapshot freshness; structural graph is current)\n", info.State)
	} else {
		fmt.Fprintf(text, "graph_state: %s (snapshot freshness only; structural is not complete)\n", info.State)
	}
	fmt.Fprintf(text, "activation: %s\n", info.Activation)
	if info.Module != "" {
		fmt.Fprintf(text, "module: %s\n", info.Module)
	} else if info.ModuleAmbiguous {
		fmt.Fprintf(text, "module: AMBIGUOUS (sibling modules: %s)\n", strings.Join(info.ModuleCandidates, ", "))
		text.WriteString("module_resolution: each sibling module is parsed, but imports are not resolved across module boundaries\n")
	}
	// scope and inventory are independent dimensions that are easy to read as
	// a global verdict, so each names what it actually covers.
	fmt.Fprintf(text, "scope: %s (path inclusion)\n", completeLabel(info.ScopeComplete))
	if !info.ScopeComplete {
		// A bare count invites the reader to assume the gap is the file it
		// wants. Naming the excluded source files settles it: a generated
		// declaration is not a module the run should go looking for.
		fmt.Fprintf(text, "scope_gaps: %d excluded_roots, %d excluded_source_files%s\n",
			len(info.ExcludedRoots), info.ExcludedSourceFiles, excludedFileSuffix(info.ExcludedFiles))
	}
	fmt.Fprintf(text, "inventory: %s (file observation)\n", completeLabel(info.InventoryComplete))
	state := describeStructural(info)
	if state.Detail != "" {
		fmt.Fprintf(text, "structural: %s (%s)\n", state.Label, state.Detail)
	} else {
		fmt.Fprintf(text, "structural: %s\n", state.Label)
	}
	if state.Label != "COMPLETE" {
		// Missing adapter coverage is a property of this binary, never of the
		// reader's access. Stated together, the two facts that made a model
		// conclude "the file was excluded, so I could not read it" no longer
		// compose into that inference.
		text.WriteString("source_access: AVAILABLE (read, grep, and glob open these files; adapter coverage limits only the parsed structure)\n")
	}
	fmt.Fprintf(text, "adapters: %s\n", adapterSummary())
	fmt.Fprintf(text, "result: %s%s\n", resultLabel(resultTruncated), sliceSuffix(shown))
	if resultTruncated && reason != "" {
		fmt.Fprintf(text, "result_reason: %s\n", reason)
	}
	fmt.Fprintf(text, "parsed_files: %d pending_files: %d failed_files: %d\n",
		info.ParsedFiles, info.PendingFiles, info.FailedFiles)
	if info.ParseFailures > 0 {
		fmt.Fprintf(text, "parse_failures: %d\n", info.ParseFailures)
	}
	if len(info.Unsupported) > 0 {
		fmt.Fprintf(text, "unsupported_source: %s\n", unsupportedSummary(info.Unsupported))
	}
}

// adapterSummary names the syntax adapters compiled into this binary. Without
// it a symbol-free snapshot is unattributable: "no symbols" and "no adapter"
// would render identically.
//
// The identities are adapter names, matching `ohgo doctor`. Listing language
// aliases here made one adapter (tree-sitter-javascript) look like two and
// disagreed with the diagnostic that tells a user which build they have.
func adapterSummary() string {
	names := make([]string, 0)
	seen := map[string]bool{}
	for _, adapter := range ast.DefaultAdapters() {
		name := adapter.Name()
		if seen[name] {
			continue
		}
		seen[name] = true
		names = append(names, name)
	}
	sort.Strings(names)
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

// sliceSuffix renders the counts of every slice a view actually cut. Slices it
// displayed in full are omitted so the one count that matters is not buried.
func sliceSuffix(shown []structureSliceCount) string {
	parts := make([]string, 0, len(shown))
	for _, slice := range shown {
		if !slice.Cut() {
			continue
		}
		parts = append(parts, fmt.Sprintf("%s %d of %d", slice.Label, slice.Shown, slice.Total))
	}
	if len(parts) == 0 {
		return ""
	}
	return " (" + strings.Join(parts, "; ") + ")"
}

// unsupportedSummary renders the inventoried extensions that have no adapter.
func unsupportedSummary(items []ast.UnsupportedLanguage) string {
	parts := make([]string, 0, len(items))
	for _, item := range items {
		parts = append(parts, fmt.Sprintf("%s(%d)", item.Extension, item.Files))
	}
	return strings.Join(parts, ", ")
}

// sliceCountMaps projects the slice counts into the details shape.
func sliceCountMaps(shown []structureSliceCount) []map[string]any {
	out := make([]map[string]any, 0, len(shown))
	for _, slice := range shown {
		if !slice.Cut() {
			continue
		}
		out = append(out, map[string]any{
			"slice": slice.Label,
			"shown": slice.Shown,
			"total": slice.Total,
		})
	}
	return out
}

func completeLabel(complete bool) string {
	if complete {
		return "COMPLETE"
	}
	return "PARTIAL"
}

func resultLabel(truncated bool) string {
	if truncated {
		return "TRUNCATED"
	}
	return "COMPLETE"
}

// declarationCount renders a declaration total only when the snapshot could
// have observed it.
//
// A bare 0 from a snapshot that parsed nothing, or that has no adapter for the
// sources it inventoried, is indistinguishable from "this project declares
// none" — and that absence is exactly what the inventory cannot establish.
func declarationCount(value int, state structuralState) string {
	if value > 0 || state.Label == "COMPLETE" {
		return strconv.Itoa(value)
	}
	if state.Label == "UNSUPPORTED" {
		return "unobservable (no adapter)"
	}
	return "0 (source not parsed)"
}

// displayPackage renders a package name, or the ambiguity list.
func displayPackage(pkg ast.PackageInfo) string {
	if pkg.Name != "" {
		return pkg.Name
	}
	if len(pkg.Packages) > 0 {
		return strings.Join(pkg.Packages, "|")
	}
	return "?"
}

// snapshotMap projects the snapshot header into structured details.
func snapshotMap(info ast.SnapshotInfo) map[string]any {
	return map[string]any{
		"root":               info.Root,
		"module":             info.Module,
		"module_root":        info.ModuleRoot,
		"module_ambiguous":   info.ModuleAmbiguous,
		"module_candidates":  info.ModuleCandidates,
		"generation":         info.Generation,
		"snapshot_id":        info.SnapshotID,
		"source_fingerprint": info.SourceFingerprint,
		"scope_fingerprint":  info.ScopeFingerprint,
		"state":              string(info.State),
		"activation":         string(info.Activation),
		"built_at":           info.BuiltAt,
		"files":              info.Files,
		"go_files":           info.GoFiles,
		"source_files":       info.SourceFiles,
		"parsed_files":       info.ParsedFiles,
		"pending_files":      info.PendingFiles,
		"failed_files":       info.FailedFiles,
		"stale_files":        info.StaleFiles,
		"directories":        info.Directories,
		"packages":           info.Packages,
		"symbols":            info.Symbols,
		"references":         info.References,
		"calls":              info.Calls,
		"tests":              info.Tests,
		"test_files":         info.TestFiles,
		// verified_entrypoints is the adapter-proven count. The merged
		// discovered list lives beside the view, so this key must not be read
		// as the total number of entry coordinates.
		"verified_entrypoints":  info.Entrypoints,
		"configs":               info.Configs,
		"parse_failures":        info.ParseFailures,
		"partial":               info.Partial,
		"scope_complete":        info.ScopeComplete,
		"excluded_roots":        excludedRootMaps(info.ExcludedRoots),
		"excluded_source_files": info.ExcludedSourceFiles,
		"excluded_files":        excludedFileMaps(info.ExcludedFiles),
		"nested_projects":       projectBoundaryMaps(info.NestedProjects),
		"inventory_complete":    info.InventoryComplete,
		"structural_complete":   info.StructuralComplete,
		"languages":             languageMaps(info.Languages),
		"unsupported":           unsupportedMaps(info.Unsupported),
		"last_parsed_files":     info.LastParsedFiles,
		"last_reused_files":     info.LastReusedFiles,
		"last_resolution":       info.LastResolution,
	}
}

// languageSummary renders the compact language mix for a text result.
func languageSummary(languages []ast.LanguageCoverage) string {
	parts := make([]string, 0, len(languages))
	for _, language := range languages {
		parts = append(parts, fmt.Sprintf("%s=%s/%d", ast.DisplayLanguage(language.Language), language.Coverage, language.Files))
	}
	return strings.Join(parts, ", ")
}

func languageMaps(languages []ast.LanguageCoverage) []map[string]any {
	out := make([]map[string]any, 0, len(languages))
	for _, language := range languages {
		out = append(out, map[string]any{
			"language":  string(language.Language),
			"supported": language.Supported,
			"files":     language.Files,
			"parsed":    language.Parsed,
			"failed":    language.Failed,
			"pending":   language.Pending,
			"stale":     language.Stale,
			"symbols":   language.Symbols,
			"coverage":  language.Coverage,
		})
	}
	return out
}

func unsupportedMaps(items []ast.UnsupportedLanguage) []map[string]any {
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		out = append(out, map[string]any{
			"extension": item.Extension,
			"files":     item.Files,
		})
	}
	return out
}

func excludedRootMaps(items []ast.ExcludedRoot) []map[string]any {
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		out = append(out, map[string]any{
			"path":              item.Path,
			"reason":            item.Reason,
			"rule":              item.Rule,
			"nested_repository": item.NestedRepository,
			"markers":           append([]string(nil), item.Markers...),
			"languages":         languageStrings(item.Languages),
		})
	}
	return out
}

func excludedFileMaps(items []ast.ExcludedFile) []map[string]any {
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		out = append(out, map[string]any{"path": item.Path, "rule": item.Rule})
	}
	return out
}

func projectBoundaryMaps(items []ast.ProjectBoundary) []map[string]any {
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		out = append(out, map[string]any{
			"path":              item.Path,
			"included":          item.Included,
			"parent_scope_rule": item.ParentScopeRule,
			"reason":            item.Reason,
			"markers":           append([]string(nil), item.Markers...),
			"languages":         languageStrings(item.Languages),
		})
	}
	return out
}

func languageStrings(items []ast.Language) []string {
	out := make([]string, 0, len(items))
	for _, language := range items {
		out = append(out, string(language))
	}
	return out
}

func fileMaps(files []ast.FileInfo) []map[string]any {
	out := make([]map[string]any, 0, len(files))
	for _, file := range files {
		out = append(out, map[string]any{
			"path": file.Path, "dir": file.Dir, "package": file.Package,
			"language": file.Language, "adapter": file.Adapter, "kind": string(file.Kind),
			"test": file.Test, "state": string(file.State), "reason": file.Reason,
			"size": file.Size, "symbols": file.Symbols, "exports": file.Exports,
		})
	}
	return out
}

func topLevelMaps(entries []ast.TopLevelInfo) []map[string]any {
	out := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		row := map[string]any{"path": entry.Path}
		if entry.Files > 0 {
			row["files"] = entry.Files
		}
		if entry.Config != "" {
			row["config"] = entry.Config
		}
		out = append(out, row)
	}
	return out
}

func packageMaps(packages []ast.PackageInfo) []map[string]any {
	out := make([]map[string]any, 0, len(packages))
	for _, pkg := range packages {
		out = append(out, map[string]any{
			"dir": pkg.Dir, "name": pkg.Name, "packages": append([]string(nil), pkg.Packages...),
			"language": string(pkg.Language), "languages": append([]string(nil), pkg.Languages...),
			"files": pkg.Files, "test_files": pkg.TestFiles, "symbols": pkg.Symbols,
			"imports": pkg.Imports, "importers": pkg.Importers, "ambiguous": pkg.Ambiguous,
		})
	}
	return out
}

func entrypointMaps(entries []ast.Entrypoint) []map[string]any {
	out := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		out = append(out, map[string]any{
			"path": entry.Path, "package": entry.Package, "symbol": entry.Symbol,
			"qualified_name": entry.QualifiedName, "language": string(entry.Language),
			"native_kind": entry.NativeKind, "line": entry.Line, "end_line": entry.EndLine,
			"column": entry.Column, "verified": entry.Verified,
		})
	}
	return out
}

func configMaps(configs []ast.ConfigInfo) []map[string]any {
	out := make([]map[string]any, 0, len(configs))
	for _, config := range configs {
		out = append(out, map[string]any{"path": config.Path, "kind": config.Kind, "value": config.Value})
	}
	return out
}

func testMaps(tests []ast.TestInfo) []map[string]any {
	out := make([]map[string]any, 0, len(tests))
	for _, test := range tests {
		out = append(out, map[string]any{
			"path": test.Path, "package": test.Package, "symbol": test.Symbol,
			"qualified_name": test.QualifiedName, "language": string(test.Language),
			"framework": test.Framework, "kind": string(test.Kind),
			"line": test.Line, "end_line": test.EndLine,
		})
	}
	return out
}

func associationMaps(items []ast.TestAssociation) []map[string]any {
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		out = append(out, map[string]any{
			"test": map[string]any{
				"path": item.Test.Path, "package": item.Test.Package, "symbol": item.Test.Symbol,
				"qualified_name": item.Test.QualifiedName, "line": item.Test.Line, "end_line": item.Test.EndLine,
			},
			"relation": item.Relation, "path": item.Path, "line": item.Line,
			"column": item.Column, "call": item.Call,
		})
	}
	return out
}

func refTargetMaps(targets []ast.RefTarget) []map[string]any {
	out := make([]map[string]any, 0, len(targets))
	for _, target := range targets {
		out = append(out, map[string]any{
			"path": target.Path, "package": target.Package, "symbol": target.Symbol,
			"qualified_name": target.QualifiedName, "kind": string(target.Kind),
			"line": target.Line, "end_line": target.EndLine,
		})
	}
	return out
}

func referenceMaps(refs []ast.ReferenceSite) []map[string]any {
	out := make([]map[string]any, 0, len(refs))
	for _, ref := range refs {
		out = append(out, map[string]any{
			"path": ref.Path, "line": ref.Line, "column": ref.Column,
			"qualified": ref.Qualified, "call": ref.Call, "test": ref.Test,
		})
	}
	return out
}

func callEdgeMaps(edges []ast.CallEdge) []map[string]any {
	out := make([]map[string]any, 0, len(edges))
	for _, edge := range edges {
		out = append(out, map[string]any{
			"caller": map[string]any{
				"path": edge.Caller.Path, "package": edge.Caller.Package, "symbol": edge.Caller.Symbol,
				"qualified_name": edge.Caller.QualifiedName(), "line": edge.Caller.Line,
			},
			"callee": map[string]any{
				"path": edge.Callee.Path, "package": edge.Callee.Package, "symbol": edge.Callee.Symbol,
				"qualified_name": edge.Callee.QualifiedName(), "line": edge.Callee.Line,
			},
			"call_path": edge.CallPath, "call_line": edge.CallLine, "column": edge.Column,
			"certainty": string(edge.Certainty), "test": edge.Test, "in_closure": edge.InClosure,
		})
	}
	return out
}

func nodeMaps(nodes []ast.Node) []map[string]any {
	out := make([]map[string]any, 0, len(nodes))
	for _, node := range nodes {
		out = append(out, map[string]any{
			"id": node.ID, "kind": string(node.Kind), "name": node.Name,
			"qualified_name": node.Qualified, "native_kind": node.NativeKind,
			"language": string(node.Language), "exported": node.Exported,
			"path": node.Source.Path, "line": node.Source.StartLine,
		})
	}
	return out
}

func edgeMaps(edges []ast.Edge) []map[string]any {
	out := make([]map[string]any, 0, len(edges))
	for _, edge := range edges {
		out = append(out, map[string]any{
			"from": edge.From, "to": edge.To, "kind": string(edge.Kind),
			"certainty": edge.Certainty, "resolution": string(edge.Resolution),
			"language": string(edge.Language), "adapter": edge.Adapter,
			"path": edge.Source.Path, "line": edge.Source.StartLine, "column": edge.Source.StartCol,
		})
	}
	return out
}

func unknownMap(unknown ast.UnknownSummary) map[string]any {
	return map[string]any{
		"dot_import_files":          unknown.DotImportFiles,
		"ambiguous_uses":            unknown.AmbiguousUses,
		"unresolved_uses":           unknown.UnresolvedUses,
		"dynamic_calls":             unknown.DynamicCalls,
		"dynamic_calls_scope":       unknownScopeLabel(unknown.DynamicCallsRepositoryWide),
		"package_initializer_calls": unknown.PackageInitializerCalls,
		"generic_unresolved":        unknown.GenericUnresolved,
		"generic_ambiguous":         unknown.GenericAmbiguous,
		"unsupported_files":         unknown.UnsupportedFiles,
		"reasons":                   unknown.Reasons,
	}
}

// unknownScopeLabel names the population a dynamic-call disclosure counts.
// "repository" means the total unresolved call sites in the index, not calls
// bound to the queried target.
func unknownScopeLabel(repositoryWide bool) string {
	if repositoryWide {
		return "repository"
	}
	return "target"
}

// writeUnknownDynamicCalls renders the unresolved-call disclosure with its
// scope. A repository total printed as "dynamic_calls" read as a per-target
// count, which made two unrelated queries look like stale global statistics.
func writeUnknownDynamicCalls(text *strings.Builder, unknown ast.UnknownSummary) {
	if unknown.DynamicCalls <= 0 {
		return
	}
	if unknown.DynamicCallsRepositoryWide {
		fmt.Fprintf(text, "repository_dynamic_calls: %d\n", unknown.DynamicCalls)
		return
	}
	fmt.Fprintf(text, "dynamic_calls: %d\n", unknown.DynamicCalls)
}

// writeImpactUnknown renders the static blind spots beside the result.
func writeImpactUnknown(text *strings.Builder, unknown ast.UnknownSummary) {
	if unknown.DotImportFiles > 0 {
		fmt.Fprintf(text, "dot_import_files: %d\n", unknown.DotImportFiles)
	}
	if unknown.AmbiguousUses > 0 {
		fmt.Fprintf(text, "repository_ambiguous_uses: %d\n", unknown.AmbiguousUses)
	}
	if unknown.UnresolvedUses > 0 {
		fmt.Fprintf(text, "repository_unresolved_uses: %d\n", unknown.UnresolvedUses)
	}
	writeUnknownDynamicCalls(text, unknown)
}

// Normalized evidence coordinates for the shared evidence layer. The evidence
// model stays one model: each structural tool projects its rows into the same
// small coordinate shape instead of teaching cognition every result schema.
func overviewCoordinates(packages []ast.PackageInfo, entries []ast.Entrypoint) []map[string]any {
	out := packageCoordinates(packages)
	out = append(out, entrypointCoordinates(entries)...)
	return out
}

func fileCoordinates(files []ast.FileInfo) []map[string]any {
	out := make([]map[string]any, 0, len(files))
	for _, file := range files {
		out = append(out, map[string]any{
			"path": file.Path, "line": 1, "symbol": file.Path,
			"kind": string(file.Kind), "query": "file",
		})
	}
	return out
}

func packageCoordinates(packages []ast.PackageInfo) []map[string]any {
	out := make([]map[string]any, 0, len(packages))
	for _, pkg := range packages {
		out = append(out, map[string]any{
			"path": pkg.Dir, "line": 1, "symbol": displayPackage(pkg), "kind": "package",
		})
	}
	return out
}

func entrypointCoordinates(entries []ast.Entrypoint) []map[string]any {
	out := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		out = append(out, map[string]any{
			"path": entry.Path, "line": entry.Line, "column": entry.Column,
			"end_line": entry.EndLine, "symbol": entry.QualifiedName, "kind": "entrypoint",
		})
	}
	return out
}

func configCoordinates(configs []ast.ConfigInfo) []map[string]any {
	out := make([]map[string]any, 0, len(configs))
	for _, config := range configs {
		out = append(out, map[string]any{
			"path": config.Path, "line": 1, "symbol": config.Path, "kind": "config",
		})
	}
	return out
}

func testCoordinates(tests []ast.TestInfo, associations []ast.TestAssociation) []map[string]any {
	out := make([]map[string]any, 0, len(tests)+len(associations))
	for _, test := range tests {
		out = append(out, map[string]any{
			"path": test.Path, "line": test.Line, "end_line": test.EndLine,
			"symbol": test.QualifiedName, "kind": "test",
		})
	}
	for _, association := range associations {
		out = append(out, map[string]any{
			"path": association.Path, "line": association.Line, "column": association.Column,
			"symbol": association.Test.QualifiedName, "kind": "test_association",
		})
	}
	return out
}

func impactCoordinates(result ast.ImpactResult) []map[string]any {
	out := make([]map[string]any, 0)
	for _, target := range result.Targets {
		out = append(out, map[string]any{
			"path": target.Path, "line": target.Line, "end_line": target.EndLine,
			"symbol": target.QualifiedName, "kind": "impact_target",
		})
	}
	for _, ref := range result.References {
		out = append(out, map[string]any{
			"path": ref.Path, "line": ref.Line, "column": ref.Column,
			"symbol": "reference", "kind": "reference",
		})
	}
	for _, edge := range result.Callers {
		out = append(out, map[string]any{
			"path": edge.CallPath, "line": edge.CallLine, "column": edge.Column,
			"symbol": edge.Caller.QualifiedName(), "kind": "caller",
		})
	}
	for _, dir := range result.Importers {
		out = append(out, map[string]any{"path": dir, "line": 1, "symbol": dir, "kind": "importer"})
	}
	for _, association := range result.Tests {
		out = append(out, map[string]any{
			"path": association.Path, "line": association.Line,
			"symbol": association.Test.QualifiedName, "kind": "test_association",
		})
	}
	for _, edge := range result.Edges {
		if edge.Source.Path == "" {
			continue
		}
		out = append(out, map[string]any{
			"path": edge.Source.Path, "line": edge.Source.StartLine,
			"column": edge.Source.StartCol, "symbol": string(edge.Kind) + " " + edge.To,
			"kind": "structural_edge", "language": string(edge.Language),
			"resolution": string(edge.Resolution),
		})
	}
	return out
}
