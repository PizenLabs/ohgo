package tools

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
)

// A geometry plan names viewports and measurable predicates. The parser must
// keep the defaults explicit so the check can report which viewport failed.
func TestParseVerifyPlanGeometry(t *testing.T) {
	plan, err := parseVerifyPlan(map[string]any{
		"checks": []any{map[string]any{
			"kind": "browser",
			"url":  "http://127.0.0.1:1/",
			"viewports": []any{
				map[string]any{"width": float64(390)},
				map[string]any{"width": float64(1440), "height": float64(900)},
			},
			"geometry": []any{map[string]any{
				"selector":   ".row",
				"edge":       "left",
				"relativeTo": ".page",
				"tolerance":  float64(0.5),
				"min":        float64(0),
				"max":        float64(100),
			}},
		}},
	})
	if err != nil {
		t.Fatalf("parseVerifyPlan: %v", err)
	}
	check := plan.Checks[0]
	if len(check.Viewports) != 2 {
		t.Fatalf("viewports = %+v, want two", check.Viewports)
	}
	if check.Viewports[0] != (verifyViewport{Width: 390, Height: DefaultVerifyViewportHeight}) {
		t.Fatalf("first viewport = %+v, want 390x%d", check.Viewports[0], DefaultVerifyViewportHeight)
	}
	assertion := check.Geometry[0]
	if assertion.RelativeEdge != "left" || assertion.Tolerance != 0.5 {
		t.Fatalf("assertion = %+v, want relativeEdge left and tolerance 0.5", assertion)
	}
	if assertion.Min == nil || *assertion.Min != 0 || assertion.Max == nil || *assertion.Max != 100 {
		t.Fatalf("bounds = %v..%v, want 0..100", assertion.Min, assertion.Max)
	}
}

func TestParseVerifyPlanGeometryRejectsMalformedAssertions(t *testing.T) {
	cases := []map[string]any{
		{"selector": ".row"},
		{"selector": ".row", "min": float64(0)},
		{"selector": ".row", "edge": "diagonal", "min": float64(0)},
		{"selector": ".row", "edge": "width", "min": float64(10), "max": float64(5)},
		{"selector": "", "edge": "width", "max": float64(5)},
	}
	for _, geometry := range cases {
		_, err := parseVerifyPlan(map[string]any{
			"checks": []any{map[string]any{
				"kind":     "browser",
				"url":      "http://127.0.0.1:1/",
				"geometry": []any{geometry},
			}},
		})
		if err == nil {
			t.Errorf("geometry %v parsed, want an error", geometry)
		}
	}
	// Viewports with no paired layout assertion select nothing; the check
	// falls back to the default single viewport instead of failing the plan.
	fallback, err := parseVerifyPlan(map[string]any{
		"checks": []any{map[string]any{
			"kind":      "browser",
			"url":       "http://127.0.0.1:1/",
			"viewports": []any{map[string]any{"width": float64(390)}},
		}},
	})
	if err != nil {
		t.Fatalf("unpaired viewports rejected the plan: %v", err)
	}
	if got := fallback.Checks[0].Viewports; got != nil {
		t.Fatalf("unpaired viewports = %+v, want the default viewport fallback", got)
	}
	notes := fallback.Checks[0].Notes
	if len(notes) != 1 || !strings.Contains(notes[0], "viewports were ignored") ||
		!strings.Contains(notes[0], "1280x800") {
		t.Fatalf("fallback notes = %v, want a narrowing warning naming the default viewport", notes)
	}
	// A malformed viewport is still an invalid argument, caught before any
	// check runs rather than surfacing as a browser failure.
	if _, err := parseVerifyPlan(map[string]any{
		"checks": []any{map[string]any{
			"kind":      "browser",
			"url":       "http://127.0.0.1:1/",
			"viewports": []any{map[string]any{"height": float64(800)}},
		}},
	}); err == nil {
		t.Fatal("malformed viewport parsed, want an error")
	}
}

func TestEvaluateGeometryComparesEdgesAndBounds(t *testing.T) {
	row := &verifyRect{Left: 40, Right: 1240, Top: 10, Bottom: 20, Width: 1200, Height: 10}
	page := &verifyRect{Left: 40, Right: 1240, Top: 0, Bottom: 30, Width: 1200, Height: 30}
	rects := map[string]*verifyRect{".row": row, ".page": page}
	tolerance := 1.0
	maxWidth := 1100.0

	failures := evaluateGeometry([]verifyGeometryAssertion{
		{Selector: ".row", Edge: "left", RelativeTo: ".page", RelativeEdge: "left", Tolerance: tolerance},
		{Selector: ".row", Edge: "width", Max: &maxWidth, Tolerance: tolerance},
		{Selector: ".row", Within: ".page", Tolerance: tolerance},
	}, rects)
	if len(failures) != 1 || !strings.Contains(failures[0], "above max 1100") {
		t.Fatalf("failures = %v, want only the width bound", failures)
	}

	off := *row
	off.Left = 0
	failures = evaluateGeometry([]verifyGeometryAssertion{
		{Selector: ".row", Edge: "left", RelativeTo: ".page", RelativeEdge: "left", Tolerance: tolerance},
		{Selector: ".row", Within: ".page", Tolerance: tolerance},
	}, map[string]*verifyRect{".row": &off, ".page": page})
	if len(failures) != 2 {
		t.Fatalf("failures = %v, want alignment and containment failures", failures)
	}

	failures = evaluateGeometry([]verifyGeometryAssertion{
		{Selector: ".missing", Edge: "width", Max: &maxWidth},
	}, rects)
	if len(failures) != 1 || !strings.Contains(failures[0], ".missing was not found") {
		t.Fatalf("failures = %v, want a missing-selector failure", failures)
	}
}

func geometryPlan() map[string]any {
	return map[string]any{
		"checks": []any{map[string]any{
			"kind": "browser",
			"url":  "http://127.0.0.1:1/",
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
	}
}

// The measurement path must run once per viewport and evaluate the same
// assertions at each size. A failing mobile probe names the width that broke
// the layout, while the passing desktop probe is not reported as a failure.
func TestVerifyToolBrowserGeometryRunsAcrossViewports(t *testing.T) {
	tool := NewVerifyTool(t.TempDir())
	tool.GeometryProbe = func(_ context.Context, _ string, viewport verifyViewport, _ []string, _ *verifyMotionSpec, _ time.Duration) (verifyGeometryProbeResult, error) {
		if viewport.Width == 390 {
			return verifyGeometryProbeResult{Rects: map[string]*verifyRect{
				".row":  {Left: 0, Right: 390, Width: 390},
				".page": {Left: 20, Right: 370, Width: 350},
			}}, nil
		}
		return verifyGeometryProbeResult{Rects: map[string]*verifyRect{
			".row":  {Left: 40, Right: 1240, Width: 1200},
			".page": {Left: 40, Right: 1240, Width: 1200},
		}}, nil
	}
	result := tool.Execute(agent.Context{Ctx: context.Background()}, geometryPlan())
	if !result.IsError {
		t.Fatalf("misaligned mobile row passed: %s", result.Text)
	}
	if !strings.Contains(result.Text, "viewport 390x844") {
		t.Fatalf("failure did not name the failing viewport: %s", result.Text)
	}
	if strings.Contains(result.Text, "viewport 1280x800") {
		t.Fatalf("a viewport that passed was reported as failing: %s", result.Text)
	}
}

// A layout that aligns at every viewport passes and carries the measured rects
// as evidence, so a later reader can see the pixels the verdict rests on.
func TestVerifyToolBrowserGeometryPassesAndReportsMeasurements(t *testing.T) {
	tool := NewVerifyTool(t.TempDir())
	tool.GeometryProbe = func(_ context.Context, _ string, _ verifyViewport, _ []string, _ *verifyMotionSpec, _ time.Duration) (verifyGeometryProbeResult, error) {
		return verifyGeometryProbeResult{
			Rects: map[string]*verifyRect{
				".row":  {Left: 20, Right: 380, Width: 360},
				".page": {Left: 20, Right: 380, Width: 360},
			},
			Text: "rendered portfolio",
		}, nil
	}
	plan := geometryPlan()
	check := plan["checks"].([]any)[0].(map[string]any)
	check["contains"] = []any{"rendered portfolio"}
	result := tool.Execute(agent.Context{Ctx: context.Background()}, plan)
	if result.IsError {
		t.Fatalf("aligned layout failed: %s", result.Text)
	}
	if !result.Verifies {
		t.Fatal("a passing geometry check did not count as verification")
	}
	if !strings.Contains(result.Text, "3 geometry assertion(s) across 2 viewport(s)") {
		t.Fatalf("detail = %q, want the assertion and viewport counts", result.Text)
	}
	details := verifyDetails(t, result)
	evidence, ok := details["evidence"].([]map[string]any)
	if !ok || len(evidence) != 1 {
		t.Fatalf("evidence = %#v, want one check entry", details["evidence"])
	}
	measurements, ok := evidence[0]["geometry"].([]map[string]any)
	if !ok || len(measurements) != 4 {
		t.Fatalf("geometry evidence = %#v, want two selectors at two viewports", evidence[0]["geometry"])
	}
}

// A plan that only measures selectors has no claim to establish. It is a
// successful observation, never verification evidence, and its text must say
// so instead of a bare PASS.
func TestVerifyMeasurementOnlyPlanIsAnObservation(t *testing.T) {
	tool := NewVerifyTool(t.TempDir())
	tool.GeometryProbe = func(_ context.Context, _ string, _ verifyViewport, _ []string, _ *verifyMotionSpec, _ time.Duration) (verifyGeometryProbeResult, error) {
		return verifyGeometryProbeResult{Rects: map[string]*verifyRect{
			".row": {Left: 20, Right: 380, Width: 360},
		}}, nil
	}
	plan := map[string]any{
		"checks": []any{map[string]any{
			"kind": "browser",
			"url":  "http://127.0.0.1:1/",
			"viewports": []any{
				map[string]any{"width": float64(1280), "height": float64(800)},
			},
			"measure": []any{".row"},
		}},
	}
	result := tool.Execute(agent.Context{Ctx: context.Background()}, plan)
	if result.IsError {
		t.Fatalf("a measurement observation failed: %s", result.Text)
	}
	if result.Verifies {
		t.Fatal("a measurement-only plan was recorded as verification")
	}
	if result.Verification != nil {
		t.Fatalf("a measurement-only plan carried verification evidence: %+v", result.Verification)
	}
	for _, want := range []string{"PASS (observation only; no assertion)", "measurement is an observation", "Add an expected value"} {
		if !strings.Contains(result.Text, want) {
			t.Fatalf("result = %q, want %q", result.Text, want)
		}
	}
}

// A missing browser capability remains UNSUPPORTED, not a failed assertion.
func TestVerifyToolBrowserGeometryReportsUnsupported(t *testing.T) {
	tool := NewVerifyTool(t.TempDir())
	tool.GeometryProbe = func(_ context.Context, _ string, _ verifyViewport, _ []string, _ *verifyMotionSpec, _ time.Duration) (verifyGeometryProbeResult, error) {
		return verifyGeometryProbeResult{}, fmt.Errorf("%w: test", errGeometryUnsupported)
	}
	result := tool.Execute(agent.Context{Ctx: context.Background()}, geometryPlan())
	if !result.IsError {
		t.Fatalf("unsupported geometry passed: %s", result.Text)
	}
	if result.FailureClass != agent.ToolFailureInsufficient {
		t.Fatalf("failure class = %q, want %q", result.FailureClass, agent.ToolFailureInsufficient)
	}
	if result.Verifies {
		t.Fatal("an unrun geometry check was recorded as verification")
	}
}

// The browser check must name the component it observed so a later diagnosis
// and recovery can be compared. A failed coverage attempt is a diagnosis of the
// same target, not a successful verification.
func TestVerifyBrowserEvidenceCarriesTheObservedTarget(t *testing.T) {
	plan := map[string]any{
		"checks": []any{map[string]any{
			"kind": "browser",
			"url":  "http://127.0.0.1:1/",
			"motion": map[string]any{
				"selector": ".track",
				"repeat":   ".unit",
				"cover":    ".viewport",
				"items":    ".card",
			},
		}},
	}
	baseProbe := func(covered bool) func(context.Context, string, verifyViewport, []string, *verifyMotionSpec, time.Duration) (verifyGeometryProbeResult, error) {
		return func(_ context.Context, _ string, _ verifyViewport, _ []string, _ *verifyMotionSpec, _ time.Duration) (verifyGeometryProbeResult, error) {
			return verifyGeometryProbeResult{
				Rects: map[string]*verifyRect{
					".track":    {Width: 200},
					".unit":     {Width: 100},
					".viewport": {Width: 1000},
					".card":     {Width: 100},
				},
				Motion: &verifyMotionObservation{
					Found:    true,
					Infinite: true,
					Duration: 1000,
					Samples: []verifyMotionSample{
						{Progress: 0, Value: "matrix(1, 0, 0, 1, 0, 0)"},
						{Progress: 1, Value: "matrix(1, 0, 0, 1, -100, 0)"},
					},
					Coverage: []verifyCoverageSample{
						{Progress: 0, Covered: covered, Gap: coverageGap(covered)},
						{Progress: 1, Covered: covered, Gap: coverageGap(covered)},
					},
				},
			}, nil
		}
	}

	passed := NewVerifyTool(t.TempDir())
	passed.GeometryProbe = baseProbe(true)
	ok := passed.Execute(agent.Context{Ctx: context.Background()}, plan)
	if ok.IsError || !ok.Verifies {
		t.Fatalf("covered cycle failed: %s", ok.Text)
	}
	if ok.Verification == nil || ok.Verification.Target.Primary != ".track" ||
		ok.Verification.Target.Key() == "" {
		t.Fatalf("passing evidence target = %+v, want .track", ok.Verification)
	}
	if ok.Diagnosis != nil {
		t.Fatalf("passing check carried a diagnosis: %+v", ok.Diagnosis)
	}

	failed := NewVerifyTool(t.TempDir())
	failed.GeometryProbe = baseProbe(false)
	bad := failed.Execute(agent.Context{Ctx: context.Background()}, plan)
	if !bad.IsError || bad.Diagnosis == nil {
		t.Fatalf("gap did not produce a diagnosis: error=%t text=%s", bad.IsError, bad.Text)
	}
	if bad.Diagnosis.Target.Key() != ok.Verification.Target.Key() {
		t.Fatalf("diagnosis target = %+v, recovery target = %+v", bad.Diagnosis.Target, ok.Verification.Target)
	}
	if bad.Diagnosis.Class != agent.VerificationCoverage {
		t.Fatalf("diagnosis class = %s, want COVERAGE", bad.Diagnosis.Class)
	}
}

func coverageGap(covered bool) float64 {
	if covered {
		return 0
	}
	return 657
}

// A measure-only observation must name an absent selector. Returning an empty
// detail made a PASS read as if the element had been observed; a transient
// element that is not in the initial DOM is a "not found" observation.
func TestMeasuredTextReportsAbsentSelector(t *testing.T) {
	viewports := []verifyViewport{{Width: 1440, Height: 900}}
	text := measuredText([]string{".click-ripple"}, viewports, nil)
	if !strings.Contains(text, ".click-ripple not found") {
		t.Fatalf("measuredText = %q, want the absent selector named", text)
	}
	if !strings.Contains(text, "1440x900") {
		t.Fatalf("measuredText = %q, want the viewport named", text)
	}
}

// A narrowed plan must surface its note in both the rendered result and the
// structured check evidence, so the auditor and user can see the check did
// not measure the requested viewport set.
func TestVerifyCheckNotesSurfaceInTextAndDetails(t *testing.T) {
	note := "viewports were ignored because no geometry, motion, measure, or appearance assertion used them; check ran at the default 1280x800 viewport"
	plan := verifyPlan{Checks: []verifyCheckPlan{{Kind: "browser", Name: "responsive"}}}
	results := []verifyCheckResult{{
		Kind: "browser", Name: "responsive", Status: "PASS", Asserts: true,
		Notes: []string{note},
	}}
	text := renderVerification(plan, nil, results, verificationOutcome{Status: "PASS"}, "no service", 0)
	if !strings.Contains(text, "note: "+note) {
		t.Fatalf("rendered result omitted the fallback note:\n%s", text)
	}
	details := verificationDetails(plan, nil, results, verificationOutcome{Status: "PASS"}, "no service", 0)
	evidence, ok := details["evidence"].([]map[string]any)
	if !ok || len(evidence) != 1 {
		t.Fatalf("evidence = %#v, want one check entry", details["evidence"])
	}
	notes, ok := evidence[0]["notes"].([]string)
	if !ok || len(notes) != 1 || notes[0] != note {
		t.Fatalf("structured notes = %#v, want %q", evidence[0]["notes"], note)
	}
}

// The passing geometry evidence carries the measured assertions and rects so
// completion can prove a requested size or fit outcome, not only that some
// behavioral check passed.
func TestVerifyGeometryEvidenceCarriesMeasuredLayout(t *testing.T) {
	tool := NewVerifyTool(t.TempDir())
	tool.GeometryProbe = func(_ context.Context, _ string, _ verifyViewport, _ []string, _ *verifyMotionSpec, _ time.Duration) (verifyGeometryProbeResult, error) {
		return verifyGeometryProbeResult{Rects: map[string]*verifyRect{
			"#game":  {Left: 100, Top: 80, Right: 1100, Bottom: 642.5, Width: 1000, Height: 562.5},
			".panel": {Left: 200, Top: 150, Right: 700, Bottom: 400, Width: 500, Height: 250},
			".stage": {Left: 100, Top: 80, Right: 1100, Bottom: 675, Width: 1000, Height: 595},
		}}, nil
	}
	plan := map[string]any{"checks": []any{map[string]any{
		"kind": "browser",
		"url":  "http://127.0.0.1:1/",
		"viewports": []any{
			map[string]any{"width": float64(1280), "height": float64(800)},
		},
		"geometry": []any{
			map[string]any{"selector": "#game", "edge": "width", "min": float64(900)},
			map[string]any{"selector": ".panel", "within": ".stage"},
		},
	}}}
	result := tool.Execute(agent.Context{Ctx: context.Background()}, plan)
	if result.IsError || !result.Verifies {
		t.Fatalf("geometry check failed: %s", result.Text)
	}
	layout := result.Verification.Layout
	if layout == nil {
		t.Fatal("passing geometry evidence carried no measured layout")
	}
	if len(layout.Viewports) != 1 || layout.Viewports[0] != "1280x800" {
		t.Fatalf("viewports = %v, want 1280x800", layout.Viewports)
	}
	if len(layout.Assertions) != 2 || layout.Assertions[0].Selector != "#game" ||
		layout.Assertions[0].Edge != "width" || layout.Assertions[0].Min == nil ||
		*layout.Assertions[0].Min != 900 || layout.Assertions[1].Within != ".stage" {
		t.Fatalf("assertions = %+v, want the evaluated size and containment predicates", layout.Assertions)
	}
	if len(layout.Rects) != 3 {
		t.Fatalf("rects = %+v, want the three measured selectors", layout.Rects)
	}
	var game *agent.LayoutRect
	for i := range layout.Rects {
		if layout.Rects[i].Selector == "#game" {
			game = &layout.Rects[i]
		}
	}
	if game == nil || game.Width != 1000 || game.Height != 562.5 || game.Viewport != "1280x800" {
		t.Fatalf("game rect = %+v, want the measured #game box", game)
	}
}
