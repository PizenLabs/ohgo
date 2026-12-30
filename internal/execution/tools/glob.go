package tools

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/execution/agenttx"
	"github.com/PizenLabs/ohgo/internal/intelligence/ast"
)

// isBuiltInExclude reports whether a directory name is always pruned. The
// list is owned by the structural scope so discovery and parsing cannot
// disagree about what belongs to the repository.
func isBuiltInExclude(name string) bool {
	return ast.BuiltinExcludedDir(name)
}

// GlobTool limits, matching the original tool's published contract.
const (
	// GlobDefaultLimit is the result cap when the model does not pick one.
	GlobDefaultLimit = 200
	// GlobMaxLimit is the hard ceiling: both the default and the maximum are
	// 200 in the original, so a caller cannot widen the window.
	GlobMaxLimit = 200
	// GlobTimeout bounds a scan. The original reports partial results at the
	// deadline rather than failing, so this must stay generous enough to
	// complete normal trees and short enough to keep a turn responsive.
	GlobTimeout = 5 * time.Second
)

// GlobTool finds files by glob pattern.
type GlobTool struct {
	Base
	// Root bounds every scan.
	Root string
	// Timeout overrides GlobTimeout when non-zero.
	Timeout time.Duration
	// Transactions, when active, scans the transaction shadow.
	Transactions *agenttx.Session
}

func (t *GlobTool) workspaceRoot() string { return workspaceRoot(t.Root, t.Transactions) }

// NewGlobTool returns a glob tool rooted at root.
func NewGlobTool(root string) *GlobTool {
	tool := &GlobTool{Root: root}
	tool.Base = NewBase("glob",
		"Find files by glob pattern and return their paths sorted by "+
			"modification time, newest first. Searches the working directory "+
			"by default; pass a subdirectory to narrow the scan. \"**\" matches "+
			"any depth and \"{ts,tsx}\" alternation is expanded. This is path "+
			"discovery only: use grep for exact or regex content, symbols for "+
			"declarations, and structure for project inventory. Do not shell "+
			"out to find or fd. Results are inventory only: a path list never "+
			"establishes implementation content or behavior. Read the source "+
			"before making a source claim, and do not repeat the same pattern "+
			"after it returned a complete result. Ignored subtrees are named "+
			"with the rule that pruned them.",
		map[string]any{
			"type": "object",
			"properties": map[string]any{
				"pattern": map[string]any{
					"type":        "string",
					"description": "Glob pattern, e.g. \"**/*.go\" or \"src/*.ts\".",
				},
				"path": map[string]any{
					"type":        "string",
					"description": "Directory to search, absolute or relative to the working directory.",
				},
				"hidden": map[string]any{
					"type":        "boolean",
					"description": "Include dotfiles. Defaults to true.",
				},
				"gitignore": map[string]any{
					"type":        "boolean",
					"description": "Honour .gitignore files. Defaults to true.",
				},
				"limit": map[string]any{
					"type":        "integer",
					"description": "Maximum number of files to return.",
					"minimum":     1.0,
					"maximum":     float64(GlobMaxLimit),
				},
			},
			"required": []string{"pattern"},
		},
		agent.Approval{Tier: agent.TierRead},
	)
	return tool
}

// globResult is one match plus the data needed to rank it.
type globResult struct {
	// rel is the path relative to Root, which is what the model sees.
	rel string
	// modTime ranks results, newest first.
	modTime time.Time
}

// Execute implements agent.Tool.
func (t *GlobTool) Execute(ctx agent.Context, args map[string]any) agent.Result {
	if err := checkCancelled(ctx.Ctx); err != nil {
		return agent.ErrorResult("%v", err)
	}

	pattern, err := strArg(args, "pattern", "")
	if err != nil {
		return agent.ErrorResult("%v", err)
	}
	if strings.TrimSpace(pattern) == "" {
		return agent.ErrorResult("pattern must not be empty")
	}
	// A pattern that is not a valid glob is a model error worth reporting
	// precisely, before spending any time scanning.
	if _, err := filepath.Match(pattern, ""); err != nil {
		return agent.ErrorResult("invalid pattern %q: %v", pattern, err)
	}

	hidden, err := boolArg(args, "hidden", true)
	if err != nil {
		return agent.ErrorResult("%v", err)
	}
	useGitignore, err := boolArg(args, "gitignore", true)
	if err != nil {
		return agent.ErrorResult("%v", err)
	}
	limit, err := intArg(args, "limit", GlobDefaultLimit)
	if err != nil {
		return agent.ErrorResult("%v", err)
	}
	if limit < 1 {
		limit = GlobDefaultLimit
	}
	if limit > GlobMaxLimit {
		limit = GlobMaxLimit
	}

	// The scan root: an explicit path narrows the walk, the pattern still
	// matches relative to Root so results stay consistent.
	scanRoot := t.workspaceRoot()
	if raw, ok := args["path"]; ok && raw != nil {
		path, err := strArg(args, "path", "")
		if err != nil {
			return agent.ErrorResult("%v", err)
		}
		if strings.TrimSpace(path) != "" {
			resolved, err := resolveWorkspacePath(t.Root, t.workspaceRoot(), path)
			if err != nil {
				return agent.ErrorResult("resolve path: %v", err)
			}
			if isProjectState(t.workspaceRoot(), resolved) {
				return projectStateRefusal(path)
			}
			info, err := os.Stat(resolved)
			if err != nil {
				if os.IsNotExist(err) {
					return absenceResult("stat %q: %v", path, err)
				}
				return agent.ErrorResult("stat %q: %v", path, err)
			}
			if !info.IsDir() {
				return agent.ErrorResult("%q is not a directory", path)
			}
			scanRoot = resolved
		}
	}

	timeout := t.Timeout
	if timeout <= 0 {
		timeout = GlobTimeout
	}
	scanCtx, cancel := context.WithTimeout(ctx.Ctx, timeout)
	defer cancel()

	ignorer := newIgnorer(t.workspaceRoot(), useGitignore)
	if useGitignore {
		// A requested path that the repository scope excludes is the silent
		// empty result this tool must not produce. Name the rule and the
		// override instead of scanning a tree that the rest of the tools call
		// outside the workspace.
		scopeRel := rel(t.workspaceRoot(), scanRoot)
		if scopeRel != "." && scopeRel != "" {
			if excluded, reason := ignorer.exclusion(scopeRel, true); excluded {
				return agent.Result{
					Text: fmt.Sprintf(
						"%s is excluded by .gitignore (%s); no path was scanned. "+
							"Pass \"gitignore\": false to scan it, or target a path outside the rule.",
						scopeRel, reason),
					Details: map[string]any{
						"matches":       0,
						"pattern":       pattern,
						"path":          scopeRel,
						"ignored":       1,
						"ignored_paths": []map[string]any{{"path": scopeRel, "rule": reason}},
						"gitignore":     true,
					},
					Useless: false,
				}
			}
		}
	}
	matches, timedOut, exclusions, scanErr := t.scan(scanCtx, scanRoot, pattern, hidden, ignorer)
	if scanErr != nil {
		// The scan never entered the requested directory. Reporting "no files
		// matched" here is a factual claim about the workspace that nothing
		// observed: an unlistable root (a permission denial, a TCC denial on
		// macOS) produces exactly one failed open, and the model would conclude
		// the tree is empty.
		return agent.Result{
			Text: fmt.Sprintf(
				"scan failed: %v — the directory was never read, so no file was observed. "+
					"This is not evidence that the files do not exist.",
				scanErr),
			IsError:      true,
			FailureClass: agent.ToolFailureExecutionFailed,
		}
	}

	sort.SliceStable(matches, func(i, j int) bool {
		if matches[i].modTime.Equal(matches[j].modTime) {
			// A stable tiebreak keeps output deterministic across runs.
			return matches[i].rel < matches[j].rel
		}
		return matches[i].modTime.After(matches[j].modTime)
	})

	// Capture the total before slicing so the truncation notice can report
	// what the scan actually found.
	totalMatches := len(matches)
	truncated := totalMatches > limit
	if truncated {
		matches = matches[:limit]
	}

	var sb strings.Builder
	for _, match := range matches {
		if sb.Len() > 0 {
			sb.WriteByte('\n')
		}
		sb.WriteString(match.rel)
	}

	// The original's timeout notice exists because a partial result is
	// indistinguishable from a complete one. Say so instead of implying the
	// scan finished.
	if timedOut {
		if len(matches) == 0 {
			fmt.Fprintf(&sb, "\n\nglob timed out after %s before finding any matches — results are incomplete, "+
				"NOT proof of absence. Narrow the scan with a deeper \"path\".", timeout)
		} else {
			fmt.Fprintf(&sb, "\n\n[glob timed out after %s; showing %d of %d partial matches — results are incomplete]",
				timeout, len(matches), totalMatches)
		}
	} else if len(matches) == 0 {
		// A silent ignore rule is indistinguishable from an empty tree, and a
		// model will conclude the files do not exist. Name the exclusion and
		// the one argument that can override it; only do so when a path was
		// actually pruned, never as a generic disclaimer.
		text := "No files matched."
		if useGitignore {
			if note := exclusions.ignoredNote(); note != "" {
				text += " " + note
			}
		}
		details := map[string]any{
			"matches":   0,
			"pattern":   pattern,
			"path":      relativeToRoot(t.workspaceRoot(), scanRoot),
			"ignored":   exclusions.ignored,
			"excluded":  exclusions.builtin,
			"gitignore": useGitignore,
		}
		if paths := exclusions.ignoredDetails(); paths != nil {
			details["ignored_paths"] = paths
		}
		return agent.Result{
			Text:    text,
			Details: details,
			Useless: exclusions.ignored == 0,
		}
	}

	text := sb.String()
	if useGitignore {
		// A non-empty result still hides pruned subtrees. "44 matches" looks
		// like a complete tree even when .gitignore excluded a whole service
		// directory, and a model will conclude the missing tree does not
		// exist. Name the exclusion whenever a rule actually pruned a path.
		if note := exclusions.ignoredNote(); note != "" {
			text += "\n\n[" + note + "]"
		}
	}
	if truncated {
		text += fmt.Sprintf("\n\n[showing %d of %d matches — raise \"limit\" or narrow the pattern]", limit, totalMatches)
	}
	// The matched paths are structured as well as rendered: the claim audit
	// compares an answer's absence claim against what the run actually listed.
	paths := make([]string, 0, len(matches))
	for _, match := range matches {
		paths = append(paths, filepath.ToSlash(match.rel))
	}
	details := map[string]any{
		"matches":   len(matches),
		"pattern":   pattern,
		"path":      relativeToRoot(t.workspaceRoot(), scanRoot),
		"timedOut":  timedOut,
		"ignored":   exclusions.ignored,
		"excluded":  exclusions.builtin,
		"gitignore": useGitignore,
		"paths":     paths,
	}
	if ignoredPaths := exclusions.ignoredDetails(); ignoredPaths != nil {
		details["ignored_paths"] = ignoredPaths
	}
	return agent.Result{
		Text:    text,
		Details: details,
	}
}

// scan walks scanRoot and collects matches.
//
// It returns the matches found, whether the deadline was hit, and the scope
// decisions that pruned paths. The decisions are evidence for the caller: "no
// matches" must not be presented as an empty tree when the only reason is a
// rule, and a pruned scan is not a complete project inventory.
func (t *GlobTool) scan(ctx context.Context, scanRoot, pattern string, hidden bool, ignorer *ignorer) ([]globResult, bool, *scanExclusions, error) {
	var (
		matches  []globResult
		timedOut bool
	)
	exclusions := &scanExclusions{}
	// A model writes shell-style alternation because a shell would accept it.
	// Without expansion the pattern is a literal and matches nothing, which
	// reads as an empty tree and sends the model into a retry loop.
	patterns := expandBraces(pattern)

	walkErr := filepath.WalkDir(scanRoot, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			// A permission error or a vanished file is skipped, not fatal:
			// the rest of the tree is still worth reporting.
			if path == scanRoot {
				return err
			}
			return nil
		}
		select {
		case <-ctx.Done():
			timedOut = true
			return filepath.SkipAll
		default:
		}

		rel, relErr := filepath.Rel(t.workspaceRoot(), path)
		if relErr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)

		if entry.IsDir() {
			if path == scanRoot {
				return nil
			}
			// Prune built-in, hidden, and ignored directories before
			// descending: walking into node_modules is the single largest
			// glob cost.
			if isBuiltInExclude(entry.Name()) {
				// VCS and runtime-state metadata are never authored project
				// content. Their presence must not make an otherwise complete
				// recursive inventory look pruned, or an empty greenfield
				// workspace can never prove it has no source files.
				if !globMetadataDir(entry.Name()) {
					exclusions.addBuiltin()
				}
				return filepath.SkipDir
			}
			if !hidden && isHidden(entry.Name()) {
				return filepath.SkipDir
			}
			if ignorer.prunable(rel) {
				exclusions.addIgnored(rel, ignorer.explain(rel, true))
				return filepath.SkipDir
			}
			return nil
		}

		if !hidden && isHidden(entry.Name()) {
			return nil
		}
		if ignorer.ignored(rel, false) {
			exclusions.addIgnored(rel, ignorer.explain(rel, false))
			return nil
		}

		// Match against both the Root-relative path and the name alone, so a
		// pattern like "*.go" matches at any depth, as the model expects.
		if matchAnyGlob(patterns, rel) || matchAnyGlob(patterns, entry.Name()) {
			info, statErr := entry.Info()
			var modTime time.Time
			if statErr == nil {
				modTime = info.ModTime()
			}
			matches = append(matches, globResult{rel: rel, modTime: modTime})
		}
		return nil
	})
	if walkErr != nil {
		return matches, timedOut, exclusions, walkErr
	}
	return matches, timedOut || ctx.Err() != nil, exclusions, nil
}

// globBraceLimit caps the alternatives one pattern may expand to. A pattern is
// model input, so the expansion must stay bounded.
const globBraceLimit = 64

// expandBraces expands shell-style {a,b,c} alternation into concrete patterns.
//
// Glob syntax has no alternation. A pattern like "app/**/*.{ts,tsx}" is
// therefore a literal that matches nothing, and a model that receives "no
// files matched" concludes the directory is empty. Alternation nests, so the
// expansion recurses from the innermost group outward and stops at
// globBraceLimit.
func expandBraces(pattern string) []string {
	open, close := innermostBrace(pattern)
	if open < 0 {
		return []string{pattern}
	}
	out := make([]string, 0, 4)
	for _, alternative := range strings.Split(pattern[open+1:close], ",") {
		for _, expanded := range expandBraces(pattern[:open] + alternative + pattern[close+1:]) {
			out = append(out, expanded)
			if len(out) >= globBraceLimit {
				return out
			}
		}
	}
	return out
}

// innermostBrace returns the offsets of the first balanced {...} group, or
// -1 when the pattern has no group.
func innermostBrace(pattern string) (int, int) {
	open := -1
	for i := 0; i < len(pattern); i++ {
		switch pattern[i] {
		case '{':
			open = i
		case '}':
			if open >= 0 {
				return open, i
			}
		}
	}
	return -1, -1
}

// matchAnyGlob reports whether any expanded alternative matches name.
func matchAnyGlob(patterns []string, name string) bool {
	for _, pattern := range patterns {
		if matchGlob(pattern, name) {
			return true
		}
	}
	return false
}

// matchGlob reports whether a pattern matches a path.
//
// filepath.Match does not cross separators, so "**" is expanded into a
// recursive form: "**/" means zero or more directories, and a bare "**"
// matches any depth.
func matchGlob(pattern, name string) bool {
	if pattern == "" {
		return false
	}
	if !strings.Contains(pattern, "**") {
		return matchSegments(strings.Split(pattern, "/"), strings.Split(name, "/"))
	}

	// Split on "**" and require the literal segments around each "**" to
	// match a contiguous prefix/suffix, with the middle free to span
	// directories.
	parts := strings.Split(pattern, "**")
	if len(parts) == 2 {
		prefix, suffix := strings.TrimSuffix(parts[0], "/"), strings.TrimPrefix(parts[1], "/")
		nameParts := strings.Split(name, "/")
		if prefix == "" && suffix == "" {
			return true
		}
		if prefix == "" {
			return matchSuffix(suffix, nameParts)
		}
		if suffix == "" {
			return matchPrefix(prefix, nameParts)
		}
		return matchPrefix(prefix, nameParts) && matchSuffix(suffix, nameParts)
	}
	// More than one "**": fall back to a per-segment match that ignores the
	// recursive semantics. Rare in practice and still deterministic.
	return matchSegments(strings.Split(pattern, "/"), strings.Split(name, "/"))
}

// matchPrefix reports whether nameParts begins with prefix.
func matchPrefix(prefix string, nameParts []string) bool {
	parts := strings.Split(prefix, "/")
	if len(parts) > len(nameParts) {
		return false
	}
	return matchSegments(parts, nameParts[:len(parts)])
}

// matchSuffix reports whether nameParts ends with suffix.
func matchSuffix(suffix string, nameParts []string) bool {
	parts := strings.Split(suffix, "/")
	if len(parts) > len(nameParts) {
		return false
	}
	return matchSegments(parts, nameParts[len(nameParts)-len(parts):])
}

// matchSegments matches path segments one-to-one, honouring "*" within a
// segment but never letting it cross a separator.
func matchSegments(pattern, name []string) bool {
	if len(pattern) != len(name) {
		return false
	}
	for i := range pattern {
		ok, err := filepath.Match(pattern[i], name[i])
		if err != nil || !ok {
			return false
		}
	}
	return true
}

// relativeToRoot renders a path relative to root for display.
func relativeToRoot(root, path string) string {
	if rel, err := filepath.Rel(root, path); err == nil && rel != "." {
		return filepath.ToSlash(rel)
	}
	return ""
}

// globMetadataDir reports directories that hold VCS or runtime metadata rather
// than project source. They are still pruned from scans, but not reported as a
// coverage exclusion because no authored source can live there.
func globMetadataDir(name string) bool {
	switch name {
	case ".git", ".ohgo", ".agent-tx":
		return true
	default:
		return false
	}
}
