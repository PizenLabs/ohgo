package edit

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"unicode"
)

// SyntaxDrift reports a structural syntax regression introduced by an edit.
//
// It is deliberately conservative: it only runs for common source extensions,
// only refuses a change from a balanced/valid document to an unbalanced or
// invalid one, and leaves already-broken files editable so an edit can repair
// them. The check is a delimiter/JSON guard, not a language parser: its job is
// to stop the observed failure where a replacement dropped a closing brace or
// IIFE and left the file syntactically unbalanced.
func SyntaxDrift(path, before, after string) string {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(path)))
	if ext == ".json" {
		if json.Valid([]byte(before)) && !json.Valid([]byte(after)) {
			return "the replacement is not valid JSON"
		}
		return ""
	}
	if !sourceExtension(ext) {
		return ""
	}
	lex := profileForExtension(ext)
	beforeIssue := delimiterIssue(before, lex)
	afterIssue := delimiterIssue(after, lex)
	if afterIssue == "" || afterIssue == beforeIssue {
		return ""
	}
	if beforeIssue != "" {
		// The file was already unbalanced before this change; preserving the
		// ability to repair it matters more than refusing the edit.
		return ""
	}
	return afterIssue
}

func sourceExtension(ext string) bool {
	switch ext {
	case ".go", ".js", ".jsx", ".mjs", ".cjs", ".ts", ".tsx",
		".css", ".scss", ".less", ".java", ".c", ".h", ".cc", ".cpp", ".hpp",
		".rs", ".kt", ".swift", ".cs":
		return true
	}
	return false
}

// lexicalProfile describes the token rules the delimiter scanner needs to
// avoid mistaking language syntax for unbalanced delimiters. It is not a
// parser; it only prevents the known false-positive classes (JavaScript/TS
// regex literals and escaped template-literal backticks, Go raw strings).
type lexicalProfile struct {
	// templateLiterals are JS/TS backtick strings with backslash escapes.
	templateLiterals bool
	// rawBacktick is a Go raw string where backslashes are literal.
	rawBacktick bool
	// regexLiterals enables JavaScript/TypeScript regex literal skipping.
	regexLiterals bool
}

func profileForExtension(ext string) lexicalProfile {
	switch ext {
	case ".js", ".jsx", ".mjs", ".cjs", ".ts", ".tsx":
		return lexicalProfile{templateLiterals: true, regexLiterals: true}
	case ".go":
		return lexicalProfile{rawBacktick: true}
	default:
		return lexicalProfile{}
	}
}

// tokenState is the last significant token, enough to decide whether a '/' in
// JS/TS starts a regex literal or is division.
type tokenState int

const (
	tokenNone tokenState = iota
	// tokenOperator includes opening delimiters and punctuation after which an
	// expression (and therefore a regex literal) may start.
	tokenOperator
	// tokenRegexKeyword is a keyword such as return or typeof that is followed
	// by an expression.
	tokenRegexKeyword
	// tokenValue is an identifier, literal, or closing delimiter.
	tokenValue
)

var regexContinuationOperators = map[rune]bool{
	'(': true, '[': true, '{': true, ',': true, ';': true, ':': true,
	'=': true, '!': true, '?': true, '&': true, '|': true, '+': true,
	'-': true, '*': true, '%': true, '~': true, '^': true, '<': true, '>': true,
}

var regexContinuationKeywords = map[string]bool{
	"return": true, "case": true, "throw": true, "else": true, "do": true,
	"in": true, "of": true, "typeof": true, "void": true, "delete": true,
	"new": true, "yield": true, "await": true, "instanceof": true,
}

// delimiterIssue returns a bounded explanation when (), [], or {} are
// unbalanced, or the empty string when they balance. Strings, comments,
// template literals, and JS regex literals are skipped so delimiter-looking
// text inside them does not create false drift.
func delimiterIssue(content string, lex lexicalProfile) string {
	var stack []rune
	var lines []int
	line := 1
	runes := []rune(content)
	state := tokenNone
	for i := 0; i < len(runes); i++ {
		c := runes[i]
		if c == '\n' {
			line++
		}
		if unicode.IsSpace(c) {
			continue
		}
		// Line comment.
		if c == '/' && i+1 < len(runes) && runes[i+1] == '/' {
			for i < len(runes) && runes[i] != '\n' {
				i++
			}
			line++
			continue
		}
		// Block comment.
		if c == '/' && i+1 < len(runes) && runes[i+1] == '*' {
			i += 2
			for i+1 < len(runes) && (runes[i] != '*' || runes[i+1] != '/') {
				if runes[i] == '\n' {
					line++
				}
				i++
			}
			i++
			continue
		}
		// JavaScript/TypeScript regex literal. Only attempted where an
		// expression may begin, and only when it closes on the same line;
		// otherwise it is ordinary division and the scanner continues.
		if lex.regexLiterals && c == '/' && (state == tokenNone || state == tokenOperator || state == tokenRegexKeyword) {
			if end, ok := scanRegexLiteral(runes, i); ok {
				i = end
				state = tokenValue
				continue
			}
		}
		// Quoted strings, template literals, and raw strings.
		if c == '\'' || c == '"' || (c == '`' && (lex.templateLiterals || lex.rawBacktick)) {
			quote := c
			allowEscape := quote != '`' || lex.templateLiterals
			for i++; i < len(runes); i++ {
				if allowEscape && runes[i] == '\\' {
					i++
					continue
				}
				if runes[i] == '\n' {
					line++
				}
				if runes[i] == quote {
					break
				}
			}
			state = tokenValue
			continue
		}
		// Identifier or keyword.
		if unicode.IsLetter(c) || c == '_' || c == '$' {
			start := i
			for i+1 < len(runes) && (unicode.IsLetter(runes[i+1]) || unicode.IsDigit(runes[i+1]) || runes[i+1] == '_' || runes[i+1] == '$') {
				i++
			}
			word := string(runes[start : i+1])
			if lex.regexLiterals && regexContinuationKeywords[word] {
				state = tokenRegexKeyword
			} else {
				state = tokenValue
			}
			continue
		}
		if unicode.IsDigit(c) {
			for i+1 < len(runes) && (unicode.IsDigit(runes[i+1]) || runes[i+1] == '.') {
				i++
			}
			state = tokenValue
			continue
		}
		switch c {
		case '(', '[', '{':
			stack = append(stack, c)
			lines = append(lines, line)
			state = tokenOperator
		case ')', ']', '}':
			if len(stack) == 0 {
				return "unexpected closing '" + string(c) + "' at line " + itoa(line)
			}
			open := stack[len(stack)-1]
			openLine := lines[len(lines)-1]
			if !matchesDelimiter(open, c) {
				return "closing '" + string(c) + "' at line " + itoa(line) +
					" does not match '" + string(open) + "' opened at line " + itoa(openLine)
			}
			stack = stack[:len(stack)-1]
			lines = lines[:len(lines)-1]
			state = tokenValue
		default:
			if regexContinuationOperators[c] {
				state = tokenOperator
			} else {
				state = tokenValue
			}
		}
	}
	if len(stack) > 0 {
		open := stack[len(stack)-1]
		return "unclosed '" + string(open) + "' opened at line " + itoa(lines[len(lines)-1])
	}
	return ""
}

// scanRegexLiteral scans from the opening '/' to the closing '/' on the same
// line. It returns the index of the last regex rune (flags included) and
// whether a complete regex was found. A regex may contain escaped characters
// and a character class with '/'.
func scanRegexLiteral(runes []rune, start int) (int, bool) {
	inClass := false
	for i := start + 1; i < len(runes); i++ {
		c := runes[i]
		if c == '\n' {
			return 0, false
		}
		if c == '\\' {
			i++
			continue
		}
		if c == '[' {
			inClass = true
			continue
		}
		if c == ']' {
			inClass = false
			continue
		}
		if c == '/' && !inClass {
			for i+1 < len(runes) && (unicode.IsLetter(runes[i+1])) {
				i++
			}
			return i, true
		}
	}
	return 0, false
}

func matchesDelimiter(open, close rune) bool {
	switch open {
	case '(':
		return close == ')'
	case '[':
		return close == ']'
	case '{':
		return close == '}'
	}
	return false
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
