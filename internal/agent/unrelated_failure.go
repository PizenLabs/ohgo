package agent

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	failedGoPackage = regexp.MustCompile(`(?m)^\s*FAIL\s+(\S+)`)
	failedGoBuild   = regexp.MustCompile(`(?m)^\s*#\s+(\S+)`)
)

// unrelatedCheckFailure reports whether the only unrecovered failures are
// checks whose deterministically parsed failing packages are disjoint from the
// changed Go package directories, while a successful verification followed the
// last change.
//
// Unknown or truncated output returns false: an unattributed failure stays a
// review boundary. Suppressing the pending-failure veto never erases the
// failed diagnosis from the evidence ledger and never skips AssessBehavior.
func unrelatedCheckFailure(root string, turns []Turn, snapshot *TargetSnapshot, mutations MutationProvenance, evidence completionEvidence) bool {
	if len(evidence.pendingFailures) == 0 || root == "" {
		return false
	}
	if evidence.stagedUnverified > 0 || evidence.lastVerification < 0 || evidence.lastVerification < evidence.lastPotentialMutation {
		return false
	}
	for tool := range evidence.pendingFailures {
		if tool != "check" && tool != "bash" {
			return false
		}
	}
	module := goModulePath(root)
	if module == "" {
		return false
	}
	changed := goSourceDirectories(ObservedMutationPathsWithProvenance(root, turns, snapshot, mutations))
	if len(changed) == 0 {
		return false
	}
	failDirs, ok := failedCheckDirs(turns, module)
	if !ok || len(failDirs) == 0 {
		return false
	}
	for _, failed := range failDirs {
		for _, changedDir := range changed {
			if dirRelated(failed, changedDir) {
				return false
			}
		}
	}
	return true
}

// failedCheckDirs extracts the repository-relative directories of every
// executed check failure in the run. Any failure whose packages cannot be
// mapped to the module is unknown, not "unrelated".
func failedCheckDirs(turns []Turn, module string) ([]string, bool) {
	seen := map[string]bool{}
	var out []string
	found := false
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			if !outcome.Result.IsError || outcome.Refused() || outcome.Result.Rejected() {
				continue
			}
			if outcome.ToolName != "check" && outcome.ToolName != "bash" {
				continue
			}
			class := outcome.Result.FailureClass
			if class != ToolFailureVerification && class != ToolFailureExecutionFailed {
				continue
			}
			found = true
			text := outcome.Result.Text
			if details, ok := outcome.Result.Details.(map[string]any); ok {
				if raw, ok := details["checks"]; ok {
					text += "\n" + flattenCheckOutput(raw)
				}
			}
			matches := failedGoPackage.FindAllStringSubmatch(text, -1)
			matches = append(matches, failedGoBuild.FindAllStringSubmatch(text, -1)...)
			if len(matches) == 0 {
				return nil, false
			}
			parsed := 0
			for _, match := range matches {
				dir, ok := goPackageDir(match[1], module)
				if !ok {
					continue
				}
				parsed++
				if !seen[dir] {
					seen[dir] = true
					out = append(out, dir)
				}
			}
			if parsed == 0 {
				return nil, false
			}
		}
	}
	return out, found
}

func flattenCheckOutput(raw any) string {
	var b strings.Builder
	entries, ok := raw.([]map[string]any)
	if !ok {
		if anySlice, ok := raw.([]any); ok {
			for _, item := range anySlice {
				if entry, ok := item.(map[string]any); ok {
					if output, ok := entry["output"].(string); ok {
						b.WriteString("\n" + output)
					}
				}
			}
		}
		return b.String()
	}
	for _, entry := range entries {
		if output, ok := entry["output"].(string); ok {
			b.WriteString("\n" + output)
		}
	}
	return b.String()
}

func goModulePath(root string) string {
	data, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] == "module" {
			return fields[1]
		}
	}
	return ""
}

func goPackageDir(pkg, module string) (string, bool) {
	pkg = strings.TrimSpace(pkg)
	if pkg == "" {
		return "", false
	}
	if strings.HasPrefix(pkg, "./") {
		dir := strings.TrimSuffix(strings.TrimPrefix(pkg, "./"), "/...")
		return filepath.ToSlash(filepath.Clean(dir)), true
	}
	if pkg == module {
		return ".", true
	}
	if strings.HasPrefix(pkg, module+"/") {
		dir := strings.TrimSuffix(strings.TrimPrefix(pkg, module+"/"), "/...")
		return filepath.ToSlash(filepath.Clean(dir)), true
	}
	return "", false
}

func dirRelated(a, b string) bool {
	a = filepath.ToSlash(filepath.Clean(a))
	b = filepath.ToSlash(filepath.Clean(b))
	if a == b || a == "." || b == "." {
		return true
	}
	return strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}
