package agent

import (
	"context"
	"testing"

	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// ladders are two models with different native vocabularies. They are the
// capability difference a policy must observe; no universal low/medium/high
// value is assumed.
func ladderModel(id string, ladder ...string) ai.Model {
	return ai.Model{Provider: "test", ID: id, Reasoning: true, ReasoningEfforts: ladder}
}

// The policy sees the model that will answer each request, and the request
// boundary drops a native level that model does not publish. A host may
// resolve against a stale model after a switch; forwarding the value would
// claim a capability the provider does not have.
func TestReasoningPolicyIsConfinedToTheAnsweringModel(t *testing.T) {
	model := ladderModel("limited", "low", "high")
	stream, requests := scriptedStream(ai.AssistantMessage{
		Content:    []ai.ContentBlock{ai.TextContent{Text: "done"}},
		StopReason: ai.StopEndTurn,
	})
	loop, err := New(Config{Model: model, Stream: stream, Tools: []Tool{newScriptedTool("read", "ok")}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	var saw ai.Model
	loop.SetReasoningPolicy(func(facts ReasoningFacts) (bool, string) {
		saw = facts.Model
		return true, "medium"
	})
	if _, err := loop.Run(context.Background(), []Message{UserMessage{Text: "go"}}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if saw.Ref() != model.Ref() {
		t.Fatalf("policy model = %q, want the request's model %q", saw.Ref(), model.Ref())
	}
	sent := requests()[0]
	if sent.Reasoning || sent.ReasoningEffort != "" {
		t.Fatalf("request reasoning = %v/%q, want an unadvertised level omitted", sent.Reasoning, sent.ReasoningEffort)
	}
	if applied := loop.LastReasoning(); applied.Enabled || applied.Effort != "" || applied.Model != model.Ref() {
		t.Fatalf("applied trace = %+v, want omitted for %s", applied, model.Ref())
	}
}

// A supported policy value reaches the provider, and the trace names exactly
// what was sent. Without this half the omission above could be a mute policy.
func TestReasoningPolicySupportedLevelReachesTheRequest(t *testing.T) {
	model := ladderModel("limited", "low", "high")
	stream, requests := scriptedStream(ai.AssistantMessage{
		Content:    []ai.ContentBlock{ai.TextContent{Text: "done"}},
		StopReason: ai.StopEndTurn,
	})
	loop, err := New(Config{Model: model, Stream: stream, Tools: []Tool{newScriptedTool("read", "ok")}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	loop.SetReasoningPolicy(func(ReasoningFacts) (bool, string) { return true, "high" })
	if _, err := loop.Run(context.Background(), []Message{UserMessage{Text: "go"}}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	sent := requests()[0]
	if !sent.Reasoning || sent.ReasoningEffort != "high" {
		t.Fatalf("request reasoning = %v/%q, want high", sent.Reasoning, sent.ReasoningEffort)
	}
	if applied := loop.LastReasoning(); !applied.Enabled || applied.Effort != "high" || applied.Model != model.Ref() {
		t.Fatalf("applied trace = %+v, want high on %s", applied, model.Ref())
	}
}

// A model without a reasoning control never receives a fabricated level, even
// if a stale host policy still asks for one.
func TestReasoningPolicyCannotEnableANonReasoningModel(t *testing.T) {
	model := ai.Model{Provider: "test", ID: "plain"}
	stream, requests := scriptedStream(ai.AssistantMessage{
		Content:    []ai.ContentBlock{ai.TextContent{Text: "done"}},
		StopReason: ai.StopEndTurn,
	})
	loop, err := New(Config{Model: model, Stream: stream, Tools: []Tool{newScriptedTool("read", "ok")}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	loop.SetReasoningPolicy(func(ReasoningFacts) (bool, string) { return true, "high" })
	if _, err := loop.Run(context.Background(), []Message{UserMessage{Text: "go"}}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	sent := requests()[0]
	if sent.Reasoning || sent.ReasoningEffort != "" {
		t.Fatalf("request reasoning = %v/%q, want omitted", sent.Reasoning, sent.ReasoningEffort)
	}
}

// A tool-boundary handoff can replace the model inside one run. The next
// request resolves against the new model's ladder instead of carrying the
// first model's raw level.
func TestReasoningPolicyRemapsAfterAHandoff(t *testing.T) {
	first := ladderModel("first", "high")
	second := ladderModel("second", "minimal", "low")
	stream, requests := scriptedStream(
		ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.ToolCall{ID: "c1", Name: "read", Arguments: map[string]any{"value": "x"}}},
			StopReason: ai.StopToolUse,
		},
		ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.TextContent{Text: "done"}},
			StopReason: ai.StopEndTurn,
		},
	)
	loop, err := New(Config{Model: first, Stream: stream, Tools: []Tool{newScriptedTool("read", "ok")}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	var seen []string
	loop.SetReasoningPolicy(func(facts ReasoningFacts) (bool, string) {
		ladder := facts.Model.ReasoningEfforts
		if len(ladder) == 0 {
			return false, ""
		}
		seen = append(seen, facts.Model.ID)
		return true, ladder[len(ladder)-1]
	})
	loop.SetWorkspaceHandoff(func(ai.ToolCall, Tool, map[string]any) bool {
		loop.SetModel(second)
		return true
	})
	if _, err := loop.Run(context.Background(), []Message{UserMessage{Text: "go"}}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	sent := requests()
	if len(sent) != 2 {
		t.Fatalf("provider requests = %d, want 2", len(sent))
	}
	if sent[0].Model.ID != "first" || sent[0].ReasoningEffort != "high" {
		t.Errorf("first request = %s/%q, want first/high", sent[0].Model.ID, sent[0].ReasoningEffort)
	}
	if sent[1].Model.ID != "second" || sent[1].ReasoningEffort != "low" {
		t.Errorf("second request = %s/%q, want second/low", sent[1].Model.ID, sent[1].ReasoningEffort)
	}
	if len(seen) != 2 || seen[0] != "first" || seen[1] != "second" {
		t.Fatalf("policy models = %v, want [first second]", seen)
	}
	if applied := loop.LastReasoning(); applied.Model != second.Ref() || applied.Effort != "low" {
		t.Fatalf("applied trace = %+v, want the second model's low level", applied)
	}
}
