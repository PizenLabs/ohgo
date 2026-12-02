package tui

import (
	"strings"
	"testing"
)

// The experience surface projects value, not lifecycle. Promoted or monitored
// records are useful; candidates and validated records stay under review;
// rejected and retired records are dismissed.
func TestExperienceValueProjection(t *testing.T) {
	cases := map[string]ExperienceValue{
		"promoted":  ExperienceUseful,
		"monitored": ExperienceUseful,
		"candidate": ExperienceUnderReview,
		"validated": ExperienceUnderReview,
		"rejected":  ExperienceDismissed,
		"retired":   ExperienceDismissed,
	}
	for status, want := range cases {
		if got := ExperienceValueFor(status); got != want {
			t.Errorf("status %q -> %q, want %q", status, got, want)
		}
	}
}

// A report never turns raw observation counts or unvalidated candidates into
// advice. Only active lessons are shown by statement; the rest are counts.
func TestExperienceReportStaysQuietOnCandidates(t *testing.T) {
	views := []ExperienceView{
		{ID: "experience:a", Status: "candidate", Statement: "speculative one", Observations: 1},
		{ID: "experience:b", Status: "candidate", Statement: "speculative two", Observations: 1},
		{ID: "experience:c", Status: "rejected", Statement: "contradicted", Contradictions: 5},
	}
	out := FormatExperienceReport(views)
	if !strings.Contains(out, "no validated lessons yet") {
		t.Fatalf("candidate report = %q", out)
	}
	if !strings.Contains(out, "under review: 2") {
		t.Fatalf("review count missing: %q", out)
	}
	if !strings.Contains(out, "dismissed: 1") {
		t.Fatalf("dismissed count missing: %q", out)
	}
	for _, leak := range []string{"speculative", "contradicted", "obs=", "contras="} {
		if strings.Contains(out, leak) {
			t.Fatalf("report leaked %q: %q", leak, out)
		}
	}
}

// Active lessons are the only records whose statement reaches the user, and
// the list is bounded.
func TestExperienceReportShowsOnlyActiveLessons(t *testing.T) {
	var views []ExperienceView
	for i := 0; i < 5; i++ {
		views = append(views, ExperienceView{
			ID: "experience:useful", Status: "promoted",
			Statement: "useful lesson", Hint: "apply the shorter path",
		})
	}
	views = append(views, ExperienceView{ID: "experience:r", Status: "candidate", Statement: "never shown"})
	out := FormatExperienceReport(views)
	if strings.Count(out, "useful lesson") != 3 {
		t.Fatalf("active lesson bound = %q", out)
	}
	if !strings.Contains(out, "… 2 more") {
		t.Fatalf("remaining active lessons not counted: %q", out)
	}
	if strings.Contains(out, "never shown") {
		t.Fatalf("candidate surfaced as advice: %q", out)
	}
}
