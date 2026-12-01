package tui

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/PizenLabs/ohgo/internal/prompt"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/charmbracelet/lipgloss"
)

// "@" references serve two consumers: the composer highlights them so a file
// the prompt will attach reads as distinct from prose, and the turn pipeline
// parses the same tokens to attach the file's real contents. Both share the
// token rule here so what is highlighted is exactly what gets attached.

// mentionTokenAt reports whether an "@path" reference begins at rune i, and
// how many runes it spans.
//
// A reference begins at the start of the row or after whitespace, so an "@"
// inside a word (an email address) stays prose. The path must hold at least one
// path rune, which leaves a bare "@" — the trigger still open with nothing
// typed — unstyled and unparsed.
func mentionTokenAt(runes []rune, i int) (length int, ok bool) {
	if i < 0 || i >= len(runes) || runes[i] != '@' {
		return 0, false
	}
	if i > 0 && !unicode.IsSpace(runes[i-1]) {
		return 0, false
	}
	// A quoted reference carries a path with spaces: @"Screenshot 4 PM.png".
	// While the closing quote is still missing the token is prose, so typing
	// does not style or resolve a half-written filename.
	if i+1 < len(runes) && runes[i+1] == '"' {
		for j := i + 2; j < len(runes); j++ {
			if runes[j] != '"' {
				continue
			}
			if j == i+2 {
				return 0, false
			}
			return j + 1 - i, true
		}
		return 0, false
	}
	j := i + 1
	for j < len(runes) && isMentionPathRune(runes[j]) {
		j++
	}
	if j == i+1 {
		return 0, false
	}
	return j - i, true
}

// isMentionPathRune reports whether r can appear in a workspace path token.
// The set is deliberately narrow so sentence punctuation that follows a
// reference ("," ")" ".") ends the token instead of being swallowed by it.
func isMentionPathRune(r rune) bool {
	if unicode.IsLetter(r) || unicode.IsDigit(r) {
		return true
	}
	switch r {
	case '/', '.', '_', '-', '~':
		return true
	}
	return false
}

// highlightMentions styles every "@path" reference in one rendered composer
// row and returns the row plus the cursor adjusted for the escape runes the
// styling added. It mirrors renderPasteChips: the cursor is a rune index, and a
// position inside a reference parks just before the styled span rather than
// splitting it. A zero style leaves the row unchanged.
func highlightMentions(style lipgloss.Style, row string, cursor int) (string, int) {
	if row == "" || !strings.ContainsRune(row, '@') {
		return row, cursor
	}
	runes := []rune(row)
	var sb strings.Builder
	sb.Grow(len(row))
	outCursor := -1
	outPos := 0
	for i := 0; i < len(runes); {
		if i == cursor {
			outCursor = outPos
		}
		if length, ok := mentionTokenAt(runes, i); ok {
			if cursor > i && cursor < i+length {
				outCursor = outPos
			}
			styled := style.Render(string(runes[i : i+length]))
			sb.WriteString(styled)
			i += length
			outPos += len([]rune(styled))
			continue
		}
		sb.WriteRune(runes[i])
		i++
		outPos++
	}
	if outCursor < 0 {
		outCursor = outPos
	}
	return sb.String(), outCursor
}

// parseMentions returns the workspace paths referenced with "@" in text, in
// first-seen order and without duplicates. A folder reference (a trailing
// slash) is skipped: a directory has no content to attach, so it belongs to
// completion alone.
func parseMentions(text string) []string {
	runes := []rune(text)
	seen := make(map[string]bool)
	var out []string
	for i := 0; i < len(runes); {
		length, ok := mentionTokenAt(runes, i)
		if !ok {
			i++
			continue
		}
		token := string(runes[i : i+length])
		i += length
		path := mentionPath(token)
		if path == "" || strings.HasSuffix(path, "/") || seen[path] {
			continue
		}
		seen[path] = true
		out = append(out, path)
	}
	return out
}

// mentionReference renders a path as an "@" reference. A path with whitespace
// is quoted so the token boundary is explicit: the parser and the palette
// share this one form, so what accept inserts is exactly what resolves.
func mentionReference(path string) string {
	if strings.ContainsAny(path, " \t") {
		return `@"` + path + `"`
	}
	return "@" + path
}

// mentionPath returns the workspace path a mention token names, unwrapping the
// quotes the reference formatter adds for a path with whitespace.
func mentionPath(token string) string {
	path := strings.TrimPrefix(token, "@")
	if len(path) >= 2 && path[0] == '"' && path[len(path)-1] == '"' {
		return path[1 : len(path)-1]
	}
	return path
}

// MentionAttachment is one image reference resolved to provider image input.
// Path is preserved so a capability refusal can name the artifact the user
// chose instead of a bare media type.
type MentionAttachment struct {
	Path    string
	Content ai.ImageContent
}

// isImageReference reports whether an "@" path names a supported image. It is
// a routing decision; ReadWorkspaceImage still validates the bytes.
func isImageReference(path string) bool {
	_, ok := ai.ImageMediaTypeForPath(path)
	return ok
}

// ResolveMentions resolves the "@" references in text into a text-context
// block and image attachments, plus a warning per reference that could not
// resolve.
//
// The two seams are deliberately separate. A text file is read as bytes the
// model reasons over; an image is validated and sent as an image block the
// model can actually observe. A reference that fails produces an explicit
// warning instead of silently contributing nothing. A nil text reader resolves
// no text; a nil image reader reports that image input is unavailable rather
// than reading the image as text.
func ResolveMentions(text string, read func(path string) (string, error), readImage func(path string) (ai.ImageContent, error)) (string, []MentionAttachment, []string) {
	var files []prompt.ReferencedFile
	var images []MentionAttachment
	var warnings []string
	for _, path := range parseMentions(text) {
		if isImageReference(path) {
			if readImage == nil {
				warnings = append(warnings, fmt.Sprintf("could not attach @%s: this runtime has no image input", path))
				continue
			}
			image, err := readImage(path)
			if err != nil {
				warnings = append(warnings, fmt.Sprintf("could not attach @%s: %v", path, err))
				continue
			}
			images = append(images, MentionAttachment{Path: path, Content: image})
			continue
		}
		if read == nil {
			continue
		}
		content, err := read(path)
		if err != nil {
			// Name the reference the way the user wrote it, so the warning
			// points at the token in their prompt rather than a bare path.
			warnings = append(warnings, fmt.Sprintf("could not read @%s: %v", path, err))
			continue
		}
		files = append(files, prompt.ReferencedFile{Path: path, Content: content})
	}
	return prompt.MentionContext(files), images, warnings
}

// systemContextBlocks wraps rendered file context as one runtime block.
//
// Empty context yields nil, which clears any context from a previous turn: a
// prompt with no "@" reference must never inherit the last turn's files. The
// block is part of the request's runtime suffix, not its system prompt.
func systemContextBlocks(text string) []string {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	return []string{text}
}
