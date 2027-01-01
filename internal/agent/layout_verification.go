package agent

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// LayoutOutcomeRequirement describes the measured geometry proof a rendered
// layout outcome requires. The acceptance ledger and completion review share
// this wording so the model and the evaluator demand the same evidence.
func LayoutOutcomeRequirement(outcome contract.LayoutOutcome) string {
	switch outcome {
	case contract.LayoutGrow:
		return "a rendered layout check asserts the expanded surface's size (a width or height edge with a minimum bound, or measured growth against the pre-change observation)"
	case contract.LayoutShrink:
		return "a rendered layout check asserts the reduced surface's size (a width or height edge with a maximum bound, or measured reduction against the pre-change observation)"
	case contract.LayoutFit:
		return "a rendered layout check asserts the content stays inside its container (a within assertion with measured boxes)"
	default:
		return ""
	}
}

// LayoutOutcomeSatisfied reports whether passing layout evidence establishes
// the requested outcome. Baseline carries pre-change geometry observations for
// checks that prove growth or reduction by measured difference instead of a
// bound.
func LayoutOutcomeSatisfied(outcome contract.LayoutOutcome, passing, baseline []*LayoutEvidence) bool {
	for _, layout := range passing {
		if layout == nil {
			continue
		}
		for _, assertion := range layout.Assertions {
			switch outcome {
			case contract.LayoutGrow:
				if !layoutSizeEdge(assertion.Edge) {
					continue
				}
				if assertion.Min != nil && layoutHasSelector(layout, assertion.Selector) {
					return true
				}
				if layoutMeasuredChange(layout, baseline, assertion, true) {
					return true
				}
			case contract.LayoutShrink:
				if !layoutSizeEdge(assertion.Edge) {
					continue
				}
				if assertion.Max != nil && layoutHasSelector(layout, assertion.Selector) {
					return true
				}
				if layoutMeasuredChange(layout, baseline, assertion, false) {
					return true
				}
			case contract.LayoutFit:
				if assertion.Within != "" &&
					layoutHasSelector(layout, assertion.Selector) &&
					layoutHasSelector(layout, assertion.Within) {
					return true
				}
			}
		}
	}
	return false
}

// layoutSizeEdge reports whether edge names a rendered dimension. Alignment
// edges (left, center-x) are not size bounds.
func layoutSizeEdge(edge string) bool {
	switch strings.ToLower(strings.TrimSpace(edge)) {
	case "width", "height":
		return true
	}
	return false
}

// layoutHasSelector reports whether the check actually measured the selector.
// An assertion without a measured rect is not rendered evidence.
func layoutHasSelector(layout *LayoutEvidence, selector string) bool {
	selector = strings.TrimSpace(selector)
	if selector == "" {
		return false
	}
	for _, rect := range layout.Rects {
		if strings.TrimSpace(rect.Selector) == selector {
			return true
		}
	}
	return false
}

// layoutMeasuredChange compares one selector's measured size against every
// pre-change measurement of the same selector and viewport. It only applies to
// a size-edge assertion, so an unrelated containment check cannot claim that
// the surface grew.
func layoutMeasuredChange(layout *LayoutEvidence, baseline []*LayoutEvidence, assertion LayoutAssertion, grow bool) bool {
	if !layoutSizeEdge(assertion.Edge) {
		return false
	}
	for _, after := range layout.Rects {
		if strings.TrimSpace(after.Selector) != strings.TrimSpace(assertion.Selector) {
			continue
		}
		afterSize := rectSize(after, assertion.Edge)
		if afterSize <= 0 {
			continue
		}
		for _, previousLayout := range baseline {
			if previousLayout == nil {
				continue
			}
			for _, before := range previousLayout.Rects {
				if strings.TrimSpace(before.Selector) != strings.TrimSpace(assertion.Selector) {
					continue
				}
				if before.Viewport != "" && after.Viewport != "" && before.Viewport != after.Viewport {
					continue
				}
				beforeSize := rectSize(before, assertion.Edge)
				if beforeSize <= 0 {
					continue
				}
				tolerance := math.Max(1, assertion.Tolerance)
				if grow && afterSize > beforeSize+tolerance {
					return true
				}
				if !grow && afterSize < beforeSize-tolerance {
					return true
				}
			}
		}
	}
	return false
}

func rectSize(rect LayoutRect, edge string) float64 {
	if strings.EqualFold(strings.TrimSpace(edge), "height") {
		return rect.Height
	}
	return rect.Width
}

// RenderedSurfaceRequirement is a rendered element with intrinsic dimensions
// declared in a changed HTML document. Its rendered geometry must be measured
// after the change: an unmeasured canvas can be stretched or clipped without
// the check noticing.
type RenderedSurfaceRequirement struct {
	Tag    string
	ID     string
	Width  float64
	Height float64
	Path   string
}

// Label renders the element for review wording.
func (r RenderedSurfaceRequirement) Label() string {
	if r.ID != "" {
		return fmt.Sprintf("<%s id=%q>", r.Tag, r.ID)
	}
	return "<" + r.Tag + ">"
}

// Selector returns the narrowest selector naming the element.
func (r RenderedSurfaceRequirement) Selector() string {
	if r.ID != "" {
		return "#" + r.ID
	}
	return r.Tag
}

var renderedIntrinsicTagPattern = regexp.MustCompile(`(?is)<(canvas|img|video|iframe|svg)\b([^>]*)>`)

var (
	htmlWidthAttr  = regexp.MustCompile(`(?i)\bwidth\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))`)
	htmlHeightAttr = regexp.MustCompile(`(?i)\bheight\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))`)
	htmlIDAttr     = regexp.MustCompile(`(?i)\bid\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))`)
	htmlNumericVal = regexp.MustCompile(`^\s*(\d+(?:\.\d+)?)\s*(?:px)?\s*$`)
)

// RequiredRenderedSurfaces lists intrinsic-size rendered elements in changed
// HTML documents. When the run's mutation arguments name the changed text,
// only elements mentioned there are required; otherwise every intrinsic-size
// rendered element in the changed file is required because the runtime cannot
// tell which one changed.
func RequiredRenderedSurfaces(root string, observedPaths []string, turns []Turn) []RenderedSurfaceRequirement {
	if strings.TrimSpace(root) == "" {
		return nil
	}
	changedText := mutationTextByPath(turns)
	var out []RenderedSurfaceRequirement
	seen := map[string]bool{}
	for _, rawPath := range observedPaths {
		rel := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(rawPath)), "./")
		if rel == "" {
			continue
		}
		ext := strings.ToLower(filepath.Ext(rel))
		if ext != ".html" && ext != ".htm" {
			continue
		}
		path := filepath.Join(root, filepath.FromSlash(rel))
		info, err := os.Stat(path)
		if err != nil || info.IsDir() || info.Size() > 4<<20 {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		snippet := strings.ToLower(changedText[rel])
		for _, match := range renderedIntrinsicTagPattern.FindAllStringSubmatch(string(data), -1) {
			tag := strings.ToLower(match[1])
			attrs := match[2]
			width, wok := htmlNumericAttr(attrs, htmlWidthAttr)
			height, hok := htmlNumericAttr(attrs, htmlHeightAttr)
			if !wok || !hok || width <= 0 || height <= 0 {
				continue
			}
			id := firstSubmatch(htmlIDAttr, attrs)
			if snippet != "" && !snippetMentionsSurface(snippet, tag, id) {
				continue
			}
			requirement := RenderedSurfaceRequirement{
				Tag: tag, ID: id, Width: width, Height: height, Path: rel,
			}
			key := requirement.Selector() + "@" + rel
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, requirement)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		return out[i].Selector() < out[j].Selector()
	})
	return out
}

// mutationTextByPath collects the text each mutation outcome named for a path.
// A write carries the whole content; an edit carries the replaced and
// replacement fragments. Shell mutations name no text and fall back to the
// file-level rule.
func mutationTextByPath(turns []Turn) map[string]string {
	out := map[string]string{}
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			if outcome.Refused() || outcome.Result.IsError {
				continue
			}
			mutated := outcome.Result.Mutates || len(outcome.Result.StagedChanges) > 0 ||
				outcome.Result.TransactionOutcome == TransactionApplied
			if !mutated {
				continue
			}
			var text strings.Builder
			for _, key := range []string{"old_string", "new_string", "content", "diff", "patch"} {
				if value, ok := outcome.Args[key].(string); ok && value != "" {
					text.WriteString(value)
					text.WriteByte('\n')
				}
			}
			if text.Len() == 0 {
				continue
			}
			paths := make([]string, 0, len(outcome.Result.AffectedPaths)+1)
			if raw, ok := outcome.Args["path"].(string); ok && strings.TrimSpace(raw) != "" {
				paths = append(paths, raw)
			}
			paths = append(paths, outcome.Result.AffectedPaths...)
			for _, raw := range paths {
				rel := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(raw)), "./")
				if rel == "" {
					continue
				}
				if existing, ok := out[rel]; ok && existing != "" {
					out[rel] = existing + "\n" + text.String()
				} else {
					out[rel] = text.String()
				}
			}
		}
	}
	return out
}

func snippetMentionsSurface(snippet, tag, id string) bool {
	snippet = strings.ToLower(snippet)
	if strings.Contains(snippet, "<"+tag) {
		return true
	}
	if id != "" && strings.Contains(snippet, strings.ToLower(id)) {
		return true
	}
	return false
}

func htmlNumericAttr(attrs string, pattern *regexp.Regexp) (float64, bool) {
	raw := firstSubmatch(pattern, attrs)
	if raw == "" {
		return 0, false
	}
	match := htmlNumericVal.FindStringSubmatch(raw)
	if match == nil {
		return 0, false
	}
	value, err := strconv.ParseFloat(match[1], 64)
	if err != nil {
		return 0, false
	}
	return value, true
}

func firstSubmatch(pattern *regexp.Regexp, value string) string {
	match := pattern.FindStringSubmatch(value)
	if match == nil {
		return ""
	}
	for _, group := range match[1:] {
		if group != "" {
			return strings.TrimSpace(group)
		}
	}
	return ""
}

// selectorMatchesRenderedSurface reports whether a verify check's selector
// observes the rendered element named by requirement. An id is matched as a
// CSS id token; a tag is matched as a type token, never as part of a class
// name ("canvas" does not match ".canvas-wrap").
func selectorMatchesRenderedSurface(selector string, requirement RenderedSurfaceRequirement) bool {
	selector = strings.TrimSpace(selector)
	if selector == "" {
		return false
	}
	if requirement.ID != "" {
		idPattern := regexp.MustCompile(`(?:^|[^A-Za-z0-9_-])#` + regexp.QuoteMeta(requirement.ID) + `(?:$|[^A-Za-z0-9_-])`)
		if idPattern.MatchString(selector) {
			return true
		}
	}
	tagPattern := regexp.MustCompile(`(?i)(?:^|[\s>+~,(])` + regexp.QuoteMeta(requirement.Tag) + `(?:$|[\s>+~.#:[,])`)
	return tagPattern.MatchString(selector)
}

// AssessRenderedSurfaces requires the passing rendered observation to measure
// every changed intrinsic-size rendered element and rejects a stretched or
// horizontally clipped rendering.
func AssessRenderedSurfaces(requirements []RenderedSurfaceRequirement, passing []*LayoutEvidence) string {
	if len(requirements) == 0 || len(passing) == 0 {
		if len(requirements) == 0 {
			return ""
		}
		return fmt.Sprintf("the changed %s has no passing rendered geometry observation; measure its rendered size, aspect, and containment",
			requirements[0].Label())
	}
	for _, requirement := range requirements {
		measured := 0
		for _, layout := range passing {
			if layout == nil {
				continue
			}
			for _, rect := range layout.Rects {
				if !selectorMatchesRenderedSurface(rect.Selector, requirement) {
					continue
				}
				measured++
				if rect.Width <= 0 || rect.Height <= 0 {
					return fmt.Sprintf("the changed %s renders with an empty box (%gx%g) in the passing browser check",
						requirement.Label(), rect.Width, rect.Height)
				}
				if requirement.Height > 0 {
					intrinsic := requirement.Width / requirement.Height
					rendered := rect.Width / rect.Height
					if math.Abs(rendered/intrinsic-1) > 0.02 {
						return fmt.Sprintf(
							"the changed %s renders at %gx%g (ratio %.3f) while its intrinsic dimensions are %gx%g (ratio %.3f); the rendered element is stretched or compressed",
							requirement.Label(), rect.Width, rect.Height, rendered,
							requirement.Width, requirement.Height, intrinsic)
					}
				}
				if viewportWidth := viewportWidthOf(rect.Viewport); viewportWidth > 0 {
					if rect.Left < -1 || rect.Right > viewportWidth+1 {
						return fmt.Sprintf(
							"the changed %s extends past the %gpx viewport in the passing browser check (left %g, right %g); it is cropped horizontally",
							requirement.Label(), viewportWidth, rect.Left, rect.Right)
					}
				}
			}
		}
		if measured == 0 {
			return fmt.Sprintf(
				"the changed %s was not measured by the passing browser check; add a geometry assertion for %s (size, aspect, or containment) so the rendered element is observed",
				requirement.Label(), requirement.Selector())
		}
	}
	return ""
}

// passingLayoutEvidence collects the measured geometry the run observed after
// its last change.
func passingLayoutEvidence(records []verificationRecord) []*LayoutEvidence {
	out := make([]*LayoutEvidence, 0, len(records))
	for _, record := range records {
		if record.evidence != nil && record.evidence.Layout != nil {
			out = append(out, record.evidence.Layout)
		}
	}
	return out
}

// baselineLayoutEvidence collects the measured geometry of pre-change failing
// observations, which bounds a growth or reduction claimed by comparison.
func baselineLayoutEvidence(records []diagnosisRecord, firstMutation int) []*LayoutEvidence {
	out := make([]*LayoutEvidence, 0, len(records))
	for _, record := range records {
		if record.evidence == nil || record.evidence.Layout == nil {
			continue
		}
		if firstMutation >= 0 && record.position >= firstMutation {
			continue
		}
		out = append(out, record.evidence.Layout)
	}
	return out
}

// AssessLayoutOutcomes reports the layout outcomes that the passing rendered
// evidence does not prove. An empty result means each named outcome has a
// measured geometry assertion that establishes it.
func AssessLayoutOutcomes(outcomes []contract.LayoutOutcome, passing, baseline []*LayoutEvidence) string {
	var missing []string
	for _, outcome := range outcomes {
		if LayoutOutcomeSatisfied(outcome, passing, baseline) {
			continue
		}
		requirement := LayoutOutcomeRequirement(outcome)
		if requirement == "" {
			requirement = "a measured rendered observation establishes the requested layout outcome"
		}
		missing = append(missing, "the rendered layout outcome \""+string(outcome)+"\" is not proven: "+requirement)
	}
	return strings.Join(missing, "; ")
}

func viewportWidthOf(viewport string) float64 {
	viewport = strings.TrimSpace(viewport)
	if viewport == "" {
		return 0
	}
	width, _, ok := strings.Cut(viewport, "x")
	if !ok {
		return 0
	}
	value, err := strconv.ParseFloat(strings.TrimSpace(width), 64)
	if err != nil {
		return 0
	}
	return value
}
