package agent

import (
	"context"
	"testing"

	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

type taskIDProbeTool struct {
	stubTool
	got []string
}

func (t *taskIDProbeTool) Execute(ctx Context, _ map[string]any) Result {
	t.got = append(t.got, ctx.TaskID)
	return Result{Text: "ok"}
}

// The loop resolves the host's durable task identity per tool call so
// detached work started from a tool can be scoped and cleaned up by task.
func TestLoopToolContextCarriesTaskID(t *testing.T) {
	probe := &taskIDProbeTool{stubTool: stubTool{name: "probe"}}
	loop, err := New(Config{
		Model:  ai.Model{ID: "m", Provider: "p", ContextWindow: 100_000},
		Stream: oneCallStream("probe", map[string]any{}),
		Tools:  []Tool{probe},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	loop.SetTaskIDSource(func() string { return "task-42" })
	if _, err := loop.Run(context.Background(), []Message{UserMessage{Text: "probe"}}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(probe.got) != 1 || probe.got[0] != "task-42" {
		t.Fatalf("tool context task ids = %v, want [task-42]", probe.got)
	}
}
