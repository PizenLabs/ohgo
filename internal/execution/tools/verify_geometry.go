package tools

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// Browser geometry bounds.
const (
	DefaultVerifyViewportWidth  = 1280
	DefaultVerifyViewportHeight = 800
	MinVerifyViewportWidth      = 200
	MaxVerifyViewportWidth      = 3840
	MinVerifyViewportHeight     = 200
	MaxVerifyViewportHeight     = 2160
	MaxVerifyViewports          = 6
	MaxVerifyGeometryAssertions = 16
	DefaultVerifyTolerance      = 1.0
	MaxVerifyTolerance          = 1000.0
)

// errGeometryUnsupported marks a browser capability failure, not a failed
// assertion. The optional headless browser stays optional: a missing or
// incompatible binary reports UNSUPPORTED rather than failing the change.
var errGeometryUnsupported = errors.New("headless browser geometry is unavailable")

// verifyViewport is one layout viewport a geometry assertion runs at.
type verifyViewport struct {
	Width  int
	Height int
}

func (v verifyViewport) String() string { return fmt.Sprintf("%dx%d", v.Width, v.Height) }

// verifyRect is a DOM element's bounding client rect in CSS pixels.
type verifyRect struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Left   float64 `json:"left"`
	Top    float64 `json:"top"`
	Right  float64 `json:"right"`
	Bottom float64 `json:"bottom"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

// verifyGeometryAssertion is one measurable layout contract. At least one
// predicate must be set; all set predicates must hold at every viewport.
type verifyGeometryAssertion struct {
	Selector     string
	Edge         string
	RelativeTo   string
	RelativeEdge string
	Tolerance    float64
	Min          *float64
	Max          *float64
	Within       string
}

// verifyGeometryMeasurement is the raw observation a passing or failing
// assertion was evaluated against. It is carried as evidence so a reader can
// see the measured pixels, not only the verdict.
type verifyGeometryMeasurement struct {
	Viewport verifyViewport
	Selector string
	Rect     verifyRect
}

// verifyGeometryProbeResult is one viewport's observable layout and, when
// requested, one animation's sampled timeline.
type verifyFontObservation struct {
	Family string   `json:"family"`
	Loaded bool     `json:"loaded"`
	Status string   `json:"status"`
	Faces  []string `json:"faces"`
}

type verifyGeometryProbeResult struct {
	Rects  map[string]*verifyRect   `json:"rects"`
	Text   string                   `json:"text"`
	Motion *verifyMotionObservation `json:"motion"`
	Fonts  verifyFontObservation    `json:"fonts"`
	// Styles is the browser's resolved compositing style for the measured
	// selectors. It is the live cascade, not a source declaration, so it can
	// prove the appearance a visitor actually receives.
	Styles map[string]verifyStyleObservation `json:"styles"`
}

// verifyViewportsSchema is the model-facing viewport list schema.
func verifyViewportsSchema() map[string]any {
	return map[string]any{
		"type":     "array",
		"maxItems": float64(MaxVerifyViewports),
		"description": "Layout viewports to measure geometry at, as CSS pixel sizes. " +
			"Every geometry assertion runs at every viewport. Defaults to one 1280x800 viewport. " +
			"Viewports only choose sizes: pair them with geometry, motion, measure, or appearance " +
			"on the same browser check. Without a paired assertion they are ignored and the " +
			"check runs at the default viewport.",
		"items": map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"required":             []string{"width"},
			"properties": map[string]any{
				"width": map[string]any{
					"type":    "integer",
					"minimum": float64(MinVerifyViewportWidth),
					"maximum": float64(MaxVerifyViewportWidth),
				},
				"height": map[string]any{
					"type":        "integer",
					"minimum":     float64(MinVerifyViewportHeight),
					"maximum":     float64(MaxVerifyViewportHeight),
					"description": "Defaults to 800.",
				},
			},
		},
	}
}

// verifyGeometrySchema is the model-facing bounding-box assertion schema.
func verifyGeometrySchema() map[string]any {
	return map[string]any{
		"type":     "array",
		"maxItems": float64(MaxVerifyGeometryAssertions),
		"description": "DOM bounding-box assertions measured after load in CSS pixels. " +
			"Use relativeTo to compare one element edge with the same edge of another element " +
			"(layout alignment), within to require one element's whole rect to stay inside another, " +
			"and min/max for numeric bounds. Containment alone does not establish symmetry, " +
			"equal sizing, or centering; compare the relevant width, edge, or center-x with " +
			"relativeTo when the request names those properties. Each assertion runs at every viewport.",
		"items": map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"required":             []string{"selector"},
			"properties": map[string]any{
				"selector": map[string]any{
					"type":        "string",
					"minLength":   1,
					"description": "CSS selector for the element to measure.",
				},
				"edge": map[string]any{
					"type":        "string",
					"enum":        []any{"left", "right", "top", "bottom", "width", "height", "x", "y", "center-x", "center-y"},
					"description": "Edge or dimension asserted. Required when relativeTo, min, or max is set.",
				},
				"relativeTo": map[string]any{
					"type":        "string",
					"description": "Selector of the reference element for a same-edge comparison.",
				},
				"relativeEdge": map[string]any{
					"type":        "string",
					"enum":        []any{"left", "right", "top", "bottom", "width", "height", "x", "y", "center-x", "center-y"},
					"description": "Edge of relativeTo. Defaults to edge.",
				},
				"tolerance": map[string]any{
					"type":        "number",
					"minimum":     0.0,
					"maximum":     MaxVerifyTolerance,
					"description": "Allowed difference in CSS pixels for relativeTo and within. Defaults to 1.",
				},
				"min": map[string]any{
					"type":        "number",
					"description": "Minimum value for edge, inclusive.",
				},
				"max": map[string]any{
					"type":        "number",
					"description": "Maximum value for edge, inclusive.",
				},
				"within": map[string]any{
					"type":        "string",
					"description": "Selector the measured element must stay inside, with tolerance.",
				},
			},
		},
	}
}

// parseViewports accepts the optional viewport list. An empty list means the
// default layout viewport, so a geometry assertion is still measurable when the
// model does not name widths explicitly.
func parseViewports(raw any) ([]verifyViewport, error) {
	if raw == nil {
		return nil, nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("viewports must be an array")
	}
	if len(list) > MaxVerifyViewports {
		return nil, fmt.Errorf("at most %d viewports are allowed", MaxVerifyViewports)
	}
	out := make([]verifyViewport, 0, len(list))
	for index, item := range list {
		entry, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("viewport %d must be an object", index+1)
		}
		width, err := integer(entry["width"])
		if err != nil {
			return nil, fmt.Errorf("viewport %d width: %w", index+1, err)
		}
		if width < MinVerifyViewportWidth || width > MaxVerifyViewportWidth {
			return nil, fmt.Errorf("viewport %d width must be between %d and %d", index+1, MinVerifyViewportWidth, MaxVerifyViewportWidth)
		}
		height := DefaultVerifyViewportHeight
		if rawHeight, ok := entry["height"]; ok {
			height, err = integer(rawHeight)
			if err != nil {
				return nil, fmt.Errorf("viewport %d height: %w", index+1, err)
			}
			if height < MinVerifyViewportHeight || height > MaxVerifyViewportHeight {
				return nil, fmt.Errorf("viewport %d height must be between %d and %d", index+1, MinVerifyViewportHeight, MaxVerifyViewportHeight)
			}
		}
		out = append(out, verifyViewport{Width: width, Height: height})
	}
	return out, nil
}

// parseGeometry accepts the optional bounding-box assertion list.
func parseGeometry(raw any) ([]verifyGeometryAssertion, error) {
	if raw == nil {
		return nil, nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("geometry must be an array")
	}
	if len(list) > MaxVerifyGeometryAssertions {
		return nil, fmt.Errorf("at most %d geometry assertions are allowed", MaxVerifyGeometryAssertions)
	}
	out := make([]verifyGeometryAssertion, 0, len(list))
	for index, item := range list {
		entry, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("geometry assertion %d must be an object", index+1)
		}
		parsed, err := parseGeometryAssertion(entry)
		if err != nil {
			return nil, fmt.Errorf("geometry assertion %d: %w", index+1, err)
		}
		out = append(out, parsed)
	}
	return out, nil
}

func parseGeometryAssertion(raw map[string]any) (verifyGeometryAssertion, error) {
	var assertion verifyGeometryAssertion
	selector, _ := raw["selector"].(string)
	selector = strings.TrimSpace(selector)
	if selector == "" {
		return assertion, fmt.Errorf("selector is required")
	}
	if len(selector) > 512 {
		return assertion, fmt.Errorf("selector exceeds 512 characters")
	}
	assertion.Selector = selector

	if edge, ok := raw["edge"].(string); ok {
		normalized, err := geometryEdge(edge)
		if err != nil {
			return assertion, err
		}
		assertion.Edge = normalized
	}
	if relative, ok := raw["relativeTo"].(string); ok {
		assertion.RelativeTo = strings.TrimSpace(relative)
	}
	if relativeEdge, ok := raw["relativeEdge"].(string); ok {
		normalized, err := geometryEdge(relativeEdge)
		if err != nil {
			return assertion, err
		}
		assertion.RelativeEdge = normalized
	}
	if tolerance, ok := raw["tolerance"]; ok {
		value, err := number(tolerance)
		if err != nil {
			return assertion, fmt.Errorf("tolerance: %w", err)
		}
		if value < 0 || value > MaxVerifyTolerance {
			return assertion, fmt.Errorf("tolerance must be between 0 and %g", MaxVerifyTolerance)
		}
		assertion.Tolerance = value
	} else {
		assertion.Tolerance = DefaultVerifyTolerance
	}
	for key, target := range map[string]**float64{"min": &assertion.Min, "max": &assertion.Max} {
		if value, ok := raw[key]; ok {
			parsed, err := number(value)
			if err != nil {
				return assertion, fmt.Errorf("%s: %w", key, err)
			}
			*target = &parsed
		}
	}
	if within, ok := raw["within"].(string); ok {
		assertion.Within = strings.TrimSpace(within)
	}
	if assertion.RelativeTo == "" && assertion.Within == "" && assertion.Min == nil && assertion.Max == nil {
		return assertion, fmt.Errorf("set at least one of relativeTo, within, min, or max")
	}
	if assertion.Edge == "" && (assertion.RelativeTo != "" || assertion.Min != nil || assertion.Max != nil) {
		return assertion, fmt.Errorf("edge is required for relativeTo, min, or max")
	}
	if assertion.RelativeTo != "" && assertion.RelativeEdge == "" {
		assertion.RelativeEdge = assertion.Edge
	}
	if assertion.RelativeTo == "" && assertion.RelativeEdge != "" {
		return assertion, fmt.Errorf("relativeEdge requires relativeTo")
	}
	if assertion.Min != nil && assertion.Max != nil && *assertion.Min > *assertion.Max {
		return assertion, fmt.Errorf("min must not exceed max")
	}
	return assertion, nil
}

// geometryEdge normalizes one edge name.
func geometryEdge(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "left", "right", "top", "bottom", "width", "height", "x", "y", "center-x", "center-y":
		return strings.ToLower(strings.TrimSpace(raw)), nil
	default:
		return "", fmt.Errorf("unknown edge %q", raw)
	}
}

// number accepts the numeric forms a decoded JSON object can hold.
func number(raw any) (float64, error) {
	switch value := raw.(type) {
	case float64:
		return value, nil
	case float32:
		return float64(value), nil
	case int:
		return float64(value), nil
	case int64:
		return float64(value), nil
	default:
		return 0, fmt.Errorf("must be a number")
	}
}

// rectEdge reads one named value from a bounding rect.
func rectEdge(rect verifyRect, edge string) float64 {
	switch edge {
	case "left", "x":
		return rect.Left
	case "right":
		return rect.Right
	case "top", "y":
		return rect.Top
	case "bottom":
		return rect.Bottom
	case "width":
		return rect.Width
	case "height":
		return rect.Height
	case "center-x":
		return (rect.Left + rect.Right) / 2
	case "center-y":
		return (rect.Top + rect.Bottom) / 2
	default:
		return 0
	}
}

// geometrySelectors returns every selector an assertion set must measure, in a
// deterministic order and without duplicates.
func geometrySelectors(assertions []verifyGeometryAssertion) []string {
	seen := map[string]bool{}
	var out []string
	add := func(selector string) {
		if selector == "" || seen[selector] {
			return
		}
		seen[selector] = true
		out = append(out, selector)
	}
	for _, assertion := range assertions {
		add(assertion.Selector)
		add(assertion.RelativeTo)
		add(assertion.Within)
	}
	return out
}

// evaluateGeometry evaluates every assertion against one viewport's
// measurements. Failures name the measured pixels so a layout regression is
// diagnosable from the verification evidence alone.
func evaluateGeometry(assertions []verifyGeometryAssertion, rects map[string]*verifyRect) []string {
	var failures []string
	for _, assertion := range assertions {
		rect, ok := rects[assertion.Selector]
		if !ok || rect == nil {
			failures = append(failures, fmt.Sprintf("%s was not found", assertion.Selector))
			continue
		}
		tolerance := assertion.Tolerance
		if assertion.Within != "" {
			container, found := rects[assertion.Within]
			if !found || container == nil {
				failures = append(failures, fmt.Sprintf("%s was not found for within", assertion.Within))
				continue
			}
			if rect.Left < container.Left-tolerance || rect.Right > container.Right+tolerance ||
				rect.Top < container.Top-tolerance || rect.Bottom > container.Bottom+tolerance {
				failures = append(failures, fmt.Sprintf(
					"%s rect [%g,%g,%g,%g] is not within %s rect [%g,%g,%g,%g] (tolerance %g)",
					assertion.Selector, rect.Left, rect.Top, rect.Right, rect.Bottom,
					assertion.Within, container.Left, container.Top, container.Right, container.Bottom, tolerance))
			}
		}
		if assertion.RelativeTo != "" {
			reference, found := rects[assertion.RelativeTo]
			if !found || reference == nil {
				failures = append(failures, fmt.Sprintf("%s was not found for relativeTo", assertion.RelativeTo))
				continue
			}
			got := rectEdge(*rect, assertion.Edge)
			want := rectEdge(*reference, assertion.RelativeEdge)
			if math.Abs(got-want) > tolerance {
				failures = append(failures, fmt.Sprintf(
					"%s %s %g differs from %s %s %g by %g (tolerance %g)",
					assertion.Selector, assertion.Edge, got,
					assertion.RelativeTo, assertion.RelativeEdge, want,
					math.Abs(got-want), tolerance))
			}
		}
		if assertion.Min != nil || assertion.Max != nil {
			got := rectEdge(*rect, assertion.Edge)
			if assertion.Min != nil && got < *assertion.Min {
				failures = append(failures, fmt.Sprintf("%s %s %g is below min %g", assertion.Selector, assertion.Edge, got, *assertion.Min))
			}
			if assertion.Max != nil && got > *assertion.Max {
				failures = append(failures, fmt.Sprintf("%s %s %g is above max %g", assertion.Selector, assertion.Edge, got, *assertion.Max))
			}
		}
	}
	return failures
}

// runGeometryCheck measures every assertion at every viewport. The browser is
// optional exactly as it is for a text-only browser check: a missing binary is
// UNSUPPORTED, while a page that fails to report the measured elements is a
// verification failure.
func (t *VerifyTool) runGeometryCheck(ctx agent.Context, check verifyCheckPlan, timeout time.Duration) verifyCheckResult {
	result := verifyCheckResult{
		Kind:    check.Kind,
		Name:    check.Name,
		Asserts: len(check.Geometry) > 0 || check.Motion != nil || len(check.Appearance) > 0,
		Notes:   append([]string(nil), check.Notes...),
	}
	target, err := loopbackURL(check.URL)
	if err != nil {
		result.Status = "FAIL"
		result.FailureClass = agent.ToolFailureInvalidArgument
		result.Detail = fmt.Sprintf("browser check target %q is not a loopback http(s) URL: %v; name an absolute URL or a path such as {url}/index.html with a declared service", check.URL, err)
		return result
	}
	probe := t.GeometryProbe
	if probe == nil {
		binary, err := t.browserBinary()
		if err != nil {
			result.Status = "UNSUPPORTED"
			result.FailureClass = agent.ToolFailureInsufficient
			result.Detail = err.Error()
			return result
		}
		probe = func(ctx context.Context, rawURL string, viewport verifyViewport, selectors []string, motion *verifyMotionSpec, timeout time.Duration) (verifyGeometryProbeResult, error) {
			return runHeadlessGeometry(ctx, binary, rawURL, viewport, selectors, motion, timeout)
		}
	}
	viewports := check.Viewports
	if len(viewports) == 0 {
		viewports = []verifyViewport{{Width: DefaultVerifyViewportWidth, Height: DefaultVerifyViewportHeight}}
	}
	selectors := geometrySelectors(check.Geometry)
	for _, extra := range [][]string{motionSelectors(check.Motion), check.Measure, appearanceSelectors(check.Appearance)} {
		for _, selector := range extra {
			if !containsString(selectors, selector) {
				selectors = append(selectors, selector)
			}
		}
	}
	checkCtx, cancel := context.WithTimeout(ctx.Ctx, timeout)
	defer cancel()

	var failures []string
	var measurements []verifyGeometryMeasurement
	var observedText []string
	loopVerified := check.Motion != nil
	for _, viewport := range viewports {
		remaining := timeout
		if deadline, ok := checkCtx.Deadline(); ok {
			remaining = time.Until(deadline)
		}
		if remaining <= 0 {
			failures = append(failures, "browser geometry timed out")
			loopVerified = false
			break
		}
		observed, probeErr := probe(checkCtx, target.String(), viewport, selectors, check.Motion, remaining)
		if probeErr != nil {
			if errors.Is(probeErr, errGeometryUnsupported) {
				result.Status = "UNSUPPORTED"
				result.FailureClass = agent.ToolFailureInsufficient
				result.Detail = probeErr.Error()
				return result
			}
			failures = append(failures, fmt.Sprintf("viewport %s: %v", viewport, probeErr))
			loopVerified = false
			continue
		}
		observedText = append(observedText, observed.Text)
		for _, selector := range selectors {
			rect, ok := observed.Rects[selector]
			if !ok || rect == nil {
				continue
			}
			measurements = append(measurements, verifyGeometryMeasurement{Viewport: viewport, Selector: selector, Rect: *rect})
		}
		for _, failure := range evaluateGeometry(check.Geometry, observed.Rects) {
			failures = append(failures, fmt.Sprintf("viewport %s: %s", viewport, failure))
		}
		if len(check.Appearance) > 0 {
			appearanceFailures, measurements := evaluateAppearance(check.Appearance, observed.Styles, observed.Rects, viewport)
			result.Appearance = append(result.Appearance, measurements...)
			for _, failure := range appearanceFailures {
				failures = append(failures, fmt.Sprintf("viewport %s: %s", viewport, failure))
			}
		}
		if check.Motion != nil {
			if observed.Motion != nil {
				result.Motion = append(result.Motion, verifyMotionMeasurement{
					Viewport: viewport, Observation: *observed.Motion,
				})
			}
			motionFailures, closed := evaluateMotion(check.Motion, observed.Motion, observed.Rects)
			for _, failure := range motionFailures {
				failures = append(failures, fmt.Sprintf("viewport %s: %s", viewport, failure))
			}
			if !closed {
				loopVerified = false
			}
		}
	}
	result.Target = check.URL
	failed := len(failures) > 0
	class := agent.VerificationBehavioral
	if check.Motion != nil {
		class = agent.VerificationMotion
		if loopVerified {
			class = agent.VerificationLoop
			if check.Motion.Cover != "" {
				class = agent.VerificationCoverage
			}
		} else if check.Motion.Cover != "" && failed {
			// A failed coverage attempt still observed the requested target
			// and modality. The cycle may be the very property that failed;
			// classing the diagnosis as the weaker motion sample would make
			// the defect unreproducible with the observation the contract
			// requires. A passing check only reaches VerificationCoverage
			// above, after the cycle is proven; a passing coverage sample with
			// no declared repeat measured no cycle and stays MOTION.
			class = agent.VerificationCoverage
		}
	} else if len(check.Appearance) > 0 {
		// Appearance is its own observation, not a weaker behavioral check.
		// A plan that also samples motion needs a separate appearance check:
		// one evidence record can only carry one class.
		class = agent.VerificationVisual
	}
	var layout *agent.LayoutEvidence
	if len(check.Geometry) > 0 {
		layout = &agent.LayoutEvidence{}
		seenViewport := map[string]bool{}
		for _, viewport := range viewports {
			key := viewport.String()
			if seenViewport[key] {
				continue
			}
			seenViewport[key] = true
			layout.Viewports = append(layout.Viewports, key)
		}
		for _, assertion := range check.Geometry {
			item := agent.LayoutAssertion{
				Selector:     assertion.Selector,
				Edge:         assertion.Edge,
				RelativeTo:   assertion.RelativeTo,
				RelativeEdge: assertion.RelativeEdge,
				Within:       assertion.Within,
				Tolerance:    assertion.Tolerance,
			}
			if assertion.Min != nil {
				value := *assertion.Min
				item.Min = &value
			}
			if assertion.Max != nil {
				value := *assertion.Max
				item.Max = &value
			}
			layout.Assertions = append(layout.Assertions, item)
		}
		for _, measurement := range measurements {
			layout.Rects = append(layout.Rects, agent.LayoutRect{
				Viewport: measurement.Viewport.String(),
				Selector: measurement.Selector,
				Left:     measurement.Rect.Left,
				Top:      measurement.Rect.Top,
				Right:    measurement.Rect.Right,
				Bottom:   measurement.Rect.Bottom,
				Width:    measurement.Rect.Width,
				Height:   measurement.Rect.Height,
			})
		}
	}
	if result.Asserts {
		result.Verification = &agent.VerificationEvidence{
			Command: check.URL,
			Check:   contract.CheckAny,
			Class:   class,
			Target:  verifyBrowserTarget(check),
			Layout:  layout,
		}
	}
	result.Geometry = measurements
	if len(check.Contains) > 0 {
		pageText := normalizeBrowserCheckText(strings.Join(observedText, " "))
		for _, want := range check.Contains {
			if !strings.Contains(pageText, normalizeBrowserCheckText(want)) {
				failures = append(failures, fmt.Sprintf("rendered page text does not contain %q", want))
			}
		}
	}
	if len(failures) > 0 {
		if len(failures) > 8 {
			remaining := len(failures) - 8
			failures = append(failures[:8], fmt.Sprintf("… %d more failure(s)", remaining))
		}
		result.Status = "FAIL"
		result.FailureClass = agent.ToolFailureVerification
		result.Detail = strings.Join(failures, "; ")
		return result
	}
	result.Status = "PASS"
	var parts []string
	if len(check.Geometry) > 0 {
		parts = append(parts, fmt.Sprintf("%d geometry assertion(s)", len(check.Geometry)))
	}
	if check.Motion != nil {
		verb := "motion sampled"
		if check.Motion.Expect == MotionExpectAbsent {
			verb = "motion absent verified"
		}
		if class == agent.VerificationLoop || class == agent.VerificationCoverage {
			verb = "motion cycle measured"
		}
		if class == agent.VerificationCoverage {
			verb = "motion cycle measured, viewport covered"
		}
		parts = append(parts, verb)
	}
	if len(check.Measure) > 0 {
		parts = append(parts, fmt.Sprintf("%d measured selector(s)", len(check.Measure)))
	}
	if len(check.Appearance) > 0 {
		parts = append(parts, fmt.Sprintf("%d appearance assertion(s)", len(check.Appearance)))
	}
	result.Detail = fmt.Sprintf("%s across %d viewport(s)", strings.Join(parts, ", "), len(viewports))
	if line := motionText(check.Motion, result.Motion, result.Geometry); line != "" {
		result.Detail += "; " + line
	}
	if line := appearanceText(result.Appearance); line != "" {
		result.Detail += "; " + line
	}
	if measured := measuredText(check.Measure, viewports, result.Geometry); measured != "" {
		result.Detail += "; " + measured
		if len(result.Detail) > 1600 {
			result.Detail = result.Detail[:1580] + " …"
		}
	}
	return result
}

// containsString reports membership without importing a set type for a list
// this small.
func containsString(list []string, value string) bool {
	for _, entry := range list {
		if entry == value {
			return true
		}
	}
	return false
}
