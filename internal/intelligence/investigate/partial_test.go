package investigate

import (
	"context"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/intelligence/evidence"
	"github.com/PizenLabs/ohgo/internal/intelligence/planner"
)

type cancellingProvider struct {
	name   planner.Provider
	cancel context.CancelFunc
	calls  int
}

func (p *cancellingProvider) Name() planner.Provider         { return p.name }
func (p *cancellingProvider) Available(context.Context) bool { return true }
func (p *cancellingProvider) Observe(_ context.Context, _ Request, _ planner.Step, _ *Meter) (Observation, error) {
	p.calls++
	if p.cancel != nil {
		p.cancel()
	}
	return Observation{State: evidence.Observed, Confidence: 0.5, Coverage: 0.5, Summary: "observed"}, nil
}

// A budget expiry after a completed step returns the partial evidence instead
// of discarding it under the cancelled status.
func TestBudgetExpiryAfterCompletedStepReturnsPartialEvidence(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	provider := &cancellingProvider{name: planner.ProviderStructural, cancel: cancel}
	result, err := New(provider).Run(ctx, Request{Question: "overview", Intent: planner.IntentProject, Budget: Budget{MaxSteps: 4}})
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != StatusPartial {
		t.Fatalf("status = %s, want partial (%s)", result.Status, result.StopReason)
	}
	if len(result.Steps) != 1 {
		t.Fatalf("steps = %d, want the completed step retained", len(result.Steps))
	}
	if !strings.Contains(result.StopReason, "partial evidence") {
		t.Fatalf("stop reason = %q, want partial evidence explanation", result.StopReason)
	}
}
