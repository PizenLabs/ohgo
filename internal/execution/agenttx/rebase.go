package agenttx

import (
	"os"
	"path/filepath"
	"strings"
)

// RebaseWorkspaceCommand rewrites absolute references to the host workspace
// root inside a shell command so they resolve in the transaction shadow.
//
// When shadowRoot is known (an existing transaction), the replacement is that
// absolute shadow path. For a fresh `tx run` the id is allocated by the CLI
// after the command is built, so the replacement is ${OHGO_TX_ROOT} and the
// returned prelude defines it from the shadow working directory. The boolean
// reports whether anything changed; callers leave commands without workspace
// absolute paths untouched.
func RebaseWorkspaceCommand(command, hostRoot, dir, shadowRoot string) (rewritten, prelude string, changed bool) {
	roots := workspaceRootVariants(hostRoot)
	if len(roots) == 0 || strings.TrimSpace(command) == "" {
		return command, "", false
	}
	replacement := shadowRoot
	dynamic := strings.TrimSpace(replacement) == ""
	if dynamic {
		replacement = `"${OHGO_TX_ROOT}"`
	}
	out := command
	for _, root := range roots {
		out = replacePathPrefix(out, root, replacement, dynamic)
	}
	if out == command {
		return command, "", false
	}
	if shadowRoot != "" {
		return out, "", true
	}
	// The shell starts at the shadow root; compute the same root after
	// commandInDir has entered the requested subdirectory.
	relDir := "."
	if dir != "" {
		if base := workspaceRootVariants(hostRoot); len(base) > 0 {
			if resolved, err := filepath.Abs(dir); err == nil {
				for _, root := range base {
					if rel, relErr := filepath.Rel(root, resolved); relErr == nil &&
						rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
						relDir = filepath.ToSlash(rel)
						break
					}
				}
			}
		}
	}
	if relDir == "." {
		prelude = `OHGO_TX_ROOT="$PWD"; `
	} else {
		up, err := filepath.Rel(filepath.FromSlash(relDir), ".")
		if err != nil || up == "" {
			up = "."
		}
		prelude = "OHGO_TX_ROOT=\"$(cd " + shellQuote(filepath.ToSlash(up)) + " && pwd)\"; "
	}
	return out, prelude, true
}

// workspaceRootVariants returns the lexical and symlink-resolved spellings of
// a workspace root, longest first, so a command using either spelling is
// rebased.
func workspaceRootVariants(root string) []string {
	root = strings.TrimSpace(root)
	if root == "" {
		return nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, 3)
	add := func(value string) {
		value = strings.TrimRight(filepath.Clean(value), string(os.PathSeparator))
		if value == "" || value == "." || seen[value] {
			return
		}
		seen[value] = true
		out = append(out, value)
	}
	if clean := filepath.Clean(root); clean == string(os.PathSeparator) {
		return nil
	}
	add(root)
	if abs, err := filepath.Abs(root); err == nil {
		add(abs)
	}
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		add(resolved)
	}
	// Longest first avoids replacing a parent prefix before the full root.
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && len(out[j]) > len(out[j-1]); j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// replacePathPrefix replaces occurrences of root that stand alone as a path
// prefix, keeping any following subpath. A character before root that could be
// part of another path prevents the replacement.
func replacePathPrefix(command, root, replacement string, dynamic bool) string {
	if root == "" {
		return command
	}
	var out strings.Builder
	out.Grow(len(command))
	for start := 0; start < len(command); {
		index := strings.Index(command[start:], root)
		if index < 0 {
			out.WriteString(command[start:])
			break
		}
		index += start
		end := index + len(root)
		beforeOK := index == 0 || !isPathNameByte(command[index-1])
		afterOK := end == len(command) || isPathBoundary(command[end]) || command[end] == '/'
		if !beforeOK || !afterOK {
			out.WriteString(command[start : index+len(root)])
			start = end
			continue
		}
		out.WriteString(command[start:index])
		if dynamic && insideSingleQuote(command, index) {
			// Break out of the single-quoted string, expand the variable in
			// double quotes, then re-open the original single-quoted span.
			out.WriteString(`'"${OHGO_TX_ROOT}"'`)
		} else {
			out.WriteString(replacement)
		}
		start = end
	}
	return out.String()
}

// insideSingleQuote reports whether index falls inside an open single-quoted
// shell span. Knowing this keeps the dynamic shadow-root placeholder usable
// when a command single-quotes an absolute path.
func insideSingleQuote(command string, index int) bool {
	inSingle, inDouble, escaped := false, false, false
	for i := 0; i < index && i < len(command); i++ {
		ch := command[i]
		if escaped {
			escaped = false
			continue
		}
		if inSingle {
			if ch == '\'' {
				inSingle = false
			}
			continue
		}
		if inDouble {
			switch ch {
			case '\\':
				escaped = true
			case '"':
				inDouble = false
			}
			continue
		}
		switch ch {
		case '\\':
			escaped = true
		case '"':
			inDouble = true
		case '\'':
			inSingle = true
		}
	}
	return inSingle
}

func isPathNameByte(b byte) bool {
	return b == '_' || b == '-' || b == '.' || b == '~' ||
		(b >= '0' && b <= '9') || (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

func isPathBoundary(b byte) bool {
	switch b {
	case ' ', '\t', '\n', '\r', '"', '\'', ';', '&', '|', ')', '(', ':', ',', '=':
		return true
	}
	return false
}
