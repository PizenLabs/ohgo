package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// A host-owned multi-turn conversation must not replay every earlier raw tool
// payload. CompactHistoryToolResults summarizes large historical observations,
// keeps small ones exact, preserves the call/result pairing, and archives the
// full payload for recall.
func TestCompactHistoryToolResultsSummarizesOnlyLargeObservations(t *testing.T) {
	large := strings.Repeat("line of tool output\n", 120)
	small := "short verdict: PASS"
	history := []Message{
		UserMessage{Text: "read a.go"},
		AssistantMessage{Message: ai.AssistantMessage{
			Content: []ai.ContentBlock{
				ai.ToolCall{ID: "big-read", Name: "read", Arguments: map[string]any{"path": "a.go"}},
				ai.ToolCall{ID: "small-check", Name: "check", Arguments: map[string]any{"mode": "run"}},
			},
			StopReason: ai.StopToolUse,
		}},
		ToolResultMessage{ToolCallID: "big-read", ToolName: "read", Content: ai.TextBlocks(large), Observation: true},
		ToolResultMessage{ToolCallID: "small-check", ToolName: "check", Content: ai.TextBlocks(small)},
		AssistantMessage{Message: ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.TextContent{Text: "The file is large."}},
			StopReason: ai.StopEndTurn,
		}},
		UserMessage{Text: "summarize it"},
	}

	recall := NewRecallStore()
	streamFn, _ := scriptedStream(reuseAnswerMessage("unused"))
	loop := conversationLoop(t, streamFn, newScriptedTool("read", "x"))
	loop.cfg.Recall = recall

	compacted, report := loop.CompactHistoryToolResults(history)
	if report.ToolResultsTrimmed != 1 {
		t.Fatalf("trimmed = %d, want only the large historical result", report.ToolResultsTrimmed)
	}
	if report.BytesRemoved <= 0 {
		t.Fatalf("bytes removed = %d, want a reduction", report.BytesRemoved)
	}
	if len(compacted) != len(history) {
		t.Fatalf("message count = %d, want %d (tool pairing preserved)", len(compacted), len(history))
	}
	bigResult := compacted[2].(ToolResultMessage)
	if !strings.HasPrefix(bigResult.Text(), historyToolResultMarker) {
		t.Fatalf("large result = %q, want a compacted observation", bigResult.Text())
	}
	if !strings.Contains(bigResult.Text(), "read path=a.go") ||
		!strings.Contains(bigResult.Text(), "bytes") ||
		!strings.Contains(bigResult.Text(), "Archived as E1") {
		t.Fatalf("summary = %q, want coordinate, size, and recall reference", bigResult.Text())
	}
	if strings.Contains(bigResult.Text(), large) {
		t.Fatal("summary replayed the original payload")
	}
	if !bigResult.Observation {
		t.Fatal("compaction dropped the observation classification")
	}
	if got := compacted[3].(ToolResultMessage).Text(); got != small {
		t.Fatalf("small result = %q, want %q unchanged", got, small)
	}
	if compacted[0].(UserMessage).Text != "read a.go" ||
		compacted[4].(AssistantMessage).Message.Text() != "The file is large." {
		t.Fatal("compaction changed a user or assistant message")
	}
	item, ok := recall.Get("E1")
	if !ok || item.Text != large {
		t.Fatalf("recall item = %+v (found=%v), want the original payload", item, ok)
	}

	// A repeated host boundary is idempotent and adds no new summary.
	again, second := loop.CompactHistoryToolResults(compacted)
	if second.ToolResultsTrimmed != 0 || second.BytesRemoved != 0 {
		t.Fatalf("second compaction = %+v, want a no-op", second)
	}
	if again[2].(ToolResultMessage).Text() != bigResult.Text() {
		t.Fatal("second compaction rewrote the summary")
	}
}

// Compacting between Runs must be a deliberate prefix transition, not a
// suppressed projector rewrite that restores the old bytes. The next provider
// request must carry the summary, not the original payload.
func TestCompactHistoryToolResultsMarksDeliberatePrefixRewind(t *testing.T) {
	large := strings.Repeat("read payload line\n", 200)
	tool := newScriptedTool("read", large)
	streamFn, requests := scriptedStream(
		reuseCallMessage(ai.ToolCall{ID: "read-1", Name: "read", Arguments: map[string]any{"value": "big.txt"}}),
		reuseAnswerMessage("first answer"),
		reuseAnswerMessage("second answer"),
	)
	loop, err := New(Config{
		Model:  ai.Model{ID: "history-model", Provider: "test", ContextWindow: 128000},
		Stream: streamFn,
		Tools:  []Tool{tool},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := loop.Run(context.Background(), []Message{UserMessage{Text: "read big.txt"}}); err != nil {
		t.Fatalf("first Run: %v", err)
	}
	history := append(loop.Context(), UserMessage{Text: "what did it say?"})
	compacted, report := loop.CompactHistoryToolResults(history)
	if report.ToolResultsTrimmed != 1 {
		t.Fatalf("trimmed = %d, want one historical read result", report.ToolResultsTrimmed)
	}
	if _, err := loop.Run(context.Background(), compacted); err != nil {
		t.Fatalf("second Run: %v", err)
	}
	seen := requests()
	if len(seen) < 3 {
		t.Fatalf("requests = %d, want the first turn's requests plus the second turn", len(seen))
	}
	last := seen[len(seen)-1]
	joined := strings.Join(messageTexts(last.Messages), "\n")
	if !strings.Contains(joined, historyToolResultMarker) {
		t.Fatalf("second request lost the compacted summary: %s", joined)
	}
	if strings.Contains(joined, large) {
		t.Fatal("second request restored the raw historical read payload")
	}
}
