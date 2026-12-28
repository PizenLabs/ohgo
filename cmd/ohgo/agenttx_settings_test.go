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
	"github.com/PizenLabs/ohgo/internal/execution/agenttx"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
)

func agentTxProbeBinary(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tx")
	script := "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 'tx test'; exit 0; fi\nexit 0\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func agentTxTestLoop(t *testing.T, opts *options) (*agent.Loop, []agent.Tool, *tools.BashTool) {
	t.Helper()
	opts.autoApprove = true
	opts.setAuthority(workspace.Build)
	opts.security = opts.newSecurityGate(nil)
	registry := ai.NewRegistry()
	toolSet := buildTools(*opts, registry)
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
	return loop, toolSet, bash
}

// The /settings row cycles disabled -> auto -> enabled -> disabled, changes
// only agentTx.selection, preserves sibling fields, and applies the live
// boundary without rebuilding the loop.
func TestAgentTxPolicyCyclesPersistsAndAppliesLive(t *testing.T) {
	txBinary := agentTxTestBinary(t)
	t.Setenv("HOME", t.TempDir())
	clearAgentTxEnv(t)
	root := t.TempDir()
	settings := config.Default()
	settings.AgentTx = &config.AgentTxSettings{
		Selection: config.AgentTxSelectionDisabled,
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
	loop, _, bash := agentTxTestLoop(t, &opts)

	policy, status, locked := agentTxSettingsView(root, opts.settings, loop.Tools())
	if policy != config.AgentTxSelectionDisabled || status != agentTxStatusDisabled || locked {
		t.Fatalf("initial view = (%q, %q, locked=%v), want disabled/disabled/unlocked", policy, status, locked)
	}
	if bash.AgentTxConfig() != nil {
		t.Fatal("a disabled setting attached agent-tx to the shell tool")
	}

	handler := agentTxPolicyToggleHandler(&opts, loop)
	next, status, locked, err := handler(config.AgentTxSelectionAuto)
	if err != nil {
		t.Fatalf("auto toggle: %v", err)
	}
	if next != config.AgentTxSelectionAuto || locked {
		t.Fatalf("auto result = (%q, locked=%v), want auto/unlocked", next, locked)
	}
	if status != agentTxStatusAuto {
		t.Fatalf("auto status = %q, want auto", status)
	}
	if bash.AgentTxConfig() != nil {
		t.Fatal("auto selection attached agent-tx before a run start")
	}
	assertAgentTxPersistedSelection(t, opts, "auto")

	next, status, locked, err = handler(config.AgentTxSelectionEnabled)
	if err != nil {
		t.Fatalf("enabled toggle: %v", err)
	}
	if next != config.AgentTxSelectionEnabled || status != agentTxStatusEnabled || locked {
		t.Fatalf("enabled result = (%q, %q, locked=%v)", next, status, locked)
	}
	cfg := bash.AgentTxConfig()
	if cfg == nil || !cfg.Enabled || cfg.Binary != txBinary || cfg.Backend != "copy" ||
		cfg.Policy != filepath.Join(root, "company.policy") || cfg.Mode != "auto" || !cfg.AutoApply {
		t.Fatalf("live agent-tx config = %+v, want the enabled config with preserved fields", cfg)
	}
	assertAgentTxPersistedSelection(t, opts, "enabled")

	next, _, _, err = handler(config.AgentTxSelectionDisabled)
	if err != nil {
		t.Fatalf("disabled toggle: %v", err)
	}
	if next != config.AgentTxSelectionDisabled || bash.AgentTxConfig() != nil {
		t.Fatalf("disabled result = %q live=%v, want disabled/nil", next, bash.AgentTxConfig())
	}
	assertAgentTxPersistedSelection(t, opts, "disabled")

	// An active transaction locks the toggle and never mutates settings.
	session := toolSetTransactionSession(loop.Tools())
	if session == nil {
		t.Fatal("bash tool has no shared transaction session")
	}
	session.SetActive("tx-settings-test", filepath.Join(root, "shadow"), []agenttx.FileChange{{Path: "a.go", Op: "modify"}})
	if !agentTxTransactionActive(loop.Tools()) {
		t.Fatal("active transaction was not observed")
	}
	_, status, locked, err = handler(config.AgentTxSelectionAuto)
	if err == nil || !locked {
		t.Fatalf("locked toggle = (%q, locked=%v, err=%v), want refusal", status, locked, err)
	}
	if bash.AgentTxConfig() != nil {
		t.Fatal("locked toggle attached agent-tx")
	}
	assertAgentTxPersistedSelection(t, opts, "disabled")
}

func assertAgentTxPersistedSelection(t *testing.T, opts options, want string) {
	t.Helper()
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
	if got := tx["selection"]; got != want {
		t.Fatalf("persisted agentTx.selection = %v, want %q", got, want)
	}
	if _, legacy := tx["enabled"]; legacy {
		t.Fatalf("persisted agentTx kept a stale legacy enabled field: %v", tx)
	}
	for key, expected := range map[string]any{
		"binary": opts.settings.AgentTx.Binary, "policy": "company.policy", "backend": "copy",
		"mode": "auto", "autoApply": true,
	} {
		if got := tx[key]; got != expected {
			t.Errorf("persisted agentTx.%s = %v, want %v", key, got, expected)
		}
	}
	if !strings.Contains(string(data), `"agentTx"`) {
		t.Fatal("settings file lacks the agentTx block")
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

// Auto selection keeps read-only/explanation turns and narrow single-file
// edits on the native shell, and enables the shadow boundary for multi-file
// changes and script-driven batch mutations.
func TestAgentTxAutoDecisionByTaskShape(t *testing.T) {
	clearAgentTxEnv(t)
	root := t.TempDir()
	cases := []struct {
		name      string
		text      string
		authority string
		shadow    bool
		reason    string
	}{
		{"explain", "Explain this project", "ask", false, "read-only"},
		{"explain-build", "Explain this project", "build", false, "explanation"},
		{"single-file", "Fix the typo in README.md", "build", false, "single-file edit"},
		{"multi-file", "Rename the Foo type to Bar in internal/a.go and internal/b.go", "build", true, "multi-file change"},
		{"refactor", "Refactor the parsing layer across internal/parser", "build", true, "multi-file change"},
		{"script-command", "./scripts/update-version.sh 0.1.12 --release", "build", true, "script-driven"},
		{"script-run", "run ./scripts/update-version.sh", "build", true, "script-driven"},
		{"check-command", "go test ./...", "build", false, "execution"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			intent := workspace.BuildIntentContract(tc.text)
			got := agentTxAutoDecision(intent, tc.authority, root)
			if got.Shadow != tc.shadow || got.Reason != tc.reason {
				t.Fatalf("decision(%q, %s) = %+v, want shadow=%v reason=%q",
					tc.text, tc.authority, got, tc.shadow, tc.reason)
			}
		})
	}
}

// The run-start auto policy applies once to the live tool, reports its
// resolved choice, falls back when tx is unavailable in auto mode, fails
// closed in strict mode, and never toggles while a transaction is active.
func TestAgentTxAutoRunSelection(t *testing.T) {
	clearAgentTxEnv(t)
	root := t.TempDir()
	probe := agentTxProbeBinary(t)
	settings := config.Default()
	settings.AgentTx = &config.AgentTxSettings{
		Selection: config.AgentTxSelectionAuto,
		Binary:    probe,
		Backend:   "copy",
		Mode:      "auto",
	}
	opts := testOptions(t, root, 1)
	opts.settings = settings
	_, toolSet, bash := agentTxTestLoop(t, &opts)

	single := workspace.BuildIntentContract("Fix the typo in README.md")
	label := applyAgentTxRun(root, &opts.settings, toolSet, single, "build")
	if label != "agent-tx: off (single-file edit)" {
		t.Fatalf("single-file label = %q", label)
	}
	if bash.AgentTxConfig() != nil {
		t.Fatal("single-file edit enabled agent-tx")
	}

	readOnly := workspace.BuildIntentContract("Refactor the parsing layer")
	label = applyAgentTxRun(root, &opts.settings, toolSet, readOnly, "ask")
	if label != "agent-tx: off (read-only)" || bash.AgentTxConfig() != nil {
		t.Fatalf("read-only = %q config=%+v, want off", label, bash.AgentTxConfig())
	}

	multi := workspace.BuildIntentContract("Rename the Foo type to Bar in internal/a.go and internal/b.go")
	label = applyAgentTxRun(root, &opts.settings, toolSet, multi, "build")
	if label != "agent-tx: shadow (multi-file change)" {
		t.Fatalf("multi-file label = %q", label)
	}
	if cfg := bash.AgentTxConfig(); cfg == nil || !cfg.Enabled {
		t.Fatalf("multi-file edit did not enable the shadow boundary: %+v", cfg)
	}

	// An active transaction freezes the boundary: the next run's evaluation
	// must not toggle the tool configuration underneath it.
	session := toolSetTransactionSession(toolSet)
	session.SetActive("tx-active", filepath.Join(root, "shadow"), []agenttx.FileChange{{Path: "a.go", Op: "modify"}})
	bash.SetAgentTxConfig(nil)
	label = applyAgentTxRun(root, &opts.settings, toolSet, multi, "build")
	if label != "" || bash.AgentTxConfig() != nil {
		t.Fatalf("active transaction was toggled: label=%q config=%+v", label, bash.AgentTxConfig())
	}
	session.Clear()

	// Missing tx in auto mode falls back to the native path; strict mode keeps
	// the boundary enabled so the tool fails closed.
	missing := config.Default()
	missing.AgentTx = &config.AgentTxSettings{
		Selection: config.AgentTxSelectionAuto,
		Binary:    filepath.Join(root, "missing-tx"),
		Mode:      "auto",
	}
	label = applyAgentTxRun(root, &missing, toolSet, multi, "build")
	if !strings.Contains(label, "tx unavailable") || bash.AgentTxConfig() != nil {
		t.Fatalf("missing auto binary = %q config=%+v, want fallback off", label, bash.AgentTxConfig())
	}
	strict := config.Default()
	strict.AgentTx = &config.AgentTxSettings{
		Selection: config.AgentTxSelectionAuto,
		Binary:    filepath.Join(root, "missing-tx"),
		Mode:      "strict",
	}
	label = applyAgentTxRun(root, &strict, toolSet, multi, "build")
	if label != "agent-tx: shadow (multi-file change)" {
		t.Fatalf("strict missing label = %q", label)
	}
	if cfg := bash.AgentTxConfig(); cfg == nil || !cfg.Enabled || !cfg.Strict() {
		t.Fatalf("strict missing must keep the boundary fail-closed: %+v", cfg)
	}
}

// A staged transaction with changed_files > 0 is detected from the session
// pointer or disk, and commit/abort/detach leave the host in the chosen state.
func TestAgentTxPendingGuardDetectsAndResolves(t *testing.T) {
	txBinary := agentTxTestBinary(t)
	clearAgentTxEnv(t)
	stage := func(t *testing.T) (string, options, []agent.Tool, *tools.BashTool, string) {
		t.Helper()
		root := t.TempDir()
		opts := testOptions(t, root, 1)
		opts.settings.AgentTx = &config.AgentTxSettings{
			Selection: config.AgentTxSelectionEnabled,
			Binary:    txBinary,
			Backend:   "copy",
			Mode:      "auto",
		}
		_, toolSet, bash := agentTxTestLoop(t, &opts)
		result := bash.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
			"command": "printf 'staged\\n' > staged.txt",
		})
		if result.IsError || result.TransactionOutcome != agent.TransactionActive || result.TransactionID == "" {
			t.Fatalf("staging command failed: outcome=%q tx=%q err=%v text=%s",
				result.TransactionOutcome, result.TransactionID, result.IsError, result.Text)
		}
		return root, opts, toolSet, bash, result.TransactionID
	}

	t.Run("detect-and-detach", func(t *testing.T) {
		root, opts, toolSet, _, txID := stage(t)
		guard := newAgentTxGuardState()
		pending, ok := guard.pending(root, opts.settings, toolSet)
		if !ok || pending.TxID != txID || pending.ChangedFiles != 1 {
			t.Fatalf("pending = %+v ok=%v, want tx %s with 1 file", pending, ok, txID)
		}

		// The disk scan still detects the active transaction after the
		// session pointer is forgotten (restart or detached pointer).
		resetAgentTxSession(toolSet)
		diskGuard := newAgentTxGuardState()
		pending, ok = diskGuard.pending(root, opts.settings, toolSet)
		if !ok || pending.TxID != txID || pending.ChangedFiles != 1 {
			t.Fatalf("disk pending = %+v ok=%v, want tx %s with 1 file", pending, ok, txID)
		}
		notice, err := diskGuard.resolve(root, &opts.settings, toolSet, txID, "detach")
		if err != nil || !strings.Contains(notice, "left pending") {
			t.Fatalf("detach resolve = %q err=%v", notice, err)
		}
		if _, ok := diskGuard.pending(root, opts.settings, toolSet); ok {
			t.Fatal("dismissed detached transaction was surfaced again in the same session")
		}
		if _, err := os.Stat(filepath.Join(root, "staged.txt")); err == nil {
			t.Fatal("detach applied staged bytes to the host")
		}
	})

	t.Run("commit", func(t *testing.T) {
		root, opts, toolSet, _, txID := stage(t)
		guard := newAgentTxGuardState()
		if _, ok := guard.pending(root, opts.settings, toolSet); !ok {
			t.Fatal("staged transaction was not detected")
		}
		notice, err := guard.resolve(root, &opts.settings, toolSet, txID, "commit")
		if err != nil || !strings.Contains(notice, "committed") {
			t.Fatalf("commit resolve = %q err=%v", notice, err)
		}
		data, err := os.ReadFile(filepath.Join(root, "staged.txt"))
		if err != nil || string(data) != "staged\n" {
			t.Fatalf("committed host file = %q err=%v", data, err)
		}
		if _, ok := guard.pending(root, opts.settings, toolSet); ok {
			t.Fatal("committed transaction remained pending")
		}
	})

	t.Run("abort", func(t *testing.T) {
		root, opts, toolSet, _, txID := stage(t)
		guard := newAgentTxGuardState()
		if _, ok := guard.pending(root, opts.settings, toolSet); !ok {
			t.Fatal("staged transaction was not detected")
		}
		notice, err := guard.resolve(root, &opts.settings, toolSet, txID, "abort")
		if err != nil || !strings.Contains(notice, "aborted") {
			t.Fatalf("abort resolve = %q err=%v", notice, err)
		}
		if _, err := os.Stat(filepath.Join(root, "staged.txt")); err == nil {
			t.Fatal("aborted transaction leaked staged bytes to the host")
		}
		if _, ok := guard.pending(root, opts.settings, toolSet); ok {
			t.Fatal("aborted transaction remained pending")
		}
	})
}
