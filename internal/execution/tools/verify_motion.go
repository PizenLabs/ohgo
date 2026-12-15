package tools

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Motion verification bounds. A sample set is a handful of computed values
// across one iteration, so a small cap still describes the cycle faithfully.
const (
	DefaultVerifyMotionSamples = 5
	MinVerifyMotionSamples     = 2
	MaxVerifyMotionSamples     = 12
	DefaultVerifyMotionToler   = 2.0
	MaxVerifyMotionSelector    = 512
	// MotionExpectPresent samples an animation and requires movement. It is the
	// default because a check that names an animation usually asks whether it
	// runs.
	MotionExpectPresent = "present"
	// MotionExpectAbsent asserts the selector exists and has no active
	// animation. A removed animation is a valid outcome, not a failed sample.
	MotionExpectAbsent = "absent"
	// DefaultVerifyGapTolerance is the widest blank span a covered row may
	// show, in CSS pixels. It is larger than a normal flex gap so subpixel
	// rounding does not fail a correct page, and far smaller than the empty
	// region a broken carousel leaves behind.
	DefaultVerifyGapTolerance = 32.0
	// MaxVerifyGapTolerance caps a caller's tolerance so a check cannot be
	// widened until any visible hole passes.
	MaxVerifyGapTolerance = 64.0
)

// verifyMotionSpec asks a browser check to sample one element's animation
// across its own timeline.
//
// Repeat is what turns "it moves" into "it loops": it names the repeated unit,
// and the translation observed over exactly one iteration must equal that
// unit's size along the moving axis. That is the measurable definition of a
// seamless loop, independent of keyframe syntax or the number of copies in the
// markup.
type verifyMotionSpec struct {
	Selector  string
	Expect    string
	Repeat    string
	Property  string
	Samples   int
	Tolerance float64
	// Cover names the viewport the moving items must fill. Items names the
	// repeated children; both are set together. When set, every sampled phase
	// must cover Cover with no gap wider than MaxGap.
	Cover  string
	Items  string
	MaxGap float64
}

// verifyMotionSample is one phase of the animation timeline.
type verifyMotionSample struct {
	Progress float64 `json:"progress"`
	Value    string  `json:"value"`
}

// verifyMotionMeasurement pairs one viewport's timeline with its viewport so
// the evidence names where it was observed.
type verifyMotionMeasurement struct {
	Viewport    verifyViewport
	Observation verifyMotionObservation
}

// verifyCoverageSample is the spatial state at one phase of the timeline.
type verifyCoverageSample struct {
	Progress float64 `json:"progress"`
	Covered  bool    `json:"covered"`
	Gap      float64 `json:"gap"`
	// MaskGap is the widest fully transparent edge or hole in the cover's
	// mask. It is a blank region the gap tolerance must not absorb: a mask
	// fade hides content even when the same distance between cards is normal.
	MaskGap float64 `json:"maskGap,omitempty"`
}

// verifyMotionObservation is what the page reported for one viewport.
type verifyMotionObservation struct {
	// Exists reports whether the selector resolved. Found reports whether an
	// animation with a positive duration was found on it; the two are separate
	// so an absence check can fail a typo instead of passing a missing selector.
	Exists   bool                   `json:"exists"`
	Found    bool                   `json:"found"`
	Infinite bool                   `json:"infinite"`
	Duration float64                `json:"duration"`
	Samples  []verifyMotionSample   `json:"samples"`
	Coverage []verifyCoverageSample `json:"coverage,omitempty"`
}

// verifyMotionSchema is the model-facing animation sampling schema.
func verifyMotionSchema() map[string]any {
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"selector"},
		"description": "Sample one element's animation across its own timeline after load, or assert that an element is static. " +
			"A moving element needs expect present (the default): a static snapshot cannot establish that anything moves. " +
			"Without repeat, the check observes movement only and does not assert a loop seam. " +
			"Set repeat to the selector of the repeated unit when the animation is a strip or carousel; " +
			"the cycle advance must then equal that element's size, which is what makes the loop seamless. " +
			"For a gap or empty-space outcome, also set cover and items: every sampled phase must fill the " +
			"viewport, so a closed cycle with a visible hole fails. " +
			"To verify a removed or disabled animation, set expect to absent: the check requires the selector to exist and " +
			"have no active animation, so static is the passing outcome rather than \"has no animation to sample\".",
		"properties": map[string]any{
			"selector": map[string]any{
				"type":        "string",
				"minLength":   1,
				"description": "CSS selector for the observed element.",
			},
			"expect": map[string]any{
				"type":        "string",
				"enum":        []any{MotionExpectPresent, MotionExpectAbsent},
				"description": "present (default) requires a moving animation timeline; absent requires the selector to exist with no active animation. Absence does not use repeat, cover, items, samples, tolerance, maxGap, or property.",
			},
			"repeat": map[string]any{
				"type": "string",
				"description": "Selector of one repeated unit. When set, the translation over one iteration " +
					"must equal this element's width (or height for vertical motion) within tolerance.",
			},
			"property": map[string]any{
				"type":        "string",
				"description": "Computed CSS property to sample. Defaults to transform.",
			},
			"samples": map[string]any{
				"type":        "integer",
				"minimum":     float64(MinVerifyMotionSamples),
				"maximum":     float64(MaxVerifyMotionSamples),
				"description": "Timeline phases to sample, including both endpoints. Defaults to 5.",
			},
			"tolerance": map[string]any{
				"type":        "number",
				"minimum":     0.0,
				"maximum":     MaxVerifyTolerance,
				"description": "Allowed difference in CSS pixels for the cycle advance. Defaults to 2.",
			},
			"cover": map[string]any{
				"type":        "string",
				"description": "Selector of the viewport the moving items must fill. Set with items.",
			},
			"items": map[string]any{
				"type":        "string",
				"description": "Selector of the repeated children that fill cover (for example, .project-card).",
			},
			"maxGap": map[string]any{
				"type":        "number",
				"minimum":     0.0,
				"maximum":     MaxVerifyGapTolerance,
				"description": "Widest allowed blank span between painted items or at a painted viewport edge, in CSS pixels. A CSS mask's faded edge or transparent hole counts as a blank span. Defaults to 32.",
			},
		},
	}
}

// parseMotion accepts the optional animation sampling block.
func parseMotion(raw any) (*verifyMotionSpec, error) {
	if raw == nil {
		return nil, nil
	}
	entry, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("motion must be an object")
	}
	spec := &verifyMotionSpec{
		Expect:    MotionExpectPresent,
		Property:  "transform",
		Samples:   DefaultVerifyMotionSamples,
		Tolerance: DefaultVerifyMotionToler,
		MaxGap:    DefaultVerifyGapTolerance,
	}
	selector, _ := entry["selector"].(string)
	spec.Selector = strings.TrimSpace(selector)
	if spec.Selector == "" {
		return nil, fmt.Errorf("motion selector is required")
	}
	if len(spec.Selector) > MaxVerifyMotionSelector {
		return nil, fmt.Errorf("motion selector exceeds %d characters", MaxVerifyMotionSelector)
	}
	if rawExpect, ok := entry["expect"]; ok {
		expect, isString := rawExpect.(string)
		if !isString {
			return nil, fmt.Errorf("motion expect must be %q or %q", MotionExpectPresent, MotionExpectAbsent)
		}
		expect = strings.ToLower(strings.TrimSpace(expect))
		switch expect {
		case MotionExpectPresent, MotionExpectAbsent:
			spec.Expect = expect
		case "":
			return nil, fmt.Errorf("motion expect must be %q or %q", MotionExpectPresent, MotionExpectAbsent)
		default:
			return nil, fmt.Errorf("motion expect must be %q or %q", MotionExpectPresent, MotionExpectAbsent)
		}
	}
	if spec.Expect == MotionExpectAbsent {
		for _, key := range []string{"repeat", "property", "samples", "tolerance", "cover", "items", "maxGap"} {
			if _, ok := entry[key]; ok {
				return nil, fmt.Errorf("motion expect %q does not use %s; name only selector", MotionExpectAbsent, key)
			}
		}
		return spec, nil
	}
	if repeat, ok := entry["repeat"].(string); ok {
		spec.Repeat = strings.TrimSpace(repeat)
		if len(spec.Repeat) > MaxVerifyMotionSelector {
			return nil, fmt.Errorf("motion repeat exceeds %d characters", MaxVerifyMotionSelector)
		}
	}
	if property, ok := entry["property"].(string); ok && strings.TrimSpace(property) != "" {
		spec.Property = strings.TrimSpace(property)
	}
	if samples, ok := entry["samples"]; ok {
		value, err := integer(samples)
		if err != nil {
			return nil, fmt.Errorf("motion samples: %w", err)
		}
		if value < MinVerifyMotionSamples || value > MaxVerifyMotionSamples {
			return nil, fmt.Errorf("motion samples must be between %d and %d", MinVerifyMotionSamples, MaxVerifyMotionSamples)
		}
		spec.Samples = value
	}
	if cover, ok := entry["cover"].(string); ok {
		spec.Cover = strings.TrimSpace(cover)
	}
	if items, ok := entry["items"].(string); ok {
		spec.Items = strings.TrimSpace(items)
	}
	if (spec.Cover == "") != (spec.Items == "") {
		return nil, fmt.Errorf("motion cover and items must be set together")
	}
	if len(spec.Cover) > MaxVerifyMotionSelector || len(spec.Items) > MaxVerifyMotionSelector {
		return nil, fmt.Errorf("motion cover/items exceed %d characters", MaxVerifyMotionSelector)
	}
	if maxGap, ok := entry["maxGap"]; ok {
		if spec.Cover == "" {
			return nil, fmt.Errorf("motion maxGap requires cover and items")
		}
		value, err := number(maxGap)
		if err != nil {
			return nil, fmt.Errorf("motion maxGap: %w", err)
		}
		if value < 0 || value > MaxVerifyGapTolerance {
			return nil, fmt.Errorf("motion maxGap must be between 0 and %g", MaxVerifyGapTolerance)
		}
		spec.MaxGap = value
	}
	if tolerance, ok := entry["tolerance"]; ok {
		value, err := number(tolerance)
		if err != nil {
			return nil, fmt.Errorf("motion tolerance: %w", err)
		}
		if value < 0 || value > MaxVerifyTolerance {
			return nil, fmt.Errorf("motion tolerance must be between 0 and %g", MaxVerifyTolerance)
		}
		spec.Tolerance = value
	}
	return spec, nil
}

// motionSelectors returns every selector the motion block needs measured.
func motionSelectors(spec *verifyMotionSpec) []string {
	if spec == nil {
		return nil
	}
	out := []string{spec.Selector}
	if spec.Repeat != "" && spec.Repeat != spec.Selector {
		out = append(out, spec.Repeat)
	}
	return out
}

// evaluateMotion checks one viewport's observation. It returns the failures
// and whether the cycle boundary was actually measured (the loop class).
func evaluateMotion(spec *verifyMotionSpec, observed *verifyMotionObservation, rects map[string]*verifyRect) ([]string, bool) {
	if spec == nil {
		return nil, false
	}
	if spec.Expect == MotionExpectAbsent {
		if observed == nil || !observed.Exists {
			return []string{fmt.Sprintf("%s was not found; motion absence requires the selector to exist (use browser_live assert absent when the element itself was removed)", spec.Selector)}, false
		}
		if observed.Found {
			duration := ""
			if observed.Duration > 0 {
				duration = fmt.Sprintf(" (duration %gms)", observed.Duration)
			}
			return []string{fmt.Sprintf("%s still has an active animation%s; expected no animation", spec.Selector, duration)}, false
		}
		return nil, false
	}
	if observed == nil || !observed.Found {
		return []string{fmt.Sprintf("%s has no animation to sample", spec.Selector)}, false
	}
	if observed.Duration <= 0 {
		return []string{fmt.Sprintf("%s animation has no duration", spec.Selector)}, false
	}
	if len(observed.Samples) < 2 {
		return []string{fmt.Sprintf("%s animation produced %d sample(s), want at least 2", spec.Selector, len(observed.Samples))}, false
	}
	movementTolerance := math.Max(spec.Tolerance/10, 0.01)
	first := observed.Samples[0].Value
	last := observed.Samples[len(observed.Samples)-1].Value
	moves := false
	for _, sample := range observed.Samples[1:] {
		if !motionValueEqual(first, sample.Value, movementTolerance) {
			moves = true
			break
		}
	}
	if !moves {
		return []string{fmt.Sprintf("%s does not move across its timeline (every sample is %q)", spec.Selector, first)}, false
	}
	if spec.Repeat == "" {
		// Without a declared repeated unit there is no seam to measure. The
		// movement observation is the truthful result; asserting closure here
		// falsely failed alternate and stepped animations whose one-iteration
		// endpoints differ by design. A caller that needs a loop names the
		// repeated unit, and the branch below measures the seam.
		failures, _ := evaluateCoverage(spec, observed)
		return failures, false
	}
	unit, ok := rects[spec.Repeat]
	if !ok || unit == nil {
		return []string{fmt.Sprintf("%s repeated unit was not found", spec.Repeat)}, false
	}
	dx, dy, ok := motionDelta(first, last)
	if !ok {
		return []string{fmt.Sprintf("%s samples %q and %q are not a measurable transform", spec.Selector, first, last)}, false
	}
	size := unit.Width
	axis := "width"
	if math.Abs(dy) > math.Abs(dx) {
		size = unit.Height
		axis = "height"
	}
	advance := math.Hypot(dx, dy)
	if advance == 0 {
		return []string{fmt.Sprintf("%s does not advance over one cycle", spec.Selector)}, false
	}
	if math.Abs(advance-size) > spec.Tolerance {
		return []string{fmt.Sprintf(
			"%s advances %gpx over one cycle but %s %s is %gpx (tolerance %g)",
			spec.Selector, advance, spec.Repeat, axis, size, spec.Tolerance)}, false
	}
	return evaluateCoverage(spec, observed)
}

// evaluateCoverage applies the spatial half of a covered-cycle check. A cycle
// that advances by exactly one unit can still leave a hole at some phase; the
// requested "no gap" outcome is only established when every sampled phase
// covers the viewport within the declared tolerance.
func evaluateCoverage(spec *verifyMotionSpec, observed *verifyMotionObservation) ([]string, bool) {
	if spec.Cover == "" && spec.Items == "" {
		return nil, true
	}
	if len(observed.Coverage) == 0 {
		return []string{fmt.Sprintf("%s coverage was not sampled", spec.Cover)}, false
	}
	for _, sample := range observed.Coverage {
		if sample.Covered {
			continue
		}
		if sample.MaskGap > 0.5 {
			return []string{fmt.Sprintf(
				"%s leaves a %.1fpx transparent mask gap at %.0f%% of the cycle; a mask fade or hole is not coverage",
				spec.Cover, sample.Gap, sample.Progress*100)}, false
		}
		return []string{fmt.Sprintf(
			"%s leaves a %.1fpx gap at %.0f%% of the cycle (max %.1fpx)",
			spec.Cover, sample.Gap, sample.Progress*100, spec.MaxGap)}, false
	}
	return nil, true
}

// motionText reports the measured cycle so the answer can cite pixels rather
// than a bare verdict. A user-visible loop claim depends on the advance and the
// repeated unit, and those are exactly the numbers this check measured.
func motionText(spec *verifyMotionSpec, motion []verifyMotionMeasurement, boxes []verifyGeometryMeasurement) string {
	if spec == nil || len(motion) == 0 {
		return ""
	}
	if spec.Expect == MotionExpectAbsent {
		viewports := make([]string, 0, len(motion))
		for _, measurement := range motion {
			viewports = append(viewports, measurement.Viewport.String())
		}
		return fmt.Sprintf("motion absent: %s has no active animation at %s", spec.Selector, strings.Join(viewports, ", "))
	}
	rects := map[string]map[string]verifyRect{}
	for _, box := range boxes {
		viewport := box.Viewport.String()
		if rects[viewport] == nil {
			rects[viewport] = map[string]verifyRect{}
		}
		rects[viewport][box.Selector] = box.Rect
	}
	var parts []string
	for _, measurement := range motion {
		if len(measurement.Observation.Coverage) > 0 {
			maxGap := 0.0
			for _, sample := range measurement.Observation.Coverage {
				if sample.Gap > maxGap {
					maxGap = sample.Gap
				}
			}
			parts = append(parts, fmt.Sprintf("%s coverage %d phases, max gap %.1fpx",
				measurement.Viewport, len(measurement.Observation.Coverage), maxGap))
		}
		observed := measurement.Observation
		viewport := measurement.Viewport.String()
		samples := len(observed.Samples)
		if observed.Found && samples >= 2 {
			first := observed.Samples[0].Value
			last := observed.Samples[samples-1].Value
			if spec.Repeat != "" {
				if rect, ok := rects[viewport][spec.Repeat]; ok {
					if dx, dy, deltaOK := motionDelta(first, last); deltaOK {
						size := rect.Width
						axis := "width"
						if math.Abs(dy) > math.Abs(dx) {
							size = rect.Height
							axis = "height"
						}
						parts = append(parts, fmt.Sprintf("%s cycle %.1fpx = %s %s %.1fpx (%d samples%s)",
							viewport, math.Hypot(dx, dy), spec.Repeat, axis, size, samples, infiniteSuffix(observed.Infinite)))
						continue
					}
				}
				parts = append(parts, fmt.Sprintf("%s %d samples", viewport, samples))
				continue
			}
			if observed.Infinite {
				parts = append(parts, fmt.Sprintf("%s moved over %d samples; no repeated unit declared", viewport, samples))
				continue
			}
		}
		parts = append(parts, fmt.Sprintf("%s %d samples", viewport, samples))
	}
	return "motion " + strings.Join(parts, "; ")
}

func infiniteSuffix(infinite bool) string {
	if infinite {
		return ", infinite"
	}
	return ""
}

// motionDelta reads the translation between two computed transform values.
func motionDelta(from, to string) (dx, dy float64, ok bool) {
	fromX, fromY, fromOK := matrixTranslation(from)
	toX, toY, toOK := matrixTranslation(to)
	if !fromOK || !toOK {
		return 0, 0, false
	}
	return toX - fromX, toY - fromY, true
}

// motionValueEqual compares two computed values. Transform matrices compare
// component-wise, including rotation and scale: a spinner changes while its
// translation stays zero. Other properties compare as numbers when both parse,
// and as strings otherwise.
func motionValueEqual(a, b string, tolerance float64) bool {
	if av, aok := matrixValues(a); aok {
		bv, bok := matrixValues(b)
		if !bok || len(av) != len(bv) {
			return false
		}
		for index := range av {
			// A transform matrix mixes pixels and unitless factors. The
			// translation components are CSS pixels and use the pixel
			// tolerance; scale, rotation, and skew are unitless. Comparing a
			// 3.5% scale pulse against a 0.2px tolerance made a valid animation
			// look stationary.
			limit := transformUnitTolerance
			if isTranslationComponent(len(av), index) {
				limit = tolerance
			}
			if math.Abs(av[index]-bv[index]) > limit {
				return false
			}
		}
		return true
	}
	if av, aok := motionScalar(a); aok {
		if bv, bok := motionScalar(b); bok {
			return math.Abs(av-bv) <= tolerance
		}
	}
	return strings.TrimSpace(a) == strings.TrimSpace(b)
}

// transformUnitTolerance is the smallest unitless matrix change that counts as
// motion. A 0.1 degree rotation changes a sine by about 0.0017, so this catches
// subtle rotation and scale while ignoring floating-point noise.
const transformUnitTolerance = 1e-3

// isTranslationComponent reports whether a matrix component is a CSS pixel
// translation rather than a unitless scale, rotation, or skew factor.
func isTranslationComponent(count, index int) bool {
	if count == 16 {
		return index >= 12 && index < 15
	}
	return index >= 4
}

// matrixValues returns every component of a computed transform, normalizing
// "none" to the 2D identity. It is the movement/return comparison; translation
// alone cannot see a rotation.
func matrixValues(value string) ([]float64, bool) {
	value = strings.TrimSpace(value)
	switch {
	case value == "", value == "none":
		return []float64{1, 0, 0, 1, 0, 0}, true
	case strings.HasPrefix(value, "matrix3d("):
		return matrixComponents(value, "matrix3d(", 16)
	case strings.HasPrefix(value, "matrix("):
		return matrixComponents(value, "matrix(", 6)
	default:
		return nil, false
	}
}

// matrixTranslation extracts the translation components of a computed
// transform. "none" is the identity; a matrix whose translation is not the
// sampled motion (for example a rotation) reports zero translation.
func matrixTranslation(value string) (x, y float64, ok bool) {
	value = strings.TrimSpace(value)
	switch {
	case value == "", value == "none":
		return 0, 0, true
	case strings.HasPrefix(value, "matrix3d("):
		parts, ok := matrixComponents(value, "matrix3d(", 16)
		if !ok {
			return 0, 0, false
		}
		return parts[12], parts[13], true
	case strings.HasPrefix(value, "matrix("):
		parts, ok := matrixComponents(value, "matrix(", 6)
		if !ok {
			return 0, 0, false
		}
		return parts[4], parts[5], true
	default:
		return 0, 0, false
	}
}

func matrixComponents(value, prefix string, want int) ([]float64, bool) {
	body := strings.TrimSuffix(strings.TrimPrefix(value, prefix), ")")
	fields := strings.Split(body, ",")
	if len(fields) != want {
		return nil, false
	}
	out := make([]float64, want)
	for index, field := range fields {
		parsed, err := strconv.ParseFloat(strings.TrimSpace(field), 64)
		if err != nil {
			return nil, false
		}
		out[index] = parsed
	}
	return out, true
}

func motionScalar(value string) (float64, bool) {
	trimmed := strings.TrimSpace(value)
	trimmed = strings.TrimSuffix(trimmed, "px")
	trimmed = strings.TrimSpace(trimmed)
	parsed, err := strconv.ParseFloat(trimmed, 64)
	if err != nil {
		return 0, false
	}
	return parsed, true
}
