package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func testURLRow(t *testing.T, pal *Palette, row string) (string, []urlSpan) {
	t.Helper()
	scanner := urlRowScanner{}
	spans := scanner.scan(row, 0)
	got, _ := highlightURLRow(pal.URL, nil, row, -1, spans)
	return got, spans
}

// A single http(s) URL gains the URL style while every other rune stays
// untouched; stripping ANSI must reproduce the input byte-for-byte.
func TestHighlightURLSingleURL(t *testing.T) {
	pal := forcedPalette()
	row := "open https://example.com/a.jpg?s=1 now"
	got, spans := testURLRow(t, pal, row)
	if len(spans) != 1 {
		t.Fatalf("spans = %d, want one", len(spans))
	}
	if got, want := ansi.Strip(got), row; got != want {
		t.Fatalf("stripped text = %q, want %q", got, want)
	}
	if !strings.Contains(got, pal.URL.Render("https://example.com/a.jpg?s=1")) {
		t.Fatalf("URL was not styled: %q", got)
	}
	if !strings.Contains(got, "open ") || !strings.Contains(got, " now") {
		t.Fatalf("surrounding text was lost: %q", got)
	}
}

// Multiple URLs on one row are each styled; plain text between them and
// around them stays unstyled, and unknown text has no spans at all.
func TestHighlightURLMultipleURLsAndNoURL(t *testing.T) {
	pal := forcedPalette()
	row := "compare http://a.test and https://b.test/x?y=2 done"
	got, spans := testURLRow(t, pal, row)
	if len(spans) != 2 {
		t.Fatalf("spans = %d, want two", len(spans))
	}
	if got, want := ansi.Strip(got), row; got != want {
		t.Fatalf("stripped text = %q, want %q", got, want)
	}
	for _, url := range []string{"http://a.test", "https://b.test/x?y=2"} {
		if !strings.Contains(got, pal.URL.Render(url)) {
			t.Fatalf("URL %q was not styled: %q", url, got)
		}
	}

	plain := "no links here, just prose."
	got, spans = testURLRow(t, pal, plain)
	if len(spans) != 0 {
		t.Fatalf("plain text spans = %d, want none", len(spans))
	}
	if got != plain {
		t.Fatalf("plain text changed: %q, want %q", got, plain)
	}
}

// Wrapping punctuation is prose, not part of the URL: quotes, parentheses,
// brackets, commas, and sentence periods must stay outside the styled span.
func TestHighlightURLTrimsWrappingPunctuation(t *testing.T) {
	pal := forcedPalette()
	cases := []struct {
		name string
		row  string
		urls []string
	}{
		{
			name: "markdown link in single quotes",
			row:  "'[https://example.com/a.jpg?s=1](https://example.com/a.jpg?s=1)'",
			urls: []string{"https://example.com/a.jpg?s=1", "https://example.com/a.jpg?s=1"},
		},
		{
			name: "double quoted",
			row:  `see "https://example.com/a" now`,
			urls: []string{"https://example.com/a"},
		},
		{
			name: "parenthesized",
			row:  "see (https://example.com/a) now",
			urls: []string{"https://example.com/a"},
		},
		{
			name: "trailing comma and period",
			row:  "one https://one.test/a, two https://two.test/b.",
			urls: []string{"https://one.test/a", "https://two.test/b"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, spans := testURLRow(t, pal, tc.row)
			if len(spans) != len(tc.urls) {
				t.Fatalf("spans = %d, want %d: %+v", len(spans), len(tc.urls), spans)
			}
			if stripped, want := ansi.Strip(got), tc.row; stripped != want {
				t.Fatalf("stripped text = %q, want %q", stripped, want)
			}
			for _, url := range tc.urls {
				if !strings.Contains(got, pal.URL.Render(url)) {
					t.Fatalf("URL %q was not cleanly styled: %q", url, got)
				}
			}
			// Punctuation around a URL must not inherit the URL style.
			if strings.Contains(got, pal.URL.Render("https://example.com/a.jpg?s=1]")) {
				t.Fatalf("bracket leaked into URL style: %q", got)
			}
			if strings.Contains(got, pal.URL.Render("https://one.test/a,")) ||
				strings.Contains(got, pal.URL.Render("https://two.test/b.")) {
				t.Fatalf("sentence punctuation leaked into URL style: %q", got)
			}
		})
	}
}

// Highlighting is visual only: after a URL's reset, following text returns to
// its original style rather than staying URL-coloured.
func TestHighlightURLResetsSurroundingStyle(t *testing.T) {
	pal := forcedPalette()
	row := "see https://example.com/a now"
	scanner := urlRowScanner{}
	spans := scanner.scan(row, 0)
	got, _ := highlightURLRow(pal.URL, &pal.Assistant, row, -1, spans)
	want := pal.Assistant.Render("see ") +
		pal.URL.Render("https://example.com/a") +
		pal.Assistant.Render(" now")
	if got != want {
		t.Fatalf("styled row = %q, want %q", got, want)
	}
	if stripped := ansi.Strip(got); stripped != row {
		t.Fatalf("stripped text = %q, want %q", stripped, row)
	}
}

// Cursor mapping through injected escapes must preserve the displayed column.
func TestHighlightURLPreservesCursorColumn(t *testing.T) {
	pal := forcedPalette()
	row := "see https://example.com/a now"
	scanner := urlRowScanner{}
	spans := scanner.scan(row, 0)
	got, mapped := highlightURLRow(pal.URL, nil, row, 12, spans)
	before, after := splitRunesAt(got, mapped)
	if gotCol, wantCol := CellWidth(before), CellWidth(row[:12]); gotCol != wantCol {
		t.Fatalf("cursor column = %d, want %d (before=%q after=%q)", gotCol, wantCol, before, after)
	}
}

func splitRunesAt(s string, index int) (before, after string) {
	runes := []rune(s)
	if index < 0 {
		index = 0
	}
	if index > len(runes) {
		index = len(runes)
	}
	return string(runes[:index]), string(runes[index:])
}

// Submitted prompt rows highlight URLs inside the user body without changing
// the raw projection or the attribution layout.
func TestUserPromptHighlightsURLs(t *testing.T) {
	pal := forcedPalette()
	url := "https://example.com/a.jpg?s=1"
	text := "see '" + url + "'."
	lines := userPromptLines(text, "anxng", pal, Layout{ContentWidth: 60})
	if len(lines) != 1 {
		t.Fatalf("prompt rows = %d, want one", len(lines))
	}
	want := pal.User.Render("anxng") + pal.Muted.Render(" › ") +
		pal.Assistant.Render("see '") + pal.URL.Render(url) + pal.Assistant.Render("'.")
	if lines[0] != want {
		t.Fatalf("prompt row = %q, want %q", lines[0], want)
	}
	if got := ansi.Strip(lines[0]); got != "anxng › "+text {
		t.Fatalf("stripped prompt = %q, want %q", got, "anxng › "+text)
	}
}

// A URL hard-wrapped across visual rows stays styled on every row, including
// continuation rows that no longer carry the scheme.
func TestUserPromptHighlightsWrappedURL(t *testing.T) {
	pal := forcedPalette()
	url := "https://example.com/very/long/path/segment?token=abc"
	const width = 20
	lines := userPromptLines(url, "anxng", pal, Layout{ContentWidth: width})
	chunks := WrapToWidth(url, width-CellWidth("anxng › "))
	if len(chunks) < 2 {
		t.Fatalf("expected a wrapped URL, got %d chunks", len(chunks))
	}
	if len(lines) != len(chunks) {
		t.Fatalf("prompt rows = %d, want %d", len(lines), len(chunks))
	}
	indent := strings.Repeat(" ", CellWidth("anxng › "))
	for i, chunk := range chunks {
		var want string
		if i == 0 {
			want = pal.User.Render("anxng") + pal.Muted.Render(" › ") + pal.URL.Render(chunk)
		} else {
			want = indent + pal.URL.Render(chunk)
		}
		if lines[i] != want {
			t.Fatalf("row %d = %q, want %q", i, lines[i], want)
		}
		if stripped := ansi.Strip(lines[i]); i == 0 && stripped != "anxng › "+chunk {
			t.Fatalf("row %d stripped = %q, want %q", i, stripped, "anxng › "+chunk)
		}
		if !strings.HasSuffix(lines[i], sgrReset) {
			t.Fatalf("row %d does not reset cleanly: %q", i, lines[i])
		}
	}
}

// The framed composer highlights URLs in its rendered rows while leaving the
// input buffer and cursor untouched.
func TestComposerHighlightsURLsWithoutMutatingInput(t *testing.T) {
	pal := forcedPalette()
	state := New()
	state.Input = "open https://example.com/a.jpg?s=1 now"
	state.Cursor = len([]rune("open https://example.com/a.jpg?s=1"))
	out := renderComposer(state, pal, Layout{ContentWidth: 80})
	if got, want := strings.ReplaceAll(ansi.Strip(out), "▌", ""), state.Input; !strings.Contains(got, want) {
		t.Fatalf("rendered composer lost raw input:\n got %q\nwant substring %q", got, want)
	}
	if !strings.Contains(out, pal.URL.Render("https://example.com/a.jpg?s=1")) {
		t.Fatalf("composer URL was not styled: %q", out)
	}
	if state.Input != "open https://example.com/a.jpg?s=1 now" || state.Cursor != len([]rune("open https://example.com/a.jpg?s=1")) {
		t.Fatalf("render mutated state: input=%q cursor=%d", state.Input, state.Cursor)
	}
}
