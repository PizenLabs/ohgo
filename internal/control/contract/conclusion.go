package contract

import (
	"regexp"
	"strings"
	"unicode"
)

// ConclusionVerdict is the terminal judgement an investigation records.
//
// SAFE and BUG describe a defect hypothesis. ANSWERED and PARTIAL describe an
// informational result. Keeping one vocabulary for both is a category error:
// an answer to "what is this project?" is not a safety verdict, and a defect
// verdict is not an answer. The active ConclusionMode decides which subset a
// request may use.
type ConclusionVerdict string

// Conclusion verdicts.
const (
	// VerdictAnswered means the request was answered by observed evidence.
	VerdictAnswered ConclusionVerdict = "ANSWERED"
	// VerdictPartial means a usable answer exists, but the answer itself names
	// what remains unverified or unsupported.
	VerdictPartial ConclusionVerdict = "PARTIAL"
	// VerdictUnresolved means the available evidence cannot establish the
	// answer or the defect verdict.
	VerdictUnresolved ConclusionVerdict = "UNRESOLVED"
	// VerdictSafe means the production flow prevents the failure.
	VerdictSafe ConclusionVerdict = "SAFE"
	// VerdictBug means a production-reachable path creates the failure.
	VerdictBug ConclusionVerdict = "BUG"
)

// ConclusionMode is the terminal-outcome vocabulary a request admits.
type ConclusionMode string

// Conclusion modes.
const (
	// ConclusionAnswer is a general informational request or an investigation
	// without a defect hypothesis. Its outcome is whether the question was
	// answered, not whether the code is safe.
	ConclusionAnswer ConclusionMode = "answer"
	// ConclusionDefect is a failure-mode investigation or a prompt that asks
	// for a safety verdict. Its outcome is whether the failure is reachable.
	ConclusionDefect ConclusionMode = "defect"
)

// answerVerdicts and defectVerdicts are the only admissible sets. Both share
// UNRESOLVED because either objective can honestly fail to reach a terminal
// finding.
var (
	answerVerdicts = []ConclusionVerdict{VerdictAnswered, VerdictPartial, VerdictUnresolved}
	defectVerdicts = []ConclusionVerdict{VerdictSafe, VerdictBug, VerdictUnresolved}
)

// ConclusionModeFor returns the conclusion vocabulary for an objective.
//
// Only informational objectives have an answer to record. A mutation or
// execution objective returns the empty mode, which keeps the legacy
// unrestricted vocabulary; those objectives have no investigation conclusion
// requirement.
func ConclusionModeFor(kind ObjectiveKind, objective string) ConclusionMode {
	if kind != ObjectiveInformational {
		return ""
	}
	if FailureInvestigation(objective) || ConclusionRequested(objective) {
		return ConclusionDefect
	}
	return ConclusionAnswer
}

// Verdicts returns the allowed verdicts in stable schema order.
func (m ConclusionMode) Verdicts() []ConclusionVerdict {
	switch m {
	case ConclusionAnswer:
		return append([]ConclusionVerdict(nil), answerVerdicts...)
	case ConclusionDefect:
		return append([]ConclusionVerdict(nil), defectVerdicts...)
	default:
		// An unspecified mode is an embedder that predates the vocabulary.
		// Accept every known verdict rather than inventing a restriction the
		// host did not install.
		return append(append([]ConclusionVerdict(nil), answerVerdicts...), VerdictSafe, VerdictBug)
	}
}

// Accepts reports whether the verdict belongs to the mode's vocabulary.
func (m ConclusionMode) Accepts(verdict ConclusionVerdict) bool {
	if !verdict.Known() {
		return false
	}
	for _, allowed := range m.Verdicts() {
		if allowed == verdict {
			return true
		}
	}
	return false
}

// Known reports whether the verdict is one of the defined values.
func (v ConclusionVerdict) Known() bool {
	switch v {
	case VerdictAnswered, VerdictPartial, VerdictUnresolved, VerdictSafe, VerdictBug:
		return true
	}
	return false
}

// VerdictList renders the allowed verdicts for an instruction or error.
func (m ConclusionMode) VerdictList() string {
	verdicts := m.Verdicts()
	names := make([]string, 0, len(verdicts))
	for _, verdict := range verdicts {
		names = append(names, string(verdict))
	}
	return joinAlternatives(names)
}

// Instruction states what a terminal conclusion must record for this mode.
func (m ConclusionMode) Instruction() string {
	switch m {
	case ConclusionAnswer:
		return "record ANSWERED, PARTIAL, or UNRESOLVED with the evidence that supports it and the material gaps that remain"
	case ConclusionDefect:
		return "record SAFE, BUG, or UNRESOLVED with the evidence that supports it"
	default:
		return "record the terminal outcome with the evidence that supports it"
	}
}

// ConclusionRequested reports an investigation prompt that explicitly asks for
// a terminal verdict.
//
// A bare "verdict" is not enough: a comprehensive review can ask for a verdict
// on contract conformance without asking whether a specific failure is
// production-reachable. The safety vocabulary is requested by the pairs below.
func ConclusionRequested(objective string) bool {
	normalized := " " + NormalizeWords(objective) + " "
	for _, phrase := range []string{
		" conclude ", " conclusion ", " safe or bug ",
		" safe bug ", " safe or unresolved ", " bug or unresolved ",
	} {
		if strings.Contains(normalized, phrase) {
			return true
		}
	}
	return false
}

// FailureInvestigation reports an investigation whose subject is a failure
// mode. Those prompts need a verdict even when they do not spell out the word
// "conclude".
//
// A checklist that mentions "bugs" or "failure handling" is a review, not a
// failure-mode investigation: its answer is a report, and the defect vocabulary
// would force it to name a single production reachability verdict. Weak failure
// nouns therefore need a definite referent ("the bug", "this failure"); strong
// failure terms (a crash, a panic, a reproduction) name the subject by
// themselves.
func FailureInvestigation(objective string) bool {
	normalized := " " + NormalizeWords(objective) + " "
	// A robustness requirement ("without crashing", "failure handling") and a
	// requested failing-path test name the protections to add, not a reported
	// defect to reproduce. Removing those phrases before the vocabulary scan
	// keeps a greenfield build from being classified as a failure
	// investigation.
	normalized = nonDefectFailureRequirement.ReplaceAllString(normalized, " ")
	for _, phrase := range []string{
		" crash ", " crashes ", " crashing ", " panic ", " panics ",
		" deadlock ", " deadlocks ", " race condition ", " reproduce ", " reproduces ",
	} {
		if strings.Contains(normalized, phrase) {
			return true
		}
	}
	for _, noun := range []string{"failure", "failures", "failing", "bug", "bugs"} {
		for _, article := range []string{"the ", "this ", "a "} {
			if strings.Contains(normalized, " "+article+noun+" ") {
				return true
			}
		}
	}
	// "Investigate the parser for malformed-input failures" names a failure
	// mode without an article. The investigation verb makes the weak noun the
	// subject of the work rather than one item in a checklist, so the defect
	// vocabulary still applies. Broad review wording ("list issues related to
	// bugs and completeness", "comprehensive review") names a checklist whose
	// answer is a report; forcing the single failure verdict there rejected
	// ANSWERED and pushed a review into a false BUG verdict.
	investigationVerb := regexp.MustCompile(`\b(?:investigate|diagnose|reproduce|determine|debug|triage)\b`)
	if investigationVerb.MatchString(normalized) && !reviewChecklistLanguage.MatchString(normalized) {
		for _, noun := range []string{" failure ", " failures ", " failing ", " bug ", " bugs "} {
			if strings.Contains(normalized, noun) {
				return true
			}
		}
	}
	return false
}

// reviewChecklistLanguage names broad review/audit wording that asks for an
// issue inventory rather than whether one failure is production-reachable.
var reviewChecklistLanguage = regexp.MustCompile(`(?i)\b(?:review|audit|checklist|inventory|` +
	`list\s+(?:the\s+)?(?:issues|problems|defects|bugs|gaps)|completeness)\b`)

// nonDefectFailureRequirement names failure language that is a requirement or
// a test type rather than the subject of an investigation.
var nonDefectFailureRequirement = regexp.MustCompile(
	`(?i)(?:\b(?:without|no|avoid(?:ing)?|prevent(?:ing)?|must\s+not|does\s+not|do\s+not|never|not)\s+` +
		`(?:\w+\s+){0,3}(?:crash(?:es|ing)?|panic(?:s|king)?|deadlock(?:s|ing)?|` +
		`fail(?:s|ed|ing|ure|ures)?|bug(?:s)?)\b|` +
		`\b(?:failing|failure|negative|error)[- ]path\s+tests?\b|` +
		`\bfailing\s+tests?\b|` +
		`\b(?:failure|error)\s+handling\b)`)

// IsProvisionalConclusion reports whether a conclusion payload explicitly says
// the investigation is not settled yet.
//
// This is a control-plane guard, not a semantic understanding of prose. It
// recognizes the small set of phrases a model uses when it is reporting
// progress, such as "placeholder, not yet sufficient", "preliminary", or
// "still investigating". A provisional payload must be recorded as an
// observation, never admitted as a terminal conclusion.
//
// The comparison is normalized so punctuation, case, and code formatting do
// not hide a marker. The markers are deliberately phrase-based: words such as
// "insufficient" and "incomplete" occur in legitimate findings about stock or
// implementation, so they do not trigger on their own.
func IsProvisionalConclusion(parts ...string) bool {
	text := normalizeConclusionText(strings.Join(parts, " "))
	for _, marker := range []string{
		" placeholder not yet sufficient ",
		" placeholder conclusion ",
		" not yet sufficient ",
		" not yet concluded ",
		" investigation remains open ",
		" investigation is still in progress ",
		" still investigating ",
		" still in progress ",
		" continuing investigation ",
		" preliminary ",
		" insufficient evidence ",
		" insufficient information ",
		" not enough evidence ",
		" not enough information ",
		" need more evidence ",
		" needs more evidence ",
		" more evidence is needed ",
		" more evidence needed ",
		" evidence is incomplete ",
		" incomplete evidence ",
		" investigation is incomplete ",
		" not yet established ",
		" further investigation ",
		" requires investigation ",
		" pending investigation ",
		" to be determined ",
	} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

// normalizeConclusionText lowercases and reduces punctuation and whitespace to
// single separators, so "Placeholder, not-yet sufficient." still matches.
func normalizeConclusionText(text string) string {
	var b strings.Builder
	b.Grow(len(text) + 2)
	b.WriteByte(' ')
	space := true
	for _, r := range strings.ToLower(text) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			space = false
			continue
		}
		if !space {
			b.WriteByte(' ')
			space = true
		}
	}
	if !space {
		b.WriteByte(' ')
	}
	return b.String()
}
