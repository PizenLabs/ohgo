package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/continuity/session"
	"github.com/PizenLabs/ohgo/internal/control/cognition"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/prompt"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// A pending transaction with staged changes warns before a new turn or /new
// resets the pointer. The default highlight is the non-destructive detach
// choice, and no /new continuation runs before the warning is answered.
func TestAgentTxGuardBeforeNewTurnAndSession(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	p.state.Apply(TerminalResized{Width: 140, Height: 40})
	pending := true
	var resolved []string
	resets := 0
	p.SetAgentTxGuardHooks(AgentTxGuardHooks{
		Pending: func() (AgentTxGuardInfo, bool) {
			if !pending {
				return AgentTxGuardInfo{}, false
			}
			return AgentTxGuardInfo{TxID: "tx-9", ChangedFiles: 2}, true
		},
		Resolve: func(txID, action string) (string, error) {
			resolved = append(resolved, txID+":"+action)
			pending = false
			return "agent-tx: transaction " + txID + " left pending", nil
		},
		Reset: func() { resets++ },
	})

	cmd := p.startTurnWithPolicy("Explain this project", "", false)
	if cmd != nil {
		t.Fatal("turn started despite a pending staged transaction")
	}
	guard := p.state.AgentTxGuard
	if guard == nil {
		t.Fatal("pending transaction did not open the guard")
	}
	if guard.TxID != "tx-9" || guard.ChangedFiles != 2 || guard.SelectedAction() != AgentTxGuardDetach {
		t.Fatalf("guard = %+v action=%q, want tx-9/2 staged files with detach default", guard, guard.SelectedAction())
	}
	out := ansi.Strip(Render(p.state))
	for _, want := range []string{"tx-9", "2 staged files", "Commit first (tx commit)", "Abort transaction (tx abort)", "Continue detached"} {
		if !strings.Contains(out, want) {
			t.Fatalf("guard card missing %q:\n%s", want, out)
		}
	}

	keyPress(p, tea.KeyMsg{Type: tea.KeyEnter})
	if p.state.AgentTxGuard != nil {
		t.Fatal("Enter did not close the guard")
	}
	if len(resolved) != 1 || resolved[0] != "tx-9:detach" {
		t.Fatalf("resolved = %v, want detach", resolved)
	}

	// /new defers creation until the warning is answered, then resets the
	// active transaction pointer at the new task boundary.
	pending = true
	created := 0
	p.sessionActions = SessionActions{
		New: func() (*session.Session, OpenedSession, error) {
			created++
			return &session.Session{ID: 9, Title: "fresh"}, OpenedSession{}, nil
		},
	}
	p.createNewSession("fresh")
	if p.state.AgentTxGuard == nil {
		t.Fatal("/new did not open the pending transaction guard")
	}
	if created != 0 || resets != 0 {
		t.Fatalf("new session ran before guard resolution: created=%d resets=%d", created, resets)
	}
	keyPress(p, tea.KeyMsg{Type: tea.KeyUp})
	keyPress(p, tea.KeyMsg{Type: tea.KeyUp})
	if got := p.state.AgentTxGuard.SelectedAction(); got != AgentTxGuardCommit {
		t.Fatalf("selected action = %q, want commit after two up moves", got)
	}
	keyPress(p, tea.KeyMsg{Type: tea.KeyEnter})
	if p.state.AgentTxGuard != nil {
		t.Fatal("guard stayed open after commit choice")
	}
	if len(resolved) != 2 || resolved[1] != "tx-9:commit" {
		t.Fatalf("resolved = %v, want commit", resolved)
	}
	if created != 1 || resets != 1 {
		t.Fatalf("new session continuation created=%d resets=%d, want 1/1", created, resets)
	}
}

// The auto policy resolves once per run and publishes the choice in the
// status/footer projection.
func TestAgentTxRunChoiceSurfacedInStatusAndFooter(t *testing.T) {
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content:    []ai.ContentBlock{ai.TextContent{Text: "Done."}},
				StopReason: ai.StopEndTurn,
			}), nil
		},
		Tools: []agent.Tool{&idleTool{}},
		Project: func(agent.ProjectionRequest) agent.ProjectionResult {
			return agent.ProjectionResult{
				Tools:  []agent.Tool{},
				Report: agent.ProjectionReport{Conversational: true, Stage: "answer"},
			}
		},
		ChatSystem: prompt.ChatBlocks(),
		MaxTurns:   4,
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	p := NewProgram(loop, "p/m", 200_000)
	defer p.catalogCancel()
	p.state.Apply(TerminalResized{Width: 140, Height: 40})
	p.task.Ephemeral = func(contract.IntentContract, string, cognition.RepositoryFacts) bool { return true }
	p.task.Current = func() (TaskResume, bool) { return TaskResume{}, false }
	p.task.Begin = func(contract.IntentContract, *agent.TargetSnapshot) TaskProjection {
		return TaskProjection{ID: "should-not-exist"}
	}

	const label = "agent-tx: off (single-file edit)"
	calls := 0
	var gotIntent workspace.IntentContract
	p.SetAgentTxRunStartHandler(func(intent workspace.IntentContract, authority string) string {
		calls++
		gotIntent = intent
		return label
	})

	done := make(chan struct{})
	go func() { defer close(done); p.runTurn("Fix the typo in README.md") }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("runTurn hung")
	}
	if calls != 1 {
		t.Fatalf("run selector called %d times, want once", calls)
	}
	if gotIntent.Objective != "Fix the typo in README.md" {
		t.Fatalf("selector intent = %q", gotIntent.Objective)
	}
	for {
		select {
		case e := <-p.events:
			p.state.Apply(e)
		default:
			if p.state.AgentTxRun != label {
				t.Fatalf("state agent-tx run choice = %q, want %q", p.state.AgentTxRun, label)
			}
			left, right := statusZones(p.state)
			if !strings.Contains(left+" "+right, label) {
				t.Fatalf("status bar = %q/%q, want run choice", left, right)
			}
			footer := &TurnFooter{Kind: FooterVerified, Detail: "1 tool call", AgentTx: label}
			if got := footerText(footer); !strings.Contains(got, label) {
				t.Fatalf("footer text = %q, want run choice %q", got, label)
			}
			return
		}
	}
}
