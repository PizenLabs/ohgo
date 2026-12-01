package contract

import "testing"

// Appearance is an independent property, not a rung on the motion ladder. A
// motion sample and a visual observation each prove something the other cannot.
func TestObservationVisualIsIndependentOfMotion(t *testing.T) {
	covers := []struct{ observed, required Observation }{
		{ObserveVisual, ObserveVisual},
		{ObserveVisual, ObserveBehavioral},
		{ObserveVisual, ObserveTest},
	}
	for _, tc := range covers {
		if !tc.observed.Covers(tc.required) {
			t.Errorf("%s should cover %s", tc.observed, tc.required)
		}
	}
	denied := []struct{ observed, required Observation }{
		{ObserveMotion, ObserveVisual},
		{ObserveLoop, ObserveVisual},
		{ObserveCoverage, ObserveVisual},
		{ObserveBehavioral, ObserveVisual},
		{ObserveVisual, ObserveMotion},
		{ObserveVisual, ObserveLoop},
		{ObserveVisual, ObserveCoverage},
		{ObserveVisual, ObservePerformance},
	}
	for _, tc := range denied {
		if tc.observed.Covers(tc.required) {
			t.Errorf("%s must not cover %s", tc.observed, tc.required)
		}
	}
}

// Ordinary appearance wording asks for a result, not a screenshot. The
// explicit verification phrase is the narrow case that makes it mandatory.
func TestVisualVerificationIsNarrowerThanVisualAppearance(t *testing.T) {
	appearance := []string{
		"Make the project cards have a subtle, soft-edged appearance near the borders.",
		"Add a soft edge fade to the carousel viewport.",
		"Soften the border and lower the contrast.",
		"Make it look subtle.",
		"Make the button corners slightly softer.",
		"Make the edges softer.",
		"The edges fade out at the borders.",
		"Lower the contrast on the panel.",
	}
	for _, text := range appearance {
		if !VisualAppearanceObjective(text) {
			t.Errorf("VisualAppearanceObjective(%q) = false, want true", text)
		}
		if VisualVerificationRequested(text) {
			t.Errorf("VisualVerificationRequested(%q) = true, want advisory only", text)
		}
	}
	verify := []string{
		"Make the edge soft, then verify the appearance visually.",
		"Check the rendered result by eye.",
		"Visually inspect the page after the change.",
	}
	for _, text := range verify {
		if !VisualVerificationRequested(text) {
			t.Errorf("VisualVerificationRequested(%q) = false, want true", text)
		}
	}
	nonVisual := []string{
		"Fix the subtle bug in the parser.",
		"Fix the edge case in the parser.",
		"Fix the parser; in contrast, the lexer is fine.",
		"Fix the carousel so it loops continuously.",
		"Make the failing tests pass.",
	}
	for _, text := range nonVisual {
		if VisualAppearanceObjective(text) {
			t.Errorf("VisualAppearanceObjective(%q) = true, want false", text)
		}
	}
}
