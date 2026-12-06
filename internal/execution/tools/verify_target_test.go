package tools

import "testing"

// A baseline and a post-change motion check on the same selector/viewport are
// the same subject even when the second samples more phases or adjusts a
// threshold. A different selector, viewport, or modality is a different one.
func TestVerifyBrowserTargetIdentityNormalizesThresholds(t *testing.T) {
	base := verifyCheckPlan{
		Motion: &verifyMotionSpec{
			Selector: ".hero__title-accent", Property: "transform",
			Samples: 5, Tolerance: 0.1, MaxGap: 0,
		},
		Viewports: []verifyViewport{{Width: 1280, Height: 800}},
	}
	first := verifyBrowserTarget(base)
	adjusted := base
	motion := *base.Motion
	motion.Samples = 24
	motion.Tolerance = 0.9
	motion.MaxGap = 12
	motion.Repeat = ".hero__title-accent"
	adjusted.Motion = &motion
	if second := verifyBrowserTarget(adjusted); first.Key() != second.Key() {
		t.Fatalf("threshold tuning split the target:\n%s\n%s", first.Key(), second.Key())
	}
	if first.Modality != "motion" || first.Viewport != "1280x800" {
		t.Fatalf("identity = %+v, want motion at 1280x800", first)
	}

	otherSelector := base
	otherMotion := *base.Motion
	otherMotion.Selector = ".signal-card"
	otherSelector.Motion = &otherMotion
	otherViewport := base
	otherViewport.Viewports = []verifyViewport{{Width: 390, Height: 844}}
	geometry := verifyCheckPlan{
		Measure:   []string{".hero__title-accent"},
		Viewports: []verifyViewport{{Width: 1280, Height: 800}},
	}
	for name, check := range map[string]verifyCheckPlan{
		"selector": otherSelector,
		"viewport": otherViewport,
		"modality": geometry,
	} {
		if got := verifyBrowserTarget(check); got.Key() == first.Key() {
			t.Fatalf("%s change collided with the base identity: %+v", name, got)
		}
	}
}

// An omitted viewport uses the runner's default, so an explicit default and a
// plan that relied on the default describe the same observation.
func TestVerifyViewportKeyUsesTheDefault(t *testing.T) {
	if got, want := verifyViewportKey(nil), "1280x800"; got != want {
		t.Fatalf("default viewport = %q, want %q", got, want)
	}
	if got := verifyViewportKey([]verifyViewport{{Width: 800, Height: 1280}, {Width: 1280, Height: 800}, {Width: 800, Height: 1280}}); got != "1280x800,800x1280" {
		t.Fatalf("viewport set = %q, want sorted and deduplicated", got)
	}
}

// A command check is an arbitrary process. The journal must cover it even when
// the classifier cannot name a write, or an inline script's diff is invisible
// to completion. A browser/http plan is observation-only and keeps the journal
// at the baseline.
func TestVerifyCommandChecksRequireTheJournal(t *testing.T) {
	tool := &VerifyTool{}
	command := map[string]any{"checks": []any{map[string]any{"command": "python3 rewrite.py"}}}
	if tool.ReadOnlyExecution(command) {
		t.Fatal("a command check was treated as read-only")
	}
	browser := map[string]any{"checks": []any{map[string]any{"kind": "browser", "url": "http://127.0.0.1/index.html"}}}
	if !tool.ReadOnlyExecution(browser) {
		t.Fatal("a browser-only plan should not open the journal")
	}
	service := map[string]any{"service": map[string]any{"command": "python3 -m http.server 8000"}}
	if !tool.ReadOnlyExecution(service) {
		t.Fatal("a service-only plan should not open the journal")
	}
}
