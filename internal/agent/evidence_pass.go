package agent

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Bounds for the final evidence pass. A summary is a bounded checkpoint of
// what the run actually observed, never a transcript.
const (
	maxFinalEvidenceChecks  = 8
	maxFinalEvidenceConsole = 8
	maxFinalEvidenceDiffs   = 16
	maxFinalEvidenceText    = 200
)

// EvidenceSample is one structured runtime proof captured by the final
// evidence pass: a check/command status, HTTP status, or exit code.
type EvidenceSample struct {
	Tool       string `json:"tool,omitempty"`
	Target     string `json:"target,omitempty"`
	Status     string `json:"status,omitempty"`
	HTTPStatus int    `json:"httpStatus,omitempty"`
	ExitCode   *int   `json:"exitCode,omitempty"`
	Detail     string `json:"detail,omitempty"`
}

// DiffSummary is the bounded shape of one changed path in the actual diff.
type DiffSummary struct {
	Path    string `json:"path"`
	Added   int    `json:"added,omitempty"`
	Removed int    `json:"removed,omitempty"`
}

// OracleFit records one repair diff that appears to hardcode the failing
// check's input and expected literals in a conditional instead of
// implementing the requested behavior. It is a deterministic diff scan, never
// a model judgement.
type OracleFit struct {
	Path     string `json:"path,omitempty"`
	Line     string `json:"line,omitempty"`
	Actual   string `json:"actual,omitempty"`
	Expected string `json:"expected,omitempty"`
	// Basis records why the fit was detected: literal_pair (both failing
	// literals in one conditional or lookup), retained_expected (a previously
	// fitted hardcode was rewritten to a broader branch/table that still uses
	// the expected literal), or truncated_diff (abbreviated diff where the
	// actual literal is unavailable).
	Basis string `json:"basis,omitempty"`
}

// FinalEvidence is the deterministic evidence-gathering pass the runtime
// records before a conclusion: HTTP statuses, exit codes, structured console
// errors, and the actual diff summary. It is derived from tool results, never
// from model prose, and it never claims a proof the runtime did not observe.
type FinalEvidence struct {
	Checks        []EvidenceSample `json:"checks,omitempty"`
	ConsoleErrors []string         `json:"consoleErrors,omitempty"`
	Diffs         []DiffSummary    `json:"diffs,omitempty"`
	// OracleFits lists repair diff lines that hardcode the failing check's
	// input and expected literals in a conditional. Non-empty means the
	// verifier was fitted to the check instead of the behavior.
	OracleFits []OracleFit `json:"oracleFits,omitempty"`
}

// Empty reports whether the summary holds no observed evidence.
func (f FinalEvidence) Empty() bool {
	return len(f.Checks) == 0 && len(f.ConsoleErrors) == 0 && len(f.Diffs) == 0 && len(f.OracleFits) == 0
}

// Clone returns a deep copy of the evidence summary, including exit-code
// pointers and slices, so a task clone or checkpoint snapshot cannot alias the
// live conclusion.
func (f FinalEvidence) Clone() FinalEvidence {
	out := f
	out.Checks = make([]EvidenceSample, len(f.Checks))
	for i, sample := range f.Checks {
		if sample.ExitCode != nil {
			code := *sample.ExitCode
			sample.ExitCode = &code
		}
		out.Checks[i] = sample
	}
	out.ConsoleErrors = append([]string(nil), f.ConsoleErrors...)
	out.Diffs = append([]DiffSummary(nil), f.Diffs...)
	out.OracleFits = append([]OracleFit(nil), f.OracleFits...)
	return out
}

// Normalized returns a bounded, deduplicated copy. Callers use it at every
// persistence boundary so a hand-built or legacy conclusion cannot store an
// unbounded FinalEvidence, and repeated resumes cannot accumulate records.
func (f FinalEvidence) Normalized() FinalEvidence {
	var out FinalEvidence
	seenChecks := map[string]bool{}
	for _, sample := range f.Checks {
		if len(out.Checks) >= maxFinalEvidenceChecks {
			break
		}
		sample.Tool = boundEvidenceText(sample.Tool)
		sample.Target = boundEvidenceText(sample.Target)
		sample.Status = boundEvidenceText(sample.Status)
		sample.Detail = boundEvidenceText(sample.Detail)
		key := sample.Tool + "|" + sample.Target + "|" + sample.Status + "|" +
			strconv.Itoa(sample.HTTPStatus) + "|" + exitCodeKey(sample.ExitCode)
		if seenChecks[key] {
			continue
		}
		seenChecks[key] = true
		out.Checks = append(out.Checks, sample)
	}
	seenConsole := map[string]bool{}
	for _, message := range f.ConsoleErrors {
		if len(out.ConsoleErrors) >= maxFinalEvidenceConsole {
			break
		}
		message = boundEvidenceText(message)
		if message == "" || seenConsole[message] {
			continue
		}
		seenConsole[message] = true
		out.ConsoleErrors = append(out.ConsoleErrors, message)
	}
	seenDiffs := map[string]bool{}
	for _, diff := range f.Diffs {
		if len(out.Diffs) >= maxFinalEvidenceDiffs {
			break
		}
		diff.Path = boundEvidenceText(diff.Path)
		if diff.Path == "" || seenDiffs[diff.Path] {
			continue
		}
		seenDiffs[diff.Path] = true
		if diff.Added < 0 {
			diff.Added = 0
		}
		if diff.Removed < 0 {
			diff.Removed = 0
		}
		out.Diffs = append(out.Diffs, diff)
	}
	seenFits := map[string]bool{}
	for _, fit := range f.OracleFits {
		if len(out.OracleFits) >= maxOracleFits {
			break
		}
		fit.Path = boundEvidenceText(fit.Path)
		fit.Line = boundEvidenceText(fit.Line)
		fit.Actual = boundEvidenceText(fit.Actual)
		fit.Expected = boundEvidenceText(fit.Expected)
		fit.Basis = boundEvidenceText(fit.Basis)
		if fit.Line == "" || fit.Expected == "" {
			continue
		}
		key := fit.Path + "|" + fit.Line + "|" + fit.Actual + "|" + fit.Expected + "|" + fit.Basis
		if seenFits[key] {
			continue
		}
		seenFits[key] = true
		out.OracleFits = append(out.OracleFits, fit)
	}
	return out
}

// Label renders the final evidence as one bounded stable line.
func (f FinalEvidence) Label() string {
	if f.Empty() {
		return ""
	}
	parts := make([]string, 0, 3)
	if len(f.Checks) > 0 {
		statuses := make([]string, 0, len(f.Checks))
		for _, check := range f.Checks {
			item := check.Status
			if item == "" {
				item = "observed"
			}
			if check.Target != "" {
				item = check.Target + "=" + item
			}
			if check.HTTPStatus != 0 {
				item += fmt.Sprintf(" HTTP %d", check.HTTPStatus)
			}
			if check.ExitCode != nil {
				item += fmt.Sprintf(" exit %d", *check.ExitCode)
			}
			statuses = append(statuses, item)
		}
		parts = append(parts, "checks: "+strings.Join(statuses, ", "))
	}
	if len(f.ConsoleErrors) > 0 {
		parts = append(parts, fmt.Sprintf("%d console error(s)", len(f.ConsoleErrors)))
	}
	if len(f.Diffs) > 0 {
		changed := make([]string, 0, len(f.Diffs))
		for _, diff := range f.Diffs {
			item := diff.Path
			if diff.Added > 0 || diff.Removed > 0 {
				item += fmt.Sprintf(" (+%d/-%d)", diff.Added, diff.Removed)
			}
			changed = append(changed, item)
		}
		parts = append(parts, "diff: "+strings.Join(changed, ", "))
	}
	if len(f.OracleFits) > 0 {
		parts = append(parts, fmt.Sprintf("%d suspected oracle hardcode(s)", len(f.OracleFits)))
	}
	return strings.Join(parts, " · ")
}

// SummarizeFinalEvidence extracts the bounded final evidence pass from the
// run's observed turns.
func SummarizeFinalEvidence(turns []Turn) FinalEvidence {
	var summary FinalEvidence
	seenChecks := map[string]bool{}
	seenConsole := map[string]bool{}
	seenDiffs := map[string]bool{}
	addCheck := func(sample EvidenceSample) {
		if len(summary.Checks) >= maxFinalEvidenceChecks {
			return
		}
		sample.Tool = boundEvidenceText(sample.Tool)
		sample.Target = boundEvidenceText(sample.Target)
		sample.Status = boundEvidenceText(sample.Status)
		sample.Detail = boundEvidenceText(sample.Detail)
		key := sample.Tool + "|" + sample.Target + "|" + sample.Status + "|" +
			strconv.Itoa(sample.HTTPStatus) + "|" + exitCodeKey(sample.ExitCode)
		if seenChecks[key] {
			return
		}
		seenChecks[key] = true
		summary.Checks = append(summary.Checks, sample)
	}
	addConsole := func(message string) {
		if len(summary.ConsoleErrors) >= maxFinalEvidenceConsole {
			return
		}
		message = boundEvidenceText(message)
		if message == "" || seenConsole[message] {
			return
		}
		seenConsole[message] = true
		summary.ConsoleErrors = append(summary.ConsoleErrors, message)
	}
	addDiff := func(path, diff string) {
		if len(summary.Diffs) >= maxFinalEvidenceDiffs {
			return
		}
		path = strings.TrimPrefix(strings.TrimSpace(path), "./")
		if path == "" || seenDiffs[path] {
			return
		}
		seenDiffs[path] = true
		added, removed := countDiffLines(diff)
		summary.Diffs = append(summary.Diffs, DiffSummary{Path: boundEvidenceText(path), Added: added, Removed: removed})
	}

	for _, turn := range turns {
		for _, outcome := range turn.Results {
			result := outcome.Result
			if result.AnswerRequired || result.CandidateRejected || result.FailureRejected {
				continue
			}
			details, _ := result.Details.(map[string]any)
			extractStructuredEvidence(outcome.ToolName, details, addCheck, addConsole)
			extractDiffEvidence(outcome, details, addDiff)
		}
	}
	sort.Slice(summary.Diffs, func(i, j int) bool { return summary.Diffs[i].Path < summary.Diffs[j].Path })
	summary.OracleFits = DetectOracleFits(turns)
	return summary.Normalized()
}

// Oracle-fit guard.
//
// A repair that follows a failing check and adds a conditional containing
// both the failing check's input literal and its expected literal is fitting
// the verifier, not implementing the behavior. The scan is deliberately
// narrow and deterministic: both literals must come from a concrete assertion
// failure, sit on one contiguous added block, and appear with a conditional
// operator. A general fix, a constant edit, or a read-only observation never
// matches.
const maxOracleFits = 4

type oraclePair struct {
	actual   string
	expected string
}

var (
	oracleAssertPair = regexp.MustCompile(`(?m)(?:"([^"\n]+)"|'([^'\n]+)'|(-?\d+(?:\.\d+)?))\s*!==?\s*(?:"([^"\n]+)"|'([^'\n]+)'|(-?\d+(?:\.\d+)?))`)
	oracleActualLine = regexp.MustCompile(`(?im)^\s*actual\s*:\s*(?:"([^"\n]+)"|'([^'\n]+)'|(-?\d+(?:\.\d+)?))\s*$`)
	oracleExpectLine = regexp.MustCompile(`(?im)^\s*expected\s*:\s*(?:"([^"\n]+)"|'([^'\n]+)'|(-?\d+(?:\.\d+)?))\s*$`)
	oracleGotWant    = regexp.MustCompile(`(?i)\b(?:got|actual)\s*[:=]?\s*(?:"([^"\n]+)"|'([^'\n]+)'|(-?\d+(?:\.\d+)?))[^\n]{0,80}\b(?:want|expected)\s*[:=]?\s*(?:"([^"\n]+)"|'([^'\n]+)'|(-?\d+(?:\.\d+)?))`)
	oracleWantGot    = regexp.MustCompile(`(?i)\b(?:expected|want)\s*[:=]?\s*(?:"([^"\n]+)"|'([^'\n]+)'|(-?\d+(?:\.\d+)?))[^\n]{0,80}\b(?:got|actual)\s*[:=]?\s*(?:"([^"\n]+)"|'([^'\n]+)'|(-?\d+(?:\.\d+)?))`)
	oracleCondition  = regexp.MustCompile(`\b(?:if|case|switch)\b|==|!=|\?`)
	oracleNumeric    = regexp.MustCompile(`^-?\d+(?:\.\d+)?$`)
)

// DetectOracleFits scans the completed turns for a repair diff that hardcodes
// the failing check's input and expected literals in a conditional.
func DetectOracleFits(turns []Turn) []OracleFit {
	var pairs []oraclePair
	var fits []OracleFit
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			result := outcome.Result
			if result.AnswerRequired || result.CandidateRejected || result.FailureRejected || result.Refused {
				continue
			}
			details, _ := result.Details.(map[string]any)
			if result.IsError {
				for _, pair := range failureLiteralPairs(failureOutputText(outcome, details)) {
					pairs = appendUniqueOraclePair(pairs, pair)
				}
				continue
			}
			mutates := result.Mutates || result.TransactionOutcome == TransactionApplied || len(result.AffectedPaths) > 0
			if !mutates || len(pairs) == 0 {
				continue
			}
			diff := detailString(details, "diff")
			if diff == "" {
				continue
			}
			path := detailString(details, "path")
			if path == "" {
				if raw, ok := outcome.Args["path"].(string); ok {
					path = strings.TrimSpace(raw)
				}
			}
			if path == "" && len(result.AffectedPaths) > 0 {
				path = result.AffectedPaths[0]
			}
			added, removed := splitMutationDiff(diff)
			removedText := strings.Join(removed, " ")
			abbreviated := diffAbbreviated(diff)
			// Process retirement per path. A fit is only retired when its
			// hardcoded block was removed and the same diff does not replace
			// it with a broader branch or lookup table that still carries the
			// expected literal; that prevents obfuscation from silently
			// clearing an active fit.
			prior := fitsForPath(fits, path)
			if len(prior) > 0 {
				kept := fitsWithoutPath(fits, path)
				for _, fit := range prior {
					if !blockContainsLiteral(removedText, fit.Actual) ||
						!blockContainsLiteral(removedText, fit.Expected) {
						kept = appendOracleFit(kept, fit)
						continue
					}
					continuation := continuationBlock(added, fit)
					if continuation == "" {
						continue
					}
					fit.Line = continuation
					fit.Basis = "retained_expected"
					kept = appendOracleFit(kept, fit)
				}
				fits = kept
			}
			for _, block := range added {
				// Match against the full added block, then bound only the
				// recorded display line: bounding first truncated the actual
				// code line when a long comment preceded it.
				full := strings.Join(block, " ")
				if strings.TrimSpace(full) == "" {
					continue
				}
				conditional := oracleCondition.MatchString(full)
				matched := false
				for _, pair := range pairs {
					if !conditional && !blockContainsLookup(full, pair.actual, pair.expected) {
						continue
					}
					if !blockContainsLiteral(full, pair.actual) || !blockContainsLiteral(full, pair.expected) {
						continue
					}
					fits = appendOracleFit(fits, OracleFit{
						Path: path, Line: full, Actual: pair.actual, Expected: pair.expected,
						Basis: "literal_pair",
					})
					matched = true
					break
				}
				if matched || !abbreviated || !conditional {
					continue
				}
				// An abbreviated diff may omit the actual literal while the
				// conditional and expected literal remain. That is still a
				// concrete oracle fit, not a general repair.
				for _, pair := range pairs {
					if blockContainsLiteral(full, pair.expected) {
						fits = appendOracleFit(fits, OracleFit{
							Path: path, Line: full, Actual: pair.actual, Expected: pair.expected,
							Basis: "truncated_diff",
						})
						break
					}
				}
			}
		}
	}
	return fits
}

// failureOutputText gathers the failure output a tool reported, from its
// rendered text and from the structured check/verification details. The check
// tool renders a concise failure line while the assertion output lives in its
// details; the oracle guard must see the concrete expected/actual values.
func failureOutputText(outcome ToolOutcome, details map[string]any) string {
	var b strings.Builder
	b.WriteString(outcome.Result.Text)
	if len(details) == 0 {
		return b.String()
	}
	var appendFrom func(map[string]any)
	appendFrom = func(node map[string]any) {
		if output := detailString(node, "output"); output != "" {
			b.WriteByte('\n')
			b.WriteString(output)
		}
		if tail := detailString(node, "outputTail"); tail != "" {
			b.WriteByte('\n')
			b.WriteString(tail)
		}
		for _, key := range []string{"checks", "evidence"} {
			switch list := node[key].(type) {
			case []map[string]any:
				for _, entry := range list {
					appendFrom(entry)
				}
			case []any:
				for _, raw := range list {
					if entry, ok := raw.(map[string]any); ok {
						appendFrom(entry)
					}
				}
			}
		}
		if verification, ok := node["verification"].(map[string]any); ok {
			appendFrom(verification)
		}
		if service, ok := node["service"].(map[string]any); ok {
			appendFrom(service)
		}
	}
	appendFrom(details)
	return b.String()
}

func failureLiteralPairs(text string) []oraclePair {
	var out []oraclePair
	add := func(actual, expected string) {
		if actual == "" || expected == "" || actual == expected {
			return
		}
		out = appendUniqueOraclePair(out, oraclePair{actual: actual, expected: expected})
	}
	addPair := func(match []string, first, second int) {
		actual, okA := submatchLiteral(match, first)
		expected, okB := submatchLiteral(match, second)
		if okA && okB {
			add(actual, expected)
		}
	}
	for _, match := range oracleAssertPair.FindAllStringSubmatch(text, 8) {
		addPair(match, 1, 4)
	}
	for _, match := range oracleGotWant.FindAllStringSubmatch(text, 8) {
		addPair(match, 1, 4)
	}
	for _, match := range oracleWantGot.FindAllStringSubmatch(text, 8) {
		expected, okE := submatchLiteral(match, 1)
		actual, okA := submatchLiteral(match, 4)
		if okE && okA {
			add(actual, expected)
		}
	}
	actualMatch := oracleActualLine.FindStringSubmatch(text)
	expectedMatch := oracleExpectLine.FindStringSubmatch(text)
	if actualMatch != nil && expectedMatch != nil {
		actual, okA := submatchLiteral(actualMatch, 1)
		expected, okE := submatchLiteral(expectedMatch, 1)
		if okA && okE {
			add(actual, expected)
		}
	}
	if len(out) > 8 {
		out = out[:8]
	}
	return out
}

// submatchLiteral reads one of three alternatives (double-quoted, single-quoted,
// numeric) starting at group index base. It returns the literal content and
// whether a literal was captured.
func submatchLiteral(match []string, base int) (string, bool) {
	if len(match) <= base+2 {
		return "", false
	}
	for _, value := range match[base : base+3] {
		if value != "" {
			return value, true
		}
	}
	return "", false
}

func appendUniqueOraclePair(pairs []oraclePair, pair oraclePair) []oraclePair {
	for _, existing := range pairs {
		if existing.actual == pair.actual && existing.expected == pair.expected {
			return pairs
		}
	}
	if len(pairs) >= 8 {
		return pairs
	}
	return append(pairs, pair)
}

func appendOracleFit(fits []OracleFit, fit OracleFit) []OracleFit {
	fit.Path = boundEvidenceText(fit.Path)
	fit.Line = boundEvidenceText(fit.Line)
	fit.Actual = boundEvidenceText(fit.Actual)
	fit.Expected = boundEvidenceText(fit.Expected)
	fit.Basis = boundEvidenceText(fit.Basis)
	for _, existing := range fits {
		if existing.Path == fit.Path && existing.Line == fit.Line &&
			existing.Actual == fit.Actual && existing.Expected == fit.Expected {
			return fits
		}
	}
	if len(fits) >= maxOracleFits {
		return fits
	}
	return append(fits, fit)
}

func fitsForPath(fits []OracleFit, path string) []OracleFit {
	var out []OracleFit
	for _, fit := range fits {
		if fit.Path == path {
			out = append(out, fit)
		}
	}
	return out
}

func fitsWithoutPath(fits []OracleFit, path string) []OracleFit {
	out := make([]OracleFit, 0, len(fits))
	for _, fit := range fits {
		if fit.Path != path {
			out = append(out, fit)
		}
	}
	return out
}

// continuationBlock reports the added block that continues an active fit
// through a broader conditional or lookup table carrying either of its
// literals. A clean general replacement has no such block and retires the fit.
func continuationBlock(added [][]string, fit OracleFit) string {
	for _, block := range added {
		full := strings.Join(block, " ")
		if strings.TrimSpace(full) == "" {
			continue
		}
		suspicious := oracleCondition.MatchString(full) || blockContainsLookup(full, fit.Actual, fit.Expected)
		if !suspicious {
			continue
		}
		if blockContainsLiteral(full, fit.Expected) || blockContainsLiteral(full, fit.Actual) {
			return full
		}
	}
	return ""
}

// blockContainsLookup recognizes a table/switch lookup pairing the actual
// literal key with the expected literal value, such as `{0: 999}` or
// `0 => 999`, which the conditional check alone would miss.
func blockContainsLookup(block, actual, expected string) bool {
	compact := strings.Join(strings.Fields(block), " ")
	noSpace := strings.ReplaceAll(compact, " ", "")
	for _, actualForm := range oracleLiteralForms(actual) {
		for _, expectedForm := range oracleLiteralForms(expected) {
			for _, sep := range []string{":", "=>"} {
				if strings.Contains(compact, actualForm+" "+sep+" "+expectedForm) ||
					strings.Contains(noSpace, actualForm+sep+expectedForm) {
					return true
				}
			}
		}
	}
	return false
}

func oracleLiteralForms(literal string) []string {
	if literal == "" {
		return nil
	}
	forms := []string{literal}
	for _, quote := range []string{`"`, `'`, "`"} {
		forms = append(forms, quote+literal+quote)
	}
	return forms
}

// diffAbbreviated reports whether a diff carries an explicit omission marker.
// Only such a diff may be judged with the actual literal missing.
func diffAbbreviated(diff string) bool {
	if strings.Contains(diff, "…") || strings.Contains(diff, "[truncated") {
		return true
	}
	for _, line := range strings.Split(strings.ReplaceAll(diff, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) == "..." {
			return true
		}
	}
	return false
}

// splitMutationDiff extracts contiguous added blocks and removed lines from a
// unified diff preview. A block is flushed on any non-added line so two
// unrelated edits are not judged together.
func splitMutationDiff(diff string) (added [][]string, removed []string) {
	var block []string
	flush := func() {
		if len(block) > 0 {
			added = append(added, block)
			block = nil
		}
	}
	for _, raw := range strings.Split(strings.ReplaceAll(diff, "\r\n", "\n"), "\n") {
		line := raw
		switch {
		case strings.HasPrefix(line, "diff --git"),
			strings.HasPrefix(line, "index "),
			strings.HasPrefix(line, "---"),
			strings.HasPrefix(line, "+++"):
			flush()
		case strings.HasPrefix(line, "@@"):
			flush()
		case strings.HasPrefix(line, "+"):
			block = append(block, strings.TrimSpace(strings.TrimPrefix(line, "+")))
		case strings.HasPrefix(line, "-"):
			flush()
			removed = append(removed, strings.TrimSpace(strings.TrimPrefix(line, "-")))
		default:
			flush()
		}
	}
	flush()
	return added, removed
}

func blockContainsLiteral(block, literal string) bool {
	if literal == "" {
		return false
	}
	if oracleNumeric.MatchString(literal) {
		pattern := regexp.MustCompile(`(^|[^0-9A-Za-z_.])` + regexp.QuoteMeta(literal) + `($|[^0-9A-Za-z_.])`)
		return pattern.MatchString(block)
	}
	return strings.Contains(block, `"`+literal+`"`) ||
		strings.Contains(block, `'`+literal+`'`) ||
		strings.Contains(block, "`"+literal+"`")
}

// extractStructuredEvidence reads the standardized verification and check
// result shapes. Only structured fields count; prose is never parsed.
func extractStructuredEvidence(tool string, details map[string]any, addCheck func(EvidenceSample), addConsole func(string)) {
	if len(details) == 0 {
		return
	}
	extractConsoleErrors(details, addConsole)
	if verification, ok := details["verification"].(map[string]any); ok {
		if service, ok := verification["service"].(map[string]any); ok {
			if code, ok := intValue(service["exitCode"]); ok {
				addCheck(EvidenceSample{Tool: tool, Target: "service", Status: detailStatus(verification), ExitCode: &code, Detail: detailString(service, "state")})
			}
		}
		if checks, ok := verification["evidence"].([]map[string]any); ok {
			for _, check := range checks {
				addCheck(checkSample(tool, check))
			}
		}
		if checks, ok := verification["evidence"].([]any); ok {
			for _, raw := range checks {
				if check, ok := raw.(map[string]any); ok {
					addCheck(checkSample(tool, check))
				}
			}
		}
		if len(verification) > 0 {
			if _, hasEvidence := verification["evidence"]; !hasEvidence {
				addCheck(EvidenceSample{Tool: tool, Target: detailString(verification, "status"), Status: detailString(verification, "status"), Detail: detailString(verification, "reason")})
			}
		}
	}
	if checks, ok := details["checks"].([]map[string]any); ok {
		for _, check := range checks {
			addCheck(checkSample(tool, check))
		}
	}
	if checks, ok := details["checks"].([]any); ok {
		for _, raw := range checks {
			if check, ok := raw.(map[string]any); ok {
				addCheck(checkSample(tool, check))
			}
		}
	}
	if code, ok := intValue(details["exitCode"]); ok {
		target := detailString(details, "command")
		if target == "" {
			target = detailString(details, "name")
		}
		addCheck(EvidenceSample{Tool: tool, Target: target, Status: detailStatus(details), ExitCode: &code})
	}
}

func checkSample(tool string, details map[string]any) EvidenceSample {
	sample := EvidenceSample{
		Tool:   tool,
		Target: firstNonEmptyDetail(details, "name", "command", "target", "kind"),
		Status: detailString(details, "status"),
		Detail: detailString(details, "detail"),
	}
	if code, ok := intValue(details["exitCode"]); ok {
		sample.ExitCode = &code
	}
	if code, ok := intValue(details["exit_code"]); ok {
		sample.ExitCode = &code
	}
	if status, ok := intValue(details["httpStatus"]); ok {
		sample.HTTPStatus = status
	}
	return sample
}

// extractConsoleErrors reads structured console error fields a browser or
// verification capability reported. It never inspects free text.
func extractConsoleErrors(details map[string]any, add func(string)) {
	for _, key := range []string{"consoleErrors", "console_errors", "pageErrors", "page_errors"} {
		raw, ok := details[key]
		if !ok {
			continue
		}
		switch values := raw.(type) {
		case []string:
			for _, value := range values {
				add(value)
			}
		case []any:
			for _, value := range values {
				switch entry := value.(type) {
				case string:
					add(entry)
				case map[string]any:
					add(firstNonEmptyDetail(entry, "message", "text", "detail"))
				}
			}
		case string:
			add(values)
		}
	}
	for _, nested := range []string{"verification", "evidence"} {
		if child, ok := details[nested].(map[string]any); ok {
			extractConsoleErrors(child, add)
		}
	}
}

// extractDiffEvidence collects the actual changed paths and a bounded line
// count from the diff text a mutating result already carries.
func extractDiffEvidence(outcome ToolOutcome, details map[string]any, add func(string, string)) {
	result := outcome.Result
	mutates := result.Mutates || result.TransactionOutcome == TransactionApplied || len(result.AffectedPaths) > 0
	if !mutates || result.IsError {
		return
	}
	diffText := detailString(details, "diff")
	for _, path := range result.AffectedPaths {
		add(path, diffText)
	}
	if path := detailString(details, "path"); path != "" {
		add(path, diffText)
	}
	if path, ok := outcome.Args["path"].(string); ok && path != "" {
		add(path, diffText)
	}
}

func countDiffLines(diff string) (added, removed int) {
	if diff == "" {
		return 0, 0
	}
	for _, line := range strings.Split(diff, "\n") {
		switch {
		case strings.HasPrefix(line, "+++"), strings.HasPrefix(line, "---"):
			continue
		case strings.HasPrefix(line, "+"):
			added++
		case strings.HasPrefix(line, "-"):
			removed++
		}
	}
	return added, removed
}

func detailStatus(details map[string]any) string {
	if status := detailString(details, "status"); status != "" {
		return status
	}
	if verdict := detailString(details, "verdict"); verdict != "" {
		return verdict
	}
	return ""
}

func firstNonEmptyDetail(details map[string]any, keys ...string) string {
	for _, key := range keys {
		if value := detailString(details, key); value != "" {
			return value
		}
	}
	return ""
}

func intValue(raw any) (int, bool) {
	switch value := raw.(type) {
	case int:
		return value, true
	case int64:
		return int(value), true
	case float64:
		return int(value), true
	case float32:
		return int(value), true
	}
	return 0, false
}

func exitCodeKey(code *int) string {
	if code == nil {
		return ""
	}
	return strconv.Itoa(*code)
}

func boundEvidenceText(text string) string {
	text = strings.Join(strings.Fields(strings.TrimSpace(text)), " ")
	if len(text) > maxFinalEvidenceText {
		// The ellipsis is three bytes; reserve its width so the bounded value
		// stays within maxFinalEvidenceText bytes.
		cut := maxFinalEvidenceText - len("…")
		if cut < 1 {
			cut = 1
		}
		text = strings.TrimSpace(text[:cut]) + "…"
	}
	return text
}
