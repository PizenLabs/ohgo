package tui

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/cognition"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/prompt"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// TestConversationAfterPauseCarriesNoTaskObjective is the small-model state
// leak regression: after a task paused for review, a greeting used to inherit
// the paused objective as runtime context, so a weak model answered the old
// objective instead of the greeting. The durable task stays resumable; only
// the conversation's context is isolated.
func TestConversationAfterPauseCarriesNoTaskObjective(t *testing.T) {
	var mu sync.Mutex
	var leaked bool
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(_ context.Context, req ai.Request) (*ai.Stream, error) {
			mu.Lock()
			defer mu.Unlock()
			for _, message := range req.Messages {
				if strings.Contains(messageText(message), "Task continuity") {
					leaked = true
				}
			}
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content:    []ai.ContentBlock{ai.TextContent{Text: "Hello!"}},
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

	p.task.Ephemeral = func(contract.IntentContract, string, cognition.RepositoryFacts) bool { return true }
	p.task.Current = func() (TaskResume, bool) { return TaskResume{}, false }
	// The controller still owns the paused task, which is exactly the state the
	// greeting must not read as its instruction.
	p.task.Context = func() []string {
		return []string{"Objective: investigate this project and analyze what this project is about?", "Status: needs_review"}
	}

	done := make(chan struct{})
	go func() { defer close(done); p.runTurn("hello") }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("runTurn hung")
	}
	for {
		select {
		case e := <-p.events:
			p.state.Apply(e)
		default:
			mu.Lock()
			defer mu.Unlock()
			if leaked {
				t.Fatal("a conversational turn carried the paused task's objective")
			}
			return
		}
	}
}

// messageText flattens one wire message for content matching.
func messageText(message ai.Message) string {
	switch m := message.(type) {
	case ai.UserMessage:
		return m.Text()
	case ai.RuntimeStateMessage:
		return m.Text
	case ai.AssistantMessage:
		return m.Text()
	case ai.ToolResultMessage:
		return m.Text()
	}
	return ""
}
