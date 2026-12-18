package agent_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// The recorded runaway: one streamed message repeated the same status sentence
// hundreds of times. The run must cancel the stream at the bounded repetition
// and report a review, not spend minutes and hundreds of thousands of tokens
// finishing text that cannot become an action.
func TestRunCancelsARepetitiveStream(t *testing.T) {
	const line = "Applying the smooth-motion edits now and re-verifying on the same target.\n"
	var requests int32
	var streamed strings.Builder
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			atomic.AddInt32(&requests, 1)
			deltas := make([]string, 0, 40)
			for range 40 {
				deltas = append(deltas, line)
			}
			return ai.NewTextStream(deltas...), nil
		},
		OnTextDelta: func(delta string) { streamed.WriteString(delta) },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	turns, err := loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: "add smooth motion"}})
	if !errors.Is(err, agent.ErrRepetitiveOutput) {
		t.Fatalf("error = %v, want ErrRepetitiveOutput", err)
	}
	if got := atomic.LoadInt32(&requests); got != 1 {
		t.Fatalf("requests = %d, want 1; a repeated stream must not earn another model call", got)
	}
	if got := strings.Count(streamed.String(), line); got >= 40 {
		t.Fatalf("the whole runaway stream was published (%d/%d lines)", got, 40)
	}
	if len(turns) != 0 {
		t.Fatalf("turns = %d, want the cancelled turn to be discarded", len(turns))
	}
	classified := agent.ClassifyRunOutcome(err, agent.CompletionInput{Turns: turns}, false)
	if classified.Verdict != agent.RunNeedsReview {
		t.Fatalf("verdict = %s (%s), want NEEDS_REVIEW", classified.Verdict, classified.Reason)
	}
	if !strings.Contains(strings.ToUpper(classified.Reason), "REPETITIVE_OUTPUT") {
		t.Fatalf("reason = %q, want the repetition sentinel named", classified.Reason)
	}
}

// The turn-level form: the model keeps announcing the same action instead of
// emitting the call. One canonical-call request is allowed; the second repeated
// announcement is a review boundary, not another model turn.
func TestRunStopsRepeatedActionAnnouncements(t *testing.T) {
	const announcement = "Applying the smooth-motion edits now and re-verifying on the same target."
	var requests int32
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			atomic.AddInt32(&requests, 1)
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content:    []ai.ContentBlock{ai.TextContent{Text: announcement}},
				StopReason: ai.StopEndTurn,
			}), nil
		},
		Tools:                    []agent.Tool{evidenceReadTool{}},
		ExecutionRecoveryRequest: "Emit the actual tool call now.",
		MaxTurns:                 12,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	_, err = loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: "add smooth motion"}})
	if !errors.Is(err, agent.ErrExecutionIntentWithoutTool) {
		t.Fatalf("error = %v, want ErrExecutionIntentWithoutTool", err)
	}
	if got := atomic.LoadInt32(&requests); got != 2 {
		t.Fatalf("requests = %d, want one recovery request after the first announcement", got)
	}
}

// A substantive result sentence that begins with a runtime verb is not an
// action announcement, so it is not withheld as a plan.
func TestResultWithRuntimeVerbIsNotAnAnnouncement(t *testing.T) {
	const result = "Running the check confirmed the row is centered within the column."
	var requests int32
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			atomic.AddInt32(&requests, 1)
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content:    []ai.ContentBlock{ai.TextContent{Text: result}},
				StopReason: ai.StopEndTurn,
			}), nil
		},
		Tools:                    []agent.Tool{evidenceReadTool{}},
		ExecutionRecoveryRequest: "Emit the actual tool call now.",
		MaxTurns:                 4,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	turns, err := loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: "check the row"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := atomic.LoadInt32(&requests); got != 1 {
		t.Fatalf("requests = %d, want the answer on the first turn", got)
	}
	if len(turns) == 0 || !strings.Contains(turns[len(turns)-1].Assistant.Text(), "confirmed") {
		t.Fatalf("turns = %+v, want the result sentence retained", turns)
	}
}

// Three consecutive tool-free turns with the same status line are a loop even
// when the line is not an action announcement. The run stops at the turn bound
// instead of spending the correction allowance on identical prose.
func TestRunStopsRepeatedStatusProseAcrossTurns(t *testing.T) {
	const filler = "Waiting for the build to settle before checking again."
	var requests, reviews int32
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			atomic.AddInt32(&requests, 1)
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content:    []ai.ContentBlock{ai.TextContent{Text: filler}},
				StopReason: ai.StopEndTurn,
			}), nil
		},
		AnswerReview: func([]agent.Turn, string) string {
			// A changing reason avoids the repeated-claim key, which would
			// otherwise stop the run after one correction; the turn guard is
			// what this test exercises.
			return fmt.Sprintf("the previous answer is not publishable yet (%d)", atomic.AddInt32(&reviews, 1))
		},
		CompletionReviewRequest: "Take the missing action: {{reason}}",
		MaxTurns:                20,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	turns, err := loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: "finish the change"}})
	if !errors.Is(err, agent.ErrRepetitiveOutput) {
		t.Fatalf("error = %v, want ErrRepetitiveOutput", err)
	}
	if got := atomic.LoadInt32(&requests); got != agent.MaxRepeatedProseTurns {
		t.Fatalf("requests = %d, want %d", got, agent.MaxRepeatedProseTurns)
	}
	if len(turns) == 0 || turns[len(turns)-1].Answer != agent.AnswerNarration {
		t.Fatalf("last turn = %+v, want the repeated filler classified as narration", turns)
	}
}

// A model stuck restating status text gets one bounded directive to act before
// the turn bound. The directive must reach the next request; a model that then
// emits the call proceeds instead of being closed as a repetition loop.
func TestRepeatedStatusGetsOneActionDirective(t *testing.T) {
	const filler = "Waiting for the build to settle before checking again."
	var requests int32
	var sawDirective bool
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(_ context.Context, req ai.Request) (*ai.Stream, error) {
			switch atomic.AddInt32(&requests, 1) {
			case 1, 2:
				return ai.NewCompletedStream(ai.AssistantMessage{
					Content:    []ai.ContentBlock{ai.TextContent{Text: filler}},
					StopReason: ai.StopEndTurn,
				}), nil
			case 3:
				for _, message := range req.Messages {
					if strings.Contains(messageText(message), "Runtime action continuation") {
						sawDirective = true
					}
				}
				return ai.NewCompletedStream(ai.AssistantMessage{
					Content: []ai.ContentBlock{ai.ToolCall{
						ID: "read-1", Name: "read", Arguments: map[string]any{"path": "README.md"},
					}},
					StopReason: ai.StopToolUse,
				}), nil
			default:
				return ai.NewCompletedStream(ai.AssistantMessage{
					Content:    []ai.ContentBlock{ai.TextContent{Text: "done"}},
					StopReason: ai.StopEndTurn,
				}), nil
			}
		},
		Tools:              []agent.Tool{evidenceReadTool{}},
		ProseActionRequest: "Runtime action continuation: emit the next concrete call now.",
		AnswerReview: func(_ []agent.Turn, answer string) string {
			if strings.Contains(answer, "done") {
				return ""
			}
			return "the previous answer is not publishable yet"
		},
		CompletionReviewRequest:  "Take the missing action: {{reason}}",
		ExecutionRecoveryRequest: "Emit the actual tool call now.",
		MaxTurns:                 12,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	turns, err := loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: "finish the change"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !sawDirective {
		t.Fatal("the action directive did not reach the request after repeated status text")
	}
	if lastChoice := atomic.LoadInt32(&requests); lastChoice != 4 {
		t.Fatalf("requests = %d, want 4", lastChoice)
	}
	if got := atomic.LoadInt32(&requests); got != 4 {
		t.Fatalf("requests = %d, want 2 status turns, one directed action, one answer", got)
	}
	if len(turns) == 0 || !strings.Contains(turns[len(turns)-1].Assistant.Text(), "done") {
		t.Fatalf("turns = %+v, want the final answer after the action", turns)
	}
}

// messageText extracts the text the runtime or a user message carries, so a
// directive can be asserted wherever the loop chooses to place it.
func messageText(message ai.Message) string {
	switch m := message.(type) {
	case ai.RuntimeStateMessage:
		return m.Text
	case ai.UserMessage:
		var b strings.Builder
		for _, block := range m.Content {
			if text, ok := block.(ai.TextContent); ok {
				b.WriteString(text.Text)
			}
		}
		return b.String()
	}
	return ""
}

// A substantive blocker report is an answer candidate, even when it repeats
// across tool-free turns while the answer gate asks for correction. It must
// reach the publication gate instead of being misclassified as status filler
// and cancelled as REPETITIVE_OUTPUT.
func TestSubstantiveBlockerReportIsNotRepetitiveOutput(t *testing.T) {
	const report = "The delegated provider is rate limited and unavailable. Next step: wait for the limit to reset."
	var requests, reviews int32
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			atomic.AddInt32(&requests, 1)
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content:    []ai.ContentBlock{ai.TextContent{Text: report}},
				StopReason: ai.StopEndTurn,
			}), nil
		},
		AnswerReview: func([]agent.Turn, string) string {
			if atomic.AddInt32(&reviews, 1) < 2 {
				return "the report is not publishable yet"
			}
			return ""
		},
		CompletionReviewRequest:  "Fix the report: {{reason}}",
		ExecutionRecoveryRequest: "Emit the actual tool call now.",
		ProseActionRequest:       "Runtime action continuation: emit the next concrete call now.",
		MaxTurns:                 12,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	turns, err := loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: "report the blocker"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := atomic.LoadInt32(&requests); got != 2 {
		t.Fatalf("requests = %d, want 2; the blocker report must reach the answer gate", got)
	}
	if len(turns) == 0 || !strings.Contains(turns[len(turns)-1].Assistant.Text(), "rate limited") {
		t.Fatalf("turns = %+v, want the blocker report retained", turns)
	}
}
