package tui

import (
	"fmt"
	"strings"
)

// BrowserEvidence is the presentation projection of one browser_live result.
//
// It is derived only from the structured Details a trusted tool published. The
// model-facing Text remains the canonical evidence record, so a resumed
// transcript that lost Details shows less, never a different verdict. The
// projection exists because a live verification loop otherwise reads as a
// sequence of unrelated one-line tool results: the state transition, the
// observed value, and the capture file are the evidence a reviewer needs on
// screen.
type BrowserEvidence struct {
	Operation string
	URL       string
	Title     string
	Action    string
	Selector  string
	Kind      string
	Observed  string
	Expected  string
	Verdict   string
	// Modality names what the assertion observed: "interaction" after a
	// dispatched act, otherwise "state".
	Modality string
	// PixelsInspected is false for every capture: the tool reads bytes, not
	// pixels, and the card must say so.
	PixelsInspected bool
	// Transition is the before→after delta an act observed, or "no observable
	// change" when dispatch left the element's facts identical.
	Transition string
	Path       string
	Width      int
	Height     int
	Bytes      int
	Elements   int
	// Repeated is the identical-failure count the tool reported. One means the
	// first occurrence and stays off the card.
	Repeated int
}

// BrowserEvidenceFrom projects one tool result's Details. It returns nil for
// any tool other than browser_live and for a result that carried no structured
// browser payload, so a foreign Details map can never render as evidence.
func BrowserEvidenceFrom(tool string, details any) *BrowserEvidence {
	if tool != "browser_live" {
		return nil
	}
	m, ok := details.(map[string]any)
	if !ok {
		return nil
	}
	ev := &BrowserEvidence{
		Operation: detailText(m, "operation"),
		URL:       detailText(m, "url"),
		Title:     detailText(m, "title"),
		Action:    detailText(m, "action"),
		Selector:  detailText(m, "selector"),
		Kind:      detailText(m, "kind"),
		Observed:  detailText(m, "observed"),
		Expected:  detailText(m, "expected"),
		Verdict:   detailText(m, "verdict"),
		Modality:  detailText(m, "modality"),
		Path:      detailText(m, "screenshot_path"),
		Width:     detailNumber(m, "width"),
		Height:    detailNumber(m, "height"),
		Bytes:     detailNumber(m, "bytes"),
		Elements:  detailNumber(m, "element_count"),
		Repeated:  detailNumber(m, "repeat"),
	}
	if ev.Operation == "" {
		return nil
	}
	if ev.Operation == "act" {
		ev.Transition = browserStateTransition(detailMap(m, "before"), detailMap(m, "after"))
	}
	if ev.Operation == "capture" {
		ev.PixelsInspected, _ = m["pixels_inspected"].(bool)
	}
	return ev
}

// browserEvidenceLines renders the compact evidence card rows below a
// standalone browser call. Rows are ordered by review value: what changed,
// what was expected, and where the page is. The caller supplies the width
// budget and owns the indent.
func browserEvidenceLines(ev *BrowserEvidence, budget int) []string {
	if ev == nil || budget < 8 {
		return nil
	}
	var lines []string
	add := func(label, value string) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		lines = append(lines, fmt.Sprintf("%-9s %s", label, value))
	}
	switch ev.Operation {
	case "open":
		add("title", ev.Title)
	case "observe":
		if ev.Elements > 0 {
			add("elements", fmt.Sprintf("%d observed", ev.Elements))
		}
	case "act":
		add("state", ev.Transition)
	case "assert":
		add("url", ev.URL)
		add("observed", quoteValue(ev.Observed))
		add("expected", quoteValue(ev.Expected))
		add("verdict", browserVerdictLabel(ev))
		if ev.Repeated > 1 {
			add("repeat", fmt.Sprintf("%d× unchanged · change the hypothesis, not the request", ev.Repeated))
		}
	case "capture":
		add("file", ev.Path)
		if ev.Width > 0 && ev.Height > 0 {
			add("view", fmt.Sprintf("%d×%d px", ev.Width, ev.Height))
		}
		if !ev.PixelsInspected {
			add("pixels", "not inspected · human-review evidence")
		}
	}
	for i, line := range lines {
		lines[i] = TruncateToWidth(line, budget)
	}
	return lines
}

// browserVerdictLabel states exactly what one assertion established. A state
// assertion after an interaction is the stronger claim; a failing assertion
// established neither, so it says so rather than omitting the verdict row.
func browserVerdictLabel(ev *BrowserEvidence) string {
	if ev == nil {
		return ""
	}
	switch ev.Verdict {
	case "PASS":
		if ev.Modality == "interaction" {
			return "INTERACTION_VERIFIED"
		}
		return "BEHAVIOR_VERIFIED"
	case "FAIL":
		return "NOT VERIFIED"
	}
	return ""
}

// browserOutcomeLabel is the one-line verdict the card's rows elaborate. It
// returns empty for an operation whose ordinary outcome is already the whole
// compact fact (open's URL, observe's URL), so nothing is said twice.
func browserOutcomeLabel(ev *BrowserEvidence) string {
	if ev == nil {
		return ""
	}
	switch ev.Operation {
	case "assert":
		if ev.Verdict != "" {
			return "ASSERT " + ev.Verdict
		}
		return "assert"
	case "act":
		return "dispatched · assert to verify"
	case "capture":
		return "screenshot captured"
	}
	return ""
}

// browserStateTransition describes which observed fields an interaction
// changed. It compares only facts the provider returns, so "no observable
// change" is a statement about the element, not about the application.
func browserStateTransition(before, after map[string]any) string {
	if before == nil || after == nil {
		return "state not observed"
	}
	var changed []string
	for _, field := range []string{"text", "value"} {
		from, to := detailText(before, field), detailText(after, field)
		if from != to {
			changed = append(changed, fmt.Sprintf("%s %s → %s", field, quoteValue(from), quoteValue(to)))
		}
	}
	for _, field := range []string{"checked", "disabled"} {
		from, to := detailBool(before, field), detailBool(after, field)
		if from != to {
			changed = append(changed, fmt.Sprintf("%s %t → %t", field, from, to))
		}
	}
	from, to := detailNestedText(before, "attributes", "aria-current"), detailNestedText(after, "attributes", "aria-current")
	if from != to {
		changed = append(changed, fmt.Sprintf("aria-current %s → %s", quoteValue(from), quoteValue(to)))
	}
	if len(changed) == 0 {
		return "no observable change"
	}
	return strings.Join(changed, " · ")
}

// quoteValue renders an empty observation visibly instead of leaving a blank
// column: observed "" is the distinction a failing assertion is making.
func quoteValue(value string) string {
	if value == "" {
		return `""`
	}
	return fmt.Sprintf("%q", value)
}

func detailText(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	value, _ := m[key].(string)
	return strings.TrimSpace(value)
}

func detailNumber(m map[string]any, key string) int {
	if m == nil {
		return 0
	}
	switch value := m[key].(type) {
	case int:
		return value
	case int64:
		return int(value)
	case float64:
		return int(value)
	}
	return 0
}

func detailBool(m map[string]any, key string) bool {
	if m == nil {
		return false
	}
	value, _ := m[key].(bool)
	return value
}

func detailMap(m map[string]any, key string) map[string]any {
	if m == nil {
		return nil
	}
	value, _ := m[key].(map[string]any)
	return value
}

func detailNestedText(m map[string]any, key, nested string) string {
	return detailText(detailMap(m, key), nested)
}
