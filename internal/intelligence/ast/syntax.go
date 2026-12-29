package ast

import (
	"encoding/json"
	"errors"
	"go/parser"
	"go/scanner"
	"go/token"
	"os"
	"path/filepath"
	"strings"
)

// MaxSyntaxCheckBytes bounds one parser-backed final syntax check. Generated
// or vendored files above this size are skipped rather than read into memory
// on every completion; the per-edit guard still rejects balanced-delimiter
// drift, and a repository check remains the owner of large-file verification.
const MaxSyntaxCheckBytes = 4 << 20

// SyntaxResult is the parser-backed result for one source file.
//
// Supported is false when this build has no parser for the extension, the file
// is missing or a directory, or the file exceeds MaxSyntaxCheckBytes. A caller
// must treat unsupported as "not observed", never as valid.
type SyntaxResult struct {
	// Path is the file the result describes.
	Path string
	// Language is the canonical language identity when the extension is known.
	Language Language
	// Adapter is the parser identity that ran, for example "go",
	// "tree-sitter-javascript", or "encoding/json".
	Adapter string
	// Supported reports that a parser actually inspected the file.
	Supported bool
	// Valid reports that the parser completed without syntax errors.
	Valid bool
	// Issues are bounded, source-free parse diagnostics.
	Issues []ParseIssue
}

// CheckSyntax parses one file for its final-verification syntax check.
//
// It is deliberately separate from the per-edit guard: an edit uses lexical
// delimiter checks to avoid blocking intermediate states, while completion uses
// the real parser once the run is about to settle. Go uses go/parser, JSON uses
// encoding/json, and the other registered source languages use their compiled
// tree-sitter adapter. This keeps parser availability behind one registry and
// avoids a second syntax implementation.
func CheckSyntax(path string) SyntaxResult {
	result := SyntaxResult{Path: path}
	ext := strings.ToLower(filepath.Ext(path))
	if ext == ".json" {
		return checkJSONSyntax(path, result)
	}
	language, ok := LanguageForPath(path)
	if !ok {
		return result
	}
	result.Language = language
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() > MaxSyntaxCheckBytes {
		return result
	}
	if language == LanguageGo {
		result.Supported = true
		result.Adapter = "go"
		files := token.NewFileSet()
		if _, err := parser.ParseFile(files, path, nil, parser.AllErrors); err != nil {
			result.Issues = goSyntaxIssues(err)
			return result
		}
		result.Valid = true
		return result
	}
	switch language {
	case LanguageJavaScript, LanguageJSX, LanguageTypeScript, LanguageTSX:
	default:
		// The final gate is deliberately selective: only languages whose
		// exact parser is part of the build's tested contract participate.
		// Other adapters keep their structural role without becoming a new
		// completion refusal surface.
		return result
	}
	for _, adapter := range DefaultAdapters() {
		if !adapter.Supported(path) {
			continue
		}
		result.Supported = true
		result.Adapter = adapter.Name()
		facts, err := adapter.ParseFile(path, ParseOptions{})
		if err != nil {
			result.Issues = []ParseIssue{{Message: err.Error()}}
			return result
		}
		result.Issues = append([]ParseIssue(nil), facts.Issues...)
		result.Valid = !facts.Partial && len(facts.Issues) == 0
		return result
	}
	return result
}

// checkJSONSyntax validates one JSON document with encoding/json.
func checkJSONSyntax(path string, result SyntaxResult) SyntaxResult {
	result.Adapter = "encoding/json"
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() > MaxSyntaxCheckBytes {
		return result
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return result
	}
	result.Supported = true
	var raw json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		issue := ParseIssue{Message: err.Error()}
		var syntaxErr *json.SyntaxError
		if errors.As(err, &syntaxErr) {
			issue.Message = syntaxErr.Error()
			issue.Line, issue.Column = jsonLineColumn(data, syntaxErr.Offset)
		}
		result.Issues = []ParseIssue{issue}
		return result
	}
	result.Valid = true
	return result
}

// goSyntaxIssues converts a Go parser error into bounded source-free issues.
func goSyntaxIssues(err error) []ParseIssue {
	const maxIssues = 16
	var list scanner.ErrorList
	if !errors.As(err, &list) || len(list) == 0 {
		return []ParseIssue{{Message: err.Error()}}
	}
	out := make([]ParseIssue, 0, min(len(list), maxIssues))
	for _, item := range list {
		if len(out) >= maxIssues {
			break
		}
		if item == nil {
			continue
		}
		out = append(out, ParseIssue{
			Message: item.Msg,
			Line:    item.Pos.Line,
			Column:  item.Pos.Column,
		})
	}
	if len(out) == 0 {
		return []ParseIssue{{Message: err.Error()}}
	}
	return out
}

// jsonLineColumn converts a 1-based byte offset into a 1-based line/column.
func jsonLineColumn(data []byte, offset int64) (int, int) {
	if offset < 1 {
		return 0, 0
	}
	end := int(offset - 1)
	if end > len(data) {
		end = len(data)
	}
	line, column := 1, 1
	for _, b := range data[:end] {
		if b == '\n' {
			line++
			column = 1
			continue
		}
		column++
	}
	return line, column
}
