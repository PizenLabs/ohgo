package tui

import (
	"strings"
	"testing"
)

// The /info page follows the shared modal contract: two-cell inner padding,
// spaced inset section dividers, and secondary/bold hierarchy for prose,
// commands, and headings.
func TestRenderInfoModalUsesSharedPaddingSpacingAndHierarchy(t *testing.T) {
	useTrueColor(t)
	pal := DarkPalette()
	view := InfoView{Version: "v1.2.3"}
	out := RenderInfoModal(view, pal, 84, 0)
	lines := strings.Split(stripANSI(out), "\n")
	for i, line := range lines[1 : len(lines)-1] {
		if !strings.HasPrefix(line, "│  ") || !strings.HasSuffix(line, "  │") {
			t.Errorf("row %d lacks two-cell inner padding: %q", i+1, line)
		}
	}
	inner := func(line string) string {
		return strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(line, "│"), "│"))
	}
	bodyEnd := len(lines) - 3
	rules := 0
	for i := 1; i < bodyEnd; i++ {
		value := inner(lines[i])
		if value == "" || strings.Trim(value, "─") != "" {
			continue
		}
		rules++
		if inner(lines[i-1]) != "" || inner(lines[i+1]) != "" {
			t.Errorf("section rule at row %d lacks blank space above and below:\n%s", i, strings.Join(lines, "\n"))
		}
	}
	if rules != 2 {
		t.Fatalf("info modal has %d section rules, want Documentation/Changelog/Version spacing:\n%s", rules, stripANSI(out))
	}
	if !strings.Contains(stripANSI(out), "Version") || !strings.Contains(stripANSI(out), "v1.2.3") {
		t.Errorf("version block missing:\n%s", stripANSI(out))
	}
	for _, want := range []string{
		pal.Choice.Bold(true).Render("Quickstart:"),
		pal.Secondary.Render("  1. ohgo doctor            check setup; every failure names its fix"),
		pal.Secondary.Render(padModalLabel("Version", detailFieldLabelWidth)),
	} {
		if !strings.Contains(out, want) {
			t.Errorf("info hierarchy missing %q:\n%s", want, stripANSI(out))
		}
	}
	if !strings.Contains(stripANSI(out), "Esc / q close modal") {
		t.Errorf("info footer lost dismiss hints:\n%s", stripANSI(out))
	}
}
