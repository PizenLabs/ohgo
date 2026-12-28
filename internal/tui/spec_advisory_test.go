package tui

import (
	"strings"
	"testing"
)

// The task-creation advisory is visible as its own non-blocking hint and never
// masquerades as a needs_review warning.
func TestTaskSpecAdvisoryIsNonBlocking(t *testing.T) {
	projection := TaskProjection{
		ID:           "t1",
		Status:       "RUNNING",
		Objective:    "make the parser robust",
		SpecAdvisory: "the request does not name a verifiable target or behavioural check",
	}
	insights := strings.Join(sidebarInsights(&projection), "\n")
	if !strings.Contains(insights, "spec advisory:") ||
		!strings.Contains(insights, "verifiable target") {
		t.Fatalf("sidebar insights = %q, want the spec advisory", insights)
	}
	if strings.Contains(insights, "review:") {
		t.Fatalf("spec advisory was rendered as review: %q", insights)
	}
	resume := TaskResume{
		ID:           "t1",
		Status:       "RUNNING",
		Objective:    "make the parser robust",
		SpecAdvisory: "the request does not name a verifiable target or behavioural check",
	}
	text := taskStatusText(resume, false)
	if !strings.Contains(text, "spec advisory:") {
		t.Fatalf("task status = %q, want the spec advisory", text)
	}
	if strings.Contains(strings.ToLower(text), "needs review") {
		t.Fatalf("spec advisory was conflated with needs review: %q", text)
	}
}
