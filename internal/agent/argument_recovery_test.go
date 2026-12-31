package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
)

// A streamed tool call with incomplete argument JSON must not execute, and a
// single bounded recovery must be able to replace it with a complete call.
func TestIncompleteToolArgumentsRecoverWithoutExecutingThePartialCall(t *testing.T) {
	tool := newScriptedTool("write", "wrote")
	var (
		mu       sync.Mutex
		requests []ai.Request
		attempt  int
	)
	streamFn := func(ctx context.Context, req ai.Request) (*ai.Stream, error) {
		mu.Lock()
		requests = append(requests, req)
		position := attempt
		attempt++
		mu.Unlock()
		switch position {
		case 0:
			return ai.NewFailedStream(ai.AssistantMessage{
				Content: []ai.ContentBlock{ai.ToolCall{ID: "partial", Name: "write"}},
			}, &ai.ToolCallArgumentError{Tool: "write", Incomplete: true, OutputLimit: true}), nil
		case 1:
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content: []ai.ContentBlock{ai.ToolCall{
					ID: "call-1", Name: "write", Arguments: map[string]any{"value": "complete"},
				}},
				StopReason: ai.StopToolUse,
			}), nil
		default:
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content:    []ai.ContentBlock{ai.TextContent{Text: "finished"}},
				StopReason: ai.StopEndTurn,
			}), nil
		}
	}
	loop, err := New(Config{
		Model:                       catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream:                      streamFn,
		Tools:                       []Tool{tool},
		MaxTurns:                    5,
		ToolArgumentRecoveryRequest: "recover with complete arguments",
	})
	if err != nil {
		t.Fatal(err)
	}
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "write the page"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := len(tool.invoked()); got != 1 {
		t.Fatalf("tool invocations = %d, want only the complete call", got)
	}
	if got := tool.invoked()[0]["value"]; got != "complete" {
		t.Fatalf("executed arguments = %v, want the complete call", got)
	}
	if len(turns) != 2 {
		t.Fatalf("turns = %d, want the recovered tool turn and the answer", len(turns))
	}
	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 3 {
		t.Fatalf("provider requests = %d, want 3", len(requests))
	}
	if !requestContainsRuntimeText(requests[1], "recover with complete arguments") {
		t.Fatal("the recovery request did not carry the argument directive")
	}
}

// An output-limit truncation gets the split directive and a bounded second
// attempt; the recovery request is marked as a protocol retry so the control
// plane does not charge a turn or close the surface while correcting it.
func TestOutputLimitRecoveryUsesSplitDirectiveAndProtocolRetry(t *testing.T) {
	tool := newScriptedTool("write", "wrote")
	var (
		mu       sync.Mutex
		requests []ai.Request
		retries  []bool
		attempt  int
	)
	streamFn := func(ctx context.Context, req ai.Request) (*ai.Stream, error) {
		mu.Lock()
		requests = append(requests, req)
		position := attempt
		attempt++
		mu.Unlock()
		switch position {
		case 0, 1:
			return ai.NewFailedStream(ai.AssistantMessage{
				Content: []ai.ContentBlock{ai.ToolCall{ID: "partial", Name: "write"}},
			}, &ai.ToolCallArgumentError{Tool: "write", Incomplete: true, OutputLimit: true}), nil
		case 2:
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content: []ai.ContentBlock{ai.ToolCall{
					ID: "call-2", Name: "write", Arguments: map[string]any{"value": "small"},
				}},
				StopReason: ai.StopToolUse,
			}), nil
		default:
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content:    []ai.ContentBlock{ai.TextContent{Text: "finished"}},
				StopReason: ai.StopEndTurn,
			}), nil
		}
	}
	loop, err := New(Config{
		Model:                          catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream:                         streamFn,
		Tools:                          []Tool{tool},
		MaxTurns:                       5,
		ToolArgumentRecoveryRequest:    "generic recovery",
		ToolArgumentOutputLimitRequest: "split the write into a skeleton and edits",
		Project: func(req ProjectionRequest) ProjectionResult {
			retries = append(retries, req.ProtocolRetry)
			return ProjectionResult{}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "write the page"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(turns) != 2 || len(tool.invoked()) != 1 {
		t.Fatalf("turns=%d invocations=%d, want one recovered write and the answer", len(turns), len(tool.invoked()))
	}
	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 4 {
		t.Fatalf("provider requests = %d, want initial + two retries + final answer", len(requests))
	}
	for i := 1; i <= 2; i++ {
		if !requestContainsRuntimeText(requests[i], "split the write into a skeleton and edits") {
			t.Fatalf("request %d missing split directive", i)
		}
	}
	if len(retries) != 4 || retries[0] || !retries[1] || !retries[2] || retries[3] {
		t.Fatalf("protocol retry flags = %v, want [false true true false]", retries)
	}

	// The third truncation is bounded: malformed or oversized payloads cannot
	// spend unlimited requests.
	always := func(ctx context.Context, req ai.Request) (*ai.Stream, error) {
		return ai.NewFailedStream(ai.AssistantMessage{
			Content: []ai.ContentBlock{ai.ToolCall{ID: "partial", Name: "write"}},
		}, &ai.ToolCallArgumentError{Tool: "write", Incomplete: true, OutputLimit: true}), nil
	}
	bounded, err := New(Config{
		Model:                          catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream:                         always,
		Tools:                          []Tool{tool},
		MaxTurns:                       8,
		ToolArgumentOutputLimitRequest: "split the write",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bounded.Run(context.Background(), []Message{UserMessage{Text: "write"}}); !errors.Is(err, ErrToolCallIncomplete) {
		t.Fatalf("err = %v, want ErrToolCallIncomplete after the bounded retries", err)
	}
	if got := len(tool.invoked()); got != 1 {
		t.Fatalf("tool invocations = %d after bounded failure, want no new execution", got)
	}
}

// The post-failure cap is scoped to one model/session/task state. A new
// task, an explicit reset, a model switch, and a session change all clear it
// so a later healthy model or fresh conversation is not penalized.
func TestToolArgumentGuardResetsOnModelSessionAndTaskChange(t *testing.T) {
	loop, err := New(Config{
		Model:                     ai.Model{ID: "m", Provider: "p"},
		Stream:                    func(context.Context, ai.Request) (*ai.Stream, error) { return nil, errors.New("unused") },
		ToolArgumentRecoveryLimit: 512,
	})
	if err != nil {
		t.Fatal(err)
	}
	failure := &ai.ToolCallArgumentError{Tool: "write", Incomplete: true}
	check := func(name string, taskID string, want int) {
		t.Helper()
		if got := loop.activeToolArgumentGuard(taskID); got != want {
			t.Fatalf("%s: guard = %d, want %d", name, got, want)
		}
	}
	loop.armToolArgumentGuard(failure, "task-a")
	check("armed", "task-a", 512)
	check("new task", "task-b", 0)
	loop.armToolArgumentGuard(failure, "task-a")
	loop.ResetToolArgumentGuard()
	check("explicit reset", "task-a", 0)
	loop.armToolArgumentGuard(failure, "task-a")
	loop.SetModel(ai.Model{ID: "larger", Provider: "p", MaxOutputTokens: 32768})
	check("model switch", "task-a", 0)
	loop.armToolArgumentGuard(failure, "task-a")
	loop.SetSessionID("session-2")
	check("session switch", "task-a", 0)
}

// After a first incomplete write, a user `continue` reuses the same loop and
// same task. The harness must arm a byte cap: a repeated oversized write is
// cancelled at the cap instead of burning another output ceiling, and the
// bounded retries stop. A subsequent small complete write under the cap still
// succeeds, so the guard downgrades the approach rather than deadlocking work.
func TestContinueAfterIncompleteWriteEnforcesArgumentCap(t *testing.T) {
	const limit = 1024
	tool := newScriptedTool("write", "wrote")
	var (
		mu         sync.Mutex
		mode       = "incomplete"
		smallCalls atomic.Int64
		hugeCalls  atomic.Int64
		smallStep  atomic.Int64
	)
	setMode := func(next string) {
		mu.Lock()
		mode = next
		mu.Unlock()
		smallCalls.Store(0)
		hugeCalls.Store(0)
		smallStep.Store(0)
	}
	getMode := func() string {
		mu.Lock()
		defer mu.Unlock()
		return mode
	}
	writeEvent := func(w http.ResponseWriter, payload any) {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal SSE payload: %v", err)
		}
		_, _ = fmt.Fprintf(w, "data: %s\n\n", raw)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		switch getMode() {
		case "huge":
			hugeCalls.Add(1)
			writeEvent(w, map[string]any{"choices": []any{map[string]any{
				"index": 0,
				"delta": map[string]any{"tool_calls": []any{map[string]any{
					"index": 0, "id": "call-huge", "type": "function",
					"function": map[string]any{"name": "write", "arguments": `{"path":"game.js","content":"`},
				}}},
			}}})
			for i := 0; i < 32; i++ {
				writeEvent(w, map[string]any{"choices": []any{map[string]any{
					"index": 0,
					"delta": map[string]any{"tool_calls": []any{map[string]any{
						"index": 0, "function": map[string]any{"arguments": strings.Repeat("x", 512)},
					}}},
				}}})
			}
			writeEvent(w, map[string]any{"choices": []any{map[string]any{
				"index": 0, "delta": map[string]any{}, "finish_reason": "tool_calls",
			}}})
			_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		case "small":
			smallCalls.Add(1)
			if smallStep.Add(1) == 1 {
				writeEvent(w, map[string]any{"choices": []any{map[string]any{
					"index": 0,
					"delta": map[string]any{"tool_calls": []any{map[string]any{
						"index": 0, "id": "call-small", "type": "function",
						"function": map[string]any{
							"name":      "write",
							"arguments": `{"path":"game.js","content":"ok"}`,
						},
					}}},
					"finish_reason": "tool_calls",
				}}})
			} else {
				writeEvent(w, map[string]any{"choices": []any{map[string]any{
					"index": 0, "delta": map[string]any{"content": "done"},
					"finish_reason": "stop",
				}}})
			}
			_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		}
	}))
	defer server.Close()

	provider := ai.NewOpenAIProvider("sk-test")
	provider.BaseURL = server.URL
	provider.Client = &http.Client{Timeout: 5 * time.Second}
	streamFn := func(ctx context.Context, req ai.Request) (*ai.Stream, error) {
		switch getMode() {
		case "incomplete":
			return ai.NewFailedStream(ai.AssistantMessage{
				Content: []ai.ContentBlock{ai.ToolCall{ID: "partial", Name: "write"}},
			}, &ai.ToolCallArgumentError{
				Tool: "write", Incomplete: true, ArgumentBytes: 12000,
			}), nil
		default:
			return provider.Stream(ctx, req)
		}
	}
	loop, err := New(Config{
		Model:                          catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream:                         streamFn,
		Tools:                          []Tool{tool},
		MaxTurns:                       8,
		ToolArgumentRecoveryLimit:      limit,
		ToolArgumentRecoveryRequest:    "recover with complete arguments",
		ToolArgumentOutputLimitRequest: "split the payload",
		ToolArgumentLimitRequest:       "stay at or below {{limit}} bytes",
	})
	if err != nil {
		t.Fatal(err)
	}

	// First run: the model emits an oversized incomplete write repeatedly.
	setMode("incomplete")
	_, err = loop.Run(context.Background(), []Message{UserMessage{Text: "write the game"}})
	if !errors.Is(err, ErrToolCallIncomplete) {
		t.Fatalf("first run err = %v, want %v", err, ErrToolCallIncomplete)
	}
	if got := len(tool.invoked()); got != 0 {
		t.Fatalf("incomplete write executed %d times", got)
	}

	// User continuation: the same oversized write is now cancelled at the
	// hard cap, not left to truncate again at the model's full output limit.
	setMode("huge")
	_, err = loop.Run(context.Background(), []Message{UserMessage{Text: "continue"}})
	if !errors.Is(err, ErrToolCallIncomplete) {
		t.Fatalf("continued run err = %v, want %v", err, ErrToolCallIncomplete)
	}
	if got := hugeCalls.Load(); got != 3 {
		t.Fatalf("huge provider requests = %d, want initial attempt plus two bounded retries", got)
	}
	if !strings.Contains(err.Error(), "1024-byte recovery limit") {
		t.Fatalf("error = %v, want the enforced cap named", err)
	}
	if got := len(tool.invoked()); got != 0 {
		t.Fatalf("oversized write executed %d times", got)
	}

	// A model that respects the cap can still complete the work.
	setMode("small")
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "continue with a small skeleton"}})
	if err != nil {
		t.Fatalf("small continuation err = %v", err)
	}
	if len(turns) != 2 {
		t.Fatalf("small continuation turns = %d, want write turn plus answer", len(turns))
	}
	if got := len(tool.invoked()); got != 1 {
		t.Fatalf("small continuation invocations = %d, want 1", got)
	}
}

// Without a recovery directive the run stops in the recoverable protocol
// class, not as a failed task: the partial call never ran and any earlier
// mutation remains valid.
func TestIncompleteToolArgumentsStopAsRecoverableReview(t *testing.T) {
	tool := newScriptedTool("write", "wrote")
	streamFn := func(ctx context.Context, req ai.Request) (*ai.Stream, error) {
		return ai.NewFailedStream(ai.AssistantMessage{}, &ai.ToolCallArgumentError{
			Tool: "write", Incomplete: true,
		}), nil
	}
	loop, err := New(Config{
		Model:    catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream:   streamFn,
		Tools:    []Tool{tool},
		MaxTurns: 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "write"}})
	if !errors.Is(err, ErrToolCallIncomplete) {
		t.Fatalf("err = %v, want %v", err, ErrToolCallIncomplete)
	}
	if len(turns) != 0 {
		t.Fatalf("turns = %d, want none: the failed call is not a completed turn", len(turns))
	}
	if len(tool.invoked()) != 0 {
		t.Fatal("an incomplete call executed")
	}
	verdict, reason, _ := ClassifyRun(err, CompletionInput{}, false)
	if verdict != RunNeedsReview {
		t.Fatalf("verdict = %v, want RunNeedsReview", verdict)
	}
	if !strings.Contains(reason, "incomplete") {
		t.Fatalf("reason = %q, want the incomplete-arguments class", reason)
	}
}

// A provider that stops producing events must not hold the run forever, and a
// tool that completed before the stall must stay in the returned turns.
func TestStalledProviderStreamIsBoundedAndPreservesCompletedWork(t *testing.T) {
	tool := newScriptedTool("read", "contents")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		<-r.Context().Done()
	}))
	defer server.Close()

	provider := ai.NewOpenAIProvider("sk-test")
	provider.BaseURL = server.URL
	provider.Client = &http.Client{Timeout: 5 * time.Second}

	var (
		mu      sync.Mutex
		attempt int
	)
	streamFn := func(ctx context.Context, req ai.Request) (*ai.Stream, error) {
		mu.Lock()
		position := attempt
		attempt++
		mu.Unlock()
		if position == 0 {
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content: []ai.ContentBlock{ai.ToolCall{
					ID: "call-1", Name: "read", Arguments: map[string]any{"value": "a.go"},
				}},
				StopReason: ai.StopToolUse,
			}), nil
		}
		return provider.Stream(ctx, req)
	}
	loop, err := New(Config{
		Model:             catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream:            streamFn,
		Tools:             []Tool{tool},
		MaxTurns:          5,
		StreamIdleTimeout: 100 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	started := time.Now()
	turns, err := loop.Run(ctx, []Message{UserMessage{Text: "read"}})
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("stalled run took %s; the idle bound did not fire", elapsed)
	}
	if !errors.Is(err, ErrProviderStalled) {
		t.Fatalf("err = %v, want %v", err, ErrProviderStalled)
	}
	if len(tool.invoked()) != 1 {
		t.Fatalf("tool invocations = %d, want the completed call preserved", len(tool.invoked()))
	}
	if len(turns) != 1 {
		t.Fatalf("turns = %d, want the completed tool turn", len(turns))
	}
	verdict, _, _ := ClassifyRun(err, CompletionInput{}, false)
	if verdict != RunNeedsReview {
		t.Fatalf("verdict = %v, want RunNeedsReview", verdict)
	}
}

// A provider failure after a completed mutation must not turn the task into a
// terminal failure: the successful turn is returned, and the durable checkpoint
// can resume rather than replay the change.
func TestProviderFailureAfterMutationKeepsTheTurnAndReviews(t *testing.T) {
	tool := newScriptedTool("write", "wrote")
	tool.result = Result{Text: "wrote", Mutates: true}
	var (
		mu      sync.Mutex
		attempt int
	)
	streamFn := func(ctx context.Context, req ai.Request) (*ai.Stream, error) {
		mu.Lock()
		position := attempt
		attempt++
		mu.Unlock()
		if position == 0 {
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content: []ai.ContentBlock{ai.ToolCall{
					ID: "call-1", Name: "write", Arguments: map[string]any{"value": "x"},
				}},
				StopReason: ai.StopToolUse,
			}), nil
		}
		return nil, errors.New("connection reset")
	}
	loop, err := New(Config{
		Model:    catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream:   streamFn,
		Tools:    []Tool{tool},
		MaxTurns: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "write"}})
	if !errors.Is(err, ErrProviderRequest) {
		t.Fatalf("err = %v, want %v", err, ErrProviderRequest)
	}
	if len(turns) != 1 || len(turns[0].Results) != 1 || !turns[0].Results[0].Result.Mutates {
		t.Fatalf("turns = %+v, want the completed mutation preserved", turns)
	}
	verdict, reason, _ := ClassifyRun(err, CompletionInput{Turns: turns}, false)
	if verdict != RunNeedsReview {
		t.Fatalf("verdict = %v, want RunNeedsReview", verdict)
	}
	if !strings.Contains(reason, "connection reset") {
		t.Fatalf("reason = %q, want the transport cause", reason)
	}
}

// A mid-run turn that contains only reasoning produces no action and no
// answer. It cannot advance the run, so one bounded directive must ask for a
// concrete output instead of treating the silent turn as a clean stop.
func TestReasoningOnlyTurnRecoversWithAConcreteOutput(t *testing.T) {
	tool := newScriptedTool("read", "package main")
	thinking := ai.AssistantMessage{
		Content:    []ai.ContentBlock{ai.ThinkingContent{Thinking: "planning the whole site in detail"}},
		StopReason: ai.StopEndTurn,
	}
	var (
		mu       sync.Mutex
		requests []ai.Request
		attempt  int
	)
	streamFn := func(ctx context.Context, req ai.Request) (*ai.Stream, error) {
		mu.Lock()
		requests = append(requests, req)
		position := attempt
		attempt++
		mu.Unlock()
		switch position {
		case 0:
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content:    []ai.ContentBlock{ai.ToolCall{ID: "call-1", Name: "read", Arguments: map[string]any{"value": "a.go"}}},
				StopReason: ai.StopToolUse,
			}), nil
		case 1:
			return ai.NewCompletedStream(thinking), nil
		default:
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content:    []ai.ContentBlock{ai.TextContent{Text: "the site is ready"}},
				StopReason: ai.StopEndTurn,
			}), nil
		}
	}
	loop, err := New(Config{
		Model:                 catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream:                streamFn,
		Tools:                 []Tool{tool},
		MaxTurns:              5,
		OutputRecoveryRequest: "emit the concrete next output",
	})
	if err != nil {
		t.Fatal(err)
	}
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "build the site"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(turns) == 0 || turns[len(turns)-1].Assistant.Text() != "the site is ready" {
		t.Fatalf("turns = %+v, want the answer produced after recovery", turns)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 3 {
		t.Fatalf("requests = %d, want the tool turn, the reasoning turn, and the recovered turn", len(requests))
	}
	if !requestContainsRuntimeText(requests[2], "emit the concrete next output") {
		t.Fatalf("the recovery request did not carry the directive: %+v", requests[2].Messages)
	}
}

// Without a recovery directive the same turn must still be a truthful,
// recoverable lifecycle stop rather than a silent end with no result.
func TestReasoningOnlyTurnWithoutDirectiveStopsRecoverably(t *testing.T) {
	tool := newScriptedTool("read", "package main")
	var attempt int
	streamFn := func(ctx context.Context, req ai.Request) (*ai.Stream, error) {
		position := attempt
		attempt++
		if position == 0 {
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content:    []ai.ContentBlock{ai.ToolCall{ID: "call-1", Name: "read", Arguments: map[string]any{"value": "a.go"}}},
				StopReason: ai.StopToolUse,
			}), nil
		}
		return ai.NewCompletedStream(ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.ThinkingContent{Thinking: "still planning"}},
			StopReason: ai.StopEndTurn,
		}), nil
	}
	loop, err := New(Config{
		Model:    catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream:   streamFn,
		Tools:    []Tool{tool},
		MaxTurns: 5,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = loop.Run(context.Background(), []Message{UserMessage{Text: "build the site"}})
	if !errors.Is(err, ErrNoModelOutput) {
		t.Fatalf("err = %v, want %v", err, ErrNoModelOutput)
	}
}

// A turn cut off at the completion ceiling produced no action and no text.
// Retrying at the same budget truncates identically, so the one recovery must
// raise the ceiling to the model's own output ceiling and ask for the action.
func TestTruncatedTurnRaisesTheBudgetAndRecovers(t *testing.T) {
	tool := newScriptedTool("write", "wrote")
	model := catalog.MustResolve("anthropic/claude-sonnet-4-5")
	var (
		mu       sync.Mutex
		requests []ai.Request
		attempt  int
	)
	streamFn := func(ctx context.Context, req ai.Request) (*ai.Stream, error) {
		mu.Lock()
		requests = append(requests, req)
		position := attempt
		attempt++
		mu.Unlock()
		switch position {
		case 0:
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content:    []ai.ContentBlock{ai.ThinkingContent{Thinking: "planning the whole site"}},
				StopReason: ai.StopMaxTokens,
			}), nil
		case 1:
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content:    []ai.ContentBlock{ai.ToolCall{ID: "call-1", Name: "write", Arguments: map[string]any{"value": "styles.css"}}},
				StopReason: ai.StopToolUse,
			}), nil
		default:
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content:    []ai.ContentBlock{ai.TextContent{Text: "the site is ready"}},
				StopReason: ai.StopEndTurn,
			}), nil
		}
	}
	loop, err := New(Config{
		Model:                 model,
		Stream:                streamFn,
		Tools:                 []Tool{tool},
		MaxTurns:              5,
		MaxTokens:             1024,
		OutputRecoveryRequest: "emit the concrete next output",
	})
	if err != nil {
		t.Fatal(err)
	}
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "build the site"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(turns) == 0 || turns[len(turns)-1].Assistant.Text() != "the site is ready" {
		t.Fatalf("turns = %+v, want the answer produced after recovery", turns)
	}
	if got := len(tool.invoked()); got != 1 {
		t.Fatalf("tool invocations = %d, want the recovered call", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 3 {
		t.Fatalf("requests = %d, want the truncated turn, the recovery, and the answer", len(requests))
	}
	if requests[0].MaxTokens != 1024 {
		t.Fatalf("first request budget = %d, want the configured 1024", requests[0].MaxTokens)
	}
	if requests[1].MaxTokens != model.MaxOutputTokens {
		t.Fatalf("recovery budget = %d, want the model ceiling %d", requests[1].MaxTokens, model.MaxOutputTokens)
	}
	if !requestContainsRuntimeText(requests[1], "emit the concrete next output") {
		t.Fatal("the recovery request did not carry the directive")
	}
}

// Without a recovery directive a truncated turn is still a truthful budget
// stop, distinct from a model that produced nothing at all.
func TestTruncatedTurnWithoutDirectiveIsOutputTruncated(t *testing.T) {
	model := catalog.MustResolve("anthropic/claude-sonnet-4-5")
	streamFn := func(ctx context.Context, req ai.Request) (*ai.Stream, error) {
		return ai.NewCompletedStream(ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.ThinkingContent{Thinking: "still planning"}},
			StopReason: ai.StopMaxTokens,
		}), nil
	}
	loop, err := New(Config{
		Model:     model,
		Stream:    streamFn,
		Tools:     []Tool{newScriptedTool("read", "package main")},
		MaxTurns:  5,
		MaxTokens: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "build the site"}})
	if !errors.Is(err, ErrOutputTruncated) {
		t.Fatalf("err = %v, want %v", err, ErrOutputTruncated)
	}
	verdict, reason, _ := ClassifyRun(err, CompletionInput{Turns: turns}, false)
	if verdict != RunNeedsReview {
		t.Fatalf("verdict = %s, want review", verdict)
	}
	if !strings.Contains(reason, "OUTPUT_TRUNCATED") {
		t.Fatalf("reason = %q, want the truncation class", reason)
	}
}

// The recovery is bounded: a second truncation at the model ceiling is a
// truthful stop, not another identical request.
func TestTruncatedTurnStaysBoundedAfterRecovery(t *testing.T) {
	model := catalog.MustResolve("anthropic/claude-sonnet-4-5")
	var (
		mu       sync.Mutex
		requests []ai.Request
	)
	streamFn := func(ctx context.Context, req ai.Request) (*ai.Stream, error) {
		mu.Lock()
		requests = append(requests, req)
		mu.Unlock()
		return ai.NewCompletedStream(ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.ThinkingContent{Thinking: "still planning"}},
			StopReason: ai.StopMaxTokens,
		}), nil
	}
	loop, err := New(Config{
		Model:                 model,
		Stream:                streamFn,
		Tools:                 []Tool{newScriptedTool("read", "package main")},
		MaxTurns:              5,
		MaxTokens:             1024,
		OutputRecoveryRequest: "emit the concrete next output",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = loop.Run(context.Background(), []Message{UserMessage{Text: "build the site"}})
	if !errors.Is(err, ErrOutputTruncated) {
		t.Fatalf("err = %v, want %v", err, ErrOutputTruncated)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 2 {
		t.Fatalf("requests = %d, want the truncated turn and exactly one recovery", len(requests))
	}
	if requests[1].MaxTokens != model.MaxOutputTokens {
		t.Fatalf("recovery budget = %d, want the model ceiling %d", requests[1].MaxTokens, model.MaxOutputTokens)
	}
}

// A visible answer cut off at the completion ceiling is partial, not final.
// Publishing it would turn a transport truncation into a false missing-
// evidence review. One recovery raises the budget and asks for the complete
// answer; the partial prose is never left as the answer.
func TestTruncatedVisibleAnswerRecoversInsteadOfPublishingPartial(t *testing.T) {
	model := catalog.MustResolve("anthropic/claude-sonnet-4-5")
	partial := "The pipeline starts at Run and continues through"
	complete := "The pipeline starts at Run and ends in UpdateList."
	var (
		mu       sync.Mutex
		requests []ai.Request
		attempt  int
	)
	streamFn := func(ctx context.Context, req ai.Request) (*ai.Stream, error) {
		mu.Lock()
		requests = append(requests, req)
		position := attempt
		attempt++
		mu.Unlock()
		if position == 0 {
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content:    []ai.ContentBlock{ai.TextContent{Text: partial}},
				StopReason: ai.StopMaxTokens,
			}), nil
		}
		return ai.NewCompletedStream(ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.TextContent{Text: complete}},
			StopReason: ai.StopEndTurn,
		}), nil
	}
	loop, err := New(Config{
		Model:                 model,
		Stream:                streamFn,
		Tools:                 []Tool{newScriptedTool("read", "package main")},
		MaxTurns:              5,
		MaxTokens:             1024,
		OutputRecoveryRequest: "emit the complete output",
	})
	if err != nil {
		t.Fatal(err)
	}
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "explain the pipeline"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	last := turns[len(turns)-1]
	if last.Assistant.Text() != complete {
		t.Fatalf("answer = %q, want the complete recovered answer", last.Assistant.Text())
	}
	for _, turn := range turns {
		if turn.Assistant.Text() == partial && turn.Answer != AnswerNarration {
			t.Fatalf("partial answer disposition = %s, want narration", turn.Answer)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 2 {
		t.Fatalf("requests = %d, want the truncated turn and one recovery", len(requests))
	}
	if requests[1].MaxTokens != model.MaxOutputTokens {
		t.Fatalf("recovery budget = %d, want the model ceiling %d", requests[1].MaxTokens, model.MaxOutputTokens)
	}
}

// A second mid-answer truncation at the raised ceiling is a truthful budget
// stop, not a published partial answer.
func TestVisibleTruncationStaysBoundedAsOutputTruncated(t *testing.T) {
	model := catalog.MustResolve("anthropic/claude-sonnet-4-5")
	partial := "The pipeline starts at Run and continues"
	streamFn := func(ctx context.Context, req ai.Request) (*ai.Stream, error) {
		return ai.NewCompletedStream(ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.TextContent{Text: partial}},
			StopReason: ai.StopMaxTokens,
		}), nil
	}
	loop, err := New(Config{
		Model:                 model,
		Stream:                streamFn,
		Tools:                 []Tool{newScriptedTool("read", "package main")},
		MaxTurns:              5,
		MaxTokens:             1024,
		OutputRecoveryRequest: "emit the complete output",
	})
	if err != nil {
		t.Fatal(err)
	}
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "explain the pipeline"}})
	if !errors.Is(err, ErrOutputTruncated) {
		t.Fatalf("err = %v, want %v", err, ErrOutputTruncated)
	}
	for _, turn := range turns {
		if turn.Assistant.Text() == partial && turn.Answer != AnswerNarration {
			t.Fatalf("partial answer disposition = %s, want narration", turn.Answer)
		}
	}
}

// A zero completion budget means "provider decides from the model ceiling".
// The loop must not substitute a flat default: a reasoning model can spend it
// on hidden reasoning and stop before any action.
func TestZeroMaxTokensIsNotReplacedByAFlatDefault(t *testing.T) {
	model := catalog.MustResolve("anthropic/claude-sonnet-4-5")
	var (
		mu       sync.Mutex
		requests []ai.Request
	)
	streamFn := func(ctx context.Context, req ai.Request) (*ai.Stream, error) {
		mu.Lock()
		requests = append(requests, req)
		mu.Unlock()
		return ai.NewCompletedStream(ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.TextContent{Text: "done"}},
			StopReason: ai.StopEndTurn,
		}), nil
	}
	loop, err := New(Config{
		Model:    model,
		Stream:   streamFn,
		Tools:    []Tool{newScriptedTool("read", "package main")},
		MaxTurns: 5,
	})
	if err != nil {
		t.Fatal(err)
	}
	if loop.cfg.MaxTokens != 0 {
		t.Fatalf("configured budget = %d, want 0 (model ceiling)", loop.cfg.MaxTokens)
	}
	if _, err := loop.Run(context.Background(), []Message{UserMessage{Text: "build the site"}}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 1 || requests[0].MaxTokens != 0 {
		t.Fatalf("request budget = %d, want 0 so the provider resolves the model ceiling", requests[0].MaxTokens)
	}
}

// A first incomplete call must not arm a cap below ordinary source-file writes.
// The default floor covers a complete retry over 8 KiB, and a failure that was
// already larger than the floor arms twice its observed size; otherwise the
// retry is cancelled and the task stops in TOOL_CALL_INCOMPLETE.
func TestDefaultArgumentRecoveryLimitAllowsLargeWriteRetry(t *testing.T) {
	for _, tc := range []struct {
		name      string
		size      int
		failBytes int
	}{
		{name: "above old 8 KiB cap", size: 12 * 1024, failBytes: 12 * 1024},
		{name: "above default floor", size: 80 * 1024, failBytes: 80 * 1024},
	} {
		t.Run(tc.name, func(t *testing.T) {
			content := strings.Repeat("x", tc.size)
			argsRaw, err := json.Marshal(map[string]any{"path": "js/game.js", "content": content})
			if err != nil {
				t.Fatalf("marshal tool arguments: %v", err)
			}
			args := string(argsRaw)
			const chunkSize = 4 * 1024
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				writeEvent := func(payload any) {
					raw, err := json.Marshal(payload)
					if err != nil {
						t.Errorf("marshal SSE payload: %v", err)
						return
					}
					_, _ = fmt.Fprintf(w, "data: %s\n\n", raw)
					if flusher, ok := w.(http.Flusher); ok {
						flusher.Flush()
					}
				}
				end := chunkSize
				if end > len(args) {
					end = len(args)
				}
				writeEvent(map[string]any{"choices": []any{map[string]any{
					"index": 0,
					"delta": map[string]any{"tool_calls": []any{map[string]any{
						"index": 0, "id": "call-large", "type": "function",
						"function": map[string]any{"name": "write", "arguments": args[:end]},
					}}},
				}}})
				for off := end; off < len(args); off += chunkSize {
					next := off + chunkSize
					if next > len(args) {
						next = len(args)
					}
					writeEvent(map[string]any{"choices": []any{map[string]any{
						"index": 0,
						"delta": map[string]any{"tool_calls": []any{map[string]any{
							"index":    0,
							"function": map[string]any{"arguments": args[off:next]},
						}}},
					}}})
				}
				writeEvent(map[string]any{"choices": []any{map[string]any{
					"index": 0, "delta": map[string]any{}, "finish_reason": "tool_calls",
				}}})
				_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
			}))
			defer server.Close()

			provider := ai.NewOpenAIProvider("sk-test")
			provider.BaseURL = server.URL
			provider.Client = &http.Client{Timeout: 5 * time.Second}
			tool := newScriptedTool("write", "wrote")
			var (
				mu       sync.Mutex
				attempts int
			)
			streamFn := func(ctx context.Context, req ai.Request) (*ai.Stream, error) {
				mu.Lock()
				position := attempts
				attempts++
				mu.Unlock()
				switch position {
				case 0:
					return ai.NewFailedStream(ai.AssistantMessage{
						Content: []ai.ContentBlock{ai.ToolCall{ID: "partial", Name: "write"}},
					}, &ai.ToolCallArgumentError{
						Tool: "write", Incomplete: true, ArgumentBytes: tc.failBytes,
					}), nil
				case 1:
					return provider.Stream(ctx, req)
				default:
					return ai.NewCompletedStream(ai.AssistantMessage{
						Content:    []ai.ContentBlock{ai.TextContent{Text: "done"}},
						StopReason: ai.StopEndTurn,
					}), nil
				}
			}
			loop, err := New(Config{
				Model:                       catalog.MustResolve("anthropic/claude-sonnet-4-5"),
				Stream:                      streamFn,
				Tools:                       []Tool{tool},
				MaxTurns:                    5,
				ToolArgumentRecoveryRequest: "recover with complete arguments",
			})
			if err != nil {
				t.Fatal(err)
			}
			turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "write the game file"}})
			if err != nil {
				t.Fatalf("Run: %v, want the large complete retry to execute", err)
			}
			if len(turns) != 2 {
				t.Fatalf("turns = %d, want the write turn and the answer", len(turns))
			}
			invoked := tool.invoked()
			if len(invoked) != 1 {
				t.Fatalf("tool invocations = %d, want one complete large write", len(invoked))
			}
			if got, _ := invoked[0]["content"].(string); got != content {
				t.Fatalf("write content length = %d, want %d", len(got), len(content))
			}
		})
	}
}

// The guard the default floor arms must stay above the payload that already
// failed: non-output-limit incomplete calls scale it, output-limit truncation
// keeps the floor to force a split, and an explicit limit is never overridden.
func TestArgumentGuardDefaultScalesWithObservedFailure(t *testing.T) {
	stream := func(context.Context, ai.Request) (*ai.Stream, error) {
		return nil, errors.New("unused")
	}
	loop, err := New(Config{Model: ai.Model{ID: "m", Provider: "p"}, Stream: stream})
	if err != nil {
		t.Fatal(err)
	}
	failure := &ai.ToolCallArgumentError{Tool: "write", Incomplete: true, ArgumentBytes: 100 * 1024}
	loop.armToolArgumentGuard(failure, "task-a")
	if got, want := loop.activeToolArgumentGuard("task-a"), 200*1024; got != want {
		t.Fatalf("guard after a large incomplete call = %d, want %d", got, want)
	}

	loop.ResetToolArgumentGuard()
	outputLimited := &ai.ToolCallArgumentError{
		Tool: "write", Incomplete: true, OutputLimit: true, ArgumentBytes: 100 * 1024,
	}
	loop.armToolArgumentGuard(outputLimited, "task-a")
	if got := loop.activeToolArgumentGuard("task-a"); got != DefaultToolArgumentRecoveryLimit {
		t.Fatalf("guard after an output-limit truncation = %d, want the %d floor", got, DefaultToolArgumentRecoveryLimit)
	}

	explicit, err := New(Config{
		Model:                     ai.Model{ID: "m", Provider: "p"},
		Stream:                    stream,
		ToolArgumentRecoveryLimit: 2048,
	})
	if err != nil {
		t.Fatal(err)
	}
	explicit.armToolArgumentGuard(failure, "task-a")
	if got := explicit.activeToolArgumentGuard("task-a"); got != 2048 {
		t.Fatalf("explicit guard = %d, want 2048 honored verbatim", got)
	}
}

func requestContainsRuntimeText(req ai.Request, want string) bool {
	for _, msg := range req.Messages {
		state, ok := msg.(ai.RuntimeStateMessage)
		if ok && strings.Contains(state.Text, want) {
			return true
		}
	}
	return false
}
