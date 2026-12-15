package agent

import (
	"context"
	"errors"
	"fmt"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
	"strings"
	"sync/atomic"
	"testing"
)

// TestLoopCompactsWhenContextGrowsPastTheTrigger proves the wiring, not just
// the primitives.
//
// A model that keeps producing tool calls grows the context past the trigger.
// Without the loop integration the conversation would keep growing until the
// provider rejected it, so the observable contract is that the context the
// second request sees has been replaced by a summary.
func TestLoopCompactsWhenContextGrowsPastTheTrigger(t *testing.T) {
	// A tiny window plus a low threshold makes the trigger fire quickly.
	cfg := Config{
		Model:      ai.Model{ID: "test", Provider: "anthropic", API: ai.APIAnthropicMessages, ContextWindow: 1000},
		Tools:      []Tool{&countingTool{name: "read"}},
		MaxTokens:  128,
		Compaction: Compaction{Enabled: true, Strategy: StrategySummarize, KeepRecent: 2},
		Summarize: func(ctx context.Context, messages []Message) (string, error) {
			return "SUMMARY-OF-HISTORY", nil
		},
	}

	var compactions atomic.Int64

	// Each turn emits one tool call with a large argument, which is what grows
	// the context past the trigger.
	var turns atomic.Int64
	streamFn := func(ctx context.Context, req ai.Request) (*ai.Stream, error) {
		// A turn cap makes a missing compaction fail loudly instead of
		// spinning forever: the mock never voluntarily stops once the context
		// is compacted, so without the cap the only thing standing between a
		// broken loop and a hang is the compaction itself.
		if turns.Add(1) > 25 {
			return nil, errTestLoopRanAway
		}
		big := strings.Repeat("x", 2000)
		call := ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.ToolCall{ID: "c1", Name: "read", Arguments: map[string]any{"value": big}}},
			StopReason: ai.StopToolUse,
			Usage:      ai.Usage{Total: 10},
		}
		// Once the summary appears the context has been compacted, so stop.
		if strings.Contains(strings.Join(messageTexts(req.Messages), ""), "SUMMARY-OF-HISTORY") {
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content:    []ai.ContentBlock{ai.TextContent{Text: "done"}},
				StopReason: ai.StopEndTurn,
			}), nil
		}
		return ai.NewCompletedStream(call), nil
	}

	cfg.Stream = streamFn
	loop, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	loop.cfg.OnCompact = func(result CompactResult) {
		compactions.Add(1)
	}
	if _, err := loop.Run(context.Background(), []Message{UserMessage{Text: "start"}}); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if got := compactions.Load(); got == 0 {
		t.Fatal("no compaction ran despite the context outgrowing the window")
	}
}

// errTestLoopRanAway marks a mock provider that was called too many times,
// which means the loop never compacted.
var errTestLoopRanAway = errors.New("agent: test loop ran away; compaction never fired")

// messageTexts flattens a request's messages, for matching on content.
func messageTexts(messages []ai.Message) []string {
	out := make([]string, 0, len(messages))
	for _, msg := range messages {
		switch m := msg.(type) {
		case ai.UserMessage:
			out = append(out, m.Text())
		case ai.AssistantMessage:
			out = append(out, m.Text())
		case ai.ToolResultMessage:
			out = append(out, m.Text())
		case ai.RuntimeStateMessage:
			out = append(out, m.Text)
		}
	}
	return out
}

func TestLoopRejectsCompactionWithoutSummarizer(t *testing.T) {
	// Compaction enabled with no summarizer is a misconfiguration that would
	// otherwise surface only when the window fills.
	_, err := New(Config{
		Model:      catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream:     completedStreamFn(ai.AssistantMessage{}),
		Tools:      []Tool{&countingTool{name: "read"}},
		Compaction: Compaction{Enabled: true, Strategy: StrategySummarize},
	})
	if err == nil {
		t.Fatal("expected compaction without a summarizer to be rejected")
	}
}

func TestLoopAcceptsDisabledCompactionWithoutSummarizer(t *testing.T) {
	// The default configuration must not demand a summarizer.
	_, err := New(Config{
		Model:  catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream: completedStreamFn(ai.AssistantMessage{}),
		Tools:  []Tool{&countingTool{name: "read"}},
	})
	if err != nil {
		t.Fatalf("New with default settings: %v", err)
	}
}

// TestSetCompactHookRoutesCompactionReports proves the setter behind the
// full-screen UI: a hook installed after construction still receives the
// compaction report (so the UI can show a notice), and clearing it silences
// reports that would otherwise print over the alt-screen.
func TestSetCompactHookRoutesCompactionReports(t *testing.T) {
	tool := newScriptedTool("read", "contents")
	cfg := Config{
		Model: ai.Model{ID: "test", Provider: "anthropic", API: ai.APIAnthropicMessages, ContextWindow: 100000},
		Tools: []Tool{tool},
		Stream: completedStreamFn(ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.TextContent{Text: "done"}},
			StopReason: ai.StopEndTurn,
		}),
		// Threshold sits between the initial history and the compacted
		// remainder, so exactly one compaction fires per run: any lower
		// and the loop recompacts forever on its own summary.
		Compaction: Compaction{Enabled: true, Strategy: StrategySummarize, ThresholdTokens: 1500, KeepRecent: 2},
		Summarize:  func(ctx context.Context, messages []Message) (string, error) { return "SUMMARY", nil },
	}
	loop, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	var reports []CompactResult
	loop.SetCompactHook(func(result CompactResult) { reports = append(reports, result) })
	big := []Message{
		UserMessage{Text: "start " + strings.Repeat("x", 2000)},
		UserMessage{Text: strings.Repeat("y", 2000)},
		UserMessage{Text: strings.Repeat("z", 2000)},
		UserMessage{Text: strings.Repeat("w", 2000)},
	}
	if _, err := loop.Run(context.Background(), big); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(reports) != 1 || reports[0].Compacted <= 0 {
		t.Fatalf("reports = %+v, want one meaningful compaction report", reports)
	}
	loop.SetCompactHook(nil)
	if _, err := loop.Run(context.Background(), []Message{UserMessage{Text: "small"}}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(reports) != 1 {
		t.Fatalf("reports = %d after silencing, want still 1", len(reports))
	}
}

// A long turn on a large-window model can compact evidence several times.
// The per-run overflow attempt bound must not turn a healthy proactive
// compaction into ErrContextOverflow, and Context must return the compacted
// conversation so the host does not resurrect the old payloads.
func TestLoopProactivelyCompactsAcceptedEvidenceRepeatedly(t *testing.T) {
	const calls = 5
	messages := make([]ai.AssistantMessage, 0, calls+1)
	for i := range calls {
		messages = append(messages, ai.AssistantMessage{
			Content: []ai.ContentBlock{ai.ToolCall{
				ID: fmt.Sprintf("call-%d", i), Name: "read",
				Arguments: map[string]any{"value": fmt.Sprintf("p%d", i)},
			}},
			StopReason: ai.StopToolUse,
		})
	}
	messages = append(messages, ai.AssistantMessage{
		Content:    []ai.ContentBlock{ai.TextContent{Text: "finished"}},
		StopReason: ai.StopEndTurn,
	})
	streamFn, requests := scriptedStream(messages...)
	tool := newScriptedTool("read", strings.Repeat("payload ", 300))
	loop, err := New(Config{
		Model:     ai.Model{ID: "large", Provider: "p", ContextWindow: 1 << 20},
		Stream:    streamFn,
		Tools:     []Tool{tool},
		MaxTokens: 128,
		MaxTurns:  calls + 2,
		Compaction: Compaction{
			Enabled: true, Strategy: StrategySummarize,
			ThresholdPercent: 80, MaxContextTokens: 300,
			KeepRecent: 1, MaxAttempts: 2,
		},
		Summarize: func(context.Context, []Message) (string, error) {
			return "unused semantic summary", nil
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	projection := ContextProjection{
		Authority: "BUILD · mutation permitted",
		Objective: "inspect five accepted observations",
		Blocks:    []string{"Status: RUNNING", "Next action: answer from accepted evidence"},
	}
	loop.SetCompactionProjection(func() (ContextProjection, bool) { return projection, true })
	var compactions int
	loop.SetCompactHook(func(result CompactResult) {
		compactions++
		if result.Mode != ModeReconstructed {
			t.Fatalf("compaction mode = %q, want reconstructed", result.Mode)
		}
	})
	if _, err := loop.Run(context.Background(), []Message{UserMessage{Text: "inspect"}}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if compactions < 3 {
		t.Fatalf("compactions = %d, want repeated evidence compaction across the long turn", compactions)
	}
	if got := len(requests()); got != calls+1 {
		t.Fatalf("provider requests = %d, want %d", got, calls+1)
	}
	context := loop.Context()
	if len(context) == 0 {
		t.Fatal("Context returned no conversation after Run")
	}
	var parts []string
	for _, message := range context {
		switch typed := message.(type) {
		case UserMessage:
			parts = append(parts, typed.Text)
		case AssistantMessage:
			parts = append(parts, typed.Message.Text())
		case ToolResultMessage:
			parts = append(parts, typed.Text())
		}
	}
	joined := strings.Join(parts, "\n")
	if !strings.Contains(joined, "Authoritative task state") ||
		!strings.Contains(joined, "inspect five accepted observations") {
		t.Fatalf("Context lost the durable projection after compaction:\n%s", joined)
	}
	if strings.Contains(joined, "p0") {
		t.Fatalf("Context resurrected a compacted early observation:\n%s", joined)
	}
}
