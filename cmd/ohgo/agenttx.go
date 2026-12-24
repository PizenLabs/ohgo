package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/execution/agenttx"
)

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
