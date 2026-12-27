package contract

import (
	"regexp"
	"strings"
)

// statefulUIEventPattern matches an event handler wired to an activation
// interaction (click, input, submit, and similar) in web source. It treats
// those controls as stateful because the page only reacts by transitioning
// state. Observer-only handlers (scroll, mousemove, load, IntersectionObserver)
// are deliberately absent: a scroll reveal or pointer spotlight is appearance,
// not a control transition.
var statefulUIEventPattern = regexp.MustCompile(
	`(?i)(?:` +
		`\baddEventListener\s*\(\s*["'\x60](?:click|dblclick|change|input|submit|keydown|keyup|keypress|toggle|pointerdown|pointerup|mousedown|mouseup|touchstart|touchend|select|reset)["'\x60]` +
		`|\bon(?:click|dblclick|change|input|submit|keydown|keyup|keypress|toggle|select)\s*=` +
		`)`)

// HasStatefulUIEvent reports whether web source text wires a stateful
// activation handler. It is the single detector shared by the completion
// invariant and the evidence projection, so both agree on which mutations
// require a live interaction assertion.
func HasStatefulUIEvent(text string) bool {
	return statefulUIEventPattern.MatchString(text)
}

// HasStatefulUIEventBytes is the bounded-reader form of HasStatefulUIEvent: it
// avoids converting a 64 KiB scan window to a string for every chunk.
func HasStatefulUIEventBytes(data []byte) bool {
	return statefulUIEventPattern.Match(data)
}

// DiffAddedLines returns only the added lines of a unified diff, without the
// leading '+'. It is used to decide whether a mutation introduced a handler
// rather than merely leaving a pre-existing one untouched.
func DiffAddedLines(diff string) string {
	var sb strings.Builder
	for _, line := range strings.Split(diff, "\n") {
		if !strings.HasPrefix(line, "+") || strings.HasPrefix(line, "+++") {
			continue
		}
		sb.WriteString(line[1:])
		sb.WriteByte('\n')
	}
	return sb.String()
}

// IntroducesStatefulUIHandler reports whether a unified mutation diff adds a
// stateful UI activation handler.
func IntroducesStatefulUIHandler(diff string) bool {
	return HasStatefulUIEvent(DiffAddedLines(diff))
}
