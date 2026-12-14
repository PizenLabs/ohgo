package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/control/budget"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
	"github.com/PizenLabs/ohgo/internal/security"
)

// liveE2EApp is the deterministic battle page: Attack click moves HP
// 40 → 30. Broken variant (path /broken) accepts the click and does
// nothing, so tests can separate dispatch success from transition truth.
func liveE2EApp(t *testing.T) *httptest.Server {
	t.Helper()
	page := func(broken bool) string {
		action := "document.getElementById('hp').textContent = String(Number(document.getElementById('hp').textContent) - 10);"
		if broken {
			action = "void 0;"
		}
		return `<!doctype html><html><head><title>Battle</title></head><body>` +
			`<div id="hp">40</div><button id="attack">Attack</button>` +
			`<script>document.getElementById('attack').addEventListener('click', function(){ ` + action + ` });</script>` +
			`</body></html>`
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, page(r.URL.Path == "/broken"))
	}))
	t.Cleanup(server.Close)
	return server
}

func liveE2EBinary(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("real browser E2E")
	}
	binary := ""
	for _, candidate := range []string{
		os.Getenv("OHGO_CHROMIUM"), os.Getenv("OHGO_BROWSER"),
		"chromium", "google-chrome", "google-chrome-stable", "chrome",
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"/Applications/Chromium.app/Contents/MacOS/Chromium",
	} {
		if candidate == "" {
			continue
		}
		if _, err := exec.LookPath(candidate); err == nil {
			binary = candidate
			break
		}
	}
	if binary == "" {
		t.Skip("no headless browser binary on this host")
	}
	// A binary can exist and still fail to start in a container that denies
	// the namespaces Chromium's zygote needs. The live E2E is optional, so a
	// real launch decides: skip the host rather than pin its inability as a
	// failing call sequence.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, "<!doctype html><title>probe</title><p>ok</p>")
	}))
	defer server.Close()
	tool := tools.NewLiveBrowserTool(tools.LiveBrowserConfig{BrowserPath: binary})
	defer tool.CloseSessions()
	result := tool.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"operation": "open", "url": server.URL + "/",
	})
	if !result.IsError {
		return
	}
	if result.FailureClass == agent.ToolFailureStart {
		t.Skipf("real browser unavailable: %s", result.Text)
	}
	t.Fatalf("live browser launch probe failed: %s (%s)", result.Text, result.FailureClass)
}

// The real FUZZ path: the loop runs under FUZZ authority, the gate admits
// every proposal, the provider drives Chromium against a local app, and
// the verdict comes from observed state — the assert PASS at HP 30, not
// from the click merely dispatching. The model is scripted; this proves
// the loop/gate/provider integration, not live-LLM navigation judgement.
func TestFuzzLiveBrowserE2E(t *testing.T) {
	liveE2EBinary(t)
	root := t.TempDir()
	server := liveE2EApp(t)

	// Register through the real default path (no browser block) so this test
	// also covers the wiring that a live acceptance run depended on.
	opts := testOptions(t, root, 1)
	toolSet := buildTools(opts, ai.NewRegistry())
	var live agent.Tool
	for _, candidate := range toolSet {
		if candidate.Name() == "browser_live" {
			live = candidate
		}
	}
	if live == nil {
		t.Fatal("browser_live missing from a default session's tools")
	}
	closer, ok := live.(interface{ CloseSessions() })
	if !ok {
		t.Fatal("browser_live does not expose session cleanup")
	}
	defer closer.CloseSessions()

	b := budget.New(budget.Limits{
		Turns: 8, ModelCalls: 8, ToolCalls: 16,
		ExternalCalls: 16, ExternalBytes: 1 << 20,
	})
	loop, err := agent.New(agent.Config{
		Model: catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream: scriptedCompletionStream(
			phase6Batch(ai.ToolCall{ID: "l1", Name: "browser_live", Arguments: map[string]any{
				"operation": "open", "url": server.URL + "/",
			}}),
			phase6Batch(ai.ToolCall{ID: "l2", Name: "browser_live", Arguments: map[string]any{
				"operation": "observe", "selectors": []any{"#hp"},
			}}),
			phase6Batch(ai.ToolCall{ID: "l3", Name: "browser_live", Arguments: map[string]any{
				"operation": "act", "action": "click", "selector": "#attack",
			}}),
			phase6Batch(ai.ToolCall{ID: "l4", Name: "browser_live", Arguments: map[string]any{
				"operation": "assert", "selector": "#hp", "kind": "number_equals", "expected": float64(30),
			}}),
			phase6Batch(ai.ToolCall{ID: "l5", Name: "browser_live", Arguments: map[string]any{
				"operation": "capture",
			}}),
			phase6Batch(ai.ToolCall{ID: "l6", Name: "browser_live", Arguments: map[string]any{
				"operation": "close",
			}}),
			stopMessage(),
		),
		Tools:     toolSet,
		Budget:    b,
		MaxTurns:  10,
		Authorize: phase6Gate(root, workspace.Fuzz),
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}

	turns, err := loop.Run(context.Background(), []agent.Message{agent.UserMessage{
		Text: "FUZZ the battle page: attack and verify enemy HP drops from 40 to 30",
	}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	// The loop reports one turn per model batch; flatten them into the
	// single bounded navigation sequence under test.
	var results []agent.ToolOutcome
	for _, turn := range turns {
		results = append(results, turn.Results...)
	}
	if len(results) != 6 {
		t.Fatalf("results = %d across %d turns, want the bounded 6-call script", len(results), len(turns))
	}
	wantCaps := []security.Capability{
		security.CapabilityExternalBrowserRead,
		security.CapabilityExternalBrowserRead,
		security.CapabilityExternalBrowserExecute,
		security.CapabilityExternalBrowserRead,
		security.CapabilityExternalBrowserRead,
		security.CapabilityExternalBrowserRead,
	}
	for i, outcome := range results {
		if outcome.Result.IsError {
			t.Fatalf("call %d failed: %s (%s)", i, outcome.Result.Text, outcome.Result.FailureClass)
		}
		if outcome.Authorization == nil || outcome.Authorization.Capability != wantCaps[i] {
			t.Fatalf("call %d authorization = %+v, want capability %s", i, outcome.Authorization, wantCaps[i])
		}
		if outcome.Result.Mutates {
			t.Fatalf("call %d claimed a repository mutation", i)
		}
		details, _ := outcome.Result.Details.(map[string]any)
		if ms, ok := details["duration_ms"].(int64); ok {
			t.Logf("call %d (%s) %dms", i, outcome.Authorization.Capability, ms)
		}
	}

	assertDetails, _ := results[3].Result.Details.(map[string]any)
	if assertDetails["verdict"] != "PASS" || assertDetails["observed"] != "30" {
		t.Fatalf("assert details = %v, want PASS at observed 30", assertDetails)
	}
	// The real loop must credit the assertion as the check after the change;
	// otherwise completion cannot close a BUILD → browser-verify cycle.
	if !results[3].Result.Verifies || results[3].Result.Verification == nil {
		t.Fatal("the passing assert carried no verification evidence into the loop")
	}
	if results[3].Result.Verification.Class != agent.VerificationBehavioral {
		t.Fatalf("assert verification class = %s, want BEHAVIORAL", results[3].Result.Verification.Class)
	}
	captureDetails, _ := results[4].Result.Details.(map[string]any)
	shotPath, _ := captureDetails["screenshot_path"].(string)
	if shotPath == "" {
		t.Fatalf("capture details missing screenshot_path: %v", captureDetails)
	}
	if filepath.Ext(shotPath) != ".png" {
		t.Fatalf("screenshot path %q is not .png", shotPath)
	}
	if _, err := os.Stat(shotPath); err != nil {
		t.Fatalf("screenshot missing: %v", err)
	}

	// Five provider-touching calls charge the external dimension; close is
	// local cleanup and charges nothing.
	if got := b.Snapshot().Used.ExternalCalls; got != 5 {
		t.Fatalf("external calls charged = %d, want 5", got)
	}
}

// The gate is the authority boundary: ASK never acts, FUZZ and BUILD may
// act after approval, and observation stays a read in every workspace.
func TestLiveBrowserGateAuthorityByWorkspace(t *testing.T) {
	root := t.TempDir()
	tool := tools.NewLiveBrowserTool(tools.LiveBrowserConfig{})
	defer tool.CloseSessions()
	act := externalTestCall("a1", "browser_live", map[string]any{
		"operation": "act", "action": "click", "selector": "#attack",
	})
	observe := externalTestCall("o1", "browser_live", map[string]any{"operation": "observe"})

	ask := phase6Gate(root, workspace.Ask).Evaluate(act, tool)
	if !ask.Guarded() {
		t.Fatalf("ASK act outcome = %s, want GUARDED", ask.Outcome)
	}
	if askRead := phase6Gate(root, workspace.Ask).Evaluate(observe, tool); askRead.Guarded() {
		t.Fatalf("ASK observe outcome = %s, want admitted", askRead.Outcome)
	}
	for _, ws := range []workspace.Workspace{workspace.Fuzz, workspace.Build} {
		decision := phase6Gate(root, ws).Evaluate(act, tool)
		if decision.Guarded() || decision.Outcome == security.OutcomeDeny {
			t.Fatalf("%s act outcome = %s (%s), want admitted past the workspace guard", ws, decision.Outcome, decision.Reason)
		}
		if decision.Capability != security.CapabilityExternalBrowserExecute {
			t.Fatalf("%s act capability = %s, want %s", ws, decision.Capability, security.CapabilityExternalBrowserExecute)
		}
		if decision.Mutates {
			t.Fatalf("%s act claimed a repository mutation", ws)
		}
	}
}

// securityRequest classifies act as external execution: medium risk (it
// needs approval), not a workspace mutation, scoped to the session host.
func TestSecurityRequestClassifiesLiveBrowser(t *testing.T) {
	root := t.TempDir()
	tool := tools.NewLiveBrowserTool(tools.LiveBrowserConfig{})

	req := securityRequest(root, tool, map[string]any{
		"operation": "act", "action": "click", "selector": "#attack", "session": "default",
	}, "l1", "", "")
	if req.Capability != security.CapabilityExternalBrowserExecute {
		t.Fatalf("capability = %s", req.Capability)
	}
	if req.Risk != security.RiskMedium || req.Mutates {
		t.Fatalf("risk/mutates = %s/%v, want MEDIUM/false", req.Risk, req.Mutates)
	}

	req = securityRequest(root, tool, map[string]any{
		"operation": "open", "url": "https://example.com/",
	}, "l2", "", "")
	if req.Capability != security.CapabilityExternalBrowserRead || req.Risk != security.RiskMedium {
		t.Fatalf("open classified as %s/%s, want read/medium", req.Capability, req.Risk)
	}
	if !strings.Contains(req.Summary, "operation=open") {
		t.Fatalf("open summary = %q, want the operation named", req.Summary)
	}
}

// Registration is unconditional: the tool starts no process until open, and
// a default session is already restricted to loopback dev servers. A model
// asked to verify a locally served site must be able to select it; the GET
// browser stays opt-in because it needs an explicit host trust decision.
func TestLiveBrowserRegisteredByDefault(t *testing.T) {
	plain := testOptions(t, t.TempDir(), 1)
	toolSet := buildTools(plain, ai.NewRegistry())
	if !hasTool(toolSet, "browser_live") {
		t.Fatal("browser_live missing from a default session")
	}
	if hasTool(toolSet, "browser") {
		t.Fatal("GET browser registered without a browser block")
	}
	configured := testOptions(t, t.TempDir(), 1)
	configured.settings.Browser = &config.BrowserSettings{}
	toolSet = buildTools(configured, ai.NewRegistry())
	if !hasTool(toolSet, "browser") || !hasTool(toolSet, "browser_live") {
		t.Fatalf("configured tools: browser=%v browser_live=%v, want both", hasTool(toolSet, "browser"), hasTool(toolSet, "browser_live"))
	}
}
