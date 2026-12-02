package tui

import (
	"context"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/cognition"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/provider/ai"

	tea "github.com/charmbracelet/bubbletea"
)

func TestGymQuestionMovesAnswersAndRecordsTheChoice(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	var answeredID, answeredChoice string
	p.SetAutonomyHooks(AutonomyHooks{
		GymAnswer: func(id, choice string) {
			answeredID, answeredChoice = id, choice
		},
	})
	p.state.Apply(GymProposed{Prompt: GymPrompt{
		ID:       "bash|exec|MEDIUM",
		Question: "Was this refusal a one-off or a rule?",
		Detail:   "You approved bash exec actions 5 times before this refusal.",
		Choices: []GymChoice{
			{ID: "one-off", Label: "One-off"},
			{ID: "rule", Label: "Rule for this session"},
		},
	}})
	if p.state.Gym == nil {
		t.Fatal("GymProposed did not open the question")
	}
	card := stripANSI(gymCardForTheme(p.state.Gym, 56, ThemeDark))
	for _, want := range []string{"Learning check", "one-off or a rule", "One-off", "Rule for this session"} {
		if !strings.Contains(card, want) {
			t.Fatalf("card missing %q:\n%s", want, card)
		}
	}
	if _, _ = p.handleGymKey(tea.KeyMsg{Type: tea.KeyDown}); p.state.Gym.Selection != 1 {
		t.Fatalf("selection = %d, want the rule answer", p.state.Gym.Selection)
	}
	if _, _ = p.handleGymKey(tea.KeyMsg{Type: tea.KeyEnter}); p.state.Gym != nil {
		t.Fatal("Enter did not close the learning question")
	}
	if answeredID != "bash|exec|MEDIUM" || answeredChoice != "rule" {
		t.Fatalf("answer = %q/%q, want the selected rule", answeredID, answeredChoice)
	}
}

func TestGymDismissalRecordsNoAnswer(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	called := false
	p.SetAutonomyHooks(AutonomyHooks{GymAnswer: func(string, string) { called = true }})
	p.state.Apply(GymProposed{Prompt: GymPrompt{
		ID: "x", Question: "q", Choices: []GymChoice{{ID: "a", Label: "A"}},
	}})
	if _, _ = p.handleGymKey(tea.KeyMsg{Type: tea.KeyEscape}); p.state.Gym != nil {
		t.Fatal("Esc did not dismiss the learning question")
	}
	if called {
		t.Fatal("dismissal recorded an answer")
	}
}

func TestRunTurnOpensGymAfterTerminalAndRecordsTheAnswer(t *testing.T) {
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content:    []ai.ContentBlock{ai.TextContent{Text: "It is a test project."}},
				StopReason: ai.StopEndTurn,
			}), nil
		},
		Tools: []agent.Tool{projectionTool{name: "read", tier: agent.TierRead}},
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	p := NewProgram(loop, "test", 0)
	evidence := cognition.NewEvidenceState()
	var report agent.ProjectionReport
	p.SetTaskHooks(TaskHooks{
		Begin: func(contract.IntentContract, *agent.TargetSnapshot) TaskProjection {
			return TaskProjection{ID: "t1", Status: "RUNNING"}
		},
		CompleteWithEvidence: func(CompletionEvidence) TaskProjection {
			return TaskProjection{ID: "t1", Status: "COMPLETED"}
		},
		Evidence:         func() *cognition.EvidenceState { return evidence },
		RecordProjection: func(r agent.ProjectionReport) { report = r },
		LastProjection:   func() (agent.ProjectionReport, bool) { return report, true },
	})
	var answered string
	p.SetAutonomyHooks(AutonomyHooks{
		Gym: func() *GymPrompt {
			return &GymPrompt{
				ID:       "shape",
				Question: "Was this refusal a one-off or a rule?",
				Choices:  []GymChoice{{ID: "one-off", Label: "One-off"}, {ID: "rule", Label: "Rule"}},
			}
		},
		GymAnswer: func(id, choice string) { answered = id + "/" + choice },
	})

	p.runTurn("Explain this project.")
	for {
		select {
		case event := <-p.events:
			p.state.Apply(event)
			continue
		default:
		}
		break
	}
	if p.state.Gym == nil {
		t.Fatal("the terminal turn did not open the post-task Gym question")
	}
	if _, _ = p.handleGymKey(tea.KeyMsg{Type: tea.KeyDown}); p.state.Gym.Selection != 1 {
		t.Fatalf("selection = %d, want rule", p.state.Gym.Selection)
	}
	if _, _ = p.handleGymKey(tea.KeyMsg{Type: tea.KeyEnter}); p.state.Gym != nil {
		t.Fatal("Enter did not close the Gym question")
	}
	if answered != "shape/rule" {
		t.Fatalf("answer = %q, want shape/rule", answered)
	}
}
