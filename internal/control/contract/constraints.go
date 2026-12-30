package contract

import (
	"strings"
	"unicode"
)

// NoMutationRequested reports whether the request states an explicit limit on
// the whole repository change, rather than a narrower instruction such as
// "do not change the API".
//
// It is finite vocabulary, not interpretation. Only phrases whose object is the
// change itself ("do not change anything", "do not modify anything", "leave the
// code alone") qualify; a prohibition on one file or symbol is a constraint on
// the change, not a statement that the task is informational. The helper exists
// so the completion contract and the task-continuity decision cannot disagree
// about the request's own words.
func NoMutationRequested(text string) bool {
	normalized := " " + normalizeConstraintText(text) + " "
	for _, phrase := range noMutationPhrases {
		if phraseIsWholeChange(normalized, phrase) {
			return true
		}
	}
	return false
}

// DelegatedExecutionRequested reports whether a request assigns execution to
// another process or agent instead of asking this session to solve the task
// itself. It is paired with NoMutationRequested: the conductor forbids direct
// repository changes but still needs the shell to launch the delegated agent.
//
// The vocabulary is deliberately narrow. A plain "do not change anything" is
// read-only; only a request that names a conductor/delegation role or the
// runtime binary asks this session to delegate execution.
func DelegatedExecutionRequested(text string) bool {
	normalized := " " + normalizeConstraintText(text) + " "
	for _, phrase := range delegatedExecutionPhrases {
		if strings.Contains(normalized, " "+phrase+" ") {
			return true
		}
	}
	return false
}

var delegatedExecutionPhrases = []string{
	"benchmark conductor", "as the engineering agent", "as an engineering agent",
	"ohgo binary", "launch and steer ohgo", "launch ohgo",
	"delegate", "delegated execution", "subagent", "sub-agent",
	"child agent", "another agent",
}

// noMutationPhrases are whole-change prohibitions, normalized without
// punctuation. Apostrophes become spaces, so "don't" is matched as "don t"
// and the contraction cannot silently bypass the limit.
var noMutationPhrases = []string{
	"do not change anything", "do not modify anything", "do not touch anything",
	"do not alter anything", "do not edit anything",
	"do not change files", "do not modify files", "do not touch files",
	"do not alter files", "do not edit files", "do not write files",
	"do not create files", "do not change any files", "do not modify any files",
	"do not touch any files", "do not alter any files", "do not edit any files",
	"without changing files", "without modifying files", "without editing files",
	"without touching files",
	"don t change anything", "don t modify anything", "don t touch anything",
	"don t alter anything", "don t edit anything",
	"dont change anything", "dont modify anything", "dont touch anything",
	"dont alter anything", "dont edit anything",
	"never change anything", "never modify anything", "never touch anything",
	"without changing anything", "without modifying anything",
	"do not create a fix", "do not implement a fix", "do not apply a fix",
	"do not create the fix", "do not implement the fix",
	"do not build yet", "don t build yet", "dont build yet", "do not build",
	"do not implement yet", "don t implement yet", "dont implement yet",
	"do not execute yet", "don t execute yet", "dont execute yet",
	"do not start yet", "don t start yet", "dont start yet",
	"not build yet", "not implement yet", "not execute yet",
	// A conductor/meta request assigns the work to another agent and forbids
	// this session from solving it directly. The nested task text still names
	// a fix, so without this the whole request acquired BUILD mutation
	// authority and edited the repository itself.
	"do not solve the task yourself", "do not solve this task yourself",
	"do not solve it yourself", "do not do the task yourself",
	"do not do this yourself", "do not do the work yourself",
	"do not perform the task yourself", "do not perform this task yourself",
	"do not execute the task yourself", "do not implement it yourself",
	"do not implement this yourself", "do not implement the fix yourself",
	"do not fix it yourself", "do not make the change yourself",
	"don t solve the task yourself", "don t solve it yourself",
	"don t do the task yourself", "don t implement it yourself",
	"dont solve the task yourself", "dont do the task yourself",
	"investigation only", "investigation only benchmark",
	"leave it alone", "leave the code alone", "leave the file alone",
	"leave the repository alone",
}

// scopeExtensionWords mark a phrase that narrows the prohibition to something
// other than the whole change. "Don't change anything else" is a scope limit,
// not a request to leave the repository untouched.
var scopeExtensionWords = map[string]bool{
	"else": true, "other": true, "more": true, "besides": true,
	"outside": true, "apart": true, "beyond": true,
}

// phraseIsWholeChange reports whether phrase occurs in padded without a scope
// extension immediately after it.
func phraseIsWholeChange(padded, phrase string) bool {
	needle := " " + phrase + " "
	for offset := 0; offset < len(padded); {
		index := strings.Index(padded[offset:], needle)
		if index < 0 {
			return false
		}
		after := offset + index + len(needle)
		fields := strings.Fields(padded[after:])
		next := ""
		if len(fields) > 0 {
			next = fields[0]
		}
		if !scopeExtensionWords[next] {
			return true
		}
		offset = after
	}
	return false
}

// normalizeConstraintText lowercases text and collapses every run of
// non-alphanumeric characters to one space.
func normalizeConstraintText(text string) string {
	var b strings.Builder
	b.Grow(len(text))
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
	return strings.TrimSpace(b.String())
}

// ImperativeActionRequested reports whether a request directs this runtime to
// perform an action rather than explain one. It is a contract-shape guard, not
// an authority decision: a request can be an action directive in a read-only
// workspace (it is then blocked by authority) or in a writable workspace (it is
// execution evidence that must be observed before completion).
//
// The recognizer is deliberately narrow: the first clause must open with an
// action verb after optional politeness, and a leading negation or a trailing
// question mark makes it explanatory rather than directive. A phrase such as
// "explain how to call the tx commit subcommand" stays informational; "Call
// the tx commit subcommand" does not.
func ImperativeActionRequested(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" || strings.HasSuffix(trimmed, "?") {
		return false
	}
	// The leading clause carries the directive; a subordinate "and explain"
	// does not erase it, while a second-sentence question cannot promote one.
	first := trimmed
	if cut := strings.IndexAny(first, "\n;."); cut >= 0 {
		first = first[:cut]
	}
	words := strings.Fields(normalizeConstraintText(first))
	for len(words) > 0 && politenessWords[words[0]] {
		words = words[1:]
	}
	if len(words) == 0 {
		return false
	}
	if negationWords[words[0]] {
		return false
	}
	return imperativeActionHeads[words[0]]
}

var politenessWords = map[string]bool{
	"please": true, "now": true, "then": true, "just": true,
	"can": true, "could": true, "would": true, "will": true,
	"you": true, "go": true, "ahead": true,
}

var negationWords = map[string]bool{
	"do": true, "don": true, "dont": true, "never": true,
	"without": true, "not": true, "no": true,
}

// imperativeActionHeads are the verbs that ask this runtime to execute or
// apply something. Explanation heads ("explain", "describe", "show") and
// questions are intentionally absent.
var imperativeActionHeads = map[string]bool{
	"call": true, "invoke": true, "execute": true, "run": true,
	"abort": true, "commit": true, "apply": true, "stage": true,
	"delegate": true, "launch": true, "trigger": true, "perform": true,
	"retry": true,
}
