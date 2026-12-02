// Package autonomy decides whether an already-permitted action may run without
// a human prompt.
//
// It is not an authorizer. security.Policy answers "may this run at all?"; this
// package answers the strictly narrower question "may this run unprompted, in
// the autonomy mode the human selected?". A nil or manual mode always returns
// ask, and no verdict can turn a refusal into an execution.
//
// The decision consumes only runtime-derived facts — capability, scope, risk,
// mutation, network egress, credential sensitivity. It never reads a model's
// confidence, a tool name allow-list, or a history of past successes.
package autonomy

import (
	"strings"

	"github.com/PizenLabs/ohgo/internal/security"
)

// PolicyVersion names the eligibility ruleset a decision was made under.
//
// It is persisted with every ledger record so a future candidate policy can be
// compared against the rules that were actually in force.
const PolicyVersion = "autonomy/1"

// Mode is the autonomy policy state. It modifies execution policy, never
// authority ownership: every action still crosses security.Policy first.
type Mode string

const (
	// Manual asks a human at every APPROVE decision. It is the zero value, so
	// an unset mode preserves the pre-existing behaviour.
	Manual Mode = "manual"
	// Adaptive runs actions that this package classifies as eligible without a
	// prompt and asks for everything else.
	Adaptive Mode = "adaptive"
)

// ParseMode resolves a wire name. An unknown mode reports false so a caller
// cannot silently widen autonomy from a typo.
func ParseMode(value string) (Mode, bool) {
	switch Mode(strings.ToLower(strings.TrimSpace(value))) {
	case Manual:
		return Manual, true
	case Adaptive:
		return Adaptive, true
	}
	return "", false
}

// Valid reports whether m is a mode this build understands.
func (m Mode) Valid() bool {
	return m == Manual || m == Adaptive
}

// Class is the action's eligibility class.
//
// The class is a property of the action-context pair, not of the command's
// name: a workspace write and an out-of-workspace write are the same
// capability and different classes.
type Class string

const (
	// Observe reads without changing anything.
	Observe Class = "observe"
	// Verify runs a local check that provably does not mutate.
	Verify Class = "verify"
	// SafeWrite changes workspace state in a bounded, medium-risk way.
	SafeWrite Class = "safe_write"
	// Sensitive reaches outside the workspace, uses the network, or reads
	// credential-shaped process state.
	Sensitive Class = "sensitive"
	// Destructive is high risk, outside the workspace, or externally mutating.
	Destructive Class = "destructive"
)

// Input is one eligibility question.
type Input struct {
	// Mode is the human's selected autonomy policy.
	Mode Mode
	// Request is the trusted classification the security layer already built.
	Request security.Request
	// Network reports that an execution command can reach a remote actor. The
	// caller derives it from the command text because scope normalization
	// cannot see through a shell program.
	Network bool
	// Sensitive reports that an execution command reads credential-shaped
	// process state (for example `printenv`).
	Sensitive bool
	// Opaque reports that an execution command's program is not a recognised
	// local tool, so its network and side effects cannot be established from
	// its shape.
	Opaque bool
}

// Verdict is the eligibility decision plus the class it was derived from.
type Verdict struct {
	Class  Class
	Auto   bool
	Reason string
}

// Evaluate returns whether the action may run without a prompt.
//
// The order is load-bearing: class first, mode second. A destructive action is
// reported as destructive even in manual mode, so the ledger always records
// what the action was rather than only what happened to it.
func Evaluate(in Input) Verdict {
	class := Classify(in.Request, in.Network, in.Sensitive, in.Opaque)
	if in.Mode != Adaptive {
		return Verdict{Class: class, Auto: false, Reason: "manual autonomy: every approval is a human decision"}
	}
	switch class {
	case Observe:
		return Verdict{Class: class, Auto: true, Reason: "read-only observation inside the workspace"}
	case Verify:
		return Verdict{Class: class, Auto: true, Reason: "a local check that does not change the workspace"}
	case SafeWrite:
		return Verdict{Class: class, Auto: true, Reason: "a bounded, reversible workspace change"}
	default:
		return Verdict{Class: class, Auto: false, Reason: "the action is outside the automatic envelope"}
	}
}

// Classify derives the action class from trusted request facts.
//
// Unknown or invalid inputs classify as Sensitive: an action the policy cannot
// describe is not one the runtime may automate.
func Classify(req security.Request, network, sensitive, opaque bool) Class {
	if !req.Risk.Valid() || !req.Capability.Known() {
		return Sensitive
	}
	if req.Risk == security.RiskHigh {
		return Destructive
	}
	if req.Capability.External() || req.Scope.Class == security.ScopeExternal ||
		req.Scope.Class == security.ScopeOutside {
		return Sensitive
	}
	if network || sensitive || opaque {
		return Sensitive
	}
	switch req.Capability {
	case security.CapabilityRead:
		return Observe
	case security.CapabilityWrite:
		return SafeWrite
	case security.CapabilityExec:
		if req.Mutates {
			return SafeWrite
		}
		return Verify
	}
	return Sensitive
}
