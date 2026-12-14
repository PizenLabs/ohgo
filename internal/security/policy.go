package security

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

// Authority reports the execution authority in force.
//
// It is supplied by the runtime — the workspace model, in ohgo — so the policy
// kernel never grows a dependency on the component that owns authority. The
// authority can only permit or refuse; it cannot be consulted for anything the
// model controls.
type Authority interface {
	// Name identifies the authority for the decision record (for example
	// "build").
	Name() string
	// Permits reports whether the authority allows a capability at all.
	Permits(cap Capability) bool
}

// Policy rule names, recorded on every decision.
const (
	// RuleUnknownCapability marks a capability the policy cannot classify.
	RuleUnknownCapability = "unknown_capability"
	// RuleCapabilityNotPermitted marks a capability the authority forbids.
	RuleCapabilityNotPermitted = "capability_not_permitted"
	// RuleMutationNotPermitted marks a mutation the authority forbids.
	RuleMutationNotPermitted = "mutation_not_permitted"
	// RuleWorkspaceGuarded marks a capability the workspace holds back to
	// protect its boundary. It is a refusal, not an execution failure.
	RuleWorkspaceGuarded = "workspace_guarded"
	// RuleApprovalRejected marks a human refusal at the approval boundary.
	RuleApprovalRejected = "approval_rejected"
	// RuleInvalidMutation marks a mutation whose preview could not be built, so
	// the call was denied before any approval prompt. The edit's own anchor or
	// argument is the blocker, not a human decision.
	RuleInvalidMutation = "invalid_mutation"
	// RuleOutsideWorkspace marks a filesystem target outside the workspace.
	RuleOutsideWorkspace = "outside_workspace"
	// RuleGrant marks a decision satisfied by an existing grant.
	RuleGrant = "grant"
	// RuleRiskLow marks an auto-authorized low-risk operation.
	RuleRiskLow = "risk_low"
	// RuleRiskMedium marks a medium-risk operation that needs approval.
	RuleRiskMedium = "risk_medium"
	// RuleRiskHigh marks a high-risk operation that needs approval.
	RuleRiskHigh = "risk_high"
	// RuleUnknownRisk marks a request with no valid risk classification.
	RuleUnknownRisk = "unknown_risk"
)

// Policy is the deterministic authorization kernel.
//
// It is stateless: the caller supplies the authority in force and any grant
// already established, so the same request under the same inputs always yields
// the same decision. It has no configuration language and no plugin surface —
// the rules are the code, and they are deliberately few.
type Policy struct{}

// Evaluate returns the decision for a request.
//
// The order is load-bearing. Authority is checked before risk, so a capability
// the workspace forbids is denied rather than offered for approval. Scope is
// checked before grants, so no grant can widen authority past the workspace
// boundary. Only then does risk decide between automatic execution and human
// approval.
func (Policy) Evaluate(req Request, auth Authority, grant *Grant) Decision {
	decision := Decision{
		Capability:       req.Capability,
		Scope:            req.Scope,
		Risk:             req.Risk,
		Mutates:          req.Mutates && !req.Capability.External(),
		ExternalMutation: req.Mutates && req.Capability.External(),
		Authority:        authorityName(auth),
	}

	if !req.Capability.Known() {
		return deny(decision, RuleUnknownCapability,
			fmt.Sprintf("unknown capability %q", req.Capability))
	}
	if auth == nil || strings.TrimSpace(auth.Name()) == "" {
		return deny(decision, RuleCapabilityNotPermitted,
			fmt.Sprintf("%s is not permitted by an unresolved authority", req.Capability))
	}
	if !auth.Permits(req.Capability) {
		// A capability the workspace itself withholds is protection, not a
		// failure. Unknown capabilities and an unresolved authority stay a
		// plain denial: those are not the workspace boundary doing its job.
		if guardedCapability(req.Capability) {
			return guard(decision, RuleWorkspaceGuarded,
				fmt.Sprintf("%s is held by the %s authority", req.Capability, authorityName(auth)))
		}
		return deny(decision, RuleCapabilityNotPermitted,
			fmt.Sprintf("%s is not permitted by the %s authority", req.Capability, authorityName(auth)))
	}
	if req.Mutates && !auth.Permits(CapabilityWrite) {
		return guard(decision, RuleMutationNotPermitted,
			fmt.Sprintf("the %s authority protects the working tree from mutation", authorityName(auth)))
	}
	if req.Capability.Filesystem() && req.Scope.Class == ScopeOutside {
		return deny(decision, RuleOutsideWorkspace,
			"the target is outside the workspace")
	}
	// An execution authority that cannot write gets a read-only execution
	// decision. This is deliberately independent of req.Mutates: command-text
	// classification is a risk input, never the boundary that keeps an
	// arbitrary program from writing.
	decision.ReadOnly = req.Capability == CapabilityExec && !auth.Permits(CapabilityWrite)
	if grant != nil && grant.Covers(req, time.Now()) {
		decision.Outcome = OutcomeAuto
		decision.Rule = RuleGrant
		decision.Reason = "authorized by an existing grant"
		return decision
	}

	switch req.Risk {
	case RiskLow:
		decision.Outcome = OutcomeAuto
		decision.Rule = RuleRiskLow
		decision.Reason = "low-risk read within the workspace"
	case RiskMedium:
		decision.Outcome = OutcomeApprove
		decision.Rule = RuleRiskMedium
		decision.Reason = "a workspace-scoped operation that changes state or runs a process"
	case RiskHigh:
		decision.Outcome = OutcomeApprove
		decision.Rule = RuleRiskHigh
		decision.Reason = "a high-risk operation"
	default:
		return deny(decision, RuleUnknownRisk,
			fmt.Sprintf("unknown risk %q", req.Risk))
	}
	return decision
}

// deny fills a decision with a refusal.
func deny(d Decision, rule, reason string) Decision {
	d.Outcome = OutcomeDeny
	d.Rule = rule
	d.Reason = reason
	return d
}

// guard fills a decision with a workspace-protection refusal.
func guard(d Decision, rule, reason string) Decision {
	d.Outcome = OutcomeGuarded
	d.Rule = rule
	d.Reason = reason
	return d
}

// guardedCapability reports whether a capability is one a workspace protects
// by holding it back, rather than one the policy cannot classify.
func guardedCapability(c Capability) bool {
	switch c {
	case CapabilityWrite, CapabilityExec, CapabilityExternalMCPExecute,
		CapabilityExternalBrowserExecute,
		CapabilityExternalMCPMutate, CapabilityExternalBrowserMutate:
		return true
	}
	return false
}

// authorityName names the authority for a message, tolerating a nil authority.
func authorityName(auth Authority) string {
	if auth == nil {
		return "unknown"
	}
	return auth.Name()
}

// GrantStore holds the ephemeral grants established by approvals.
//
// It is in-memory on purpose: a grant authorizes one execution, not a durable
// permission, and the runtime has no need to persist one. Consumption is
// atomic, so two concurrent calls cannot share a single grant.
type GrantStore struct {
	mu     sync.Mutex
	grants []Grant
}

// NewGrantStore returns an empty store.
func NewGrantStore() *GrantStore { return &GrantStore{} }

// Add records a grant.
func (s *GrantStore) Add(g Grant) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.grants = append(s.grants, g)
}

// Consume returns and removes the first grant covering req.
//
// Consuming on read is what makes a grant one-shot: an approval authorizes the
// exact operation the human saw, once. A request that changed since the
// approval no longer matches and must be approved again.
func (s *GrantStore) Consume(req Request, now time.Time) (Grant, bool) {
	if s == nil {
		return Grant{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, g := range s.grants {
		if !g.Covers(req, now) {
			continue
		}
		s.grants = append(s.grants[:i], s.grants[i+1:]...)
		return g, true
	}
	return Grant{}, false
}

// Len reports how many grants are pending. It exists for tests and diagnostics.
func (s *GrantStore) Len() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.grants)
}
