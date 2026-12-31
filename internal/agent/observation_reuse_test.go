package agent

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
)

// callMessage builds one tool-calling assistant turn.
func reuseCallMessage(calls ...ai.ToolCall) ai.AssistantMessage {
	content := make([]ai.ContentBlock, 0, len(calls))
	for _, call := range calls {
		content = append(content, call)
	}
	return ai.AssistantMessage{Content: content, StopReason: ai.StopToolUse}
}

// answerMessage builds a final answer.
func reuseAnswerMessage(text string) ai.AssistantMessage {
	return ai.AssistantMessage{
		Content:    []ai.ContentBlock{ai.TextContent{Text: text}},
		StopReason: ai.StopEndTurn,
	}
}

// An identical read in a later turn is answered from the current observation
// instead of spending a second call and context window.
func TestRepeatedObservationIsReusedAcrossTurns(t *testing.T) {
	tool := newScriptedTool("read", "file contents")
	streamFn, _ := scriptedStream(
		reuseCallMessage(ai.ToolCall{ID: "read-1", Name: "read", Arguments: map[string]any{"value": "a.go"}}),
		reuseCallMessage(ai.ToolCall{ID: "read-2", Name: "read", Arguments: map[string]any{"value": "a.go"}}),
		reuseAnswerMessage("done"),
	)
	loop, err := New(Config{Model: catalog.MustResolve("anthropic/claude-sonnet-4-5"), Stream: streamFn, Tools: []Tool{tool}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "read"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := len(tool.invoked()); got != 1 {
		t.Fatalf("tool invocations = %d, want the duplicate observation reused", got)
	}
	if len(turns) < 3 || len(turns[1].Results) != 1 {
		t.Fatalf("turns = %+v, want a second-turn reuse result", turns)
	}
	reused := turns[1].Results[0]
	if reused.Result.IsError {
		t.Fatalf("reuse was reported as an error: %s", reused.Result.Text)
	}
	// The reuse must replay the payload the model needs. A notice without the
	// observation starves the model of the evidence it already paid for, and
	// the next turn repeats the call to recover it.
	if !strings.Contains(reused.Result.Text, "file contents") {
		t.Fatalf("reuse text = %q, want the recorded payload replayed", reused.Result.Text)
	}
	if !strings.Contains(reused.Result.Text, "unchanged since your earlier call") {
		t.Fatalf("reuse text = %q, want an explicit reuse notice", reused.Result.Text)
	}
	if strings.Contains(reused.Result.Text, "replayed below; do not call the tool again for it.\n\nThis observation") {
		t.Fatalf("reuse notice recorded itself recursively: %q", reused.Result.Text)
	}
}

// A reuse replays the whole recorded observation, not its first line: an
// observation is the evidence, and a truncated replay forces the model to
// re-run the same call to see the part it was already given.
func TestReuseReplaysTheWholePayload(t *testing.T) {
	payload := "path: components\n" +
		"button.tsx\ncard.tsx\ndialog.tsx\ninput.tsx\nlabel.tsx"
	tool := newScriptedTool("ls", payload)
	streamFn, _ := scriptedStream(
		reuseCallMessage(ai.ToolCall{ID: "ls-1", Name: "ls", Arguments: map[string]any{"value": "components"}}),
		reuseCallMessage(ai.ToolCall{ID: "ls-2", Name: "ls", Arguments: map[string]any{"value": "components"}}),
		reuseAnswerMessage("done"),
	)
	loop, err := New(Config{Model: catalog.MustResolve("anthropic/claude-sonnet-4-5"), Stream: streamFn, Tools: []Tool{tool}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "list"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := len(tool.invoked()); got != 1 {
		t.Fatalf("tool invocations = %d, want the duplicate observation reused", got)
	}
	if len(turns) < 3 || len(turns[1].Results) != 1 {
		t.Fatalf("turns = %+v, want a second-turn reuse result", turns)
	}
	if got := turns[1].Results[0].Result.Text; !strings.Contains(got, payload) {
		t.Fatalf("replay = %q, want the full payload", got)
	}
}

// A replayed observation larger than the 32 KiB retention bound must state the
// cut honestly: repeating the exact call is answered from the same bounded
// record, so the omitted tail is not recoverable by repeating it.
func TestLargeObservationReplayStatesTheBoundTruthfully(t *testing.T) {
	head := "observation-head\n"
	tail := "\nTAIL_MARKER_SHOULD_NOT_REPLAY"
	payload := head + strings.Repeat("x", observationReplayBytes+1024) + tail
	tool := newScriptedTool("read", payload)
	streamFn, _ := scriptedStream(
		reuseCallMessage(ai.ToolCall{ID: "read-1", Name: "read", Arguments: map[string]any{"value": "large.txt"}}),
		reuseCallMessage(ai.ToolCall{ID: "read-2", Name: "read", Arguments: map[string]any{"value": "large.txt"}}),
		reuseAnswerMessage("done"),
	)
	loop, err := New(Config{Model: catalog.MustResolve("anthropic/claude-sonnet-4-5"), Stream: streamFn, Tools: []Tool{tool}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "read"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := len(tool.invoked()); got != 1 {
		t.Fatalf("tool invocations = %d, want the duplicate observation reused", got)
	}
	if len(turns) < 3 || len(turns[1].Results) != 1 {
		t.Fatalf("turns = %+v, want a second-turn reuse result", turns)
	}
	replay := turns[1].Results[0].Result
	if !replay.Reused {
		t.Fatalf("second call was not marked reused: %+v", replay)
	}
	if !strings.Contains(replay.Text, head) || strings.Contains(replay.Text, "TAIL_MARKER_SHOULD_NOT_REPLAY") {
		t.Fatalf("replay cut contract changed: head=%v tail=%v", strings.Contains(replay.Text, head), strings.Contains(replay.Text, "TAIL_MARKER_SHOULD_NOT_REPLAY"))
	}
	if !strings.Contains(replay.Text, "Repeating this exact call returns the same bounded replay") {
		t.Fatalf("replay notice does not tell the truth about repeating: %q", replay.Text[len(replay.Text)-260:])
	}
	if strings.Contains(replay.Text, "the only part a repeat would add") {
		t.Fatalf("replay notice still promises a repeat recovers the tail: %q", replay.Text[len(replay.Text)-260:])
	}
}

// A change invalidates the observation index: after a write, re-reading the
// file is a new observation and must execute.
func TestObservationReuseIsInvalidatedByAChange(t *testing.T) {
	read := newScriptedTool("read", "v1")
	write := newScriptedTool("write", "changed")
	write.result = Result{Text: "changed", Mutates: true}
	streamFn, _ := scriptedStream(
		reuseCallMessage(ai.ToolCall{ID: "read-1", Name: "read", Arguments: map[string]any{"value": "a.go"}}),
		reuseCallMessage(ai.ToolCall{ID: "write-1", Name: "write", Arguments: map[string]any{"value": "a.go"}}),
		reuseCallMessage(ai.ToolCall{ID: "read-2", Name: "read", Arguments: map[string]any{"value": "a.go"}}),
		reuseAnswerMessage("done"),
	)
	loop, err := New(Config{Model: catalog.MustResolve("anthropic/claude-sonnet-4-5"), Stream: streamFn, Tools: []Tool{read, write}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := loop.Run(context.Background(), []Message{UserMessage{Text: "read and change"}}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := len(read.invoked()); got != 2 {
		t.Fatalf("read invocations = %d, want the post-change read to execute", got)
	}
}

// A repeated probe of a path that does not exist is answered from the current
// snapshot's recorded absence instead of executing the read again. A workspace
// change invalidates the snapshot, so the same probe is allowed after it.
func TestMissingPathObservationIsReusedUntilMutation(t *testing.T) {
	read := newScriptedTool("read", `stat "missing.go": no such file or directory`)
	read.result = Result{
		Text:            `stat "missing.go": no such file or directory`,
		IsError:         true,
		ObservedAbsence: true,
	}
	edit := newScriptedTool("edit", "updated")
	edit.result = Result{Text: "updated", Mutates: true}
	streamFn, _ := scriptedStream(
		reuseCallMessage(ai.ToolCall{ID: "read-1", Name: "read", Arguments: map[string]any{"value": "missing.go"}}),
		reuseCallMessage(ai.ToolCall{ID: "read-2", Name: "read", Arguments: map[string]any{"value": "missing.go"}}),
		reuseCallMessage(ai.ToolCall{ID: "edit-1", Name: "edit", Arguments: map[string]any{"value": "missing.go"}}),
		reuseCallMessage(ai.ToolCall{ID: "read-3", Name: "read", Arguments: map[string]any{"value": "missing.go"}}),
		reuseAnswerMessage("done"),
	)
	loop, err := New(Config{Model: catalog.MustResolve("anthropic/claude-sonnet-4-5"), Stream: streamFn, Tools: []Tool{read, edit}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "inspect"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := len(read.invoked()); got != 2 {
		t.Fatalf("read invocations = %d, want the same-snapshot absence reused and the post-edit probe executed", got)
	}
	reused := 0
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			if outcome.ToolName != "read" || !outcome.Result.Reused {
				continue
			}
			reused++
			if !outcome.Result.IsError || !outcome.Result.ObservedAbsence {
				t.Fatalf("reused absence lost its observation class: %+v", outcome.Result)
			}
		}
	}
	if reused != 1 {
		t.Fatalf("reused absence results = %d, want exactly the duplicate probe reused", reused)
	}
}

// A duplicate inside one batch is not answered from a sibling's result: each
// call keeps its own outcome and the concurrency contract is unchanged.
func TestSameBatchObservationIsNotReused(t *testing.T) {
	tool := newScriptedTool("read", "contents")
	streamFn, _ := scriptedStream(
		reuseCallMessage(
			ai.ToolCall{ID: "read-1", Name: "read", Arguments: map[string]any{"value": "a.go"}},
			ai.ToolCall{ID: "read-2", Name: "read", Arguments: map[string]any{"value": "a.go"}},
		),
		reuseAnswerMessage("done"),
	)
	loop, err := New(Config{Model: catalog.MustResolve("anthropic/claude-sonnet-4-5"), Stream: streamFn, Tools: []Tool{tool}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := loop.Run(context.Background(), []Message{UserMessage{Text: "read"}}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := len(tool.invoked()); got != 2 {
		t.Fatalf("tool invocations = %d, want both same-batch calls to run", got)
	}
}

// observingScriptedTool models the shell's ObservationReporter seam: its
// invocation is classified as a pure read-only observation.
type observingScriptedTool struct{ *scriptedTool }

func (observingScriptedTool) ObservationCall(map[string]any) bool { return true }

// A capability that classifies one invocation as a pure read-only observation
// (the shell's git status/diff inspection) is replayed instead of executed
// again, and the replay carries the observation class.
func TestObservationReporterReusesReadOnlyShellCall(t *testing.T) {
	base := newScriptedTool("bash", "clean working tree")
	tool := observingScriptedTool{base}
	streamFn, _ := scriptedStream(
		reuseCallMessage(ai.ToolCall{ID: "bash-1", Name: "bash", Arguments: map[string]any{"value": "git status --short"}}),
		reuseCallMessage(ai.ToolCall{ID: "bash-2", Name: "bash", Arguments: map[string]any{"value": "git status --short"}}),
		reuseAnswerMessage("done"),
	)
	loop, err := New(Config{Model: catalog.MustResolve("anthropic/claude-sonnet-4-5"), Stream: streamFn, Tools: []Tool{tool}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "check the tree"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := len(base.invoked()); got != 1 {
		t.Fatalf("shell invocations = %d, want the duplicate inspection reused", got)
	}
	reused := turns[1].Results[0].Result
	if !reused.Reused || !reused.Useless || !reused.Observation {
		t.Fatalf("reused inspection result = %+v, want Reused+Useless+Observation", reused)
	}
}

// A model that keeps polling the same read-only shell inspection must hit the
// semantic no-progress bound and be forced to answer instead of spending the
// turn grant on identical process executions.
func TestRepeatedObservationToolTurnsStopAtNoProgressBound(t *testing.T) {
	base := newScriptedTool("bash", "120 bytes of unchanged status")
	tool := observingScriptedTool{base}
	messages := make([]ai.AssistantMessage, 0, 14)
	for i := 1; i <= 13; i++ {
		messages = append(messages, reuseCallMessage(ai.ToolCall{
			ID:   fmt.Sprintf("bash-%d", i),
			Name: "bash", Arguments: map[string]any{"value": "cd repo && git status --short && git diff --stat"},
		}))
	}
	messages = append(messages, reuseAnswerMessage("no change was observed."))
	streamFn, _ := scriptedStream(messages...)
	var offered [][]string
	baseStream := streamFn
	streamFn = func(ctx context.Context, req ai.Request) (*ai.Stream, error) {
		names := make([]string, 0, len(req.Tools))
		for _, spec := range req.Tools {
			names = append(names, spec.Name)
		}
		offered = append(offered, names)
		return baseStream(ctx, req)
	}
	loop, err := New(Config{
		Model:             catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream:            streamFn,
		Tools:             []Tool{tool},
		MaxTurns:          20,
		NoProgressRequest: "stop polling; answer or change strategy",
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "check the tree"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := len(base.invoked()); got != 1 {
		t.Fatalf("shell invocations = %d, want the initial observation only", got)
	}
	if len(turns) != 14 {
		t.Fatalf("turns = %d, want thirteen tool turns plus the forced answer", len(turns))
	}
	if len(offered[13]) != 0 {
		t.Fatalf("tools offered after no-progress threshold = %v, want none", offered[13])
	}
	for i := 1; i <= 12; i++ {
		if !turns[i].Results[0].Result.Reused {
			t.Fatalf("turn %d result was not reused: %+v", i, turns[i].Results[0].Result)
		}
	}
}

// A read-only execution such as a test run or git inspection does not rewrite
// source files, so it must not invalidate the observation index. Clearing it on
// every command made the model re-read the same files after each verification.
func TestObservationReuseSurvivesReadOnlyExecution(t *testing.T) {
	read := newScriptedTool("read", "file contents")
	exec := newScriptedTool("bash", "ok")
	exec.result = Result{Text: "ok", Executes: true, Finished: true}
	streamFn, _ := scriptedStream(
		reuseCallMessage(ai.ToolCall{ID: "read-1", Name: "read", Arguments: map[string]any{"value": "a.go"}}),
		reuseCallMessage(ai.ToolCall{ID: "bash-1", Name: "bash", Arguments: map[string]any{"value": "go test ./..."}}),
		reuseCallMessage(ai.ToolCall{ID: "read-2", Name: "read", Arguments: map[string]any{"value": "a.go"}}),
		reuseAnswerMessage("done"),
	)
	loop, err := New(Config{Model: catalog.MustResolve("anthropic/claude-sonnet-4-5"), Stream: streamFn, Tools: []Tool{read, exec}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := loop.Run(context.Background(), []Message{UserMessage{Text: "investigate"}}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := len(read.invoked()); got != 1 {
		t.Fatalf("read invocations = %d, want the duplicate observation reused across a read-only execution", got)
	}
}
