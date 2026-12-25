package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
)

// A /settings toggle changes only agentTx.enabled, preserves the other
// agent-tx fields, and applies to the live shell tool without rebuilding.
func TestAgentTxTogglePersistsSingleSettingAndAppliesLive(t *testing.T) {
	txBinary := agentTxTestBinary(t)
	t.Setenv("HOME", t.TempDir())
	clearAgentTxEnv(t)
	root := t.TempDir()
	settings := config.Default()
	off := false
	settings.AgentTx = &config.AgentTxSettings{
		Enabled:   &off,
		Binary:    txBinary,
		Policy:    "company.policy",
		Backend:   "copy",
		Mode:      "auto",
		AutoApply: true,
	}
	if err := config.Save(settings); err != nil {
		t.Fatalf("save settings: %v", err)
	}
	opts := testOptions(t, root, 1)
	opts.settings = settings
	opts.autoApprove = true
	opts.setAuthority(workspace.Build)
	opts.security = opts.newSecurityGate(nil)

	registry := ai.NewRegistry()
	toolSet := buildTools(opts, registry)
	var bash *tools.BashTool
	for _, tool := range toolSet {
		if typed, ok := tool.(*tools.BashTool); ok {
			bash = typed
			break
		}
	}
	if bash == nil {
		t.Fatal("buildTools did not construct a bash tool")
	}
	loop, err := agent.New(agent.Config{
		Model:     catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream:    func(context.Context, ai.Request) (*ai.Stream, error) { return nil, nil },
		Tools:     toolSet,
		Authorize: opts.security,
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}

	if got := agentTxRuntimeStatus(root, opts.settings); got != agentTxStatusDisabled {
		t.Fatalf("initial status = %q, want disabled", got)
	}
	if bash.AgentTxConfig() != nil {
		t.Fatal("a disabled setting attached agent-tx to the shell tool")
	}

	handler := agentTxToggleHandler(&opts, loop)
	status, locked, err := handler(true)
	if err != nil {
		t.Fatalf("enable toggle: %v", err)
	}
	if status != agentTxStatusEnabled || locked {
		t.Fatalf("enable result = (%q, locked=%v), want enabled/unlocked", status, locked)
	}
	cfg := bash.AgentTxConfig()
	if cfg == nil || !cfg.Enabled || cfg.Binary != txBinary || cfg.Backend != "copy" ||
		cfg.Policy != filepath.Join(root, "company.policy") || cfg.Mode != "auto" || !cfg.AutoApply {
		t.Fatalf("live agent-tx config = %+v, want the toggled enabled config with preserved fields", cfg)
	}

	// The persisted JSON changes only agentTx.enabled and keeps every sibling
	// field the user configured.
	path, err := config.Path("")
	if err != nil {
		t.Fatalf("config path: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read settings: %v", err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("decode settings: %v", err)
	}
	var tx map[string]any
	if err := json.Unmarshal(raw["agentTx"], &tx); err != nil {
		t.Fatalf("decode agentTx: %v", err)
	}
	if enabled, _ := tx["enabled"].(bool); !enabled {
		t.Fatalf("persisted agentTx.enabled = %v, want true", tx["enabled"])
	}
	for key, want := range map[string]any{
		"binary": txBinary, "policy": "company.policy", "backend": "copy",
		"mode": "auto", "autoApply": true,
	} {
		if got := tx[key]; got != want {
			t.Errorf("persisted agentTx.%s = %v, want %v", key, got, want)
		}
	}
	if !strings.Contains(string(data), `"agentTx"`) {
		t.Fatal("settings file lacks the agentTx block")
	}

	// Toggling off detaches the optional boundary again.
	status, _, err = handler(false)
	if err != nil {
		t.Fatalf("disable toggle: %v", err)
	}
	if status != agentTxStatusDisabled || bash.AgentTxConfig() != nil {
		t.Fatalf("disable result = %q live=%v, want disabled/nil", status, bash.AgentTxConfig())
	}

	// An active transaction locks the toggle and never mutates settings.
	session := toolSetTransactionSession(loop.Tools())
	if session == nil {
		t.Fatal("bash tool has no shared transaction session")
	}
	session.SetActive("tx-settings-test", filepath.Join(root, "shadow"), nil)
	if !agentTxTransactionActive(loop.Tools()) {
		t.Fatal("active transaction was not observed")
	}
	status, locked, err = handler(true)
	if err == nil || !locked {
		t.Fatalf("locked toggle = (%q, locked=%v, err=%v), want refusal", status, locked, err)
	}
	if bash.AgentTxConfig() != nil {
		t.Fatal("locked toggle attached agent-tx")
	}
}

func TestAgentTxRuntimeStatusFallbackAndEnvOverride(t *testing.T) {
	clearAgentTxEnv(t)
	root := t.TempDir()
	on := true
	settings := config.Default()
	settings.AgentTx = &config.AgentTxSettings{
		Enabled: &on,
		Binary:  filepath.Join(root, "missing-tx"),
		Mode:    "auto",
	}
	if got := agentTxRuntimeStatus(root, settings); got != agentTxStatusFallback {
		t.Fatalf("missing auto binary status = %q, want fallback", got)
	}
	t.Setenv("OHGO_AGENT_TX", "0")
	if got := agentTxRuntimeStatus(root, settings); got != agentTxStatusEnvOverride {
		t.Fatalf("env override status = %q, want env override", got)
	}
}

func TestAgentTxSetEnabledPreservesUnsetSettings(t *testing.T) {
	settings := config.Default()
	setAgentTxEnabled(&settings, true)
	if settings.AgentTx == nil || settings.AgentTx.Enabled == nil || !*settings.AgentTx.Enabled {
		t.Fatalf("setAgentTxEnabled did not record enabled: %+v", settings.AgentTx)
	}
	if settings.AgentTx.Binary != "" || settings.AgentTx.Mode != "" {
		t.Fatalf("setAgentTxEnabled altered sibling fields: %+v", settings.AgentTx)
	}
}
