package tui

import (
	"context"
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/cognition"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/prompt"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// A greeting is an ephemeral turn: it must not create a durable task or claim
// a verification footer. Attaching a lifecycle to conversation polluted the
// resumable task list and made "proven" mean nothing.
func TestConversationalTurnCreatesNoTaskOrFooter(t *testing.T) {
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content:    []ai.ContentBlock{ai.TextContent{Text: "Hello!"}},
				StopReason: ai.StopEndTurn,
				Usage:      ai.Usage{Input: 120, Output: 8, Total: 128},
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

	began := false
	p.task.Ephemeral = func(contract.IntentContract, string, cognition.RepositoryFacts) bool { return true }
	p.task.Current = func() (TaskResume, bool) { return TaskResume{}, false }
	p.task.Begin = func(contract.IntentContract, *agent.TargetSnapshot) TaskProjection {
		began = true
		return TaskProjection{ID: "should-not-exist"}
	}

	done := make(chan struct{})
	go func() { defer close(done); p.runTurn("hello") }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("runTurn hung")
	}
	if began {
		t.Fatal("a conversation created a durable task")
	}
	var footers, taskEvents int
	for {
		select {
		case e := <-p.events:
			switch v := e.(type) {
			case AssistantDone:
				if v.Footer != nil {
					footers++
				}
			case TaskProjected:
				taskEvents++
			}
			p.state.Apply(e)
		default:
			if footers != 0 || taskEvents != 0 {
				t.Fatalf("terminal footer = %d, task events = %d; want neither for a conversation", footers, taskEvents)
			}
			return
		}
	}
}
