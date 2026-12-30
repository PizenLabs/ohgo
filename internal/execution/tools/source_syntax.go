package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/intelligence/ast"
)

const (
	defaultExternalSyntaxTimeout = 30 * time.Second
	maxExternalSyntaxOutput      = 64 << 10
	maxExternalSyntaxDetail      = 240
)

// SourceSyntaxOptions configures the parser-backed final source check.
//
// ExternalJSFallback is opt-in: only when enabled does a build without the
// compiled tree-sitter JS/TS adapters invoke node --check or tsc --noEmit.
// LookPath and Run are test seams; nil uses the operating system.
type SourceSyntaxOptions struct {
	ExternalJSFallback bool
	LookPath           func(name string) (string, error)
	Run                func(ctx context.Context, binary string, args []string, dir string) ExternalSyntaxRun
	Timeout            time.Duration
}

// ExternalSyntaxRun is the observed result of one external syntax command.
type ExternalSyntaxRun struct {
	Output   string
	ExitCode int
	Started  bool
	TimedOut bool
}

// NewSourceSyntaxChecker returns a final-source checker with options.
func NewSourceSyntaxChecker(options SourceSyntaxOptions) func(root string, paths []string) []agent.SourceSyntaxIssue {
	return func(root string, paths []string) []agent.SourceSyntaxIssue {
		return CheckSourceSyntaxWithOptions(root, paths, options)
	}
}

// CheckSourceSyntax is the parser-backed final verification step for changed
// source files with the built-in parsers only.
//
// It runs only when a run is being evaluated for completion, never on every
// edit. The per-edit guard remains a conservative lexical check so intermediate
// edits are not refused by a parser that is stricter than the edit being made.
// Unsupported extensions, missing files, directories, and files above the
// parser's size bound are skipped: absence of a parser is not a syntax failure.
func CheckSourceSyntax(root string, paths []string) []agent.SourceSyntaxIssue {
	return CheckSourceSyntaxWithOptions(root, paths, SourceSyntaxOptions{})
}

// CheckSourceSyntaxWithOptions is CheckSourceSyntax with the opt-in external
// JS/TS fallback used when the compiled tree-sitter adapters are absent.
func CheckSourceSyntaxWithOptions(root string, paths []string, options SourceSyntaxOptions) []agent.SourceSyntaxIssue {
	root = strings.TrimSpace(root)
	if root == "" || len(paths) == 0 {
		return nil
	}
	root = filepath.Clean(root)
	seen := make(map[string]bool, len(paths))
	issues := make([]agent.SourceSyntaxIssue, 0)
	var fallback []finalSyntaxFile
	for _, raw := range paths {
		rel, abs, ok := finalSyntaxPath(root, raw)
		if !ok || seen[rel] {
			continue
		}
		seen[rel] = true
		result := ast.CheckSyntax(abs)
		if result.Supported {
			if !result.Valid {
				issues = append(issues, agent.SourceSyntaxIssue{
					Path:   rel,
					Parser: result.Adapter,
					Detail: finalSyntaxDetail(result),
				})
			}
			continue
		}
		if options.ExternalJSFallback {
			fallback = append(fallback, finalSyntaxFile{rel: rel, abs: abs, ext: strings.ToLower(filepath.Ext(abs))})
		}
	}
	if len(fallback) > 0 {
		issues = append(issues, externalSyntaxIssues(root, fallback, options)...)
	}
	sort.Slice(issues, func(i, j int) bool { return issues[i].Path < issues[j].Path })
	return issues
}

type finalSyntaxFile struct {
	rel string
	abs string
	ext string
}

// finalSyntaxPath resolves one observed mutation path to a file inside root.
func finalSyntaxPath(root, raw string) (rel, abs string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", false
	}
	abs = filepath.Clean(trimmed)
	if !filepath.IsAbs(abs) {
		abs = filepath.Clean(filepath.Join(root, filepath.FromSlash(trimmed)))
	}
	relative, err := filepath.Rel(root, abs)
	if err != nil || relative == "." || relative == ".." ||
		strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", "", false
	}
	rel = filepath.ToSlash(relative)
	first := strings.SplitN(rel, "/", 2)[0]
	switch first {
	case ".git", ".ohgo", "node_modules":
		return "", "", false
	}
	info, err := os.Stat(abs)
	if err != nil || info.IsDir() || info.Size() > ast.MaxSyntaxCheckBytes {
		return "", "", false
	}
	return rel, abs, true
}

// finalSyntaxDetail renders one bounded parser diagnostic.
func finalSyntaxDetail(result ast.SyntaxResult) string {
	if len(result.Issues) == 0 {
		return "parser rejected the source"
	}
	issue := result.Issues[0]
	detail := strings.TrimSpace(issue.Message)
	if detail == "" {
		detail = "syntax error"
	}
	if issue.Line > 0 {
		detail = fmt.Sprintf("%s at %d:%d", detail, issue.Line, issue.Column)
	}
	if extra := len(result.Issues) - 1; extra > 0 {
		detail += fmt.Sprintf(" (+%d more)", extra)
	}
	return detail
}

// externalSyntaxIssues runs the opt-in external fallback for one batch of
// changed files whose compiled parser was unavailable.
func externalSyntaxIssues(root string, files []finalSyntaxFile, options SourceSyntaxOptions) []agent.SourceSyntaxIssue {
	var issues []agent.SourceSyntaxIssue
	var js, ts []finalSyntaxFile
	for _, file := range files {
		switch file.ext {
		case ".js", ".mjs", ".cjs":
			js = append(js, file)
		case ".jsx", ".ts", ".mts", ".cts", ".tsx":
			ts = append(ts, file)
		}
	}
	if len(js) > 0 {
		if binary, ok := resolveExternalSyntax(options, root, "node"); ok {
			for _, file := range js {
				if issue, bad := checkNodeSyntax(file, root, binary, options); bad {
					issues = append(issues, issue)
				}
			}
		}
	}
	if len(ts) > 0 {
		if binary, ok := resolveExternalSyntax(options, root, "tsc"); ok {
			issues = append(issues, checkTypeScriptSyntax(root, binary, ts, options)...)
		}
	}
	return issues
}

// resolveExternalSyntax locates a fallback binary. A project-local tsc wins
// over a global one so the project's own compiler settings are used.
func resolveExternalSyntax(options SourceSyntaxOptions, root, name string) (string, bool) {
	if name == "tsc" {
		local := filepath.Join(root, "node_modules", ".bin", "tsc")
		if info, err := os.Stat(local); err == nil && !info.IsDir() {
			return local, true
		}
	}
	look := options.LookPath
	if look == nil {
		look = exec.LookPath
	}
	binary, err := look(name)
	if err != nil || strings.TrimSpace(binary) == "" {
		return "", false
	}
	return binary, true
}

// checkNodeSyntax runs node --check for one JavaScript file.
func checkNodeSyntax(file finalSyntaxFile, root, binary string, options SourceSyntaxOptions) (agent.SourceSyntaxIssue, bool) {
	run := runExternalSyntax(options, binary, []string{"--check", file.abs}, root)
	if !run.Started || run.TimedOut {
		return agent.SourceSyntaxIssue{}, false
	}
	if run.ExitCode == 0 {
		return agent.SourceSyntaxIssue{}, false
	}
	return agent.SourceSyntaxIssue{
		Path:   file.rel,
		Parser: "node --check",
		Detail: externalSyntaxDetail(run.Output, file, "node --check rejected the file"),
	}, true
}

// checkTypeScriptSyntax groups changed TypeScript files by their nearest
// tsconfig and runs tsc --noEmit once per project. Diagnostics for unrelated
// files are ignored; a config or tool failure is not a source rejection.
func checkTypeScriptSyntax(root, binary string, files []finalSyntaxFile, options SourceSyntaxOptions) []agent.SourceSyntaxIssue {
	type tsGroup struct {
		dir    string
		config string
		files  []finalSyntaxFile
	}
	groups := map[string]*tsGroup{}
	order := make([]string, 0)
	for _, file := range files {
		dir, config, ok := nearestTSConfig(root, file.abs)
		if !ok && (file.ext == ".jsx" || file.ext == ".tsx") {
			// Without a tsconfig the JSX type environment is unknown; skip
			// rather than turn a missing ambient type declaration into a
			// false completion refusal.
			continue
		}
		key := dir + "\x00" + config
		group, exists := groups[key]
		if !exists {
			group = &tsGroup{dir: dir, config: config}
			groups[key] = group
			order = append(order, key)
		}
		group.files = append(group.files, file)
	}
	sort.Strings(order)
	var issues []agent.SourceSyntaxIssue
	for _, key := range order {
		group := groups[key]
		runDir := root
		args := []string{"--noEmit", "--pretty", "false"}
		if group.config != "" {
			runDir = group.dir
			args = append(args, "-p", group.config)
		} else {
			args = append(args, "--skipLibCheck")
			for _, file := range group.files {
				args = append(args, file.abs)
			}
		}
		run := runExternalSyntax(options, binary, args, runDir)
		if !run.Started || run.TimedOut || run.ExitCode == 0 {
			continue
		}
		diagnostics := tscDiagnostics(run.Output, runDir, group.files)
		for _, file := range group.files {
			if lines := diagnostics[file.abs]; len(lines) > 0 {
				detail := externalSyntaxDetail(lines[0], file, "tsc --noEmit rejected the file")
				if len(lines) > 1 {
					detail += fmt.Sprintf(" (+%d more)", len(lines)-1)
				}
				issues = append(issues, agent.SourceSyntaxIssue{
					Path: file.rel, Parser: "tsc --noEmit", Detail: detail,
				})
			}
		}
	}
	return issues
}

// nearestTSConfig finds the nearest tsconfig.json at or above file, bounded by
// root. It returns the directory and config path when found.
func nearestTSConfig(root, file string) (string, string, bool) {
	root = filepath.Clean(root)
	dir := filepath.Dir(filepath.Clean(file))
	for {
		config := filepath.Join(dir, "tsconfig.json")
		if info, err := os.Stat(config); err == nil && !info.IsDir() {
			return dir, config, true
		}
		if dir == root {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir || !syntaxWithinRoot(root, parent) {
			break
		}
		dir = parent
	}
	return "", "", false
}

func syntaxWithinRoot(root, path string) bool {
	relative, err := filepath.Rel(root, path)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

// tscDiagnostics maps matched changed-file diagnostics by absolute path.
func tscDiagnostics(output, baseDir string, files []finalSyntaxFile) map[string][]string {
	targets := make(map[string]finalSyntaxFile, len(files))
	for _, file := range files {
		targets[filepath.Clean(file.abs)] = file
	}
	matched := map[string][]string{}
	for _, raw := range strings.Split(output, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		open := strings.IndexByte(line, '(')
		if open <= 0 {
			continue
		}
		closeParen := strings.Index(line[open:], "):")
		if closeParen < 0 {
			continue
		}
		closeIdx := open + closeParen
		pathText := strings.TrimSpace(line[:open])
		if pathText == "" {
			continue
		}
		path := pathText
		if !filepath.IsAbs(path) {
			path = filepath.Join(baseDir, filepath.FromSlash(pathText))
		}
		file, ok := targets[filepath.Clean(path)]
		if !ok {
			continue
		}
		location := strings.TrimSpace(line[open+1 : closeIdx])
		message := strings.TrimSpace(line[closeIdx+2:])
		if message == "" {
			message = "typescript error"
		}
		if location != "" {
			message = fmt.Sprintf("%s at %s", message, location)
		}
		matched[filepath.Clean(file.abs)] = append(matched[filepath.Clean(file.abs)], message)
	}
	return matched
}

// externalSyntaxDetail extracts a bounded source-free diagnostic line.
func externalSyntaxDetail(output string, file finalSyntaxFile, fallback string) string {
	detail := ""
	location := ""
	for _, raw := range strings.Split(output, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, file.abs+":") {
			if _, after, ok := strings.Cut(line, file.abs+":"); ok {
				location = strings.TrimSpace(after)
				if idx := strings.Index(location, " "); idx > 0 {
					location = location[:idx]
				}
			}
		}
		if strings.Contains(line, "SyntaxError") || strings.Contains(line, "error TS") || strings.Contains(line, "Error:") {
			detail = line
			break
		}
		if detail == "" {
			detail = line
		}
	}
	detail = strings.TrimSpace(detail)
	if detail == "" {
		detail = fallback
	}
	detail = strings.ReplaceAll(detail, file.abs, file.rel)
	if location != "" && !strings.Contains(detail, location) {
		detail += " at " + location
	}
	if len(detail) > maxExternalSyntaxDetail {
		detail = detail[:maxExternalSyntaxDetail] + "..."
	}
	return detail
}

func runExternalSyntax(options SourceSyntaxOptions, binary string, args []string, dir string) ExternalSyntaxRun {
	timeout := options.Timeout
	if timeout <= 0 {
		timeout = defaultExternalSyntaxTimeout
	}
	if options.Run != nil {
		return options.Run(context.Background(), binary, args, dir)
	}
	runCtx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, binary, args...)
	cmd.Dir = dir
	var out cappedSyntaxBuffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	result := ExternalSyntaxRun{Output: out.String(), Started: true}
	if err == nil {
		return result
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		result.ExitCode = exitErr.ExitCode()
		return result
	}
	if runCtx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		result.TimedOut = true
		result.ExitCode = -1
		return result
	}
	result.Started = false
	result.ExitCode = -1
	result.Output = err.Error()
	return result
}

// cappedSyntaxBuffer keeps external checker output bounded in memory.
type cappedSyntaxBuffer struct {
	bytes.Buffer
	max int
}

func (b *cappedSyntaxBuffer) Write(p []byte) (int, error) {
	if b.max <= 0 {
		b.max = maxExternalSyntaxOutput
	}
	original := len(p)
	if b.Len() < b.max {
		remaining := b.max - b.Len()
		if len(p) > remaining {
			p = p[:remaining]
		}
		_, _ = b.Buffer.Write(p)
	}
	return original, nil
}
