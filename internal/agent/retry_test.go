package agent

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
)

// statusErr is a provider rejection with the HTTP status surface the retry
// predicate consumes.
type statusErr struct {
	status int
	retry  int
}

func (e statusErr) Error() string   { return "provider rejected the request" }
func (e statusErr) StatusCode() int { return e.status }
func (e statusErr) RetryAfter() int { return e.retry }

// retryStream fails with the given error on the first failures attempts and
// then answers. It counts every request so a test can prove the retry happened
// before any model output existed.
func retryStream(failures int, err error) (ai.StreamFn, *atomic.Int32) {
	var attempts atomic.Int32
	return func(context.Context, ai.Request) (*ai.Stream, error) {
		n := attempts.Add(1)
		if int(n) <= failures {
			return nil, err
		}
		return ai.NewCompletedStream(ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.TextContent{Text: "done"}},
			StopReason: ai.StopEndTurn,
		}), nil
	}, &attempts
}

func retryLoop(t *testing.T, stream ai.StreamFn, policy RetryPolicy, deadline time.Time) *Loop {
	t.Helper()
	loop, err := New(Config{
		Model:    catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream:   stream,
		Tools:    []Tool{newScriptedTool("read", "ok")},
		Retry:    policy,
		Deadline: deadline,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return loop
}

// A rate-limited request is retried transparently and the run completes from
// the first answer that actually arrives.
func TestLoopRetriesARateLimitedRequestWithoutRepeatingModelWork(t *testing.T) {
	stream, attempts := retryStream(2, statusErr{status: 429})
	loop := retryLoop(t, stream, RetryPolicy{Attempts: 4, Base: time.Millisecond, Max: 2 * time.Millisecond}, time.Time{})

	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "answer"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := attempts.Load(); got != 3 {
		t.Fatalf("provider attempts = %d, want 3", got)
	}
	if len(turns) != 1 || turns[0].Assistant.Text() != "done" {
		t.Fatalf("turns = %+v, want one completed answer", turns)
	}
}

// A request the provider rejects on its merits is not repeated: a 400 means the
// request itself is wrong, and retrying multiplies the failure.
func TestLoopDoesNotRetryARejectedRequest(t *testing.T) {
	stream, attempts := retryStream(3, statusErr{status: 400})
	loop := retryLoop(t, stream, RetryPolicy{Attempts: 4, Base: time.Millisecond, Max: 2 * time.Millisecond}, time.Time{})

	if _, err := loop.Run(context.Background(), []Message{UserMessage{Text: "answer"}}); err == nil {
		t.Fatal("a rejected request must surface as an error")
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("provider attempts = %d, want 1", got)
	}
}

// A backoff that would cross the run deadline is not started: the request
// reports the provider failure instead of spending the run's last seconds
// asleep. The deadline is already past when openStream starts, so the decision
// cannot race setup work before the first provider call.
func TestLoopDoesNotSleepPastTheRunDeadline(t *testing.T) {
	stream, attempts := retryStream(5, statusErr{status: 503})
	loop := retryLoop(t, stream, RetryPolicy{
		Attempts: 4,
		Base:     time.Hour,
		Max:      time.Hour,
		Budget:   2 * time.Hour,
	}, time.Now().Add(-time.Second))

	start := time.Now()
	if _, err := loop.openStream(context.Background(), ai.Request{}); err == nil {
		t.Fatal("an expired deadline must not start a backoff")
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("openStream waited %s past an expired deadline", elapsed)
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("provider attempts = %d, want 1", got)
	}
}

// A cancelled context ends the retry instead of waiting for the next backoff.
func TestLoopStopsRetryingOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	stream := func(context.Context, ai.Request) (*ai.Stream, error) {
		cancel()
		return nil, statusErr{status: 429}
	}
	loop := retryLoop(t, stream, RetryPolicy{Attempts: 3, Base: time.Hour, Max: time.Hour}, time.Time{})

	_, err := loop.Run(ctx, []Message{UserMessage{Text: "answer"}})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Run error = %v, want context.Canceled", err)
	}
}

// A rate limit must be visible while the loop waits. The UI previously saw
// only "preparing workspace" for the whole backoff, so a 429 looked like a
// stalled workspace for minutes.
func TestProviderActivityReportsRateLimitBeforeTheBackoff(t *testing.T) {
	stream, _ := retryStream(1, statusErr{status: 429, retry: 1})
	loop := retryLoop(t, stream, RetryPolicy{Attempts: 3, Base: time.Millisecond, Max: 2 * time.Millisecond}, time.Time{})
	var activities []ProviderActivity
	loop.SetProviderActivityHook(func(a ProviderActivity) { activities = append(activities, a) })

	if _, err := loop.Run(context.Background(), []Message{UserMessage{Text: "answer"}}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	var retry *ProviderActivity
	for i := range activities {
		if activities[i].Phase == ProviderRetrying {
			retry = &activities[i]
			break
		}
	}
	if retry == nil {
		t.Fatalf("activities = %+v, want a retrying phase", activities)
	}
	if retry.Status != 429 {
		t.Errorf("retry status = %d, want 429", retry.Status)
	}
	if retry.Delay <= 0 || retry.Delay > time.Second {
		t.Errorf("retry delay = %s, want the measured backoff", retry.Delay)
	}
	if retry.Attempt != 1 || retry.Attempts != 3 {
		t.Errorf("retry attempt = %d/%d, want 1/3", retry.Attempt, retry.Attempts)
	}
	foundStreaming := false
	for _, a := range activities {
		if a.Phase == ProviderStreaming {
			foundStreaming = true
		}
	}
	if !foundStreaming {
		t.Errorf("activities = %+v, want an open-stream phase", activities)
	}
}

// A non-retryable rejection is terminal immediately; the UI must not show a
// retry countdown for a request that will never be repeated.
func TestProviderActivityReportsTerminalFailure(t *testing.T) {
	stream, attempts := retryStream(1, statusErr{status: 401})
	loop := retryLoop(t, stream, RetryPolicy{Attempts: 4, Base: time.Millisecond, Max: 2 * time.Millisecond}, time.Time{})
	var last ProviderActivity
	loop.SetProviderActivityHook(func(a ProviderActivity) { last = a })

	if _, err := loop.Run(context.Background(), []Message{UserMessage{Text: "answer"}}); err == nil {
		t.Fatal("a 401 must surface as an error")
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("provider attempts = %d, want 1", got)
	}
	if last.Phase != ProviderFailed || last.Status != 401 || last.Attempt != 1 {
		t.Fatalf("last activity = %+v, want failed 401 on attempt 1", last)
	}
}

// A model that accepts only tool_choice "auto" rejects the pinned capability
// or prose mode with HTTP 400. The loop must drop the transport hint, keep the
// narrowed surface, and retry without losing the turn; later requests must not
// repeat the rejected shape.
func TestLoopDowngradesAnUnsupportedToolChoice(t *testing.T) {
	var requests []ai.Request
	stream := func(_ context.Context, req ai.Request) (*ai.Stream, error) {
		requests = append(requests, req)
		if len(requests) == 1 {
			return nil, toolChoiceStatusError{}
		}
		return ai.NewCompletedStream(ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.TextContent{Text: "done"}},
			StopReason: ai.StopEndTurn,
		}), nil
	}
	loop := retryLoop(t, stream, RetryPolicy{Attempts: 2}, time.Time{})
	specs := []ai.ToolSpec{{Name: "read"}, {Name: "ls"}}
	_, err := loop.openStream(context.Background(), ai.Request{
		Tools:      specs,
		ToolChoice: ai.ToolChoice{Type: "tool", ToolName: "read"},
	})
	if err != nil {
		t.Fatalf("openStream: %v", err)
	}
	if len(requests) != 2 {
		t.Fatalf("requests = %d, want the rejected request and one retry", len(requests))
	}
	if requests[1].ToolChoice != (ai.ToolChoice{}) {
		t.Fatalf("retry tool choice = %+v, want omitted", requests[1].ToolChoice)
	}
	if len(requests[1].Tools) != 1 || requests[1].Tools[0].Name != "read" {
		t.Fatalf("retry tools = %+v, want only the pinned capability", requests[1].Tools)
	}
	if !loop.toolChoiceAutoOnly.Load() {
		t.Fatal("the rejection was not latched for later requests")
	}

	// The latch applies before the transport: a prose-only request must not
	// send the unsupported "none" value at all.
	before := len(requests)
	if _, err := loop.openStream(context.Background(), ai.Request{
		Tools:      specs,
		ToolChoice: ai.ToolChoiceNone,
	}); err != nil {
		t.Fatalf("second openStream: %v", err)
	}
	if len(requests) != before+1 {
		t.Fatalf("latch did not suppress the rejected shape")
	}
	last := requests[len(requests)-1]
	if last.ToolChoice != (ai.ToolChoice{}) || len(last.Tools) != 0 {
		t.Fatalf("prose request = choice %+v tools %d, want omitted choice and no tools", last.ToolChoice, len(last.Tools))
	}
}

type toolChoiceStatusError struct{}

func (toolChoiceStatusError) Error() string {
	return `ai: provider returned HTTP 400: only "auto" is supported for tool_choice; none, required, and named function choices are not currently supported`
}
func (toolChoiceStatusError) StatusCode() int { return 400 }

// A catalog disable token can be rejected by the upstream model even though
// the ladder and the token are advertised. The loop must omit the field and
// retry rather than block the answer turn.
func TestLoopDowngradesAnUnsupportedReasoningEffort(t *testing.T) {
	var requests []ai.Request
	stream := func(_ context.Context, req ai.Request) (*ai.Stream, error) {
		requests = append(requests, req)
		if len(requests) == 1 {
			return nil, reasoningStatusError{}
		}
		return ai.NewCompletedStream(ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.TextContent{Text: "done"}},
			StopReason: ai.StopEndTurn,
		}), nil
	}
	loop := retryLoop(t, stream, RetryPolicy{Attempts: 2}, time.Time{})
	_, err := loop.openStream(context.Background(), ai.Request{
		Reasoning:       true,
		ReasoningEffort: "none",
	})
	if err != nil {
		t.Fatalf("openStream: %v", err)
	}
	if len(requests) != 2 {
		t.Fatalf("requests = %d, want the rejected request and one retry", len(requests))
	}
	if requests[1].Reasoning || requests[1].ReasoningEffort != "" {
		t.Fatalf("retry reasoning = %v/%q, want omitted", requests[1].Reasoning, requests[1].ReasoningEffort)
	}
	if !loop.reasoningAutoOnly.Load() {
		t.Fatal("the rejection was not latched for later requests")
	}
}

type reasoningStatusError struct{}

func (reasoningStatusError) Error() string {
	return `ai: provider returned HTTP 400: reasoning_effort 'none' is not supported for model; supported values: [minimal, low, medium, high]`
}
func (reasoningStatusError) StatusCode() int { return 400 }
