package main

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/execution/agenttx"
)

// agentTxConfig resolves the opt-in agent-tx integration from settings and
// environment overrides. The binary is never resolved here: a missing `tx`
// surfaces as a per-command runtime error in the shell tool rather than
// disabling an explicitly configured boundary silently.
func agentTxConfig(root string, settings config.Settings) agenttx.Config {
	cfg := agenttx.Config{}
	if settings.AgentTx != nil {
		cfg.Enabled = settings.AgentTx.IsEnabled()
		cfg.Binary = strings.TrimSpace(settings.AgentTx.Binary)
		cfg.Policy = strings.TrimSpace(settings.AgentTx.Policy)
		cfg.Backend = strings.TrimSpace(settings.AgentTx.Backend)
	}
	if envSwitch("OHGO_AGENT_TX") {
		cfg.Enabled = true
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
	if cfg.Enabled && cfg.Binary == "" {
		cfg.Binary = "tx"
	}
	if cfg.Policy != "" && !filepath.IsAbs(cfg.Policy) {
		cfg.Policy = filepath.Join(root, cfg.Policy)
	}
	return cfg
}

// agentTxPointer returns a pointer only when the integration is enabled, so
// every tool keeps its historical direct path by default.
func agentTxPointer(cfg agenttx.Config) *agenttx.Config {
	if !cfg.Enabled {
		return nil
	}
	return &cfg
}
