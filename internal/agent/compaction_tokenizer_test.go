package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/tokens"
)

const tokenizerTestEncoding = "agent-test-exact-bytes"

type exactByteTokenizer struct{}

func (exactByteTokenizer) Count(text string) int { return len(text) }
func (exactByteTokenizer) Exact() bool           { return true }

func tokenizerTestConversation(turns, textBytes int) []Message {
	text := strings.Repeat("x", textBytes)
	out := make([]Message, 0, turns*2)
	for range turns {
		out = append(out,
			UserMessage{Text: text},
			AssistantMessage{Message: ai.AssistantMessage{
				Content: []ai.ContentBlock{ai.TextContent{Text: text}},
			}},
		)
	}
	return out
}

func newTokenizerTestLoop(t *testing.T, model ai.Model, system []ai.SystemPromptBlock, compaction Compaction) *Loop {
	t.Helper()
	loop, err := New(Config{
		Model:      model,
		Stream:     completedStreamFn(ai.AssistantMessage{}),
		System:     system,
		Compaction: compaction,
		Summarize:  func(context.Context, []Message) (string, error) { return "S", nil },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return loop
}

func TestLoopMeasurementUsesResolvedTokenizer(t *testing.T) {
	restore := tokens.RegisterTokenizer(tokenizerTestEncoding, exactByteTokenizer{})
	t.Cleanup(restore)

	messages := tokenizerTestConversation(1, 100)
	system := []ai.SystemPromptBlock{{Text: strings.Repeat("s", 100)}}
	base := ai.Model{ID: "m", Provider: "p", ContextWindow: 100_000}
	exactModel := base
	exactModel.Tokenizer = tokenizerTestEncoding
	compaction := Compaction{Enabled: true, Strategy: StrategySummarize, KeepRecent: 2, ExpectedOutputTokens: 1}

	exactLoop := newTokenizerTestLoop(t, exactModel, system, compaction)
	fallbackLoop := newTokenizerTestLoop(t, base, system, compaction)

	exact := exactLoop.measureContext(messages, exactModel.ContextWindow, compaction)
	fallback := fallbackLoop.measureContext(messages, base.ContextWindow, compaction)
	if fallback.ContextTokens != EstimateMessages(messages) {
		t.Errorf("fallback context = %d, want legacy %d", fallback.ContextTokens, EstimateMessages(messages))
	}
	if fallback.SystemTokens != EstimateSystemTokens(system) {
		t.Errorf("fallback system = %d, want legacy %d", fallback.SystemTokens, EstimateSystemTokens(system))
	}
	resolved := tokens.TokenizerFor(tokenizerTestEncoding)
	if exact.ContextTokens != EstimateMessagesWith(resolved, messages) {
		t.Errorf("exact context = %d, want tokenizer-aware %d",
			exact.ContextTokens, EstimateMessagesWith(resolved, messages))
	}
	if exact.SystemTokens != EstimateSystemTokensWith(resolved, system) {
		t.Errorf("exact system = %d, want tokenizer-aware %d",
			exact.SystemTokens, EstimateSystemTokensWith(resolved, system))
	}
	if exact.ContextTokens <= fallback.ContextTokens {
		t.Errorf("exact context = %d, want greater than fallback %d", exact.ContextTokens, fallback.ContextTokens)
	}
	if exact.SystemTokens <= fallback.SystemTokens {
		t.Errorf("exact system = %d, want greater than fallback %d", exact.SystemTokens, fallback.SystemTokens)
	}

	// ReasoningFacts feeds ClampReasoningDemand; it must observe the same
	// resolved tokenizer rather than the heuristic fallback.
	exactFacts := exactLoop.RequestFacts(messages)
	fallbackFacts := fallbackLoop.RequestFacts(messages)
	if exactFacts.ContextUsed <= fallbackFacts.ContextUsed {
		t.Errorf("exact ContextUsed = %d, want greater than fallback %d",
			exactFacts.ContextUsed, fallbackFacts.ContextUsed)
	}
}

func TestLoopCompactionUsesResolvedTokenizer(t *testing.T) {
	restore := tokens.RegisterTokenizer(tokenizerTestEncoding, exactByteTokenizer{})
	t.Cleanup(restore)

	messages := tokenizerTestConversation(10, 30)
	compaction := Compaction{
		Enabled:              true,
		Strategy:             StrategySummarize,
		KeepRecent:           2,
		ExpectedOutputTokens: 1,
	}
	base := ai.Model{ID: "m", Provider: "p", ContextWindow: 1000}
	exactModel := base
	exactModel.Tokenizer = tokenizerTestEncoding

	exactLoop := newTokenizerTestLoop(t, exactModel, nil, compaction)
	fallbackLoop := newTokenizerTestLoop(t, base, nil, compaction)

	exactMeasure := exactLoop.MeasureCompaction(messages, ContextProjection{}, false)
	fallbackMeasure := fallbackLoop.MeasureCompaction(messages, ContextProjection{}, false)
	if !NeedsCompaction(exactMeasure) {
		t.Fatalf("exact measurement pressure = %s, want compaction triggered", exactMeasure.Pressure)
	}
	if NeedsCompaction(fallbackMeasure) {
		t.Fatalf("fallback measurement pressure = %s, want compaction not triggered", fallbackMeasure.Pressure)
	}

	fallbackCopy := append([]Message(nil), messages...)
	if compacted, err := fallbackLoop.compactIfNeeded(context.Background(), &fallbackCopy); err != nil || compacted {
		t.Fatalf("fallback compactIfNeeded = %v, %v; want no compaction", compacted, err)
	}

	exactCopy := append([]Message(nil), messages...)
	compacted, err := exactLoop.compactIfNeeded(context.Background(), &exactCopy)
	if err != nil {
		t.Fatalf("exact compactIfNeeded: %v", err)
	}
	if !compacted {
		t.Fatal("exact compactIfNeeded did not compact")
	}
	resolved := tokens.TokenizerFor(tokenizerTestEncoding)
	if EstimateMessagesWith(resolved, exactCopy) >= EstimateMessagesWith(resolved, messages) {
		t.Errorf("compacted size = %d, want less than %d",
			EstimateMessagesWith(resolved, exactCopy), EstimateMessagesWith(resolved, messages))
	}
}
