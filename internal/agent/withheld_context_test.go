package agent_test

import (
	"context"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// A correction in a multi-turn conversation must name the withheld reply, not
// just "the previous answer". Otherwise a weak model repairs an older published
// answer (the recorded "make" failure regenerated a how-to-run answer).
func TestCorrectionNamesTheLatestWithheldReply(t *testing.T) {
	requested := 0
	reviews := 0
	script := []ai.AssistantMessage{
		{
			Content:    []ai.ContentBlock{ai.TextContent{Text: "I cannot see the output of the make command you ran; please paste it."}},
			StopReason: ai.StopEndTurn,
		},
		{
			Content:    []ai.ContentBlock{ai.TextContent{Text: "Please paste the output of make so I can diagnose the build."}},
			StopReason: ai.StopEndTurn,
		},
	}
	var requests []ai.Request
	loop, err := agent.New(agent.Config{
		Model:                   ai.Model{ID: "m", Provider: "p"},
		MaxTurns:                6,
		CompletionReviewRequest: "Runtime completion review: {{reason}}",
		Stream: func(_ context.Context, req ai.Request) (*ai.Stream, error) {
			requests = append(requests, req)
			if requested >= len(script) {
				t.Fatalf("provider request %d exceeded the script", requested+1)
			}
			message := script[requested]
			requested++
			return ai.NewCompletedStream(message), nil
		},
		AnswerReview: func(turns []agent.Turn, answer string) string {
			reviews++
			if reviews == 1 {
				return "the answer reports an inability to find evidence as the result"
			}
			return ""
		},
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	history := []agent.Message{
		agent.UserMessage{Text: "how to run this project?"},
		agent.AssistantMessage{Message: ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.TextContent{Text: "How to run this project: run make."}},
			StopReason: ai.StopEndTurn,
		}},
		agent.UserMessage{Text: "make"},
	}
	turns, err := loop.Run(context.Background(), history)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(requests) < 2 {
		t.Fatalf("requests = %d, want the draft and the correction", len(requests))
	}
	state := ""
	for index := len(requests[1].Messages) - 1; index >= 0; index-- {
		if runtime, ok := requests[1].Messages[index].(ai.RuntimeStateMessage); ok {
			state = runtime.Text
			break
		}
	}
	for _, want := range []string{
		`latest user message "make"`,
		"the withheld draft began",
		"I cannot see the output of the make command you ran",
		"not an earlier answer",
	} {
		if !strings.Contains(state, want) {
			t.Fatalf("correction state does not contain %q:\n%s", want, state)
		}
	}
	if len(turns) == 0 || turns[len(turns)-1].Answer != agent.AnswerCommitted {
		t.Fatalf("turns = %+v, want a committed corrected answer", turns)
	}
}
