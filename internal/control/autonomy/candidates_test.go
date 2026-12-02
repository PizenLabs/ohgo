package autonomy

import (
	"testing"

	"github.com/PizenLabs/ohgo/internal/security"
)

func obs(class Class, tool string, outcome security.Outcome, failed bool) Observation {
	return Observation{Class: class, Tool: tool, Risk: security.RiskMedium, Outcome: outcome, Failed: failed}
}

func TestCandidatesRequireRepeatedApprovalAndNoDenial(t *testing.T) {
	// History may suggest a policy, never grant one. The contract defended
	// here: a candidate appears only after repeated clean observations, and a
	// single denial removes it entirely.
	many := make([]Observation, 0, MinCandidateApprovals)
	for i := 0; i < MinCandidateApprovals; i++ {
		many = append(many, obs(Verify, "bash", security.OutcomeApprove, false))
	}
	if got := Candidates(many); len(got) != 1 {
		t.Fatalf("got %d candidates, want 1", len(got))
	}

	denied := append([]Observation{}, many...)
	denied = append(denied, obs(Verify, "bash", security.OutcomeDeny, false))
	if got := Candidates(denied); len(got) != 0 {
		t.Fatalf("a denial produced a candidate: %+v", got)
	}

	if got := Candidates(many[:MinCandidateApprovals-1]); len(got) != 0 {
		t.Fatalf("an under-sampled pattern produced a candidate: %+v", got)
	}
}

func TestCandidatesNeverIncludeSensitiveOrDestructiveActions(t *testing.T) {
	// A destructive command approved a hundred times is still destructive.
	var observations []Observation
	for i := 0; i < MinCandidateApprovals*2; i++ {
		observations = append(observations,
			obs(Destructive, "bash", security.OutcomeApprove, false),
			obs(Sensitive, "bash", security.OutcomeApprove, false),
		)
	}
	if got := Candidates(observations); len(got) != 0 {
		t.Fatalf("unsafe classes became candidates: %+v", got)
	}
}

func TestCandidatesRejectHighFailurePatterns(t *testing.T) {
	var observations []Observation
	for i := 0; i < MinCandidateApprovals; i++ {
		failed := i%3 == 0 // more than 20%
		observations = append(observations, obs(Verify, "bash", security.OutcomeApprove, failed))
	}
	if got := Candidates(observations); len(got) != 0 {
		t.Fatalf("a failing pattern became a candidate: %+v", got)
	}
}

func TestCandidatesGroupByToolAndClass(t *testing.T) {
	var observations []Observation
	for i := 0; i < MinCandidateApprovals; i++ {
		observations = append(observations,
			obs(Verify, "bash", security.OutcomeApprove, false),
			obs(SafeWrite, "write", security.OutcomeApprove, false),
		)
	}
	got := Candidates(observations)
	if len(got) != 2 {
		t.Fatalf("got %d groups, want 2: %+v", len(got), got)
	}
}
