package tui

// Tool-script syntax highlighting.
//
// A bash tool result is "$ <command>\n\n<stdout>". When the model writes a file
// through a heredoc (cat > index.html << 'HTML', python3 - <<'PY'), the source
// lives inside the command text and the tool has no structured diff. The body
// renderer used to print that text raw, so code and heredocs lost the syntax
// colour every other code surface has. This scanner tracks heredoc state
// across lines and applies the shared lexical highlighter to the body.

import (
	"regexp"
	"strings"
)

// toolHeredocPattern matches "<<TAG", "<<-TAG", "<< 'TAG'", and "<<\"TAG\"".
var toolHeredocPattern = regexp.MustCompile(`<<(-)?\s*(?:'([^']+)'|"([^"]+)"|\\?([A-Za-z_][A-Za-z0-9_]*))`)

// toolRedirectPattern matches an output redirect target, used to infer the
// destination language before falling back to the heredoc tag.
var toolRedirectPattern = regexp.MustCompile(`(?:^|[\s;|&])(?:1?>>?|2>>?)\s*("[^"]+"|'[^']+'|[^\s;|&]+)`)

// toolLineKind is the rendering role of one source line in a tool script.
type toolLineKind int

const (
	toolLinePlain toolLineKind = iota
	toolLineCommand
	toolLineHeredoc
	toolLineTerminator
)

// toolHighlightState carries heredoc context across lines of one tool script.
type toolHighlightState struct {
	script      bool
	started     bool
	inCommand   bool
	inHeredoc   bool
	terminator  string
	allowTabs   bool
	heredocLang string
}

// newToolHighlightState starts a scanner. script is true for an actual shell
// command text (bash invocation or bash result body); false leaves the text
// untouched.
func newToolHighlightState(script bool) *toolHighlightState {
	return &toolHighlightState{script: script}
}

// classify assigns the role to one raw source line and advances the heredoc
// state for following lines.
func (s *toolHighlightState) classify(raw string) (toolLineKind, string) {
	if s.inHeredoc {
		candidate := raw
		if s.allowTabs {
			candidate = strings.TrimLeft(candidate, "\t")
		}
		if strings.TrimSpace(candidate) == s.terminator {
			s.inHeredoc, s.terminator, s.allowTabs, s.heredocLang = false, "", false, ""
			return toolLineTerminator, ""
		}
		return toolLineHeredoc, s.heredocLang
	}
	if !s.script {
		return toolLinePlain, ""
	}
	if !s.started {
		s.started = true
		s.inCommand = true
		s.detectHeredoc(raw)
		return toolLineCommand, "sh"
	}
	if !s.inCommand {
		return toolLinePlain, ""
	}
	if strings.TrimSpace(raw) == "" {
		s.inCommand = false
		return toolLinePlain, ""
	}
	s.detectHeredoc(raw)
	return toolLineCommand, "sh"
}

// detectHeredoc arms heredoc state when raw opens one.
func (s *toolHighlightState) detectHeredoc(raw string) {
	match := toolHeredocPattern.FindStringSubmatch(raw)
	if match == nil {
		return
	}
	terminator := ""
	for _, group := range match[2:] {
		if group != "" {
			terminator = group
			break
		}
	}
	if terminator == "" {
		return
	}
	s.inHeredoc = true
	s.allowTabs = match[1] == "-"
	s.terminator = terminator
	s.heredocLang = heredocLanguage(raw, terminator)
}

// heredocLanguage infers the body language from the redirect target's
// extension, then from the heredoc tag itself.
func heredocLanguage(line, terminator string) string {
	matches := toolRedirectPattern.FindAllStringSubmatch(line, -1)
	for i := len(matches) - 1; i >= 0; i-- {
		target := strings.Trim(matches[i][1], `"'`)
		if target == "" || strings.HasPrefix(target, "&") {
			continue
		}
		if lang := languageForPath(target); lang != "" {
			return lang
		}
	}
	return heredocTagLanguage(terminator)
}

// heredocTagLanguage maps a common heredoc tag to the highlighter vocabulary.
func heredocTagLanguage(tag string) string {
	switch strings.ToLower(strings.TrimSpace(tag)) {
	case "html", "htm":
		return "html"
	case "css":
		return "css"
	case "js", "javascript", "node":
		return "javascript"
	case "ts", "typescript":
		return "typescript"
	case "py", "python", "python3":
		return "python"
	case "sh", "bash", "zsh", "shell":
		return "sh"
	case "json":
		return "json"
	case "yaml", "yml":
		return "yaml"
	case "toml":
		return "toml"
	case "md", "markdown":
		return "markdown"
	case "go":
		return "go"
	case "sql":
		return "sql"
	case "xml":
		return "xml"
	case "c":
		return "c"
	case "cpp", "cxx", "cc":
		return "cpp"
	case "rs", "rust":
		return "rust"
	case "rb", "ruby":
		return "ruby"
	case "java":
		return "java"
	case "php":
		return "php"
	case "swift":
		return "swift"
	case "kt", "kotlin":
		return "kotlin"
	case "lua":
		return "lua"
	default:
		return languageForPath("x." + strings.ToLower(strings.TrimSpace(tag)))
	}
}

// styleToolCodePiece renders one wrapped display row of a tool script. padWidth
// extends heredoc code rows to the body column so the code surface stays one
// stripe, matching the markdown fenced-block renderer.
func styleToolCodePiece(piece string, kind toolLineKind, lang string, pal *Palette, padWidth int) string {
	switch kind {
	case toolLineCommand:
		if strings.HasPrefix(piece, "$ ") {
			return pal.ShellPrompt.Render("$ ") + pal.ShellCommand.Render(piece[2:])
		}
		return pal.ShellCommand.Render(piece)
	case toolLineTerminator:
		return pal.ShellCommand.Render(piece)
	case toolLineHeredoc:
		if lang != "" {
			styled := highlightCode(piece, lang, pal)
			if padWidth > 0 {
				styled = padCode(styled, CellWidth(piece), padWidth, pal)
			}
			return styled
		}
		styled := pal.Code.Render(piece)
		if padWidth > 0 {
			styled = padCode(styled, CellWidth(piece), padWidth, pal)
		}
		return styled
	default:
		return piece
	}
}

// highlightToolScriptRows renders a whole script (an expanded bash invocation)
// as wrapped, highlighted rows. Empty script or non-script callers fall back to
// the caller's own styling.
func highlightToolScriptRows(text string, pal *Palette, width int, maxRows int) []string {
	if width <= 0 {
		width = 80
	}
	state := newToolHighlightState(true)
	var rows []string
	for _, line := range strings.Split(text, "\n") {
		kind, lang := state.classify(line)
		for _, piece := range WrapToWidth(line, width) {
			if maxRows > 0 && len(rows) >= maxRows {
				return rows
			}
			rows = append(rows, styleToolCodePiece(piece, kind, lang, pal, 0))
		}
	}
	return rows
}
