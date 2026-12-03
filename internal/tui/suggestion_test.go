package tui

import (
	"context"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/suggest"
	tea "github.com/charmbracelet/bubbletea"
)

// The adaptive ghost owns the empty composer while it is visible, survives
// typing without another request, and steps aside for history completion when
// the user starts a new draft.
func TestIntelligentSuggestionVisibilityAndCache(t *testing.T) {
	s := New()
	s.TurnSeq = 4
	s.SuggestionSeq = 4
	s.SuggestionText = "run go test ./internal/tui"

	if got := s.suggestionTail(); got != "run go test ./internal/tui" {
		t.Fatalf("ghost = %q, want the proposed command", got)
	}
	if got := s.composerHint(); got != "" {
		t.Fatalf("composer hint = %q, want the rotating tip to yield", got)
	}
	if got := statusActionItems(s, statusSurfaceCanvas); len(got) != 0 {
		t.Fatalf("action rail = %v, want it to yield to the ghost", got)
	}
	s.Status.Busy = false
	s.SuggestionText = ""
	if got := statusActionItems(s, statusSurfaceCanvas); len(got) == 0 {
		t.Fatal("action rail stayed hidden without a ghost")
	}
	s.SuggestionText = "run go test ./internal/tui"

	s.Input = "r"
	s.Cursor = 1
	if got := s.suggestionTail(); got != "" {
		t.Fatalf("ghost while typing = %q, want hidden", got)
	}
	s.Input = ""
	s.Cursor = 0
	if got := s.suggestionTail(); got != "run go test ./internal/tui" {
		t.Fatalf("ghost after backspace = %q, want the cached command", got)
	}

	// A draft with history completion must not resurrect the adaptive ghost.
	s.Submitted = []string{"run go test ./internal/tui"}
	s.Input = "run go"
	s.Cursor = len([]rune(s.Input))
	if got := s.inlineSuggestion(); got != "run go test ./internal/tui" {
		t.Fatalf("inline suggestion = %q, want history completion", got)
	}
}

// The right arrow accepts the adaptive ghost; Tab stays reserved for local
// completion, so the distinct bindings cannot both consume one suggestion.
func TestSuggestionAcceptKeysAreDistinct(t *testing.T) {
	base := func() *Program {
		p := NewProgram(nil, "test", 0)
		p.state.TurnSeq = 2
		p.state.SuggestionSeq = 2
		p.state.SuggestionText = "run the failing test"
		return p
	}

	p := base()
	keyPress(p, tea.KeyMsg{Type: tea.KeyRight})
	if p.state.Input != "run the failing test" {
		t.Fatalf("right arrow input = %q, want the accepted command", p.state.Input)
	}

	p = base()
	keyPress(p, tea.KeyMsg{Type: tea.KeyTab})
	if p.state.Input != "" {
		t.Fatalf("tab input = %q, want the adaptive ghost untouched", p.state.Input)
	}
}

// A new turn clears the cache and a late reply for an older turn cannot
// resurrect it; only the current settled turn may set ghost text.
func TestSuggestionSequenceGuard(t *testing.T) {
	s := New()
	s.Apply(UserSubmitted{Text: "first", Seq: 3})
	s.Status.Busy = false

	s.Apply(SuggestionProposed{Text: "stale action", Seq: 2})
	if s.SuggestionText != "" {
		t.Fatalf("stale suggestion = %q, want none", s.SuggestionText)
	}
	s.Apply(SuggestionProposed{Text: "run go vet ./...", Seq: 3})
	if s.SuggestionText != "run go vet ./..." {
		t.Fatalf("current suggestion = %q, want accepted", s.SuggestionText)
	}
}

// The policy is enforced before the request leaves the UI: off never asks,
// auto asks only after execution, and always asks after a settled answer.
func TestSuggestionPolicyAndResultApplication(t *testing.T) {
	cases := []struct {
		name     string
		mode     string
		executed bool
		want     bool
	}{
		{name: "off", mode: config.SuggestionOff, executed: true, want: false},
		{name: "auto without execution", mode: config.SuggestionAuto, executed: false, want: false},
		{name: "auto with execution", mode: config.SuggestionAuto, executed: true, want: true},
		{name: "always", mode: config.SuggestionAlways, executed: false, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := NewProgram(nil, "test", 0)
			p.state.TurnSeq = 7
			p.state.Status.Busy = false
			p.SetSuggestionMode(tc.mode)
			calls := 0
			p.SetSuggestionProvider(func(context.Context, suggest.Input) (suggest.Suggestion, error) {
				calls++
				return suggest.Suggestion{Decision: suggest.DecisionContinue, Command: "run go build ./..."}, nil
			})
			cmd := p.requestSuggestion(turnFinishedMsg{
				suggestion: &suggest.Input{Goal: "fix the build"},
				seq:        7,
				executed:   tc.executed,
			})
			if (cmd != nil) != tc.want {
				t.Fatalf("request dispatched = %v, want %v", cmd != nil, tc.want)
			}
			if !tc.want {
				if calls != 0 {
					t.Fatalf("provider called %d times, want none", calls)
				}
				return
			}
			p.Update(cmd())
			if !strings.Contains(p.state.SuggestionText, "go build") {
				t.Fatalf("suggestion text = %q, want the accepted command", p.state.SuggestionText)
			}
		})
	}
}

// A queued prompt owns the next execution phase, so the settled turn it follows
// does not spend a suggestion request.
func TestQueuedTurnSkipsSuggestionRequest(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	p.state.TurnSeq = 5
	p.state.Status.Busy = false
	p.SetSuggestionMode(config.SuggestionAlways)
	calls := 0
	p.SetSuggestionProvider(func(context.Context, suggest.Input) (suggest.Suggestion, error) {
		calls++
		return suggest.Suggestion{Decision: suggest.DecisionDone}, nil
	})
	p.state.Queued = []string{"next request"}
	p.Update(turnFinishedMsg{suggestion: &suggest.Input{Goal: "g"}, seq: 5, executed: true})
	if calls != 0 {
		t.Fatalf("provider called %d times with a queued prompt", calls)
	}
}

// /settings cycles the adaptive policy and persists each accepted mode without
// closing the surface, so the row and its trigger note stay visible.
func TestSuggestionModeCyclesInSettings(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	p.SetSuggestionMode(config.SuggestionAuto)
	var saved []string
	p.SetSuggestionModeChangedHandler(func(mode string) { saved = append(saved, mode) })
	p.state.Apply(SettingsOpened{})
	p.state.SettingsModal.Cursor = settingsRowSuggestion

	keyPress(p, tea.KeyMsg{Type: tea.KeySpace})
	if p.state.SuggestionMode != config.SuggestionAlways {
		t.Fatalf("mode = %q, want always", p.state.SuggestionMode)
	}
	keyPress(p, tea.KeyMsg{Type: tea.KeySpace})
	if p.state.SuggestionMode != config.SuggestionOff {
		t.Fatalf("mode = %q, want off", p.state.SuggestionMode)
	}
	if len(saved) != 2 || saved[0] != config.SuggestionAlways || saved[1] != config.SuggestionOff {
		t.Fatalf("persisted = %v, want always then off", saved)
	}
}

// The settled-turn handoff is the production path: the turn publishes its
// events, completes, and the finish message starts the worker. This proves the
// suggestion survives event draining and reaches the composer, rather than
// only working when state is set by hand.
func TestTurnFinishDispatchesAndShowsSuggestion(t *testing.T) {
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content: []ai.ContentBlock{ai.TextContent{Text: "The build is fixed."}},
			}), nil
		},
		Tools: []agent.Tool{&idleTool{}},
	})
	if err != nil {
		t.Fatal(err)
	}
	p := NewProgram(loop, "test", 0)
	p.SetSuggestionMode(config.SuggestionAlways)
	p.SetSuggestionProvider(func(context.Context, suggest.Input) (suggest.Suggestion, error) {
		return suggest.Suggestion{Decision: suggest.DecisionContinue, Command: "run go test ./..."}, nil
	})

	msg := p.startTurn("fix the build")()
	// Drain every event the turn published, as the Bubble Tea event command
	// does before the finished message is handled.
	for {
		select {
		case event := <-p.events:
			p.state.Apply(event)
		default:
			goto drained
		}
	}
drained:
	if p.state.Status.Busy {
		t.Fatal("turn events did not settle the runtime")
	}
	_, cmd := p.update(msg)
	if cmd == nil {
		t.Fatal("turn finish did not dispatch the suggestion worker")
	}
	result := cmd()
	p.update(result)
	if got := p.state.suggestionTail(); got != "run go test ./..." {
		t.Fatalf("ghost = %q, want the worker command", got)
	}
}
