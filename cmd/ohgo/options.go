package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/continuity/session"
	"github.com/PizenLabs/ohgo/internal/control/budget"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/project"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
	"github.com/PizenLabs/ohgo/internal/tui"
	"github.com/spf13/cobra"
)

// options holds the resolved CLI settings for one invocation.
type options struct {
	// root is the working directory for every tool and command.
	root string
	// workspace is the execution authority the session runs under. It decides
	// capability policy, not presentation (§8).
	workspace workspace.Workspace
	// gate is the live authority the loop and any subagent read at call time.
	// It is non-nil once resolveOptions has run; tests that build options
	// directly leave it nil and fall back to workspace.
	gate *authorityGate
	// security is the runtime's authorization boundary. It is installed on the
	// loop and inherited by subagents, so every executable capability passes
	// through one decision. Nil until buildLoop (or a TUI caller) creates it.
	security *securityGate
	// projectID is the stable project identity, empty when it could not be
	// established.
	projectID string
	// sessionID is the live session binding shared with the artifact tool.
	// The wizard builds its loop before a session exists, and /sessions can
	// move the active conversation; a captured session pointer would make the
	// artifact capability unavailable or write to the wrong session.
	sessionID *atomic.Int64
	// model is the model to call.
	model ai.Model
	// modelNotice records a persisted model substitution warning from option
	// resolution or session restore. It is printed on stderr for headless
	// paths and rendered inside the TUI/REPL so the user can see why the
	// session is not using the model their settings named.
	modelNotice string
	// maxTokens is the completion budget, already clamped to the model's
	// ceiling. Zero means "use the model's own default".
	maxTokens int
	// maxDepth is how many levels of subagent may nest, counting this agent.
	maxDepth int
	// maxTurns bounds the model turns in one run. Zero means the agent
	// package's default.
	maxTurns int
	// Tree-wide grants derived from the controlling task. Zero means "derive
	// from maxTurns/maxDepth" in budgetLimits.
	maxModelCalls     int
	maxToolCalls      int
	maxChildren       int
	maxBackgroundJobs int
	// budget is the stable holder shared by the loop and every spawner, so a
	// run boundary can install a fresh root grant without rebuilding tools.
	budget *budget.Holder
	// usage is the session's measured token ledger. It is shared by the UI,
	// the harness, and the chart capability so runtime telemetry has one
	// owner and a chart cannot reconstruct totals from text.
	usage *agent.UsageLog
	// deadline bounds the whole run in wall-clock time. The zero value is no
	// limit.
	deadline time.Time
	// settings is the loaded configuration.
	settings config.Settings
	// mcpRuntime holds the session's one MCP manager. It is shared by the
	// tools and the UI inspector, and closed at session shutdown.
	mcpRuntime *mcpRuntime
	// noTools disables the tool set entirely.
	noTools bool
	// autoApprove skips every approval prompt.
	autoApprove bool
	// adaptive is the autonomy policy: eligible workspace-scoped actions run
	// without a prompt while everything outside the envelope still asks. It
	// never widens workspace authority.
	adaptive bool
	// delegated reports that this process was launched by a parent as
	// delegated engineering work. It composes the delegated execution
	// contract into the system prompt so the assignment's implementation
	// responsibility survives "investigate" wording.
	delegated bool
	// reasoning enables extended thinking.
	reasoning bool
	// effort is the resolved starting reasoning effort level.
	effort string
	// reasoningFlag and effortFlag preserve the invocation-level flags after
	// the starting configuration is resolved. The per-request policy needs to
	// distinguish a flag from global settings so /effort auto can win during
	// the session without rewriting configuration.
	reasoningFlag bool
	effortFlag    string
	// benchmarkSystem overrides the composed system prompt for the live
	// workflow benchmark. It exists so a provider with a small request quota
	// can still exercise the real loop, task, gate, ledger, and projection
	// seams; normal CLI composition leaves it nil.
	benchmarkSystem []ai.SystemPromptBlock
	// benchmarkTools limits the constructed tool surface by name for the same
	// benchmark. Nil means the full production surface.
	benchmarkTools map[string]bool
	// benchmarkNoProjectCard omits the Project Card system block for the live
	// A/B benchmark. Production leaves it false; only an opt-in benchmark
	// comparison sets it so one variable changes between arms.
	benchmarkNoProjectCard bool
}

// authority returns the workspace in force.
//
// The live gate wins when one is installed: it moves only on an explicit
// workspace switch. An unset workspace defaults to BUILD. The CLI always
// resolves one through workspace.Parse (where a typo is fatal), but a caller
// that predates workspaces — or a test that builds options directly — keeps the
// authority it always had rather than being silently denied everything.
func (o options) authority() workspace.Workspace {
	if o.gate != nil {
		if ws := o.gate.Workspace(); ws.Valid() {
			return ws
		}
	}
	if o.workspace.Valid() {
		return o.workspace
	}
	return workspace.Build
}

// setAuthority records the session's active workspace on both the value and
// the live gate, so option resolution, session restore, and workspace switches
// agree on one authority (§30).
func (o *options) setAuthority(ws workspace.Workspace) {
	o.workspace = ws
	if o.gate == nil {
		o.gate = newAuthorityGate(ws)
		return
	}
	o.gate.Set(ws)
}

// resolveOptions builds options from the flags and environment, plus the
// registry the run will use. One registry serves resolution and the loop so
// both agree on credentials and overrides.
func resolveOptions(cmd *cobra.Command) (options, *ai.Registry, error) {
	opts := options{settings: config.Default(), mcpRuntime: &mcpRuntime{}}

	flagDir, _ := cmd.Flags().GetString("dir")
	opts.root = flagDir
	if opts.root == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return opts, nil, fmt.Errorf("locate working directory: %w", err)
		}
		opts.root = cwd
	}
	abs, err := filepath.Abs(opts.root)
	if err != nil {
		return opts, nil, fmt.Errorf("resolve working directory: %w", err)
	}
	opts.root = abs

	if settings, err := config.Load(opts.root); err != nil && err != config.ErrNotFound {
		// A malformed config is reported but not fatal: the defaults still
		// produce a working session.
		fmt.Fprintf(os.Stderr, "ohgo: %v\n", err)
	} else {
		opts.settings = settings
	}

	opts.noTools, _ = cmd.Flags().GetBool("no-tools")
	opts.autoApprove, _ = cmd.Flags().GetBool("yes")
	if !opts.autoApprove {
		opts.autoApprove = envSwitch("OHGO_AUTO_APPROVE")
	}
	opts.adaptive, _ = cmd.Flags().GetBool("adaptive")
	if !opts.adaptive {
		opts.adaptive = envSwitch("OHGO_ADAPTIVE")
	}
	opts.delegated = envSwitch(contract.DelegationEnv)
	opts.reasoning, _ = cmd.Flags().GetBool("reasoning")
	opts.effort, _ = cmd.Flags().GetString("effort")
	opts.reasoningFlag = opts.reasoning
	opts.effortFlag = strings.TrimSpace(opts.effort)

	// The workspace is a runtime authority, resolved before the model because
	// it participates in model selection (§11, §14). An unknown name is fatal,
	// never a silent fallback to an authority the user did not choose.
	opts.setAuthority(workspace.Build)
	if name := flagValue(cmd, "workspace"); name != "" {
		parsed, err := workspace.Parse(name)
		if err != nil {
			return opts, nil, err
		}
		opts.setAuthority(parsed)
	}

	// Project identity is resolved here but never created: creation belongs
	// to the startup flow (runSession/runOnce via startup.Ensure), which
	// owns the Git and identity prompts. Auto-creating here would silently
	// skip those prompts, so a missing identity simply leaves projectID
	// empty until startup establishes it.
	if identity, found, err := project.Load(opts.root); err != nil {
		fmt.Fprintf(os.Stderr, "ohgo: %v\n", err)
	} else if found {
		opts.projectID = identity.ID
	}

	// A model the user names is resolved through the catalog, and an unknown
	// one is an error rather than a silent fallback: substituting a model would
	// send their conversation to a provider they never chose.
	//
	// The registry is built here (rather than with the loop) because dynamic
	// providers may need it during resolution. Both registries read the same
	// sources, so the one the loop later builds agrees with this one.
	registry := ai.NewRegistry()
	for _, warning := range registerEndpoints(registry, opts.settings) {
		fmt.Fprintf(os.Stderr, "ohgo: %s\n", warning)
	}
	model, modelWarning, modelErr := resolveWorkspaceModelForRun(opts.settings, opts.workspace,
		requestedModel(cmd, opts.delegated), os.Getenv("OHGO_MODEL"), registry)
	if modelWarning != "" {
		opts.addModelNotice(modelWarning)
		reportModelWarning(modelWarning)
	}
	if modelErr != nil {
		return opts, nil, modelErr
	}
	opts.model = model
	opts.maxTokens = resolveMaxTokens(opts.settings, model)

	// Delegation is opt-in. A default of 1 means the top-level agent may
	// delegate but a subagent may not, which caps the token cost of a runaway
	// tree at one level.
	opts.maxDepth = 1
	if depth, _ := cmd.Flags().GetInt("max-depth"); depth > 0 {
		opts.maxDepth = depth
	}

	// The turn cap is independent of the wall-clock deadline: a model that
	// keeps proposing tools is bounded even when the user set no deadline.
	opts.maxTurns = agent.DefaultMaxTurns
	if turns, _ := cmd.Flags().GetInt("max-turns"); turns > 0 {
		opts.maxTurns = turns
	}
	opts.maxModelCalls, _ = cmd.Flags().GetInt("max-model-calls")
	opts.maxToolCalls, _ = cmd.Flags().GetInt("max-tool-calls")
	opts.maxChildren, _ = cmd.Flags().GetInt("max-children")
	opts.maxBackgroundJobs, _ = cmd.Flags().GetInt("max-background-jobs")

	// A wall-clock deadline bounds the whole run, because every loop iteration
	// makes a provider call and that is what costs money. It is a budget, not a
	// failure mode: on expiry the completed turns are returned intact so the
	// caller can resume rather than discard the work.
	opts.deadline = time.Time{}
	if timeout, _ := cmd.Flags().GetDuration("deadline"); timeout > 0 {
		opts.deadline = time.Now().Add(timeout)
	}

	// Starting loop effort uses --effort, then the role's fixed level, then the
	// global default. This is only the pre-request starting point: the
	// per-request policy applies the full precedence (explicit role level,
	// role Auto, invocation flag, global policy, demand). An explicit effort
	// turns thinking on; "off" turns it off outright.
	roleEffort := ""
	if _, level, _ := opts.settings.RoleModel(opts.workspace.String()); level != "" {
		roleEffort = level
	}
	// The starting loop setting uses flag, then role, then global. AUTO is not
	// a session flag anymore: the per-request policy decides per role, so an
	// explicit role Auto can override a global default while a flag remains a
	// deliberate invocation override.
	if opts.effort == "" {
		opts.effort = roleEffort
	}
	switch opts.effort {
	case tui.EffortOff:
		opts.reasoning = false
		opts.effort = ""
	case "":
		opts.effort = opts.settings.ReasoningEffort
		if !opts.reasoning {
			opts.reasoning = opts.settings.Reasoning
		}
	default:
		opts.reasoning = true
	}
	opts.budget = budget.NewHolder(opts.newBudget())
	return opts, registry, nil
}

// closeMCP stops every MCP connection the session opened. It is safe on a
// session that never enabled MCP.
func (o options) closeMCP() {
	if o.mcpRuntime != nil {
		_ = o.mcpRuntime.close()
	}
}

// budgetLimits derives the tree-wide grant from the user's explicit knobs.
//
// A derived value is not a hidden preference: it is a deterministic function
// of a flag the user can see, and every dimension has a finite default. The
// multipliers leave room for the real shape of a turn (several tools per model
// call) without letting one dimension grow without bound.
func (o options) budgetLimits() budget.Limits {
	turns := o.maxTurns
	if turns <= 0 {
		turns = agent.DefaultMaxTurns
	}
	modelCalls := o.maxModelCalls
	if modelCalls <= 0 {
		// Compaction issues a provider request of its own. Give the derived
		// grant a small allowance so routine summarisation does not masquerade
		// as model runaway; an explicit flag replaces this entirely.
		modelCalls = turns + turns/10
		if modelCalls < turns+4 {
			modelCalls = turns + 4
		}
	}
	toolCalls := o.maxToolCalls
	if toolCalls <= 0 {
		toolCalls = turns * 8
	}
	children := o.maxChildren
	if children <= 0 {
		children = o.maxDepth * 4
	}
	backgroundJobs := o.maxBackgroundJobs
	if backgroundJobs <= 0 {
		backgroundJobs = turns
	}
	// External knowledge is bounded by the same root grant. One external call
	// is at most one tool call's worth of egress, and the aggregate byte cap is
	// a fixed finite allowance that a response cannot exceed (the per-request
	// reader is additionally capped at the remaining grant).
	//
	// A floor keeps one discovery usable: initialize, every tools/list page,
	// and the optional resources/list are separate metered exchanges. Without
	// it, a small --max-tool-calls value makes a paginated MCP server fail
	// before it has advertised a single capability.
	externalCalls := toolCalls
	if externalCalls < 16 {
		externalCalls = 16
	}
	externalBytes := 16 * 1024 * 1024
	return budget.Limits{
		Turns:          turns,
		ModelCalls:     modelCalls,
		ToolCalls:      toolCalls,
		Children:       children,
		BackgroundJobs: backgroundJobs,
		ExternalCalls:  externalCalls,
		ExternalBytes:  externalBytes,
		Deadline:       o.deadline,
	}
}

// newBudget returns a fresh root grant for one run.
func (o options) newBudget() *budget.Budget {
	return budget.New(o.budgetLimits())
}

// ensureBudget returns the shared holder, creating one for a caller that built
// options directly (tests, embedding hosts) rather than through resolveOptions.
func (o options) ensureBudget() *budget.Holder {
	if o.budget != nil {
		return o.budget
	}
	return budget.NewHolder(o.newBudget())
}

// requestedModel returns the model a one-shot invocation explicitly selected.
// A delegated child inherits the parent's resolved model unless its own
// command line passes --model, so it does not silently run a different role
// model from the parent that launched it.
func requestedModel(cmd *cobra.Command, delegated bool) string {
	if flag := flagValue(cmd, "model"); flag != "" {
		return flag
	}
	if delegated {
		return strings.TrimSpace(os.Getenv(contract.DelegationModelEnv))
	}
	return ""
}

// modelFallback resolves an alternative for a configured model that has left
// its dynamic provider's live roster. It is never consulted for an explicit
// flag or environment override, or for a static typo: those remain errors.
type modelFallback func(failedRef string) (ai.Model, bool)

// resolveModel picks the model for a run from the highest-precedence source,
// using the global default model from settings.
//
// Precedence is flag, then settings, then environment, then the catalog default.
// A model name the user typed (flag or environment) must resolve: silently
// substituting it would send the conversation to a provider they never chose.
// A persisted settings model that a dynamic provider has since removed is
// different: it was valid when saved, so startup falls back to an available
// model with a visible warning instead of locking the user out of their own
// configuration. A static settings typo is still an error.
//
// resolve looks references up; production passes a wrapper that falls back to
// live discovery for dynamic providers, while tests pass catalog.Resolve to
// stay offline and deterministic.
func resolveModel(settings config.Settings, flagModel, envModel string, resolve func(string) (ai.Model, error)) (ai.Model, error) {
	model, _, err := resolveModelWithFallback(settings, flagModel, envModel, resolve, defaultModelFallback(resolve))
	return model, err
}

// resolveModelWithFallback is resolveModel returning the user-visible notice
// when a persisted model was replaced. fallback may be nil to disable
// substitution.
func resolveModelWithFallback(settings config.Settings, flagModel, envModel string, resolve func(string) (ai.Model, error), fallback modelFallback) (ai.Model, string, error) {
	return resolveModelRefWithFallback(settings.ModelID, flagModel, envModel, resolve, fallback)
}

// resolveWorkspaceModel is resolveModel with workspace-specific settings.
//
// The settings source is the workspace's effective model, which falls back to
// the global default when the workspace has no override (§12, I7). Everything
// else — flag and environment precedence, unknown-name handling — is shared
// with resolveModel through resolveModelRef.
func resolveWorkspaceModel(settings config.Settings, ws workspace.Workspace, flagModel, envModel string, resolve func(string) (ai.Model, error)) (ai.Model, error) {
	model, _, err := resolveWorkspaceModelWithFallback(settings, ws, flagModel, envModel, resolve, defaultModelFallback(resolve))
	return model, err
}

// resolveWorkspaceModelWithFallback is resolveWorkspaceModel returning the
// warning when a stale persisted role model was replaced.
func resolveWorkspaceModelWithFallback(settings config.Settings, ws workspace.Workspace, flagModel, envModel string, resolve func(string) (ai.Model, error), fallback modelFallback) (ai.Model, string, error) {
	return resolveModelRefWithFallback(func() (string, string, bool) {
		ref, _, _ := settings.RoleModel(ws.String())
		if ref == "" {
			return "", "", false
		}
		provider, id, ok := strings.Cut(ref, "/")
		if !ok || provider == "" || id == "" {
			return "", "", false
		}
		return provider, id, true
	}, flagModel, envModel, resolve, fallback)
}

// addModelNotice appends a user-visible model fallback warning. Multiple
// warnings (startup plus session restore) stay as separate lines so the
// interactive surface can render one notice without losing either cause.
func (o *options) addModelNotice(notice string) {
	notice = strings.TrimSpace(notice)
	if notice == "" {
		return
	}
	if o.modelNotice == "" {
		o.modelNotice = notice
		return
	}
	o.modelNotice += "\n" + notice
}

// reportModelWarning prints a substitution warning for headless paths. The
// interactive surfaces show the same text inside their transcript, where the
// alt-screen cannot erase it.
func reportModelWarning(warning string) {
	if strings.TrimSpace(warning) == "" {
		return
	}
	fmt.Fprintf(os.Stderr, "ohgo: %s\n", warning)
}

// resolveWorkspaceModelForRun resolves a workspace role for a live run,
// using credential-aware alternatives for retired dynamic models and returning
// the substitution notice for the caller to surface.
func resolveWorkspaceModelForRun(settings config.Settings, ws workspace.Workspace, flagModel, envModel string, registry *ai.Registry) (ai.Model, string, error) {
	return resolveWorkspaceModelWithFallback(settings, ws, flagModel, envModel,
		dynamicResolver(context.Background(), registry), credentialedModelFallback(registry))
}

// resolveModelRefWithFallback resolves the model from the highest-precedence
// source.
//
// settingsModel is the configuration layer's contribution: the global default
// for resolveModel, or a workspace override for resolveWorkspaceModel. The
// returned warning is non-empty only when a persisted model that its dynamic
// provider no longer lists was replaced; the caller must surface it.
func resolveModelRefWithFallback(settingsModel func() (provider, id string, ok bool), flagModel, envModel string, resolve func(string) (ai.Model, error), fallback modelFallback) (ai.Model, string, error) {
	// A flag is the user's explicit choice for this invocation, so it wins
	// before any persisted configuration is consulted: a stale settings model
	// must not stop `ohgo --model <working-model>`.
	if override := strings.TrimSpace(flagModel); override != "" {
		resolved, err := resolve(override)
		if err != nil {
			return ai.Model{}, "", fmt.Errorf("%w\nrun `ohgo models` to list them", err)
		}
		return resolved, "", nil
	}

	var envResolved ai.Model
	var envSet bool
	if override := strings.TrimSpace(envModel); override != "" {
		resolved, err := resolve(override)
		if err != nil {
			return ai.Model{}, "", fmt.Errorf("OHGO_MODEL: %w", err)
		}
		envResolved, envSet = resolved, true
	}

	if provider, id, ok := settingsModel(); ok {
		ref := ai.Ref(provider, id)
		effective := fallback
		if envSet {
			// OHGO_MODEL is an explicit override; prefer it over a generic
			// alternative when the persisted model has retired.
			effective = func(failedRef string) (ai.Model, bool) {
				if envResolved.Ref() == failedRef {
					return ai.Model{}, false
				}
				return envResolved, true
			}
		}
		resolved, warning, err := resolveConfiguredModel(ref, resolve, effective)
		if err != nil {
			return ai.Model{}, "", fmt.Errorf("settings model: %w\nrun `ohgo models` to list them", err)
		}
		return resolved, warning, nil
	}

	if envSet {
		return envResolved, "", nil
	}
	return catalog.Default(), "", nil
}

// resolveConfiguredModel resolves a persisted reference and, when its dynamic
// provider no longer lists that model, asks fallback for a replacement. Static
// unknown references and non-roster failures remain errors.
func resolveConfiguredModel(ref string, resolve func(string) (ai.Model, error), fallback modelFallback) (ai.Model, string, error) {
	model, err := resolve(ref)
	if err == nil {
		return model, "", nil
	}
	if fallback == nil || !retiredDynamicModel(ref, err) {
		return ai.Model{}, "", err
	}
	replacement, ok := fallback(ref)
	if !ok || replacement.Ref() == "" || replacement.Ref() == ref {
		return ai.Model{}, "", err
	}
	return replacement, modelSubstitutionWarning(ref, err, replacement), nil
}

// retiredDynamicModel reports whether ref named a model that was valid for a
// dynamic provider whose live roster no longer carries it. Static providers
// and malformed references keep failing loudly.
func retiredDynamicModel(ref string, err error) bool {
	if !errors.Is(err, catalog.ErrUnknownModel) {
		return false
	}
	provider, _, ok := strings.Cut(strings.TrimSpace(ref), "/")
	return ok && catalog.DynamicProvider(provider)
}

// modelSubstitutionWarning describes a fallback in one line. The old and new
// references and the cause all appear, because a silent substitution would
// leave the user talking to a model they never picked.
func modelSubstitutionWarning(failedRef string, cause error, replacement ai.Model) string {
	return fmt.Sprintf("configured model %s is no longer available (%v); falling back to %s; run /model to choose another",
		failedRef, cause, replacement.Ref())
}

// defaultModelFallback uses the catalog default when the injected resolver
// knows it. Unit tests and offline paths use this deterministic substitute.
func defaultModelFallback(resolve func(string) (ai.Model, error)) modelFallback {
	if resolve == nil {
		return nil
	}
	return func(failedRef string) (ai.Model, bool) {
		model, err := resolve(catalog.DefaultRef)
		if err != nil || model.Ref() == "" || model.Ref() == failedRef {
			return ai.Model{}, false
		}
		return model, true
	}
}

// credentialedModelFallback selects a usable replacement after a dynamic model
// disappeared. It prefers a model on the same provider (verified-free
// alternatives first, so a free workflow does not silently become billable),
// then the catalog default, then any other provider with a credential. The
// merged snapshot supplies bundled and live/cached dynamic rows; configured
// endpoints are included because they are callable through the same registry.
func credentialedModelFallback(registry *ai.Registry) modelFallback {
	return func(failedRef string) (ai.Model, bool) {
		failedProvider, _, _ := strings.Cut(strings.TrimSpace(failedRef), "/")
		entries, _ := catalog.SnapshotAll()

		type candidate struct {
			model ai.Model
			free  bool
		}
		var sameProviderFree, sameProvider, others []candidate
		seen := map[string]bool{}
		usable := map[string]bool{}
		canUse := func(provider string) bool {
			if registry == nil {
				return true
			}
			if ok, tested := usable[provider]; tested {
				return ok
			}
			_, err := registry.ResolveAPIKey(provider)
			ok := err == nil
			usable[provider] = ok
			return ok
		}
		consider := func(model ai.Model, free bool) {
			ref := model.Ref()
			if ref == "" || ref == failedRef || seen[ref] {
				return
			}
			if !canUse(model.Provider) {
				return
			}
			seen[ref] = true
			entry := candidate{model: model, free: free}
			switch {
			case model.Provider == failedProvider && free:
				sameProviderFree = append(sameProviderFree, entry)
			case model.Provider == failedProvider:
				sameProvider = append(sameProvider, entry)
			default:
				others = append(others, entry)
			}
		}
		for _, entry := range entries {
			consider(entry.Model, entry.PriceKnown && entry.Free)
		}
		if registry != nil {
			for _, model := range registry.EndpointModels() {
				consider(model, false)
			}
		}
		if len(sameProviderFree) > 0 {
			return sameProviderFree[0].model, true
		}
		if len(sameProvider) > 0 {
			return sameProvider[0].model, true
		}
		for _, entry := range others {
			if entry.model.Ref() == catalog.DefaultRef {
				return entry.model, true
			}
		}
		if len(others) > 0 {
			return others[0].model, true
		}
		// No credential-backed candidate: still return the catalog default so
		// startup reaches the normal credential diagnostic instead of refusing
		// to launch over a retired model.
		if model, err := catalog.Resolve(catalog.DefaultRef); err == nil && model.Ref() != failedRef {
			return model, true
		}
		return ai.Model{}, false
	}
}

// dynamicResolver wraps static resolution with live discovery for dynamic
// providers (OpenRouter, Ollama, OpenCode gateways). Bundled rows answer
// offline and fast; ids the bundle never saw resolve over the network with a
// bounded timeout, so a dead endpoint fails the run in seconds rather than
// hanging startup.
func dynamicResolver(ctx context.Context, registry *ai.Registry) func(string) (ai.Model, error) {
	return func(ref string) (ai.Model, error) {
		if model, handled, err := registry.CustomModel(ref); handled {
			return model, err
		}
		if model, err := catalog.Resolve(ref); err == nil {
			return model, nil
		} else {
			provider, _, ok := strings.Cut(strings.TrimSpace(ref), "/")
			if !ok || !catalog.DynamicProvider(provider) {
				return ai.Model{}, err
			}
			baseURL, _ := catalog.ProviderBaseURL(provider)
			if override, ok := registry.BaseURLOverride(provider); ok {
				baseURL = override
			}
			key, keyErr := registry.ResolveAPIKey(provider)
			if keyErr != nil {
				return ai.Model{}, keyErr
			}
			dctx, cancel := context.WithTimeout(ctx, 25*time.Second)
			defer cancel()
			return catalog.ResolveDynamic(dctx, http.DefaultClient, ref, baseURL, key)
		}
	}
}

// resolveMaxTokens picks the completion budget for a run.
//
// It defaults to the model's own ceiling. That used to be a flat 8192, which is
// a real functional limit for a coding agent: a 20,000-token file write was
// truncated mid-output and had to be redone in pieces.
//
// The zero case matters as much as the clamp. agent.Loop substitutes its own
// 8192 for a non-positive budget, so returning zero here would reintroduce the
// flat cap one layer down, where the model's ceiling is not in scope.
//
// A user-requested budget above the model's ceiling is clamped rather than
// rejected, because the provider refuses the request outright — and a cap is a
// preference, not a behaviour a model can be asked for beyond what it supports.
func resolveMaxTokens(settings config.Settings, model ai.Model) int {
	ceiling := model.MaxOutputTokens

	budget := settings.MaxTokens
	if budget <= 0 {
		if ceiling > 0 {
			return ceiling
		}
		return 0
	}
	if ceiling > 0 && budget > ceiling {
		return ceiling
	}
	return budget
}

// sessionLabel names a session for the status line. Empty when none.
func sessionLabel(sess *session.Session) string {
	if sess == nil {
		return ""
	}
	return fmt.Sprintf("#%d", sess.ID)
}

// flagValue reads a string flag, which the caller has already declared.
//
// Persistent flags are only merged into Flags() during execution, so a command
// built but not executed (as in tests) still carries the value on
// PersistentFlags(). Checking both keeps resolution working in either case.
func flagValue(cmd *cobra.Command, name string) string {
	if value, err := cmd.Flags().GetString(name); err == nil && value != "" {
		return value
	}
	value, _ := cmd.PersistentFlags().GetString(name)
	return value
}
