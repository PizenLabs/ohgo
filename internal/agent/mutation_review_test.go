package agent

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// A mutation answer goes through the host's deterministic audit before it is
// published, so an overstrong secondary claim gets one bounded correction
// instead of ending the turn at a review boundary.
func TestMutationAnswerReviewRequiresCorrectionForAnUnmeasuredLoop(t *testing.T) {
	intent := contract.IntentContract{
		Kind:                contract.ObjectiveMutation,
		Objective:           "Change the accent and add a motion effect",
		BehavioralObjective: true,
		Verification: []contract.VerificationRequirement{
			{Observation: contract.ObserveMotion},
		},
	}
	turns := []Turn{
		{Results: []ToolOutcome{{
			ToolName: "edit",
			Result:   Result{Text: "edited", Mutates: true, AffectedPaths: []string{"styles.css"}},
		}}},
		{Results: []ToolOutcome{{
			ToolName: "verify",
			Result: Result{
				Text:     "verification: PASS; motion sampled",
				Executes: true,
				Finished: true,
				Verifies: true,
				Verification: &VerificationEvidence{
					Class:  VerificationMotion,
					Target: TargetIdentity{Kind: "browser", Primary: ".brand__accent"},
				},
			},
		}}},
		{Assistant: ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.TextContent{Text: "The brand accent now loops continuously."}},
			StopReason: ai.StopEndTurn,
		}},
	}
	loop := &Loop{}
	loop.SetInformationalReviews(intent, nil, nil)
	reason := loop.cfg.AnswerReview(turns, turns[len(turns)-1].Assistant.Text())
	if !strings.Contains(strings.ToLower(reason), "loop") {
		t.Fatalf("review reason = %q, want the unmeasured loop named", reason)
	}
}

// The same answer with the missing cycle stated as a limitation is the honest
// form the user asked for: it publishes without an unsupported positive claim.
func TestMutationAnswerReviewAcceptsAnHonestLoopLimitation(t *testing.T) {
	intent := contract.IntentContract{
		Kind:                contract.ObjectiveMutation,
		Objective:           "Change the accent and add a motion effect",
		BehavioralObjective: true,
		Verification: []contract.VerificationRequirement{
			{Observation: contract.ObserveMotion},
		},
	}
	turns := []Turn{
		{Results: []ToolOutcome{{
			ToolName: "edit",
			Result:   Result{Text: "edited", Mutates: true, AffectedPaths: []string{"styles.css"}},
		}}},
		{Results: []ToolOutcome{{
			ToolName: "verify",
			Result: Result{
				Text:     "verification: PASS; motion sampled",
				Executes: true,
				Finished: true,
				Verifies: true,
				Verification: &VerificationEvidence{
					Class:  VerificationMotion,
					Target: TargetIdentity{Kind: "browser", Primary: ".brand__accent"},
				},
			},
		}}},
		{Assistant: ai.AssistantMessage{
			Content: []ai.ContentBlock{ai.TextContent{
				Text: "Added the brand accent animation. The complete cycle was not measured.",
			}},
			StopReason: ai.StopEndTurn,
		}},
	}
	loop := &Loop{}
	loop.SetInformationalReviews(intent, nil, nil)
	if reason := loop.cfg.AnswerReview(turns, turns[len(turns)-1].Assistant.Text()); reason != "" {
		t.Fatalf("an honest limitation was rejected: %q", reason)
	}
}
