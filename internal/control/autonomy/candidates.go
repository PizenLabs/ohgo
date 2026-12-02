package autonomy

import (
	"sort"

	"github.com/PizenLabs/ohgo/internal/security"
)

// Candidate thresholds.
//
// These are evidence requirements, not authority: a candidate is a report a
// human reviews, and nothing here changes eligibility at runtime.
const (
	// MinCandidateApprovals is how many prompted approvals a pattern needs
	// before it is worth reviewing. A single observation never qualifies.
	MinCandidateApprovals = 5
	// MaxCandidateFailurePermille bounds the observed failure rate. A pattern
	// that fails more than 20% of the time is not a safe automation candidate
	// even when every attempt was approved.
	MaxCandidateFailurePermille = 200
)

// Observation is one ledger decision reduced to the fields policy review needs.
type Observation struct {
	Class   Class
	Tool    string
	Risk    security.Risk
	Outcome security.Outcome
	Failed  bool
}

// Candidate is one pattern the evidence suggests could be automated.
//
// It is deliberately advisory and read-only. It carries counts and a
// recommendation, never a grant: promoting a candidate requires a code or
// policy change reviewed by a human, so history can never become authority.
type Candidate struct {
	Class     Class
	Tool      string
	Risk      security.Risk
	Approvals int
	Denials   int
	Failures  int
	Recommend string
}

// Candidates groups observations and returns the patterns worth reviewing.
//
// Only classes that are already inside the automatic envelope by rule are
// considered. Sensitive and destructive actions are never candidates, however
// often they were approved, because history must not widen the envelope.
func Candidates(observations []Observation) []Candidate {
	type key struct {
		class Class
		tool  string
		risk  security.Risk
	}
	type counts struct {
		approvals int
		denials   int
		failures  int
	}
	groups := make(map[key]*counts)
	for _, obs := range observations {
		if obs.Class != Observe && obs.Class != Verify && obs.Class != SafeWrite {
			continue
		}
		k := key{class: obs.Class, tool: obs.Tool, risk: obs.Risk}
		c, ok := groups[k]
		if !ok {
			c = &counts{}
			groups[k] = c
		}
		switch obs.Outcome {
		case security.OutcomeApprove:
			c.approvals++
		case security.OutcomeDeny:
			c.denials++
		}
		if obs.Failed {
			c.failures++
		}
	}

	var out []Candidate
	for k, c := range groups {
		if c.approvals < MinCandidateApprovals || c.denials > 0 {
			continue
		}
		if c.failures*1000 > c.approvals*MaxCandidateFailurePermille {
			continue
		}
		out = append(out, Candidate{
			Class:     k.class,
			Tool:      k.tool,
			Risk:      k.risk,
			Approvals: c.approvals,
			Denials:   c.denials,
			Failures:  c.failures,
			Recommend: "review for automatic execution: every observed attempt was approved and the failure rate is bounded",
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Approvals != out[j].Approvals {
			return out[i].Approvals > out[j].Approvals
		}
		if out[i].Tool != out[j].Tool {
			return out[i].Tool < out[j].Tool
		}
		return out[i].Class < out[j].Class
	})
	return out
}
