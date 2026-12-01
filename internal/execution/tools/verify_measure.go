package tools

import (
	"fmt"
	"strings"
)

// MaxVerifyMeasure bounds the selectors a check may report without asserting.
// It matches the geometry assertion cap so one plan cannot flood the answer.
const MaxVerifyMeasure = 16

// verifyMeasureSchema is the model-facing measurement list schema.
func verifyMeasureSchema() map[string]any {
	return map[string]any{
		"type":     "array",
		"maxItems": float64(MaxVerifyMeasure),
		"description": "Selectors whose bounding boxes are reported in the result without asserting anything. " +
			"Use this to read widths, heights, and positions before choosing an assertion; never invent a " +
			"failing min/max to discover a value. A selector that is not in the rendered page is reported " +
			"as not found. Requires the browser check kind.",
		"items": map[string]any{
			"type":      "string",
			"minLength": 1,
		},
	}
}

// parseMeasure accepts a selector list, or one selector as a list of one.
func parseMeasure(raw any) ([]string, error) {
	if raw == nil {
		return nil, nil
	}
	var values []any
	switch entry := raw.(type) {
	case string:
		values = []any{entry}
	case []any:
		values = entry
	default:
		return nil, fmt.Errorf("measure must be an array of selectors")
	}
	if len(values) > MaxVerifyMeasure {
		return nil, fmt.Errorf("at most %d measured selectors are allowed", MaxVerifyMeasure)
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for index, value := range values {
		selector, ok := value.(string)
		if !ok {
			return nil, fmt.Errorf("measure entry %d must be a string", index+1)
		}
		selector = strings.TrimSpace(selector)
		if selector == "" {
			return nil, fmt.Errorf("measure entry %d is empty", index+1)
		}
		if len(selector) > MaxVerifyMotionSelector {
			return nil, fmt.Errorf("measure entry %d exceeds %d characters", index+1, MaxVerifyMotionSelector)
		}
		if seen[selector] {
			continue
		}
		seen[selector] = true
		out = append(out, selector)
	}
	return out, nil
}

// measuredText renders the measured boxes for a measure-only observation.
//
// A failure-only report made the model invent min/max bounds (99999) to read a
// width, which failed whole checks and spent three more service starts. The
// values are a legitimate observation, so they belong in the result text.
//
// Every requested selector is named for every viewport, including an absent
// one. Returning an empty string when nothing was found made a measure-only
// PASS read as if the element had been observed; a transient element that is
// not in the initial DOM is a "not found" observation, not a silent success.
func measuredText(selectors []string, viewports []verifyViewport, measurements []verifyGeometryMeasurement) string {
	if len(selectors) == 0 {
		return ""
	}
	if len(viewports) == 0 {
		seen := map[string]bool{}
		for _, measurement := range measurements {
			name := measurement.Viewport.String()
			if seen[name] {
				continue
			}
			seen[name] = true
			viewports = append(viewports, measurement.Viewport)
		}
	}
	byViewport := map[string]map[string]verifyRect{}
	for _, measurement := range measurements {
		name := measurement.Viewport.String()
		if byViewport[name] == nil {
			byViewport[name] = map[string]verifyRect{}
		}
		byViewport[name][measurement.Selector] = measurement.Rect
	}
	var lines []string
	for _, viewport := range viewports {
		name := viewport.String()
		var items []string
		for _, selector := range selectors {
			rect, ok := byViewport[name][selector]
			if !ok {
				items = append(items, selector+" not found")
				continue
			}
			items = append(items, fmt.Sprintf("%s %.1fx%.1f @ %.1f,%.1f",
				selector, rect.Width, rect.Height, rect.Left, rect.Top))
		}
		lines = append(lines, name+": "+strings.Join(items, "; "))
	}
	return strings.Join(lines, " | ")
}
