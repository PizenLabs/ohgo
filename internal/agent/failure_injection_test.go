package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
)

// dialTimeoutErr is a net.Error timeout with the dial wording a real failed
// connection produces, without requiring a live socket.
type dialTimeoutErr struct{}

func (dialTimeoutErr) Error() string   { return "dial tcp 10.0.0.1:443: i/o timeout" }
func (dialTimeoutErr) Timeout() bool   { return true }
func (dialTimeoutErr) Temporary() bool { return true }

// providerHTTPErr carries the provider's status and wording so classification
// sees the same cause a real request reports.
type providerHTTPErr struct {
	status  int
	retry   int
	message string
}

func (e providerHTTPErr) Error() string {
	return fmt.Sprintf("ai: provider returned HTTP %d: %s", e.status, e.message)
}
func (e providerHTTPErr) StatusCode() int { return e.status }
func (e providerHTTPErr) RetryAfter() int { return e.retry }

func alwaysFailStream(err error) (ai.StreamFn, *atomic.Int32) {
	var attempts atomic.Int32
	return func(context.Context, ai.Request) (*ai.Stream, error) {
		attempts.Add(1)
		return nil, err
	}, &attempts
}

// A provider 429 is retried with backoff and, once the bounded retry budget is
// exhausted, classified as FAILED_INFRASTRUCTURE before any task work exists.
// The run produces no turn, so the task state is untouched rather than failed.
func TestProvider429RetriesWithBackoffThenClassifiesInfrastructure(t *testing.T) {
	stream, attempts := alwaysFailStream(providerHTTPErr{status: 429, retry: 1, message: "rate_limit_error"})
	loop := retryLoop(t, stream, RetryPolicy{
		Attempts: 3, Base: time.Millisecond, Max: 2 * time.Millisecond, Budget: time.Second,
	}, time.Time{})

	var activities []ProviderActivity
	loop.SetProviderActivityHook(func(a ProviderActivity) { activities = append(activities, a) })

	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "explain this"}})
	if !errors.Is(err, ErrProviderRequest) {
		t.Fatalf("Run error = %v, want ErrProviderRequest", err)
	}
	if got := attempts.Load(); got != 3 {
		t.Fatalf("provider attempts = %d, want 3", got)
	}
	if len(turns) != 0 {
		t.Fatalf("turns = %d, want none: a 429 is not model output", len(turns))
	}
	retries := 0
	for _, activity := range activities {
		if activity.Phase == ProviderRetrying {
			retries++
			if activity.Status != 429 || activity.Delay <= 0 {
				t.Fatalf("retry activity = %+v, want status 429 with a backoff delay", activity)
			}
		}
	}
	if retries != 2 {
		t.Fatalf("retry transitions = %d, want 2", retries)
	}
	verdict, reason, _ := ClassifyRun(err, CompletionInput{}, false)
	if verdict != RunFailedInfrastructure {
		t.Fatalf("verdict = %v, want RunFailedInfrastructure", verdict)
	}
	if !strings.Contains(reason, "429") {
		t.Fatalf("reason = %q, want the provider cause", reason)
	}
	if mutated, _ := CompletionEvidence(turns, true); mutated {
		t.Fatal("an infrastructure failure reported a repository mutation")
	}
}

// A dial timeout is transient and retried, then still classified as an
// infrastructure failure with the transport cause preserved.
func TestDialTimeoutRetriesThenClassifiesInfrastructure(t *testing.T) {
	stream, attempts := alwaysFailStream(dialTimeoutErr{})
	loop := retryLoop(t, stream, RetryPolicy{
		Attempts: 3, Base: time.Millisecond, Max: 2 * time.Millisecond, Budget: time.Second,
	}, time.Time{})

	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "explain this"}})
	if !errors.Is(err, ErrProviderRequest) {
		t.Fatalf("Run error = %v, want ErrProviderRequest", err)
	}
	if got := attempts.Load(); got != 3 {
		t.Fatalf("provider attempts = %d, want the retry budget", got)
	}
	if len(turns) != 0 {
		t.Fatalf("turns = %d, want none", len(turns))
	}
	verdict, reason, _ := ClassifyRun(err, CompletionInput{}, false)
	if verdict != RunFailedInfrastructure {
		t.Fatalf("verdict = %v, want RunFailedInfrastructure", verdict)
	}
	if !strings.Contains(reason, "i/o timeout") {
		t.Fatalf("reason = %q, want the dial timeout cause", reason)
	}
}

// A credential rejection is not transient: it fails on the first attempt and
// is classified as infrastructure without poisoning the task.
func TestProvider401FailsFastAsInfrastructure(t *testing.T) {
	stream, attempts := alwaysFailStream(providerHTTPErr{status: 401, message: "unauthorized"})
	loop := retryLoop(t, stream, RetryPolicy{
		Attempts: 4, Base: time.Hour, Max: time.Hour, Budget: time.Hour,
	}, time.Time{})

	started := time.Now()
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "explain this"}})
	if !errors.Is(err, ErrProviderRequest) {
		t.Fatalf("Run error = %v, want ErrProviderRequest", err)
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("provider attempts = %d, want 1 (no retry for 401)", got)
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("401 waited %s before failing", elapsed)
	}
	if len(turns) != 0 {
		t.Fatalf("turns = %d, want none", len(turns))
	}
	verdict, reason, _ := ClassifyRun(err, CompletionInput{}, false)
	if verdict != RunFailedInfrastructure {
		t.Fatalf("verdict = %v, want RunFailedInfrastructure", verdict)
	}
	if !strings.Contains(reason, "401") {
		t.Fatalf("reason = %q, want the provider cause", reason)
	}
}

// A malformed tool call is a protocol failure, not infrastructure: it never
// executes, fails fast without an unbounded retry, and remains a recoverable
// review so the task state is preserved.
func TestMalformedToolCallFailsFastWithoutTaskFailure(t *testing.T) {
	tool := newScriptedTool("write", "wrote")
	var attempts atomic.Int32
	stream := func(context.Context, ai.Request) (*ai.Stream, error) {
		attempts.Add(1)
		return ai.NewFailedStream(ai.AssistantMessage{}, &ai.ToolCallArgumentError{
			Tool: "write", Incomplete: true,
		}), nil
	}
	loop, err := New(Config{
		Model:    catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream:   stream,
		Tools:    []Tool{tool},
		MaxTurns: 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	turns, runErr := loop.Run(context.Background(), []Message{UserMessage{Text: "write the file"}})
	if !errors.Is(runErr, ErrToolCallIncomplete) {
		t.Fatalf("Run error = %v, want ErrToolCallIncomplete", runErr)
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("provider attempts = %d, want 1", got)
	}
	if len(tool.invoked()) != 0 {
		t.Fatal("a malformed call reached execution")
	}
	if len(turns) != 0 {
		t.Fatalf("turns = %d, want none: the call never completed", len(turns))
	}
	verdict, reason, _ := ClassifyRun(runErr, CompletionInput{Turns: turns}, false)
	if verdict != RunNeedsReview {
		t.Fatalf("verdict = %v, want RunNeedsReview", verdict)
	}
	if !strings.Contains(reason, "incomplete") {
		t.Fatalf("reason = %q, want the incomplete-arguments class", reason)
	}
	// A malformed call must not be misreported as an infrastructure outage.
	if verdict == RunFailedInfrastructure || strings.Contains(reason, "INFRASTRUCTURE") {
		t.Fatalf("malformed call classified as infrastructure: %s", reason)
	}
}
