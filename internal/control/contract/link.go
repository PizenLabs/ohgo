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
var artifactVocabularyPattern = regexp.MustCompile(`(?i)\b(?:links?|href|urls?|buttons?|anchors?|icons?|badges?|social|avatars?|images?|photos?|pictures?|logos?|favicons?|thumbnails?|banners?|portraits?|headshots?|illustrations?|graphics?)\b`)

// observationCuePattern names verbs that ask the runtime to inspect a URL
// rather than embed it. It is applied only to the text before the link, so
// "add the link and check the build" stays an input artifact.
var observationCuePattern = regexp.MustCompile(
	`(?i)\b(?:visit|fetch|read|browse|search|look\s+up|look\s+at|inspect|review|check|verify|confirm|validate|test|ensure|probe|open|summari[sz]e|scrape|download|access|request|according\s+to)\b`)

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
	values := LinkValues(text)
	if len(values) == 0 {
		return nil
	}
	// A word in the URL path (for example /avatar.png) is not artifact
	// vocabulary in the request; mask the links before matching.
	masked := text
	for _, value := range values {
		masked = strings.ReplaceAll(masked, value, " ")
	}
	if !artifactVocabularyPattern.MatchString(masked) {
		return nil
	}
	return values
}

// InputArtifactLinks returns the links the request supplies as content to
// embed rather than a page to observe. A link preceded by an observation cue
// in the same sentence stays an external observation requirement even when the
// request also embeds it somewhere.
func InputArtifactLinks(text string) []string {
	values := ArtifactLinks(text)
	if len(values) == 0 {
		return nil
	}
	out := make([]string, 0, len(values))
	for _, value := range values {
		index := strings.Index(text, value)
		if index < 0 {
			continue
		}
		prefix := text[:index]
		if boundary := strings.LastIndexAny(prefix, ".!?;\n"); boundary >= 0 {
			prefix = prefix[boundary+1:]
		}
		if observationCuePattern.MatchString(prefix) {
			continue
		}
		out = append(out, value)
	}
	return out
}
