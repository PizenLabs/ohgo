package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/mattn/go-runewidth"
)

// RenderMarkdown renders assistant text for the transcript.
//
// It covers chat prose — fences, inline code, headers, emphasis, links,
// lists, quotes, rules, tables — without a dependency: a chat transcript
// needs readable structure, not a document engine. Anything unrecognised
// passes through untouched, so exotic markup degrades to plain text rather
// than disappearing.
//
// Width handling lives here, not in the caller: plain (unstyled) text is
// measured and wrapped first, styles applied afterwards, so ANSI sequences
// never inflate the budget and wrapped lines never lose their styling.
// Pass width <= 0 to skip wrapping (tests, unknown terminal size).
func RenderMarkdown(text string, pal *Palette) string {
	return RenderMarkdownWrapped(text, pal, 0)
}

// RenderMarkdownWrapped renders assistant text wrapped to width cells.
//
// Raw model output, parsed content, and rendered output stay distinct: the
// stored Entry keeps the raw text untouched, parsing happens here on every
// render, and only this function's return carries ANSI styling. Persisted
// conversation content is never mutated to fit the terminal.
//
// A trailing incomplete construct (unclosed fence, unclosed emphasis, a
// table cut off mid-stream) renders provisionally — fenced text stays
// code-styled, stray markers stay literal — without corrupting neighbouring
// blocks. Because rendering is a pure function of the accumulated text,
// the final content converges to the same presentation as rendering the
// complete text from scratch regardless of chunk boundaries.
func RenderMarkdownWrapped(text string, pal *Palette, width int) string {
	if pal == nil {
		pal = DarkPalette()
	}
	// Raw ANSI is consumed at the boundary: the renderer owns all styling,
	// so escape sequences in model output are stripped before measurement.
	// This keeps cell widths truthful and guarantees wrapping never splits
	// an escape sequence mid-line. Fenced code keeps its text and
	// whitespace; only the foreign styling goes.
	text = stripANSI(text)
	// Carriage returns never reach the terminal: model output routinely
	// uses CRLF line endings (especially inside fenced code), and a raw
	// \r moves the cursor to the row start, overwriting visible text.
	// Folded exactly like sanitizeBlock does for every other untrusted-text
	// path, so all render boundaries agree on what a line is.
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	// Repair streaming noise before the parser measures or styles anything.
	// The pass is lexical and code-aware: it never touches fenced or inline
	// code, paths, URLs, or identifiers, and the stored text stays untouched.
	text = correctStreamingText(text)
	r := &blockRenderer{pal: pal, width: width}
	return r.render(text)
}

// blockRenderer owns content interpretation for one render call.
type blockRenderer struct {
	pal   *Palette
	width int
	// support enables the $sup overlay hierarchy: entity highlights,
	// trailing-colon section headers, and command pills. Main-chat
	// rendering leaves it false so the transcript never changes.
	support bool
}

// inline parses one line and, in support mode, highlights key entities
// inside plain runs. Styled runs (code, bold, links) keep their own
// meaning: a missed highlight is invisible, a wrong one misleads.
func (r *blockRenderer) inline(text string) []chunk {
	chunks := parseInline(text, r.pal)
	if !r.support {
		return chunks
	}
	return highlightSupportChunks(chunks, r.pal)
}

func (r *blockRenderer) render(text string) string {
	lines := strings.Split(text, "\n")
	var out []string
	i := 0
	for i < len(lines) {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == "":
			out = append(out, "")
			i++
		case isFenceDelimiter(trimmed):
			block, next := r.renderFence(lines, i)
			out = append(out, block...)
			i = next
		case isTableHeader(line, lines, i):
			block, next := r.renderTable(lines, i)
			out = append(out, block...)
			i = next
		case isHR(trimmed):
			out = append(out, r.pal.Muted.Render("─ ─ ─"))
			i++
		case isHeading(trimmed):
			out = append(out, r.renderHeading(trimmed))
			i++
		case isQuote(line):
			out = append(out, r.renderQuote(line))
			i++
		case isListItem(line):
			var items []string
		collect:
			for i < len(lines) {
				switch {
				case isListItem(lines[i]):
					items = append(items, lines[i])
					i++
				case isListContinuation(lines[i]) && !listEndsAt(lines[i], lines, i):
					items = append(items, lines[i])
					i++
				default:
					break collect
				}
			}
			out = append(out, r.renderList(items)...)
		default:
			// Group consecutive plain lines into one paragraph so a
			// soft-wrapped model paragraph reflows as a unit; blank lines
			// and block starts bound it.
			var para []string
			for i < len(lines) {
				t := strings.TrimSpace(lines[i])
				if t == "" || isFenceDelimiter(t) || isTableHeader(lines[i], lines, i) ||
					isHR(t) || isHeading(t) || isQuote(lines[i]) || isListItem(lines[i]) {
					break
				}
				para = append(para, lines[i])
				i++
			}
			out = append(out, r.renderParagraph(para)...)
		}
	}
	// Collapse 3+ blank lines to at most one: models emit ragged spacing.
	out = collapseBlanks(out)
	// No trailing blank: the caller (transcript entry, table cell) owns
	// inter-block spacing, so a trailing newline here would double it and
	// push the viewport off its budget.
	return strings.TrimRight(strings.Join(out, "\n"), "\n")
}

func collapseBlanks(lines []string) []string {
	var out []string
	blanks := 0
	for _, l := range lines {
		if strings.TrimSpace(l) == "" {
			blanks++
			if blanks > 1 {
				continue
			}
			out = append(out, "")
			continue
		}
		blanks = 0
		out = append(out, l)
	}
	return out
}

// wrapWidth reports the usable budget, or 0 for "do not wrap".
func (r *blockRenderer) wrapWidth() int {
	if r.width <= 0 {
		return 0
	}
	return r.width
}

// ---- headings ----

func isHeading(trimmed string) bool {
	level := 0
	for level < len(trimmed) && trimmed[level] == '#' {
		level++
	}
	return level >= 1 && level <= 6 && len(trimmed) > level && trimmed[level] == ' '
}

func (r *blockRenderer) renderHeading(trimmed string) string {
	level := 0
	for level < len(trimmed) && trimmed[level] == '#' {
		level++
	}
	text := strings.TrimSpace(trimmed[level:])
	chunks := r.inline(text)
	// Heading depth is structural, not decoration. The terminal cannot vary
	// type size, so the hierarchy uses the document accent's weight and
	// decoration: h1 is underlined, h2 is the plain accent, h3 drops bold,
	// and h4-h6 recede into muted emphasis. A flat heading style made every
	// section read as the same level.
	outer := headingStyle(r.pal, level)
	// The heading role outranks inline emphasis inside its label: `## **Title**`
	// is a heading first, so its marker spelling never drops the violet heading
	// colour in favour of the inline emphasis role.
	plain := chunksText(chunks)
	if w := r.wrapWidth(); w > 0 && CellWidth(plain) > w {
		wrapped := WrapToWidth(plain, w)
		for i := range wrapped {
			wrapped[i] = outer.Render(wrapped[i])
		}
		return strings.Join(wrapped, "\n")
	}
	return outer.Render(plain)
}

// headingStyle resolves the typographic level for one heading.
func headingStyle(pal *Palette, level int) lipgloss.Style {
	switch {
	case level <= 1:
		return pal.Heading.Underline(true)
	case level == 2:
		return pal.Heading
	case level == 3:
		return pal.Heading.Bold(false)
	case level == 4:
		return pal.Heading.Bold(false).Italic(true)
	case level == 5:
		return pal.Muted.Bold(true)
	default:
		return pal.Muted.Italic(true)
	}
}

// ---- fences ----

// fenceStyle reports the marker character and info string of a fence line.
// CommonMark accepts backticks and tildes; supporting both keeps a valid
// document from rendering its delimiters and body as prose.
func fenceStyle(trimmed string) (marker byte, count int, lang string, ok bool) {
	if trimmed == "" || (trimmed[0] != '`' && trimmed[0] != '~') {
		return 0, 0, "", false
	}
	marker = trimmed[0]
	for count < len(trimmed) && trimmed[count] == marker {
		count++
	}
	if count < 3 {
		return 0, 0, "", false
	}
	return marker, count, strings.TrimSpace(trimmed[count:]), true
}

// isFenceDelimiter reports a fence delimiter, opening or closing.
func isFenceDelimiter(trimmed string) bool {
	_, _, _, ok := fenceStyle(trimmed)
	return ok
}

// isClosingFence reports a delimiter that closes a fence opened with marker.
func isClosingFence(trimmed string, marker byte) bool {
	got, _, lang, ok := fenceStyle(trimmed)
	return ok && got == marker && lang == ""
}

// renderFence consumes one fenced block and returns only its body lines.
//
// Fence markers are syntax, not content. The opening line's language tag is
// metadata for the highlighter; both delimiter rows are dropped, so neither
// the transcript nor a copy projected from it ever carries a backtick fence.
// An unclosed fence still renders its remaining lines as code — provisional
// while streaming, exact when the model never closed it — because dropping
// them would silently lose model output.
func (r *blockRenderer) renderFence(lines []string, start int) ([]string, int) {
	marker, _, lang, _ := fenceStyle(strings.TrimSpace(lines[start]))
	i := start + 1
	var body []string
	for ; i < len(lines); i++ {
		if isClosingFence(strings.TrimSpace(lines[i]), marker) {
			i++
			break
		}
		body = append(body, lines[i])
	}
	normalized := strings.ToLower(strings.TrimSpace(lang))
	if normalized == "diff" || normalized == "patch" || (normalized == "" && looksLikeDiff(body)) {
		return r.renderDiffFence(body), i
	}
	if normalized == "" {
		normalized = inferFenceLang(body)
	}
	var out []string
	for _, line := range body {
		out = append(out, r.renderCodeLine(line, normalized))
	}
	return out, i
}

// looksLikeDiff reports whether a body without a language tag carries the
// structural markers of a unified diff: a hunk header, a git header, or the
// paired file headers. A bare fence of prose or source does not qualify.
func looksLikeDiff(body []string) bool {
	sawMinus, sawPlus := false, false
	for _, raw := range body {
		trimmed := strings.TrimSpace(raw)
		switch {
		case strings.HasPrefix(trimmed, "@@ "), strings.HasPrefix(trimmed, "diff --git "):
			return true
		case strings.HasPrefix(trimmed, "--- "):
			sawMinus = true
		case strings.HasPrefix(trimmed, "+++ "):
			sawPlus = true
		}
	}
	return sawMinus && sawPlus
}

// inferFenceLang gives an untagged fence a highlighter vocabulary when its
// content has an unambiguous language shape. It returns "" when guessing would
// be wrong; the plain code surface stays readable either way.
func inferFenceLang(body []string) string {
	joined := strings.ToLower(strings.Join(body, "\n"))
	switch {
	case strings.Contains(joined, "<!doctype html"), strings.Contains(joined, "<html"), strings.Contains(joined, "</html>"), strings.Contains(joined, "<div "):
		return "html"
	case strings.Contains(joined, "package main"), strings.Contains(joined, "func "):
		return "go"
	case strings.Contains(joined, "function "), strings.Contains(joined, "=>"), strings.Contains(joined, "console.log"), strings.Contains(joined, "document."):
		return "javascript"
	case strings.Contains(joined, "def "), strings.Contains(joined, "import "):
		return "python"
	case strings.Contains(joined, "{") && (strings.Contains(joined, "color:") || strings.Contains(joined, "--")):
		return "css"
	case strings.HasPrefix(strings.TrimSpace(joined), "select "), strings.HasPrefix(strings.TrimSpace(joined), "insert into"):
		return "sql"
	default:
		return ""
	}
}

// renderDiffFence renders a fenced unified diff with the same add/delete row
// tints and syntax layering as a mutation block, without line-number gutters
// the markdown fence never declared.
func (r *blockRenderer) renderDiffFence(body []string) []string {
	view := parseCodeDiff(strings.Join(body, "\n"))
	if len(view.lines) == 0 {
		return nil
	}
	lang := languageForPath(view.path)
	width := r.wrapWidth()
	var out []string
	for _, line := range view.lines {
		switch line.kind {
		case codeDiffHunk:
			text := line.text
			if width > 0 {
				text = TruncateToWidth(text, width)
			}
			out = append(out, r.pal.Cyan.Render(text))
		case codeDiffMeta:
			text := line.text
			if width > 0 {
				text = TruncateToWidth(text, width)
			}
			out = append(out, r.pal.Truncated.Render(text))
		default:
			marker := " "
			switch line.kind {
			case codeDiffAdd:
				marker = "+"
			case codeDiffDelete:
				marker = "-"
			}
			content := expandTabs(marker + line.text)
			if width > 0 {
				content = TruncateToWidth(content, width)
			}
			rowStyle, tokenStyles := codeDiffRowStyles(line.kind, r.pal)
			highlighted := highlightCodeWithStyles(content, lang, tokenStyles)
			if width > 0 {
				if pad := width - CellWidth(content); pad > 0 {
					highlighted += rowStyle.Render(strings.Repeat(" ", pad))
				}
			}
			out = append(out, highlighted)
		}
	}
	return out
}

func (r *blockRenderer) renderCodeLine(line, lang string) string {
	// Tabs become spaces before anything measures them: the styling pass
	// expands them anyway, so measuring the raw line would pad the row for a
	// cell count the terminal never honours and overflow the block width.
	line = expandTabs(line)
	if w := r.wrapWidth(); w > 0 {
		if CellWidth(line) > w {
			// Preserve whitespace: hard-fold the plain text first, then
			// highlight each piece, so ANSI never inflates the budget.
			var folded []string
			for _, piece := range sliceCells(line, w) {
				folded = append(folded, padCode(highlightCode(piece, lang, r.pal), CellWidth(piece), w, r.pal))
			}
			return strings.Join(folded, "\n")
		}
		return padCode(highlightCode(line, lang, r.pal), CellWidth(line), w, r.pal)
	}
	if line == "" {
		return r.pal.Code.Render(" ")
	}
	return highlightCode(line, lang, r.pal)
}

// padCode extends a highlighted code line to the full wrap width with the
// code background, so the block reads as one uniform surface instead of
// patchy per-token backgrounds that end where the text ends. Widths are
// plain cells measured before styling, so ANSI never inflates the budget.
func padCode(styled string, plainWidth, width int, pal *Palette) string {
	if width <= 0 || plainWidth >= width {
		return styled
	}
	return styled + pal.Code.Render(strings.Repeat(" ", width-plainWidth))
}

// knownCodeLangs bounds lexical highlighting to languages with a comment
// and keyword shape the scanner knows. Anything else falls back to the
// plain code block so an exotic label degrades to readable text rather
// than wrong colours.
var knownCodeLangs = map[string]bool{
	"go": true, "python": true, "py": true, "javascript": true, "js": true,
	"typescript": true, "ts": true, "tsx": true, "jsx": true, "java": true,
	"rust": true, "rs": true, "c": true, "h": true, "cpp": true, "cc": true,
	"csharp": true, "cs": true, "ruby": true, "rb": true, "sh": true,
	"bash": true, "zsh": true, "shell": true, "sql": true, "yaml": true,
	"yml": true, "json": true, "html": true, "css": true, "xml": true,
	"toml": true, "dockerfile": true, "makefile": true, "lua": true,
	"kotlin": true, "kt": true, "swift": true, "php": true,
	"md": true, "markdown": true,
}

// hashCommentLangs use "#" for line comments; SQL uses "--"; the rest use
// "//". The comment marker is per language family so a "#" inside Go or a
// "//" inside shell script is never mistaken for a comment.
var hashCommentLangs = map[string]bool{
	"python": true, "py": true, "ruby": true, "rb": true, "sh": true,
	"bash": true, "zsh": true, "shell": true, "yaml": true, "yml": true,
	"toml": true, "dockerfile": true, "makefile": true,
}

// codeKeywords is the shared keyword shape across the known languages:
// control flow, declarations, and module markers. Per-language builtins
// stay plain text — a missed keyword is invisible, a wrong one misleads.
var codeKeywords = map[string]bool{
	"func": true, "return": true, "if": true, "else": true, "elif": true,
	"for": true, "while": true, "import": true, "from": true, "export": true,
	"package": true, "type": true, "struct": true, "interface": true,
	"class": true, "def": true, "fn": true, "let": true, "const": true,
	"var": true, "new": true, "delete": true, "try": true, "catch": true,
	"except": true, "finally": true, "throw": true, "raise": true,
	"switch": true, "case": true, "default": true, "break": true,
	"continue": true, "do": true, "in": true, "of": true, "as": true,
	"is": true, "nil": true, "null": true, "true": true, "false": true,
	"self": true, "this": true, "super": true, "pass": true, "lambda": true,
	"with": true, "yield": true, "await": true, "async": true, "match": true,
	"select": true, "chan": true, "map": true, "range": true, "goto": true,
	"defer": true, "go": true, "fallthrough": true, "enum": true,
	"extends": true, "implements": true, "static": true, "public": true,
	"private": true, "protected": true, "void": true, "int": true,
	"string": true, "bool": true, "SELECT": true, "FROM": true, "WHERE": true,
}

// codeTokenKind classifies one lexical span of a code line.
type codeTokenKind int

const (
	codeTokenPlain codeTokenKind = iota
	codeTokenKeyword
	codeTokenString
	codeTokenComment
	codeTokenNumber
)

// codeToken is a lexical span with its text unchanged.
type codeToken struct {
	text string
	kind codeTokenKind
}

// codeTokenStyles resolves the style for each lexical span. Diff rows use
// their own background-bearing bundle so syntax colour never erases the
// add/delete tint.
type codeTokenStyles struct {
	plain   lipgloss.Style
	keyword lipgloss.Style
	string  lipgloss.Style
	comment lipgloss.Style
	number  lipgloss.Style
}

// scanCodeLine tokenizes one physical line with the comment marker for its
// language. It returns false for an unknown language, so callers can fall back
// to their plain code style rather than inventing colours.
func scanCodeLine(line, lang string) ([]codeToken, bool) {
	lang = strings.ToLower(strings.TrimSpace(lang))
	if lang == "" || !knownCodeLangs[lang] {
		return nil, false
	}
	if lang == "md" || lang == "markdown" {
		// Markdown headings are the one structural token that reads clearly
		// inside a diff row. Prose stays plain: guessing emphasis would tint
		// ordinary words.
		trimmed := strings.TrimLeft(line, " \t")
		if strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, ">") {
			return []codeToken{{text: line, kind: codeTokenKeyword}}, true
		}
	}
	comment := "//"
	if hashCommentLangs[lang] {
		comment = "#"
	} else if lang == "sql" || lang == "lua" {
		comment = "--"
	}
	runes := []rune(line)
	var spans []codeToken
	var plain strings.Builder
	flush := func() {
		if plain.Len() > 0 {
			spans = append(spans, codeToken{text: plain.String(), kind: codeTokenPlain})
			plain.Reset()
		}
	}
	emit := func(text string, kind codeTokenKind) {
		flush()
		spans = append(spans, codeToken{text: text, kind: kind})
	}
	isDigit := func(c rune) bool { return c >= '0' && c <= '9' }
	isWord := func(c rune) bool {
		return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
	}
	i := 0
	for i < len(runes) {
		rest := string(runes[i:])
		// A line comment runs to end of line. It starts a comment only at
		// a word boundary (or line start) so URLs and operators inside
		// code ("http://x", "a//b" in shell paths) stay code-coloured.
		if strings.HasPrefix(rest, comment) && (i == 0 || !isWord(runes[i-1])) {
			flush()
			spans = append(spans, codeToken{text: string(runes[i:]), kind: codeTokenComment})
			break
		}
		switch c := runes[i]; {
		case c == '\'' || c == '"' || c == '`':
			// Strings run to their matching quote; backslash escapes the
			// next rune. An unterminated string colours to end of line.
			j := i + 1
			for j < len(runes) {
				if runes[j] == '\\' && c != '`' {
					j += 2
					continue
				}
				if runes[j] == c {
					j++
					break
				}
				j++
			}
			emit(string(runes[i:j]), codeTokenString)
			i = j
		case isDigit(c) && (i == 0 || !isWord(runes[i-1])):
			j := i + 1
			for j < len(runes) && (isWord(runes[j]) || runes[j] == '.') {
				j++
			}
			emit(string(runes[i:j]), codeTokenNumber)
			i = j
		case (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_':
			j := i + 1
			for j < len(runes) && isWord(runes[j]) {
				j++
			}
			word := string(runes[i:j])
			if codeKeywords[word] {
				emit(word, codeTokenKeyword)
			} else {
				plain.WriteString(word)
			}
			i = j
		default:
			plain.WriteRune(c)
			i++
		}
	}
	flush()
	return spans, true
}

// highlightCodeWithStyles renders a scanned line through an injected style
// bundle. Unknown languages and empty lines keep the caller's plain style, so
// a diff row still carries its background.
func highlightCodeWithStyles(line, lang string, styles codeTokenStyles) string {
	tokens, known := scanCodeLine(line, lang)
	if !known || len(tokens) == 0 {
		return styles.plain.Render(line)
	}
	var sb strings.Builder
	for _, token := range tokens {
		switch token.kind {
		case codeTokenKeyword:
			sb.WriteString(styles.keyword.Render(token.text))
		case codeTokenString:
			sb.WriteString(styles.string.Render(token.text))
		case codeTokenComment:
			sb.WriteString(styles.comment.Render(token.text))
		case codeTokenNumber:
			sb.WriteString(styles.number.Render(token.text))
		default:
			sb.WriteString(styles.plain.Render(token.text))
		}
	}
	return sb.String()
}

// highlightCode colours one physical code line without adding or removing
// cells: the return carries ANSI but strips to the input, and never contains
// a newline, so wrapping done on the plain text stays truthful.
//
// An unterminated string or missing comment close colours to end of line:
// provisional during streaming, convergent when the fence closes.
func highlightCode(line, lang string, pal *Palette) string {
	return highlightCodeWithStyles(line, lang, codeTokenStyles{
		plain:   pal.Code,
		keyword: pal.CodeKeyword,
		string:  pal.CodeString,
		comment: pal.CodeComment,
		number:  pal.CodeNumber,
	})
}

// ---- quotes ----

func isQuote(line string) bool {
	return strings.HasPrefix(strings.TrimSpace(line), ">")
}

func (r *blockRenderer) renderQuote(line string) string {
	trimmed := strings.TrimSpace(line)
	inner := strings.TrimSpace(strings.TrimPrefix(trimmed, ">"))
	// A second ">" nests one level deeper; the prefix grows, text unchanged.
	for strings.HasPrefix(inner, ">") {
		inner = strings.TrimSpace(strings.TrimPrefix(inner, ">"))
	}
	chunks := r.inline(inner)
	if w := r.wrapWidth(); w > 0 {
		wrapped := wrapChunks(chunks, w, "│ ", "│ ", nil)
		for i, wl := range wrapped {
			wrapped[i] = r.pal.Quote.Render(wl)
		}
		return strings.Join(wrapped, "\n")
	}
	return r.pal.Quote.Render("│ " + applyChunksPlain(chunks))
}

// ---- lists ----

// listMarker splits a line into its indent, marker, and body. It reports
// ok=false for non-list lines.
func listMarker(line string) (indent, marker, body string, ordered bool, ok bool) {
	trimmed := strings.TrimLeft(line, " \t")
	lead := line[:len(line)-len(trimmed)]
	// Tabs count as two cells for nesting depth.
	indent = strings.ReplaceAll(lead, "\t", "  ")
	switch {
	case strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ") || strings.HasPrefix(trimmed, "+ "):
		return indent, strings.TrimSpace(trimmed[:1]), strings.TrimSpace(trimmed[2:]), false, true
	default:
		dot := strings.Index(trimmed, ".")
		paren := strings.Index(trimmed, ")")
		sep := dot
		if sep < 0 || (paren >= 0 && paren < sep) {
			sep = paren
		}
		if sep <= 0 || !strings.HasPrefix(trimmed[sep:], string(trimmed[sep])+" ") {
			return "", "", "", false, false
		}
		for _, ch := range trimmed[:sep] {
			if ch < '0' || ch > '9' {
				return "", "", "", false, false
			}
		}
		return indent, strings.TrimSpace(trimmed[:sep+1]), strings.TrimSpace(trimmed[sep+2:]), true, true
	}
}

func isListItem(line string) bool {
	_, _, _, _, ok := listMarker(line)
	return ok
}

// isListContinuation keeps indented plain lines with their list item so a
// wrapped model bullet ("  continued text") does not become a paragraph.
func isListContinuation(line string) bool {
	if strings.TrimSpace(line) == "" {
		return false
	}
	_, _, _, _, ok := listMarker(line)
	if ok {
		return false
	}
	return strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")
}

// listEndsAt reports whether an indented line begins a new block rather than
// continuing the current list item.
//
// A fence, heading, rule, quote, or table stays its own block even when it is
// indented under a bullet. Treating it as item prose printed the fence
// delimiters and swallowed the code body; the model uses this shape whenever
// it puts a code example under a list item.
func listEndsAt(line string, lines []string, i int) bool {
	trimmed := strings.TrimSpace(line)
	return isFenceDelimiter(trimmed) ||
		isHeading(trimmed) || isHR(trimmed) ||
		isQuote(line) || isTableHeader(line, lines, i)
}

func (r *blockRenderer) renderList(items []string) []string {
	// Continuation lines belong to the previous item's body. Joining before
	// wrapping is what lets the whole item hang-align as one block: appending
	// to an already-rendered line would bypass both wrapping and inline
	// styling, so a long continuation reached the terminal as one oversized
	// row and lost its code spans.
	type listItem struct {
		indent  string
		marker  string
		body    string
		ordered bool
	}
	var parsed []listItem
	var orphan []string
	for _, item := range items {
		indent, marker, body, ordered, ok := listMarker(item)
		if !ok {
			if len(parsed) > 0 {
				parsed[len(parsed)-1].body = joinListContinuation(parsed[len(parsed)-1].body, item)
			} else {
				orphan = append(orphan, item)
			}
			continue
		}
		parsed = append(parsed, listItem{indent: indent, marker: marker, body: body, ordered: ordered})
	}

	var out []string
	if len(orphan) > 0 {
		out = append(out, r.renderParagraph(orphan)...)
	}
	for _, item := range parsed {
		markerText := "•"
		if item.ordered {
			markerText = item.marker
		}
		var bullet string
		if item.ordered {
			bullet = r.pal.Bullet.Render(item.marker)
		} else {
			bullet = r.pal.Bullet.Render("•")
		}
		chunks := bodyChunks(r.inline(item.body), r.pal)
		if w := r.wrapWidth(); w > 0 {
			cont := item.indent + "  "
			if item.ordered {
				cont = item.indent + strings.Repeat(" ", CellWidth(item.marker)+1)
			}
			// The first-line prefix must be exactly as wide as the bullet
			// that replaces it. An ordered marker is not always one cell
			// ("10."), and a short placeholder would let the rebuilt first
			// row grow past the wrap budget by the difference.
			first := item.indent + markerText + " "
			wrapped := wrapChunks(chunks, w, first, cont, nil)
			for i, wl := range wrapped {
				if i == 0 {
					inner := strings.TrimPrefix(wl, first)
					wrapped[i] = item.indent + bullet + " " + inner
				}
			}
			out = append(out, wrapped...)
			continue
		}
		out = append(out, item.indent+bullet+" "+applyChunksPlain(chunks))
	}
	return out
}

// joinListContinuation folds one wrapped source line back into its item body.
func joinListContinuation(body, continuation string) string {
	continuation = strings.TrimSpace(continuation)
	switch {
	case continuation == "":
		return body
	case body == "":
		return continuation
	default:
		return body + " " + continuation
	}
}

// ---- paragraphs ----

func (r *blockRenderer) renderParagraph(src []string) []string {
	text := strings.Join(src, " ")
	text = strings.TrimSpace(text)
	if text == "" {
		return []string{""}
	}
	chunks := r.inline(text)
	if r.support && isSupportSectionHeader(text) {
		chunks = boldPlainChunks(chunks, r.pal)
	}
	chunks = bodyChunks(chunks, r.pal)
	if w := r.wrapWidth(); w > 0 {
		return wrapChunks(chunks, w, "", "", nil)
	}
	return []string{applyChunksPlain(chunks)}
}

// isHR reports a horizontal rule line.
func isHR(trimmed string) bool {
	return trimmed == "---" || trimmed == "***" || trimmed == "___"
}

// ---- tables ----

// isTableHeader reports a pipe header line followed by a delimiter row.
func isTableHeader(line string, lines []string, i int) bool {
	if !strings.Contains(line, "|") {
		return false
	}
	if i+1 >= len(lines) {
		return false
	}
	return isDelimiterRow(lines[i+1])
}

func isDelimiterRow(line string) bool {
	t := strings.TrimSpace(line)
	t = strings.Trim(t, "|")
	if t == "" {
		return false
	}
	for _, cell := range strings.Split(t, "|") {
		c := strings.TrimSpace(cell)
		if len(c) < 3 && strings.Trim(c, ":-") != "" {
			return false
		}
		if c == "" {
			return false
		}
		for _, ch := range c {
			if ch != '-' && ch != ':' {
				return false
			}
		}
		if !strings.Contains(c, "-") {
			return false
		}
	}
	return true
}

func splitRow(line string) []string {
	t := strings.TrimSpace(line)
	t = strings.TrimPrefix(t, "|")
	// A trailing pipe is the border marker only when unescaped: `b\|`
	// ends a cell with a literal pipe, not the row.
	if strings.HasSuffix(t, "|") && !isEscapedPipe(t, len(t)-1) {
		t = t[:len(t)-1]
	}
	var cells []string
	var cur strings.Builder
	escaped := false
	for _, r := range t {
		switch {
		case escaped:
			// GFM backslash escapes: `\|` and `\\` collapse, anything
			// else keeps the backslash, matching the inline parser,
			// which assigns it no meaning.
			if r != '|' && r != '\\' {
				cur.WriteRune('\\')
			}
			cur.WriteRune(r)
			escaped = false
		case r == '\\':
			escaped = true
		case r == '|':
			cells = append(cells, strings.TrimSpace(cur.String()))
			cur.Reset()
		default:
			cur.WriteRune(r)
		}
	}
	if escaped {
		cur.WriteRune('\\')
	}
	return append(cells, strings.TrimSpace(cur.String()))
}

// isEscapedPipe reports whether the byte at pos is escaped by an odd run of
// preceding backslashes. Pipes and backslashes are ASCII, so byte indexing
// is safe here.
func isEscapedPipe(s string, pos int) bool {
	n := 0
	for i := pos - 1; i >= 0 && s[i] == '\\'; i-- {
		n++
	}
	return n%2 == 1
}

// colAlign is a table column's horizontal alignment, read from the
// delimiter row (`:---` left, `:--:` center, `---:` right, `---` left).
type colAlign int

const (
	alignLeft colAlign = iota
	alignCenter
	alignRight
)

// parseAligns reads one alignment per delimiter cell. The delimiter row is
// already validated to hold only dashes and colons, so anything unlisted
// here is left-aligned by default, never an error.
func parseAligns(delimiter string) []colAlign {
	cells := splitRow(delimiter)
	aligns := make([]colAlign, len(cells))
	for i, cell := range cells {
		c := strings.TrimSpace(cell)
		left, right := strings.HasPrefix(c, ":"), strings.HasSuffix(c, ":")
		switch {
		case left && right:
			aligns[i] = alignCenter
		case right:
			aligns[i] = alignRight
		default:
			aligns[i] = alignLeft
		}
	}
	return aligns
}

func (r *blockRenderer) renderTable(lines []string, start int) ([]string, int) {
	header := splitRow(lines[start])
	aligns := parseAligns(lines[start+1])
	ncols := len(header)
	for len(aligns) < ncols {
		aligns = append(aligns, alignLeft)
	}
	var rows [][]string
	i := start + 2 // skip delimiter
	for ; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "" || !strings.Contains(lines[i], "|") {
			break
		}
		row := splitRow(lines[i])
		// Ragged rows pad/truncate to the header width rather than
		// corrupting the grid.
		for len(row) < ncols {
			row = append(row, "")
		}
		rows = append(rows, row[:ncols])
	}
	width := r.wrapWidth()
	if width <= 0 {
		width = 80
	}
	// Natural widths from display (unstyled) text.
	natural := make([]int, ncols)
	all := append([][]string{header}, rows...)
	for _, row := range all {
		for c, cell := range row {
			if w := CellWidth(stripInline(cell, r.pal)); w > natural[c] {
				natural[c] = w
			}
		}
	}
	overhead := 3*ncols + 1 // "│ a │ b │"
	avail := width - overhead
	const minCol = 4
	if avail < ncols*minCol {
		return r.renderTableStacked(header, rows), i
	}
	colW := append([]int(nil), natural...)
	for sum(colW) > avail {
		// Shrink the widest column above the minimum.
		best, bestW := -1, minCol
		for c, w := range colW {
			if w > bestW {
				best, bestW = c, w
			}
		}
		if best < 0 {
			break
		}
		colW[best]--
	}
	var out []string
	out = append(out, r.pal.Muted.Render(tableBorder("┌", "┬", "┐", colW)))
	emit := func(cells []string, isHeader bool) {
		wrapped := make([][]string, ncols)
		height := 1
		for c, cell := range cells {
			chunks := r.inline(cell)
			if isHeader {
				chunks = headingChunks(chunks, r.pal)
			} else {
				chunks = bodyChunks(chunks, r.pal)
			}
			lines := wrapChunks(chunks, colW[c], "", "", nil)
			wrapped[c] = lines
			if len(lines) > height {
				height = len(lines)
			}
		}
		for row := 0; row < height; row++ {
			var sb strings.Builder
			sb.WriteString(r.pal.Muted.Render("│ "))
			for c := 0; c < ncols; c++ {
				text := ""
				if row < len(wrapped[c]) {
					text = wrapped[c][row]
				}
				padded := padCellAlign(text, colW[c], aligns[c])
				sb.WriteString(padded)
				if c < ncols-1 {
					sb.WriteString(r.pal.Muted.Render(" │ "))
				}
			}
			sb.WriteString(r.pal.Muted.Render(" │"))
			out = append(out, sb.String())
		}
	}
	emit(header, true)
	out = append(out, r.pal.Muted.Render(tableBorder("├", "┼", "┤", colW)))
	for _, row := range rows {
		emit(row, false)
	}
	out = append(out, r.pal.Muted.Render(tableBorder("└", "┴", "┘", colW)))
	return out, i
}

// tableBorder draws one solid horizontal rule for the table grid: the edge
// pair joined by one "─" run per column (cell width plus its two padding
// spaces). Corners and tees stay in the set so the grid reads as one box.
func tableBorder(left, mid, right string, colW []int) string {
	var sb strings.Builder
	sb.WriteString(left)
	for c, w := range colW {
		sb.WriteString(strings.Repeat("─", w+2))
		if c < len(colW)-1 {
			sb.WriteString(mid)
		}
	}
	sb.WriteString(right)
	return sb.String()
}

// renderTableStacked is the narrow-terminal fallback: each row becomes
// "header: value" lines so nothing overflows and no grid corrupts.
func (r *blockRenderer) renderTableStacked(header []string, rows [][]string) []string {
	var out []string
	for _, row := range rows {
		for c, cell := range row {
			label := ""
			if c < len(header) {
				label = strings.TrimSpace(stripInline(header[c], r.pal))
			}
			chunks := bodyChunks(parseInline(strings.TrimSpace(cell), r.pal), r.pal)
			text := applyChunksPlain(chunks)
			var line string
			if label != "" {
				line = r.pal.Strong.Render(label+": ") + text
			} else {
				line = r.pal.Bullet.Render("•") + " " + text
			}
			if w := r.wrapWidth(); w > 0 {
				out = append(out, WrapToWidth(stripANSI(line), w)...)
			} else {
				out = append(out, line)
			}
		}
		out = append(out, "")
	}
	if len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return out
}

// stripANSI removes escape sequences for measurement and the narrow-table
// fallback, where styled text must reflow as plain cells.
func stripANSI(s string) string {
	return ansi.Strip(s)
}

func sum(vals []int) int {
	total := 0
	for _, v := range vals {
		total += v
	}
	return total
}

// padCellAlign pads styled text to exactly width cells without touching its
// ANSI sequences: CellWidth measures display cells, and padding is spaces,
// so styling never leaks into neighbouring columns. Centering puts odd
// slack on the right.
func padCellAlign(s string, width int, align colAlign) string {
	w := CellWidth(s)
	if w >= width {
		return s
	}
	gap := width - w
	switch align {
	case alignRight:
		return strings.Repeat(" ", gap) + s
	case alignCenter:
		left := gap / 2
		return strings.Repeat(" ", left) + s + strings.Repeat(" ", gap-left)
	default:
		return s + strings.Repeat(" ", gap)
	}
}

// ---- inline ----

// chunk is one display run with a single style. A nil style is plain text.
// Chunks let wrapping measure display cells first and apply ANSI after,
// so styling never inflates the budget and links never split mid-markup.
type chunk struct {
	text  string
	style *lipgloss.Style
}

func styledChunk(text string, style lipgloss.Style) chunk {
	s := style
	return chunk{text: text, style: &s}
}

// parseInline scans one line rune-wise: code spans, bold, italics, links.
// An unclosed marker renders literally, so stray asterisks and partial
// streaming delimiters survive intact and converge when closed.
func parseInline(text string, pal *Palette) []chunk {
	runes := []rune(text)
	var out []chunk
	var plain strings.Builder
	flush := func() {
		if plain.Len() > 0 {
			out = append(out, chunk{text: plain.String()})
			plain.Reset()
		}
	}
	i := 0
	for i < len(runes) {
		switch {
		case runes[i] == '`':
			end := indexRune(runes[i+1:], '`')
			if end < 0 {
				plain.WriteRune(runes[i])
				i++
				continue
			}
			flush()
			out = append(out, styledChunk(string(runes[i+1:i+1+end]), pal.InlineCode))
			i += end + 2
		case runes[i] == '[':
			if link, rest, ok := parseLink(runes[i:], pal); ok {
				flush()
				out = append(out, link...)
				i = len(runes) - len(rest)
				continue
			}
			plain.WriteRune(runes[i])
			i++
		case i+1 < len(runes) && runes[i] == '*' && runes[i+1] == '*':
			end := indexDouble(runes[i+2:])
			if end < 0 {
				plain.WriteString(string(runes[i:]))
				i = len(runes)
				continue
			}
			flush()
			out = append(out, styledChunk(string(runes[i+2:i+2+end]), pal.Strong))
			i += end + 4
		case runes[i] == '*' || runes[i] == '_':
			marker := runes[i]
			end := indexRune(runes[i+1:], marker)
			if end < 0 {
				plain.WriteRune(runes[i])
				i++
				continue
			}
			// A single "*" inside a word (2*3) is math, not emphasis.
			if marker == '*' && i > 0 && i+1+end < len(runes) &&
				isWordRune(runes[i-1]) && isWordRune(runes[i+1+end]) {
				plain.WriteRune(runes[i])
				i++
				continue
			}
			flush()
			out = append(out, styledChunk(string(runes[i+1:i+1+end]), pal.Italic))
			i += end + 2
		default:
			plain.WriteRune(runes[i])
			i++
		}
	}
	flush()
	return out
}

// parseLink parses "[text](url)" at the head of runes, returning the display
// chunks and the unconsumed tail. The text keeps emphasis; the URL follows
// in muted parens so no bracket or paren leaks into completed output.
func parseLink(runes []rune, pal *Palette) ([]chunk, []rune, bool) {
	close := indexRune(runes[1:], ']')
	if close < 0 {
		return nil, runes, false
	}
	after := iPlus(runes, 1+close+1)
	if len(after) < 2 || after[0] != '(' {
		return nil, runes, false
	}
	end := indexRune(after[1:], ')')
	if end < 0 {
		return nil, runes, false
	}
	label := string(runes[1 : 1+close])
	url := strings.TrimSpace(string(after[1 : 1+end]))
	// A URL never contains a raw space: one means the brackets were prose
	// (e.g. "[see] (notes)"), not a link, so the markup stays literal.
	if strings.TrimSpace(label) == "" || url == "" || strings.Contains(url, " ") || strings.Contains(url, "\n") {
		return nil, runes, false
	}
	inner := parseInline(label, pal)
	// Re-style inner emphasis as-is; plain label text stays plain.
	out := append([]chunk(nil), inner...)
	out = append(out, styledChunk(" ("+url+")", pal.Muted))
	return out, after[1+end+1:], true
}

func iPlus(runes []rune, i int) []rune {
	if i >= len(runes) {
		return nil
	}
	return runes[i:]
}

func isWordRune(r rune) bool {
	return r == '_' || ('a' <= r && r <= 'z') || ('A' <= r && r <= 'Z') || ('0' <= r && r <= '9')
}

func indexRune(hay []rune, needle rune) int {
	for i, r := range hay {
		if r == needle {
			return i
		}
	}
	return -1
}

func indexDouble(hay []rune) int {
	for i := 0; i+1 < len(hay); i++ {
		if hay[i] == '*' && hay[i+1] == '*' {
			return i
		}
	}
	return -1
}

// bodyChunks gives every unstyled run the body role. Prose is rendered
// outside a wrapping Assistant style, so without this a paragraph would fall
// back to the terminal's own foreground instead of the calibrated TextPrimary
// pair. Explicit runs (code, emphasis, links) keep their own meaning.
func bodyChunks(chunks []chunk, pal *Palette) []chunk {
	return stylePlainChunks(chunks, pal.Assistant)
}

// headingChunks is bodyChunks for structural labels: headings, table headers,
// and section prefixes that must read as document structure, not emphasis.
func headingChunks(chunks []chunk, pal *Palette) []chunk {
	return stylePlainChunks(chunks, pal.Heading)
}

// stylePlainChunks assigns one role to every unstyled run. Explicit runs keep
// their own meaning.
func stylePlainChunks(chunks []chunk, style lipgloss.Style) []chunk {
	out := make([]chunk, 0, len(chunks))
	for _, c := range chunks {
		if c.style == nil {
			out = append(out, styledChunk(c.text, style))
			continue
		}
		out = append(out, c)
	}
	return out
}

// applyChunksPlain renders chunks with ANSI styling.
func applyChunksPlain(chunks []chunk) string {
	var sb strings.Builder
	for _, c := range chunks {
		if c.style != nil {
			sb.WriteString(c.style.Render(c.text))
		} else {
			sb.WriteString(c.text)
		}
	}
	return sb.String()
}

// chunksText returns the display text of parsed inline chunks with markup
// markers removed and no ANSI styling applied.
func chunksText(chunks []chunk) string {
	var sb strings.Builder
	for _, c := range chunks {
		sb.WriteString(c.text)
	}
	return sb.String()
}

// stripInline returns the display text of a cell without ANSI styling.
func stripInline(text string, pal *Palette) string {
	var sb strings.Builder
	for _, c := range parseInline(text, pal) {
		sb.WriteString(c.text)
	}
	return sb.String()
}

// styledRune is one display rune tagged with its chunk index (-1 plain).
// Integer tags group runs without comparing lipgloss styles, which hold
// funcs and do not compare.
type styledRune struct {
	r     rune
	chunk int
}

// wrapChunks folds display text to width cells, preserving hanging indent.
//
// first is the indent of the first line, cont of continuations. Styles are
// applied per wrapped line, so measurement stays on plain cells and ANSI
// never crosses a line boundary split mid-sequence.
func wrapChunks(chunks []chunk, width int, first, cont string, _ *Palette) []string {
	var flat []styledRune
	for ci, c := range chunks {
		tag := ci
		if c.style == nil {
			tag = -1
		}
		for _, r := range c.text {
			flat = append(flat, styledRune{r: r, chunk: tag})
		}
	}
	styles := map[int]*lipgloss.Style{}
	for ci, c := range chunks {
		if c.style != nil {
			s := c.style
			styles[ci] = s
		}
	}
	paint := func(rs []styledRune) string {
		var sb strings.Builder
		i := 0
		for i < len(rs) {
			j := i + 1
			for j < len(rs) && rs[j].chunk == rs[i].chunk {
				j++
			}
			var text strings.Builder
			for _, v := range rs[i:j] {
				text.WriteRune(v.r)
			}
			if st, ok := styles[rs[i].chunk]; ok {
				sb.WriteString(st.Render(text.String()))
			} else {
				sb.WriteString(text.String())
			}
			i = j
		}
		return sb.String()
	}
	if width <= 0 {
		return []string{paint(flat)}
	}
	firstW := CellWidth(first)
	contW := CellWidth(cont)
	// Split into words on spaces; spaces become break opportunities and
	// are re-emitted singly (list/paragraph spacing is single-space by
	// construction after TrimSpace/Join).
	var words [][]styledRune
	var cur []styledRune
	for _, rs := range flat {
		if rs.r == ' ' || rs.r == '\t' {
			if len(cur) > 0 {
				words = append(words, cur)
				cur = nil
			}
			continue
		}
		cur = append(cur, rs)
	}
	if len(cur) > 0 {
		words = append(words, cur)
	}
	if len(words) == 0 {
		return []string{first}
	}
	var out []string
	var line []styledRune
	lineW := 0
	indent := first
	indentW := firstW
	flush := func() {
		out = append(out, indent+paint(line))
		line = nil
		lineW = 0
		indent = cont
		indentW = contW
	}
	for _, word := range words {
		ww := styledWidth(word)
		avail := width - indentW
		if avail < 1 {
			avail = 1
		}
		if ww > avail {
			// Hard-fold an overlong run (URL, hash, CJK without spaces).
			if len(line) > 0 {
				flush()
				avail = width - indentW
			}
			for _, piece := range foldStyled(word, avail) {
				if styledWidth(piece)+lineW > avail && len(line) > 0 {
					flush()
					avail = width - indentW
				}
				if len(line) > 0 {
					line = append(line, styledRune{r: ' ', chunk: -1})
					lineW++
				}
				line = append(line, piece...)
				lineW += styledWidth(piece)
				if lineW >= avail {
					flush()
				}
			}
			continue
		}
		need := ww
		if len(line) > 0 {
			need++ // the space
		}
		if lineW+need > avail {
			flush()
		}
		if len(line) > 0 {
			line = append(line, styledRune{r: ' ', chunk: -1})
			lineW++
		}
		line = append(line, word...)
		lineW += ww
	}
	if len(line) > 0 || len(out) == 0 {
		out = append(out, indent+paint(line))
	}
	return out
}

func styledWidth(rs []styledRune) int {
	w := 0
	for _, v := range rs {
		if v.r == '\n' {
			continue
		}
		rw := runewidth.RuneWidth(v.r)
		if rw < 0 {
			rw = 0
		}
		w += rw
	}
	return w
}

// foldStyled hard-folds a word into width-cell pieces, keeping combining
// marks (zero-width) attached to their base.
func foldStyled(word []styledRune, width int) [][]styledRune {
	if width < 1 {
		width = 1
	}
	var pieces [][]styledRune
	var cur []styledRune
	w := 0
	for _, v := range word {
		rw := runewidth.RuneWidth(v.r)
		if rw == 0 {
			cur = append(cur, v)
			continue
		}
		if w+rw > width && len(cur) > 0 {
			pieces = append(pieces, cur)
			cur = nil
			w = 0
		}
		cur = append(cur, v)
		w += rw
	}
	if len(cur) > 0 {
		pieces = append(pieces, cur)
	}
	return pieces
}
