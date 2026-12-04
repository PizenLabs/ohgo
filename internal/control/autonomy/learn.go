package autonomy

import (
	"fmt"

	"github.com/PizenLabs/ohgo/internal/security"
)

// Reflection summarises the learning value of one task's decisions.
//
// It is derived from ledger observations only: counts of human decisions,
// denials, failed actions, and high-risk classes. It never reads model prose,
// and it never changes authority, eligibility, or a task's completion.
type Reflection struct {
	// Decisions is how many authorization decisions the task recorded.
	Decisions int
	// Denials is how many the human refused.
	Denials int
	// Guarded is how many calls the workspace policy protected by holding
	// them back. It is not an execution failure and not a human denial.
	Guarded int
	// Failures is how many executed actions failed.
	Failures int
	// HighRisk is how many sensitive or destructive decisions the human saw.
	HighRisk int
	// Value reports whether a reflection is worth showing.
	Value bool
	// Reason explains the value decision in one bounded line.
	Reason string
}

// Reflect computes the learning value of a task's observations.
//
// The threshold is deliberately conservative: a task must contain at least two
// decisions and some evidence the human's judgment was actually exercised (a
// denial, a failure, or repeated high-risk decisions). A clean task with no
// consequential choice gets silence, not a procedural interruption.
func Reflect(observations []Observation) Reflection {
	r := Reflection{Decisions: len(observations)}
	for _, obs := range observations {
		switch obs.Outcome {
		case security.OutcomeGuarded:
			r.Guarded++
		case security.OutcomeDeny:
			r.Denials++
		case security.OutcomeApprove:
			if obs.Class == Sensitive || obs.Class == Destructive {
				r.HighRisk++
			}
		}
		if obs.Failed {
			r.Failures++
		}
	}
	if r.Decisions < 2 {
		r.Reason = "not enough decisions to reflect on"
		return r
	}
	if r.Denials == 0 && r.Guarded == 0 && r.Failures == 0 && r.HighRisk < 2 {
		r.Reason = "no consequential decision to reflect on"
		return r
	}
	r.Value = true
	r.Reason = "the task exercised judgment: guarded calls, denials, failures, or repeated high-risk decisions"
	return r
}

// Message renders the non-blocking checkpoint.
//
// It names only counts the runtime observed, so the human can compare what they
// decided with what happened. It is a notice, never a gate: the next turn does
// not wait for an answer.
func (r Reflection) Message() string {
	return fmt.Sprintf(
		"learning checkpoint (non-blocking)\n"+
			"%d decisions · %d guarded · %d failed · %d high-risk\n"+
			"Reflect: which evidence changed your call? /activity shows the trail.",
		r.Decisions, r.Guarded, r.Failures, r.HighRisk)
}
