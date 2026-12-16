package tui

import (
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

// Deterministic UX projection for task presentation.
//
// The runtime task payload (TaskProjection.Objective and TaskItem.Label) stays
// complete: planning, execution, verification gates, and audit logs keep the
// raw text. The sidebar and compact chrome show a deterministic single-line
// summary instead, derived here without model calls, I/O, or latency. Expanded
// inspection renders the original runtime text, never the summary.
const (
	// taskSummaryMaxCells bounds the projected title independently of the
	// sidebar width, so a wide terminal cannot dump a whole paragraph into a
	// list row.
	taskSummaryMaxCells = 72
	// todoSummaryMaxCells behaves the same way for one todo label.
	todoSummaryMaxCells = 72
)

// Summary returns the compact, deterministic UX label for the full objective.
//
// It extracts the first meaningful heading or sentence, strips markdown
// markers, normalizes whitespace, and bounds the result with a word-boundary
// ellipsis. The receiver is not mutated: Objective remains the runtime text.
func (p TaskProjection) Summary() string {
	return summarizeTaskText(p.Objective, taskSummaryMaxCells, false)
}

// Summary returns the compact, deterministic UX label for the full todo text.
//
// A todo's trailing parenthetical detail is the part most likely to turn a
// plan row into a paragraph, so the default projection drops it while keeping
// every other descriptive clause. Label remains the full runtime text for
// expanded inspection and execution.
func (i TaskItem) Summary() string {
	return summarizeTaskText(i.Label, todoSummaryMaxCells, true)
}

// summarizeTaskText builds one clean line from a possibly multi-paragraph
// markdown payload. It prefers the first meaningful line, strips list, quote,
// checkbox, and heading markers, then keeps the first sentence. The result is
// lower-noise than the runtime string and stable for identical input.
func summarizeTaskText(text string, maxCells int, trimParenthetical bool) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	text = ansi.Strip(sanitizeBlock(text))
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || isMarkdownRule(line) || isMarkdownFence(line) {
			continue
		}
		line = stripLineMarkdown(line)
		line = stripInlineMarkdown(line)
		line = strings.Join(strings.Fields(line), " ")
		if line == "" {
			continue
		}
		line = firstSentence(line)
		if trimParenthetical {
			line = trimTrailingParenthetical(line)
		}
		if maxCells > 0 {
			line = truncateWordsToWidth(line, maxCells)
		}
		return line
	}
	return ""
}

// isMarkdownFence reports a fenced code delimiter line, which is structural
// noise rather than content for a one-line summary.
func isMarkdownFence(line string) bool {
	trimmed := strings.TrimSpace(line)
	return strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~")
}

// isMarkdownRule reports horizontal rules and setext underlines: lines made
// only of markdown punctuation that would otherwise become a "summary".
func isMarkdownRule(line string) bool {
	trimmed := strings.TrimSpace(line)
	if len(trimmed) < 3 {
		return false
	}
	onlyRule := true
	hasDash := false
	for _, r := range trimmed {
		switch r {
		case '-', '=', '*', '_':
			if r == '-' {
				hasDash = true
			}
		case ' ', '\t', '|', ':':
			if r == ':' {
				onlyRule = false
			}
		default:
			onlyRule = false
		}
		if !onlyRule {
			return false
		}
	}
	return onlyRule && (hasDash || strings.Trim(trimmed, "=*_ ") == "")
}

// stripLineMarkdown removes block-level markers at the start of a line:
// blockquotes, ATX headings, bullets, task checkboxes, and numbered lists.
func stripLineMarkdown(line string) string {
	for {
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, ">"):
			line = strings.TrimSpace(trimmed[1:])
		case strings.HasPrefix(trimmed, "#"):
			i := 0
			for i < len(trimmed) && trimmed[i] == '#' {
				i++
			}
			if i == len(trimmed) {
				return ""
			}
			if trimmed[i] == ' ' || trimmed[i] == '\t' {
				line = strings.TrimSpace(trimmed[i:])
			} else {
				line = trimmed
			}
		case len(trimmed) >= 2 && (trimmed[0] == '-' || trimmed[0] == '+' || trimmed[0] == '*') &&
			(trimmed[1] == ' ' || trimmed[1] == '\t'):
			line = strings.TrimSpace(trimmed[2:])
		case strings.HasPrefix(trimmed, "[ ] "), strings.HasPrefix(trimmed, "[x] "), strings.HasPrefix(trimmed, "[X] "):
			line = strings.TrimSpace(trimmed[4:])
		default:
			if n := numberedListMarker(trimmed); n > 0 {
				line = strings.TrimSpace(trimmed[n:])
			} else {
				return trimmed
			}
		}
	}
}

// numberedListMarker returns the byte length of a leading "1." / "1)" list
// marker including its following space, or zero when the line is not one.
func numberedListMarker(line string) int {
	i := 0
	for i < len(line) && line[i] >= '0' && line[i] <= '9' {
		i++
	}
	if i == 0 || i >= len(line) || (line[i] != '.' && line[i] != ')') {
		return 0
	}
	if i+1 < len(line) && line[i+1] != ' ' && line[i+1] != '\t' {
		return 0
	}
	return i + 1
}

// stripInlineMarkdown removes common inline emphasis, code ticks, and link
// syntax without touching identifiers or plain punctuation.
func stripInlineMarkdown(line string) string {
	line = replaceMarkdownLinks(line)
	for _, marker := range []string{"**", "__", "~~", "`"} {
		line = strings.ReplaceAll(line, marker, "")
	}
	line = strings.TrimSpace(line)
	for len(line) >= 2 {
		first, last := line[0], line[len(line)-1]
		if (first == '*' && last == '*') || (first == '_' && last == '_') {
			line = strings.TrimSpace(line[1 : len(line)-1])
			continue
		}
		break
	}
	return line
}

// replaceMarkdownLinks rewrites [label](url) and ![alt](url) to their visible
// label. Malformed links are left intact rather than guessed at.
func replaceMarkdownLinks(line string) string {
	for {
		start := strings.IndexByte(line, '[')
		if start < 0 {
			return line
		}
		if start > 0 && line[start-1] == '!' {
			start--
		}
		closeLabel := strings.IndexByte(line[start:], ']')
		if closeLabel < 0 {
			return line
		}
		closeLabel += start
		if closeLabel+1 >= len(line) || line[closeLabel+1] != '(' {
			return line
		}
		closeURL := strings.IndexByte(line[closeLabel+2:], ')')
		if closeURL < 0 {
			return line
		}
		closeURL += closeLabel + 2
		labelStart := start
		if line[labelStart] == '!' {
			labelStart++
		}
		label := line[labelStart+1 : closeLabel]
		line = line[:start] + label + line[closeURL+1:]
	}
}

// firstSentence trims a single line at its first sentence boundary when more
// prose follows. Dotted abbreviations such as "e.g." stay intact.
func firstSentence(line string) string {
	runes := []rune(line)
	for i := 0; i+1 < len(runes); i++ {
		if runes[i] != '.' && runes[i] != '!' && runes[i] != '?' {
			continue
		}
		if runes[i+1] != ' ' && runes[i+1] != '\t' {
			continue
		}
		if runes[i] == '.' && i > 0 {
			j := i - 1
			for j >= 0 && !unicode.IsSpace(runes[j]) {
				j--
			}
			word := string(runes[j+1 : i])
			if strings.Contains(word, ".") {
				continue
			}
		}
		candidate := strings.TrimSpace(string(runes[:i+1]))
		if candidate != "" {
			return candidate
		}
	}
	return line
}

// trimTrailingParenthetical drops one trailing "(...)" detail clause so a
// verbose todo reads as the action, not its elaboration. Substantive text must
// survive before the parenthesis.
func trimTrailingParenthetical(line string) string {
	if !strings.HasSuffix(line, ")") {
		return line
	}
	if idx := strings.LastIndex(line, " ("); idx > 0 {
		prefix := strings.TrimSpace(line[:idx])
		if prefix != "" {
			return prefix
		}
	}
	return line
}

// truncateWordsToWidth cuts a single-line string to width cells, backing off
// to a word boundary when one is available and appending an ellipsis. When a
// single unbroken token fills the budget it hard-cuts on a cell boundary, as
// the fallback. The result never exceeds width cells.
func truncateWordsToWidth(s string, width int) string {
	if width <= 0 {
		return ""
	}
	if CellWidth(s) <= width {
		return s
	}
	if width == 1 {
		return "…"
	}
	prefix := CellPrefix(ansi.Strip(s), width-1)
	if prefix == "" {
		return "…"
	}
	if idx := strings.LastIndexAny(prefix, " \t"); idx > 0 {
		if cut := strings.TrimRight(prefix[:idx], " \t"); cut != "" {
			prefix = cut
		}
	}
	return strings.TrimRight(prefix, " \t") + "…"
}
