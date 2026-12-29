package tui

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
)

func TestOperatorTextHidesInternalClosureVocabulary(t *testing.T) {
	rawReason := "the action surface was closed by projection.answer_boundary: the evidence phase is complete; the next output must be the final answer; the model did not answer"
	reason := sanitizeReviewReason(rawReason)
	if strings.Contains(reason, "projection.") || strings.Contains(reason, "answer_boundary") {
		t.Fatalf("review reason leaked internal closure vocabulary: %q", reason)
	}
	if !strings.Contains(reason, "/task resume") {
		t.Fatalf("review reason has no concrete next action: %q", reason)
	}

	conclusion := agent.RunConclusion{
		Status:          agent.ConclusionUnresolved,
		Reason:          agent.ConclusionToolSurfaceClosed,
		SurfaceClosedBy: "projection.answer_boundary",
		Summary:         "Completed: Read: index.html.\nBlocked: " + rawReason + "\nNext: /task resume task-1",
	}
	summary := sanitizeConclusionSummary(conclusion)
	if strings.Contains(summary, "projection.") || strings.Contains(summary, "answer_boundary") {
		t.Fatalf("rendered conclusion leaked internal closure vocabulary:\n%s", summary)
	}
	for _, want := range []string{"Completed:", "Blocked:", "no final response was produced", "Next:"} {
		if !strings.Contains(summary, want) {
			t.Fatalf("summary missing %q:\n%s", want, summary)
		}
	}
}

func TestReviewResolutionDistinguishesGapsFromBlockers(t *testing.T) {
	changedNoChecks := []agent.Turn{{Results: []agent.ToolOutcome{{
		ToolName: "edit", Args: map[string]any{"path": "index.html"},
		Result: agent.Result{Text: "edited", Mutates: true},
	}}}}
	if got := turnResolution(agent.Proof{}, nil, changedNoChecks); got != string(agent.ResolutionPartialWithGaps) {
		t.Fatalf("change with Checks: 0 resolution = %q, want PARTIAL_WITH_GAPS", got)
	}
	closed := &agent.RunConclusion{
		Status: agent.ConclusionUnresolved, Reason: agent.ConclusionToolSurfaceClosed,
		SurfaceClosedBy: "projection.answer_boundary",
	}
	if got := turnResolution(agent.Proof{}, closed, nil); got != string(agent.ResolutionUnresolved) {
		t.Fatalf("closed answer boundary resolution = %q, want UNRESOLVED", got)
	}
	verification := &agent.RunConclusion{
		Status: agent.ConclusionUnresolved, Reason: agent.ConclusionVerificationNotEstablished,
	}
	if got := turnResolution(agent.Proof{}, verification, nil); got != string(agent.ResolutionPartialWithGaps) {
		t.Fatalf("verification gap resolution = %q, want PARTIAL_WITH_GAPS", got)
	}

	footer := reviewFooter("the action surface was closed by projection.answer_boundary", nil, "task-1")
	footer.Resolution = string(agent.ResolutionUnresolved)
	rows := footerRows(footer, 80)
	if len(rows) < 2 || !strings.Contains(rows[1].text, "UNRESOLVED") {
		t.Fatalf("footer rows = %+v, want the resolution on the progress row", rows)
	}
	if !strings.Contains(footer.Next, "/task resume task-1") {
		t.Fatalf("next = %q, want the explicit resume action", footer.Next)
	}
	if !strings.Contains(footer.Headline, "answer boundary") {
		t.Fatalf("headline = %q, want the concise answer-boundary state", footer.Headline)
	}
	// The footer progress telemetry remains secondary; the headline and next
	// action are the primary operator decision.
}
