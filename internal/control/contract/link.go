package contract

import (
	"regexp"
	"strings"
)

// linkTokenPattern matches concrete link tokens in user text. It is bounded by
// whitespace and common prose delimiters so a markdown link or quoted URL maps
// to the URL value alone.
var linkTokenPattern = regexp.MustCompile(`(?i)\b(?:https?://|mailto:|www\.)[^\s"'<>()\[\]]+`)

// artifactVocabularyPattern names the artifact a user refers to when a
// supplied link is content to embed rather than a page to inspect.
var artifactVocabularyPattern = regexp.MustCompile(`(?i)\b(?:links?|href|urls?|button|anchor|icon|badge|social)\b`)

// LinkValues returns the distinct concrete link tokens in text, in order,
// without sentence punctuation.
//
// It is lexical extraction from the request only. The contract uses it to tell
// a link the user supplied as an artifact from a URL the user asked the
// runtime to observe.
func LinkValues(text string) []string {
	var values []string
	for _, match := range linkTokenPattern.FindAllString(text, -1) {
		value := strings.TrimRight(match, ".,;:!?")
		if value == "" {
			continue
		}
		seen := false
		for _, existing := range values {
			if existing == value {
				seen = true
				break
			}
		}
		if !seen {
			values = append(values, value)
		}
	}
	return values
}

// ArtifactLinks returns the links a request supplies as the artifact it wants
// to add or change. It returns nil when the request names no artifact
// vocabulary, so a URL mentioned only as a source reference stays an external
// observation requirement.
func ArtifactLinks(text string) []string {
	if !artifactVocabularyPattern.MatchString(text) {
		return nil
	}
	return LinkValues(text)
}
