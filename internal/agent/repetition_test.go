package agent

import (
	"strings"
	"testing"
)

// A status line repeated verbatim inside one message is a stuck loop, not a
// result. The guard trips at the bound so the stream is cancelled instead of
// paying for the rest of the repetition.
func TestRepetitionGuardStopsVerbatimStatusLoop(t *testing.T) {
	guard := newRepetitionGuard()
	const line = "Applying the smooth-motion edits now and re-verifying on the same target.\n"
	for i := 1; i < MaxRepeatedStatusLines; i++ {
		if guard.Observe(line) {
			t.Fatalf("tripped after %d lines, want %d", i, MaxRepeatedStatusLines)
		}
	}
	if !guard.Observe(line) {
		t.Fatalf("guard did not trip after %d identical lines", MaxRepeatedStatusLines)
	}
}

// A code sample may legitimately repeat a line. The guard must not abort a
// message because a fenced block contains the same literal several times.
func TestRepetitionGuardIgnoresFencedCode(t *testing.T) {
	guard := newRepetitionGuard()
	for _, line := range []string{
		"Here is the repeated row:\n",
		"```css\n",
		"animation: spin 1s linear infinite;\n",
		"animation: spin 1s linear infinite;\n",
		"animation: spin 1s linear infinite;\n",
		"animation: spin 1s linear infinite;\n",
		"animation: spin 1s linear infinite;\n",
		"```\n",
	} {
		if guard.Observe(line) {
			t.Fatalf("guard tripped inside a fenced code block on %q", strings.TrimSpace(line))
		}
	}
}

// A bare progress announcement is a plan, not an answer. The completion gate
// and the execution-intent recovery share this classification, so a model that
// describes the edit it is about to make cannot have that sentence published.
func TestBareActionAnnouncementIsADeferredPlan(t *testing.T) {
	for _, text := range []string{
		"Applying the smooth-motion edits now and re-verifying on the same target.",
		"Adding the smooth-motion pass now — animating the contact glow, then re-running the same check.",
		"Palette is in — now adding smooth animations to the static elements and re-verifying movement on the same target.",
		"Continuing the motion pass — applying the animations to the static elements, then re-running the same check.",
		"I will add the smooth-motion pass next.",
	} {
		if !answerIsDeferredPlan(text) {
			t.Fatalf("%q was not classified as a deferred action", text)
		}
	}
	// A result sentence with a runtime verb but no announced next action is a
	// substantive answer, not a plan.
	for _, text := range []string{
		"Running the check confirmed the row is centered within the column.",
		"Applying the override changed the accent to yellow-red across all four files.",
		"Verified: the alignment check passed at every viewport.",
		"Applying the new palette, the page now shows the yellow-red accent in every section.",
	} {
		if answerIsDeferredPlan(text) {
			t.Fatalf("%q was wrongly classified as a deferred action", text)
		}
	}
}

// The turn-level guard compares token overlap, not raw bytes: a repeated
// promise with one changed word is still the same non-action.
func TestStatusTextSimilarityRecognizesRewordedFiller(t *testing.T) {
	first := statusTextFingerprint("Applying the smooth motion edits now and re-verifying on the same target.")
	second := statusTextFingerprint("Applying the smooth motion edits and re-verifying on the same target now.")
	if !similarStatusText(first, second) {
		t.Fatalf("reworded filler was not recognized:\n  %q\n  %q", first, second)
	}
	other := statusTextFingerprint("The palette is now yellow-red in styles.css and the favicon.")
	if similarStatusText(first, other) {
		t.Fatalf("a substantive result was treated as the same status line:\n  %q\n  %q", first, other)
	}
}
