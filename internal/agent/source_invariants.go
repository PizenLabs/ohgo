package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/security"
)

// uiSourceExtensions are the web/UI source files whose activation handlers
// make a control stateful. A handler in a build script or Go server is not a
// rendered control.
var uiSourceExtensions = map[string]bool{
	".html": true, ".htm": true,
	".js": true, ".mjs": true, ".cjs": true, ".jsx": true,
	".ts": true, ".tsx": true, ".vue": true, ".svelte": true, ".astro": true,
}

// sourceInvariantChunk bounds one read while scanning changed source for a
// completion invariant. The overlap keeps a marker split across a chunk
// boundary detectable.
const (
	sourceInvariantChunk   = 64 * 1024
	sourceInvariantOverlap = 512
)

// redactionPlaceholderIssue reports a changed source file that still contains
// a secret-boundary redaction marker the run introduced. Such a marker belongs
// in a model-visible tool result, never in the workspace: persisting it
// publishes a placeholder where a real value belongs.
//
// Only markers the run's own diff added (or that exist in a file the run
// created) count. A file that already documented the marker — for example a
// changelog quoting it — did not persist a new placeholder when an unrelated
// line changed, so editing it must not block completion. A marker added by an
// earlier edit and removed by a later one is gone from the final file and also
// does not block.
func redactionPlaceholderIssue(root string, paths []string, turns []Turn, provenance MutationProvenance) string {
	if strings.TrimSpace(root) == "" {
		return ""
	}
	introduced := introducedSourceLines(root, turns)
	for _, rel := range inspectedSourcePaths(root, paths) {
		full := pathForSourcePath(root, rel)
		flagged := false
		if added := introduced[rel]; strings.TrimSpace(added) != "" &&
			security.ContainsSecretMarker([]byte(added)) {
			flagged = fileMatches(full, security.ContainsSecretMarker)
		}
		if !flagged && provenanceAddedPath(provenance, rel) {
			flagged = fileMatches(full, security.ContainsSecretMarker)
		}
		if flagged {
			return fmt.Sprintf(
				"the changed source still contains a secret-boundary placeholder marker ($$SECRETn$$) in %s; "+
					"replace it with the real value or remove it before completing", rel)
		}
	}
	return ""
}

// statefulUIInteractionIssue reports web source that introduced a stateful
// control without a live interaction assertion after the last change. A
// geometry, appearance, content, or motion check proves what the page
// rendered, never that a control performed its state transition.
//
// Only changed or added lines count (or a newly created file). An edit to a
// pre-existing script that leaves its event handlers untouched did not
// introduce a stateful control, so it must not demand a click test for
// unrelated work.
const interactionRequiredPrefix = "the changed source implements stateful UI controls"

func statefulUIInteractionIssue(root string, paths []string, evidence completionEvidence, turns []Turn, provenance MutationProvenance) string {
	if strings.TrimSpace(root) == "" {
		return ""
	}
	introduced := introducedSourceLines(root, turns)
	var stateful []string
	for _, rel := range inspectedSourcePaths(root, paths) {
		if !uiSourceExtensions[strings.ToLower(filepath.Ext(rel))] {
			continue
		}
		found := false
		switch added := introduced[rel]; {
		case strings.TrimSpace(added) != "":
			found = contract.HasStatefulUIEvent(added)
		case provenanceAddedPath(provenance, rel):
			found = fileMatches(pathForSourcePath(root, rel), contract.HasStatefulUIEventBytes)
		}
		if found {
			stateful = append(stateful, rel)
		}
	}
	if len(stateful) == 0 {
		return ""
	}
	for _, record := range evidence.verificationsAfter(evidence.lastPotentialMutation) {
		if recordProvesInteraction(record.evidence) {
			return ""
		}
	}
	sort.Strings(stateful)
	const maxNamed = 3
	named := stateful
	if len(named) > maxNamed {
		named = named[:maxNamed]
	}
	label := strings.Join(named, ", ")
	if len(stateful) > maxNamed {
		label += fmt.Sprintf(" (+%d more)", len(stateful)-maxNamed)
	}
	return fmt.Sprintf(
		interactionRequiredPrefix+" (%s) but no live interaction assertion verified their state transition; "+
			"use browser_live to act on a control and assert the resulting state, or declare a deterministic verify script check with assertion=interaction", label)
}

// introducedSourceLines collects the added diff lines per mutated path from
// the run's structured mutation results. It reads the runtime's own unified
// diff, never model prose.
func introducedSourceLines(root string, turns []Turn) map[string]string {
	out := map[string]string{}
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			if outcome.Result.IsError {
				continue
			}
			diff := detailString(outcome.Result.Details, "diff")
			if diff == "" {
				diff = detailString(outcome.Result.Details, "content_delta")
			}
			if diff == "" {
				continue
			}
			if byPath := diffAddedLinesByPath(diff); len(byPath) > 0 {
				for rawPath, added := range byPath {
					rel, ok := repositoryRelative(root, rawPath)
					if !ok || strings.TrimSpace(added) == "" {
						continue
					}
					out[rel] = appendIntroducedLines(out[rel], added)
				}
				continue
			}
			added := contract.DiffAddedLines(diff)
			if strings.TrimSpace(added) == "" {
				continue
			}
			for _, rel := range introducedDiffPaths(root, outcome) {
				out[rel] = appendIntroducedLines(out[rel], added)
			}
		}
	}
	return out
}

func appendIntroducedLines(previous, added string) string {
	if previous != "" {
		return previous + "\n" + added
	}
	return added
}

// diffAddedLinesByPath splits a multi-file unified diff (the journal's
// canonical workspace observation) into added lines per path. A hunk-only
// single-file diff carries no file headers and returns nil so the caller can
// attribute it to the outcome's own path instead.
func diffAddedLinesByPath(diff string) map[string]string {
	const (
		headerBody = iota
		headerExpectMinus
		headerExpectPlus
	)
	var out map[string]string
	current := ""
	state := headerBody
	for _, line := range strings.Split(diff, "\n") {
		switch state {
		case headerExpectMinus:
			if strings.HasPrefix(line, "--- ") {
				state = headerExpectPlus
				continue
			}
			state = headerBody
		case headerExpectPlus:
			if strings.HasPrefix(line, "+++ ") {
				path := strings.TrimSpace(strings.TrimPrefix(line, "+++ "))
				path = strings.TrimPrefix(path, "b/")
				if path == "/dev/null" || path == "" {
					current = ""
				} else {
					current = path
				}
				state = headerBody
				continue
			}
			current = ""
			state = headerBody
		}
		if strings.HasPrefix(line, "diff --git ") {
			current = ""
			state = headerExpectMinus
			continue
		}
		if current == "" || !strings.HasPrefix(line, "+") {
			continue
		}
		if out == nil {
			out = map[string]string{}
		}
		out[current] = appendIntroducedLines(out[current], line[1:]+"\n")
	}
	return out
}

func introducedDiffPaths(root string, outcome ToolOutcome) []string {
	var raw []string
	if path := detailString(outcome.Result.Details, "path"); path != "" {
		raw = append(raw, path)
	}
	if len(raw) == 0 {
		raw = append(raw, outcome.Result.AffectedPaths...)
	}
	if len(raw) == 0 {
		for _, key := range []string{"file", "target"} {
			if path := detailString(outcome.Result.Details, key); path != "" {
				raw = append(raw, path)
			}
		}
	}
	var out []string
	seen := map[string]bool{}
	for _, path := range raw {
		rel, ok := repositoryRelative(root, path)
		if !ok || seen[rel] {
			continue
		}
		seen[rel] = true
		out = append(out, rel)
	}
	return out
}

func provenanceAddedPath(provenance MutationProvenance, rel string) bool {
	for _, change := range provenance.Changes {
		if change.Status != "A" {
			continue
		}
		path := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(change.Path)), "./")
		if path == rel {
			return true
		}
	}
	return false
}

// contractRequiresInteraction reports whether the contract already names an
// interaction observation. When it does, AssessBehavior owns the requirement
// and the source invariant must not duplicate its review reason.
func contractRequiresInteraction(requirements []contract.VerificationRequirement) bool {
	for _, requirement := range requirements {
		if requirement.Observation == contract.ObserveInteraction {
			return true
		}
	}
	return false
}

// inspectedSourcePaths returns the attributable mutated source paths that
// exist on disk, excluding runtime-owned state.
func inspectedSourcePaths(root string, paths []string) []string {
	out := make([]string, 0, len(paths))
	seen := map[string]bool{}
	for _, raw := range paths {
		rel := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(raw)), "./")
		if rel == "" || seen[rel] || isRuntimeArtifactPath(rel) {
			continue
		}
		info, err := os.Stat(pathForSourcePath(root, rel))
		if err != nil || info.IsDir() {
			continue
		}
		seen[rel] = true
		out = append(out, rel)
	}
	return out
}

func pathForSourcePath(root, rel string) string {
	return filepath.Join(root, filepath.FromSlash(rel))
}

// fileMatches streams path in bounded chunks and reports whether match sees a
// match in any window. It never loads the whole file into memory.
func fileMatches(path string, match func([]byte) bool) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = file.Close() }()
	buf := make([]byte, sourceInvariantChunk+sourceInvariantOverlap)
	carry := 0
	for {
		n, readErr := file.Read(buf[carry:])
		if n > 0 {
			window := buf[:carry+n]
			if match(window) {
				return true
			}
			keep := sourceInvariantOverlap
			if len(window) < keep {
				keep = len(window)
			}
			copy(buf[:keep], window[len(window)-keep:])
			carry = keep
		}
		if readErr != nil {
			return false
		}
	}
}

// InteractionBlockedByEnvironment reports that a stateful-UI interaction
// requirement could not be verified because the browser runner is unavailable.
// It never lets a static check stand in for the interaction: the caller maps
// this to a resumable BLOCKED_ENV outcome with the missing-runner reason.
func InteractionBlockedByEnvironment(reason string, turns []Turn) (string, bool) {
	if !strings.Contains(reason, interactionRequiredPrefix) &&
		!strings.Contains(strings.ToLower(reason), "interaction") {
		return "", false
	}
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			if outcome.ToolName == "browser_live" &&
				outcome.Result.FailureClass == ToolFailureEnvironmentUnavailable {
				return strings.TrimSpace(outcome.Result.Text), true
			}
		}
	}
	return "", false
}
