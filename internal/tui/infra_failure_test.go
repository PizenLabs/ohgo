package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
)

// A provider infrastructure failure before any model work must pause the
// durable task rather than mark it terminally FAILED: the checkpoint, evidence,
// and authority remain valid for a later resumable turn.
func TestInfrastructureFailurePausesTaskInsteadOfFailingIt(t *testing.T) {
	classified := agent.ClassifyRunOutcome(
		fmt.Errorf("%w: ai: provider returned HTTP 429: rate_limit_error", agent.ErrProviderRequest),
		agent.CompletionInput{},
		false,
	)
	if classified.Verdict != agent.RunFailedInfrastructure {
		t.Fatalf("verdict = %v, want RunFailedInfrastructure", classified.Verdict)
	}
	out := projectTaskVerdict(classified, false)
	if out.Action != taskActionPause {
		t.Fatalf("action = %v, want taskActionPause", out.Action)
	}
	if out.Action == taskActionFail {
		t.Fatal("infrastructure failure marked the durable task as failed")
	}
	if !strings.Contains(out.Reason, "FAILED_INFRASTRUCTURE") {
		t.Fatalf("reason = %q, want the infrastructure class", out.Reason)
	}
	if !strings.Contains(out.Reason, "429") {
		t.Fatalf("reason = %q, want the provider cause preserved", out.Reason)
	}
}
