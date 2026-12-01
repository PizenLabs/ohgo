package contract

import (
	"regexp"
	"strings"
)

// excludedTargetPatterns recognise the request's own words that a named
// component must not be changed. They are deliberately narrow: "the tests
// must not fail" is a result, not an exclusion, while "do not change the
// ticker" and "the ticker is already correct" name a target that must stay
// outside the mutation.
var excludedTargetPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(?:do not|don't|must not|should not|never)\s+(?:change|modify|touch|edit|alter)\s+(?:the\s+)?([a-z][a-z0-9_-]{2,})`),
	regexp.MustCompile(`(?i)\b([a-z][a-z0-9_-]{2,})\s+(?:is|are)\s+already\s+(?:correct|fine|good|working)`),
	regexp.MustCompile(`(?i)\b(?:leave|keep)\s+(?:the\s+)?([a-z][a-z0-9_-]{2,})\s+(?:unchanged|as\s+is|alone)`),
	regexp.MustCompile(`(?i)\bwithout\s+(?:changing|modifying|touching)\s+(?:the\s+)?([a-z][a-z0-9_-]{2,})`),
}

// excludedTargetStopwords are pronouns and generic nouns that a phrase such as
// "do not change it" names, but that cannot identify a component. Keeping them
// out avoids turning an ordinary caution into a target obligation.
var excludedTargetStopwords = map[string]bool{
	"it": true, "them": true, "this": true, "that": true, "these": true,
	"those": true, "code": true, "file": true, "files": true, "project": true,
	"repository": true, "repo": true, "app": true, "page": true, "site": true,
	"row": true, "section": true, "component": true, "part": true,
	"anything": true, "everything": true, "layout": true, "style": true,
	"styles": true, "css": true, "html": true, "content": true,
}

// ExcludedTargetNames returns the named components the request explicitly says
// must not be changed. The list is a negative target constraint: it cannot
// authorize anything, and it only rejects an observed recovery whose target
// identity names an excluded component.
//
// The extraction is lexical and bounded. It is not a semantic target selector;
// a name that does not appear in the target identity remains an unbound
// limitation rather than a guessed match.
func ExcludedTargetNames(text string) []string {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, pattern := range excludedTargetPatterns {
		for _, match := range pattern.FindAllStringSubmatch(text, -1) {
			if len(match) < 2 {
				continue
			}
			name := strings.ToLower(strings.TrimSpace(match[1]))
			if name == "" || excludedTargetStopwords[name] || seen[name] {
				continue
			}
			seen[name] = true
			out = append(out, name)
			if len(out) == 8 {
				return out
			}
		}
	}
	return out
}
