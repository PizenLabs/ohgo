package tui

import (
	"context"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/cognition"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/jsonschema"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

type compactionReadTool struct{}

func (compactionReadTool) Name() string        { return "read" }
func (compactionReadTool) Description() string { return "read one file" }
func (compactionReadTool) Parameters() *jsonschema.Schema {
	return jsonschema.MustCompile([]byte(`{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`))
}
func (compactionReadTool) Approval() agent.Approval      { return agent.Approval{Tier: agent.TierRead} }
func (compactionReadTool) Exclusive(map[string]any) bool { return false }
func (compactionReadTool) Execute(_ agent.Context, args map[string]any) agent.Result {
	path, _ := args["path"].(string)
	text := "header for " + path + "\n" + strings.Repeat("rawline ", 180)
	return agent.Result{
		Text: text,
		Details: map[string]any{
			"path": path, "totalLines": 20, "offset": 1, "limit": 20,
		},
	}
}

// A proactive compaction during a turn must survive into the host's history
// and carry the accepted observation summary instead of the raw file payload.
func TestTurnRebasesHistoryFromCompactedLoopContext(t *testing.T) {
	stream, _ := scriptedTUIStream(
		ai.AssistantMessage{
			Content: []ai.ContentBlock{ai.ToolCall{
				ID: "read-1", Name: "read", Arguments: map[string]any{"path": "index.html"},
			}},
			StopReason: ai.StopToolUse,
		},
		ai.AssistantMessage{
			Content: []ai.ContentBlock{ai.ToolCall{
				ID: "read-2", Name: "read", Arguments: map[string]any{"path": "script.js"},
			}},
			StopReason: ai.StopToolUse,
		},
		ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.TextContent{Text: "Inspected both files."}},
			StopReason: ai.StopEndTurn,
		},
	)
	loop, err := agent.New(agent.Config{
		Model:     ai.Model{ID: "large", Provider: "p", ContextWindow: 1 << 20},
		Stream:    stream,
		Tools:     []agent.Tool{compactionReadTool{}},
		MaxTokens: 128,
		MaxTurns:  6,
		Compaction: agent.Compaction{
			Enabled: true, Strategy: agent.StrategySummarize,
			ThresholdPercent: 80, MaxContextTokens: 400,
			KeepRecent: 1, MaxAttempts: 2,
		},
		Summarize: func(context.Context, []agent.Message) (string, error) {
			return "unused semantic summary", nil
		},
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	evidence := cognition.NewEvidenceState()
	p := NewProgram(loop, "test", 0)
	p.SetTaskHooks(TaskHooks{
		Begin: func(contract.IntentContract, *agent.TargetSnapshot) TaskProjection {
			return TaskProjection{ID: "t1", Status: "RUNNING"}
		},
		Evidence: func() *cognition.EvidenceState { return evidence },
		Context: func() []string {
			return []string{"Status: RUNNING", "Objective: inspect the files"}
		},
		RecordProjection: func(agent.ProjectionReport) {},
	})
	p.runTurn("Inspect index.html and script.js.")

	var parts []string
	for _, message := range p.history {
		switch typed := message.(type) {
		case agent.UserMessage:
			parts = append(parts, typed.Text)
		case agent.AssistantMessage:
			parts = append(parts, typed.Message.Text())
		case agent.ToolResultMessage:
			parts = append(parts, typed.Text())
		}
	}
	joined := strings.Join(parts, "\n")
	if !strings.Contains(joined, "Authoritative task state") ||
		!strings.Contains(joined, "file:index.html") {
		t.Fatalf("history lost the compacted evidence summary:\n%s", joined)
	}
	if strings.Contains(joined, "header for index.html\nrawline") {
		t.Fatalf("history resurrected the compacted raw read:\n%s", joined)
	}
}

func scriptedTUIStream(messages ...ai.AssistantMessage) (ai.StreamFn, func() []ai.Request) {
	var index int
	var requests []ai.Request
	return func(_ context.Context, req ai.Request) (*ai.Stream, error) {
			requests = append(requests, req)
			if index >= len(messages) {
				return nil, nil
			}
			message := messages[index]
			index++
			return ai.NewCompletedStream(message), nil
		}, func() []ai.Request {
			return append([]ai.Request(nil), requests...)
		}
}
