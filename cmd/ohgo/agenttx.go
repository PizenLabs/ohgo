package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/execution/agenttx"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/tui"
)

// agentTxStatusEnabled names what the host reports for the optional boundary.
const (
	agentTxStatusEnabled     = "enabled"
	agentTxStatusDisabled    = "disabled"
	agentTxStatusEnvOverride = "env override"
	agentTxStatusFallback    = "fallback"
)

// agentTxRuntimeStatus reports the effective optional execution boundary for
// the /settings projection: an environment override wins, a configured but
// unresolvable binary in auto mode is a fallback, and an unset opt-in is
// disabled. It never writes configuration.
func agentTxRuntimeStatus(root string, settings config.Settings) string {
	if _, set := envFlag("OHGO_AGENT_TX"); set {
		return agentTxStatusEnvOverride
	}
	res := resolveAgentTx(root, settings)
	if !res.Configured {
		return agentTxStatusDisabled
	}
	if res.Config.Enabled {
		return agentTxStatusEnabled
	}
	return agentTxStatusFallback
}

// setAgentTxEnabled changes only the single agentTx.enabled line of settings,
// preserving the binary, policy, backend, mode, and autoApply fields.
func setAgentTxEnabled(settings *config.Settings, enabled bool) {
	if settings == nil {
		return
	}
	if settings.AgentTx == nil {
		settings.AgentTx = &config.AgentTxSettings{}
	}
	value := enabled
	settings.AgentTx.Enabled = &value
}

// applyAgentTxRuntime pushes the resolved setting into the live shell tool so
// toggling /settings applies to the next command without rebuilding the loop.
func applyAgentTxRuntime(toolSet []agent.Tool, root string, settings config.Settings) {
	cfg := agentTxConfig(root, settings)
	for _, tool := range toolSet {
		if bash, ok := tool.(*tools.BashTool); ok {
			bash.SetAgentTxConfig(agentTxPointer(cfg))
		}
	}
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

func agentTxToggleHandler(opts *options, loop *agent.Loop) func(enabled bool) (string, bool, error) {
	return func(enabled bool) (string, bool, error) {
		if agentTxTransactionActive(loop.Tools()) {
			return agentTxRuntimeStatus(opts.root, opts.settings), true, fmt.Errorf("active transaction in progress")
		}
		if _, set := envFlag("OHGO_AGENT_TX"); set {
			return agentTxStatusEnvOverride, false, fmt.Errorf("OHGO_AGENT_TX overrides agentTx.enabled")
		}
		setAgentTxEnabled(&opts.settings, enabled)
		if err := config.Save(opts.settings); err != nil {
			return agentTxRuntimeStatus(opts.root, opts.settings), false, err
		}
		applyAgentTxRuntime(loop.Tools(), opts.root, opts.settings)
		return agentTxRuntimeStatus(opts.root, opts.settings), agentTxTransactionActive(loop.Tools()), nil
	}
}

// installAgentTxSettings wires the /settings Agent-TX row to the host's
// persistence and runtime seams. The row writes agentTx.enabled in
// ~/.ohgo/settings.json and is disabled while an active transaction exists.
func installAgentTxSettings(program *tui.Program, opts *options, loop *agent.Loop) {
	if program == nil || opts == nil || loop == nil {
		return
	}
	provider := func() (string, bool) {
		return agentTxRuntimeStatus(opts.root, opts.settings), agentTxTransactionActive(loop.Tools())
	}
	program.SetAgentTxStateProvider(provider)
	status, locked := provider()
	program.SetAgentTxState(status, locked)
	program.SetAgentTxChangedHandler(agentTxToggleHandler(opts, loop))
}

// agentTxResolution is the resolved runtime wiring for the agent-tx boundary.
//
// Configured records the user's opt-in intent (settings or env). Config may
// have Enabled=false after resolution: in auto mode a missing tx binary falls
// back silently to the native shell, while strict mode keeps Enabled=true so
// the shell tool fails closed with a named error instead of falling back.
type agentTxResolution struct {
	Config     agenttx.Config
	Configured bool
	Mode       string
	BinaryPath string
	BinaryErr  error
}

// resolveAgentTx resolves the opt-in agent-tx integration from settings and
// environment overrides, including binary availability and the auto/strict
// contract.
func resolveAgentTx(root string, settings config.Settings) agentTxResolution {
	cfg := agenttx.Config{}
	if settings.AgentTx != nil {
		cfg.Enabled = settings.AgentTx.IsEnabled()
		cfg.Binary = strings.TrimSpace(settings.AgentTx.Binary)
		cfg.Policy = strings.TrimSpace(settings.AgentTx.Policy)
		cfg.Backend = strings.TrimSpace(settings.AgentTx.Backend)
		cfg.Mode = strings.TrimSpace(settings.AgentTx.Mode)
		cfg.AutoApply = settings.AgentTx.AutoApply
	}
	// Tri-state env switch: OHGO_AGENT_TX=1 enables and =0 disables even when
	// settings opted in, so a standalone machine can force the native shell.
	if enabled, set := envFlag("OHGO_AGENT_TX"); set {
		cfg.Enabled = enabled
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
	if cfg.Enabled && cfg.Binary == "" {
		cfg.Binary = "tx"
	}
	if cfg.Policy != "" && !filepath.IsAbs(cfg.Policy) {
		cfg.Policy = filepath.Join(root, cfg.Policy)
	}

	resolution := agentTxResolution{Config: cfg, Configured: cfg.Enabled, Mode: cfg.Mode}
	if !cfg.Enabled {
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
	return resolution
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
		return doctorReport{
			Section: doctorSectionIntelligence,
			Name:    "agent-tx",
			Status:  doctorStatusOK,
			Detail: fmt.Sprintf("enabled via %s (mode %s, autoApply=%t)",
				compactPath(res.BinaryPath, 40), res.Mode, res.Config.AutoApply),
			Verbose: fmt.Sprintf("binary=%s mode=%s backend=%s autoApply=%t policy=%s",
				res.BinaryPath, res.Mode, res.Config.Backend, res.Config.AutoApply, res.Config.Policy),
		}
	}
}
