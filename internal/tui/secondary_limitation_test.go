package tui

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// changedAndChecked is the smallest completed mutation run: one observed edit,
// one successful check of the given class, and a final answer.
func changedAndChecked(class agent.VerificationClass, answer string) []agent.Turn {
	return []agent.Turn{
		{Results: []agent.ToolOutcome{{
			ToolName: "edit",
			Result: agent.Result{
				Text:          "edited",
				Mutates:       true,
				AffectedPaths: []string{"styles.css"},
			},
		}}},
		{Results: []agent.ToolOutcome{{
			ToolName: "verify",
			Result: agent.Result{
				Text:     "verification: PASS",
				Executes: true,
				Finished: true,
				Verifies: true,
				Verification: &agent.VerificationEvidence{
					Command: "verify",
					Check:   contract.CheckAny,
					Class:   class,
				},
			},
		}}},
		{Assistant: ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.TextContent{Text: answer}},
			StopReason: ai.StopEndTurn,
		}},
	}
}

// A completed change whose only missing quality is one this runtime cannot
// measure closes with the clean verified footer and a deterministic limitation
// note. It must not render the review handoff or a resume directive, because no
// work remains and no further turn could produce the missing measurement.
func TestUnmeasurableQualityClosesWithVerifiedFooter(t *testing.T) {
	intent := workspace.BuildIntentContract("Fix the scroll so it does not lag.")
	turns := changedAndChecked(agent.VerificationLoop,
		"The row now loops continuously; timing and smoothness were not measured.")
	out := classifyTaskOutcome(nil, turns, intent, nil, nil, "", false, agent.EvidenceProvenance{})
	if out.Action != taskActionCompleteLimited {
		t.Fatalf("action = %v, want a limited completion (reason %q)", out.Action, out.Reason)
	}
	if !strings.Contains(strings.ToLower(out.Reason), "performance") {
		t.Fatalf("completion reason = %q, want the unmeasured quality named", out.Reason)
	}
	footer := turnFooterForOutcomeWithTask(out.Action, out.Reason, "", nil, turns, "build", out.Proof, "t1")
	if footer == nil || footer.Kind != FooterVerified {
		t.Fatalf("footer = %+v, want the verified completion footer", footer)
	}
	rendered := footerText(footer)
	if !strings.HasPrefix(rendered, footerVerifiedGlyph+" verified") {
		t.Fatalf("footer = %q, want a clean verified line", rendered)
	}
	if strings.Contains(rendered, footerReviewGlyph+" Paused") {
		t.Fatalf("footer = %q, a completed task must not render the review handoff", rendered)
	}
	if !strings.Contains(rendered, "limitation:") {
		t.Fatalf("footer = %q, want the runtime limitation recorded", rendered)
	}
}

// A modality the request names is mandatory. When the run only ran a static
// check, the completion boundary is a review: the footer names verification,
// keeps the technical reason for /task, and offers the resumable task.
func TestMissingRequiredObservationClosesWithReviewHandoff(t *testing.T) {
	intent := workspace.BuildIntentContract(
		"Change the projects row so it scrolls continuously in a closed loop.")
	turns := changedAndChecked(agent.VerificationTest, "Updated the projects row animation.")
	out := classifyTaskOutcome(nil, turns, intent, nil, nil, "", false, agent.EvidenceProvenance{})
	if out.Action != taskActionReview {
		t.Fatalf("action = %v, want NEEDS_REVIEW (reason %q)", out.Action, out.Reason)
	}
	if !strings.Contains(strings.ToLower(out.Reason), "loop") {
		t.Fatalf("review reason = %q, want the missing loop observation named", out.Reason)
	}
	footer := turnFooterForOutcomeWithTask(out.Action, out.Reason, "", nil, turns, "build", out.Proof, "t1")
	if footer == nil || footer.Kind != FooterReview {
		t.Fatalf("footer = %+v, want the review handoff", footer)
	}
	if got := footer.Headline; !strings.HasPrefix(got, "Paused — verification") {
		t.Fatalf("headline = %q, want the verification boundary named", got)
	}
	if !strings.Contains(footer.Next, "/task resume t1") {
		t.Fatalf("next = %q, want the resumable task identity", footer.Next)
	}
	if !strings.Contains(footer.Detail, "loop") {
		t.Fatalf("detail = %q, want the technical evidence reason retained", footer.Detail)
	}
}

// The recorded false review: a layout fix whose required geometry check passed,
// with the answer honestly noting that an unrequested continuous-scroll motion
// sample was not taken. The model's caveat is not a contract gap, so the turn
// completes cleanly and the footer is the verified line, not the review handoff.
func TestUnrequestedMotionCaveatDoesNotBlockLayoutCompletion(t *testing.T) {
	intent := workspace.BuildIntentContract(`but currently the project display part is stuck to the screen edge, I want it to be adjusted symmetrically with the website @"Screenshot 2026-11-28 at 5.06.31 PM.png"`)
	if intent.Kind != workspace.ObjectiveMutation || intent.Ambiguous {
		t.Fatalf("layout contract = %+v, want a non-ambiguous mutation", intent)
	}
	target := agent.TargetIdentity{
		Kind:    "browser",
		Primary: ".projects .section-heading,.projects__viewport",
	}
	turns := []agent.Turn{
		{Results: []agent.ToolOutcome{{ToolName: "verify", Result: agent.Result{
			Text: "verification: FAIL; viewport does not align", IsError: true,
			FailureClass: agent.ToolFailureVerification,
			Diagnosis:    &agent.VerificationEvidence{Class: agent.VerificationBehavioral, Target: target},
		}}}},
		{Results: []agent.ToolOutcome{{
			ToolName: "edit",
			Result:   agent.Result{Text: "edited", Mutates: true, AffectedPaths: []string{"styles.css"}},
		}}},
		{Results: []agent.ToolOutcome{{ToolName: "verify", Result: agent.Result{
			Text: "verification: PASS; geometry aligned", Verifies: true,
			Verification: &agent.VerificationEvidence{Class: agent.VerificationBehavioral, Target: target},
		}}}},
		{Assistant: ai.AssistantMessage{
			Content: []ai.ContentBlock{ai.TextContent{Text: "Completed: centered the projects display within the website column.\n\n" +
				"Verified: the alignment check passed.\n\n" +
				"Limitation: the continuous scrolling animation was not motion-sampled in this check, so seamless looping is not established."}},
			StopReason: ai.StopEndTurn,
		}},
	}
	out := classifyTaskOutcome(nil, turns, intent, nil, nil, "", false, agent.EvidenceProvenance{})
	if out.Action != taskActionComplete {
		t.Fatalf("action = %v (%s), want a clean completion; the caveat was secondary", out.Action, out.Reason)
	}
	footer := turnFooterForOutcomeWithTask(out.Action, out.Reason, "", nil, turns, "build", out.Proof, "t1")
	if footer == nil || footer.Kind != FooterVerified {
		t.Fatalf("footer = %+v, want the verified completion footer", footer)
	}
	if rendered := footerText(footer); strings.Contains(rendered, footerReviewGlyph+" Paused") {
		t.Fatalf("footer = %q, a completed layout fix must not render the review handoff", rendered)
	}
}

// A runaway status loop is a review boundary with its own explanation. The
// footer must name what happened instead of the generic evidence-boundary
// sentence, and the runtime conclusion must keep the task resumable without
// implying the requested work was completed.
func TestRepetitiveOutputClosesWithClearHandoff(t *testing.T) {
	intent := workspace.BuildIntentContract("I want to add smooth motion effects.")
	out := classifyTaskOutcome(agent.ErrRepetitiveOutput, nil, intent, nil, nil, "", false, agent.EvidenceProvenance{})
	if out.Action != taskActionReview {
		t.Fatalf("action = %v, want NEEDS_REVIEW", out.Action)
	}
	footer := turnFooterForOutcomeWithTask(out.Action, out.Reason, out.Reason, agent.ErrRepetitiveOutput, nil, "build", out.Proof, "t1")
	if footer == nil || footer.Kind != FooterReview {
		t.Fatalf("footer = %+v, want the review handoff", footer)
	}
	if !strings.Contains(footer.Headline, "repeated status text") {
		t.Fatalf("headline = %q, want the repetition named", footer.Headline)
	}
	if !strings.Contains(footer.Next, "/task resume t1") {
		t.Fatalf("next = %q, want the resumable task", footer.Next)
	}
	conclusion := runtimeFinalizationConclusion(out.Reason, nil, out.Proof, "t1", "BUILD")
	if conclusion.Reason != agent.ConclusionRepetitionStalled {
		t.Fatalf("conclusion reason = %q, want %q", conclusion.Reason, agent.ConclusionRepetitionStalled)
	}
	if !strings.Contains(conclusion.Summary, "no result was recorded") {
		t.Fatalf("conclusion = %q, want the observed stop explained", conclusion.Summary)
	}
}
