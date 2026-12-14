package tui

import (
	"strings"
	"testing"
	"time"
)

// A browser call must show the evidence the one-line outcome cannot carry:
// the observed value, the expectation, and a repeated-failure diagnosis. The
// user cannot tell a verified transition from a dispatched click otherwise.
func TestBrowserEvidenceCardShowsObservedState(t *testing.T) {
	pal := forcedPalette()
	start := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	tool := &ToolEntry{
		ID:         "b1",
		Name:       "browser_live",
		Status:     ToolError,
		Invocation: "browser_live assert text_contains #toast",
		Summary:    `ASSERT FAIL text_contains #toast: observed "", expected "hello@jonnymason.dev"`,
		Text:       "ASSERT FAIL text_contains #toast",
		Browser: &BrowserEvidence{
			Operation: "assert",
			URL:       "http://127.0.0.1:8765/index.html",
			Selector:  "#toast",
			Kind:      "text_contains",
			Observed:  "",
			Expected:  "hello@jonnymason.dev",
			Verdict:   "FAIL",
			Repeated:  2,
		},
		StartedAt: start,
		EndedAt:   start.Add(time.Millisecond),
	}
	var sb strings.Builder
	renderTool(&sb, tool, pal, Layout{ContentWidth: 100}, false, false, false)
	out := stripANSI(sb.String())

	for _, want := range []string{
		"browser_live assert text_contains #toast",
		`observed  ""`,
		`expected  "hello@jonnymason.dev"`,
		"repeat",
		"2× unchanged",
		"NOT VERIFIED",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("evidence card missing %q:\n%s", want, out)
		}
	}
}

// A capture is human-review evidence. The card must say the pixels were not
// inspected, so a screenshot can never read as a visual verdict.
func TestBrowserCaptureCardStatesPixelsWereNotInspected(t *testing.T) {
	ev := BrowserEvidenceFrom("browser_live", map[string]any{
		"operation":        "capture",
		"screenshot_path":  "/tmp/shot.png",
		"width":            390,
		"height":           844,
		"pixels_inspected": false,
	})
	lines := strings.Join(browserEvidenceLines(ev, 100), "\n")
	if !strings.Contains(lines, "pixels") || !strings.Contains(lines, "not inspected") {
		t.Fatalf("capture card hid the pixel limitation: %s", lines)
	}
	if !strings.Contains(lines, "390×844") {
		t.Fatalf("capture card lost its dimensions: %s", lines)
	}
}

// A dispatched interaction is not a transition: the card must name the field
// that changed, and say so honestly when nothing did.
func TestBrowserEvidenceCardNamesTheTransition(t *testing.T) {
	before := map[string]any{"text": "Copy email", "value": "", "checked": false, "attributes": map[string]any{"aria-current": "false"}}
	after := map[string]any{"text": "", "value": "", "checked": false, "attributes": map[string]any{"aria-current": "true"}}
	ev := BrowserEvidenceFrom("browser_live", map[string]any{
		"operation": "act", "action": "click", "selector": "#copy-email",
		"before": before, "after": after,
	})
	if ev == nil {
		t.Fatal("act details produced no browser evidence")
	}
	lines := strings.Join(browserEvidenceLines(ev, 100), "\n")
	for _, want := range []string{`text "Copy email" → ""`, `aria-current "false" → "true"`} {
		if !strings.Contains(lines, want) {
			t.Fatalf("transition lines missing %q:\n%s", want, lines)
		}
	}

	unchanged := BrowserEvidenceFrom("browser_live", map[string]any{
		"operation": "act",
		"before":    before,
		"after":     before,
	})
	if got := strings.Join(browserEvidenceLines(unchanged, 100), "\n"); !strings.Contains(got, "no observable change") {
		t.Fatalf("unchanged interaction claimed a transition: %s", got)
	}
}

// A browser row must name what it acted on: "browser_live" alone hides the
// selector and predicate that make the evidence chain readable.
func TestBrowserLiveInvocationNamesItsTarget(t *testing.T) {
	cases := []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"operation": "assert", "kind": "text_contains", "selector": "#toast"}, "browser_live assert text_contains #toast"},
		{map[string]any{"operation": "act", "action": "click", "selector": "#copy-email"}, "browser_live act click #copy-email"},
		{map[string]any{"operation": "open", "url": "http://127.0.0.1:8765/"}, "browser_live open http://127.0.0.1:8765/"},
		{map[string]any{"operation": "observe", "selectors": []any{"#a", "#b"}}, "browser_live observe 2 selector(s)"},
	}
	for _, tc := range cases {
		if got := ToolInvocationForCall("browser_live", tc.args); got != tc.want {
			t.Errorf("invocation = %q, want %q", got, tc.want)
		}
	}
}

// A foreign tool's Details map is not browser evidence: the projection is
// gated by tool name so a coincidental "operation" key cannot render a card.
func TestBrowserEvidenceIgnoresForeignTools(t *testing.T) {
	if ev := BrowserEvidenceFrom("read", map[string]any{"operation": "open", "url": "x"}); ev != nil {
		t.Fatalf("foreign Details became browser evidence: %+v", ev)
	}
	if ev := BrowserEvidenceFrom("browser_live", "not a map"); ev != nil {
		t.Fatalf("non-map Details became browser evidence: %+v", ev)
	}
}
