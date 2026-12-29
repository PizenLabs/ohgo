package suggest

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/prompt"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// Parse accepts exactly the two contracted forms and refuses prose that could
// otherwise become an unintended submitted command.
func TestParseEnforcesTheReplyContract(t *testing.T) {
	cases := []struct {
		reply   string
		want    Decision
		command string
		wantErr bool
	}{
		{reply: "DONE", want: DecisionDone},
		{reply: " done. \n", want: DecisionDone},
		{reply: "CONTINUE: run go test ./...", want: DecisionContinue, command: "run go test ./..."},
		{reply: "continue:   fix   the parser  ", want: DecisionContinue, command: "fix the parser"},
		{reply: "CONTINUE:", wantErr: true},
		{reply: "CONTINUE: " + strings.Repeat("word ", MaxCommandWords) + "extra", wantErr: true},
		{reply: "I think you should run the tests.", wantErr: true},
		{reply: "The next step is:\nCONTINUE: run go test ./...", want: DecisionContinue, command: "run go test ./..."},
		{reply: "<think>checking</think>\nDONE", want: DecisionDone},
		{reply: "```\nCONTINUE: go build ./...\n```", want: DecisionContinue, command: "go build ./..."},
	}
	for _, tc := range cases {
		got, err := Parse(tc.reply)
		if tc.wantErr {
			if err == nil || !errors.Is(err, ErrInvalidReply) {
				t.Errorf("Parse(%q) error = %v, want ErrInvalidReply", tc.reply, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("Parse(%q): %v", tc.reply, err)
			continue
		}
		if got.Decision != tc.want || got.Command != tc.command {
			t.Errorf("Parse(%q) = %+v, want %s %q", tc.reply, got, tc.want, tc.command)
		}
	}
}

// The worker is isolated: one stateless request with no tools, no thinking,
// the strict system prompt, and the bounded sampling budget.
func TestEngineSendsIsolatedRequest(t *testing.T) {
	var sent ai.Request
	engine := Engine{
		Stream: func(_ context.Context, req ai.Request) (*ai.Stream, error) {
			sent = req
			return ai.NewCompletedStream(ai.AssistantMessage{Content: []ai.ContentBlock{
				ai.TextContent{Text: "CONTINUE: run go vet ./..."},
			}}), nil
		},
		Model: ai.Model{
			Provider: "test", ID: "small", Reasoning: true,
			ReasoningEfforts: []string{"low", "medium", "high"},
		},
		Workspace: func() string { return "branch main; working tree clean" },
	}
	got, err := engine.Propose(context.Background(), Input{
		Goal:        "make the build green",
		Conclusion:  "The fix is applied.",
		Limitations: "no verification checks ran",
	})
	if err != nil {
		t.Fatalf("Propose: %v", err)
	}
	if got.Decision != DecisionContinue || got.Command != "run go vet ./..." {
		t.Fatalf("suggestion = %+v", got)
	}
	if len(sent.System) != 1 || sent.System[0].Text != prompt.SupSuggestion {
		t.Fatalf("system prompt = %+v, want the suggestion contract", sent.System)
	}
	if sent.MaxTokens != MaxTokens || sent.Temperature == nil || *sent.Temperature != Temperature {
		t.Fatalf("sampling = max %d temp %v", sent.MaxTokens, sent.Temperature)
	}
	if len(sent.Stop) != 1 || sent.Stop[0] != "\n" {
		t.Fatalf("stop = %v, want the single-line stop sequence", sent.Stop)
	}
	if !sent.Reasoning || sent.ReasoningEffort != "low" {
		t.Fatalf("reasoning = %v/%q, want the lowest effort rung", sent.Reasoning, sent.ReasoningEffort)
	}
	if len(sent.Tools) != 0 {
		t.Fatalf("tools = %d, want none", len(sent.Tools))
	}
	if !strings.Contains(userText(t, sent), "Workspace state") ||
		!strings.Contains(userText(t, sent), "branch main; working tree clean") {
		t.Fatalf("user input missing the sliced workspace state:\n%s", userText(t, sent))
	}
}

// A malformed reply is an error, so the caller reverts to ordinary suggestions
// instead of painting prose as a command.
func TestEngineRejectsMalformedReply(t *testing.T) {
	engine := Engine{
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			return ai.NewCompletedStream(ai.AssistantMessage{Content: []ai.ContentBlock{
				ai.TextContent{Text: "You should probably run the tests."},
			}}), nil
		},
		Model: ai.Model{Provider: "test", ID: "small"},
	}
	if _, err := engine.Propose(context.Background(), Input{Goal: "g"}); !errors.Is(err, ErrInvalidReply) {
		t.Fatalf("error = %v, want ErrInvalidReply", err)
	}
}

func userText(t *testing.T, req ai.Request) string {
	t.Helper()
	if len(req.Messages) != 1 {
		t.Fatalf("messages = %d, want one user turn", len(req.Messages))
	}
	user, ok := req.Messages[0].(ai.UserMessage)
	if !ok {
		t.Fatalf("message type = %T, want ai.UserMessage", req.Messages[0])
	}
	var b strings.Builder
	for _, block := range user.Content {
		if text, ok := block.(ai.TextContent); ok {
			b.WriteString(text.Text)
		}
	}
	return b.String()
}

// A budget-truncated reply is accepted when the visible line is already a
// complete action, and degrades to DONE when it was cut mid-phrase. This is the
// stop_reason=length regression: a larger budget and a newline stop make it
// rare, but a model that ignores both must not surface a partial command.
func TestTruncatedReplyHandling(t *testing.T) {
	run := func(reply string) (Suggestion, error) {
		engine := Engine{
			Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
				return ai.NewCompletedStream(ai.AssistantMessage{
					Content:    []ai.ContentBlock{ai.TextContent{Text: reply}},
					StopReason: ai.StopMaxTokens,
				}), nil
			},
			Model: ai.Model{Provider: "test", ID: "small"},
		}
		return engine.Propose(context.Background(), Input{Goal: "fix it"})
	}

	got, err := run("CONTINUE: run go test ./...")
	if err != nil || got.Decision != DecisionContinue || got.Command != "run go test ./..." {
		t.Fatalf("complete truncated action = %+v, %v; want accepted", got, err)
	}

	for _, reply := range []string{"", "CONTINUE: run go", "CONTINUE: run the tests to"} {
		got, err := run(reply)
		if err != nil {
			t.Fatalf("Propose(%q): %v", reply, err)
		}
		if got.Decision != DecisionDone {
			t.Fatalf("incomplete truncated reply %q = %+v, want DONE", reply, got)
		}
	}
}

// The suggestion worker is a direct provider call outside the agent loop.
// Its thin context still crosses the Control Plane secret boundary before
// serialization.
func TestEngineSealsSecretInputBeforeProvider(t *testing.T) {
	const canary = "OHGO_TEST_SECRET_7f3d9c1e2b3a4c5d6e7f8091"
	var sent ai.Request
	engine := Engine{
		Stream: func(_ context.Context, req ai.Request) (*ai.Stream, error) {
			sent = req
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content: []ai.ContentBlock{ai.TextContent{Text: "CONTINUE: run the next check"}},
			}), nil
		},
		Model: ai.Model{Provider: "test", ID: "small"},
	}
	if _, err := engine.Propose(context.Background(), Input{
		Goal:        "DATABASE_PASSWORD=" + canary,
		Conclusion:  "Authorization: Bearer " + canary,
		Limitations: "DATABASE_PASSWORD=" + canary,
		Workspace:   "branch main; DATABASE_PASSWORD=" + canary,
	}); err != nil {
		t.Fatalf("Propose: %v", err)
	}
	body, _ := json.Marshal(sent)
	if strings.Contains(string(body), canary) {
		t.Fatalf("suggestion provider request leaked raw secret: %s", body)
	}
	if !strings.Contains(string(body), "$$SECRET") {
		t.Fatalf("suggestion provider request lost redaction marker: %s", body)
	}
	if !strings.Contains(string(body), "branch main") {
		t.Fatalf("suggestion provider request lost safe context: %s", body)
	}
}

// A model with no published effort ladder must not receive an invented "low"
// level; a model with a native disable value receives that value instead.
func TestEngineUsesPublishedReasoningCapabilities(t *testing.T) {
	var sent ai.Request
	stream := func(_ context.Context, req ai.Request) (*ai.Stream, error) {
		sent = req
		return ai.NewCompletedStream(ai.AssistantMessage{
			Content: []ai.ContentBlock{ai.TextContent{Text: "DONE"}},
		}), nil
	}
	engine := Engine{Stream: stream, Model: ai.Model{Provider: "test", ID: "m", Reasoning: true}}
	if _, err := engine.Propose(context.Background(), Input{Goal: "g"}); err != nil {
		t.Fatal(err)
	}
	if sent.ReasoningEffort != "" {
		t.Fatalf("unpublished effort = %q, want omitted", sent.ReasoningEffort)
	}
	engine.Model = ai.Model{Provider: "test", ID: "m", Reasoning: true, ReasoningDisable: "none"}
	if _, err := engine.Propose(context.Background(), Input{Goal: "g"}); err != nil {
		t.Fatal(err)
	}
	if sent.ReasoningEffort != "none" {
		t.Fatalf("disable effort = %q, want native disable", sent.ReasoningEffort)
	}
}

// The suggestion worker offers no tools. Pseudo tool-call residue is a
// contract miss by the model, not an invalid DONE/CONTINUE reply; it must
// degrade to no suggestion instead of surfacing an error.
func TestEngineTreatsProtocolResidueAsNoSuggestion(t *testing.T) {
	engine := Engine{
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content:         []ai.ContentBlock{ai.TextContent{Text: "[provider tool-call syntax could not be normalized]"}},
				ProtocolResidue: true,
			}), nil
		},
		Model: ai.Model{Provider: "test", ID: "m"},
	}
	got, err := engine.Propose(context.Background(), Input{Goal: "g"})
	if err != nil {
		t.Fatalf("Propose: %v", err)
	}
	if got.Decision != DecisionDone {
		t.Fatalf("suggestion = %+v, want DONE", got)
	}
}
