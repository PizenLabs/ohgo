package tui

import (
	"fmt"
	"strconv"
	"strings"

	diffview "github.com/PizenLabs/ohgo/internal/tui/diff"
	"github.com/charmbracelet/lipgloss"
)

// Expanded code diff rendering.
//
// A mutation tool already carries the canonical unified diff in ToolEntry.Diff.
// The collapsed block stays compact; expanding it replaces the raw result text
// with this projection. The parser is the existing diff inspector's, so line
// numbers, sanitization, and hunk boundaries are shared rather than
// re-implemented in the transcript.

// codeDiffKind is the visual role of one rendered diff row.
type codeDiffKind int

const (
	codeDiffContext codeDiffKind = iota
	codeDiffAdd
	codeDiffDelete
	codeDiffHunk
	codeDiffMeta
)

// codeDiffLine is one rendered row of an expanded diff.
type codeDiffLine struct {
	kind   codeDiffKind
	number int
	text   string
}

// codeDiffView is the parsed projection of one mutation diff.
type codeDiffView struct {
	path  string
	lines []codeDiffLine
	add   int
	del   int
}

// parseCodeDiff reads a unified diff (with or without file headers) into the
// rows the transcript can render. Raw +/- hunks are accepted as a fallback so
// an approval preview that begins directly with changed rows still gets the
// standard semantics.
func parseCodeDiff(text string) codeDiffView {
	text = sanitizeBlock(text)
	if sections := splitDiffSections(text); len(sections) > 1 {
		// A shell edit can change several files in one call. The formal parser
		// sees only hunks, so without the section name a reader cannot tell
		// which file a row belongs to. Render one labeled block per file and
		// keep the aggregate counts.
		view := codeDiffView{path: sections[0].path}
		for _, section := range sections {
			parsed := parseCodeDiff(section.body)
			view.lines = append(view.lines, codeDiffLine{kind: codeDiffMeta, text: section.path})
			view.lines = append(view.lines, parsed.lines...)
			view.add += parsed.add
			view.del += parsed.del
		}
		return view
	}
	view := codeDiffView{path: diffPathFromHeader(text)}
	if hunks, err := diffview.ParseUnifiedString(text); err == nil && len(hunks) > 0 {
		for _, hunk := range hunks {
			view.lines = append(view.lines, codeDiffLine{kind: codeDiffHunk, text: hunk.Header})
			for _, line := range hunk.Lines {
				switch line.Type {
				case diffview.LineAddition:
					view.add++
					view.lines = append(view.lines, codeDiffLine{kind: codeDiffAdd, number: line.NewLineNum, text: line.Content})
				case diffview.LineDeletion:
					view.del++
					view.lines = append(view.lines, codeDiffLine{kind: codeDiffDelete, number: line.OldLineNum, text: line.Content})
				case diffview.LineMeta:
					view.lines = append(view.lines, codeDiffLine{kind: codeDiffMeta, text: line.Content})
				default:
					view.lines = append(view.lines, codeDiffLine{kind: codeDiffContext, number: line.NewLineNum, text: line.Content})
				}
			}
		}
		// A preview may carry changed rows before its first hunk header (the
		// approval fixture does). The formal parser ignores everything before
		// @@, so fall through to the raw reader when no changed rows survived.
		if view.add != 0 || view.del != 0 || !hasRawDiffChanges(text) {
			return view
		}
		view = codeDiffView{path: view.path}
	}

	// Fallback for a preview that is a diff body without a parsable hunk
	// header, or for a short raw diff supplied directly by a caller.
	for _, raw := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
		line := sanitizeInline(raw)
		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == "":
			continue
		case strings.HasPrefix(trimmed, "diff --git"), strings.HasPrefix(trimmed, "index "),
			strings.HasPrefix(trimmed, "+++"), strings.HasPrefix(trimmed, "---"):
			continue
		case strings.HasPrefix(trimmed, "@@"):
			view.lines = append(view.lines, codeDiffLine{kind: codeDiffHunk, text: trimmed})
		case strings.HasPrefix(line, "+"):
			view.add++
			view.lines = append(view.lines, codeDiffLine{kind: codeDiffAdd, text: strings.TrimPrefix(line, "+")})
		case strings.HasPrefix(line, "-"):
			view.del++
			view.lines = append(view.lines, codeDiffLine{kind: codeDiffDelete, text: strings.TrimPrefix(line, "-")})
		case strings.HasPrefix(line, "\\"):
			view.lines = append(view.lines, codeDiffLine{kind: codeDiffMeta, text: trimmed})
		default:
			view.lines = append(view.lines, codeDiffLine{kind: codeDiffContext, text: strings.TrimPrefix(line, " ")})
		}
	}
	return view
}

// hasRawDiffChanges reports whether a text carries +/- body rows outside the
// formal file headers. It lets the fallback reader recover a preview whose
// hunk header is out of order while keeping the parser authoritative for a
// well-formed unified diff.
func hasRawDiffChanges(text string) bool {
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimRight(raw, "\r")
		if strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "---") {
			continue
		}
		if strings.HasPrefix(line, "+") || strings.HasPrefix(line, "-") {
			return true
		}
	}
	return false
}

// diffSection is one file section of a multi-file unified diff.
type diffSection struct {
	path string
	body string
}

// splitDiffSections splits a canonical multi-file diff at its `diff --git`
// headers. A diff with fewer than two sections is returned whole, so the
// ordinary parse path is unchanged.
func splitDiffSections(text string) []diffSection {
	if strings.Count(text, "diff --git ") < 1 {
		return nil
	}
	lines := strings.SplitAfter(text, "\n")
	var sections []diffSection
	path := ""
	var body strings.Builder
	flush := func() {
		if body.Len() == 0 {
			return
		}
		sections = append(sections, diffSection{path: path, body: body.String()})
		body.Reset()
	}
	for _, line := range lines {
		trimmed := strings.TrimRight(line, "\r\n")
		if strings.HasPrefix(trimmed, "diff --git ") {
			flush()
			path = diffPathFromGitHeader(trimmed)
			continue
		}
		body.WriteString(line)
	}
	flush()
	return sections
}

// diffPathFromGitHeader reads the target path from a `diff --git a/x b/x`
// line. The b/ side is the post-change path, which is what the reader needs.
func diffPathFromGitHeader(line string) string {
	fields := strings.Fields(line)
	if len(fields) >= 4 {
		return strings.TrimPrefix(fields[3], "b/")
	}
	return ""
}

// diffPathFromHeader extracts the target path from a unified diff header when
// one is present. The tool's structured path wins at the call site; this is a
// fallback for raw previews and copies.
func diffPathFromHeader(text string) string {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "+++ ") {
			path := strings.TrimSpace(strings.TrimPrefix(line, "+++ "))
			if path == "/dev/null" {
				continue
			}
			path = strings.TrimPrefix(path, "b/")
			path = strings.TrimPrefix(path, "a/")
			if tab := strings.IndexByte(path, '\t'); tab >= 0 {
				path = path[:tab]
			}
			return path
		}
	}
	return ""
}

// languageForPath maps a path to the highlighter's language vocabulary. The
// mapping is deliberately path-based: an extension is data, not a model claim.
func languageForPath(path string) string {
	base := strings.ToLower(strings.TrimSpace(path))
	if i := strings.LastIndexAny(base, `/\`); i >= 0 {
		base = base[i+1:]
	}
	switch base {
	case "dockerfile":
		return "dockerfile"
	case "makefile", "gnumakefile":
		return "makefile"
	}
	ext := ""
	if i := strings.LastIndexByte(base, '.'); i >= 0 && i+1 < len(base) {
		ext = base[i+1:]
	}
	switch ext {
	case "go":
		return "go"
	case "md", "markdown":
		return "markdown"
	case "py":
		return "python"
	case "js", "mjs", "cjs":
		return "javascript"
	case "ts", "mts", "cts":
		return "typescript"
	case "tsx":
		return "tsx"
	case "jsx":
		return "jsx"
	case "rs":
		return "rust"
	case "rb":
		return "ruby"
	case "sh", "bash", "zsh":
		return "sh"
	case "yml":
		return "yaml"
	case "json", "toml", "yaml", "html", "css", "xml", "sql", "lua", "php", "swift", "kt", "java", "c", "h", "cc", "cpp", "cs":
		return ext
	}
	return ""
}

// diffPathForTool resolves the header path. Structured evidence wins; a
// path-shaped token in the invocation is the fallback, never a guess from the
// model's prose.
func diffPathForTool(tool *ToolEntry) string {
	if tool == nil {
		return ""
	}
	if path := strings.TrimSpace(tool.Path); path != "" {
		return path
	}
	fields := strings.Fields(toolInvocation(tool))
	for _, field := range fields[1:] {
		candidate := strings.Trim(field, `"'()[]{}:,;`)
		if strings.ContainsAny(candidate, "/\\") || strings.Contains(candidate, ".") {
			return candidate
		}
	}
	return ""
}

// renderExpandedCodeDiff renders one expanded mutation block at the caller's
// row indent. It reports false when there is no usable diff, so the caller
// keeps the ordinary bounded body.
//
// The indent is an explicit input because a standalone block and a telemetry
// tree node have different gutters. Budgeting the diff against the four-space
// standalone gutter and then re-prefixing the finished rows shifted every row
// one cell past the column width, so the outer clamp truncated the already
// styled text and stripped its tints. Width and prefix are therefore decided
// here, once, before any ANSI is emitted.
func renderExpandedCodeDiff(sb *strings.Builder, tool *ToolEntry, pal *Palette, layout Layout, indent string) bool {
	if tool == nil || strings.TrimSpace(tool.Diff) == "" {
		return false
	}
	// Bound the parse for a pathological generated diff. The header still
	// reports the rows actually parsed; the truncation marker makes the cut
	// visible rather than silently claiming a complete change set.
	diffText, _ := TruncateForDisplay(tool.Diff, 64*1024)
	view := parseCodeDiff(diffText)
	if len(view.lines) == 0 {
		return false
	}
	path := diffPathForTool(tool)
	if path == "" && view.path != "" {
		path = view.path
	}
	if path == "" {
		path = "diff"
	}
	width := textWidth(layout)
	if width <= 0 {
		width = 80
	}
	if indent == "" {
		indent = "    "
	}
	sb.WriteString(renderCodeDiffHeader(path, view.add, view.del, tool.Operation, width, indent, pal) + "\n")
	renderCodeDiffRows(sb, view, path, pal, layout, indent, maxToolLines(layout))
	return true
}

// renderCodeDiffRows draws one parsed diff body at the caller's indent. The
// edit tool and the agent-tx preview share this projection so hunks, line
// numbers, syntax tinting, and truncation are identical in both surfaces.
func renderCodeDiffRows(sb *strings.Builder, view codeDiffView, path string, pal *Palette, layout Layout, indent string, limit int) {
	if sb == nil || len(view.lines) == 0 {
		return
	}
	width := textWidth(layout)
	if width <= 0 {
		width = 80
	}
	if indent == "" {
		indent = "    "
	}
	inner := width - CellWidth(indent)
	if inner < 8 {
		inner = 8
	}
	if limit <= 0 {
		limit = maxToolLines(layout)
	}
	gutter := 2
	for _, line := range view.lines {
		if line.number > 0 {
			if n := len(strconv.Itoa(line.number)); n > gutter {
				gutter = n
			}
		}
	}
	shown := 0
	for _, line := range view.lines {
		if shown >= limit {
			sb.WriteString(indent + pal.Truncated.Render("… [diff truncated]") + "\n")
			break
		}
		switch line.kind {
		case codeDiffHunk:
			sb.WriteString(indent + pal.Cyan.Render(TruncateToWidth(line.text, inner)) + "\n")
		case codeDiffMeta:
			sb.WriteString(indent + pal.Truncated.Render(TruncateToWidth(line.text, inner)) + "\n")
		default:
			sb.WriteString(renderCodeDiffRow(line, gutter, inner, languageForPath(path), indent, pal) + "\n")
		}
		shown++
	}
}

// renderCodeDiffHeader draws the compact identity row: operation, truncated
// path, change metrics, and the exact key that collapses the block.
func renderCodeDiffHeader(path string, add, del int, operation string, width int, indent string, pal *Palette) string {
	return renderCodeDiffHeaderWithHint(path, add, del, operation, width, indent, pal, "ctrl+o to collapse")
}

// renderCodeDiffHeaderWithHint is the shared identity row. An empty hint
// leaves the collapse affordance off, which the agent-tx preview needs because
// its child block is not an independent edit block.
func renderCodeDiffHeaderWithHint(path string, add, del int, operation string, width int, indent string, pal *Palette, hint string) string {
	label := diffOperationLabel(operation)
	metrics := fmt.Sprintf("[+%d, -%d]", add, del)
	prefix := indent + "● " + label + " ("
	close := ")"
	suffix := "  " + metrics
	trailer := ""
	if hint != "" {
		trailer = "  ·  " + hint
	}
	budget := width - CellWidth(prefix) - CellWidth(close) - CellWidth(suffix) - CellWidth(trailer)
	if hint != "" && budget < 8 {
		hint = "^o collapse"
		trailer = "  ·  " + hint
		budget = width - CellWidth(prefix) - CellWidth(close) - CellWidth(suffix) - CellWidth(trailer)
	}
	if budget < 4 {
		// Very narrow: preserve the operation and path identity, and let the
		// whole row truncate at the end rather than drawing past the column.
		trailer = ""
		budget = width - CellWidth(prefix) - CellWidth(close) - CellWidth(suffix)
	}
	if budget < 1 {
		budget = 1
	}
	path = sanitizeInline(path)
	if CellWidth(path) > budget {
		// The block is expanded, so the complete mutation target is the
		// content the user asked for. Keep the identity/metrics row and put
		// the whole path on its own wrapped rows rather than middle-cutting
		// it; the collapsed badge already showed the abbreviated form.
		head := indent + "● " + label + " " + suffix + trailer
		if width > 0 && CellWidth(head) > width {
			head = TruncateToWidth(head, width)
		}
		var out strings.Builder
		out.WriteString(head)
		pathIndent := indent + "  "
		pathWidth := width - CellWidth(pathIndent)
		if pathWidth < 1 {
			pathWidth = 1
		}
		for _, part := range WrapToWidth(path, pathWidth) {
			out.WriteString("\n")
			out.WriteString(pathIndent + pal.Cyan.Render(part))
		}
		return out.String()
	}
	line := prefix + path + close + suffix
	if trailer != "" {
		line += trailer
	}
	if width > 0 && CellWidth(line) > width {
		return pal.Muted.Render(TruncateToWidth(line, width))
	}
	// Style after the plain budget is fixed, so ANSI can never move the
	// metrics or the collapse hint off the row.
	return indent + pal.ToolDone.Render("●") + " " + pal.Status.Render(label) + " " +
		pal.Muted.Render("(") + pal.Cyan.Render(path) + pal.Muted.Render(")") +
		"  " + pal.Muted.Render("[") + pal.ToolDone.Render("+") + pal.Status.Render(strconv.Itoa(add)) +
		", " + pal.ToolError.Render("-") + pal.Status.Render(strconv.Itoa(del)) +
		pal.Muted.Render("]") + trailingDiffHint(trailer, pal)
}

// trailingDiffHint styles the already-budgeted hint suffix without altering
// its cells. The brackets around the metrics are added here because the
// budgeted suffix deliberately carries the plain form.
func trailingDiffHint(trailer string, pal *Palette) string {
	if trailer == "" {
		return ""
	}
	if strings.Contains(trailer, "ctrl+o to collapse") {
		return "  ·  " + pal.Muted.Render("ctrl+o ") + pal.Bold.Render("to collapse")
	}
	return "  ·  " + pal.Muted.Render(strings.TrimPrefix(trailer, "  ·  "))
}

// diffOperationLabel gives the header a readable action word while preserving
// an unknown operation verbatim.
func diffOperationLabel(operation string) string {
	switch strings.ToUpper(strings.TrimSpace(operation)) {
	case "CREATE":
		return "Create"
	case "MODIFY", "UPDATE", "":
		return "Update"
	case "DELETE":
		return "Delete"
	default:
		return sanitizeInline(strings.TrimSpace(operation))
	}
}

// codeDiffRowStyles resolves the row style and syntax token styles for one
// diff row. Add and delete rows carry their tint background under syntax
// colour; context rows stay dim. Both the tool diff renderer and markdown
// diff fences use this one definition.
func codeDiffRowStyles(kind codeDiffKind, pal *Palette) (lipgloss.Style, codeTokenStyles) {
	rowStyle := pal.DiffContext
	tokenStyles := codeTokenStyles{
		plain:   pal.DiffContext,
		keyword: pal.DiffContext,
		string:  pal.DiffContext,
		comment: pal.DiffContext,
		number:  pal.DiffContext,
	}
	if kind == codeDiffAdd || kind == codeDiffDelete {
		bg := pal.DiffAddBG
		base := pal.DiffAdd
		if kind == codeDiffDelete {
			bg = pal.DiffDeleteBG
			base = pal.DiffDelete
		}
		rowStyle = lipgloss.NewStyle().Foreground(base.GetForeground()).Background(bg)
		tokenStyles = codeTokenStyles{
			plain:   rowStyle,
			keyword: lipgloss.NewStyle().Foreground(pal.CodeKeyword.GetForeground()).Background(bg).Bold(true),
			string:  lipgloss.NewStyle().Foreground(pal.CodeString.GetForeground()).Background(bg),
			comment: lipgloss.NewStyle().Foreground(pal.CodeComment.GetForeground()).Background(bg).Italic(true),
			number:  lipgloss.NewStyle().Foreground(pal.CodeNumber.GetForeground()).Background(bg),
		}
	}
	return rowStyle, tokenStyles
}

// renderCodeDiffRow draws one add, delete, or context row. The tint spans the
// full column, and syntax colour is layered over the same background so the
// row still reads as one stripe.
func renderCodeDiffRow(line codeDiffLine, gutter, inner int, lang string, indent string, pal *Palette) string {
	mark := " "
	kind := line.kind
	switch kind {
	case codeDiffAdd:
		mark = "+"
	case codeDiffDelete:
		mark = "-"
	}
	number := ""
	if line.number > 0 {
		number = strconv.Itoa(line.number)
	}
	if pad := gutter - len(number); pad > 0 {
		number = strings.Repeat(" ", pad) + number
	}
	lead := number + " " + mark + " "
	contentBudget := inner - CellWidth(lead)
	if contentBudget < 1 {
		contentBudget = 1
	}
	content := TruncateToWidth(line.text, contentBudget)
	rowStyle, tokenStyles := codeDiffRowStyles(kind, pal)
	highlighted := highlightCodeWithStyles(content, lang, tokenStyles)
	pad := inner - CellWidth(lead) - CellWidth(content)
	if pad < 0 {
		pad = 0
	}
	return indent + rowStyle.Render(lead) + highlighted + rowStyle.Render(strings.Repeat(" ", pad))
}
