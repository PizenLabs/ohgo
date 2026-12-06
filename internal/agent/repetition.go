package agent

import (
	"regexp"
	"strings"
)

// Repetition bounds. A model that restates the same status line instead of
// taking the offered action is not making progress, and letting it continue
// spends output tokens and context on text that can never change the task.
//
// MaxRepeatedStatusLines is the within-message bound. It is small because an
// identical progress sentence four times in one message cannot be a result: a
// real prose answer does not repeat a status line verbatim, and a code sample
// is excluded by the fenced-block rule. The stream is cancelled at the
// threshold, so the runtime stops inside the runaway turn rather than after it
// ends.
const MaxRepeatedStatusLines = 4

// MaxRepeatedProseTurns bounds consecutive tool-free turns whose text is
// substantially the same status update. It is the turn-level counterpart of
// MaxRepeatedStatusLines: a model that repeats the same filler across requests
// gets three turns, then the run returns a review boundary instead of spending
// another request.
const MaxRepeatedProseTurns = 3

// MaxConsecutiveProseTurns is the backstop for distinct filler across turns.
// It is deliberately larger than MaxRepeatedProseTurns: answer corrections and
// plan continuations can legitimately produce two or three text-only turns, so
// only a fourth consecutive tool-free turn is treated as a loop on text alone.
const MaxConsecutiveProseTurns = 4

// repetitionGuard watches a streamed assistant message for verbatim status
// repetition.
//
// It processes complete lines, ignores fenced code, and keeps only a bounded
// window so a long legitimate answer cannot grow the guard's memory. It never
// interprets the content semantically: an identical line repeated four times
// inside one message is the shape a stuck status loop takes, and the action
// layer decides what the stop means.
type repetitionGuard struct {
	remainder string
	window    []string
	counts    map[string]int
	fenced    bool
}

func newRepetitionGuard() *repetitionGuard {
	return &repetitionGuard{counts: map[string]int{}}
}

// Observe consumes one visible-text delta and reports whether the message has
// crossed the repetition bound.
func (g *repetitionGuard) Observe(delta string) bool {
	if g == nil || delta == "" {
		return false
	}
	g.remainder += delta
	for {
		index := strings.IndexByte(g.remainder, '\n')
		if index < 0 {
			break
		}
		line := g.remainder[:index]
		g.remainder = g.remainder[index+1:]
		if g.observeLine(line) {
			return true
		}
	}
	// A provider may stream one enormous line. Keep only a bounded tail: an
	// unterminated line cannot be counted until it ends, and retaining the
	// whole buffer would repeat the memory cost the guard exists to stop.
	const maxTail = 4096
	if len(g.remainder) > maxTail {
		g.remainder = g.remainder[len(g.remainder)-maxTail:]
	}
	return false
}

func (g *repetitionGuard) observeLine(line string) bool {
	trimmed := strings.TrimSpace(line)
	if strings.HasPrefix(trimmed, "```") {
		g.fenced = !g.fenced
		return false
	}
	if g.fenced || trimmed == "" {
		return false
	}
	key := normalizeStatusLine(trimmed)
	if key == "" {
		return false
	}
	g.window = append(g.window, key)
	g.counts[key]++
	const windowSize = 24
	if len(g.window) > windowSize {
		oldest := g.window[0]
		g.window = g.window[1:]
		if g.counts[oldest] <= 1 {
			delete(g.counts, oldest)
		} else {
			g.counts[oldest]--
		}
	}
	return g.counts[key] >= MaxRepeatedStatusLines
}

// normalizeStatusLine folds a line to the identity the guard compares:
// case, surrounding punctuation, and whitespace differences are not progress.
func normalizeStatusLine(line string) string {
	var b strings.Builder
	lastSpace := false
	for _, r := range strings.ToLower(strings.TrimSpace(line)) {
		switch r {
		case ' ', '\t', '\u00a0':
			if !lastSpace && b.Len() > 0 {
				b.WriteByte(' ')
				lastSpace = true
			}
		case '.', ',', ';', ':', '—', '–', '-', '!':
			// Punctuation does not change a status line's identity.
		default:
			b.WriteRune(r)
			lastSpace = false
		}
	}
	return strings.TrimSpace(b.String())
}

// statusTextFingerprint returns the normalized token set of a text-only turn.
// The turn-level guard compares these sets rather than raw bytes so a repeated
// promise with a changed word is still recognized as the same non-action.
func statusTextFingerprint(text string) string {
	tokens := statusTokens(text)
	if len(tokens) == 0 {
		return ""
	}
	seen := make([]string, 0, len(tokens))
	added := map[string]bool{}
	for _, token := range tokens {
		if added[token] {
			continue
		}
		added[token] = true
		seen = append(seen, token)
	}
	return strings.Join(seen, " ")
}

// statusProgressPattern names a line that reports process rather than a
// result. Combined with the absence of a result cue, it identifies the short
// "applying …, then re-verifying …" filler a stuck model emits. A substantive
// answer such as "The project indexes a repository into a graph" has no such
// marker, so repeating it is bounded by the plan-continuation rules instead of
// being misread as a status loop.
var statusProgressPattern = regexp.MustCompile(
	`(?i)\b(?:now|then|next|continuing|proceeding|working\s+on|` +
		`re-?running|re-?verif|applying|adding|updating|editing|implementing|` +
		`checking|verifying|testing|running|waiting|step\s+\d|phase)\b`)

// statusLikeProse reports whether a tool-free turn is a progress/status line
// rather than a substantive result.
func statusLikeProse(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	if answerIsDeferredPlan(trimmed) {
		return true
	}
	if len([]rune(trimmed)) > 240 {
		return false
	}
	return statusProgressPattern.MatchString(trimmed) && !resultCuePattern.MatchString(trimmed)
}

// similarStatusText reports whether two tool-free turns are substantially the
// same status update. Dice overlap on the token sets tolerates a changed verb
// or target while rejecting two different substantive sentences.
func similarStatusText(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	left, right := strings.Fields(a), strings.Fields(b)
	if len(left) < 4 || len(right) < 4 {
		return false
	}
	shared := 0
	counts := map[string]int{}
	for _, token := range left {
		counts[token]++
	}
	for _, token := range right {
		if counts[token] > 0 {
			counts[token]--
			shared++
		}
	}
	return 2*shared >= len(left)+len(right)
}

// statusTokens returns the meaningful lowercase words of a status update.
// Short connective words are kept: the repetition signal is the whole
// sentence, and dropping them would make unrelated terse lines look alike.
func statusTokens(text string) []string {
	normalized := normalizeStatusLine(text)
	if normalized == "" {
		return nil
	}
	return strings.Fields(normalized)
}
