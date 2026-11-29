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
	Repeat    string
	Property  string
	Samples   int
	Tolerance float64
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

// verifyMotionObservation is what the page reported for one viewport.
type verifyMotionObservation struct {
	Found    bool                 `json:"found"`
	Infinite bool                 `json:"infinite"`
	Duration float64              `json:"duration"`
	Samples  []verifyMotionSample `json:"samples"`
}

// verifyMotionSchema is the model-facing animation sampling schema.
func verifyMotionSchema() map[string]any {
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"selector"},
		"description": "Sample one element's animation across its own timeline after load. " +
			"A moving element needs this: a static snapshot cannot establish that anything moves. " +
			"Set repeat to the selector of the repeated unit when the animation is a strip or carousel; " +
			"the cycle advance must then equal that element's size, which is what makes the loop seamless.",
		"properties": map[string]any{
			"selector": map[string]any{
				"type":        "string",
				"minLength":   1,
				"description": "CSS selector for the animated element.",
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
		Property:  "transform",
		Samples:   DefaultVerifyMotionSamples,
		Tolerance: DefaultVerifyMotionToler,
	}
	selector, _ := entry["selector"].(string)
	spec.Selector = strings.TrimSpace(selector)
	if spec.Selector == "" {
		return nil, fmt.Errorf("motion selector is required")
	}
	if len(spec.Selector) > MaxVerifyMotionSelector {
		return nil, fmt.Errorf("motion selector exceeds %d characters", MaxVerifyMotionSelector)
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
	if spec.Repeat == "" && !observed.Infinite {
		// A finite, non-repeating animation has no seam to measure. The
		// movement observation alone is the truthful result.
		return nil, false
	}
	if spec.Repeat != "" {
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
		return nil, true
	}
	// An infinite animation without a named repeat must return to its start:
	// that is the only seam the runtime can measure without assuming content
	// periodicity. A strip that advances needs repeat set.
	if !motionValueEqual(first, last, movementTolerance) {
		return []string{fmt.Sprintf(
			"%s animation is infinite but does not return to its start (%q → %q); set repeat to the repeated unit",
			spec.Selector, first, last)}, false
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
				parts = append(parts, fmt.Sprintf("%s returns to start over %d samples", viewport, samples))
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
			if math.Abs(av[index]-bv[index]) > tolerance {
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
