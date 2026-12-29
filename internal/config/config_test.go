package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestModelIDSplitsProviderAndID(t *testing.T) {
	cases := []struct {
		name     string
		value    string
		provider string
		id       string
		ok       bool
	}{
		{"well formed", "anthropic/claude-sonnet-4-5", "anthropic", "claude-sonnet-4-5", true},
		{"empty", "", "", "", false},
		{"no separator", "claude-sonnet-4-5", "", "", false},
		{"trailing slash", "anthropic/", "", "", false},
		{"leading slash", "/claude", "", "", false},
		{"multiple slashes", "a/b/c", "a", "b/c", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			provider, id, ok := Settings{Model: tc.value}.ModelID()
			if ok != tc.ok {
				t.Fatalf("ok = %v, want %v", ok, tc.ok)
			}
			if provider != tc.provider || id != tc.id {
				t.Errorf("got %q/%q, want %q/%q", provider, id, tc.provider, tc.id)
			}
		})
	}
}

func TestTaskRailPreferenceDefaultsEnabled(t *testing.T) {
	if !(Settings{}).TaskRailEnabled() {
		t.Fatal("an omitted taskRail must default to enabled")
	}
	off := false
	if (Settings{TaskRail: &off}).TaskRailEnabled() {
		t.Fatal("an explicit taskRail:false must disable the rail")
	}
	on := true
	if !(Settings{TaskRail: &on}).TaskRailEnabled() {
		t.Fatal("an explicit taskRail:true must keep the rail enabled")
	}
}

func TestTaskRailPreferenceRoundTrips(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	off := false
	want := Default()
	want.TaskRail = &off
	if err := Save(want); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.TaskRailEnabled() {
		t.Fatal("a persisted taskRail:false was not read back")
	}
}

func TestFinalSyntaxSettingsDefaultOffAndRoundTrip(t *testing.T) {
	if Default().FinalSyntax != nil {
		t.Fatal("Default() must keep external JS/TS syntax fallback off")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	want := Default()
	want.FinalSyntax = &FinalSyntaxSettings{ExternalJSFallback: true}
	if err := Save(want); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.FinalSyntax == nil || !got.FinalSyntax.ExternalJSFallback {
		t.Fatalf("finalSyntax round-trip = %+v, want externalJSFallback enabled", got.FinalSyntax)
	}
}

func TestAgentTxSettingsOffAndRoundTrips(t *testing.T) {
	if Default().AgentTx.IsEnabled() {
		t.Fatal("Default() must keep agent-tx off")
	}
	if (Settings{}).AgentTx.IsEnabled() {
		t.Fatal("an omitted agentTx block must keep agent-tx off")
	}
	if Default().AgentTx != nil && Default().AgentTx.AutoApply {
		t.Fatal("Default() must keep autoApply off")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	enabled := true
	want := Default()
	want.AgentTx = &AgentTxSettings{
		Enabled: &enabled, Binary: "tx", Backend: "copy", Mode: "strict", AutoApply: true,
	}
	if err := Save(want); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !got.AgentTx.IsEnabled() || got.AgentTx.Binary != "tx" || got.AgentTx.Backend != "copy" ||
		got.AgentTx.Mode != "strict" || !got.AgentTx.AutoApply || !got.AgentTx.IsStrict() {
		t.Fatalf("agentTx round-trip = %+v", got.AgentTx)
	}
}

func TestAgentTxSelectionPolicyRoundTripsAndKeepsLegacyEnabled(t *testing.T) {
	if got := (Settings{}).AgentTx.SelectionPolicy(); got != AgentTxSelectionDisabled {
		t.Fatalf("omitted selection policy = %q, want disabled", got)
	}
	on := true
	legacy := &AgentTxSettings{Enabled: &on}
	if got := legacy.SelectionPolicy(); got != AgentTxSelectionEnabled || !legacy.IsEnabled() {
		t.Fatalf("legacy enabled policy = %q enabled=%v, want enabled", got, legacy.IsEnabled())
	}
	auto := &AgentTxSettings{Selection: AgentTxSelectionAuto, Enabled: &on}
	if got := auto.SelectionPolicy(); got != AgentTxSelectionAuto || auto.IsEnabled() || !auto.IsAuto() {
		t.Fatalf("explicit auto policy = %q enabled=%v auto=%v, want auto", got, auto.IsEnabled(), auto.IsAuto())
	}
	if got := NormalizeAgentTxSelection("bogus"); got != AgentTxSelectionDisabled {
		t.Fatalf("unknown selection = %q, want disabled", got)
	}

	home := t.TempDir()
	t.Setenv("HOME", home)
	want := Default()
	want.AgentTx = &AgentTxSettings{
		Selection: AgentTxSelectionAuto, Binary: "tx", Mode: "strict",
	}
	if err := Save(want); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.AgentTx == nil || got.AgentTx.SelectionPolicy() != AgentTxSelectionAuto ||
		got.AgentTx.Binary != "tx" || !got.AgentTx.IsStrict() {
		t.Fatalf("agentTx selection round-trip = %+v", got.AgentTx)
	}
}

func TestSandboxIsolationDefaultsOffAndRoundTrips(t *testing.T) {
	if Default().SandboxIsolation {
		t.Fatal("Default() must keep BUILD sandbox isolation off")
	}
	if (Settings{}).SandboxIsolation {
		t.Fatal("an omitted sandboxIsolation must default to false")
	}

	home := t.TempDir()
	t.Setenv("HOME", home)
	want := Default()
	want.SandboxIsolation = true
	if err := Save(want); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !got.SandboxIsolation {
		t.Fatal("a persisted sandboxIsolation:true was not read back")
	}
}

// TestCleanupPreferenceDefaultsOffAndRoundTrips pins the safe default and the
// persisted shape used by /settings and `ohgo clean`.
func TestCleanupPreferenceDefaultsOffAndRoundTrips(t *testing.T) {
	if (Settings{}).AutoPruneEnabled() {
		t.Fatal("an omitted cleanup preference must not prune automatically")
	}
	if got := (Settings{}).KeepRecentSessions(); got != DefaultKeepRecent {
		t.Fatalf("default keep = %d, want %d", got, DefaultKeepRecent)
	}

	home := t.TempDir()
	t.Setenv("HOME", home)
	settings := Default()
	settings.SetCleanup(true, 4)
	if err := Save(settings); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !got.AutoPruneEnabled() {
		t.Fatal("auto-prune did not survive the round trip")
	}
	if keep := got.KeepRecentSessions(); keep != 4 {
		t.Fatalf("keep = %d, want 4", keep)
	}
}

func TestCleanupKeepRecentRejectsNonPositive(t *testing.T) {
	zero := 0
	negative := -3
	for _, value := range []*int{&zero, &negative} {
		settings := Settings{Cleanup: &CleanupSettings{KeepRecent: value}}
		if got := settings.KeepRecentSessions(); got != DefaultKeepRecent {
			t.Errorf("keep = %d for %d, want the default", got, *value)
		}
	}
}

func TestApprovalForPrefersAutoApproveOverDeny(t *testing.T) {
	// A user who lists a tool in AutoApprove has overridden an explicit deny;
	// silently prompting again would make the override useless.
	settings := Settings{
		Approvals:   map[string]string{"bash": "deny"},
		AutoApprove: []string{"bash"},
	}
	policy, found := settings.ApprovalFor("bash")
	if !found {
		t.Fatal("bash was not found")
	}
	if policy != "allow" {
		t.Errorf("policy = %q, want allow", policy)
	}
}

func TestApprovalForIsCaseInsensitive(t *testing.T) {
	settings := Settings{AutoApprove: []string{"  Bash  "}}
	policy, found := settings.ApprovalFor("bash")
	if !found || policy != "allow" {
		t.Errorf("got (%q, %v), want (\"allow\", true)", policy, found)
	}
}

func TestApprovalForReportsUnknownTool(t *testing.T) {
	if _, found := (Settings{}).ApprovalFor("read"); found {
		t.Error("expected an unknown tool to report no policy")
	}
}

func TestLoadReturnsErrNotFoundForMissingFile(t *testing.T) {
	// Load reads the real home directory, so the test must point HOME at an
	// empty directory or a developer's own ~/.ohgo/settings.json decides the
	// outcome.
	home := t.TempDir()
	t.Setenv("HOME", home)
	settings, err := Load(t.TempDir())
	if err != ErrNotFound {
		t.Fatalf("error = %v, want ErrNotFound", err)
	}
	// Defaults must still be usable when no file exists. MaxTokens is
	// deliberately zero: the resolved model's ceiling is the per-run budget,
	// and a flat default would truncate large tool-call arguments.
	if settings.MaxTokens != 0 {
		t.Errorf("default max tokens = %d, want 0 (model ceiling)", settings.MaxTokens)
	}
	if settings.ThemePreference() != ThemeAuto {
		t.Errorf("default theme = %q, want auto", settings.ThemePreference())
	}
}

func TestLoadRejectsMalformedJSON(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Join(home, ".ohgo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".ohgo", "settings.json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(""); err == nil {
		t.Fatal("expected malformed JSON to fail")
	}
}

func TestSaveRoundTrips(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	want := Settings{
		Model:           "openai/gpt-5",
		MaxTokens:       4096,
		Reasoning:       true,
		ReasoningEffort: "high",
		Approvals:       map[string]string{"bash": "prompt"},
	}
	if err := Save(want); err != nil {
		t.Fatalf("Save: %v", err)
	}

	got, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.Model != want.Model {
		t.Errorf("model = %q, want %q", got.Model, want.Model)
	}
	if got.MaxTokens != want.MaxTokens {
		t.Errorf("maxTokens = %d, want %d", got.MaxTokens, want.MaxTokens)
	}
	if !got.Reasoning {
		t.Error("reasoning was lost")
	}
	if got.Approvals["bash"] != "prompt" {
		t.Errorf("approvals = %v, want bash:prompt", got.Approvals)
	}
}

func TestUserDefaultsRoundTripsUnderLegacyKey(t *testing.T) {
	// The machine-wide default name is global presentation metadata: it must
	// survive a save/load cycle without disturbing the rest of the document.
	// The on-disk key stays "identity" so files written by an earlier build
	// remain readable.
	home := t.TempDir()
	t.Setenv("HOME", home)

	want := Default()
	want.Model = "openai/gpt-5"
	want.UserDefaults.Name = "Jack"
	if err := Save(want); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.GlobalName() != "Jack" {
		t.Errorf("name = %q, want Jack", got.GlobalName())
	}
	if got.Model != "openai/gpt-5" {
		t.Errorf("model = %q, want it preserved alongside the default name", got.Model)
	}

	// A settings file from an earlier build uses the same key.
	raw, err := os.ReadFile(filepath.Join(home, ".ohgo", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"identity"`) {
		t.Errorf("saved settings lost the legacy key: %s", raw)
	}
}

func TestGlobalNameTrimsAndDefaultsEmpty(t *testing.T) {
	if got := (Settings{}).GlobalName(); got != "" {
		t.Errorf("empty settings: got %q, want empty", got)
	}
	s := Settings{}
	s.UserDefaults.Name = "  Alex  "
	if got := s.GlobalName(); got != "Alex" {
		t.Errorf("got %q, want Alex", got)
	}
}
