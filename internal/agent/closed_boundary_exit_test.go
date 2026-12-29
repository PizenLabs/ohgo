package agent_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/jsonschema"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// A policy-sensitive call emitted on a projection-closed answer boundary is a
// stale tool proposal, not a reason to dead-end: the loop keeps the refusal in
// the transcript, spends one bounded answer-only request, and the final prose
// is accepted.
func TestAnswerBoundaryPolicyCallGetsBoundedFinalResponseExit(t *testing.T) {
	var requests int
	loop, err := agent.New(agent.Config{
		Model:     ai.Model{ID: "m", Provider: "p"},
		Tools:     []agent.Tool{surfaceWriteTool{}},
		MaxTurns:  4,
		Authorize: allowRead{},
		Project:   func(agent.ProjectionRequest) agent.ProjectionResult { return closedProjection() },
		Stream: func(_ context.Context, req ai.Request) (*ai.Stream, error) {
			requests++
			if len(req.Tools) != 0 {
				t.Fatalf("request %d offered %d tools on a closed answer boundary", requests, len(req.Tools))
			}
			if requests == 1 {
				return ai.NewCompletedStream(surfaceCall("write-1", "write", map[string]any{"path": "x"})), nil
			}
			return ai.NewCompletedStream(surfaceAnswer("the write was refused; final response")), nil
		},
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	turns, err := loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: "summarize this project"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if requests != 2 {
		t.Fatalf("provider requests = %d, want the closed refusal plus one answer request", requests)
	}
	if len(turns) == 0 || len(turns[0].Results) != 1 || !turns[0].Results[0].Refused() {
		t.Fatalf("closed policy call was not preserved as a refusal: %+v", turns)
	}
	last := turns[len(turns)-1]
	if !strings.Contains(last.Assistant.Text(), "final response") {
		t.Fatalf("final answer = %q, want the accepted prose", last.Assistant.Text())
	}
}

type snapshotJournal struct {
	mu       sync.Mutex
	begun    int
	targets  []string
	failures []int
}

func (j *snapshotJournal) BeginEdit(context.Context, agent.EditBoundary) (agent.EditTransaction, error) {
	j.mu.Lock()
	j.begun++
	j.mu.Unlock()
	return snapshotTxn{}, nil
}

func (j *snapshotJournal) RecordMutationFailureSnapshot(_ context.Context, target, _ string, failures int) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.targets = append(j.targets, target)
	j.failures = append(j.failures, failures)
	return nil
}

type snapshotTxn struct{}

func (snapshotTxn) Commit(context.Context) error { return nil }
func (snapshotTxn) Abort()                       {}
func (snapshotTxn) Mutation() (agent.MutationProvenance, bool) {
	return agent.MutationProvenance{}, false
}

// flakyEditTool succeeds on its second call and fails on the others, so the
// test can prove the per-target failure streak resets on a successful edit.
type flakyEditTool struct{ calls int }

func (t *flakyEditTool) Name() string        { return "edit" }
func (t *flakyEditTool) Description() string { return "edit a file" }
func (t *flakyEditTool) Parameters() *jsonschema.Schema {
	return jsonschema.MustCompile([]byte(`{"type":"object","properties":{"path":{"type":"string"}}}`))
}
func (t *flakyEditTool) Approval() agent.Approval      { return agent.Approval{Tier: agent.TierWrite} }
func (t *flakyEditTool) Exclusive(map[string]any) bool { return true }
func (t *flakyEditTool) Execute(agent.Context, map[string]any) agent.Result {
	t.calls++
	if t.calls == 2 {
		return agent.Result{Text: "edited", Mutates: true}
	}
	return agent.Result{Text: "old_string not found in \"README.md\"", IsError: true}
}

func TestConsecutiveSameTargetMutationFailuresTriggerSnapshotOnce(t *testing.T) {
	journal := &snapshotJournal{}
	editTool := &flakyEditTool{}
	script := []ai.AssistantMessage{
		surfaceCall("edit-1", "edit", map[string]any{"path": "README.md", "old_string": "a", "new_string": "b"}),
		surfaceCall("edit-2", "edit", map[string]any{"path": "README.md", "old_string": "a", "new_string": "c"}),
		surfaceCall("edit-3", "edit", map[string]any{"path": "README.md", "old_string": "a", "new_string": "d"}),
		surfaceCall("edit-4", "edit", map[string]any{"path": "README.md", "old_string": "a", "new_string": "e"}),
	}
	var requests int
	loop, err := agent.New(agent.Config{
		Model:     ai.Model{ID: "m", Provider: "p"},
		Tools:     []agent.Tool{editTool},
		MaxTurns:  8,
		Journal:   journal,
		Authorize: allowRead{},
		Project: func(agent.ProjectionRequest) agent.ProjectionResult {
			return agent.ProjectionResult{Tools: []agent.Tool{editTool}}
		},
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			index := requests
			requests++
			if index >= len(script) {
				return ai.NewCompletedStream(surfaceAnswer("stopped after the failed edits")), nil
			}
			return ai.NewCompletedStream(script[index]), nil
		},
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	_, _ = loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: "fix README.md"}})

	journal.mu.Lock()
	defer journal.mu.Unlock()
	if journal.begun == 0 {
		t.Fatal("the journal never captured a mutation boundary")
	}
	if len(journal.targets) != 1 {
		t.Fatalf("snapshots = %+v, want exactly one after the second failure in a streak", journal.targets)
	}
	if journal.failures[0] != agent.MutationFailureSnapshotThreshold {
		t.Fatalf("snapshot failures = %d, want threshold %d", journal.failures[0], agent.MutationFailureSnapshotThreshold)
	}
	if !strings.Contains(journal.targets[0], "README.md") {
		t.Fatalf("snapshot target = %q, want the failing path", journal.targets[0])
	}
}
