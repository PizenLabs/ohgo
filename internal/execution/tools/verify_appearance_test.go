package tools

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
)

// Chrome serializes a resolved mask with the custom property already
// substituted. This is the exact value read from the static site that
// motivated the check: a 64px fade at both edges of a 1440px surface.
const resolvedMaskFixture = "linear-gradient(90deg, rgba(0, 0, 0, 0) 0px, rgb(0, 0, 0) 64px, rgb(0, 0, 0) calc(100% - 64px), rgba(0, 0, 0, 0) 100%)"

func appearanceStyle(mask string) verifyStyleObservation {
	return verifyStyleObservation{MaskImage: mask, Opacity: 1}
}

// A soft edge has a measurable shape: transparent at both edges, opaque in the
// middle, and symmetric. The parser must read the browser's serialized form,
// including calc(), so a correct fade is not reported as missing.
func TestAppearanceMeasuresSymmetricEdgeFade(t *testing.T) {
	assertion := verifyAppearanceAssertion{
		Selector:      ".surface",
		Effect:        "fade",
		Sides:         []string{"left", "right"},
		MinTransition: 24,
		MaxTransition: 80,
		Tolerance:     4,
	}
	failures, measurements := evaluateAppearance([]verifyAppearanceAssertion{assertion},
		map[string]verifyStyleObservation{".surface": appearanceStyle(resolvedMaskFixture)},
		map[string]*verifyRect{".surface": {Width: 1440, Height: 120}},
		verifyViewport{Width: 1440, Height: 900})
	if len(failures) != 0 {
		t.Fatalf("failures = %v, want a symmetric 64px fade", failures)
	}
	if len(measurements) != 1 {
		t.Fatalf("measurements = %d, want 1", len(measurements))
	}
	got := measurements[0]
	if math.Abs(got.LeftTransition-64) > 0.01 || math.Abs(got.RightTransition-64) > 0.01 {
		t.Fatalf("fade = %.1f/%.1f, want 64/64", got.LeftTransition, got.RightTransition)
	}
	if got.CenterAlpha != 1 {
		t.Fatalf("center alpha = %.2f, want 1", got.CenterAlpha)
	}
}

// Percentages resolve against the element, not the viewport. A centred column
// narrower than the page must not have its fade overstated by the viewport
// width.
func TestAppearanceResolvesPercentageFadeAgainstTheElement(t *testing.T) {
	mask := "linear-gradient(90deg, rgba(0, 0, 0, 0) 0%, rgb(0, 0, 0) 10%, rgb(0, 0, 0) 90%, rgba(0, 0, 0, 0) 100%)"
	assertion := verifyAppearanceAssertion{
		Selector: ".surface", Effect: "fade", Sides: []string{"left", "right"}, Tolerance: 1,
	}
	failures, measurements := evaluateAppearance([]verifyAppearanceAssertion{assertion},
		map[string]verifyStyleObservation{".surface": appearanceStyle(mask)},
		map[string]*verifyRect{".surface": {Width: 800, Height: 120}},
		verifyViewport{Width: 1440, Height: 900})
	if len(failures) != 0 {
		t.Fatalf("failures = %v, want a symmetric 10%% fade", failures)
	}
	if math.Abs(measurements[0].LeftTransition-80) > 0.01 {
		t.Fatalf("left fade = %.1f, want 80 (10%% of the 800px element)", measurements[0].LeftTransition)
	}
}

// A one-sided fade is not the symmetric soft edge the request asked for. The
// failure must name which side is missing rather than only saying PASS/FAIL.
func TestAppearanceRejectsOneSidedFade(t *testing.T) {
	mask := "linear-gradient(90deg, rgba(0, 0, 0, 0) 0px, rgb(0, 0, 0) 64px, rgb(0, 0, 0) 100%)"
	assertion := verifyAppearanceAssertion{
		Selector: ".surface", Effect: "fade", Sides: []string{"left", "right"}, Tolerance: 8,
	}
	failures, _ := evaluateAppearance([]verifyAppearanceAssertion{assertion},
		map[string]verifyStyleObservation{".surface": appearanceStyle(mask)},
		map[string]*verifyRect{".surface": {Width: 1440, Height: 120}},
		verifyViewport{Width: 1440, Height: 900})
	if len(failures) == 0 {
		t.Fatal("a right edge with no fade passed")
	}
	if !strings.Contains(failures[0], "right") {
		t.Fatalf("failure = %q, want it to name the missing right edge", failures[0])
	}
}

// A fade whose transition is wider than the requested subtle band is not
// subtle. The bound is a measurement, not a style opinion.
func TestAppearanceRejectsTransitionOutsideBand(t *testing.T) {
	assertion := verifyAppearanceAssertion{
		Selector: ".surface", Effect: "fade", Sides: []string{"left", "right"},
		MinTransition: 8, MaxTransition: 32, Tolerance: 8,
	}
	failures, _ := evaluateAppearance([]verifyAppearanceAssertion{assertion},
		map[string]verifyStyleObservation{".surface": appearanceStyle(resolvedMaskFixture)},
		map[string]*verifyRect{".surface": {Width: 1440, Height: 120}},
		verifyViewport{Width: 1440, Height: 900})
	if len(failures) == 0 {
		t.Fatal("a 64px fade passed a 32px maximum")
	}
	if !strings.Contains(failures[0], "above max") {
		t.Fatalf("failure = %q, want it to name the width bound", failures[0])
	}
}

// "solid" is the negative contract: a masked surface is no longer opaque to
// its edges, even when the mask uses opaque colours in the middle.
func TestAppearanceSolidRejectsAFadedSurface(t *testing.T) {
	assertion := verifyAppearanceAssertion{
		Selector: ".surface", Effect: "solid", Sides: []string{"left", "right"}, Tolerance: 8,
	}
	failures, _ := evaluateAppearance([]verifyAppearanceAssertion{assertion},
		map[string]verifyStyleObservation{".surface": appearanceStyle(resolvedMaskFixture)},
		map[string]*verifyRect{".surface": {Width: 1440, Height: 120}},
		verifyViewport{Width: 1440, Height: 900})
	if len(failures) == 0 {
		t.Fatal("a faded surface passed a solid assertion")
	}
	if !strings.Contains(failures[0], "opaque") {
		t.Fatalf("failure = %q, want it to name the opaque surface", failures[0])
	}
}

// A gradient that fades both edges but never becomes fully opaque in the
// middle is not a soft-edged surface: it is a translucent one.
func TestAppearanceRequiresAnOpaqueCenter(t *testing.T) {
	mask := "linear-gradient(90deg, rgba(0, 0, 0, 0) 0px, rgba(0, 0, 0, 0.5) 50%, rgba(0, 0, 0, 0) 100%)"
	assertion := verifyAppearanceAssertion{
		Selector: ".surface", Effect: "fade", Sides: []string{"left", "right"}, Tolerance: 8,
	}
	failures, _ := evaluateAppearance([]verifyAppearanceAssertion{assertion},
		map[string]verifyStyleObservation{".surface": appearanceStyle(mask)},
		map[string]*verifyRect{".surface": {Width: 1440, Height: 120}},
		verifyViewport{Width: 1440, Height: 900})
	if len(failures) == 0 {
		t.Fatal("a translucent center passed a fade assertion")
	}
	if !strings.Contains(failures[0], "opaque at the center") {
		t.Fatalf("failure = %q, want it to name the center alpha", failures[0])
	}
}

// The appearance check must carry the VISUAL evidence class. A behavioral
// class would let an ordinary browser text check satisfy the same contract.
func TestRunGeometryCheckCarriesVisualEvidence(t *testing.T) {
	tool := NewVerifyTool(t.TempDir())
	tool.GeometryProbe = func(ctx context.Context, rawURL string, viewport verifyViewport, selectors []string, motion *verifyMotionSpec, timeout time.Duration) (verifyGeometryProbeResult, error) {
		return verifyGeometryProbeResult{
			Rects: map[string]*verifyRect{".surface": {Width: 1440, Height: 120}},
			Styles: map[string]verifyStyleObservation{
				".surface": appearanceStyle(resolvedMaskFixture),
			},
		}, nil
	}
	check := verifyCheckPlan{
		Kind: "browser",
		URL:  "http://127.0.0.1:1/",
		Appearance: []verifyAppearanceAssertion{{
			Selector: ".surface", Effect: "fade", Sides: []string{"left", "right"}, Tolerance: 4,
		}},
	}
	result := tool.runGeometryCheck(agent.Context{Ctx: context.Background()}, check, DefaultVerifyCheckTimeout)
	if result.Status != "PASS" {
		t.Fatalf("status = %s (%s), want PASS", result.Status, result.Detail)
	}
	if result.Verification == nil || result.Verification.Class != agent.VerificationVisual {
		t.Fatalf("verification = %+v, want the VISUAL class", result.Verification)
	}
	if result.Verification.Target.Primary != ".surface" {
		t.Fatalf("target = %+v, want the appearance selector", result.Verification.Target)
	}
	if !result.Asserts {
		t.Fatal("an appearance assertion did not report an assertion")
	}
	if !strings.Contains(result.Detail, "appearance") {
		t.Fatalf("detail = %q, want it to name the appearance observation", result.Detail)
	}
}

// The real browser must expose the resolved mask to the probe. A source-only
// reader would see the declaration but not the cascade; this pins the actual
// value Chrome serializes for a custom-property mask.
func TestVerifyToolAppearanceMeasuresRealRenderedFade(t *testing.T) {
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
body{margin:0;background:#0b0614}
.surface{width:800px;height:120px;background:#c084fc;
  --edge:48px;
  -webkit-mask-image:linear-gradient(90deg,transparent 0,#000 var(--edge),#000 calc(100% - var(--edge)),transparent 100%);
  mask-image:linear-gradient(90deg,transparent 0,#000 var(--edge),#000 calc(100% - var(--edge)),transparent 100%);
}
</style></head><body><div class="surface"></div></body></html>`)
	}))
	defer server.Close()
	result := tool.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"checks": []any{map[string]any{
			"kind": "browser",
			"url":  server.URL,
			"appearance": []any{map[string]any{
				"selector":      ".surface",
				"effect":        "fade",
				"sides":         []any{"left", "right"},
				"minTransition": float64(24),
				"maxTransition": float64(80),
				"tolerance":     float64(4),
			}},
		}},
	})
	if result.IsError {
		if result.FailureClass == agent.ToolFailureInsufficient {
			t.Skipf("real browser appearance unavailable: %s", result.Text)
		}
		t.Fatalf("real appearance check failed: %s", result.Text)
	}
	if result.Verification == nil || result.Verification.Class != agent.VerificationVisual {
		t.Fatalf("verification = %+v, want VISUAL", result.Verification)
	}
	if !strings.Contains(result.Text, "48.0px left") {
		t.Fatalf("text = %q, want the measured fade width", result.Text)
	}
	details := verifyDetails(t, result)
	evidence, ok := details["evidence"].([]map[string]any)
	if !ok || len(evidence) != 1 {
		t.Fatalf("evidence = %#v, want one check", details["evidence"])
	}
	measurements, ok := evidence[0]["appearance"].([]map[string]any)
	if !ok || len(measurements) != 1 {
		t.Fatalf("appearance = %#v, want one measurement", evidence[0]["appearance"])
	}
	if left, _ := measurements[0]["leftTransition"].(float64); math.Abs(left-48) > 0.01 {
		t.Fatalf("leftTransition = %v, want 48", measurements[0]["leftTransition"])
	}
}
