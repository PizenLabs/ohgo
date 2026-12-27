package tui

import (
	"strings"
	"unicode"

	"github.com/charmbracelet/lipgloss"
)

// Display-only URL highlighting.
//
// Prompt input and submitted prompts keep their raw text intact: these helpers
// only decorate the visual rows at render time. Nothing here feeds back into
// the buffer, cursor math, wrapping, history storage, or model payload.

// urlSpan is one highlighted URL as rune offsets [start, end) inside a row.
type urlSpan struct {
	start int
	end   int
}

// urlRowScanner carries URL state across hard-wrapped visual rows so a URL
// split at the right edge keeps its highlight on continuation rows.
type urlRowScanner struct {
	active     bool
	parenDepth int
}

// scan returns the URL spans in one visual row and updates the continuation
// state. wrapWidth is the cell budget the row was wrapped to; a URL can only
// continue onto the next row when this row filled that budget, which avoids
// styling the next word after a naturally wrapped short URL.
func (s *urlRowScanner) scan(row string, wrapWidth int) []urlSpan {
	runes := []rune(row)
	if len(runes) == 0 {
		s.active = false
		s.parenDepth = 0
		return nil
	}
	rowFull := wrapWidth > 0 && CellWidth(row) >= wrapWidth
	var spans []urlSpan
	for i := 0; i < len(runes); {
		if s.active {
			start := i
			end, atRowEnd, depth := scanURLBody(runes, start, s.parenDepth)
			trimmed := trimURLTrailing(runes, start, end)
			if trimmed > start {
				spans = append(spans, urlSpan{start: start, end: trimmed})
			}
			s.active = atRowEnd && rowFull && end > start && trimmed == end
			s.parenDepth = 0
			if s.active {
				s.parenDepth = depth
			}
			if end == start {
				// The continuation stopped on a delimiter or space at this
				// position; consume it as plain text and resume normal scanning.
				s.active = false
				i++
			} else {
				i = end
			}
			continue
		}
		if scheme := urlSchemeAt(runes, i); scheme > 0 {
			bodyStart := i + scheme
			end, atRowEnd, depth := scanURLBody(runes, bodyStart, 0)
			trimmed := trimURLTrailing(runes, i, end)
			if trimmed > bodyStart {
				spans = append(spans, urlSpan{start: i, end: trimmed})
				s.active = atRowEnd && rowFull && trimmed == end
				s.parenDepth = 0
				if s.active {
					s.parenDepth = depth
				}
				i = end
				continue
			}
		}
		i++
	}
	return spans
}

// urlSpansForRows projects URL spans across every visual row of a wrapped
// composer buffer. Scanning all rows keeps continuation state correct for a
// URL that began above the visible scroll window.
func urlSpansForRows(rows []string, wrapWidth int) [][]urlSpan {
	scanner := urlRowScanner{}
	out := make([][]urlSpan, len(rows))
	for i, row := range rows {
		out[i] = scanner.scan(row, wrapWidth)
	}
	return out
}

// urlSchemeAt reports the length of an http:// or https:// scheme starting at
// rune i, or zero. A scheme embedded at the tail of a word is prose, not a URL.
func urlSchemeAt(runes []rune, i int) int {
	if i > 0 && (unicode.IsLetter(runes[i-1]) || unicode.IsDigit(runes[i-1])) {
		return 0
	}
	if hasRunePrefix(runes[i:], "https://") {
		return len("https://")
	}
	if hasRunePrefix(runes[i:], "http://") {
		return len("http://")
	}
	return 0
}

func hasRunePrefix(runes []rune, prefix string) bool {
	if len(runes) < len(prefix) {
		return false
	}
	for i := range len(prefix) {
		if runes[i] != rune(prefix[i]) {
			return false
		}
	}
	return true
}

// scanURLBody consumes a URL body as far as prose delimiters allow. Balanced
// parentheses stay part of the URL, while a closing parenthesis with no opener
// ends it so a surrounding "(https://...)" wrapper is not swallowed.
func scanURLBody(runes []rune, start, depth int) (end int, atRowEnd bool, depthOut int) {
	i := start
	for i < len(runes) {
		r := runes[i]
		switch {
		case r == '(':
			depth++
		case r == ')':
			if depth == 0 {
				return i, false, depth
			}
			depth--
		case urlStopRune(r):
			return i, false, depth
		}
		i++
	}
	return i, true, depth
}

// urlStopRune reports prose characters that terminate a bare URL. ANSI escape
// introducers and other controls stop the scan so styling can never swallow a
// control sequence.
func urlStopRune(r rune) bool {
	if unicode.IsSpace(r) || r < 0x20 || r == 0x7f {
		return true
	}
	switch r {
	case '<', '>', '"', '\'', '`', '[', ']', '{', '}', '|', '\\':
		return true
	}
	return false
}

// trimURLTrailing drops wrapping punctuation that follows a URL in prose, such
// as a sentence period or comma. Quotes, parentheses, and brackets already end
// the body scan; this covers the remaining sentence punctuation.
func trimURLTrailing(runes []rune, start, end int) int {
	for end > start {
		switch runes[end-1] {
		case '.', ',', ';', ':', '!', '?', '*':
			end--
		default:
			return end
		}
	}
	return end
}

// styleAffixes splits a lipgloss style into the prefix and suffix it wraps
// around content, so a styled segment can be written without re-styling the
// rest of the row.
func styleAffixes(style lipgloss.Style) (prefix, suffix string) {
	const sentinel = "\x00"
	before, after, ok := strings.Cut(style.Render(sentinel), sentinel)
	if !ok {
		return "", ""
	}
	return before, after
}

// highlightURLRow renders one visual row with its URL spans styled. When base
// is non-nil, non-URL segments are rendered in base so surrounding text keeps
// its original foreground/background after each URL reset. cursor is a rune
// index into row; the returned cursor is the exact rune index into the
// decorated string, including the escape runes added around spans.
func highlightURLRow(style lipgloss.Style, base *lipgloss.Style, row string, cursor int, spans []urlSpan) (string, int) {
	if row == "" {
		return row, cursor
	}
	if len(spans) == 0 && base == nil {
		return row, cursor
	}
	urlPrefix, urlSuffix := styleAffixes(style)
	var basePrefix, baseSuffix string
	if base != nil {
		basePrefix, baseSuffix = styleAffixes(*base)
	}
	runes := []rune(row)
	var sb strings.Builder
	sb.Grow(len(row) + len(spans)*(len(urlPrefix)+len(urlSuffix)))
	outPos := 0
	outCursor := -1
	writeSegment := func(start, end int, prefix, suffix string) {
		if start >= end {
			return
		}
		prefixRunes := len([]rune(prefix))
		suffixRunes := len([]rune(suffix))
		writeStyled := func(from, to int) {
			if prefix != "" {
				sb.WriteString(prefix)
				outPos += prefixRunes
			}
			for _, r := range runes[from:to] {
				sb.WriteRune(r)
			}
			outPos += to - from
			if suffix != "" {
				sb.WriteString(suffix)
				outPos += suffixRunes
			}
		}
		switch {
		case outCursor < 0 && cursor == start:
			// The cursor sits at the segment boundary, outside its style so
			// the glyph cannot disturb the style's prefix/suffix pairing.
			outCursor = outPos
			writeStyled(start, end)
		case outCursor < 0 && cursor > start && cursor < end:
			// Split the segment around the cursor and reopen the style after
			// it: the cursor glyph ends with its own reset, so without a fresh
			// prefix the remainder of the URL would lose its colour.
			writeStyled(start, cursor)
			outCursor = outPos
			writeStyled(cursor, end)
		default:
			writeStyled(start, end)
		}
	}
	plainStart := 0
	for _, span := range spans {
		if span.start < plainStart || span.end > len(runes) || span.start >= span.end {
			continue
		}
		writeSegment(plainStart, span.start, basePrefix, baseSuffix)
		writeSegment(span.start, span.end, urlPrefix, urlSuffix)
		plainStart = span.end
	}
	writeSegment(plainStart, len(runes), basePrefix, baseSuffix)
	if outCursor < 0 {
		outCursor = outPos
	}
	return sb.String(), outCursor
}
