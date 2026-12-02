package autonomy

import "fmt"

// Frontier classifies why the runtime is about to stop for a human.
//
// It is the decision-value half of autonomy: the execution half asks whether an
// action may run unprompted, and this asks whether the decision itself is
// machine work or consequential judgment. It is a pure classifier over facts the
// control plane already owns; it never executes, grants authority, or schedules
// work.
type Frontier string

const (
	// Machine means the remaining choice is bounded, reversible, and not
	// something the request itself asked the human to decide. The runtime may
	// continue and let the model resolve it.
	Machine Frontier = "machine"
	// Human means the choice changes authority, is irreversible, or was opened
	// by the human as a trade-off. The runtime must ask.
	Human Frontier = "human"
)

// DecisionFacts are the trusted properties of one pending decision.
//
// Every field is supplied by the caller from runtime state. None of them may be
// derived from model confidence or from a history of past approvals.
type DecisionFacts struct {
	// MovesAuthority reports that resolving the decision moves ASK/FUZZ/BUILD.
	MovesAuthority bool
	// UserNamedAlternatives reports that the request itself presented competing
	// approaches without choosing.
	UserNamedAlternatives bool
	// Irreversible reports that the choice cannot be undone cheaply.
	Irreversible bool
	// EstablishedConvention reports that the workspace already has a shape the
	// choice would either follow or break.
	EstablishedConvention bool
	// Bounded reports that the choice is confined to the current task scope.
	Bounded bool
}

// ClassifyDecision returns the frontier and a bounded reason.
//
// The order is load-bearing. Authority and human-opened trade-offs are checked
// before boundedness, so no amount of reversibility can turn an authority move
// or an explicit alternative into machine work.
func ClassifyDecision(f DecisionFacts) (Frontier, string) {
	switch {
	case f.MovesAuthority:
		return Human, "resolving this moves execution authority"
	case f.UserNamedAlternatives:
		return Human, "the request named competing approaches without choosing"
	case f.Irreversible:
		return Human, "the choice is not cheaply reversible"
	case f.EstablishedConvention:
		return Human, "the workspace already has a convention the choice would change"
	case !f.Bounded:
		return Human, "the choice is not bounded to the current task"
	default:
		return Machine, "bounded, reversible, and not an authority or trade-off decision"
	}
}

// ContinueUnprompted reports whether an adaptive session may resolve the
// decision without asking. Manual sessions always ask, preserving the prior
// behaviour.
func ContinueUnprompted(mode Mode, facts DecisionFacts) (bool, string) {
	frontier, reason := ClassifyDecision(facts)
	if frontier == Human {
		return false, reason
	}
	if mode != Adaptive {
		return false, "manual autonomy asks at every decision frontier"
	}
	return true, "adaptive autonomy continues: " + reason
}

// Describe renders a frontier for a ledger record or an operator message.
func Describe(f Frontier, reason string) string {
	if reason == "" {
		return string(f)
	}
	return fmt.Sprintf("%s: %s", f, reason)
}
