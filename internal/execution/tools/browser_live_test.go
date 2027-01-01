package tools

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/security"
)

// liveTestApp serves a deterministic state transition: clicking Attack
// drops enemy HP from 40 to 30 on the working page, and does nothing on
// the broken page. The two routes let tests separate "input dispatched"
// from "transition verified".
func liveTestApp(t *testing.T) *httptest.Server {
	t.Helper()
	page := func(broken bool) string {
		action := "document.getElementById('hp').textContent = String(Number(document.getElementById('hp').textContent) - 10);"
		if broken {
			action = "void 0;"
		}
		return `<!doctype html><html><head><title>Battle</title></head><body>` +
			`<div id="hp">40</div><button id="attack">Attack</button>` +
			`<input id="name" type="text"><div id="toast"></div>` +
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

// liveHoldApp serves a control whose state is owned by pointerdown/pointerup
// handlers: pressing and holding it must leave the charging state observable
// before the release ends it.
func liveHoldApp(t *testing.T) *httptest.Server {
	t.Helper()
	page := `<!doctype html><html><head><title>Hold</title></head><body>` +
		`<button id="hold-btn">Cast</button><div id="hold-state">idle</div>` +
		`<script>` +
		`const state = document.getElementById('hold-state');` +
		`document.getElementById('hold-btn').addEventListener('pointerdown', function(){ state.textContent = 'charging'; });` +
		`window.addEventListener('pointerup', function(){ if (state.textContent === 'charging') state.textContent = 'released'; });` +
		`</script></body></html>`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, page)
	}))
	t.Cleanup(server.Close)
	return server
}

// liveBrowserProbe records, once per test binary, whether this host can
// actually launch Chromium. A binary can exist and still fail to start in a
// container that denies the namespaces the zygote sandbox needs; the
// real-browser suite is optional, so that host skips it instead of failing
// every case, mirroring the verify geometry probe test.
var liveBrowserProbe struct {
	once  sync.Once
	skip  string
	other string
}

// requireLiveBrowser proves a real launch before a test pins browser
// behaviour: presence on PATH says nothing about whether Chrome can start.
func requireLiveBrowser(t *testing.T) {
	t.Helper()
	liveBrowserProbe.once.Do(func() {
		if _, err := browserBinaryPath(""); err != nil {
			liveBrowserProbe.skip = err.Error()
			return
		}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = fmt.Fprint(w, "<!doctype html><title>probe</title><p>ok</p>")
		}))
		defer server.Close()
		tool := NewLiveBrowserTool(LiveBrowserConfig{})
		defer tool.CloseSessions()
		result := liveCall(tool, map[string]any{"operation": "open", "url": server.URL + "/"})
		if !result.IsError {
			return
		}
		if result.FailureClass == agent.ToolFailureStart {
			liveBrowserProbe.skip = result.Text
			return
		}
		// Any other class is this code's fault, not the host's: a loopback
		// open against a live browser must not fail as a request fault.
		liveBrowserProbe.other = fmt.Sprintf("%s (%s)", result.Text, result.FailureClass)
	})
	switch {
	case liveBrowserProbe.skip != "":
		t.Skipf("real browser unavailable: %s", liveBrowserProbe.skip)
	case liveBrowserProbe.other != "":
		t.Fatalf("live browser launch probe failed: %s", liveBrowserProbe.other)
	}
}

// liveTestTool builds a tool against a real Chromium on a host that can
// launch one.
func liveTestTool(t *testing.T, cfg LiveBrowserConfig) *LiveBrowserTool {
	t.Helper()
	if testing.Short() {
		t.Skip("real browser test")
	}
	requireLiveBrowser(t)
	tool := NewLiveBrowserTool(cfg)
	t.Cleanup(tool.CloseSessions)
	return tool
}

func liveCall(tool *LiveBrowserTool, args map[string]any) agent.Result {
	return tool.Execute(agent.Context{Ctx: context.Background()}, args)
}

// A live page observation (open or observe) reports the current document's
// title and visible text, so it carries behavioral verification evidence for
// that rendered state. Without it the answer audit saw the actual browser
// observation as "no check followed the last change" and withdrew a correct
// rendering claim.
func TestLiveFactsCarryBehavioralEvidence(t *testing.T) {
	facts := livePageFacts{
		URL:   "http://127.0.0.1:8765/index.html",
		Title: "Jay Motto — AI Engineer",
		Text:  "Jay Motto OpenCode Docker Pi agent",
	}
	for _, operation := range []string{"open", "observe"} {
		result := liveFactsResult(operation, facts)
		if !result.Verifies || result.Verification == nil {
			t.Fatalf("%s result carried no verification evidence: %+v", operation, result)
		}
		if result.Verification.Class != agent.VerificationBehavioral {
			t.Fatalf("%s verification class = %s, want BEHAVIORAL", operation, result.Verification.Class)
		}
		target := result.Verification.Target
		if target.Kind != "browser" || target.Primary != facts.URL || target.Modality != "page" {
			t.Fatalf("%s verification target = %+v, want browser/%s/page", operation, target, facts.URL)
		}
	}
}

// A stateful control can sit below the fold on a page with smooth scrolling.
// scrollIntoView must jump synchronously before measuring the click point;
// otherwise the click is dispatched at pre-scroll coordinates and misses.
func TestLiveBrowserClickScrollsOffscreenControlWithSmoothCSS(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<!doctype html><html><head><title>Long page</title>
			<style>html{scroll-behavior:smooth} .spacer{height:2600px}</style></head><body>
			<h1>Portfolio</h1><div class="spacer"></div>
			<section id="projects" data-filter="none">
			  <button id="filter-all" type="button">Show all work</button>
			</section>
			<script>document.getElementById('filter-all').addEventListener('click', function(){
			  document.getElementById('projects').dataset.filter = 'all';
			});</script></body></html>`)
	}))
	defer server.Close()
	tool := liveTestTool(t, LiveBrowserConfig{})
	if res := liveCall(tool, map[string]any{"operation": "open", "url": server.URL + "/"}); res.IsError {
		t.Fatalf("open failed: %s", res.Text)
	}
	if res := liveCall(tool, map[string]any{"operation": "act", "action": "click", "selector": "#filter-all"}); res.IsError {
		t.Fatalf("act failed: %s", res.Text)
	}
	result := liveCall(tool, map[string]any{
		"operation": "assert", "selector": "#projects", "kind": "attr_equals",
		"attr": "data-filter", "expected": "all",
	})
	if result.IsError {
		t.Fatalf("click on the offscreen control missed its target: %s", result.Text)
	}
}

// The core truthfulness contract: observe HP=40, click Attack, and only an
// assert against the new state earns the PASS.
func TestLiveBrowserVerifiesStateTransition(t *testing.T) {
	server := liveTestApp(t)
	tool := liveTestTool(t, LiveBrowserConfig{})

	result := liveCall(tool, map[string]any{"operation": "open", "url": server.URL + "/"})
	if result.IsError {
		t.Fatalf("open failed: %s (%s)", result.Text, result.FailureClass)
	}
	if !strings.Contains(result.Text, "40") {
		t.Fatalf("open observation missing initial HP:\n%s", result.Text)
	}

	result = liveCall(tool, map[string]any{"operation": "observe", "selectors": []any{"#hp"}})
	if result.IsError {
		t.Fatalf("observe failed: %s", result.Text)
	}
	if !strings.Contains(result.Text, "40") {
		t.Fatalf("observe missing HP=40:\n%s", result.Text)
	}

	result = liveCall(tool, map[string]any{"operation": "act", "action": "click", "selector": "#attack"})
	if result.IsError {
		t.Fatalf("act click failed: %s (%s)", result.Text, result.FailureClass)
	}
	details, ok := result.Details.(map[string]any)
	if !ok {
		t.Fatalf("act details = %T, want map", result.Details)
	}
	before, _ := details["before"].(map[string]any)
	if before == nil || before["selector"] != "#attack" || before["text"] != "Attack" {
		t.Fatalf("act before facts = %v, want the Attack button facts", details["before"])
	}

	result = liveCall(tool, map[string]any{
		"operation": "assert", "selector": "#hp", "kind": "number_equals", "expected": float64(30),
	})
	if result.IsError {
		t.Fatalf("assert failed: %s", result.Text)
	}
	details, _ = result.Details.(map[string]any)
	if details["verdict"] != "PASS" {
		t.Fatalf("assert verdict = %v, want PASS (%v)", details["verdict"], details)
	}
	if details["observed"] != "30" {
		t.Fatalf("assert observed = %v, want 30", details["observed"])
	}
	// A passed assertion is the check the runtime counts after a change. If
	// it carries no verification evidence, the BUILD → browser-verify loop
	// stalls as "a change was observed but no successful check followed it".
	if !result.Verifies || result.Verification == nil {
		t.Fatal("passing assert carried no verification evidence")
	}
	if result.Verification.Class != agent.VerificationBehavioral {
		t.Fatalf("verification class = %s, want BEHAVIORAL", result.Verification.Class)
	}
	if target := result.Verification.Target; target.Kind != "browser" || target.Primary != "#hp" || target.Modality != "interaction" {
		t.Fatalf("verification target = %+v, want browser/#hp/interaction after a dispatched act", target)
	}
}

// Hold-based controls need the press/release split: a single click dispatches
// both mouse events before the page can observe the held state, while press
// leaves the pointer down for an assertion and release ends the gesture.
func TestLiveBrowserPressAndReleaseHoldsControl(t *testing.T) {
	server := liveHoldApp(t)
	tool := liveTestTool(t, LiveBrowserConfig{})

	if result := liveCall(tool, map[string]any{"operation": "open", "url": server.URL + "/"}); result.IsError {
		t.Fatalf("open failed: %s", result.Text)
	}
	if result := liveCall(tool, map[string]any{"operation": "act", "action": "release", "selector": "#hold-btn"}); !result.IsError ||
		result.FailureClass != agent.ToolFailureInvalidArgument {
		t.Fatalf("release without press = error:%v class:%s text:%s, want invalid-argument rejection",
			result.IsError, result.FailureClass, result.Text)
	}
	if result := liveCall(tool, map[string]any{"operation": "act", "action": "press", "selector": "#hold-btn"}); result.IsError {
		t.Fatalf("press failed: %s (%s)", result.Text, result.FailureClass)
	}
	held := liveCall(tool, map[string]any{
		"operation": "assert", "selector": "#hold-state", "kind": "text_equals", "expected": "charging",
	})
	if held.IsError {
		t.Fatalf("held state was not observable while pressed: %s", held.Text)
	}
	if held.Verification == nil || held.Verification.Target.Modality != "interaction" {
		t.Fatalf("assert after press carried %+v, want interaction evidence", held.Verification)
	}
	if result := liveCall(tool, map[string]any{"operation": "act", "action": "release", "selector": "#hold-btn"}); result.IsError {
		t.Fatalf("release failed: %s (%s)", result.Text, result.FailureClass)
	}
	released := liveCall(tool, map[string]any{
		"operation": "assert", "selector": "#hold-state", "kind": "text_equals", "expected": "released",
	})
	if released.IsError {
		t.Fatalf("released state was not observable: %s", released.Text)
	}
	if result := liveCall(tool, map[string]any{"operation": "act", "action": "press", "selector": "#hold-btn"}); result.IsError {
		t.Fatalf("second press failed: %s", result.Text)
	}
	if result := liveCall(tool, map[string]any{"operation": "act", "action": "click", "selector": "#hold-btn"}); !result.IsError ||
		result.FailureClass != agent.ToolFailureInvalidArgument {
		t.Fatalf("click while pressed = error:%v class:%s text:%s, want invalid-argument rejection",
			result.IsError, result.FailureClass, result.Text)
	}
	if result := liveCall(tool, map[string]any{"operation": "act", "action": "release", "selector": "#hold-btn"}); result.IsError {
		t.Fatalf("cleanup release failed: %s", result.Text)
	}
}

// An assertion on a page that was only opened observes rendering, not an
// interaction. The two must not share a verification identity: completion
// requires the interaction one when the request asks how a control behaves.
func TestLiveBrowserAssertBeforeActIsRenderingState(t *testing.T) {
	server := liveTestApp(t)
	tool := liveTestTool(t, LiveBrowserConfig{})

	if result := liveCall(tool, map[string]any{"operation": "open", "url": server.URL + "/"}); result.IsError {
		t.Fatalf("open failed: %s", result.Text)
	}
	result := liveCall(tool, map[string]any{
		"operation": "assert", "selector": "#hp", "kind": "number_equals", "expected": float64(40),
	})
	if result.IsError {
		t.Fatalf("assert failed: %s", result.Text)
	}
	if target := result.Verification.Target; target.Kind != "browser" || target.Primary != "#hp" || target.Modality != "state" {
		t.Fatalf("pre-interaction target = %+v, want browser/#hp/state", target)
	}
}

// A click that dispatches but changes nothing must not pass as behaviour:
// act succeeds, assert fails as verification evidence against the target.
func TestLiveBrowserAssertFailureIsNotToolSuccess(t *testing.T) {
	server := liveTestApp(t)
	tool := liveTestTool(t, LiveBrowserConfig{})

	if result := liveCall(tool, map[string]any{"operation": "open", "url": server.URL + "/broken"}); result.IsError {
		t.Fatalf("open failed: %s", result.Text)
	}
	result := liveCall(tool, map[string]any{"operation": "act", "action": "click", "selector": "#attack"})
	if result.IsError {
		t.Fatalf("act on broken page should dispatch cleanly: %s", result.Text)
	}
	result = liveCall(tool, map[string]any{
		"operation": "assert", "selector": "#hp", "kind": "number_equals", "expected": float64(30),
	})
	if !result.IsError {
		t.Fatalf("assert on unchanged HP passed; tool success was collapsed into behaviour success")
	}
	if result.FailureClass != agent.ToolFailureVerification {
		t.Fatalf("assert failure class = %q, want %q", result.FailureClass, agent.ToolFailureVerification)
	}
	if result.Diagnosis == nil {
		t.Fatal("failed assert carried no Diagnosis binding the target")
	}
	if target := result.Diagnosis.Target; target.Kind != "browser" || target.Primary != "#hp" || target.Modality != "interaction" {
		t.Fatalf("failed interaction diagnosis = %+v, want browser/#hp/interaction", target)
	}
	if result.Verifies || result.Verification != nil {
		t.Fatal("failed assert was credited as verification evidence")
	}
	details, _ := result.Details.(map[string]any)
	if details["verdict"] != "FAIL" || details["observed"] != "40" {
		t.Fatalf("assert details = %v, want FAIL with observed 40", details)
	}
}

// A verification session must observe what the last BUILD wrote. Chromium
// reuses a subresource under its freshness rules, so a re-open after a
// correction can run the pre-change script and report a stale failure. The
// served asset is explicitly cacheable to make the failure deterministic.
func TestLiveBrowserReloadSeesRebuiltAssets(t *testing.T) {
	var build atomic.Int32
	build.Store(1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/app.js" {
			w.Header().Set("Content-Type", "application/javascript")
			w.Header().Set("Cache-Control", "max-age=3600")
			_, _ = fmt.Fprintf(w, `document.getElementById("marker").textContent = "build-%d";`, build.Load())
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<!doctype html><html><head><title>Rebuild</title></head><body>`+
			`<div id="marker">unset</div><script src="/app.js"></script></body></html>`)
	}))
	t.Cleanup(server.Close)

	tool := liveTestTool(t, LiveBrowserConfig{})
	if result := liveCall(tool, map[string]any{"operation": "open", "url": server.URL + "/"}); result.IsError {
		t.Fatalf("open failed: %s", result.Text)
	}
	requireMarker := func(want string) {
		t.Helper()
		result := liveCall(tool, map[string]any{
			"operation": "assert", "selector": "#marker", "kind": "text_equals", "expected": want,
		})
		if result.IsError {
			t.Fatalf("assert %q failed: %s", want, result.Text)
		}
	}
	requireMarker("build-1")

	// The correction rewrites the served asset; the same session must see it.
	build.Store(2)
	if result := liveCall(tool, map[string]any{"operation": "open", "url": server.URL + "/"}); result.IsError {
		t.Fatalf("second open failed: %s", result.Text)
	}
	requireMarker("build-2")
}

// A failing assert must diagnose, not invite a blind retry. An element that
// exists with empty text names the empty-text hypothesis; an identical repeat
// names the repetition itself; an interaction resets the streak because the
// page state may have moved.
func TestLiveBrowserRepeatedAssertNamesTheStreak(t *testing.T) {
	server := liveTestApp(t)
	tool := liveTestTool(t, LiveBrowserConfig{})

	if result := liveCall(tool, map[string]any{"operation": "open", "url": server.URL + "/"}); result.IsError {
		t.Fatalf("open failed: %s", result.Text)
	}
	expect := func() agent.Result {
		return liveCall(tool, map[string]any{
			"operation": "assert", "selector": "#toast", "kind": "text_contains", "expected": "hello",
		})
	}

	first := expect()
	if !first.IsError {
		t.Fatal("assert on an empty toast passed")
	}
	if !strings.Contains(first.Text, "exists but its text is empty") {
		t.Fatalf("first failure did not name the empty-text hypothesis:\n%s", first.Text)
	}
	if strings.Contains(first.Text, "identical failure") {
		t.Fatalf("first failure was already reported as a repeat:\n%s", first.Text)
	}

	second := expect()
	details, _ := second.Details.(map[string]any)
	if details["repeat"] != 2 {
		t.Fatalf("repeat count = %v, want 2 (%v)", details["repeat"], details)
	}
	if !strings.Contains(second.Text, "identical failure #2") {
		t.Fatalf("identical repeat was not named in the result:\n%s", second.Text)
	}

	if result := liveCall(tool, map[string]any{"operation": "act", "action": "click", "selector": "#attack"}); result.IsError {
		t.Fatalf("act after failed asserts failed: %s", result.Text)
	}
	third := expect()
	details, _ = third.Details.(map[string]any)
	if _, repeated := details["repeat"]; repeated {
		t.Fatalf("an interaction did not reset the failure streak: %v", details)
	}
	if strings.Contains(third.Text, "identical failure") {
		t.Fatalf("failure after an interaction was reported as a repeat:\n%s", third.Text)
	}
}

// One bad target must stay request-scoped: act on a missing selector is a
// target fault, and the same session then completes a corrected act.
func TestLiveBrowserInvalidTargetDoesNotPoisonSession(t *testing.T) {
	server := liveTestApp(t)
	tool := liveTestTool(t, LiveBrowserConfig{})

	if result := liveCall(tool, map[string]any{"operation": "open", "url": server.URL + "/"}); result.IsError {
		t.Fatalf("open failed: %s", result.Text)
	}
	result := liveCall(tool, map[string]any{"operation": "act", "action": "click", "selector": "#missing"})
	if !result.IsError {
		t.Fatal("click on a missing selector succeeded")
	}
	if result.FailureClass != agent.ToolFailureInvalidTarget {
		t.Fatalf("missing-selector class = %q, want %q", result.FailureClass, agent.ToolFailureInvalidTarget)
	}

	result = liveCall(tool, map[string]any{"operation": "act", "action": "click", "selector": "#attack"})
	if result.IsError {
		t.Fatalf("corrected click after one bad target failed: %s (%s)", result.Text, result.FailureClass)
	}
	result = liveCall(tool, map[string]any{
		"operation": "assert", "selector": "#hp", "kind": "number_equals", "expected": float64(30),
	})
	if result.IsError {
		t.Fatalf("assert after recovery failed: %s", result.Text)
	}
}

// Fill and type drive real input; the filled value is observable state.
func TestLiveBrowserFillAndType(t *testing.T) {
	server := liveTestApp(t)
	tool := liveTestTool(t, LiveBrowserConfig{})

	if result := liveCall(tool, map[string]any{"operation": "open", "url": server.URL + "/"}); result.IsError {
		t.Fatalf("open failed: %s", result.Text)
	}
	result := liveCall(tool, map[string]any{"operation": "act", "action": "fill", "selector": "#name", "text": "Ash"})
	if result.IsError {
		t.Fatalf("fill failed: %s (%s)", result.Text, result.FailureClass)
	}
	result = liveCall(tool, map[string]any{"operation": "act", "action": "type", "selector": "#name", "text": " Ketchum"})
	if result.IsError {
		t.Fatalf("type failed: %s (%s)", result.Text, result.FailureClass)
	}
	result = liveCall(tool, map[string]any{
		"operation": "assert", "selector": "#name", "kind": "value_equals", "expected": "Ash Ketchum",
	})
	if result.IsError {
		t.Fatalf("assert filled value failed: %s", result.Text)
	}
}

// Capture is the only screenshot path and must produce a real PNG file.
func TestLiveBrowserCaptureProducesPNG(t *testing.T) {
	server := liveTestApp(t)
	tool := liveTestTool(t, LiveBrowserConfig{})

	if result := liveCall(tool, map[string]any{"operation": "open", "url": server.URL + "/"}); result.IsError {
		t.Fatalf("open failed: %s", result.Text)
	}
	result := liveCall(tool, map[string]any{"operation": "capture"})
	if result.IsError {
		t.Fatalf("capture failed: %s (%s)", result.Text, result.FailureClass)
	}
	details, _ := result.Details.(map[string]any)
	path, _ := details["screenshot_path"].(string)
	if path == "" {
		t.Fatalf("capture details missing screenshot_path: %v", details)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read screenshot: %v", err)
	}
	if len(raw) < 8 || string(raw[:8]) != "\x89PNG\r\n\x1a\n" {
		t.Fatalf("screenshot is not a PNG (%d bytes)", len(raw))
	}
	if width, _ := details["width"].(int); width <= 0 {
		t.Fatalf("screenshot width = %v, want positive", details["width"])
	}
	// A capture is human-review evidence. The result must not read as a
	// visual verdict the tool never established.
	if inspected, ok := details["pixels_inspected"].(bool); !ok || inspected {
		t.Fatalf("capture claimed pixel inspection: %v", details["pixels_inspected"])
	}
	if !strings.Contains(result.Text, "not inspected") {
		t.Fatalf("capture text did not bound the visual claim:\n%s", result.Text)
	}
}

// A target that is not serving yet is a state-dependent transport fault, not
// a permanent invalid target. The failure ledger can re-arm it after the
// readiness state changes without treating the browser capability as broken.
func TestLiveNavigationFaultIsStateDependentTransport(t *testing.T) {
	result := liveFaultResult(liveNavigationFault(
		"http://127.0.0.1:8765/index.html", "net::ERR_CONNECTION_REFUSED"))
	if !result.IsError {
		t.Fatal("navigation fault was reported as success")
	}
	if result.FailureClass != agent.ToolFailureTransport {
		t.Fatalf("class = %q, want %q", result.FailureClass, agent.ToolFailureTransport)
	}
	if !result.FailureRetryable || !result.FailureStateDependent {
		t.Fatalf("fault shaping = retryable:%v stateDependent:%v, want both true",
			result.FailureRetryable, result.FailureStateDependent)
	}
	if result.Refused {
		t.Fatal("navigation fault was marked as a refusal instead of an environment failure")
	}
}

// The configured operation bound stops a looping investigation at the
// session boundary with a request-level fault, not a hang.
func TestLiveBrowserOperationBound(t *testing.T) {
	server := liveTestApp(t)
	tool := liveTestTool(t, LiveBrowserConfig{MaxOperations: 2})

	if result := liveCall(tool, map[string]any{"operation": "open", "url": server.URL + "/"}); result.IsError {
		t.Fatalf("open failed: %s", result.Text)
	}
	if result := liveCall(tool, map[string]any{"operation": "observe"}); result.IsError {
		t.Fatalf("observe within bound failed: %s", result.Text)
	}
	result := liveCall(tool, map[string]any{"operation": "observe"})
	if !result.IsError {
		t.Fatal("observe beyond the bound succeeded")
	}
	if !strings.Contains(result.Text, "bound") {
		t.Fatalf("bound refusal text = %q, want the bound named", result.Text)
	}
	if result.FailureClass != agent.ToolFailureInvalidTarget {
		t.Fatalf("bound class = %q, want request-level %q", result.FailureClass, agent.ToolFailureInvalidTarget)
	}
}

// liveUnresponsiveApp serves a page whose requestAnimationFrame never fires,
// so browser_live act's frame-settle evaluation never resolves. It isolates
// the operation deadline from a page that is merely slow.
func liveUnresponsiveApp(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<!doctype html><html><body><button id="go">Go</button>`+
			`<script>window.requestAnimationFrame = function(){ return 0; };</script></body></html>`)
	}))
	t.Cleanup(server.Close)
	return server
}

// An act whose page never settles must end at the operation deadline and
// release the provider: the deadline was cleared by the mid-operation facts
// read, leaving dispatch and the frame settle unbounded, so one stuck act
// held the provider mutex and blocked every later browser_live call forever.
func TestLiveBrowserActTimesOutOnUnresponsivePage(t *testing.T) {
	server := liveUnresponsiveApp(t)
	tool := liveTestTool(t, LiveBrowserConfig{OperationTimeout: 2 * time.Second})
	if result := liveCall(tool, map[string]any{"operation": "open", "url": server.URL + "/"}); result.IsError {
		t.Fatalf("open failed: %s", result.Text)
	}
	done := make(chan agent.Result, 1)
	started := time.Now()
	go func() {
		done <- tool.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
			"operation": "act", "action": "click", "selector": "#go",
		})
	}()
	select {
	case result := <-done:
		if !result.IsError {
			t.Fatalf("act succeeded on an unresponsive page: %s", result.Text)
		}
		if elapsed := time.Since(started); elapsed > 6*time.Second {
			t.Fatalf("act returned after %s, want the operation deadline bound", elapsed)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("act on an unresponsive page never returned; the operation deadline was lost")
	}
	// The provider mutex must be released: a follow-up call returns promptly.
	follow := make(chan agent.Result, 1)
	go func() {
		follow <- tool.Execute(agent.Context{Ctx: context.Background()}, map[string]any{"operation": "observe"})
	}()
	select {
	case result := <-follow:
		if !result.IsError {
			t.Fatalf("observe succeeded after the session failed: %s", result.Text)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("provider stayed locked after the timed-out act")
	}
}

// Cancelling the turn must release a stuck live-browser operation at once,
// not after the full operation timeout. Otherwise an interrupted turn leaves
// the provider mutex held and poisons every later browser_live call.
func TestLiveBrowserActStopsOnCancel(t *testing.T) {
	server := liveUnresponsiveApp(t)
	tool := liveTestTool(t, LiveBrowserConfig{OperationTimeout: 30 * time.Second})
	if result := liveCall(tool, map[string]any{"operation": "open", "url": server.URL + "/"}); result.IsError {
		t.Fatalf("open failed: %s", result.Text)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan agent.Result, 1)
	go func() {
		done <- tool.Execute(agent.Context{Ctx: ctx}, map[string]any{
			"operation": "act", "action": "click", "selector": "#go",
		})
	}()
	time.Sleep(300 * time.Millisecond)
	cancel()
	select {
	case result := <-done:
		if !result.IsError {
			t.Fatalf("canceled act succeeded: %s", result.Text)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("canceled act kept running; the context cancellation did not interrupt the CDP read")
	}
}

// A missing browser binary is an environment-blocker fault surfaced once, not
// retried into a hang. Deterministic on every host.
func TestLiveBrowserMissingBinaryFailsFast(t *testing.T) {
	tool := NewLiveBrowserTool(LiveBrowserConfig{
		BrowserPath: "/nonexistent/ohgo-no-such-chromium",
	})
	defer tool.CloseSessions()
	result := liveCall(tool, map[string]any{"operation": "open", "url": "http://127.0.0.1:1/"})
	if !result.IsError {
		t.Fatal("open with a missing binary succeeded")
	}
	if result.FailureClass != agent.ToolFailureEnvironmentUnavailable {
		t.Fatalf("missing-binary class = %q, want %q", result.FailureClass, agent.ToolFailureEnvironmentUnavailable)
	}
}

// The default target class is the local dev server: a loopback URL opens
// with no configuration, which is the workflow the capability exists for.
func TestLiveBrowserDefaultsToLoopbackDevServer(t *testing.T) {
	server := liveTestApp(t)
	tool := liveTestTool(t, LiveBrowserConfig{})
	result := liveCall(tool, map[string]any{"operation": "open", "url": server.URL + "/"})
	if result.IsError {
		t.Fatalf("open loopback dev server failed: %s (%s)", result.Text, result.FailureClass)
	}
}

// A public page is a human trust decision, refused before any browser
// launches unless browser.allowedHosts names it. The literal address
// resolves without network, so this is deterministic on every host.
func TestLiveBrowserPublicTargetNeedsAllowlist(t *testing.T) {
	tool := NewLiveBrowserTool(LiveBrowserConfig{})
	defer tool.CloseSessions()
	result := liveCall(tool, map[string]any{"operation": "open", "url": "http://93.184.216.34/"})
	if !result.IsError || result.FailureClass != agent.ToolFailureInvalidTarget {
		t.Fatalf("public open = err:%v class:%s, want invalid target", result.IsError, result.FailureClass)
	}
	if !strings.Contains(result.Text, "allowedHosts") {
		t.Fatalf("refusal does not name the switch: %s", result.Text)
	}
}

// A page that steers itself to another host must not move the session
// there: the pinned host is the only one the policy admitted.
func TestLiveBrowserConfinesOffHostNavigation(t *testing.T) {
	local := newLiveProvider(LiveBrowserConfig{})
	pinned := &liveSession{allowed: map[string]bool{"127.0.0.1": true}}
	if fault := local.confine(pinned, "http://127.0.0.1:8080/page"); fault != nil {
		t.Fatalf("same-host navigation refused: %s", fault)
	}
	if fault := local.confine(pinned, "http://metadata.example/latest"); fault == nil || fault.class != agent.ToolFailureInvalidTarget {
		t.Fatalf("off-host navigation = %v, want invalid target", fault)
	}

	listed := newLiveProvider(LiveBrowserConfig{AllowedHosts: []string{"example.com"}})
	if fault := listed.confine(&liveSession{}, "https://example.com/app"); fault != nil {
		t.Fatalf("allowlisted navigation refused: %s", fault)
	}
	if fault := listed.confine(&liveSession{}, "https://other.example/"); fault == nil {
		t.Fatal("navigation outside the allowlist admitted")
	}
}

// Malformed invocations are request-level argument faults and need no
// browser at all.
func TestLiveBrowserRejectsMalformedCalls(t *testing.T) {
	tool := NewLiveBrowserTool(LiveBrowserConfig{})
	defer tool.CloseSessions()
	cases := []map[string]any{
		{"operation": "act", "action": "click"},
		{"operation": "act", "selector": "#x"},
		{"operation": "assert", "selector": "#x", "kind": "number_equals"},
		{"operation": "assert", "selector": "#x", "kind": "bogus"},
		{"operation": "explode"},
	}
	for _, args := range cases {
		result := liveCall(tool, args)
		if !result.IsError || result.FailureClass != agent.ToolFailureInvalidArgument {
			t.Errorf("args %v: class = %q err=%v, want invalid argument", args, result.FailureClass, result.IsError)
		}
	}
}

// Authority naming is per-operation: observe is a read, act is execution.
func TestLiveBrowserCapabilityClassification(t *testing.T) {
	tool := NewLiveBrowserTool(LiveBrowserConfig{})
	act := map[string]any{"operation": "act", "action": "click", "selector": "#x"}
	observe := map[string]any{"operation": "observe"}
	if got := tool.SecurityCapabilityFor(act); got != security.CapabilityExternalBrowserExecute {
		t.Fatalf("act capability = %s, want %s", got, security.CapabilityExternalBrowserExecute)
	}
	if got := tool.SecurityCapabilityFor(observe); got != security.CapabilityExternalBrowserRead {
		t.Fatalf("observe capability = %s, want %s", got, security.CapabilityExternalBrowserRead)
	}
	if got := tool.Capability(act); got != agent.TierExec {
		t.Fatalf("act tier = %s, want exec", got)
	}
	if got := tool.Capability(observe); got != agent.TierRead {
		t.Fatalf("observe tier = %s, want read", got)
	}
	if tool.SecurityCapability() != security.CapabilityExternalBrowserRead {
		t.Fatalf("default capability = %s, want read", tool.SecurityCapability())
	}
	// The action surface is execution, like verify. Classifying the live
	// browser as external knowledge let the planner withhold it from local
	// UI verification unless the request asked for the web.
	if !agent.HasActionClass(tool, agent.ActionExecute) {
		t.Fatal("browser_live is not execution-class; the planner would withhold it from runtime verification")
	}
	if agent.HasActionClass(tool, agent.ActionExternal) {
		t.Fatal("browser_live is external-class; the planner would withhold it unless the request asks for the web")
	}
}

// The human surface learns about the session from the tool, not by probing a
// process. Open publishes the real URL; close clears it. A headless test keeps
// the callback contract while no window is created.
func TestLiveBrowserPublishesSessionVisibility(t *testing.T) {
	server := liveTestApp(t)
	tool := liveTestTool(t, LiveBrowserConfig{})

	var mu sync.Mutex
	var states []LiveBrowserSession
	tool.SetSessionObserver(func(session LiveBrowserSession) {
		mu.Lock()
		states = append(states, session)
		mu.Unlock()
	})

	if result := liveCall(tool, map[string]any{"operation": "open", "url": server.URL + "/"}); result.IsError {
		t.Fatalf("open failed: %s", result.Text)
	}
	mu.Lock()
	opened := states[len(states)-1]
	mu.Unlock()
	if !opened.Active || opened.URL == "" || opened.Headed {
		t.Fatalf("open published %+v, want an active headless session with a URL", opened)
	}

	liveCall(tool, map[string]any{"operation": "close"})
	mu.Lock()
	closed := states[len(states)-1]
	mu.Unlock()
	if closed.Active {
		t.Fatalf("close published %+v, want an inactive session", closed)
	}
}

// The footer row must not outlive the server it names. Killing the dev server
// leaves the browser process alive on its error page, so liveness is checked
// independently and retires the session without another tool call.
func TestLiveBrowserSessionRetiresWhenTargetStops(t *testing.T) {
	server := liveTestApp(t)
	tool := liveTestTool(t, LiveBrowserConfig{})
	tool.provider.watchInterval = 50 * time.Millisecond

	changes := make(chan LiveBrowserSession, 16)
	tool.SetSessionObserver(func(session LiveBrowserSession) {
		select {
		case changes <- session:
		default:
		}
	})
	if result := liveCall(tool, map[string]any{"operation": "open", "url": server.URL + "/"}); result.IsError {
		t.Fatalf("open failed: %s", result.Text)
	}
	waitForBrowserState(t, changes, true)
	server.Close()
	retired := waitForBrowserState(t, changes, false)
	if retired.URL != "" || retired.PID != 0 {
		t.Fatalf("retired session published stale details: %+v", retired)
	}
}

func waitForBrowserState(t *testing.T, changes <-chan LiveBrowserSession, active bool) LiveBrowserSession {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case session := <-changes:
			if session.Active == active {
				return session
			}
		case <-deadline:
			t.Fatalf("timed out waiting for browser session active=%v", active)
		}
	}
}

// The liveness probe distinguishes a listening dev server from a dead port.
func TestProbeLiveTargetDetectsStoppedServer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	rawURL := server.URL + "/index.html"
	if !probeLiveTarget(context.Background(), rawURL) {
		t.Fatal("running server probed dead")
	}
	server.Close()
	if probeLiveTarget(context.Background(), rawURL) {
		t.Fatal("stopped server probed live")
	}
}

// Focus finds the application bundle that contains the launched binary; a
// bare executable has no dependency-free activation path.
func TestMacAppBundleResolution(t *testing.T) {
	cases := map[string]string{
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome": "/Applications/Google Chrome.app",
		"/opt/homebrew/bin/chromium":                                   "",
		"":                                                             "",
	}
	for executable, want := range cases {
		if got := macAppBundle(executable); got != want {
			t.Errorf("macAppBundle(%q) = %q, want %q", executable, got, want)
		}
	}
}

// Re-opening the same URL before any act or assert is a repeated call, not
// new evidence: the live session already sits on that page and the next
// required step is the interaction and its assertion. A re-open after an
// assert/act stays allowed (reload persistence), as does an open after the
// session retired.
func TestLiveBrowserRefusesRedundantReopen(t *testing.T) {
	tool := NewLiveBrowserTool(LiveBrowserConfig{})
	const target = "http://127.0.0.1:8080/"
	tool.provider.session = &liveSession{url: target}
	tool.noteOpenDocument(target)
	result := liveCall(tool, map[string]any{"operation": "open", "url": target})
	if !result.IsError || result.FailureClass != agent.ToolFailureInvalidArgument {
		t.Fatalf("redundant open = %+v, want invalid-argument refusal", result)
	}
	for _, want := range []string{"redundant", "already open", "browser_live act", "browser_live assert"} {
		if !strings.Contains(result.Text, want) {
			t.Fatalf("redundant open text = %q, want %q", result.Text, want)
		}
	}

	// The origin with and without a trailing slash is the same document.
	tool.clearDocumentState()
	tool.noteOpenDocument(strings.TrimSuffix(target, "/"))
	if fault := tool.redundantOpenFault(target); fault == nil {
		t.Fatal("trailing-slash variant was not treated as the same open page")
	}

	// An assert or act settles the document, so a deliberate reload is allowed.
	tool.noteDocumentAction()
	if fault := tool.redundantOpenFault(target); fault != nil {
		t.Fatalf("open after interact/assert was refused: %s", fault.message)
	}

	// A different URL is a new navigation, not a repeat.
	tool.clearDocumentState()
	tool.noteOpenDocument(target)
	if fault := tool.redundantOpenFault("http://127.0.0.1:9090/"); fault != nil {
		t.Fatalf("different URL was refused: %s", fault.message)
	}

	// A retired session has no page to repeat; open must relaunch.
	tool.provider.session = nil
	if fault := tool.redundantOpenFault(target); fault != nil {
		t.Fatalf("open after session retirement was refused: %s", fault.message)
	}
}

// The next observe/act explains why the live session ended instead of a
// generic "call open first": a stopped target server is the usual cause.
func TestLiveBrowserReportsRetirementReason(t *testing.T) {
	tool := NewLiveBrowserTool(LiveBrowserConfig{})
	tool.provider.retireReason = "the target server at http://127.0.0.1:8080/ stopped accepting connections"
	result := liveCall(tool, map[string]any{"operation": "observe"})
	if !result.IsError || result.FailureClass != agent.ToolFailureInvalidTarget {
		t.Fatalf("observe after retirement = %+v, want invalid-target fault", result)
	}
	for _, want := range []string{"stopped accepting connections", "background job"} {
		if !strings.Contains(result.Text, want) {
			t.Fatalf("retirement diagnostic = %q, want %q", result.Text, want)
		}
	}
}

// A failed navigation must not leave a browser process behind with an empty
// URL: the footer would show BROWSER LIVE with no target, and because a fresh
// session only starts its liveness monitor after a successful load, the blank
// process would never be retired by TTL or target probing.
func TestLiveBrowserFailedOpenClosesSession(t *testing.T) {
	server := liveTestApp(t)
	deadURL := server.URL + "/"
	server.Close()
	tool := liveTestTool(t, LiveBrowserConfig{})

	result := liveCall(tool, map[string]any{"operation": "open", "url": deadURL})
	if !result.IsError {
		t.Fatalf("open of a stopped server succeeded: %s", result.Text)
	}
	if active, url, _, _ := tool.provider.sessionInfo(); active || url != "" {
		t.Fatalf("failed open left a live session (active=%v url=%q)", active, url)
	}
	next := liveCall(tool, map[string]any{"operation": "observe"})
	if !next.IsError || !strings.Contains(next.Text, "failed to load") {
		t.Fatalf("observe after failed open = %q, want the failed-load retirement reason", next.Text)
	}
}

// Session shutdown owns the persistent browser process and its temp profile:
// the shared StopToolProcesses seam must close the live session, not just the
// bash job table. Before this seam a normal session exit never called
// CloseSessions, leaving Chromium running and one ohgo-livebrowser-* profile
// directory per session on disk.
func TestStopToolProcessesClosesLiveBrowserAndRemovesProfile(t *testing.T) {
	server := liveTestApp(t)
	tool := liveTestTool(t, LiveBrowserConfig{})
	if result := liveCall(tool, map[string]any{"operation": "open", "url": server.URL + "/"}); result.IsError {
		t.Fatalf("open failed: %s", result.Text)
	}
	tool.provider.mu.Lock()
	dir := ""
	if tool.provider.session != nil {
		dir = tool.provider.session.dir
	}
	tool.provider.mu.Unlock()
	if dir == "" {
		t.Fatal("open did not record a profile directory")
	}

	StopToolProcesses([]agent.Tool{tool})

	if active, _, _, _ := tool.provider.sessionInfo(); active {
		t.Fatal("live browser session survived session shutdown")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("browser profile %q survived session shutdown: %v", dir, err)
	}
}

// StopSession is the human-invoked local stop control: with no live session it
// closes safely and reports false, so the host can say nothing was running.
func TestLiveBrowserStopSessionInactive(t *testing.T) {
	tool := NewLiveBrowserTool(LiveBrowserConfig{})
	if tool.StopSession() {
		t.Fatal("StopSession reported an active session before one was opened")
	}
}
