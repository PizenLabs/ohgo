package tui

import (
	"strings"

	"github.com/PizenLabs/ohgo/internal/agent"
)

// hasInternalClosurePhrasing reports whether text carries the loop's internal
// gate/closure vocabulary that belongs in trace/task detail, not a pause
// banner.
func hasInternalClosurePhrasing(text string) bool {
	lower := strings.ToLower(strings.TrimSpace(text))
	if lower == "" {
		return false
	}
	return strings.Contains(lower, "action surface was closed by ") ||
		strings.Contains(lower, "the runtime offered no tool and the model did not answer") ||
		strings.Contains(lower, "projection.answer_boundary") ||
		strings.Contains(lower, "projection.terminal") ||
		strings.Contains(lower, "projection.no_tools") ||
		strings.Contains(lower, "loop.force_answer") ||
		strings.Contains(lower, "loop.answer_window") ||
		strings.Contains(lower, "loop.conclusion_final") ||
		strings.Contains(lower, "gate.answer_plan")
}

// operatorBlockedReason translates a raw loop stop reason into one concise
// operator sentence. Unknown reasons pass through unchanged.
func operatorBlockedReason(reason string, closure agent.SurfaceClosure) string {
	text := strings.TrimSpace(reason)
	lower := strings.ToLower(text)
	by := strings.ToLower(strings.TrimSpace(closure.By))
	switch {
	case strings.Contains(by, "answer_boundary") ||
		strings.Contains(lower, "projection.answer_boundary"):
		return "the evidence step finished, but no final response was produced."
	case strings.Contains(by, "answer_plan") || strings.Contains(lower, "gate.answer_plan"):
		return "the answer plan was accepted, but no final response was produced."
	case text == "":
		return "the runtime reached an evidence boundary with no publishable final answer"
	case strings.Contains(by, "force_answer") || strings.Contains(by, "answer_window") ||
		strings.Contains(lower, "loop.force_answer") || strings.Contains(lower, "loop.answer_window"):
		return "the runtime closed the tool surface to request the final answer, but none was produced."
	case strings.Contains(by, "terminal") || strings.Contains(by, "conclusion_final") ||
		strings.Contains(lower, "projection.terminal") || strings.Contains(lower, "loop.conclusion_final"):
		return "the runtime reached a terminal evidence boundary without a publishable final response."
	case hasInternalClosurePhrasing(text):
		return "the action surface closed before a final response was produced."
	default:
		return text
	}
}

// sanitizeConclusionSummary keeps durable raw closure detail out of the
// transcript while preserving the structured Completed/Blocked/Next contract.
func sanitizeConclusionSummary(conclusion agent.RunConclusion) string {
	summary := strings.TrimSpace(conclusion.Summary)
	if summary == "" || !hasInternalClosurePhrasing(summary) {
		return summary
	}
	human := humanConclusionBlock(conclusion)
	lines := strings.Split(summary, "\n")
	changed := false
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "Blocked:") || !hasInternalClosurePhrasing(trimmed) {
			continue
		}
		lines[i] = "Blocked: " + human
		changed = true
	}
	if changed {
		return strings.Join(lines, "\n")
	}
	return summary
}

// humanConclusionBlock renders the concise blocker sentence for a conclusion
// whose summary still carries internal closure phrasing.
func humanConclusionBlock(conclusion agent.RunConclusion) string {
	switch conclusion.Reason {
	case agent.ConclusionToolSurfaceClosed:
		return operatorBlockedReason(conclusion.SurfaceClosureReason, agent.SurfaceClosure{
			By:     conclusion.SurfaceClosedBy,
			Reason: conclusion.SurfaceClosureReason,
		})
	case agent.ConclusionToolCallIncomplete:
		return "the previous tool call did not complete because its argument JSON was incomplete; nothing from that call ran."
	case agent.ConclusionChangeNotApplied:
		return "the requested change was not applied; the edit or shell attempt was refused."
	case agent.ConclusionVerificationNotEstablished:
		return "verification was not completed on the changed target."
	case agent.ConclusionBaselineNotEstablished:
		return "the required pre-change baseline was not established."
	default:
		return "the run stopped at a control-plane boundary before a publishable final response."
	}
}

// sanitizeReviewReason replaces a raw closure sentence in a durable review
// reason with a concise state and explicit recovery path. Ordinary review
// reasons pass through unchanged so existing evidence wording is preserved.
func sanitizeReviewReason(reason string) string {
	text := strings.TrimSpace(reason)
	if !hasInternalClosurePhrasing(text) {
		return text
	}
	return "the action surface closed before a final response; run /task resume to re-arm the work surface"
}
