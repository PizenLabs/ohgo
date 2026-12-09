package agent

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/PizenLabs/ohgo/internal/jsonschema"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// overheadTool is a capability whose schema is the fixed per-request cost a
// compaction cannot remove.
type overheadTool struct{}

func (overheadTool) Name() string        { return "read" }
func (overheadTool) Description() string { return "read a file" }
func (overheadTool) Parameters() *jsonschema.Schema {
	return jsonschema.MustCompile([]byte(`{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`))
}
func (overheadTool) Approval() Approval            { return Approval{Tier: TierRead} }
func (overheadTool) Exclusive(map[string]any) bool { return false }
func (overheadTool) Execute(Context, map[string]any) Result {
	return Result{Text: "content"}
}

// TestTurnZeroReportsStaticOverheadInsteadOfCompactionFailure is the regression
// for a model window smaller than the system prompt and tool schemas: the run
// used to report "compaction did not reduce the context" for a history that had
// nothing to compact, hiding the real constraint.
func TestTurnZeroReportsStaticOverheadInsteadOfCompactionFailure(t *testing.T) {
	var summariseCalls atomic.Int64
	cfg := Config{
		Model:     ai.Model{ID: "small", Provider: "ollama", API: ai.APIOllamaChat, ContextWindow: 1000, Local: true},
		Stream:    completedStreamFn(ai.AssistantMessage{Content: []ai.ContentBlock{ai.TextContent{Text: "answer"}}, StopReason: ai.StopEndTurn}),
		System:    []ai.SystemPromptBlock{{Text: strings.Repeat("system rule. ", 1000)}},
		Tools:     []Tool{overheadTool{}},
		MaxTokens: 128,
		Compaction: Compaction{
			Enabled: true, Strategy: StrategySummarize, KeepRecent: 2,
		},
		Summarize: func(context.Context, []Message) (string, error) {
			summariseCalls.Add(1)
			return "summary", nil
		},
		CompactionProjection: func() (ContextProjection, bool) {
			return ContextProjection{Authority: "BUILD", Objective: "analyze", Blocks: []string{"task state"}}, true
		},
	}
	loop, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	_, err = loop.Run(context.Background(), []Message{UserMessage{Text: "hi"}})
	if !errors.Is(err, ErrStaticOverhead) {
		t.Fatalf("err = %v, want ErrStaticOverhead", err)
	}
	if errors.Is(err, ErrCompactionIneffective) {
		t.Fatalf("err = %v, want the static constraint, not a failed compaction", err)
	}
	if !strings.Contains(err.Error(), "model window") {
		t.Errorf("err = %q, want the window named", err)
	}
	if got := summariseCalls.Load(); got != 0 {
		t.Errorf("summarizer calls = %d, want none for an empty history", got)
	}
}

// TestWidenedLocalWindowFitsTheRequest proves the recovery path: when the host
// can allocate a larger local window, the run proceeds instead of failing a
// turn the provider can actually serve.
func TestWidenedLocalWindowFitsTheRequest(t *testing.T) {
	var requests atomic.Int64
	cfg := Config{
		Model:  ai.Model{ID: "small", Provider: "ollama", API: ai.APIOllamaChat, ContextWindow: 1000, Local: true, ContextCeiling: 32768},
		System: []ai.SystemPromptBlock{{Text: strings.Repeat("system rule. ", 1000)}},
		Tools:  []Tool{overheadTool{}},
		Stream: func(ctx context.Context, req ai.Request) (*ai.Stream, error) {
			requests.Add(1)
			if req.Model.ContextWindow < 3000 {
				t.Errorf("request window = %d, want the widened allocation", req.Model.ContextWindow)
			}
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content:    []ai.ContentBlock{ai.TextContent{Text: "answer"}},
				StopReason: ai.StopEndTurn,
			}), nil
		},
		MaxTokens: 128,
		Compaction: Compaction{
			Enabled: true, Strategy: StrategySummarize, KeepRecent: 2,
		},
		Summarize: func(context.Context, []Message) (string, error) { return "summary", nil },
	}
	cfg.AdaptWindow = func(model ai.Model, required int) (ai.Model, bool) {
		if required > model.ContextCeiling {
			return ai.Model{}, false
		}
		next := model
		next.ContextWindow = required
		return next, true
	}
	loop, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if _, err := loop.Run(context.Background(), []Message{UserMessage{Text: "hi"}}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if requests.Load() == 0 {
		t.Fatal("no request reached the provider after the window widened")
	}
	if got := loop.Model().ContextWindow; got < 3000 {
		t.Errorf("loop window = %d, want the widened allocation applied", got)
	}
}

// TestFittingRewriteFailureDoesNotAbortTheRun is the regression for a live
// FUZZ run: the fixed prefix put the request in the COMPACT band, the
// state-first rebuild could not shrink a 262-token history, and the run died
// with "compaction did not reduce the context" even though the request fit the
// window. The request must reach the provider.
func TestFittingRewriteFailureDoesNotAbortTheRun(t *testing.T) {
	var requests, projections atomic.Int64
	cfg := Config{
		Model:     ai.Model{ID: "local", Provider: "ollama", API: ai.APIOllamaChat, ContextWindow: 4000, Local: true},
		System:    []ai.SystemPromptBlock{{Text: strings.Repeat("rule. ", 2000)}},
		Tools:     []Tool{overheadTool{}},
		MaxTokens: 64,
		Stream: func(ctx context.Context, req ai.Request) (*ai.Stream, error) {
			requests.Add(1)
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content:    []ai.ContentBlock{ai.TextContent{Text: "answer"}},
				StopReason: ai.StopEndTurn,
			}), nil
		},
		Compaction: Compaction{Enabled: true, Strategy: StrategySummarize, KeepRecent: 2},
		Summarize: func(context.Context, []Message) (string, error) {
			t.Error("semantic summarizer ran without a projection")
			return "summary", nil
		},
		CompactionProjection: func() (ContextProjection, bool) {
			projections.Add(1)
			return ContextProjection{
				Authority: "FUZZ", Objective: "investigate",
				Blocks: []string{strings.Repeat("state. ", 150)},
			}, true
		},
	}
	loop, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	history := []Message{
		UserMessage{Text: "investigate"},
		AssistantMessage{Message: ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.ToolCall{ID: "c1", Name: "read", Arguments: map[string]any{"path": "a.go"}}},
			StopReason: ai.StopToolUse,
		}},
		ToolResultMessage{ToolCallID: "c1", ToolName: "read", Content: ai.TextBlocks("x")},
		UserMessage{Text: "continue"},
	}
	if _, err := loop.Run(context.Background(), history); err != nil {
		t.Fatalf("Run: %v, want the fitting request sent", err)
	}
	if got := requests.Load(); got == 0 {
		t.Fatal("no request reached the provider")
	}
	if got := projections.Load(); got == 0 {
		t.Fatal("the projection was never offered; the compaction path did not run")
	}
}

// TestTriggerWithNoHistoryDoesNotCompact proves the zero-history guard: a
// predictive trigger can fire on the fixed cost while the request still fits,
// and rewriting an empty history is both pointless and misleading.
func TestTriggerWithNoHistoryDoesNotCompact(t *testing.T) {
	var summariseCalls atomic.Int64
	cfg := Config{
		Model:     ai.Model{ID: "small", Provider: "ollama", API: ai.APIOllamaChat, ContextWindow: 4000, Local: true},
		System:    []ai.SystemPromptBlock{{Text: strings.Repeat("rule. ", 2000)}},
		Tools:     []Tool{overheadTool{}},
		MaxTokens: 64,
		Stream: completedStreamFn(ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.TextContent{Text: "answer"}},
			StopReason: ai.StopEndTurn,
		}),
		Compaction: Compaction{Enabled: true, Strategy: StrategySummarize, KeepRecent: 2},
		Summarize: func(context.Context, []Message) (string, error) {
			summariseCalls.Add(1)
			return "summary", nil
		},
	}
	loop, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := loop.Run(context.Background(), []Message{UserMessage{Text: "hi"}}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := summariseCalls.Load(); got != 0 {
		t.Errorf("summarizer calls = %d, want none with no compactable history", got)
	}
}
