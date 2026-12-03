package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// A review reason describes the current review boundary. A running or finished
// task may still carry the durable historical value (older checkpoints), but
// the UI must not present it as a live warning.
func TestTaskSurfacesHideReviewReasonOutsideReview(t *testing.T) {
	for _, status := range []string{"RUNNING", "PAUSED", "COMPLETED", "FAILED", "CANCELLED"} {
		t.Run(status, func(t *testing.T) {
			resume := TaskResume{
				ID:           "t1",
				Status:       status,
				Objective:    "fix the parser",
				ReviewReason: "the change was not verified",
			}
			if text := taskStatusText(resume, false); strings.Contains(strings.ToLower(text), "needs review") {
				t.Fatalf("%s status still presents a review warning: %q", status, text)
			}
			projection := TaskProjection{
				ID:           "t1",
				Status:       status,
				Objective:    "fix the parser",
				ReviewReason: "the change was not verified",
			}
			for _, insight := range sidebarInsights(&projection) {
				if strings.HasPrefix(insight, "review:") {
					t.Fatalf("%s sidebar still presents a review warning: %q", status, insight)
				}
			}
		})
	}
}

// While the review is open the reason is the most useful row and must remain.
func TestTaskSurfacesShowCurrentReviewReason(t *testing.T) {
	resume := TaskResume{
		ID:           "t1",
		Status:       "NEEDS_REVIEW",
		Objective:    "fix the parser",
		ReviewReason: "the change was not verified",
	}
	if text := taskStatusText(resume, false); !strings.Contains(text, "the change was not verified") {
		t.Fatalf("review status lost its reason: %q", text)
	}
	projection := TaskProjection{
		ID:           "t1",
		Status:       "NEEDS_REVIEW",
		Objective:    "fix the parser",
		ReviewReason: "the change was not verified",
	}
	found := false
	for _, insight := range sidebarInsights(&projection) {
		if strings.Contains(insight, "the change was not verified") {
			found = true
		}
	}
	if !found {
		t.Fatal("the sidebar lost the current review reason")
	}
}

// A durable review is a resting state, not readiness. The header is the only
// persistent surface once the transcript scrolls and the task rail closes (a
// review with no todos has no rail), so reporting "idle" there would present a
// stop waiting on a human as an empty prompt.
func TestRestingReviewOwnsTheHeaderPhase(t *testing.T) {
	forceTrueColor(t)
	s := New()
	s.Apply(TerminalResized{Width: 100, Height: 30})
	s.Apply(TaskProjected{Projection: TaskProjection{
		ID: "t1", Status: "NEEDS_REVIEW", Objective: "prove the parser",
		ReviewReason: "the answer was not published: the plan is open",
		// No todos: the task rail stays closed, so only the header can report
		// the review.
	}})

	if got := DeriveRuntime(s); got != RuntimeReview {
		t.Fatalf("runtime = %s, want %s", got, RuntimeReview)
	}
	if phase, ok := HeaderPhase(s); !ok || phase != RuntimeReview {
		t.Fatalf("header phase = %s/%v, want the resting review", phase, ok)
	}

	out := Render(s)
	header := strings.Split(out, "\n")[0]
	if !strings.Contains(ansi.Strip(header), "needs review") {
		t.Fatalf("header did not name the review: %q", header)
	}
	if strings.Contains(ansi.Strip(header), "idle") {
		t.Fatalf("header reported a review as idle: %q", header)
	}
	warning := rgbSeq(DarkTokens().Warning)
	if !strings.Contains(header, "\x1b[38;2;"+warning+"m⚠") ||
		!strings.Contains(header, "\x1b[38;2;"+warning+"mneeds review") {
		t.Fatalf("review phase did not take the warning role: %q", header)
	}
}

// The review phase is a resting state, never a claim that outlives the task or
// overrides active work. A running turn owns the activity surface, and a
// terminal projection returns to idle even when it still carries the historical
// review reason.
func TestReviewPhaseYieldsToWorkAndTerminalTasks(t *testing.T) {
	s := New()
	s.Apply(TerminalResized{Width: 100, Height: 30})
	s.Apply(TaskProjected{Projection: TaskProjection{
		ID: "t1", Status: "NEEDS_REVIEW", Objective: "prove the parser",
	}})
	s.Apply(UserSubmitted{Text: "continue"})
	if got := DeriveRuntime(s); got != RuntimeWorking {
		t.Fatalf("runtime = %s, want the active turn", got)
	}

	s = New()
	s.Apply(TerminalResized{Width: 100, Height: 30})
	s.Apply(TaskProjected{Projection: TaskProjection{
		ID: "t1", Status: "COMPLETED", Objective: "prove the parser",
		ReviewReason: "the historical review boundary",
	}})
	if got := DeriveRuntime(s); got != RuntimeIdle {
		t.Fatalf("terminal task runtime = %s, want idle", got)
	}
}

// Output-first has no full header, so its persistent status row must name the
// same resting review. Otherwise the only remaining trace is the turn footer,
// which scrolls away.
func TestLiveStatusNamesRestingReview(t *testing.T) {
	s := New()
	s.Apply(TerminalResized{Width: 96, Height: 24})
	s.Apply(TaskProjected{Projection: TaskProjection{
		ID: "t1", Status: "NEEDS_REVIEW", Objective: "prove the parser",
	}})
	line := ansi.Strip(liveStatusLine(s, PaletteFor(s.Theme), ComputeLayout(s)))
	if !strings.Contains(line, RuntimeMarker(RuntimeReview)+" needs review") {
		t.Fatalf("live status lost the review phase: %q", line)
	}
}
