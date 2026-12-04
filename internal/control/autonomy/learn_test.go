package autonomy

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/security"
)

func TestReflectStaysQuietWithoutConsequentialJudgment(t *testing.T) {
	// A clean task must not trigger a learning interruption. This is the rule
	// that keeps Gym from becoming a procedural burden.
	clean := []Observation{
		obs(Verify, "bash", security.OutcomeAuto, false),
		obs(Verify, "bash", security.OutcomeAuto, false),
		obs(SafeWrite, "write", security.OutcomeAuto, false),
	}
	if r := Reflect(clean); r.Value {
		t.Fatalf("a clean task produced a checkpoint: %+v", r)
	}
	if r := Reflect(clean[:1]); r.Value {
		t.Fatal("a single decision produced a checkpoint")
	}
}

func TestReflectTriggersOnDenialFailureOrRepeatedHighRisk(t *testing.T) {
	base := []Observation{
		obs(Verify, "bash", security.OutcomeApprove, false),
		obs(SafeWrite, "write", security.OutcomeApprove, false),
	}
	denied := append([]Observation{}, base...)
	denied = append(denied, obs(Verify, "bash", security.OutcomeDeny, false))
	if r := Reflect(denied); !r.Value || r.Denials != 1 {
		t.Fatalf("denial reflection = %+v", r)
	}

	failed := append([]Observation{}, base...)
	failed = append(failed, obs(Verify, "bash", security.OutcomeApprove, true))
	if r := Reflect(failed); !r.Value || r.Failures != 1 {
		t.Fatalf("failure reflection = %+v", r)
	}

	highRisk := append([]Observation{}, base...)
	highRisk = append(highRisk,
		obs(Sensitive, "bash", security.OutcomeApprove, false),
		obs(Destructive, "bash", security.OutcomeApprove, false),
	)
	if r := Reflect(highRisk); !r.Value || r.HighRisk != 2 {
		t.Fatalf("high-risk reflection = %+v", r)
	}

	guarded := append([]Observation{}, base...)
	guarded = append(guarded, obs(Verify, "bash", security.OutcomeGuarded, false))
	if r := Reflect(guarded); !r.Value || r.Guarded != 1 {
		t.Fatalf("guarded reflection = %+v", r)
	}
	if msg := Reflect(guarded).Message(); !strings.Contains(msg, "1 guarded · 0 failed") {
		t.Fatalf("guarded message = %q, want the protected count without a failure", msg)
	}

	if msg := Reflect(denied).Message(); !strings.Contains(msg, "non-blocking") {
		t.Fatalf("message = %q", msg)
	}
}
