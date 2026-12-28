package cognition

import (
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/PizenLabs/ohgo/internal/agent"
)

// EnvironmentBlockerAttempts is the number of consecutive failed verification
// attempts with the same out-of-scope missing path that closes the boundary.
const EnvironmentBlockerAttempts = 2

// EnvironmentBlocker records repeated verification failures caused by a
// pre-existing missing path outside the current mutation scope.
type EnvironmentBlocker struct {
	// Attempts counts consecutive verification failures naming the same
	// missing out-of-scope paths.
	Attempts int `json:"attempts,omitempty"`
	// MissingPaths are the repository-relative paths the failure reported
	// absent and that no current mutation touched.
	MissingPaths []string `json:"missingPaths,omitempty"`
	// Check names the failed check command when one was available.
	Check string `json:"check,omitempty"`
	// Seq is the observation order of the latest matching failure.
	Seq int `json:"seq,omitempty"`
}

// blocking reports whether the blocker has crossed the consecutive-attempt
// threshold.
func (b *EnvironmentBlocker) blocking() bool {
	return b != nil && b.Attempts >= EnvironmentBlockerAttempts && len(b.MissingPaths) > 0
}

// Paths joins the missing paths for a concise reason.
func (b *EnvironmentBlocker) Paths() string {
	if b == nil {
		return ""
	}
	return strings.Join(b.MissingPaths, ", ")
}

// Reason is the compact actionable explanation used by sufficiency,
// conclusions, and the review footer.
func (b *EnvironmentBlocker) Reason() string {
	if b == nil {
		return ""
	}
	check := strings.TrimSpace(b.Check)
	if check == "" {
		check = "the workspace check"
	}
	paths := b.Paths()
	if paths == "" {
		paths = "a required prerequisite"
	}
	return fmt.Sprintf(
		"environment blocker: %s failed %d consecutive times on missing pre-existing path(s) outside the current change: %s",
		check, b.Attempts, paths)
}

// Remediation names the concrete next step instead of asking for the same
// failing full-workspace check again.
func (b *EnvironmentBlocker) Remediation() string {
	if b == nil {
		return "restore the missing prerequisite and re-run the check"
	}
	return fmt.Sprintf(
		"restore the missing path(s) %s in the workspace (or discard the shadow transaction if one staged a typechange), then re-run the check; do not repeat the unchanged full workspace check",
		b.Paths())
}

// isVerificationFailureOutcome reports whether an error outcome is a failed
// verification attempt rather than an ordinary capability or command error.
func isVerificationFailureOutcome(outcome agent.ToolOutcome) bool {
	if outcome.Refused() || outcome.Result.NegativeObservation() || outcome.Result.Exhausted != nil {
		return false
	}
	if outcome.Result.FailureClass == agent.ToolFailureVerification || outcome.Result.Diagnosis != nil {
		return true
	}
	return (outcome.ToolName == "check" || outcome.ToolName == "verify") &&
		outcome.Result.Executes && outcome.Result.Finished
}

// observeEnvironmentBlocker records or advances the environment-blocker state
// for a failed verification. A different failure or a usable pass clears it.
func (s *EvidenceState) observeEnvironmentBlocker(outcome agent.ToolOutcome, details map[string]any, seq int) {
	if s == nil {
		return
	}
	text := verificationFailureText(outcome, details)
	missing := missingPathsFromFailureText(text)
	if len(missing) == 0 || !failureSolelyMissingPaths(text) {
		s.EnvironmentBlocker = nil
		return
	}
	mutated, unattributed := s.mutatedPaths()
	if unattributed {
		// Without an attributable mutation scope the runtime cannot prove the
		// missing path is pre-existing and out of scope.
		s.EnvironmentBlocker = nil
		return
	}
	outOfScope := make([]string, 0, len(missing))
	for _, path := range missing {
		if pathRelatedToMutation(path, mutated) {
			continue
		}
		outOfScope = append(outOfScope, path)
	}
	if len(outOfScope) == 0 {
		s.EnvironmentBlocker = nil
		return
	}
	sort.Strings(outOfScope)
	outOfScope = uniqueStrings(outOfScope)
	check := verificationFailureCommand(outcome, details)
	if current := s.EnvironmentBlocker; current != nil &&
		equalStrings(current.MissingPaths, outOfScope) {
		current.Attempts++
		if check != "" {
			current.Check = check
		}
		current.Seq = seq
		return
	}
	s.EnvironmentBlocker = &EnvironmentBlocker{
		Attempts:     1,
		MissingPaths: outOfScope,
		Check:        check,
		Seq:          seq,
	}
}

// verificationFailureText collects the full failure output from the result
// text and structured check results.
func verificationFailureText(outcome agent.ToolOutcome, details map[string]any) string {
	var sb strings.Builder
	sb.WriteString(outcome.Result.Text)
	appendCheckOutputs := func(raw any) {
		switch list := raw.(type) {
		case []map[string]any:
			for _, item := range list {
				if output := detailString(item, "output"); output != "" {
					sb.WriteByte('\n')
					sb.WriteString(output)
				}
			}
		case []any:
			for _, entry := range list {
				if item, ok := entry.(map[string]any); ok {
					if output := detailString(item, "output"); output != "" {
						sb.WriteByte('\n')
						sb.WriteString(output)
					}
				}
			}
		}
	}
	if details != nil {
		appendCheckOutputs(details["checks"])
		if verification, ok := details["verification"].(map[string]any); ok {
			appendCheckOutputs(verification["checks"])
			appendCheckOutputs(verification["evidence"])
		}
	}
	return sb.String()
}

// verificationFailureCommand extracts the failed check command/name.
func verificationFailureCommand(outcome agent.ToolOutcome, details map[string]any) string {
	if outcome.Result.Verification != nil {
		if command := strings.TrimSpace(outcome.Result.Verification.Command); command != "" {
			return command
		}
	}
	if outcome.Result.Diagnosis != nil {
		if command := strings.TrimSpace(outcome.Result.Diagnosis.Command); command != "" {
			return command
		}
	}
	if details != nil {
		if command := detailString(details, "command"); command != "" {
			return command
		}
		if name := failedCheckDetailName(details); name != "" {
			return name
		}
	}
	if outcome.ToolName != "" {
		return outcome.ToolName
	}
	return ""
}

// failedCheckDetailName extracts the first FAIL check command/name from a
// check tool's structured details.
func failedCheckDetailName(details map[string]any) string {
	add := func(item map[string]any) string {
		status := strings.ToUpper(strings.TrimSpace(detailString(item, "status")))
		if status != "FAIL" && status != "FAILED" {
			return ""
		}
		for _, key := range []string{"command", "name", "target", "kind"} {
			if value := detailString(item, key); value != "" {
				return value
			}
		}
		return ""
	}
	switch list := details["checks"].(type) {
	case []map[string]any:
		for _, item := range list {
			if name := add(item); name != "" {
				return name
			}
		}
	case []any:
		for _, entry := range list {
			if item, ok := entry.(map[string]any); ok {
				if name := add(item); name != "" {
					return name
				}
			}
		}
	}
	if verification, ok := details["verification"].(map[string]any); ok {
		return failedCheckDetailName(verification)
	}
	return ""
}

var (
	missingPathSignalPattern = regexp.MustCompile(`(?i)(no such file or directory|does not exist|couldn't read|could not read|cannot find|failed to open|missing (?:file|asset|path|input)|enoent)`)
	pathCandidatePattern     = regexp.MustCompile(`[A-Za-z0-9_.@+\-]+(?:/[A-Za-z0-9_.@+\-]+)+|[A-Za-z0-9_@+\-]+\.[A-Za-z][A-Za-z0-9]{0,7}`)
	failureSourcePattern     = regexp.MustCompile(`-->\s*([^\s:]+)`)
)

// missingPathsFromFailureText extracts repository-relative paths named by a
// missing-file failure output.
//
// rustc reports include_str!/include_bytes! failures as
// "couldn't read `crate/src/../assets/x`: No such file or directory" and may
// print the relative "../assets/x" path against the source file it names on
// the following "--> crate/src/lib.rs:line:col" line. Resolving that relative
// path against the source path keeps the missing asset repository-relative so
// it matches the pre-existing out-of-scope check.
func missingPathsFromFailureText(text string) []string {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	seen := map[string]bool{}
	var paths []string
	for i, line := range lines {
		if !missingPathSignalPattern.MatchString(line) {
			continue
		}
		sourcePath := nearbyFailureSource(lines, i)
		for _, candidate := range pathCandidatePattern.FindAllString(line, -1) {
			path := cleanFailurePath(candidate, sourcePath)
			if path == "" || seen[path] {
				continue
			}
			seen[path] = true
			paths = append(paths, path)
		}
	}
	sort.Strings(paths)
	return paths
}

// nearbyFailureSource finds the source file a rustc diagnostic refers to. The
// arrow line usually follows the error line, but accept a preceding one too.
func nearbyFailureSource(lines []string, index int) string {
	for _, offset := range []int{1, 2, 3, -1} {
		i := index + offset
		if i < 0 || i >= len(lines) {
			continue
		}
		if match := failureSourcePattern.FindStringSubmatch(lines[i]); len(match) == 2 {
			return match[1]
		}
	}
	return ""
}

// failureSolelyMissingPaths reports whether every error-level diagnostic in
// text is a missing-file error (plus cargo's summary lines). A failure that
// also reports a compile/type error is not an environment blocker: the change
// or workspace code must stay a review boundary.
func failureSolelyMissingPaths(text string) bool {
	sawMissing := false
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(raw), "|"))
		if line == "" {
			continue
		}
		lower := strings.ToLower(line)
		switch {
		case strings.HasPrefix(lower, "error:"), strings.HasPrefix(lower, "fatal error:"):
			if missingPathSignalPattern.MatchString(line) {
				sawMissing = true
				continue
			}
			// cargo wraps the real diagnostics with a count summary.
			if strings.HasPrefix(lower, "error: could not compile") ||
				strings.HasPrefix(lower, "error: aborting due") ||
				strings.HasPrefix(lower, "error: build failed") {
				continue
			}
			return false
		case strings.HasPrefix(lower, "error["):
			return false
		case strings.HasPrefix(line, "# ") && strings.Contains(line, ":"):
			// `# package` is the Go compiler's diagnostic heading followed by
			// concrete file errors on subsequent lines.
			return false
		case strings.HasPrefix(line, "FAIL ") || strings.HasPrefix(line, "FAIL\t"):
			return false
		}
	}
	return sawMissing
}

// cleanFailurePath filters command tokens and normalizes a candidate path. A
// relative parent path is resolved against the diagnostic source path when one
// is available, then reduced to a clean repository-relative path.
func cleanFailurePath(candidate, sourcePath string) string {
	path := strings.Trim(strings.TrimSpace(candidate), "`'\",;:()[]{}<>")
	if path == "" || strings.Contains(path, "://") || strings.HasPrefix(path, "-") {
		return ""
	}
	lower := strings.ToLower(path)
	switch lower {
	case "no", "such", "file", "directory", "os", "error", "errno", "code", "exit", "failed", "failure":
		return ""
	}
	// Version numbers and dotted identifiers are not repository paths.
	if !strings.Contains(path, "/") && !strings.ContainsAny(path, "_@+") {
		first := path[0]
		if first >= '0' && first <= '9' {
			return ""
		}
	}
	path = strings.ReplaceAll(path, "\\", "/")
	cleaned := filepath.ToSlash(filepath.Clean(path))
	if strings.HasPrefix(cleaned, "../") && sourcePath != "" {
		source := filepath.ToSlash(filepath.Clean(strings.TrimSpace(sourcePath)))
		if source != "." && source != "" && !strings.HasPrefix(source, "../") && !strings.HasPrefix(source, "/") {
			cleaned = filepath.ToSlash(filepath.Clean(filepath.Join(filepath.Dir(source), cleaned)))
		}
	}
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return ""
	}
	return cleaned
}

// mutatedPaths returns the committed and staged mutation paths currently in
// the evidence state, plus whether an unattributed mutation exists.
func (s *EvidenceState) mutatedPaths() (map[string]bool, bool) {
	out := map[string]bool{}
	if s == nil {
		return out, false
	}
	for _, item := range s.Items {
		if !isMutationEvidence(item) && !strings.HasPrefix(item.ID, "mutation:journal:") {
			continue
		}
		path := cleanPath(item.Source.Path)
		if path == "" && strings.HasPrefix(item.ID, "mutation:journal:") {
			path = cleanPath(strings.TrimPrefix(item.ID, "mutation:journal:"))
		}
		if path == "" {
			return out, true
		}
		out[path] = true
	}
	return out, false
}

// pathRelatedToMutation reports whether a missing path is the same as, or
// contains/is contained by, a changed path. Such a failure could have been
// caused by the current change and is not a pre-existing environment blocker.
func pathRelatedToMutation(path string, mutated map[string]bool) bool {
	path = strings.Trim(path, "/")
	for changed := range mutated {
		changed = strings.Trim(changed, "/")
		if path == changed ||
			strings.HasPrefix(path, changed+"/") ||
			strings.HasPrefix(changed, path+"/") {
			return true
		}
	}
	return false
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// metadataOnlyMutation reports whether the state's current mutation paths are
// all release/documentation metadata.
func (s *EvidenceState) metadataOnlyMutation() bool {
	paths, unattributed := s.mutatedPaths()
	if unattributed || len(paths) == 0 {
		return false
	}
	list := make([]string, 0, len(paths))
	for path := range paths {
		list = append(list, path)
	}
	return agent.MetadataOnlyPaths(list)
}

// metadataTransaction summarizes one active transaction whose every staged
// change is release/documentation metadata with no typechange.
type metadataTransaction struct {
	TxID     string
	Paths    []string
	LastSeq  int
	Command  string
	Verified bool
}

// metadataOnlyTransaction reports the single active transaction when every
// current mutation is staged metadata inside it, no path is a typechange, and
// no host/unattributed edit or out-of-scope path exists. A task-specific check
// recorded after the latest staged change also supplies the receipt command.
// Verification recorded by the same outcome as the staged mutation is ordered
// after it: the outcome's receipt names both the change and the check it ran.
// Requiring a strictly larger sequence excluded every same-outcome receipt, so
// a metadata-only release script followed by a failing full workspace check
// alternated between verified and UNRESOLVED instead of BLOCKED_ENV.
func (s *EvidenceState) metadataOnlyTransaction() (metadataTransaction, bool) {
	var result metadataTransaction
	if s == nil {
		return result, false
	}
	seenTx := map[string]bool{}
	paths := make([]string, 0)
	for _, item := range s.Items {
		if !isMutationEvidence(item) && !strings.HasPrefix(item.ID, "mutation:journal:") {
			continue
		}
		if item.Status == StatusRequired || item.Status == StatusUnknown {
			continue
		}
		txID := strings.TrimSpace(item.Source.TransactionID)
		path := cleanPath(item.Source.Path)
		if path == "" && strings.HasPrefix(item.ID, "mutation:journal:") {
			path = cleanPath(strings.TrimPrefix(item.ID, "mutation:journal:"))
		}
		if txID == "" || path == "" || item.Source.TypeChange {
			return metadataTransaction{}, false
		}
		seenTx[txID] = true
		paths = appendUnique(paths, path)
		if item.Seq > result.LastSeq {
			result.LastSeq = item.Seq
		}
	}
	if len(seenTx) != 1 || len(paths) == 0 || !agent.MetadataOnlyPaths(paths) {
		return metadataTransaction{}, false
	}
	for txID := range seenTx {
		result.TxID = txID
	}
	sort.Strings(paths)
	result.Paths = paths
	for _, item := range s.Items {
		if item.Status != StatusKnown || !isVerificationEvidenceItem(item) ||
			!item.Source.TaskSpecific || !item.Executed || item.Seq < result.LastSeq ||
			strings.TrimSpace(item.Source.TransactionID) != result.TxID {
			continue
		}
		result.Verified = true
		command := strings.TrimSpace(item.Source.Command)
		if command == "" {
			command = verificationCommandFromTarget(item.Source.Target)
		}
		if command != "" {
			result.Command = command
		} else {
			result.Command = "task-specific check"
		}
	}
	sort.Strings(paths)
	return result, result.Verified
}

// verificationCommandFromTarget recovers the command primary from a persisted
// TargetIdentity.Key() when a receipt predates Source.Command.
func verificationCommandFromTarget(target string) string {
	parts := strings.Split(target, "\x00")
	if len(parts) >= 3 && strings.TrimSpace(parts[0]) == "command" {
		return strings.TrimSpace(parts[2])
	}
	return ""
}

// blockedEnvironmentSummary renders the clean report for a verified
// metadata-only transaction whose full workspace check is blocked by a
// pre-existing environment defect. It names what succeeded, the exact missing
// paths, and the transaction resolution commands instead of treating the
// staged edit as a failed verification.
func (b *EnvironmentBlocker) blockedEnvironmentSummary(tx metadataTransaction) string {
	if b == nil {
		return ""
	}
	check := strings.TrimSpace(b.Check)
	if check == "" {
		check = "the workspace check"
	}
	staged := "staged files"
	if len(tx.Paths) > 0 {
		staged = strings.Join(tx.Paths, ", ")
	}
	passed := strings.TrimSpace(tx.Command)
	if passed == "" {
		passed = "task-specific check"
	}
	lines := []string{
		fmt.Sprintf("BLOCKED_ENV: staged in tx, ready for commit pending env fix (%s).", tx.TxID),
		fmt.Sprintf("Staged: %s (metadata-only; 0 typechanges, 0 out-of-scope edits).", staged),
		fmt.Sprintf("Passed: %s.", passed),
		fmt.Sprintf("Environment blocker: %s failed on missing pre-existing path(s) outside the current change: %s.", check, b.Paths()),
		fmt.Sprintf("Next: restore %s, then commit with `tx commit %s` (or discard with `tx abort %s`) and re-run %s.",
			b.Paths(), tx.TxID, tx.TxID, check),
	}
	return strings.Join(lines, "\n")
}

// verificationUsable reports whether a successful outcome is acceptable as a
// verification receipt. Standard checks are always usable; a task-specific
// check script is usable only for a metadata-only mutation.
func (s *EvidenceState) verificationUsable(outcome agent.ToolOutcome) bool {
	if outcome.Result.Verification == nil || !outcome.Result.Verification.TaskSpecific {
		return true
	}
	return s.metadataOnlyMutation()
}
