package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
)

// interfaceFixture is the fixed repository for the interface-dispatch
// comparison: the only call to Save goes through the Saver interface, so the
// static graph can identify the call site but cannot bind it to MemStore.
func interfaceFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"go.mod": "module example.com/iface\n\ngo 1.22\n",
		"store.go": `package iface

// Saver persists records.
type Saver interface {
	Save(v string) error
}

// MemStore is one implementation.
type MemStore struct{ rows []string }

// Save appends one record.
func (m *MemStore) Save(v string) error { m.rows = append(m.rows, v); return nil }

// Service coordinates writes through the interface.
type Service struct{ saver Saver }

// NewService builds a Service.
func NewService(s Saver) *Service { return &Service{saver: s} }

// Commit saves a value through the interface.
func (s *Service) Commit(v string) error { return s.saver.Save(v) }
`,
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func refsInterfaceCall() ai.AssistantMessage {
	return ai.AssistantMessage{
		Content: []ai.ContentBlock{ai.ToolCall{
			ID:        "refs-saver-save",
			Name:      "refs",
			Arguments: map[string]any{"symbol": "Saver.Save", "relation": "callers"},
		}},
		StopReason: ai.StopToolUse,
	}
}

func answerPlanCall() ai.AssistantMessage {
	return ai.AssistantMessage{
		Content: []ai.ContentBlock{ai.ToolCall{
			ID:   "plan-interface",
			Name: "prepare_answer",
			Arguments: map[string]any{
				"claims": []any{
					"Saver.Save is a method on the Saver interface.",
				},
				"limitations": []any{
					"The call sites for Saver.Save remain UNKNOWN; the concrete dispatch cannot be bound from the static evidence.",
				},
			},
		}},
		StopReason: ai.StopToolUse,
	}
}

func unknownRelationshipAnswer() ai.AssistantMessage {
	return ai.AssistantMessage{
		Content:    []ai.ContentBlock{ai.TextContent{Text: "The call sites for Saver.Save are UNKNOWN; the static evidence resolves the Saver interface type but cannot bind a concrete dispatch."}},
		StopReason: ai.StopEndTurn,
	}
}

// TestInterfaceDispatchFacetComparison is the scripted model comparison for the
// interface-dispatch bound and the completion exception. The model is scripted:
// one reference lookup on an interface method selector, an answer plan that
// names the limitation, then an honest UNKNOWN answer. The loop, tool set,
// projector, evidence state, plan gate, and completion evaluator are production
// code.
//
// Two contracts are measured. The selector is not an addressable static target,
// so the relationship facet becomes a reported limitation instead of staying
// MISSING. And because the run observed no positive call-site item while its
// own lookup established the interface base, the answer that names the facet as
// UNKNOWN is the completed result rather than a NEEDS_REVIEW gap. Without the
// exception the identical script ends NEEDS_REVIEW at the answer review.
func TestInterfaceDispatchFacetComparison(t *testing.T) {
	root := interfaceFixture(t)
	opts := options{root: root, settings: config.Default(), autoApprove: true}
	opts.setAuthority(workspace.Ask)
	toolSet := buildTools(opts, ai.NewRegistry())
	loop, err := agent.New(agent.Config{
		Model:     catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream:    scriptedCompletionStream(refsInterfaceCall(), answerPlanCall(), unknownRelationshipAnswer()),
		Tools:     toolSet,
		Authorize: opts.newSecurityGate(nil),
		MaxTurns:  6,
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	var out bytes.Buffer
	outcome, turns := runHeadlessTurnAs(context.Background(), loop, root, &out, "Who calls Saver.Save? Report every call site.", nil, "ask")
	toolCalls, observations, refused := 0, 0, 0
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			if outcome.Refused() {
				refused++
				continue
			}
			toolCalls++
			// prepare_answer is a control observation, not evidence about the
			// repository. The comparison counts acquisition work.
			if outcome.ToolName != agent.AnswerPlanToolName {
				observations++
			}
		}
	}
	t.Logf("scripted comparison: outcome=%s tool_calls=%d observations=%d refused=%d turns=%d\n%s",
		outcome.State, toolCalls, observations, refused, len(turns), out.String())
	// The run established that the interface selector cannot be bound, the
	// answer names the requested call sites and marks them UNKNOWN, and the
	// claim audit has nothing stronger to refuse. That is a completed task with
	// a stated limitation, not a review.
	if outcome.State != runCompleted {
		t.Fatalf("outcome = %s, want COMPLETED for an established interface limitation\n%s", outcome.State, out.String())
	}
	if observations != 1 {
		t.Fatalf("the scripted run executed %d repository observations, want 1", observations)
	}
	if toolCalls != 2 {
		t.Fatalf("the scripted run executed %d tool calls, want refs + prepare_answer", toolCalls)
	}
	if refused != 0 {
		t.Fatalf("the scripted run refused %d calls, want 0", refused)
	}
}
