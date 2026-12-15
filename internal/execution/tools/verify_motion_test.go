package tools

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
)

// A motion block is parsed with explicit defaults so the probe and the verdict
// agree on how many phases were sampled and how much drift is allowed.
func TestParseVerifyPlanMotion(t *testing.T) {
	plan, err := parseVerifyPlan(map[string]any{
		"checks": []any{map[string]any{
			"kind": "browser",
			"url":  "http://127.0.0.1:1/",
			"motion": map[string]any{
				"selector": ".track",
				"repeat":   ".group",
			},
		}},
	})
	if err != nil {
		t.Fatalf("parseVerifyPlan: %v", err)
	}
	motion := plan.Checks[0].Motion
	if motion == nil {
		t.Fatal("motion block was dropped")
	}
	if motion.Property != "transform" || motion.Samples != DefaultVerifyMotionSamples || motion.Tolerance != DefaultVerifyMotionToler {
		t.Fatalf("motion = %+v, want transform defaults", motion)
	}
	if motion.Repeat != ".group" {
		t.Fatalf("repeat = %q, want .group", motion.Repeat)
	}
}

func TestParseVerifyPlanMotionRejectsMalformedBlocks(t *testing.T) {
	cases := []map[string]any{
		{"selector": ""},
		{"selector": ".track", "samples": float64(1)},
		{"selector": ".track", "samples": float64(MaxVerifyMotionSamples + 1)},
		{"selector": ".track", "tolerance": float64(-1)},
	}
	for _, motion := range cases {
		_, err := parseVerifyPlan(map[string]any{
			"checks": []any{map[string]any{
				"kind":   "browser",
				"url":    "http://127.0.0.1:1/",
				"motion": motion,
			}},
		})
		if err == nil {
			t.Fatalf("motion %#v parsed, want an error", motion)
		}
	}
	if _, err := parseVerifyPlan(map[string]any{
		"checks": []any{map[string]any{
			"kind":    "command",
			"command": "true",
			"motion":  map[string]any{"selector": ".track"},
		}},
	}); err == nil {
		t.Fatal("motion on a command check parsed, want an error")
	}
}

// The loop contract is the cycle advance, not the keyframe value: a shift of
// exactly one repeated unit closes the seam, and any other distance leaves a
// gap or repeats content. This is the assertion a rendered snapshot cannot
// make, so its failure mode must name the measured pixels.
func TestEvaluateMotionCycleAdvanceEqualsRepeatedUnit(t *testing.T) {
	spec := &verifyMotionSpec{Selector: ".track", Repeat: ".unit", Property: "transform", Samples: 5, Tolerance: 2}
	rects := map[string]*verifyRect{".unit": {Width: 100, Height: 40}}
	samples := func(last float64) *verifyMotionObservation {
		return &verifyMotionObservation{
			Found: true, Infinite: true, Duration: 1000,
			Samples: []verifyMotionSample{
				{Progress: 0, Value: "matrix(1, 0, 0, 1, 0, 0)"},
				{Progress: 0.5, Value: "matrix(1, 0, 0, 1, " + formatFloat(last/2) + ", 0)"},
				{Progress: 1, Value: "matrix(1, 0, 0, 1, " + formatFloat(last) + ", 0)"},
			},
		}
	}
	failures, closed := evaluateMotion(spec, samples(-100), rects)
	if len(failures) != 0 || !closed {
		t.Fatalf("one-unit advance = %v closed=%v, want pass", failures, closed)
	}
	failures, closed = evaluateMotion(spec, samples(-50), rects)
	if len(failures) == 0 || closed {
		t.Fatalf("half-unit advance passed: %v closed=%v", failures, closed)
	}
	if !strings.Contains(failures[0], "50px") || !strings.Contains(failures[0], "100px") {
		t.Fatalf("failure = %q, want the measured advance and unit width", failures[0])
	}
}

// Without a declared repeated unit there is no seam to measure. Movement is
// the observation; an advancing or alternating animation must not be recorded
// as a failed loop just because its one-iteration endpoints differ.
func TestEvaluateMotionWithoutRepeatObservesMovementOnly(t *testing.T) {
	spec := &verifyMotionSpec{Selector: ".track", Property: "transform", Samples: 3, Tolerance: 2}
	cases := []struct {
		name string
		last string
	}{
		{"returning", "matrix(1, 0, 0, 1, 0, 0)"},
		{"advancing", "matrix(1, 0, 0, 1, -100, 0)"},
		{"alternating", "matrix(1.1, 0, 0, 1.1, -38.0156, 50.6875)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			observed := &verifyMotionObservation{Found: true, Infinite: true, Duration: 1000, Samples: []verifyMotionSample{
				{Progress: 0, Value: "matrix(1, 0, 0, 1, 0, 0)"},
				{Progress: 0.5, Value: "matrix(1, 0, 0, 1, -50, 0)"},
				{Progress: 1, Value: tc.last},
			}}
			failures, closed := evaluateMotion(spec, observed, nil)
			if len(failures) != 0 || closed {
				t.Fatalf("movement-only observation = %v closed=%v, want a pass without a loop class", failures, closed)
			}
		})
	}
}

// A passing coverage sample without a declared repeated unit did not measure a
// cycle. It must stay MOTION evidence; COVERAGE is reserved for a measured
// cycle whose phases also covered the viewport.
func TestVerifyToolCoverageWithoutRepeatIsNotCoverageClass(t *testing.T) {
	tool := NewVerifyTool(t.TempDir())
	tool.GeometryProbe = func(_ context.Context, _ string, _ verifyViewport, _ []string, _ *verifyMotionSpec, _ time.Duration) (verifyGeometryProbeResult, error) {
		return verifyGeometryProbeResult{
			Rects: map[string]*verifyRect{
				".viewport": {Width: 300},
				".unit":     {Width: 100},
			},
			Motion: &verifyMotionObservation{
				Found: true, Infinite: true, Duration: 1000,
				Samples: []verifyMotionSample{
					{Progress: 0, Value: "matrix(1, 0, 0, 1, 0, 0)"},
					{Progress: 0.5, Value: "matrix(1, 0, 0, 1, -50, 0)"},
					{Progress: 1, Value: "matrix(1, 0, 0, 1, -100, 0)"},
				},
				Coverage: []verifyCoverageSample{
					{Progress: 0, Covered: true},
					{Progress: 0.5, Covered: true},
					{Progress: 1, Covered: true},
				},
			},
		}, nil
	}
	result := tool.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"checks": []any{map[string]any{
			"kind": "browser",
			"url":  "http://127.0.0.1:1/",
			"motion": map[string]any{
				"selector": ".track",
				"cover":    ".viewport",
				"items":    ".unit",
				"samples":  float64(3),
			},
		}},
	})
	if result.IsError {
		t.Fatalf("a covered movement-only check failed: %s", result.Text)
	}
	if result.Verification == nil || result.Verification.Class != agent.VerificationMotion {
		t.Fatalf("verification = %+v, want MOTION without a declared repeat", result.Verification)
	}
}

// A still element has no motion to certify even when its animation metadata is
// present. Every sample being identical is the failure mode.
func TestEvaluateMotionRejectsStillElement(t *testing.T) {
	spec := &verifyMotionSpec{Selector: ".track", Samples: 3, Tolerance: 2}
	still := &verifyMotionObservation{Found: true, Infinite: true, Duration: 1000, Samples: []verifyMotionSample{
		{Progress: 0, Value: "matrix(1, 0, 0, 1, 0, 0)"},
		{Progress: 0.5, Value: "matrix(1, 0, 0, 1, 0, 0)"},
		{Progress: 1, Value: "matrix(1, 0, 0, 1, 0, 0)"},
	}}
	failures, _ := evaluateMotion(spec, still, nil)
	if len(failures) == 0 || !strings.Contains(failures[0], "does not move") {
		t.Fatalf("failure = %v, want a no-motion error", failures)
	}
}

func motionPlan() map[string]any {
	return map[string]any{
		"checks": []any{map[string]any{
			"kind": "browser",
			"url":  "http://127.0.0.1:1/",
			"motion": map[string]any{
				"selector": ".track",
				"repeat":   ".unit",
			},
		}},
	}
}

func motionProbe(advance float64) func(context.Context, string, verifyViewport, []string, *verifyMotionSpec, time.Duration) (verifyGeometryProbeResult, error) {
	return func(_ context.Context, _ string, _ verifyViewport, _ []string, _ *verifyMotionSpec, _ time.Duration) (verifyGeometryProbeResult, error) {
		return verifyGeometryProbeResult{
			Rects: map[string]*verifyRect{
				".track": {Width: 300},
				".unit":  {Width: 100},
			},
			Motion: &verifyMotionObservation{
				Found: true, Infinite: true, Duration: 1000,
				Samples: []verifyMotionSample{
					{Progress: 0, Value: "matrix(1, 0, 0, 1, 0, 0)"},
					{Progress: 0.5, Value: "matrix(1, 0, 0, 1, " + formatFloat(advance/2) + ", 0)"},
					{Progress: 1, Value: "matrix(1, 0, 0, 1, " + formatFloat(advance) + ", 0)"},
				},
			},
		}, nil
	}
}

// A measured cycle is loop evidence, which the answer gate requires before it
// can publish a continuity claim.
func TestVerifyToolMotionSetsLoopClass(t *testing.T) {
	tool := NewVerifyTool(t.TempDir())
	tool.GeometryProbe = motionProbe(-100)
	result := tool.Execute(agent.Context{Ctx: context.Background()}, motionPlan())
	if result.IsError {
		t.Fatalf("a one-unit cycle failed: %s", result.Text)
	}
	if result.Verification == nil || result.Verification.Class != agent.VerificationLoop {
		t.Fatalf("verification = %+v, want the LOOP class", result.Verification)
	}
	if !strings.Contains(result.Text, "cycle 100.0px = .unit width 100.0px (3 samples, infinite)") {
		t.Fatalf("text = %q, want the measured cycle and unit", result.Text)
	}
	details := verifyDetails(t, result)
	evidence := details["evidence"].([]map[string]any)
	if _, ok := evidence[0]["motion"]; !ok {
		t.Fatalf("motion samples missing from evidence: %#v", evidence[0])
	}
}

// A cycle that advances by anything other than the repeated unit is a seam
// failure, and the verdict must name both measured distances.
func TestVerifyToolMotionCycleMismatchFails(t *testing.T) {
	tool := NewVerifyTool(t.TempDir())
	tool.GeometryProbe = motionProbe(-50)
	result := tool.Execute(agent.Context{Ctx: context.Background()}, motionPlan())
	if !result.IsError {
		t.Fatalf("a half-unit cycle passed: %s", result.Text)
	}
	if !strings.Contains(result.Text, "advances 50px") || !strings.Contains(result.Text, "100px") {
		t.Fatalf("failure = %q, want the advance and the unit width", result.Text)
	}
	if result.Verification != nil && result.Verification.Class == agent.VerificationLoop {
		t.Fatal("a failing cycle was recorded as loop evidence")
	}
}

// formatFloat keeps the synthetic matrices readable without pulling the full
// number formatting into every case.
func formatFloat(value float64) string {
	return strconv.FormatFloat(value, 'f', -1, 64)
}

// A probe that never measured the page cannot leave the strongest class
// behind. The class says what was observed, so a transport failure is not a
// measured cycle even when a later check in the same plan passes.
func TestVerifyToolMotionProbeErrorIsNotLoopEvidence(t *testing.T) {
	tool := NewVerifyTool(t.TempDir())
	tool.GeometryProbe = func(_ context.Context, _ string, _ verifyViewport, _ []string, _ *verifyMotionSpec, _ time.Duration) (verifyGeometryProbeResult, error) {
		return verifyGeometryProbeResult{}, fmt.Errorf("connection reset")
	}
	result := tool.Execute(agent.Context{Ctx: context.Background()}, motionPlan())
	if !result.IsError {
		t.Fatalf("a failed probe passed: %s", result.Text)
	}
	if result.Verification != nil && result.Verification.Class == agent.VerificationLoop {
		t.Fatalf("a failed probe was recorded as loop evidence: %+v", result.Verification)
	}
}

// {url} is an origin, not the readiness page. A check that appends a path is
// the common form, and both observed failures ("/index.html/index.html" and
// ":8765index.html") came from the old expansion.
func TestExpandVerifyURLUsesServiceOrigin(t *testing.T) {
	base := "http://127.0.0.1:8765/index.html"
	cases := []struct{ raw, want string }{
		{"{url}/index.html", "http://127.0.0.1:8765/index.html"},
		{"{url}/api?port={port}", "http://127.0.0.1:8765/api?port=8765"},
		{"{url}/", "http://127.0.0.1:8765/"},
	}
	for _, test := range cases {
		if got := expandVerifyURL(test.raw, base, "8765"); got != test.want {
			t.Fatalf("expand %q = %q, want %q", test.raw, got, test.want)
		}
	}
}

func TestParseVerifyPlanMeasure(t *testing.T) {
	plan, err := parseVerifyPlan(map[string]any{
		"checks": []any{map[string]any{
			"kind":    "browser",
			"url":     "http://127.0.0.1:1/",
			"measure": []any{".track", ".group", ".track"},
		}},
	})
	if err != nil {
		t.Fatalf("parseVerifyPlan: %v", err)
	}
	measure := plan.Checks[0].Measure
	if len(measure) != 2 || measure[0] != ".track" || measure[1] != ".group" {
		t.Fatalf("measure = %#v, want the deduplicated selector order", measure)
	}
	if _, err := parseVerifyPlan(map[string]any{
		"checks": []any{map[string]any{
			"kind":    "command",
			"command": "true",
			"measure": []any{".track"},
		}},
	}); err == nil {
		t.Fatal("measure on a command check parsed, want an error")
	}
}

// Reading a width is an observation, not a passing claim. The values must reach
// the model, and a measure-only plan must not count as verification evidence.
func TestVerifyToolMeasureReportsValuesWithoutAsserting(t *testing.T) {
	tool := NewVerifyTool(t.TempDir())
	tool.GeometryProbe = func(_ context.Context, _ string, _ verifyViewport, _ []string, _ *verifyMotionSpec, _ time.Duration) (verifyGeometryProbeResult, error) {
		return verifyGeometryProbeResult{Rects: map[string]*verifyRect{
			".group": {Left: 40, Top: 300, Width: 1147.171875, Height: 260},
		}}, nil
	}
	result := tool.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"checks": []any{map[string]any{
			"kind":    "browser",
			"url":     "http://127.0.0.1:1/",
			"measure": []any{".group"},
		}},
	})
	if result.IsError {
		t.Fatalf("a measurement failed: %s", result.Text)
	}
	if result.Verifies {
		t.Fatal("a measure-only check counted as verification")
	}
	for _, want := range []string{"1 measured selector(s)", "1147.2x260.0", "@ 40.0,300.0"} {
		if !strings.Contains(result.Text, want) {
			t.Fatalf("text = %q, want %q", result.Text, want)
		}
	}
	if result.Verification != nil {
		t.Fatalf("measure-only check carried verification evidence: %+v", result.Verification)
	}
}

// A mathematically closed cycle can still expose a hole. Coverage is a
// separate property: every sampled phase must fill the viewport, and an
// excessive blank span must fail the check even though the advance equals one
// repeated unit.
func TestEvaluateMotionCoverageRejectsAClosedCycleWithAHole(t *testing.T) {
	spec := &verifyMotionSpec{
		Selector: ".track", Repeat: ".unit", Property: "transform",
		Samples: 5, Tolerance: 2, Cover: ".viewport", Items: ".card", MaxGap: 32,
	}
	rects := map[string]*verifyRect{".unit": {Width: 100, Height: 40}}
	observation := &verifyMotionObservation{
		Found: true, Infinite: true, Duration: 1000,
		Samples: []verifyMotionSample{
			{Progress: 0, Value: "matrix(1, 0, 0, 1, 0, 0)"},
			{Progress: 1, Value: "matrix(1, 0, 0, 1, -100, 0)"},
		},
		Coverage: []verifyCoverageSample{
			{Progress: 0, Covered: true, Gap: 10},
			{Progress: 0.5, Covered: false, Gap: 375},
			{Progress: 1, Covered: true, Gap: 10},
		},
	}
	failures, closed := evaluateMotion(spec, observation, rects)
	if len(failures) == 0 || closed {
		t.Fatalf("a closed cycle with a 375px hole passed: failures=%v closed=%v", failures, closed)
	}
	if !strings.Contains(failures[0], "375") || !strings.Contains(failures[0], "gap") {
		t.Fatalf("failure = %q, want the measured gap", failures[0])
	}
	observation.Coverage = []verifyCoverageSample{
		{Progress: 0, Covered: true, Gap: 10},
		{Progress: 0.5, Covered: true, Gap: 14},
		{Progress: 1, Covered: true, Gap: 10},
	}
	if failures, closed := evaluateMotion(spec, observation, rects); len(failures) != 0 || !closed {
		t.Fatalf("a covered cycle failed: %v closed=%v", failures, closed)
	}
}

// The coverage pair and its tolerance are parsed explicitly and reject a
// half-specified plan.
func TestParseVerifyPlanMotionCoverage(t *testing.T) {
	plan, err := parseVerifyPlan(map[string]any{
		"checks": []any{map[string]any{
			"kind": "browser",
			"url":  "http://127.0.0.1:1/",
			"motion": map[string]any{
				"selector": ".track",
				"repeat":   ".unit",
				"cover":    ".viewport",
				"items":    ".card",
				"maxGap":   float64(20),
			},
		}},
	})
	if err != nil {
		t.Fatalf("parseVerifyPlan: %v", err)
	}
	motion := plan.Checks[0].Motion
	if motion.Cover != ".viewport" || motion.Items != ".card" || motion.MaxGap != 20 {
		t.Fatalf("motion = %+v, want the coverage selectors and tolerance", motion)
	}
	for _, bad := range []map[string]any{
		{"selector": ".track", "cover": ".viewport"},
		{"selector": ".track", "items": ".card"},
		{"selector": ".track", "maxGap": float64(10)},
		{"selector": ".track", "cover": ".viewport", "items": ".card", "maxGap": float64(MaxVerifyGapTolerance + 1)},
	} {
		if _, err := parseVerifyPlan(map[string]any{
			"checks": []any{map[string]any{
				"kind": "browser", "url": "http://127.0.0.1:1/", "motion": bad,
			}},
		}); err == nil {
			t.Fatalf("motion %#v parsed, want an error", bad)
		}
	}
}

// A scale pulse changes a unitless matrix component by a few hundredths. The
// pixel tolerance used for translation used to classify every phase as equal,
// so a valid menu pulse failed as "does not move".
func TestScaleTransformCountsAsMovement(t *testing.T) {
	spec := &verifyMotionSpec{Selector: "#btn", Property: "transform", Samples: 5, Tolerance: DefaultVerifyMotionToler}
	observed := &verifyMotionObservation{
		Found:    true,
		Infinite: true,
		Duration: 1200,
		Samples: []verifyMotionSample{
			{Progress: 0, Value: "matrix(1, 0, 0, 1, 0, 0)"},
			{Progress: 0.5, Value: "matrix(1.0175, 0, 0, 1.0175, 0, 0)"},
			{Progress: 1, Value: "matrix(1.035, 0, 0, 1.035, 0, 0)"},
		},
	}
	failures, _ := evaluateMotion(spec, observed, nil)
	if len(failures) != 0 {
		t.Fatalf("a scale pulse was judged stationary: %v", failures)
	}
}

func TestParseVerifyPlanMotionExpectAbsent(t *testing.T) {
	plan, err := parseVerifyPlan(map[string]any{
		"checks": []any{map[string]any{
			"kind":   "browser",
			"url":    "http://127.0.0.1:1/",
			"motion": map[string]any{"selector": ".work-item", "expect": "absent"},
		}},
	})
	if err != nil {
		t.Fatalf("parseVerifyPlan: %v", err)
	}
	motion := plan.Checks[0].Motion
	if motion == nil || motion.Expect != MotionExpectAbsent || motion.Selector != ".work-item" {
		t.Fatalf("motion = %+v, want an absence check on .work-item", motion)
	}
	for _, mixed := range []map[string]any{
		{"selector": ".work-item", "expect": "absent", "samples": float64(5)},
		{"selector": ".work-item", "expect": "absent", "repeat": ".unit"},
		{"selector": ".work-item", "expect": "absent", "property": "opacity"},
		{"selector": ".work-item", "expect": "static"},
	} {
		if _, err := parseVerifyPlan(map[string]any{
			"checks": []any{map[string]any{
				"kind":   "browser",
				"url":    "http://127.0.0.1:1/",
				"motion": mixed,
			}},
		}); err == nil {
			t.Fatalf("motion %#v parsed, want a semantic error", mixed)
		}
	}
}

func TestEvaluateMotionAbsentRequiresObservedStaticElement(t *testing.T) {
	spec := &verifyMotionSpec{Selector: ".work-item", Expect: MotionExpectAbsent}
	if failures, _ := evaluateMotion(spec, &verifyMotionObservation{Exists: true}, nil); len(failures) != 0 {
		t.Fatalf("static existing element failed absence: %v", failures)
	}
	failures, _ := evaluateMotion(spec, &verifyMotionObservation{Exists: true, Found: true, Duration: 1200}, nil)
	if len(failures) == 0 || !strings.Contains(failures[0], "still has an active animation") {
		t.Fatalf("animated element passed absence: %v", failures)
	}
	failures, _ = evaluateMotion(spec, &verifyMotionObservation{Exists: false}, nil)
	if len(failures) == 0 || !strings.Contains(failures[0], "was not found") {
		t.Fatalf("missing selector passed absence: %v", failures)
	}
}

// Removing an animation must be verifiable as a passing motion check rather
// than a failing sample attempt.
func TestVerifyToolMotionAbsentPassesForStaticElement(t *testing.T) {
	tool := NewVerifyTool(t.TempDir())
	tool.GeometryProbe = func(_ context.Context, _ string, _ verifyViewport, _ []string, _ *verifyMotionSpec, _ time.Duration) (verifyGeometryProbeResult, error) {
		return verifyGeometryProbeResult{
			Rects:  map[string]*verifyRect{".work-item": {Width: 900, Height: 160}},
			Motion: &verifyMotionObservation{Exists: true},
		}, nil
	}
	complete := tool.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"checks": []any{map[string]any{
			"kind":   "browser",
			"url":    "http://127.0.0.1:1/",
			"motion": map[string]any{"selector": ".work-item", "expect": "absent"},
		}},
	})
	if complete.IsError || !complete.Verifies {
		t.Fatalf("a static element failed its absence check: %s", complete.Text)
	}
	if complete.Verification == nil || complete.Verification.Class != agent.VerificationMotion {
		t.Fatalf("verification = %+v, want MOTION", complete.Verification)
	}
	if !strings.Contains(complete.Text, "motion absent verified") || !strings.Contains(complete.Text, ".work-item has no active animation") {
		t.Fatalf("text = %q, want the static observation named", complete.Text)
	}
	details := verifyDetails(t, complete)
	evidence := details["evidence"].([]map[string]any)
	motion := evidence[0]["motion"].([]map[string]any)
	if exists, _ := motion[0]["exists"].(bool); !exists {
		t.Fatalf("motion evidence = %#v, want exists=true", motion[0])
	}
}

// A selector that disappeared cannot prove an element became static; the
// failure names the distinction so a typo cannot pass as removal.
func TestVerifyToolMotionAbsentRejectsMissingSelector(t *testing.T) {
	tool := NewVerifyTool(t.TempDir())
	tool.GeometryProbe = func(_ context.Context, _ string, _ verifyViewport, _ []string, _ *verifyMotionSpec, _ time.Duration) (verifyGeometryProbeResult, error) {
		return verifyGeometryProbeResult{Motion: &verifyMotionObservation{Exists: false}}, nil
	}
	result := tool.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"checks": []any{map[string]any{
			"kind":   "browser",
			"url":    "http://127.0.0.1:1/",
			"motion": map[string]any{"selector": ".missing", "expect": "absent"},
		}},
	})
	if !result.IsError || !strings.Contains(result.Text, "was not found") {
		t.Fatalf("missing selector absence result = %s", result.Text)
	}
	if result.Verification != nil && result.Verifies {
		t.Fatal("a missing selector was credited as motion verification")
	}
}
