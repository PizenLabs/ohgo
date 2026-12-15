package tools

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
)

// The production probe emulates the requested viewport through DevTools. The
// headless CLI alone cannot go below its 500 CSS pixel window floor, so this
// test pins the exact mobile width and the centered desktop width from real
// Chrome. A machine without a browser skips; the probe is optional.
func TestVerifyToolGeometryMeasuresRealLayout(t *testing.T) {
	if testing.Short() {
		t.Skip("real browser measurement")
	}
	tool := NewVerifyTool(t.TempDir())
	binary, err := tool.browserBinary()
	if err != nil {
		t.Skip(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<html><head><style>
body{margin:0}
.page{width:1200px;margin:0 auto}
.row{width:100%;height:10px;background:red}
@media(max-width:600px){.page{width:100%}}
</style></head><body><div class="page"><div class="row">x</div></div></body></html>`)
	}))
	defer server.Close()
	tool.BrowserPath = binary
	result := tool.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"checks": []any{map[string]any{
			"kind": "browser",
			"url":  server.URL,
			"viewports": []any{
				map[string]any{"width": float64(390), "height": float64(844)},
				map[string]any{"width": float64(1280), "height": float64(800)},
			},
			"geometry": []any{
				map[string]any{"selector": ".row", "edge": "left", "relativeTo": ".page"},
				map[string]any{"selector": ".row", "edge": "right", "relativeTo": ".page", "relativeEdge": "right"},
				map[string]any{"selector": ".row", "within": ".page"},
			},
		}},
	})
	if result.IsError {
		// A browser binary can exist and still fail to launch (a container
		// without the namespaces Chrome's zygote needs). The tool treats that
		// as an absent capability, so the optional real-measurement test skips
		// instead of pinning the environment's inability to run Chrome.
		if result.FailureClass == agent.ToolFailureInsufficient {
			t.Skipf("real browser geometry unavailable: %s", result.Text)
		}
		t.Fatalf("real geometry check failed: %s", result.Text)
	}
	details := verifyDetails(t, result)
	evidence := details["evidence"].([]map[string]any)
	measurements := evidence[0]["geometry"].([]map[string]any)
	for _, measurement := range measurements {
		rect := measurement["rect"].(map[string]float64)
		viewport := measurement["viewport"].(string)
		switch viewport {
		case "390x844":
			if rect["width"] != 390 {
				t.Fatalf("390 viewport row width = %v, want 390: %#v", rect["width"], measurement)
			}
		case "1280x800":
			if rect["width"] != 1200 || rect["left"] != 40 {
				t.Fatalf("1280 viewport row rect = %v, want x=40 width=1200: %#v", rect, measurement)
			}
		}
	}
}

// The motion probe is measured against a real animating page: one cycle must
// advance by exactly the repeated unit. A page that shifts by half a unit is
// the visual seam this check exists to refuse. The loop is sampled through the
// Web Animations API, so the two-phase timeline is deterministic.
func TestVerifyToolMotionMeasuresRealLoop(t *testing.T) {
	if testing.Short() {
		t.Skip("real browser measurement")
	}
	tool := NewVerifyTool(t.TempDir())
	binary, err := tool.browserBinary()
	if err != nil {
		t.Skip(err)
	}
	tool.BrowserPath = binary
	page := func(shift string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = fmt.Fprintf(w, `<html><head><style>
body{margin:0}
.track{display:flex;width:max-content;animation:shift 2s linear infinite}
.unit{width:100px;height:40px;flex:none;background:#333}
@keyframes shift{from{transform:translate3d(%s,0,0)}to{transform:translate3d(0,0,0)}}
</style></head><body><div class="track"><div class="unit"></div><div class="unit"></div><div class="unit"></div></div></body></html>`, shift)
		}))
	}
	check := func(url string) agent.Result {
		return tool.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
			"checks": []any{map[string]any{
				"kind": "browser",
				"url":  url,
				"motion": map[string]any{
					"selector": ".track",
					"repeat":   ".unit",
				},
			}},
		})
	}
	closed := page("-100px")
	defer closed.Close()
	result := check(closed.URL)
	if result.IsError {
		if result.FailureClass == agent.ToolFailureInsufficient {
			t.Skipf("real browser motion unavailable: %s", result.Text)
		}
		t.Fatalf("a one-unit cycle failed: %s", result.Text)
	}
	if result.Verification == nil || result.Verification.Class != agent.VerificationLoop {
		t.Fatalf("verification = %+v, want the LOOP class", result.Verification)
	}

	broken := page("-50px")
	defer broken.Close()
	result = check(broken.URL)
	if !result.IsError {
		t.Fatalf("a half-unit cycle passed: %s", result.Text)
	}
	if !strings.Contains(result.Text, "advances") || !strings.Contains(result.Text, "100px") {
		t.Fatalf("failure = %q, want the measured advance and the unit width", result.Text)
	}
}

// A CSS mask that fades the cover's edges paints the same blank space a gap
// would. The box still spans the full viewport, so a card under the
// transparent edge must not count as coverage.
func TestVerifyToolCoverageHonorsCSSMask(t *testing.T) {
	if testing.Short() {
		t.Skip("real browser measurement")
	}
	tool := NewVerifyTool(t.TempDir())
	binary, err := tool.browserBinary()
	if err != nil {
		t.Skip(err)
	}
	tool.BrowserPath = binary
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<html><head><style>
body{margin:0}
.vp{width:1000px;height:40px;overflow:hidden;mask-image:linear-gradient(to right,transparent,#000 7%,#000 93%,transparent);-webkit-mask-image:linear-gradient(to right,transparent,#000 7%,#000 93%,transparent)}
.track{display:flex;width:max-content;animation:shift 2s linear infinite}
.unit{width:100px;height:40px;flex:none;background:#333}
@keyframes shift{from{transform:translate3d(-100px,0,0)}to{transform:translate3d(0,0,0)}}
</style></head><body><div class="vp"><div class="track">`+strings.Repeat(`<div class="unit"></div>`, 20)+`</div></div></body></html>`)
	}))
	defer server.Close()
	result := tool.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"checks": []any{map[string]any{
			"kind": "browser",
			"url":  server.URL,
			"motion": map[string]any{
				"selector": ".track",
				"repeat":   ".unit",
				"cover":    ".vp",
				"items":    ".unit",
				"samples":  float64(6),
			},
		}},
	})
	if result.IsError {
		if result.FailureClass == agent.ToolFailureInsufficient {
			t.Skipf("real browser coverage unavailable: %s", result.Text)
		}
		if !strings.Contains(strings.ToLower(result.Text), "gap") {
			t.Fatalf("mask failure = %q, want the measured gap", result.Text)
		}
		return
	}
	t.Fatalf("a 7%% masked edge passed as coverage: %s", result.Text)
}

// A mask can hide a span in the middle of the cover, not only at its edges.
// Clipping items to the box still counts a card under the transparent hole as
// coverage, so the measurement must follow every fully painted mask interval.
func TestVerifyToolCoverageHonorsMaskHole(t *testing.T) {
	if testing.Short() {
		t.Skip("real browser measurement")
	}
	tool := NewVerifyTool(t.TempDir())
	binary, err := tool.browserBinary()
	if err != nil {
		t.Skip(err)
	}
	tool.BrowserPath = binary
	const mask = "linear-gradient(to right,#000 0%,#000 40%,transparent 40%,transparent 60%,#000 60%,#000 100%)"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<html><head><style>
body{margin:0}
.vp{width:1000px;height:40px;overflow:hidden;mask-image:`+mask+`;-webkit-mask-image:`+mask+`}
.track{display:flex;width:max-content;animation:shift 2s linear infinite}
.unit{width:100px;height:40px;flex:none;background:#333}
@keyframes shift{from{transform:translate3d(-100px,0,0)}to{transform:translate3d(0,0,0)}}
</style></head><body><div class="vp"><div class="track">`+strings.Repeat(`<div class="unit"></div>`, 20)+`</div></div></body></html>`)
	}))
	defer server.Close()
	result := tool.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"checks": []any{map[string]any{
			"kind": "browser",
			"url":  server.URL,
			"motion": map[string]any{
				"selector": ".track",
				"repeat":   ".unit",
				"cover":    ".vp",
				"items":    ".unit",
				"samples":  float64(6),
			},
		}},
	})
	if result.IsError {
		if result.FailureClass == agent.ToolFailureInsufficient {
			t.Skipf("real browser coverage unavailable: %s", result.Text)
		}
		if !strings.Contains(strings.ToLower(result.Text), "gap") {
			t.Fatalf("mask failure = %q, want the measured gap", result.Text)
		}
		return
	}
	t.Fatalf("a masked hole passed as coverage: %s", result.Text)
}

// A mask fade can be shrunk to a pixel value below the generic gap tolerance.
// The edge is still transparent, so it hides content; it must not pass as
// layout spacing.
func TestVerifyToolCoverageRejectsPixelMaskFade(t *testing.T) {
	if testing.Short() {
		t.Skip("real browser measurement")
	}
	tool := NewVerifyTool(t.TempDir())
	binary, err := tool.browserBinary()
	if err != nil {
		t.Skip(err)
	}
	tool.BrowserPath = binary
	const mask = "linear-gradient(to right,transparent,#000 24px,#000 calc(100% - 24px),transparent)"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<html><head><style>
body{margin:0}
.vp{width:1000px;height:40px;overflow:hidden;mask-image:`+mask+`;-webkit-mask-image:`+mask+`}
.track{display:flex;width:max-content;animation:shift 2s linear infinite}
.unit{width:100px;height:40px;flex:none;background:#333}
@keyframes shift{from{transform:translate3d(-100px,0,0)}to{transform:translate3d(0,0,0)}}
</style></head><body><div class="vp"><div class="track">`+strings.Repeat(`<div class="unit"></div>`, 20)+`</div></div></body></html>`)
	}))
	defer server.Close()
	result := tool.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"checks": []any{map[string]any{
			"kind": "browser",
			"url":  server.URL,
			"motion": map[string]any{
				"selector": ".track",
				"repeat":   ".unit",
				"cover":    ".vp",
				"items":    ".unit",
				"samples":  float64(6),
				"maxGap":   float64(32),
			},
		}},
	})
	if result.IsError {
		if result.FailureClass == agent.ToolFailureInsufficient {
			t.Skipf("real browser coverage unavailable: %s", result.Text)
		}
		if !strings.Contains(strings.ToLower(result.Text), "mask") ||
			!strings.Contains(strings.ToLower(result.Text), "gap") {
			t.Fatalf("mask failure = %q, want the transparent mask gap", result.Text)
		}
		return
	}
	t.Fatalf("a 24px transparent mask edge passed below the 32px tolerance: %s", result.Text)
}

// A site that collapses its animation under reduced motion must still be
// measured in its default state. Headless Chromium reports
// prefers-reduced-motion: reduce, so without emulation this page has no
// animation and a real run edited product CSS to make the harness see one.
func TestVerifyToolMotionEmulatesNormalMotionPreference(t *testing.T) {
	if testing.Short() {
		t.Skip("real browser measurement")
	}
	tool := NewVerifyTool(t.TempDir())
	binary, err := tool.browserBinary()
	if err != nil {
		t.Skip(err)
	}
	tool.BrowserPath = binary
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<html><head><style>
body{margin:0}
.track{display:flex;width:max-content;animation:shift 2s linear infinite}
.unit{width:100px;height:40px;flex:none;background:#333}
@keyframes shift{from{transform:translate3d(-100px,0,0)}to{transform:translate3d(0,0,0)}}
@media (prefers-reduced-motion: reduce){.track{animation:none}}
</style></head><body><div class="track"><div class="unit"></div><div class="unit"></div><div class="unit"></div></div></body></html>`)
	}))
	defer server.Close()
	result := tool.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"checks": []any{map[string]any{
			"kind": "browser",
			"url":  server.URL,
			"motion": map[string]any{
				"selector": ".track",
				"repeat":   ".unit",
			},
		}},
	})
	if result.IsError {
		if result.FailureClass == agent.ToolFailureInsufficient {
			t.Skipf("real browser motion unavailable: %s", result.Text)
		}
		t.Fatalf("a reduced-motion rule hid the default animation: %s", result.Text)
	}
	if result.Verification == nil || result.Verification.Class != agent.VerificationLoop {
		t.Fatalf("verification = %+v, want the LOOP class", result.Verification)
	}
}

// A closed cycle is not a covered row. The browser probe samples card rects at
// each phase, so a mathematically perfect loop with a visible hole fails while
// a row that fills the viewport earns the stronger COVERAGE class.
func TestVerifyToolCoverageMeasuresRealViewport(t *testing.T) {
	if testing.Short() {
		t.Skip("real browser measurement")
	}
	tool := NewVerifyTool(t.TempDir())
	binary, err := tool.browserBinary()
	if err != nil {
		t.Skip(err)
	}
	tool.BrowserPath = binary
	page := func(gap string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = fmt.Fprintf(w, `<html><head><style>
body{margin:0}
.vp{width:250px;height:40px;overflow:hidden}
.track{display:flex;width:max-content;gap:%s;animation:shift 2s linear infinite}
.unit{width:100px;height:40px;flex:none;background:#333}
@keyframes shift{from{transform:translate3d(-100px,0,0)}to{transform:translate3d(0,0,0)}}
</style></head><body><div class="vp"><div class="track"><div class="unit"></div><div class="unit"></div><div class="unit"></div><div class="unit"></div></div></div></body></html>`, gap)
		}))
	}
	check := func(url string) agent.Result {
		return tool.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
			"checks": []any{map[string]any{
				"kind": "browser",
				"url":  url,
				"motion": map[string]any{
					"selector": ".track",
					"repeat":   ".unit",
					"cover":    ".vp",
					"items":    ".unit",
					"samples":  float64(6),
				},
			}},
		})
	}
	covered := page("0px")
	defer covered.Close()
	result := check(covered.URL)
	if result.IsError {
		if result.FailureClass == agent.ToolFailureInsufficient {
			t.Skipf("real browser coverage unavailable: %s", result.Text)
		}
		t.Fatalf("a covered row failed: %s", result.Text)
	}
	if result.Verification == nil || result.Verification.Class != agent.VerificationCoverage {
		t.Fatalf("verification = %+v, want the COVERAGE class", result.Verification)
	}
	if !strings.Contains(result.Text, "coverage") {
		t.Fatalf("detail = %q, want the sampled coverage reported", result.Text)
	}

	broken := page("100px")
	defer broken.Close()
	result = check(broken.URL)
	if !result.IsError {
		t.Fatalf("a cycle with a 100px hole passed: %s", result.Text)
	}
	if !strings.Contains(strings.ToLower(result.Text), "gap") {
		t.Fatalf("failure = %q, want the measured gap", result.Text)
	}
}

// A real scale animation must sample as movement. This is the menu-pulse shape
// the product benchmark used; a scale-only transform is unitless in the matrix
// and must not be compared against a pixel tolerance.
func TestVerifyToolMotionSamplesScale(t *testing.T) {
	if testing.Short() {
		t.Skip("real browser measurement")
	}
	tool := NewVerifyTool(t.TempDir())
	binary, err := tool.browserBinary()
	if err != nil {
		t.Skip(err)
	}
	tool.BrowserPath = binary
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<html><head><style>
body{margin:0;background:#111;color:#fff}
#btn{display:block;margin:100px auto;padding:20px 40px;font-size:20px;animation:pulse 1.2s ease-in-out infinite alternate}
@keyframes pulse{from{transform:scale(1);opacity:1}to{transform:scale(1.035);opacity:.82}}
</style></head><body><button id="btn">Play</button></body></html>`)
	}))
	defer server.Close()
	for attempt := 0; attempt < 3; attempt++ {
		result := tool.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
			"checks": []any{map[string]any{
				"kind":   "browser",
				"url":    server.URL,
				"motion": map[string]any{"selector": "#btn", "property": "transform", "samples": float64(5)},
			}},
		})
		if result.IsError {
			if result.FailureClass == agent.ToolFailureInsufficient {
				t.Skipf("real browser motion unavailable: %s", result.Text)
			}
			t.Fatalf("attempt %d: scale motion check failed: %s", attempt, result.Text)
		}
	}
}

// The real probe must distinguish a static element from a missing one and from
// one still animating, so a removed animation is a PASS while a typo selector
// is not.
func TestVerifyToolMotionAbsentMeasuresStaticElementWithRealBrowser(t *testing.T) {
	if testing.Short() {
		t.Skip("real browser measurement")
	}
	tool := NewVerifyTool(t.TempDir())
	binary, err := tool.browserBinary()
	if err != nil {
		t.Skip(err)
	}
	tool.BrowserPath = binary
	page := func(css string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = fmt.Fprintf(w, `<html><head><style>
body{margin:0}
.work-item{width:200px;height:40px;background:#333}
%s
</style></head><body><div class="work-item"></div></body></html>`, css)
		}))
	}
	check := func(url, selector string) agent.Result {
		return tool.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
			"checks": []any{map[string]any{
				"kind":   "browser",
				"url":    url,
				"motion": map[string]any{"selector": selector, "expect": "absent"},
			}},
		})
	}
	static := page("")
	defer static.Close()
	result := check(static.URL, ".work-item")
	if result.IsError {
		if result.FailureClass == agent.ToolFailureInsufficient {
			t.Skipf("real browser motion unavailable: %s", result.Text)
		}
		t.Fatalf("a static element failed its absence check: %s", result.Text)
	}
	animated := page(".work-item{animation:shift 2s linear infinite}@keyframes shift{from{transform:translate3d(0,0,0)}to{transform:translate3d(100px,0,0)}}")
	defer animated.Close()
	if got := check(animated.URL, ".work-item"); !got.IsError || !strings.Contains(got.Text, "still has an active animation") {
		t.Fatalf("an animated element passed its absence check: %s", got.Text)
	}
	if got := check(static.URL, ".missing"); !got.IsError || !strings.Contains(got.Text, "was not found") {
		t.Fatalf("a missing selector passed its absence check: %s", got.Text)
	}
}
