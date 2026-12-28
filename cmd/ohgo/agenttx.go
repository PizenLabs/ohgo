package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/execution/agenttx"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/tui"
)

// agentTxStatusEnabled names what the host reports for the optional boundary.
const (
	agentTxStatusEnabled     = "enabled"
	agentTxStatusDisabled    = "disabled"
	agentTxStatusAuto        = "auto"
	agentTxStatusEnvOverride = "env override"
	agentTxStatusFallback    = "fallback"
)

// agentTxRuntimeStatus reports the effective optional execution boundary for
// the /settings projection: an environment override wins, a configured but
// unresolvable binary in auto fallback mode is a fallback, and an unset
// opt-in is disabled. It never writes configuration.
func agentTxRuntimeStatus(root string, settings config.Settings) string {
	if _, set := envFlag("OHGO_AGENT_TX"); set {
		return agentTxStatusEnvOverride
	}
	res := resolveAgentTx(root, settings)
	switch res.Policy {
	case config.AgentTxSelectionAuto:
		if res.BinaryErr != nil && !res.Config.Strict() {
			return agentTxStatusFallback
		}
		return agentTxStatusAuto
	case config.AgentTxSelectionEnabled:
		if res.BinaryErr != nil && !res.Config.Strict() {
			return agentTxStatusFallback
		}
		return agentTxStatusEnabled
	default:
		return agentTxStatusDisabled
	}
}

// agentTxRuntimePolicy reports the configured task-selection policy. The
// environment override is projected through the status note, not by rewriting
// the stored policy the user can inspect.
func agentTxRuntimePolicy(settings config.Settings) string {
	if settings.AgentTx == nil {
		return config.AgentTxSelectionDisabled
	}
	return settings.AgentTx.SelectionPolicy()
}

// setAgentTxPolicy changes only the agentTx.selection policy, preserving the
// binary, tx policy, backend, mode, and autoApply fields. The legacy enabled
// boolean is cleared so the persisted block has one canonical selector.
func setAgentTxPolicy(settings *config.Settings, policy string) {
	if settings == nil {
		return
	}
	if settings.AgentTx == nil {
		settings.AgentTx = &config.AgentTxSettings{}
	}
	settings.AgentTx.Selection = config.NormalizeAgentTxSelection(policy)
	settings.AgentTx.Enabled = nil
}

// setAgentTxEnabled changes only the legacy agentTx.enabled line of settings,
// preserving the binary, policy, backend, mode, and autoApply fields. It stays
// for callers that still express the binary on/off boundary.
func setAgentTxEnabled(settings *config.Settings, enabled bool) {
	if settings == nil {
		return
	}
	if settings.AgentTx == nil {
		settings.AgentTx = &config.AgentTxSettings{}
	}
	settings.AgentTx.Selection = ""
	value := enabled
	settings.AgentTx.Enabled = &value
}

// applyAgentTxConfigToTools pushes one resolved configuration into the live
// shell tool so toggling /settings applies to the next command without
// rebuilding the loop.
func applyAgentTxConfigToTools(toolSet []agent.Tool, cfg agenttx.Config) {
	boundary := agentTxPointer(cfg)
	for _, tool := range toolSet {
		if bash, ok := tool.(*tools.BashTool); ok {
			bash.SetAgentTxConfig(boundary)
			if bash.Transactions != nil {
				bash.Transactions.SetBoundaryConfig(boundary)
			}
		}
	}
}

// installAgentTxPendingProbe wires read-only on-disk pending transaction
// discovery into the shared session. It runs even when task selection is
// disabled so a pending shadow from an earlier session surfaces as foreign
// instead of silently coexisting with host edits.
func installAgentTxPendingProbe(toolSet []agent.Tool, opts *options) {
	if opts == nil {
		return
	}
	session := toolSetTransactionSession(toolSet)
	if session == nil {
		return
	}
	session.SetPendingProbe(func(ctx context.Context) ([]agenttx.PendingTransaction, error) {
		return agenttx.PendingActive(ctx, agentTxProbeConfig(opts.root, opts.settings), opts.root)
	})
}

// applyAgentTxRuntime pushes the resolved setting into the live shell tool.
// Auto selection is evaluated at run start, so it stays off while idle.
func applyAgentTxRuntime(toolSet []agent.Tool, root string, settings config.Settings) {
	res := resolveAgentTx(root, settings)
	shadow := res.Policy == config.AgentTxSelectionEnabled
	applyAgentTxConfigToTools(toolSet, agentTxConfigForResolution(res, shadow))
}

// agentTxTransactionActive reports whether a transaction shadow currently owns
// the workspace. The settings toggle is refused while one is open.
func agentTxTransactionActive(toolSet []agent.Tool) bool {
	session := toolSetTransactionSession(toolSet)
	if session == nil {
		return false
	}
	_, active := session.Active()
	return active
}

// agentTxPolicyToggleHandler changes the persisted task-selection policy
// (disabled -> auto -> enabled). It refuses while an active transaction owns
// the workspace and while OHGO_AGENT_TX overrides the setting.
func agentTxPolicyToggleHandler(opts *options, loop *agent.Loop) func(policy string) (nextPolicy, status string, locked bool, err error) {
	return func(policy string) (string, string, bool, error) {
		currentPolicy := agentTxRuntimePolicy(opts.settings)
		if agentTxTransactionActive(loop.Tools()) {
			return currentPolicy, agentTxRuntimeStatus(opts.root, opts.settings), true, fmt.Errorf("active transaction in progress")
		}
		if _, set := envFlag("OHGO_AGENT_TX"); set {
			return currentPolicy, agentTxStatusEnvOverride, false, fmt.Errorf("OHGO_AGENT_TX overrides agentTx.selection")
		}
		next := config.NormalizeAgentTxSelection(policy)
		setAgentTxPolicy(&opts.settings, next)
		if err := config.Save(opts.settings); err != nil {
			return next, agentTxRuntimeStatus(opts.root, opts.settings), false, err
		}
		applyAgentTxRuntime(loop.Tools(), opts.root, opts.settings)
		return next, agentTxRuntimeStatus(opts.root, opts.settings), agentTxTransactionActive(loop.Tools()), nil
	}
}

// agentTxSettingsView projects the durable policy plus the effective runtime
// status for /settings.
func agentTxSettingsView(root string, settings config.Settings, toolSet []agent.Tool) (policy, status string, locked bool) {
	return agentTxRuntimePolicy(settings), agentTxRuntimeStatus(root, settings), agentTxTransactionActive(toolSet)
}

// installAgentTxSettings wires the /settings Agent-TX row to the host's
// persistence and runtime seams. The row cycles agentTx.selection in
// ~/.ohgo/settings.json and is disabled while an active transaction exists.
func installAgentTxSettings(program *tui.Program, opts *options, loop *agent.Loop) {
	if program == nil || opts == nil || loop == nil {
		return
	}
	provider := func() (string, string, bool) {
		return agentTxSettingsView(opts.root, opts.settings, loop.Tools())
	}
	program.SetAgentTxPolicyStateProvider(provider)
	policy, status, locked := provider()
	program.SetAgentTxPolicyState(policy, status, locked)
	program.SetAgentTxPolicyChangedHandler(agentTxPolicyToggleHandler(opts, loop))
}

// agentTxResolution is the resolved runtime wiring for the agent-tx boundary.
//
// Configured records the user's opt-in intent (settings or env). Policy is the
// effective task-selection policy after environment overrides. Config may have
// Enabled=false after resolution: in auto mode a missing tx binary falls back
// silently to the native shell, while strict mode keeps Enabled=true so the
// shell tool fails closed with a named error instead of falling back.
type agentTxResolution struct {
	Config     agenttx.Config
	Configured bool
	Policy     string
	Mode       string
	BinaryPath string
	BinaryErr  error
}

// resolveAgentTx resolves the opt-in agent-tx integration from settings and
// environment overrides, including binary availability and the auto/strict
// contract.
func resolveAgentTx(root string, settings config.Settings) agentTxResolution {
	cfg := agenttx.Config{}
	policy := config.AgentTxSelectionDisabled
	if settings.AgentTx != nil {
		policy = settings.AgentTx.SelectionPolicy()
		cfg.Binary = strings.TrimSpace(settings.AgentTx.Binary)
		cfg.Policy = strings.TrimSpace(settings.AgentTx.Policy)
		cfg.Backend = strings.TrimSpace(settings.AgentTx.Backend)
		cfg.Mode = strings.TrimSpace(settings.AgentTx.Mode)
		cfg.AutoApply = settings.AgentTx.AutoApply
	}
	// Tri-state env switch: OHGO_AGENT_TX=1 enables and =0 disables even when
	// settings opted in, so a standalone machine can force the native shell.
	if enabled, set := envFlag("OHGO_AGENT_TX"); set {
		if enabled {
			policy = config.AgentTxSelectionEnabled
		} else {
			policy = config.AgentTxSelectionDisabled
		}
	}
	if autoApply, set := envFlag("OHGO_TX_AUTO_APPLY"); set {
		cfg.AutoApply = autoApply
	}
	if value := strings.TrimSpace(os.Getenv("OHGO_AGENT_TX_MODE")); value != "" {
		cfg.Mode = value
	}
	if value := strings.TrimSpace(os.Getenv("OHGO_TX_BIN")); value != "" {
		cfg.Binary = value
	}
	if value := strings.TrimSpace(os.Getenv("OHGO_TX_POLICY")); value != "" {
		cfg.Policy = value
	}
	if value := strings.TrimSpace(os.Getenv("OHGO_TX_BACKEND")); value != "" {
		cfg.Backend = value
	}
	cfg.Mode = strings.ToLower(strings.TrimSpace(cfg.Mode))
	if cfg.Mode == "" {
		cfg.Mode = "auto"
	}
	if policy != config.AgentTxSelectionDisabled && cfg.Binary == "" {
		cfg.Binary = "tx"
	}
	if cfg.Policy != "" && !filepath.IsAbs(cfg.Policy) {
		cfg.Policy = filepath.Join(root, cfg.Policy)
	}
	cfg.Enabled = policy == config.AgentTxSelectionEnabled

	resolution := agentTxResolution{
		Config:     cfg,
		Configured: policy != config.AgentTxSelectionDisabled,
		Policy:     policy,
		Mode:       cfg.Mode,
	}
	if policy == config.AgentTxSelectionDisabled {
		return resolution
	}
	path, err := agenttx.ProbeBinary(cfg)
	resolution.BinaryPath = path
	resolution.BinaryErr = err
	if err != nil && !cfg.Strict() {
		// Auto mode: a machine without tx keeps the historical native shell
		// path with no runtime error and no doctor failure.
		resolution.Config.Enabled = false
	}
	if policy == config.AgentTxSelectionAuto {
		// Auto selection is evaluated once per run; the idle shell stays on
		// the native path until applyAgentTxRun chooses the shadow boundary.
		resolution.Config.Enabled = false
	}
	return resolution
}

// agentTxConfigForResolution resolves the concrete config for one run or
// toggle. shadow reports whether this run should use the transaction boundary.
func agentTxConfigForResolution(res agentTxResolution, shadow bool) agenttx.Config {
	cfg := res.Config
	if res.Policy == config.AgentTxSelectionDisabled || !shadow {
		cfg.Enabled = false
		return cfg
	}
	if res.BinaryErr != nil && !cfg.Strict() {
		cfg.Enabled = false
		return cfg
	}
	cfg.Enabled = true
	return cfg
}

// agentTxProbeConfig returns the config used to probe or control transactions
// even when task selection is disabled, so a pending transaction can still be
// inspected, committed, or aborted through the configured binary.
func agentTxProbeConfig(root string, settings config.Settings) agenttx.Config {
	return resolveAgentTx(root, settings).Config
}

// agentTxRunDecision is the deterministic per-run shadow selection for the
// auto policy.
type agentTxRunDecision struct {
	Shadow bool
	Reason string
}

// Label names the resolved choice for the run/footer status.
func (d agentTxRunDecision) Label() string {
	if d.Shadow {
		return "agent-tx: shadow (" + d.Reason + ")"
	}
	return "agent-tx: off (" + d.Reason + ")"
}

// agentTxAutoDecision evaluates once at run start. Read-only/explanation turns
// and narrow single-file edits stay on the native path; multi-file refactors
// and script-driven batch mutations use the shadow transaction boundary.
func agentTxAutoDecision(intent workspace.IntentContract, authority, root string) agentTxRunDecision {
	switch strings.ToLower(strings.TrimSpace(authority)) {
	case "ask", "fuzz":
		return agentTxRunDecision{Shadow: false, Reason: "read-only"}
	}
	if intent.Kind == workspace.ObjectiveInformational {
		return agentTxRunDecision{Shadow: false, Reason: "explanation"}
	}
	if agentTxScriptBatchMutation(intent, root) {
		return agentTxRunDecision{Shadow: true, Reason: "script-driven"}
	}
	if intent.Kind == workspace.ObjectiveMutation {
		scope := intent.MutationScope
		if scope.ExplicitPaths() && len(scope.Directories) == 0 && len(scope.Files) <= 1 {
			return agentTxRunDecision{Shadow: false, Reason: "single-file edit"}
		}
		return agentTxRunDecision{Shadow: true, Reason: "multi-file change"}
	}
	return agentTxRunDecision{Shadow: false, Reason: "execution"}
}

// agentTxScriptBatchMutation detects a request that drives a script or a
// shell command capable of changing several files in one step.
func agentTxScriptBatchMutation(intent workspace.IntentContract, root string) bool {
	objective := strings.TrimSpace(intent.Objective)
	if objective == "" {
		return false
	}
	if intent.DirectCommand {
		if workspace.IsReadOnlyShellCommand(objective) {
			return false
		}
		if tools.CommandMutates(objective) {
			return true
		}
		return agentTxInvokesScript(objective)
	}
	lower := strings.ToLower(objective)
	if !strings.Contains(lower, "script") && !strings.Contains(lower, "batch") &&
		!strings.Contains(lower, ".sh") && !strings.Contains(lower, ".py") &&
		!strings.Contains(lower, "scripts/") {
		return false
	}
	if !strings.Contains(lower, "run ") && !strings.Contains(lower, "execute ") &&
		!strings.Contains(lower, "invoke ") && !strings.Contains(lower, "./") {
		return false
	}
	return true
}

// agentTxInvokesScript reports whether a shell command line invokes a script
// path directly or through an interpreter.
func agentTxInvokesScript(command string) bool {
	for i, field := range strings.Fields(command) {
		field = strings.Trim(field, `"'`)
		if field == "" {
			continue
		}
		if i == 0 && (strings.HasPrefix(field, "./") || strings.HasPrefix(field, "../")) {
			return true
		}
		for _, suffix := range []string{".sh", ".bash", ".zsh", ".py"} {
			if strings.HasSuffix(field, suffix) {
				return true
			}
		}
	}
	return false
}

// applyAgentTxRun evaluates the run-start policy once and applies the concrete
// configuration to the live shell tool. It never changes the boundary while a
// transaction pointer is active. It returns a run/footer status label when the
// auto policy made a per-task choice, and an empty label otherwise.
func applyAgentTxRun(root string, settings *config.Settings, toolSet []agent.Tool, intent workspace.IntentContract, authority string) string {
	if settings == nil || agentTxTransactionActive(toolSet) {
		return ""
	}
	res := resolveAgentTx(root, *settings)
	switch res.Policy {
	case config.AgentTxSelectionDisabled:
		applyAgentTxConfigToTools(toolSet, agentTxConfigForResolution(res, false))
		return ""
	case config.AgentTxSelectionEnabled:
		applyAgentTxConfigToTools(toolSet, agentTxConfigForResolution(res, true))
		return ""
	case config.AgentTxSelectionAuto:
		decision := agentTxAutoDecision(intent, authority, root)
		cfg := agentTxConfigForResolution(res, decision.Shadow)
		applyAgentTxConfigToTools(toolSet, cfg)
		if decision.Shadow && !cfg.Enabled {
			return "agent-tx: off (tx unavailable; " + decision.Reason + ")"
		}
		return decision.Label()
	default:
		return ""
	}
}

// envFlag parses a tri-state boolean environment switch. set is false when the
// variable is absent or empty, so a caller can distinguish unset from "0".
func envFlag(name string) (value, set bool) {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv(name)))
	if raw == "" {
		return false, false
	}
	switch raw {
	case "1", "true", "yes", "on":
		return true, true
	case "0", "false", "no", "off":
		return false, true
	default:
		return false, false
	}
}

// agentTxConfig resolves the integration for runtime composition. The binary
// is resolved here so auto mode falls back silently when tx is absent, while
// strict mode keeps Enabled=true for a fail-closed tool result.
func agentTxConfig(root string, settings config.Settings) agenttx.Config {
	return resolveAgentTx(root, settings).Config
}

// agentTxPointer returns a pointer only when the integration is enabled, so
// every tool keeps its historical direct path by default.
func agentTxPointer(cfg agenttx.Config) *agenttx.Config {
	if !cfg.Enabled {
		return nil
	}
	return &cfg
}

// agentTxDoctorReport reports wiring health independently of model/provider
// configuration. A missing tx is OPTIONAL/FALLBACK in auto mode and ERROR only
// in strict mode.
func agentTxDoctorReport(root string, settings config.Settings) doctorReport {
	res := resolveAgentTx(root, settings)
	switch {
	case !res.Configured:
		return doctorReport{
			Section: doctorSectionIntelligence,
			Name:    "agent-tx",
			Status:  doctorStatusOptional,
			Detail:  "disabled (native shell)",
		}
	case res.BinaryErr != nil && res.Config.Strict():
		return doctorReport{
			Section: doctorSectionIntelligence,
			Name:    "agent-tx",
			Status:  doctorStatusError,
			Detail: fmt.Sprintf("strict mode: tx is unavailable (%v); install agent-tx or set agentTx.mode to auto",
				res.BinaryErr),
		}
	case res.BinaryErr != nil:
		return doctorReport{
			Section: doctorSectionIntelligence,
			Name:    "agent-tx",
			Status:  doctorStatusFallback,
			Detail:  fmt.Sprintf("tx is unavailable (%v); using the native shell", res.BinaryErr),
		}
	default:
		lead := "enabled"
		if res.Policy == config.AgentTxSelectionAuto {
			lead = "auto"
		}
		return doctorReport{
			Section: doctorSectionIntelligence,
			Name:    "agent-tx",
			Status:  doctorStatusOK,
			Detail: fmt.Sprintf("%s via %s (mode %s, autoApply=%t)",
				lead, compactPath(res.BinaryPath, 40), res.Mode, res.Config.AutoApply),
			Verbose: fmt.Sprintf("binary=%s selection=%s mode=%s backend=%s autoApply=%t policy=%s",
				res.BinaryPath, res.Policy, res.Mode, res.Config.Backend, res.Config.AutoApply, res.Config.Policy),
		}
	}
}

// agentTxGuardState owns the pending-transaction guard for one host session.
// It remembers transactions the human explicitly left pending after choosing
// "continue detached" so later task boundaries do not nag for the same id.
type agentTxGuardState struct {
	mu        sync.Mutex
	dismissed map[string]bool
}

func newAgentTxGuardState() *agentTxGuardState {
	return &agentTxGuardState{dismissed: map[string]bool{}}
}

func (g *agentTxGuardState) isDismissed(txID string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.dismissed[txID]
}

func (g *agentTxGuardState) dismiss(txID string) {
	if strings.TrimSpace(txID) == "" {
		return
	}
	g.mu.Lock()
	if g.dismissed == nil {
		g.dismissed = map[string]bool{}
	}
	g.dismissed[txID] = true
	g.mu.Unlock()
}

func (g *agentTxGuardState) undismiss(txID string) {
	g.mu.Lock()
	delete(g.dismissed, txID)
	g.mu.Unlock()
}

// reset clears session-scoped dismissals at a session boundary so a pending
// transaction left in an earlier session surfaces again as foreign rather
// than staying hidden by the old session's "continue detached" choice.
func (g *agentTxGuardState) reset() {
	g.mu.Lock()
	g.dismissed = map[string]bool{}
	g.mu.Unlock()
}

// pending reports one active transaction with staged changes, preferring the
// session's active pointer and then scanning .agent-tx so a transaction left
// pending across a restart is still surfaced before a new task starts.
func (g *agentTxGuardState) pending(root string, settings config.Settings, toolSet []agent.Tool) (agenttx.PendingTransaction, bool) {
	return g.probePending(root, settings, toolSet, true)
}

// current reports the unresolved shadow for the status/footer badge without
// filtering a transaction the human chose to leave pending via detach.
func (g *agentTxGuardState) current(root string, settings config.Settings, toolSet []agent.Tool) (agenttx.PendingTransaction, bool) {
	return g.probePending(root, settings, toolSet, false)
}

func (g *agentTxGuardState) probePending(root string, settings config.Settings, toolSet []agent.Tool, respectDismissed bool) (agenttx.PendingTransaction, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	session := toolSetTransactionSession(toolSet)
	var (
		active    agenttx.ActiveTransaction
		hasActive bool
	)
	if session != nil {
		active, hasActive = session.Active()
	}
	cfg := agentTxProbeConfig(root, settings)
	var primary *agenttx.PendingTransaction
	if hasActive && (!respectDismissed || !g.isDismissed(active.TxID)) {
		if item, ok, err := agenttx.ReadPending(ctx, cfg, root, active.TxID); err == nil && ok {
			if item.ShadowRoot == "" {
				item.ShadowRoot = active.ShadowRoot
			}
			if item.ChangedFiles <= 0 {
				item.ChangedFiles = len(active.Changes)
			}
			if item.ChangedFiles > 0 {
				copied := item
				primary = &copied
			}
		}
	}
	list, err := agenttx.PendingActive(ctx, cfg, root)
	if err != nil {
		list = nil
	}
	var others []string
	for i := range list {
		item := list[i]
		if respectDismissed && g.isDismissed(item.TxID) {
			continue
		}
		if primary != nil && item.TxID == primary.TxID {
			continue
		}
		if primary == nil {
			copied := item
			primary = &copied
			continue
		}
		if item.TxID != "" {
			others = append(others, item.TxID)
		}
	}
	if primary == nil {
		return agenttx.PendingTransaction{}, false
	}
	primary.Foreign = !hasActive || active.TxID != primary.TxID
	primary.OtherTxIDs = append([]string(nil), others...)
	return *primary, true
}

// resolve performs the human's chosen handling for one pending transaction.
// Every branch is non-destructive until the human explicitly selects commit
// or abort; detach only forgets the session pointer and leaves the transaction
// on disk.
func (g *agentTxGuardState) resolve(root string, settings *config.Settings, toolSet []agent.Tool, txID, action string) (string, error) {
	session := toolSetTransactionSession(toolSet)
	clearOwned := func() {
		if session == nil {
			return
		}
		if active, ok := session.Active(); ok && strings.TrimSpace(active.TxID) == strings.TrimSpace(txID) {
			session.Clear()
		}
	}
	switch action {
	case tui.AgentTxGuardDetach:
		clearOwned()
		g.dismiss(txID)
		return fmt.Sprintf("agent-tx: transaction %s left pending", txID), nil
	case tui.AgentTxGuardCommit, tui.AgentTxGuardAbort:
		cfg := agenttx.Config{Binary: "tx"}
		if settings != nil {
			cfg = agentTxProbeConfig(root, *settings)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var err error
		if action == tui.AgentTxGuardCommit {
			err = agenttx.Commit(ctx, cfg, root, txID)
		} else {
			err = agenttx.Abort(ctx, cfg, root, txID)
		}
		if err != nil {
			return "", err
		}
		clearOwned()
		g.undismiss(txID)
		if action == tui.AgentTxGuardCommit {
			return fmt.Sprintf("agent-tx: committed transaction %s", txID), nil
		}
		return fmt.Sprintf("agent-tx: aborted transaction %s", txID), nil
	default:
		return "", fmt.Errorf("agent-tx: unknown transaction action %q", action)
	}
}

// resetAgentTxSession detaches the active transaction pointer without changing
// the transaction on disk. Callers invoke it only after the pending guard has
// resolved any staged work.
func resetAgentTxSession(toolSet []agent.Tool) {
	if session := toolSetTransactionSession(toolSet); session != nil {
		session.Clear()
	}
}

// agentTxGuardInfo projects a pending transaction into the TUI's guard/badge
// shape, preserving the typechange counter and exact paths.
func agentTxGuardInfo(pending agenttx.PendingTransaction) tui.AgentTxGuardInfo {
	return tui.AgentTxGuardInfo{
		TxID:            pending.TxID,
		ChangedFiles:    pending.ChangedFiles,
		TypeChanges:     pending.TypeChanges,
		TypeChangePaths: append([]string(nil), pending.TypeChangePaths...),
		Foreign:         pending.Foreign,
		OtherTxIDs:      append([]string(nil), pending.OtherTxIDs...),
	}
}

// installAgentTxGuard wires the pending-transaction warning into the TUI.
func installAgentTxGuard(program *tui.Program, opts *options, loop *agent.Loop) {
	if program == nil || opts == nil || loop == nil {
		return
	}
	guard := newAgentTxGuardState()
	program.SetAgentTxGuardHooks(tui.AgentTxGuardHooks{
		Pending: func() (tui.AgentTxGuardInfo, bool) {
			pending, ok := guard.pending(opts.root, opts.settings, loop.Tools())
			if !ok {
				return tui.AgentTxGuardInfo{}, false
			}
			return agentTxGuardInfo(pending), true
		},
		Current: func() (tui.AgentTxGuardInfo, bool) {
			pending, ok := guard.current(opts.root, opts.settings, loop.Tools())
			if !ok {
				return tui.AgentTxGuardInfo{}, false
			}
			return agentTxGuardInfo(pending), true
		},
		Resolve: func(txID, action string) (string, error) {
			return guard.resolve(opts.root, &opts.settings, loop.Tools(), txID, action)
		},
		Reset: func() {
			resetAgentTxSession(loop.Tools())
			guard.reset()
		},
	})
}

// pendingTxGuidanceLines renders the canonical unresolved-transaction badge
// and exact manual resolve commands for every terminal outcome. The session's
// active pointer marks ownership; remaining shadows are named foreign and all
// pending ids receive an explicit commit/abort line.
func pendingTxGuidanceLines(session *agenttx.Session, items []agenttx.PendingTransaction) []string {
	if len(items) == 0 {
		return nil
	}
	activeID := ""
	if session != nil {
		if active, ok := session.Active(); ok {
			activeID = strings.TrimSpace(active.TxID)
		}
	}
	primaryIndex := 0
	owned := false
	if activeID != "" {
		for i, item := range items {
			if strings.TrimSpace(item.TxID) == activeID {
				primaryIndex = i
				owned = true
				break
			}
		}
	}
	primary := items[primaryIndex]
	others := make([]string, 0, len(items))
	for i, item := range items {
		if i == primaryIndex {
			continue
		}
		if id := strings.TrimSpace(item.TxID); id != "" {
			others = append(others, id)
		}
	}
	badge := fmt.Sprintf("tx pending (%d files, %d typechanges)", primary.ChangedFiles, primary.TypeChanges)
	if !owned {
		badge += " · foreign"
	}
	if len(others) > 0 {
		badge += fmt.Sprintf(" · +%d more", len(others))
	}
	lines := []string{badge}
	ids := make([]string, 0, len(items))
	if id := strings.TrimSpace(primary.TxID); id != "" {
		ids = append(ids, id)
	}
	ids = append(ids, others...)
	if len(ids) == 0 {
		lines = append(lines, "tx commit <id> (apply) / tx abort <id> (discard) — pending tx id unavailable")
		return lines
	}
	for _, id := range ids {
		lines = append(lines, "  tx commit "+id+" (apply) / tx abort "+id+" (discard)")
	}
	return lines
}

// pendingTxGuidanceForSession probes the installed pending transaction seam.
func pendingTxGuidanceForSession(ctx context.Context, toolSet []agent.Tool) []string {
	session := toolSetTransactionSession(toolSet)
	if session == nil {
		return nil
	}
	base := ctx
	if base == nil || base.Err() != nil {
		// The run context may already be cancelled when the terminal outcome
		// is CANCELLED; reporting remaining uncommitted work must still probe.
		base = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(base, 5*time.Second)
	defer cancel()
	items, err := session.PendingTransactions(probeCtx)
	if err != nil || len(items) == 0 {
		return nil
	}
	return pendingTxGuidanceLines(session, items)
}

// printPendingTxGuidance writes the canonical unresolved-transaction lines on
// terminal outcomes that do not carry the TUI footer.
func printPendingTxGuidance(ctx context.Context, out io.Writer, toolSet []agent.Tool) {
	if out == nil {
		return
	}
	for _, line := range pendingTxGuidanceForSession(ctx, toolSet) {
		_, _ = fmt.Fprintln(out, line)
	}
}

// installAgentTxRunSelection wires the per-run auto policy into the TUI.
func installAgentTxRunSelection(program *tui.Program, opts *options, loop *agent.Loop) {
	if program == nil || opts == nil || loop == nil {
		return
	}
	program.SetAgentTxRunStartHandler(func(intent workspace.IntentContract, authority string) string {
		return applyAgentTxRun(opts.root, &opts.settings, loop.Tools(), intent, authority)
	})
}

// promptAgentTxGuard prints the plain-REPL pending-transaction warning and
// returns the chosen action. The default/empty answer leaves the transaction
// pending (detach) because it is non-destructive.
func promptAgentTxGuard(reader interface {
	ReadString(byte) (string, error)
}, out interface {
	Write([]byte) (int, error)
}, pending agenttx.PendingTransaction) (string, bool) {
	noun := "files"
	if pending.ChangedFiles == 1 {
		noun = "file"
	}
	_, _ = fmt.Fprintf(out, "\nwarning: agent-tx transaction %s has %d staged %s pending (%d typechanges).\n",
		pending.TxID, pending.ChangedFiles, noun, pending.TypeChanges)
	if pending.TypeChanges > 0 {
		paths := strings.Join(pending.TypeChangePaths, ", ")
		if paths == "" {
			paths = fmt.Sprintf("%d staged paths", pending.TypeChanges)
		}
		_, _ = fmt.Fprintf(out, "warning: symlink/file typechange on %s; discard or restore the symlinks before commit (tx abort %s).\n",
			paths, pending.TxID)
	}
	for {
		_, _ = fmt.Fprint(out, "  commit first [c] (tx commit) · abort [a] (tx abort) · continue detached leaving it pending [d] · cancel [q]: ")
		line, err := reader.ReadString('\n')
		if err != nil && strings.TrimSpace(line) == "" {
			return "", false
		}
		switch strings.ToLower(strings.TrimSpace(line)) {
		case "c", "commit":
			return tui.AgentTxGuardCommit, true
		case "a", "abort":
			return tui.AgentTxGuardAbort, true
		case "d", "detach", "continue", "":
			return tui.AgentTxGuardDetach, true
		case "q", "esc", "escape":
			return "", false
		default:
			_, _ = fmt.Fprintln(out, "choose c, a, d, or q")
		}
	}
}
