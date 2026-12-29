// Package suggest asks the SUP role's model for the one next action a settled
// turn leaves open.
//
// It is an application service, not a workspace: the request carries a thin,
// already-sliced context, offers no tools, persists nothing, and returns a
// single decision. Presentation and lifecycle live in the TUI; model binding
// and the workspace-state probe live in the host.
package suggest

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/PizenLabs/ohgo/internal/prompt"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/security"
)

// Request bounds isolate the worker: the completion cap leaves room for hidden
// reasoning and a stray opening sentence, and the deadline reverts the UI to
// its ordinary suggestions rather than leaving ghost text stranded behind a
// slow model.
const (
	// MaxTokens caps the completion, not the target length. Reasoning tokens
	// and a short preface share this budget, so 35 truncated the contract line
	// on models that think silently. 512 covers a reasoning trace plus the one
	// reply line while keeping a hard ceiling on cost.
	MaxTokens = 512
	// Temperature keeps the decision stable for the same turn context.
	Temperature = 0.2
	// DefaultTimeout bounds one suggestion request on an ordinary model.
	DefaultTimeout = 12 * time.Second
	// MandatoryReasoningTimeout bounds a model that reasons whether or not an
	// effort is sent. These models cannot be asked to answer immediately, so
	// the ordinary deadline would discard every valid suggestion before the
	// final DONE/CONTINUE line is produced.
	MandatoryReasoningTimeout = 30 * time.Second
	// MaxCommandWords is the contract's command ceiling.
	MaxCommandWords = 12
)

// Input is the complete context one suggestion request sees.
//
// It is deliberately three facts, not the conversation: an initial goal, the
// settled conclusion (with its limitations), and a measured workspace summary.
// Chat history, reasoning blocks, and tool logs never enter this struct.
type Input struct {
	// Goal is the requirement the current turn was answering.
	Goal string
	// Conclusion is the trailing committed answer (already tail-bounded by the
	// caller where the transcript is available).
	Conclusion string
	// Limitations names what the turn did not verify or left pending.
	Limitations string
	// Workspace is a short measured summary. Empty lets the engine's Workspace
	// probe fill it.
	Workspace string
}

// Decision is the worker's only vocabulary.
type Decision string

const (
	// DecisionDone means the goal is met and no action remains.
	DecisionDone Decision = "DONE"
	// DecisionContinue means one action remains.
	DecisionContinue Decision = "CONTINUE"
)

// Suggestion is one parsed worker decision.
type Suggestion struct {
	Decision Decision
	// Command is the single-line next action for DecisionContinue.
	Command string
}

// Active reports whether the suggestion should own the ghost text.
func (s Suggestion) Active() bool {
	return s.Decision == DecisionContinue && strings.TrimSpace(s.Command) != ""
}

// ErrInvalidReply means the model did not honour the two-line contract.
var ErrInvalidReply = errors.New("suggest: invalid reply")

// Parse reads the reply contract while tolerating a short preface or a
// reasoning block before the decision line.
func Parse(reply string) (Suggestion, error) {
	return parseReply(reply, "")
}

// parseReply scans for the first DONE or CONTINUE line rather than requiring
// the very first line: several models emit one sentence of framing even under
// a strict contract. Thinking blocks are stripped because their content is
// never the action.
//
// A completion truncated by the output budget is accepted only when it still
// carries a plausible complete action; otherwise the worker treats it as DONE
// so the UI reverts to its ordinary suggestions instead of showing a command
// the model never finished.
func parseReply(reply string, stop ai.StopReason) (Suggestion, error) {
	reply = stripThinking(reply)
	for _, raw := range strings.Split(reply, "\n") {
		line := strings.TrimSpace(strings.Trim(raw, "`"))
		if line == "" {
			continue
		}
		switch {
		case strings.EqualFold(strings.TrimSuffix(line, "."), "DONE"):
			return Suggestion{Decision: DecisionDone}, nil
		case strings.HasPrefix(strings.ToUpper(line), "CONTINUE:"):
			command := strings.Join(strings.Fields(line[len("CONTINUE:"):]), " ")
			if command == "" {
				continue
			}
			if words := len(strings.Fields(command)); words > MaxCommandWords {
				return Suggestion{}, fmt.Errorf("%w: action has %d words, want at most %d", ErrInvalidReply, words, MaxCommandWords)
			}
			if stop == ai.StopMaxTokens && !completeAction(command) {
				return Suggestion{Decision: DecisionDone}, nil
			}
			return Suggestion{Decision: DecisionContinue, Command: command}, nil
		}
	}
	if stop == ai.StopMaxTokens || strings.TrimSpace(reply) == "" {
		return Suggestion{Decision: DecisionDone}, nil
	}
	return Suggestion{}, fmt.Errorf("%w: expected DONE or CONTINUE", ErrInvalidReply)
}

// stripThinking removes model-emitted reasoning wrappers. Providers normally
// separate reasoning already; this covers transports that fold it into text.
func stripThinking(text string) string {
	for {
		lower := strings.ToLower(text)
		start := strings.Index(lower, "<think")
		if start < 0 {
			return text
		}
		closeAt := strings.Index(lower[start:], "</think>")
		if closeAt < 0 {
			return text[:start]
		}
		text = text[:start] + text[start+closeAt+len("</think>"):]
	}
}

// completeAction rejects a budget-cut command that ends mid-phrase. It is a
// conservative shape check, not grammar: a dangling connector, an open
// delimiter, or fewer than three words means the model had not finished.
func completeAction(command string) bool {
	words := strings.Fields(command)
	if len(words) < 3 {
		return false
	}
	trimmed := strings.TrimSpace(command)
	if trimmed == "" {
		return false
	}
	last := strings.ToLower(words[len(words)-1])
	switch last {
	case "to", "the", "a", "an", "and", "or", "of", "for", "with", "in", "on",
		"from", "into", "by", "at", "as", "that", "this", "then", "than":
		return false
	}
	runes := []rune(trimmed)
	switch runes[len(runes)-1] {
	case ',', ':', ';', '-', '—', '=', '(', '[', '{', '/', '\\', '\'', '"':
		return false
	}
	return true
}

// Engine asks the SUP model for one post-turn suggestion.
//
// Stream, Model, and Workspace are supplied by the host, which owns the
// provider transport and the workspace root. A nil Workspace leaves the
// measured summary empty; the renderer and the decision do not require one.
type Engine struct {
	// Stream opens the completion.
	Stream ai.StreamFn
	// Model is the resolved model the request runs on.
	Model ai.Model
	// Workspace reports a short measured workspace-state summary. It runs on
	// the request goroutine, so it must be cheap and safe to call there.
	Workspace func() string
	// Timeout overrides DefaultTimeout when positive.
	Timeout time.Duration
}

// Propose runs one suggestion request. It is stateless: no exchange is kept
// for the next turn, and nothing reaches the session store.
func (e *Engine) Propose(ctx context.Context, input Input) (Suggestion, error) {
	if e == nil || e.Stream == nil {
		return Suggestion{}, errors.New("suggest: engine is unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	timeout := e.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
		if e.Model.ReasoningMandatory {
			timeout = MandatoryReasoningTimeout
		}
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if strings.TrimSpace(input.Workspace) == "" && e.Workspace != nil {
		input.Workspace = strings.TrimSpace(e.Workspace())
	}
	// Use the lowest published effort for models that publish a ladder. A
	// model with no ladder publishes no level, so inventing "low" is not a
	// capability. When a non-mandatory model exposes a native disable value,
	// use that so a one-line classifier does not think; a mandatory-reasoning
	// model keeps its own default because it cannot be disabled.
	effort := ""
	if len(e.Model.ReasoningEfforts) > 0 {
		effort = e.Model.ReasoningEfforts[0]
	} else if e.Model.ReasoningDisable != "" && !e.Model.ReasoningMandatory {
		effort = e.Model.ReasoningDisable
	}
	temperature := Temperature
	// The suggestion worker is a model call outside the tool loop; its thin
	// context still passes the same boundary so a secret copied into a goal or
	// conclusion cannot become model-visible through the suggestion channel.
	policy := security.DefaultSecretPolicy()
	seal := func(value string) string {
		return policy.ScanSecrets(value, security.SecretContext{Tool: "suggest"}).Text
	}
	stream, err := e.Stream(ctx, ai.Request{
		Model: e.Model,
		System: []ai.SystemPromptBlock{{
			Text: prompt.SupSuggestion,
		}},
		Messages: []ai.Message{ai.UserMessage{Content: []ai.ContentBlock{ai.TextContent{
			Text: prompt.SuggestionInput(
				clip(seal(input.Goal), 800),
				clip(seal(input.Conclusion), 1600),
				clip(seal(input.Limitations), 600),
				clip(seal(input.Workspace), 400),
			),
		}}}},
		MaxTokens:   MaxTokens,
		Temperature: &temperature,
		// The contract is one line. A stop sequence prevents a verbose model
		// from spending the completion budget on prose after the decision.
		Stop: []string{"\n"},
		// No tools and no session identity: this worker is a classifier with a
		// two-line output contract, not a second agent. Reasoning is pinned to
		// the model's lowest published rung so the final line is emitted.
		Reasoning:       e.Model.Reasoning,
		ReasoningEffort: effort,
		Tools:           nil,
	})
	if err != nil {
		return Suggestion{}, err
	}
	answer, err := ai.DrainStream(ctx, stream, nil)
	if err != nil {
		return Suggestion{}, err
	}
	// This worker offers no tools. A model that emitted pseudo tool-call
	// residue violated the no-tool contract, not the decision grammar; treat
	// it as no suggestion rather than surfacing a protocol error in the UI.
	if answer.ProtocolResidue {
		return Suggestion{Decision: DecisionDone}, nil
	}
	return parseReply(answer.Text(), answer.StopReason)
}

// clip bounds one context field by rune count. The worker's input budget is
// shaped by these caps; a byte slice would split a multi-byte rune.
func clip(text string, max int) string {
	text = strings.TrimSpace(text)
	if max <= 0 {
		return ""
	}
	runes := []rune(text)
	if len(runes) <= max {
		return text
	}
	return strings.TrimSpace(string(runes[:max])) + "…"
}
