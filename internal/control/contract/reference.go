package contract

import (
	"regexp"
	"strings"
)

// referenceToken matches a quoted or bare @reference in the user's text.
var referenceToken = regexp.MustCompile(`@(?:"([^"]+)"|([^\s,;]+))`)

// ReferenceArtifacts returns the attached artifacts the request names, with
// image references first.
//
// It is a lexical extraction of the user's own text. It binds completion to an
// artifact that was actually attached; it does not read or interpret the
// artifact.
func ReferenceArtifacts(text string) []string {
	var images, other []string
	seen := map[string]bool{}
	for _, match := range referenceToken.FindAllStringSubmatch(text, -1) {
		value := ""
		if len(match) > 1 && match[1] != "" {
			value = match[1]
		} else if len(match) > 2 {
			value = match[2]
		}
		value = strings.TrimSpace(strings.Trim(value, `"'`))
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		if isImageReference(value) {
			images = append(images, value)
		} else {
			other = append(other, value)
		}
	}
	return append(images, other...)
}

// ReferenceImage returns the first attached image reference, or "".
func ReferenceImage(text string) string {
	for _, value := range ReferenceArtifacts(text) {
		if isImageReference(value) {
			return value
		}
	}
	return ""
}

func isImageReference(value string) bool {
	lower := strings.ToLower(value)
	for _, suffix := range []string{".png", ".jpg", ".jpeg", ".gif", ".webp"} {
		if strings.HasSuffix(lower, suffix) {
			return true
		}
	}
	return false
}

// SameReference reports whether two reference strings name the same artifact.
// A bare basename matches a path ending in that basename; an exact path wins.
//
// Whitespace is collapsed before comparison. A model commonly normalizes the
// narrow no-break space in a screenshot filename to an ordinary space, and a
// binding that misses for that reason would scope nothing.
func SameReference(a, b string) bool {
	a = normalizeReference(a)
	b = normalizeReference(b)
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	as, bs := pathBase(a), pathBase(b)
	return as == bs && as != ""
}

// normalizeReference removes the syntax a reference can carry and collapses
// every run of Unicode whitespace to one ASCII space, so the same artifact
// compares equal however the filename's spacing was rendered.
func normalizeReference(value string) string {
	value = strings.TrimSpace(value)
	value = strings.TrimPrefix(value, "@")
	value = strings.TrimSpace(value)
	value = strings.Trim(value, `"'`)
	value = strings.TrimSpace(value)
	value = strings.TrimPrefix(value, "./")
	return strings.Join(strings.Fields(value), " ")
}

func pathBase(value string) string {
	if index := strings.LastIndexAny(value, `/\`); index >= 0 {
		return value[index+1:]
	}
	return value
}
