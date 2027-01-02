package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/continuity/ledger"
	"github.com/PizenLabs/ohgo/internal/continuity/session"
	"github.com/PizenLabs/ohgo/internal/control/budget"
	"github.com/PizenLabs/ohgo/internal/control/cognition"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/execution/agenttx"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/intelligence/ast"
	gryintel "github.com/PizenLabs/ohgo/internal/intelligence/gry"
	"github.com/PizenLabs/ohgo/internal/intelligence/investigate"
	"github.com/PizenLabs/ohgo/internal/intelligence/semantic"
	"github.com/PizenLabs/ohgo/internal/intelligence/structural"
	"github.com/PizenLabs/ohgo/internal/project"
	"github.com/PizenLabs/ohgo/internal/prompt"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
	"github.com/PizenLabs/ohgo/internal/state"
)

// workspaceRootProvider returns the workspace root every capability must
// observe: the active transaction shadow when one is open, otherwise the host
// root. It is the single seam the native tools and optional external services
// share so a shadow never splits the candidate workspace.
func workspaceRootProvider(session *agenttx.Session, fallback string) func() string {
	return func() string {
		if session != nil {
			if active, ok := session.Active(); ok && active.ShadowRoot != "" {
				return active.ShadowRoot
			}
		}
		return fallback
	}
}

// buildTools assembles the tool set for a session.
//
// registry is needed because the task tool spawns sibling agents that must reach
// the same provider and credentials. Passing it in rather than reading it from a
// package-level value is what keeps a test able to point a subagent at a scripted
// server.
//
// maxDepth is how many levels of subagent may nest, counting this one. A value of
// 1 means the top-level agent may delegate but a subagent may not, which is the
// safe shape: delegation is useful, and an unbounded tree of agents each spending
// tokens is the failure mode a cap exists to prevent.
func buildTools(opts options, registry *ai.Registry) []agent.Tool {
	if opts.noTools {
		return nil
	}
	// One holder per tool set: the top-level loop and every spawner built here
	// must resolve the same current grant.
	opts.budget = opts.ensureBudget()
	// The wait tool observes the bash tool's job table, so both are built
	// from the same instance: two tables would let bash start jobs no wait
	// call could ever see.
	txSession := agenttx.NewSession(opts.root)
	effectiveRoot := workspaceRootProvider(txSession, opts.root)
	if opts.mcpRuntime != nil {
		opts.mcpRuntime.setRootProvider(effectiveRoot)
	}
	// One lease registry per tool set: the shell and the verify service path
	// share it, so a port leased by one capability is visible to the other
	// and a task/session cleanup releases both.
	leases := tools.NewRuntimeLeases()
	bash := tools.NewBashTool(opts.root)
	bash.Leases = leases
	bash.Transactions = txSession
	bash.SandboxIsolation = opts.settings.SandboxIsolation
	if cfg := agentTxConfig(opts.root, opts.settings); cfg.Enabled {
		bash.AgentTx = &cfg
		txSession.SetBoundaryConfig(&cfg)
	}
	if ref := strings.TrimSpace(opts.model.Ref()); ref != "" {
		bash.DelegationModel = ref
	}
	// A delegated child runs in a fresh process and cannot see the parent's
	// CLI flags. Propagate the parent's approval policy so a noninteractive
	// conductor child does not decline its own check/bash calls.
	if opts.autoApprove {
		bash.Env = append(bash.Env, "OHGO_AUTO_APPROVE=1")
	}
	if opts.adaptive {
		bash.Env = append(bash.Env, "OHGO_ADAPTIVE=1")
	}
	// A delegated child must resolve `ohgo` to this same binary. The running
	// file may be named ohgo-bench14, so a PATH directory entry for its own
	// directory is not enough: provide an `ohgo` shim inside the runtime state
	// directory and prepend that directory.
	if executable, err := os.Executable(); err == nil {
		if resolved, err := filepath.EvalSymlinks(executable); err == nil {
			executable = resolved
		}
		dir := filepath.Join(opts.root, ".ohgo", "bin")
		link := filepath.Join(dir, "ohgo")
		if err := os.MkdirAll(dir, 0o755); err == nil {
			_ = os.Remove(link)
			if err := os.Symlink(executable, link); err == nil {
				bash.Env = append(bash.Env, "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			}
		}
	}
	// One structural source serves both coordinate and relationship queries.
	// Constructing it does not parse the repository; the first structural
	// query does, and every later graph query reads that same snapshot. The
	// analysis cache is machine-scoped and optional: without a resolvable
	// state directory the engine still analyses, just without warm reuse.
	structuralCache := ""
	if dir, err := state.Path("cache", "structural"); err == nil {
		structuralCache = dir
	}
	structural := tools.NewStructuralSourceWithOptions(opts.root, tools.StructuralSourceOptions{
		AnalysisCacheDir: structuralCache,
	})
	// The retrieval index is its own bounded cache entry: term postings are not
	// analysis results, and sharing the structural cache directory would mix
	// two schemas.
	retrievalCache := ""
	if dir, err := state.Path("cache", "retrieval"); err == nil {
		retrievalCache = dir
	}
	// One retrieval workspace serves both the retrieve tool and the
	// investigation orchestrator: a second index over the same tree would be
	// duplicated work and duplicated staleness.
	retrieve := tools.NewRetrieveTool(structural, retrievalCache)
	// Semantic intelligence is composed lazily: no language server starts at
	// Ohgo startup, and a machine without gopls simply reports the provider as
	// unavailable rather than pretending it looked.
	gryProvider := gryintel.New(gryintel.FromEnv(opts.root))
	gryProvider.SetRootProvider(effectiveRoot)
	investigation := investigate.New(
		&investigate.StructuralRouter{
			// The native engine is the default and the fallback. The external
			// adapter answers only the structural questions where a repository
			// graph is materially better; it cannot authorize, mutate, or
			// complete anything.
			Native: &investigate.StructuralProvider{
				Source: sourceFor(structural),
				Cache:  structuralCacheFor(structural),
				Root:   opts.root,
			},
			External: gryProvider,
		},
		&investigate.RetrievalProvider{Workspace: retrieve.Workspace(), Source: sourceFor(structural), Root: opts.root},
		semanticProviderWithRootProvider(opts.root, structural, nil, filepath.WalkDir, effectiveRoot),
	)
	verifyTool := tools.NewVerifyTool(opts.root)
	verifyTool.Leases = leases
	toolSet := []agent.Tool{
		tools.NewReadTool(opts.root),
		tools.NewWriteTool(opts.root),
		tools.NewEditTool(opts.root),
		tools.NewDeleteTool(opts.root),
		bash,
		tools.NewWaitTool(bash.Jobs()),
		verifyTool,
		tools.NewTargetsTool(opts.root),
		tools.NewCheckTool(structural),
		tools.NewGlobTool(opts.root),
		tools.NewGrepTool(opts.root),
		tools.NewLsTool(opts.root),
		tools.NewSymbolsToolWithSource(structural),
		tools.NewGraphTool(structural),
		tools.NewRefsTool(structural),
		tools.NewStructureTool(structural),
		retrieve,
		tools.NewInvestigateTool(opts.root, investigation, investigate.Budget{}),
		tools.NewConcludeTool(),
		tools.NewPrepareAnswerTool(),
		tools.NewWebFetchTool(),
		tools.NewTodoTool(),
	}
	if opts.usage != nil {
		// The chart capability reads the same measured ledger /usage reads.
		// It is added only where a session ledger exists, so a tool that
		// could not produce a truthful chart is never advertised.
		toolSet = append(toolSet, tools.NewRenderChartTool(newUsageChartProvider(opts.usage)))
	}
	toolSet = append(toolSet, externalTools(opts.settings, opts.root, opts.mcpRuntime, effectiveRoot)...)
	attachWorkspaceTransactions(toolSet, txSession)
	installAgentTxPendingProbe(toolSet, &opts)

	// The task tool is added last and gets a spawner that stands up a sibling
	// with the same capabilities. It is omitted entirely for a read-only
	// session, where there would be nothing worth delegating.
	if opts.maxDepth > 1 {
		spawner := newSubagentSpawner(opts, registry, toolSet)
		toolSet = append(toolSet, tools.NewTaskTool(spawner, 0, opts.maxDepth, buildSubagentPrompt()))
	}
	return toolSet
}

// toolSetTransactionSession returns the shared optional transaction session
// attached to the built tools, when any.
func toolSetTransactionSession(toolSet []agent.Tool) *agenttx.Session {
	for _, tool := range toolSet {
		if bash, ok := tool.(*tools.BashTool); ok {
			return bash.Transactions
		}
	}
	return nil
}

// attachWorkspaceTransactions gives every workspace-reading or -mutating tool
// the one shared optional transaction session. A tool that reads or writes
// through the host root while a transaction shadow exists would split the
// workspace across two candidate states.
func attachWorkspaceTransactions(toolSet []agent.Tool, session *agenttx.Session) {
	if session == nil {
		return
	}
	for _, tool := range toolSet {
		switch typed := tool.(type) {
		case *tools.BashTool:
			typed.Transactions = session
		case *tools.ReadTool:
			typed.Transactions = session
		case *tools.WriteTool:
			typed.Transactions = session
		case *tools.EditTool:
			typed.Transactions = session
		case *tools.DeleteTool:
			typed.Transactions = session
		case *tools.GrepTool:
			typed.Transactions = session
		case *tools.GlobTool:
			typed.Transactions = session
		case *tools.LsTool:
			typed.Transactions = session
		case *tools.CheckTool:
			typed.Transactions = session
			if typed.Source != nil {
				typed.Source.SetTransactions(session)
			}
		case *tools.SymbolsTool:
			if typed.Source() != nil {
				typed.Source().SetTransactions(session)
			}
		case *tools.GraphTool:
			if typed.Source() != nil {
				typed.Source().SetTransactions(session)
			}
		case *tools.RefsTool:
			if typed.Source() != nil {
				typed.Source().SetTransactions(session)
			}
		case *tools.StructureTool:
			if typed.Source() != nil {
				typed.Source().SetTransactions(session)
			}
		case *tools.RetrieveTool:
			typed.SetTransactions(session)
		case *tools.VerifyTool:
			typed.Transactions = session
		}
	}
}

// buildSubagentPrompt renders the role prompt and assignment a subagent is
// given.
//
// The text lives in the prompt package; this deployment chooses the block
// shape and caches the role prefix so repeated reads in a child conversation
// reuse it.
func buildSubagentPrompt() tools.SystemBuilder {
	return func(mode tools.TaskMode, task string) []ai.SystemPromptBlock {
		return []ai.SystemPromptBlock{
			{Text: prompt.SubagentSystem(string(mode)), Cache: true},
			{Text: "Your assignment:\n" + task},
		}
	}
}

// sourceFor returns the structural source's inventory seam.
func sourceFor(source *tools.StructuralSource) *astIndexSource {
	return &astIndexSource{source: source}
}

type astIndexSource struct{ source *tools.StructuralSource }

// WorkspaceRoot reports the effective workspace the source reads, so
// investigation evidence names the transaction shadow when one is active.
func (s *astIndexSource) WorkspaceRoot() string {
	if s == nil || s.source == nil {
		return ""
	}
	return s.source.EffectiveRoot()
}

func (s *astIndexSource) Inventory(ctx context.Context, query ast.InventoryQuery) (ast.Inventory, error) {
	index, err := s.source.Index()
	if err != nil {
		return ast.Inventory{}, err
	}
	return index.Inventory(ctx, query)
}

func (s *astIndexSource) Dependencies(ctx context.Context, query ast.DependencyQuery) (ast.DependencyResult, error) {
	index, err := s.source.Index()
	if err != nil {
		return ast.DependencyResult{}, err
	}
	return index.Dependencies(ctx, query)
}

func structuralCacheFor(source *tools.StructuralSource) structural.Cache {
	if dir := source.AnalysisCacheDir(); dir != "" {
		return structural.NewFileCache(dir)
	}
	return nil
}

// semanticProvider configures the discovered language servers. Starting is
// lazy: a machine with no server reports semantic evidence unavailable, and a
// machine with several starts only the one the request selects.
//
// Root discovery is lazy too. Resolving each server's project root walks the
// workspace, and doing that during composition made a large checkout (a Rust
// project with a built target/ directory, for example) pay one full scan per
// installed language server before the first prompt. Discovery here only
// performs PATH lookups; the first semantic request resolves every root once.
func semanticProvider(root string, source *tools.StructuralSource, lookPath lookPathFunc) *investigate.SemanticProvider {
	return semanticProviderWithWalk(root, source, lookPath, filepath.WalkDir)
}

// semanticProviderWithWalk is semanticProvider with the workspace walk injected
// so a test can prove composition does not scan the tree.
func semanticProviderWithWalk(root string, source *tools.StructuralSource, lookPath lookPathFunc, walk projectWalkFunc) *investigate.SemanticProvider {
	return semanticProviderWithRootProvider(root, source, lookPath, walk, nil)
}

// semanticProviderWithRootProvider allows the provider to follow an effective
// workspace root that changes between semantic steps (an active transaction
// shadow). Project roots are resolved per root and cached separately so a host
// scan is never reused for staged bytes.
func semanticProviderWithRootProvider(root string, source *tools.StructuralSource, lookPath lookPathFunc, walk projectWalkFunc, rootProvider func() string) *investigate.SemanticProvider {
	commands := languageServerCommands(lookPath)
	if len(commands) == 0 {
		return &investigate.SemanticProvider{}
	}
	var (
		mu    sync.Mutex
		cache = map[string][]semantic.Spec{}
	)
	resolve := func() []semantic.Spec {
		current := root
		if rootProvider != nil {
			if effective := strings.TrimSpace(rootProvider()); effective != "" {
				current = effective
			}
		}
		mu.Lock()
		defer mu.Unlock()
		if specs, ok := cache[current]; ok {
			return specs
		}
		specs := resolveProjectRoots(current, commands, walk)
		cache[current] = specs
		return specs
	}
	return &investigate.SemanticProvider{
		Root:         root,
		RootProvider: rootProvider,
		// A symbol-only request has no path to derive a language from. The
		// workspace's dominant supported language is the deterministic
		// fallback; it is computed lazily so startup pays nothing.
		DefaultLanguage: func() string { return dominantLanguage(source) },
		SnapshotID:      func() string { return structuralSnapshotID(source) },
		Start: func(context.Context) (*semantic.Manager, error) {
			current := root
			if rootProvider != nil {
				if effective := strings.TrimSpace(rootProvider()); effective != "" {
					current = effective
				}
			}
			resolved := resolve()
			manager := semantic.NewManager(current, resolved, len(resolved))
			if rootProvider != nil {
				manager.SetRootProvider(rootProvider)
			}
			return manager, nil
		},
	}
}

type spawnFunc func(ctx context.Context, spec agent.SubagentSpec) (agent.SubagentResult, error)

func (f spawnFunc) Spawn(ctx context.Context, spec agent.SubagentSpec) (agent.SubagentResult, error) {
	return f(ctx, spec)
}

// newSubagentSpawner builds the Spawner the task tool uses.
//
// It closes over the registry and the parent's tool set so a subagent reaches
// the same provider and has the same capabilities. The depth bound is enforced
// structurally: a subagent at the cap is given no task tool at all, so it cannot
// delegate however it is prompted. That is a property of the construction rather
// than a rule checked at call time, which is the difference between a bound and
// a request.
func newSubagentSpawner(opts options, registry *ai.Registry, parentTools []agent.Tool) tools.Spawner {
	return spawnFunc(func(ctx context.Context, spec agent.SubagentSpec) (agent.SubagentResult, error) {
		mode, _ := tools.ParseTaskMode(spec.Mode)
		if mode.ReadOnly() {
			// The task tool already forces this; repeating it at the spawner
			// keeps a direct caller of the spawner from getting a writable
			// child under a read-only mode label.
			spec.ReadOnly = true
		}
		childModel, err := subagentModelFor(opts, registry, mode)
		if err != nil {
			return agent.SubagentResult{}, err
		}
		childMaxTokens := opts.maxTokens
		if childModel.Ref() != opts.model.Ref() {
			childMaxTokens = resolveMaxTokens(opts.settings, childModel)
		}
		// A child must never run with a nil authorizer. Production installs one
		// before building tools; this fallback keeps a direct caller (a test or
		// an embedding host) fail-closed instead of silently admitting every
		// call through the legacy path.
		gate := opts.security
		if gate == nil {
			gate = opts.newSecurityGate(nil)
		}
		// A writable child gets the same bounded contract and pre-run target
		// evidence as the top-level turn. A read-only child is not asked to
		// prove a mutation it was forbidden to make.
		intent := workspace.BuildIntentContract(spec.Task)
		if spec.Contract != nil {
			intent = *spec.Contract
		}
		if !spec.ReadOnly {
			resolver := structuralResolver(parentTools)
			spec.Contract = &intent
			spec.Resolver = resolver
			if intent.Kind == workspace.ObjectiveMutation {
				spec.Snapshot = agent.CaptureTargetsContext(ctx, opts.root, intent, resolver)
			}
		}
		// A child gets its own shape and evidence, derived from the assignment
		// rather than inherited from the parent conversation. The projection
		// narrows the child's context and action surface; the inherited
		// security gate remains the only authority.
		authority := "ask"
		if !spec.ReadOnly {
			authority = opts.authority().String()
		}
		facts := cognition.ProbeFacts(opts.root)
		// The same phase projection the top-level paths use: an assignment the
		// child's authority cannot perform is judged by the informational phase
		// it can produce. Without this the child's shape would claim a mutation
		// under a read-only authority, which no other host does.
		shapeIntent, phaseDeferred := intent, false
		if parsed, err := workspace.Parse(authority); err == nil {
			if phase, deferred := workspace.PhaseContract(intent, parsed); deferred {
				shapeIntent, phaseDeferred = phase, true
			}
		}
		shape := cognition.BuildShape(shapeIntent, cognition.ShapeParams{
			Authority: authority,
			Intent:    "execute",
			Phase:     phaseDeferred,
			Facts:     facts,
			Snapshot:  spec.Snapshot,
		})
		childProjector := cognition.NewProjector(shape, cognition.NewEvidenceState(), facts)
		childProjector.Options = projectorOptions(childModel, opts.settings.VerificationBoundaryTurns)
		spec.Project = childProjector.Project
		var lastReport agent.ProjectionReport
		haveReport := false
		spec.OnProjection = func(report agent.ProjectionReport) {
			lastReport = report
			haveReport = true
			if contextAuditEnabled() {
				_, _ = fmt.Fprintln(os.Stderr, "[ohgo context/subagent]\n"+cognition.RenderAudit(report))
			}
		}
		spec.CompletionReview = func() string {
			if !haveReport {
				return ""
			}
			return lastReport.EvidenceReview()
		}
		childTools := childToolSet(opts, registry, parentTools, spec.Depth)
		if spec.ReadOnly {
			// A read-only request must actually restrict the child. Filtering
			// here, before RunSubagent's fail-closed validation, is what turns
			// the caller's intent into a child that cannot write. Refusing the
			// whole delegation instead would make the documented `readOnly`
			// option unusable.
			childTools = readOnlyToolSet(childTools)
		}
		parent := agent.Config{
			Model:                           childModel,
			Stream:                          registry.StreamFn(),
			Tools:                           childTools,
			MaxTokens:                       childMaxTokens,
			Budget:                          opts.ensureBudget().Get(),
			Reasoning:                       opts.reasoning,
			Admit:                           opts.admit(),
			Authorize:                       gate,
			SecretPolicy:                    secretPolicyFromSettings(opts.settings),
			NoProgressRequest:               prompt.NoProgressRequest,
			AnswerRequest:                   prompt.AnswerRequest,
			AnswerPlanRequest:               prompt.AnswerPlanRequest,
			AnswerPlanEvidenceRequest:       prompt.AnswerPlanEvidenceRequest,
			AnswerPlanLedgerRequest:         prompt.AnswerPlanLedgerRequest,
			ExecutionRecoveryRequest:        prompt.ExecutionRecoveryRequest,
			ProtocolRecoveryRequest:         prompt.ProtocolRecoveryRequest,
			ToolArgumentRecoveryRequest:     prompt.ToolArgumentRecoveryRequest,
			ToolArgumentOutputLimitRequest:  prompt.ToolArgumentOutputLimitRequest,
			ToolArgumentLimitRequest:        prompt.ToolArgumentLimitRequest,
			ToolEnvelopeFragmentRequest:     prompt.ToolEnvelopeFragmentRequest,
			OutputRecoveryRequest:           prompt.OutputRecoveryRequest,
			RepairRequest:                   prompt.ClaimRepairRequest,
			ConformanceRevisionRequest:      prompt.ConformanceRevisionRequest,
			VerificationContinuationRequest: prompt.VerificationContinuationRequest,
			TestCheckContinuationRequest:    prompt.TestCheckContinuationRequest,
			ProseActionRequest:              prompt.ProseActionRequest,
			MutationContinuationRequest:     prompt.MutationContinuationRequest,
			CorrectionAnswerRequest:         prompt.CorrectionAnswerRequest,
			Compaction:                      compactionFromSettings(opts.settings),
			Summarize:                       newSummarizer(registry.StreamFn(), childModel, opts.budget),
			// The spawner is a separate parent config from the top-level loop,
			// so every bound the user set must be copied here too. Omitting the
			// deadline would make the D-2 inheritance fix vacuous in production.
			Deadline: opts.deadline,
			MaxTurns: opts.maxTurns,
		}
		return agent.RunSubagent(ctx, parent, spec)
	})
}

// subagentModelFor selects the model for one delegated child.
//
// General delegation inherits the parent's session model. The read-only
// specialized modes use the research role only when the user explicitly bound
// a model to that role; otherwise they inherit the parent model, so enabling
// delegation never silently switches a model. Resolution uses the same live
// resolver as the rest of the host, so a configured endpoint works here too.
func subagentModelFor(opts options, registry *ai.Registry, mode tools.TaskMode) (ai.Model, error) {
	if mode == tools.TaskModeGeneral || !mode.ReadOnly() {
		return opts.model, nil
	}
	profile, ok := opts.settings.Roles[string(config.RoleResearch)]
	ref := strings.TrimSpace(profile.Model)
	if !ok || ref == "" || ref == opts.model.Ref() {
		return opts.model, nil
	}
	resolve := catalog.Resolve
	if registry != nil {
		resolve = dynamicResolver(context.Background(), registry)
	}
	model, err := resolve(ref)
	if err != nil {
		return ai.Model{}, fmt.Errorf("task: resolve %s model %q: %w", config.RoleResearch, ref, err)
	}
	return model, nil
}

// readOnlyToolSet keeps only tools that cannot change the workspace.
//
// The test names come from agent.ReadOnlyToolNames, the same set the executor
// uses to assert a child is read-only; duplicating that knowledge here would
// let the two drift.
func readOnlyToolSet(tools []agent.Tool) []agent.Tool {
	out := make([]agent.Tool, 0, len(tools))
	for _, tool := range tools {
		if agent.ReadOnlyToolNames[tool.Name()] {
			out = append(out, tool)
		}
	}
	return out
}

// offeredToolSet keeps the tools whose declared capability the authority
// admits.
//
// It is the measurement counterpart of the projection's narrowing: the fixed
// cost of a schema the workspace withholds must not be charged to a request
// that never carries it. Argument-dependent capabilities still pass through the
// live gate, so this filters what is measured, never what is authorized.
func offeredToolSet(tools []agent.Tool, ws workspace.Workspace) []agent.Tool {
	out := make([]agent.Tool, 0, len(tools))
	for _, tool := range tools {
		if err := workspace.Admit(ws, workspace.OperationForTier(tool.Approval().Tier)); err != nil {
			continue
		}
		out = append(out, tool)
	}
	if len(out) == 0 {
		// An unknown authority admits nothing; measure the full set rather
		// than report a request with no tools. The gate still refuses every
		// call, so this understates cost at worst, never authority.
		return nil
	}
	return out
}

// childToolSet builds the tools a subagent at depth receives.
//
// It is a pure function so the depth bound is testable directly, without having
// to drive a whole model exchange to observe what a child was given.
//
// The task tool is omitted when the child sits at the cap. A bound checked at
// call time instead would be a rule someone can bypass; one baked into the tool
// set cannot be. Below the cap the task tool must carry a real spawner: a
// nil spawner would offer the child a tool that can only fail.
func childToolSet(opts options, registry *ai.Registry, parentTools []agent.Tool, depth int) []agent.Tool {
	if depth+1 >= opts.maxDepth {
		return parentTools
	}
	out := make([]agent.Tool, 0, len(parentTools)+1)
	out = append(out, parentTools...)
	return append(out, tools.NewTaskTool(
		newSubagentSpawner(opts, registry, parentTools), depth, opts.maxDepth, buildSubagentPrompt()))
}

// buildLoop constructs the agent loop for a session.
func buildLoop(opts options, registry *ai.Registry, out io.Writer, store *session.Store, sess *session.Session, approve func(ai.ToolCall, agent.Approval) (bool, string)) (*agent.Loop, error) {
	// Pin one holder before building the tools, so the loop and the spawner
	// it creates cannot each derive a different root grant.
	opts.budget = opts.ensureBudget()
	// The security boundary is built before the tools so the subagent spawner
	// can inherit the same gate: a delegated child must cross the same
	// boundary as its parent, not a fresh one.
	if approve == nil && !opts.autoApprove {
		approve = func(call ai.ToolCall, approval agent.Approval) (bool, string) {
			return approveToolCall(out, opts, call, approval)
		}
	}
	if opts.security == nil {
		opts.security = opts.newSecurityGate(approve)
	} else if approve != nil {
		opts.security.SetAsk(approve)
	}
	if sess != nil {
		opts.security.SetSession(fmt.Sprintf("%d", sess.ID))
	}
	// The ledger is project-scoped and fail-soft: a session without a writable
	// `.ohgo` directory still executes, it just leaves no per-action trail.
	if ledgerStore, err := ledger.Open(filepath.Join(opts.root, ".ohgo", ledger.FileName)); err == nil {
		opts.security.SetLedger(ledgerStore)
	}

	toolSet := buildTools(opts, registry)
	installAgentTxPendingProbe(toolSet, &opts)
	if session := toolSetTransactionSession(toolSet); session != nil && opts.security != nil {
		opts.security.SetPreviewRoot(func() string {
			if active, ok := session.Active(); ok && active.ShadowRoot != "" {
				return active.ShadowRoot
			}
			return ""
		})
	}
	if len(opts.benchmarkTools) > 0 {
		filtered := toolSet[:0]
		for _, tool := range toolSet {
			if opts.benchmarkTools[tool.Name()] {
				filtered = append(filtered, tool)
			}
		}
		toolSet = filtered
	}
	// An empty set is deliberate for --no-tools; the loop answers without
	// capabilities. A benchmark filter that selects nothing is still valid.

	// The artifact tool is added only when there is somewhere to record to.
	// Its authority is the workspace's: a FUZZ session can file a Finding but
	// not author a Change, which is what makes the handoff contract real
	// rather than a convention (§23, §27). The source reads the live gate on
	// every call, so an automatic BUILD ↔ FUZZ switch applies to the tool set
	// the loop already holds instead of leaving it attributed to the workspace
	// active at construction.
	var artifactTool *tools.ArtifactTool
	if store != nil && (sess != nil || opts.sessionID != nil) {
		// The evidence source is the loop's own observed checks, so it is
		// wired after the loop exists (below). A nil source disables the gate,
		// which is strictly weaker than the production predicate and never a
		// false acceptance. The session id is read at call time: the onboarding
		// wizard constructs tools before the session exists, and /sessions can
		// move the conversation without rebuilding the loop.
		staticSessionID := int64(0)
		if sess != nil {
			staticSessionID = sess.ID
		}
		artifactTool = tools.NewArtifactTool(func(a workspace.Artifact) error {
			sessionID := staticSessionID
			if opts.sessionID != nil {
				sessionID = opts.sessionID.Load()
			}
			if sessionID == 0 {
				return errors.New("no active session for artifact recording")
			}
			return store.SaveArtifact(sessionID, a)
		}, opts.authority)
		toolSet = append(toolSet, artifactTool)
	}

	// The workspace contract is composed into the prompt on every request
	// rather than at construction, so a workspace switch is reflected
	// immediately. It explains the mode; it is not the enforcement boundary.
	// The project context and card are read once because they are session-start
	// orientation, not per-request state; the card carries its own freshness and
	// is never evidence of behavior.
	projectContext := prompt.ProjectContext(opts.root)
	projectCard := ""
	if !opts.benchmarkNoProjectCard {
		projectCard = prompt.ProjectCardContext(project.LoadCard(opts.root))
	}
	systemPrompt := func() []ai.SystemPromptBlock {
		if len(opts.benchmarkSystem) > 0 {
			return opts.benchmarkSystem
		}
		var parts []string
		if opts.delegated {
			parts = append(parts, prompt.DelegatedExecutorContract())
		}
		if contract := prompt.WorkspaceContract(opts.authority().String()); contract != "" {
			parts = append(parts, contract)
		}
		if projectCard != "" {
			parts = append(parts, projectCard)
		}
		if projectContext != "" {
			parts = append(parts, projectContext)
		}
		if opts.settings.SystemPrompt != "" {
			parts = append(parts, opts.settings.SystemPrompt)
		}
		return promptBlocks(opts, strings.Join(parts, "\n\n"))
	}

	var onTurn func(agent.Turn)
	if store != nil && sess != nil {
		onTurn = func(turn agent.Turn) {
			printTurn(out, turn)
			persistTurn(store, *sess, turn)
			opts.security.RecordTurn(turn)
		}
	} else {
		onTurn = func(turn agent.Turn) {
			printTurn(out, turn)
			opts.security.RecordTurn(turn)
		}
	}

	// One recall archive serves the loop's compaction and the recall tool, so an
	// id a compaction writes always resolves to the text it replaced.
	recall := agent.NewRecallStore()
	if len(opts.benchmarkTools) == 0 || opts.benchmarkTools["recall"] {
		toolSet = append(toolSet, tools.NewRecallTool(recall))
	}

	loop, err := agent.New(agent.Config{
		Model:       opts.model,
		AdaptWindow: catalog.ExpandLocalContext,
		ActiveTools: func() []agent.Tool {
			// The preflight measures what this authority can send. ASK never
			// carries a mutation schema and FUZZ carries no write schema, so
			// counting one would report a request the provider does not
			// receive.
			return offeredToolSet(toolSet, opts.authority())
		},
		Stream:                          registry.StreamFn(),
		SystemFn:                        systemPrompt,
		ChatSystem:                      prompt.ChatBlocks(),
		Tools:                           toolSet,
		NoProgressRequest:               prompt.NoProgressRequest,
		AnswerRequest:                   prompt.AnswerRequest,
		ExecutionRecoveryRequest:        prompt.ExecutionRecoveryRequest,
		ProtocolRecoveryRequest:         prompt.ProtocolRecoveryRequest,
		ToolArgumentRecoveryRequest:     prompt.ToolArgumentRecoveryRequest,
		ToolArgumentOutputLimitRequest:  prompt.ToolArgumentOutputLimitRequest,
		ToolArgumentLimitRequest:        prompt.ToolArgumentLimitRequest,
		ToolEnvelopeFragmentRequest:     prompt.ToolEnvelopeFragmentRequest,
		OutputRecoveryRequest:           prompt.OutputRecoveryRequest,
		CompletionReviewRequest:         prompt.CompletionReviewRequest,
		RepairRequest:                   prompt.ClaimRepairRequest,
		ConformanceRevisionRequest:      prompt.ConformanceRevisionRequest,
		VerificationContinuationRequest: prompt.VerificationContinuationRequest,
		TestCheckContinuationRequest:    prompt.TestCheckContinuationRequest,
		ProseActionRequest:              prompt.ProseActionRequest,
		MutationContinuationRequest:     prompt.MutationContinuationRequest,
		CorrectionAnswerRequest:         prompt.CorrectionAnswerRequest,
		AnswerPlanRequest:               prompt.AnswerPlanRequest,
		AnswerPlanEvidenceRequest:       prompt.AnswerPlanEvidenceRequest,
		AnswerPlanLedgerRequest:         prompt.AnswerPlanLedgerRequest,
		MaxTokens:                       opts.maxTokens,
		Budget:                          opts.budget.Get(),
		Deadline:                        opts.deadline,
		MaxTurns:                        opts.maxTurns,
		Reasoning:                       opts.reasoning,
		ReasoningEffort:                 opts.effort,
		SessionID:                       sessionProviderID(sess),
		OnTurn:                          onTurn,
		// The security boundary replaces the legacy admit/approve pair. The
		// gate performs the authority check, the policy decision, and (for an
		// APPROVE) the human approval, so there is exactly one path to
		// execution.
		Authorize:    opts.security,
		SecretPolicy: secretPolicyFromSettings(opts.settings),
		Compaction:   compactionFromSettings(opts.settings),
		Summarize:    newSummarizer(registry.StreamFn(), opts.model, opts.budget),
		Recall:       recall,
		OnCompact: func(result agent.CompactResult) {
			_, _ = fmt.Fprintf(out, "[compacted %s: %d -> %d tokens; %d retained]\n",
				result.Mode, result.BeforeTokens, result.AfterTokens, result.Retained)
		},
	})
	if err != nil {
		return nil, err
	}
	if artifactTool != nil {
		// A verification artifact must reference a check the loop actually
		// observed after the last definite change. Without this wiring the
		// tool can only enforce the workspace-kind boundary, and a model that
		// pipes its check into `tail` could leave a durable "verified" record
		// that the completion evidence contradicts.
		artifactTool.SetVerificationSource(loop.VerificationObserved)
	}
	return loop, nil
}

// sessionProviderID names one session to a provider that uses a stable
// conversation identity for routing and prompt-cache affinity. It is empty
// when no session exists; providers then fall back to their own stable ID.
func sessionProviderID(sess *session.Session) string {
	if sess == nil || sess.ID == 0 {
		return ""
	}
	return fmt.Sprintf("ses_ohgo_%d", sess.ID)
}

// compactionFromSettings translates configured values into loop settings.
//
// The percentage default lives here rather than in config so that a config
// file that omits the field entirely still gets a sane trigger.
func compactionFromSettings(settings config.Settings) agent.Compaction {
	c := agent.DefaultCompaction()
	if settings.Compaction == nil {
		return c
	}
	if settings.Compaction.Enabled != nil {
		c.Enabled = *settings.Compaction.Enabled
	}
	if settings.Compaction.Strategy != "" {
		c.Strategy = agent.CompactionStrategy(settings.Compaction.Strategy)
	}
	if settings.Compaction.KeepRecent != nil {
		c.KeepRecent = *settings.Compaction.KeepRecent
	}
	if settings.Compaction.ThresholdPercent != nil {
		c.ThresholdPercent = *settings.Compaction.ThresholdPercent
	}
	if settings.Compaction.MaxContextTokens != nil {
		c.MaxContextTokens = *settings.Compaction.MaxContextTokens
	}
	if settings.Compaction.KeepRecentToolResults != nil {
		c.KeepRecentToolResults = *settings.Compaction.KeepRecentToolResults
	}
	if settings.Compaction.ExpectedOutputTokens != nil {
		c.ExpectedOutputTokens = *settings.Compaction.ExpectedOutputTokens
	}
	if settings.Compaction.SafetyMarginPercent != nil {
		c.SafetyMarginPercent = *settings.Compaction.SafetyMarginPercent
	}
	if settings.Compaction.MonitorPercent != nil {
		c.MonitorPercent = *settings.Compaction.MonitorPercent
	}
	if settings.Compaction.PreparePercent != nil {
		c.PreparePercent = *settings.Compaction.PreparePercent
	}
	if settings.Compaction.MaxAttempts != nil {
		c.MaxAttempts = *settings.Compaction.MaxAttempts
	}
	return c
}

// admitFor builds the loop's runtime authority gate for a workspace.
//
// It is the one place the workspace policy is bound to the loop, shared by the
// top level and by subagents: a delegated child must inherit the parent's
// authority, or delegation would be a way around the boundary (§7, §37).
func admitFor(ws workspace.Workspace) func(ai.ToolCall, agent.Tool) (bool, string) {
	authority := workspace.Authority{Workspace: ws}
	return func(call ai.ToolCall, tool agent.Tool) (bool, string) {
		if err := authority.Admit(tool, call.Arguments); err != nil {
			return false, err.Error()
		}
		return true, ""
	}
}

// admit returns the loop's runtime gate, resolving the authority at call time.
//
// It is admitFor against the live options rather than a captured workspace, so
// an explicit workspace switch moves authority without rebuilding the loop. A
// test that builds options without a gate falls back to the resolved workspace.
func (o options) admit() func(ai.ToolCall, agent.Tool) (bool, string) {
	if o.gate != nil {
		return o.gate.Admit
	}
	return admitFor(o.authority())
}

// newSummarizer builds the compaction summarizer over a transport.
//
// The stream is a parameter rather than a registry so a test can substitute a
// stub and assert on the request the summarizer actually sends. A copy of this
// body in a test would let the test pass while the production path rots.
//
// It runs a second request against the same provider, which costs tokens but
// is the only honest way to summarise without a local model. The small output
// budget keeps that cost bounded.
func newSummarizer(stream ai.StreamFn, model ai.Model, holders ...*budget.Holder) agent.SummarizeFunc {
	return func(ctx context.Context, messages []agent.Message) (string, error) {
		// Compaction is a provider request. Charge it to the same root grant
		// when the caller supplied one, so summarisation cannot become an
		// unmetered side channel around the model-call budget.
		if len(holders) > 0 {
			if err := holders[0].Get().Admit(budget.DimensionModelCalls); err != nil {
				return "", err
			}
		}
		var text []string
		for _, msg := range messages {
			switch m := msg.(type) {
			case agent.UserMessage:
				text = append(text, "user: "+m.Text)
			case agent.AssistantMessage:
				text = append(text, "assistant: "+m.Message.Text())
			case agent.ToolResultMessage:
				text = append(text, "tool result: "+m.Text())
			case agent.Notification:
				// Never sent to the provider, so never summarised.
			}
		}
		requestCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		s, err := stream(requestCtx, ai.Request{
			Model: model,
			System: []ai.SystemPromptBlock{
				{Text: "You summarise coding-agent conversations for later resumption."},
				{Text: prompt.SummarizeInstruction, Cache: true},
			},
			Messages:  []ai.Message{ai.UserMessage{Content: []ai.ContentBlock{ai.TextContent{Text: strings.Join(text, "\n")}}}},
			MaxTokens: 2048,
		})
		if err != nil {
			return "", err
		}
		msg, err := ai.DrainStream(requestCtx, s, nil)
		if err != nil {
			return "", err
		}
		return msg.Text(), nil
	}
}
