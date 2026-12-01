package tools

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Appearance verification bounds. An appearance assertion describes one
// surface, so a handful is enough and a larger list cannot improve the claim.
const (
	MaxVerifyAppearanceAssertions = 4
	DefaultVerifyAppearanceToler  = 8.0
	MaxVerifyAppearanceTolerance  = 1000.0
)

// verifyStyleObservation is the live page's resolved style for one selector.
//
// It is the browser's computed value after the cascade, not a source
// declaration: a mask that is present in CSS but overridden, or a fade written
// with a custom property, is observed exactly as it will paint.
type verifyStyleObservation struct {
	MaskImage    string  `json:"maskImage"`
	WebkitMask   string  `json:"webkitMaskImage"`
	Opacity      float64 `json:"opacity"`
	BorderRadius string  `json:"borderRadius"`
	Background   string  `json:"backgroundImage"`
}

// verifyAppearanceAssertion is one rendered-appearance contract.
//
// Effect "fade" requires a horizontal mask that is transparent at the named
// edges and opaque in the middle; "solid" requires an opaque surface. The
// transition bounds are CSS pixels, so "subtle" has a measurable meaning rather
// than a subjective one.
type verifyAppearanceAssertion struct {
	Selector      string
	Effect        string
	Sides         []string
	MinTransition float64
	MaxTransition float64
	Tolerance     float64
}

// verifyAppearanceMeasurement carries the values an assertion was evaluated
// against, so the evidence names the pixels rather than only the verdict.
type verifyAppearanceMeasurement struct {
	Viewport        verifyViewport
	Selector        string
	Effect          string
	LeftTransition  float64
	RightTransition float64
	CenterAlpha     float64
	Detail          string
}

// verifyAppearanceSchema is the model-facing appearance assertion schema.
func verifyAppearanceSchema() map[string]any {
	return map[string]any{
		"type":     "array",
		"maxItems": float64(MaxVerifyAppearanceAssertions),
		"description": "Rendered-appearance assertions measured from the live page's resolved style. " +
			"A fade requires a horizontal mask that is transparent at the named edges and opaque in the " +
			"middle; solid requires an opaque surface. This observes the compositing the browser resolved, " +
			"so a soft edge, opacity, border, or overlay is verified as rendered appearance rather than prose. " +
			"Requires the browser check kind; use a separate browser check when the plan also samples motion, " +
			"because one check carries one evidence class.",
		"items": map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"required":             []string{"selector", "effect"},
			"properties": map[string]any{
				"selector": map[string]any{
					"type":        "string",
					"minLength":   1,
					"description": "CSS selector for the surface to observe.",
				},
				"effect": map[string]any{
					"type":        "string",
					"enum":        []any{"fade", "solid"},
					"description": "fade: the named edges blend out; solid: the surface stays opaque to its edges.",
				},
				"sides": map[string]any{
					"type":        "array",
					"maxItems":    2,
					"items":       map[string]any{"type": "string", "enum": []any{"left", "right"}},
					"description": "Edges the effect must hold at. Defaults to both.",
				},
				"minTransition": map[string]any{
					"type":        "number",
					"minimum":     0.0,
					"description": "Smallest fade width in CSS pixels. Defaults to 0.",
				},
				"maxTransition": map[string]any{
					"type":        "number",
					"minimum":     0.0,
					"description": "Largest fade width in CSS pixels. Omit for no upper bound.",
				},
				"tolerance": map[string]any{
					"type":        "number",
					"minimum":     0.0,
					"maximum":     MaxVerifyAppearanceTolerance,
					"description": "Allowed left/right difference in CSS pixels. Defaults to 8.",
				},
			},
		},
	}
}

// parseAppearance accepts the optional appearance assertion list.
func parseAppearance(raw any) ([]verifyAppearanceAssertion, error) {
	if raw == nil {
		return nil, nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("appearance must be an array")
	}
	if len(list) > MaxVerifyAppearanceAssertions {
		return nil, fmt.Errorf("at most %d appearance assertions are allowed", MaxVerifyAppearanceAssertions)
	}
	out := make([]verifyAppearanceAssertion, 0, len(list))
	for index, item := range list {
		entry, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("appearance assertion %d must be an object", index+1)
		}
		parsed, err := parseAppearanceAssertion(entry)
		if err != nil {
			return nil, fmt.Errorf("appearance assertion %d: %w", index+1, err)
		}
		out = append(out, parsed)
	}
	return out, nil
}

func parseAppearanceAssertion(raw map[string]any) (verifyAppearanceAssertion, error) {
	var assertion verifyAppearanceAssertion
	selector, _ := raw["selector"].(string)
	selector = strings.TrimSpace(selector)
	if selector == "" {
		return assertion, fmt.Errorf("selector is required")
	}
	if len(selector) > 512 {
		return assertion, fmt.Errorf("selector exceeds 512 characters")
	}
	assertion.Selector = selector
	effect, _ := raw["effect"].(string)
	switch strings.ToLower(strings.TrimSpace(effect)) {
	case "fade", "solid":
		assertion.Effect = strings.ToLower(strings.TrimSpace(effect))
	case "":
		return assertion, fmt.Errorf("effect is required")
	default:
		return assertion, fmt.Errorf("unknown effect %q", effect)
	}
	assertion.Sides = []string{"left", "right"}
	if rawSides, ok := raw["sides"]; ok {
		list, ok := rawSides.([]any)
		if !ok || len(list) == 0 {
			return assertion, fmt.Errorf("sides must be a non-empty array")
		}
		assertion.Sides = nil
		for _, value := range list {
			side, _ := value.(string)
			switch strings.ToLower(strings.TrimSpace(side)) {
			case "left", "right":
				assertion.Sides = append(assertion.Sides, strings.ToLower(strings.TrimSpace(side)))
			default:
				return assertion, fmt.Errorf("unknown side %q", side)
			}
		}
	}
	assertion.Tolerance = DefaultVerifyAppearanceToler
	if value, ok := raw["tolerance"]; ok {
		parsed, err := number(value)
		if err != nil {
			return assertion, fmt.Errorf("tolerance: %w", err)
		}
		if parsed < 0 || parsed > MaxVerifyAppearanceTolerance {
			return assertion, fmt.Errorf("tolerance must be between 0 and %g", MaxVerifyAppearanceTolerance)
		}
		assertion.Tolerance = parsed
	}
	if value, ok := raw["minTransition"]; ok {
		parsed, err := number(value)
		if err != nil {
			return assertion, fmt.Errorf("minTransition: %w", err)
		}
		if parsed < 0 {
			return assertion, fmt.Errorf("minTransition must not be negative")
		}
		assertion.MinTransition = parsed
	}
	if value, ok := raw["maxTransition"]; ok {
		parsed, err := number(value)
		if err != nil {
			return assertion, fmt.Errorf("maxTransition: %w", err)
		}
		if parsed < 0 {
			return assertion, fmt.Errorf("maxTransition must not be negative")
		}
		assertion.MaxTransition = parsed
	}
	if assertion.MinTransition > 0 && assertion.MaxTransition > 0 &&
		assertion.MinTransition > assertion.MaxTransition {
		return assertion, fmt.Errorf("minTransition must not exceed maxTransition")
	}
	return assertion, nil
}

// appearanceSelectors returns the selectors the browser must resolve styles
// for, in a deterministic order and without duplicates.
func appearanceSelectors(assertions []verifyAppearanceAssertion) []string {
	seen := map[string]bool{}
	var out []string
	for _, assertion := range assertions {
		if assertion.Selector == "" || seen[assertion.Selector] {
			continue
		}
		seen[assertion.Selector] = true
		out = append(out, assertion.Selector)
	}
	return out
}

// evaluateAppearance checks every assertion against one viewport's resolved
// styles. A failure names the measured fade width so a subtle edge that is
// actually missing is diagnosable from the evidence alone.
func evaluateAppearance(assertions []verifyAppearanceAssertion, styles map[string]verifyStyleObservation, rects map[string]*verifyRect, viewport verifyViewport) ([]string, []verifyAppearanceMeasurement) {
	var failures []string
	var measurements []verifyAppearanceMeasurement
	for _, assertion := range assertions {
		style, ok := styles[assertion.Selector]
		if !ok {
			failures = append(failures, fmt.Sprintf("%s was not found", assertion.Selector))
			continue
		}
		element := viewport
		if rect, found := rects[assertion.Selector]; found && rect != nil && rect.Width > 0 {
			// Percentages in a mask resolve against the element, not the
			// viewport. Using the viewport width would overstate a fade on a
			// centred column narrower than the page.
			element.Width = int(math.Round(rect.Width))
			element.Height = int(math.Round(rect.Height))
		}
		measurement, failure := evaluateAppearanceOne(assertion, style, element)
		measurements = append(measurements, measurement)
		if failure != "" {
			failures = append(failures, failure)
		}
	}
	return failures, measurements
}

func evaluateAppearanceOne(assertion verifyAppearanceAssertion, style verifyStyleObservation, viewport verifyViewport) (verifyAppearanceMeasurement, string) {
	measurement := verifyAppearanceMeasurement{
		Viewport: viewport,
		Selector: assertion.Selector,
		Effect:   assertion.Effect,
	}
	if assertion.Effect == "solid" && style.Opacity < 0.99 {
		return measurement, fmt.Sprintf("%s opacity is %.2f, want an opaque surface", assertion.Selector, style.Opacity)
	}
	mask := strings.TrimSpace(style.MaskImage)
	if mask == "" || strings.EqualFold(mask, "none") {
		mask = strings.TrimSpace(style.WebkitMask)
	}
	if strings.EqualFold(mask, "none") {
		mask = ""
	}
	width := float64(viewport.Width)
	if width <= 0 {
		width = 1
	}
	if mask == "" {
		measurement.CenterAlpha = 1
		if style.Opacity < 0.99 && assertion.Effect == "solid" {
			return measurement, fmt.Sprintf("%s opacity is %.2f, want an opaque surface", assertion.Selector, style.Opacity)
		}
		if assertion.Effect == "fade" {
			return measurement, fmt.Sprintf("%s has no mask, so the requested edge fade is not rendered", assertion.Selector)
		}
		return measurement, ""
	}

	stops, err := parseMaskGradient(mask, width)
	if err != nil {
		return measurement, fmt.Sprintf("%s mask is not a readable horizontal gradient: %v", assertion.Selector, err)
	}
	left, right, center := fadeProfile(stops, width)
	measurement.LeftTransition = left
	measurement.RightTransition = right
	measurement.CenterAlpha = center
	switch assertion.Effect {
	case "solid":
		if left > 0 || right > 0 {
			return measurement, fmt.Sprintf("%s mask fades %.1fpx left and %.1fpx right, want an opaque surface",
				assertion.Selector, left, right)
		}
		return measurement, ""
	default:
		if center < 0.99 {
			return measurement, fmt.Sprintf("%s mask is not opaque at the center (alpha %.2f)", assertion.Selector, center)
		}
		for _, side := range assertion.Sides {
			transition := left
			if side == "right" {
				transition = right
			}
			if transition <= 0 {
				return measurement, fmt.Sprintf("%s has no %s edge fade", assertion.Selector, side)
			}
			if assertion.MinTransition > 0 && transition < assertion.MinTransition {
				return measurement, fmt.Sprintf("%s %s fade is %.1fpx, below min %.1fpx",
					assertion.Selector, side, transition, assertion.MinTransition)
			}
			if assertion.MaxTransition > 0 && transition > assertion.MaxTransition {
				return measurement, fmt.Sprintf("%s %s fade is %.1fpx, above max %.1fpx",
					assertion.Selector, side, transition, assertion.MaxTransition)
			}
		}
		if math.Abs(left-right) > assertion.Tolerance {
			return measurement, fmt.Sprintf("%s fade is asymmetric: %.1fpx left, %.1fpx right (tolerance %.1fpx)",
				assertion.Selector, left, right, assertion.Tolerance)
		}
		return measurement, ""
	}
}

// maskStop is one resolved gradient stop as a fraction of the element width.
type maskStop struct {
	at    float64
	alpha float64
}

// parseMaskGradient reads a horizontal linear-gradient mask.
//
// Only a horizontal direction is accepted: a vertical, radial, or image mask
// cannot establish a left/right edge fade, and treating it as one would let an
// unrelated declaration satisfy the claim.
func parseMaskGradient(mask string, width float64) ([]maskStop, error) {
	lower := strings.ToLower(strings.TrimSpace(mask))
	const prefix = "linear-gradient("
	index := strings.Index(lower, prefix)
	if index < 0 {
		return nil, fmt.Errorf("not a linear-gradient")
	}
	body := mask[index+len(prefix):]
	depth := 1
	end := -1
	for i, r := range body {
		switch r {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				end = i
			}
		}
		if end >= 0 {
			break
		}
	}
	if end < 0 {
		return nil, fmt.Errorf("unbalanced gradient")
	}
	if rest := strings.TrimSpace(body[end+1:]); rest != "" {
		// A multi-layer mask can fade for a different reason than the layer
		// this parser read. Refuse rather than certify a property the observed
		// declaration does not establish.
		return nil, fmt.Errorf("multiple mask layers are not supported")
	}
	parts := splitGradientArgs(body[:end])
	if len(parts) == 0 {
		return nil, fmt.Errorf("empty gradient")
	}
	direction := "to bottom"
	reverse := false
	if isGradientDirection(parts[0]) {
		direction = strings.ToLower(strings.TrimSpace(parts[0]))
		parts = parts[1:]
	}
	switch direction {
	case "to right", "90deg", "0.25turn":
	case "to left", "270deg", "-90deg", "0.75turn":
		reverse = true
	default:
		return nil, fmt.Errorf("direction %q is not horizontal", direction)
	}
	if len(parts) < 2 {
		return nil, fmt.Errorf("gradient needs at least two stops")
	}
	stops := make([]maskStop, 0, len(parts))
	for _, part := range parts {
		stop, err := parseMaskStop(part, width)
		if err != nil {
			return nil, err
		}
		stops = append(stops, stop)
	}
	stops = distributeMaskStops(stops)
	if reverse {
		for i, j := 0, len(stops)-1; i < j; i, j = i+1, j-1 {
			stops[i], stops[j] = stops[j], stops[i]
			stops[i].at = 1 - stops[i].at
			stops[j].at = 1 - stops[j].at
		}
		if len(stops)%2 == 1 {
			mid := len(stops) / 2
			stops[mid].at = 1 - stops[mid].at
		}
	}
	return stops, nil
}

// splitGradientArgs splits on commas that are not inside parentheses.
func splitGradientArgs(body string) []string {
	var out []string
	depth := 0
	start := 0
	for i, r := range body {
		switch r {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, strings.TrimSpace(body[start:i]))
				start = i + 1
			}
		}
	}
	if tail := strings.TrimSpace(body[start:]); tail != "" {
		out = append(out, tail)
	}
	return out
}

func isGradientDirection(value string) bool {
	value = strings.ToLower(strings.TrimSpace(value))
	if strings.HasPrefix(value, "to ") {
		return true
	}
	if strings.HasSuffix(value, "deg") || strings.HasSuffix(value, "turn") {
		return true
	}
	if strings.HasSuffix(value, "rad") {
		return true
	}
	return false
}

// parseMaskStop reads "color [position]" without assuming a specific colour
// syntax. Alpha is the only channel a mask uses.
func parseMaskStop(part string, width float64) (maskStop, error) {
	color, position := splitMaskStop(part)
	if color == "" {
		return maskStop{}, fmt.Errorf("empty stop")
	}
	alpha, err := parseMaskColorAlpha(color)
	if err != nil {
		return maskStop{}, err
	}
	stop := maskStop{alpha: alpha, at: math.NaN()}
	if position != "" {
		at, err := resolveCSSFraction(position, width)
		if err != nil {
			return maskStop{}, fmt.Errorf("stop position %q: %w", position, err)
		}
		stop.at = at
	}
	return stop, nil
}

// splitMaskStop splits a colour token from its optional position. The split
// happens at the first top-level whitespace so a functional colour such as
// rgb(0, 0, 0) stays one token.
func splitMaskStop(part string) (string, string) {
	part = strings.TrimSpace(part)
	depth := 0
	for i, r := range part {
		switch r {
		case '(':
			depth++
		case ')':
			depth--
		case ' ', '\t':
			if depth == 0 {
				return strings.TrimSpace(part[:i]), strings.TrimSpace(part[i:])
			}
		}
	}
	return part, ""
}

// parseMaskColorAlpha reads the alpha channel of a CSS colour. The mask only
// uses the alpha channel, so an opaque colour is alpha 1 regardless of hue.
func parseMaskColorAlpha(value string) (float64, error) {
	lower := strings.ToLower(strings.TrimSpace(value))
	switch {
	case lower == "transparent":
		return 0, nil
	case strings.HasPrefix(lower, "rgba(") || strings.HasPrefix(lower, "rgb("):
		return parseColorFunctionAlpha(lower)
	case strings.HasPrefix(lower, "color-mix("):
		return 0, fmt.Errorf("color-mix is not supported")
	case strings.HasPrefix(lower, "#"):
		return parseHexAlpha(lower)
	default:
		return 1, nil
	}
}

func parseColorFunctionAlpha(value string) (float64, error) {
	open := strings.IndexByte(value, '(')
	close := strings.LastIndexByte(value, ')')
	if open < 0 || close <= open {
		return 0, fmt.Errorf("malformed colour %q", value)
	}
	args := value[open+1 : close]
	if strings.Contains(args, "/") {
		parts := strings.SplitN(args, "/", 2)
		return strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
	}
	parts := strings.Split(args, ",")
	if len(parts) == 4 {
		return strconv.ParseFloat(strings.TrimSpace(parts[3]), 64)
	}
	// Space-separated rgb(r g b / a) was handled above; a three-value form is
	// opaque.
	return 1, nil
}

func parseHexAlpha(value string) (float64, error) {
	hex := strings.TrimPrefix(value, "#")
	switch len(hex) {
	case 4:
		alpha, err := strconv.ParseUint(hex[3:4]+hex[3:4], 16, 8)
		return float64(alpha) / 255, err
	case 8:
		alpha, err := strconv.ParseUint(hex[6:8], 16, 8)
		return float64(alpha) / 255, err
	case 3, 6:
		return 1, nil
	default:
		return 0, fmt.Errorf("malformed hex colour %q", value)
	}
}

// resolveCSSFraction resolves a CSS length or percentage to a fraction of the
// element width. It supports the serialized forms Chrome produces after the
// cascade: px, %, vw, rem, calc(), and clamp().
func resolveCSSFraction(raw string, width float64) (float64, error) {
	value, err := resolveCSSLength(raw, width)
	if err != nil {
		return 0, err
	}
	if width <= 0 {
		return 0, fmt.Errorf("zero width")
	}
	return value / width, nil
}

func resolveCSSLength(raw string, width float64) (float64, error) {
	raw = strings.TrimSpace(strings.ToLower(raw))
	if raw == "" {
		return 0, fmt.Errorf("empty length")
	}
	if strings.HasPrefix(raw, "calc(") && strings.HasSuffix(raw, ")") {
		return resolveCalc(raw[len("calc("):len(raw)-1], width)
	}
	if strings.HasPrefix(raw, "clamp(") && strings.HasSuffix(raw, ")") {
		args := splitGradientArgs(raw[len("clamp(") : len(raw)-1])
		if len(args) != 3 {
			return 0, fmt.Errorf("clamp needs three arguments")
		}
		min, err := resolveCSSLength(args[0], width)
		if err != nil {
			return 0, err
		}
		preferred, err := resolveCSSLength(args[1], width)
		if err != nil {
			return 0, err
		}
		max, err := resolveCSSLength(args[2], width)
		if err != nil {
			return 0, err
		}
		return math.Min(math.Max(preferred, min), max), nil
	}
	switch {
	case strings.HasSuffix(raw, "%"):
		value, err := strconv.ParseFloat(strings.TrimSuffix(raw, "%"), 64)
		return value / 100 * width, err
	case strings.HasSuffix(raw, "px"):
		return strconv.ParseFloat(strings.TrimSuffix(raw, "px"), 64)
	case strings.HasSuffix(raw, "vw"):
		value, err := strconv.ParseFloat(strings.TrimSuffix(raw, "vw"), 64)
		return value / 100 * width, err
	case strings.HasSuffix(raw, "rem"):
		value, err := strconv.ParseFloat(strings.TrimSuffix(raw, "rem"), 64)
		return value * 16, err
	case strings.HasSuffix(raw, "em"):
		value, err := strconv.ParseFloat(strings.TrimSuffix(raw, "em"), 64)
		return value * 16, err
	case raw == "0":
		return 0, nil
	default:
		value, err := strconv.ParseFloat(raw, 64)
		return value, err
	}
}

// resolveCalc handles the one-level addition/subtraction Chrome serializes for
// a calc stop position. Multiplication and division are not mask stop syntax.
func resolveCalc(body string, width float64) (float64, error) {
	body = strings.TrimSpace(body)
	depth := 0
	for i := 1; i < len(body); i++ {
		switch body[i] {
		case '(':
			depth++
		case ')':
			depth--
		case '+', '-':
			if depth == 0 {
				left, err := resolveCSSLength(strings.TrimSpace(body[:i]), width)
				if err != nil {
					return 0, err
				}
				right, err := resolveCSSLength(strings.TrimSpace(body[i+1:]), width)
				if err != nil {
					return 0, err
				}
				if body[i] == '+' {
					return left + right, nil
				}
				return left - right, nil
			}
		}
	}
	return 0, fmt.Errorf("unsupported calc expression %q", body)
}

// distributeMaskStops fills positions CSS leaves implicit: the first and last
// default to the edges, and unspecified middle stops are evenly spaced between
// their neighbours.
func distributeMaskStops(stops []maskStop) []maskStop {
	for index := range stops {
		if index == 0 && math.IsNaN(stops[index].at) {
			stops[index].at = 0
		}
		if index == len(stops)-1 && math.IsNaN(stops[index].at) {
			stops[index].at = 1
		}
	}
	index := 0
	for index < len(stops) {
		if !math.IsNaN(stops[index].at) {
			index++
			continue
		}
		start := index - 1
		end := index
		for end < len(stops) && math.IsNaN(stops[end].at) {
			end++
		}
		if start < 0 || end >= len(stops) {
			break
		}
		from := stops[start].at
		to := stops[end].at
		for fill := start + 1; fill < end; fill++ {
			fraction := float64(fill-start) / float64(end-start)
			stops[fill].at = from + (to-from)*fraction
		}
		index = end
	}
	return stops
}

// fadeProfile returns the left and right fade widths and the centre alpha for
// a stop list ordered left to right.
func fadeProfile(stops []maskStop, width float64) (float64, float64, float64) {
	left := leadingFade(stops)
	reversed := make([]maskStop, len(stops))
	for i := range stops {
		reversed[i] = maskStop{at: 1 - stops[len(stops)-1-i].at, alpha: stops[len(stops)-1-i].alpha}
	}
	right := leadingFade(reversed)
	return left * width, right * width, alphaAt(stops, 0.5)
}

// leadingFade returns the fraction of the row from the leading edge to the
// first fully opaque stop. A row that starts opaque has no fade.
func leadingFade(stops []maskStop) float64 {
	if len(stops) == 0 || stops[0].alpha >= 0.99 {
		return 0
	}
	for index := 1; index < len(stops); index++ {
		if stops[index].alpha >= 0.99 {
			return math.Max(0, stops[index].at)
		}
	}
	return 0
}

// alphaAt interpolates the mask alpha at a fraction of the row.
func alphaAt(stops []maskStop, at float64) float64 {
	if len(stops) == 0 {
		return 1
	}
	if at <= stops[0].at {
		return stops[0].alpha
	}
	for index := 1; index < len(stops); index++ {
		if at > stops[index].at {
			continue
		}
		from := stops[index-1]
		to := stops[index]
		span := to.at - from.at
		if span <= 0 {
			return to.alpha
		}
		ratio := (at - from.at) / span
		return from.alpha + (to.alpha-from.alpha)*ratio
	}
	return stops[len(stops)-1].alpha
}

// appearanceText renders the measured fade widths for the result.
func appearanceText(measurements []verifyAppearanceMeasurement) string {
	if len(measurements) == 0 {
		return ""
	}
	var parts []string
	for _, measurement := range measurements {
		parts = append(parts, fmt.Sprintf("%s %s: %.1fpx left, %.1fpx right", measurement.Selector,
			measurement.Effect, measurement.LeftTransition, measurement.RightTransition))
	}
	return strings.Join(parts, "; ")
}
