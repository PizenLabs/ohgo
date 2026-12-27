package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/intelligence/evidence"
	"github.com/PizenLabs/ohgo/internal/intelligence/investigate"
	"github.com/PizenLabs/ohgo/internal/intelligence/planner"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

func replayLoopForTest(t *testing.T, tool agent.Tool, calls ...ai.AssistantMessage) []agent.Turn {
	t.Helper()
	script := append(append([]ai.AssistantMessage(nil), calls...), ai.AssistantMessage{
		Content:    []ai.ContentBlock{ai.TextContent{Text: "done"}},
		StopReason: ai.StopEndTurn,
	})
	index := 0
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			if index >= len(script) {
				t.Fatal("provider request exceeded the scripted turn count")
			}
			message := script[index]
			index++
			return ai.NewCompletedStream(message), nil
		},
		Tools:    []agent.Tool{tool},
		Approve:  func(ai.ToolCall, agent.Approval) (bool, string) { return true, "" },
		MaxTurns: 6,
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	turns, err := loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: "run"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	return turns
}

// Two identical lexical retrieval calls in one run are one observation. The
// second is replayed through ObservationReporter rather than re-ranking the
// workspace and paying another context window.
func TestRetrieveToolRepeatIsReplayedByLoop(t *testing.T) {
	tool, _ := retrieveFixture(t)
	call := func(id string) ai.AssistantMessage {
		return ai.AssistantMessage{
			Content: []ai.ContentBlock{ai.ToolCall{
				ID: id, Name: "retrieve", Arguments: map[string]any{"query": "authentication"},
			}},
			StopReason: ai.StopToolUse,
		}
	}
	turns := replayLoopForTest(t, tool, call("retrieve-1"), call("retrieve-2"))
	if len(turns) < 2 || len(turns[1].Results) != 1 {
		t.Fatalf("turns = %+v, want two retrieve outcomes", turns)
	}
	first := turns[0].Results[0].Result
	second := turns[1].Results[0].Result
	if first.Reused {
		t.Fatal("the first retrieval was marked reused")
	}
	if !second.Reused {
		t.Fatalf("identical retrieval was not reused: %+v", second)
	}
	if !strings.Contains(second.Text, "unchanged since your earlier call") {
		t.Fatalf("replay text = %q, want the reuse notice", second.Text)
	}
}

// countingInvestigationProvider is a minimal repository-snapshot provider so
// the replay measurement counts real provider executions rather than model
// turns.
type countingInvestigationProvider struct {
	name  planner.Provider
	calls atomic.Int32
	facts []investigate.Fact
}

func (p *countingInvestigationProvider) Name() planner.Provider { return p.name }

func (p *countingInvestigationProvider) Available(context.Context) bool { return true }

func (p *countingInvestigationProvider) Observe(_ context.Context, _ investigate.Request, _ planner.Step, _ *investigate.Meter) (investigate.Observation, error) {
	p.calls.Add(1)
	if len(p.facts) == 0 {
		return investigate.Observation{Outcome: investigate.OutcomeUnresolved, Summary: "no fact"}, nil
	}
	return investigate.Observation{
		Outcome:    investigate.OutcomeSuccess,
		Source:     "test",
		State:      evidence.Observed,
		Confidence: 0.95,
		Coverage:   0.9,
		Sufficient: true,
		Facts:      append([]investigate.Fact(nil), p.facts...),
	}, nil
}

// An identical repository-snapshot investigation is one observation. The
// second request reuses its facts instead of re-running providers.
func TestInvestigateToolRepeatIsReplayedByLoop(t *testing.T) {
	provider := &countingInvestigationProvider{
		name: planner.ProviderStructural,
		facts: []investigate.Fact{{
			Provider: string(planner.ProviderStructural), Subject: "file:main.go",
			Detail: "main package", Freshness: evidence.FreshnessCurrent,
		}},
	}
	tool := NewInvestigateTool(t.TempDir(), investigate.New(provider), investigate.Budget{MaxSteps: 1})
	call := func(id string) ai.AssistantMessage {
		return ai.AssistantMessage{
			Content: []ai.ContentBlock{ai.ToolCall{
				ID: id, Name: "investigate",
				Arguments: map[string]any{"question": "describe this repository", "intent": "project", "max_steps": 1},
			}},
			StopReason: ai.StopToolUse,
		}
	}
	turns := replayLoopForTest(t, tool, call("investigate-1"), call("investigate-2"))
	if len(turns) < 2 || len(turns[1].Results) != 1 {
		t.Fatalf("turns = %+v, want two investigate outcomes", turns)
	}
	second := turns[1].Results[0].Result
	if !second.Reused || !strings.Contains(second.Text, "unchanged since your earlier call") {
		t.Fatalf("second investigation was not replayed: %+v", second)
	}
	if got := provider.calls.Load(); got != 1 {
		t.Fatalf("investigation provider ran %d times, want the identical request replayed once", got)
	}
}

// An empty/partial investigation is retryable: it must not be cached as if
// the question had been answered, because a provider may recover.
func TestEmptyInvestigationIsNotCached(t *testing.T) {
	provider := &countingInvestigationProvider{name: planner.ProviderStructural}
	tool := NewInvestigateTool(t.TempDir(), investigate.New(provider), investigate.Budget{MaxSteps: 1})
	call := func(id string) ai.AssistantMessage {
		return ai.AssistantMessage{
			Content: []ai.ContentBlock{ai.ToolCall{
				ID: id, Name: "investigate",
				Arguments: map[string]any{"question": "describe this repository", "intent": "project", "max_steps": 1},
			}},
			StopReason: ai.StopToolUse,
		}
	}
	turns := replayLoopForTest(t, tool, call("investigate-1"), call("investigate-2"))
	if len(turns) < 2 {
		t.Fatalf("turns = %+v, want two investigate outcomes", turns)
	}
	if second := turns[1].Results[0].Result; second.Reused {
		t.Fatalf("empty investigation was cached as an answer: %+v", second)
	}
	if got := provider.calls.Load(); got < 2 {
		t.Fatalf("empty investigation provider ran %d times, want retryable execution", got)
	}
}

// A repeated pure verification command is one passing observation. The second
// identical `go test -count=1` call must replay instead of re-running the test
// binary and paying another process lifecycle.
func TestBashVerificationCommandIsReplayedByLoop(t *testing.T) {
	counter := filepath.Join(t.TempDir(), "runs")
	root := structureFixture(t, map[string]string{
		"app/count_test.go": `package app

import (
	"os"
	"testing"
)

func TestCount(t *testing.T) {
	path := os.Getenv("OHGO_BASH_REPLAY_COUNTER")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString("x"); err != nil {
		t.Fatal(err)
	}
}
`,
	})
	tool := NewBashTool(root)
	tool.Env = append(tool.Env, "OHGO_BASH_REPLAY_COUNTER="+counter)
	call := func(id string) ai.AssistantMessage {
		return ai.AssistantMessage{
			Content: []ai.ContentBlock{ai.ToolCall{
				ID: id, Name: "bash", Arguments: map[string]any{"command": "go test -count=1 ./..."},
			}},
			StopReason: ai.StopToolUse,
		}
	}
	turns := replayLoopForTest(t, tool, call("bash-1"), call("bash-2"))
	if len(turns) < 2 || len(turns[1].Results) != 1 {
		t.Fatalf("turns = %+v, want two bash outcomes", turns)
	}
	first := turns[0].Results[0].Result
	second := turns[1].Results[0].Result
	if first.IsError || !first.Verifies {
		t.Fatalf("first verification did not run: %+v", first)
	}
	if !second.Reused || !strings.Contains(second.Text, "already passed") {
		t.Fatalf("second verification was not replayed: %+v", second)
	}
	runs, err := os.ReadFile(counter)
	if err != nil {
		t.Fatalf("read counter: %v", err)
	}
	if got := len(runs); got != 1 {
		t.Fatalf("test binary ran %d times, want the identical pure verification replayed once", got)
	}
}

// A mixed shell command that does setup or mutation before a recognized check
// must not be replayed: the side effect is part of the command.
func TestBashMixedVerificationCommandIsNotReplayable(t *testing.T) {
	tool := NewBashTool(t.TempDir())
	for _, command := range []string{
		"rm notes.txt && go test ./...",
		"python3 setup.py && go test ./...",
		"echo hi > notes.txt && go test ./...",
		"go test ./... && rm notes.txt",
	} {
		if _, ok := tool.VerificationSignature(map[string]any{"command": command}); ok {
			t.Errorf("mixed command %q was marked replayable", command)
		}
	}
	signature, ok := tool.VerificationSignature(map[string]any{"command": "go test ./..."})
	if !ok || signature == "" {
		t.Fatal("pure verification command was not replayable")
	}
	withTimeout, ok := tool.VerificationSignature(map[string]any{"command": "go test ./...", "timeout": 5000})
	if !ok || withTimeout == signature {
		t.Fatal("different verification invocations did not get distinct signatures")
	}
}
