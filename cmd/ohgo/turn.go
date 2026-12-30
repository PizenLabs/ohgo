package main

import (
	"os"
	"strings"

	"github.com/PizenLabs/ohgo/internal/control/autonomy"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/tui"
)

// turnAuthorityForRequirement validates a requirement already classified by
// the host router against the live workspace. It is the same guard as
// RouteTurn, without reclassifying the prompt with less context.
func turnAuthorityForRequirement(held *harness, requirement workspace.Requirement) tui.TurnAuthority {
	route := workspace.RouteRequirement(held.activeWorkspace(), requirement)
	return tui.TurnAuthority{
		Active:  route.Active.Label(),
		Intent:  strings.ToUpper(string(route.Intent)),
		Blocked: !route.Allowed(),
		Reason:  route.Message(),
	}
}

// turnTransition projects the control plane's transition decision into the
// TUI's proposal shape, or reports that no decision is pending.
//
// The decision itself lives in workspace.DecideTransition: it is capability
// based, automatic between BUILD and FUZZ, and confirmed whenever ASK is
// crossed. This function only translates that decision for the UI. It remains
// side-effect-free: prediction runs before the turn, so it must not install a
// handler or move the gate. The accepted or automatic move is applied later
// through the workspace owner.
func turnTransition(held *harness, contract workspace.ExecutionContract, text string) (tui.TurnTransition, bool) {
	return turnTransitionWithPlan(held, contract, text, false)
}

// turnTransitionWithPlan is turnTransition for a request that may carry out an
// already recorded task plan. The plan is context, not authority: the same
// DecideTransition policy still decides whether the boundary is confirmed or
// automatic.
func turnTransitionWithPlan(held *harness, contract workspace.ExecutionContract, text string, planReady bool) (tui.TurnTransition, bool) {
	requirement := workspace.AnalyzeRequestWithContext(workspace.RequestContext{Text: text, PlanReady: planReady})
	return turnTransitionWithRequirement(held, contract, text, requirement)
}

// turnTransitionWithRequirement projects a decision already classified through
// the host's context-aware request router. The requirement carries the open
// task, plan operation, and any context resolution; the authority policy still
// decides the transition.
func turnTransitionWithRequirement(held *harness, contract workspace.ExecutionContract, text string, requirement workspace.Requirement) (tui.TurnTransition, bool) {
	active := held.activeWorkspace()
	decision := workspace.DecideTransition(active, contract, requirement)
	if decision.Proposed() {
		current, proposed := decision.Current.Style(), decision.Target.Style()
		kind := tui.TransitionKindWorkspace
		if decision.NeedsConfirmation() && !active.Encompasses(decision.Target) {
			// A widening decision is a handoff: classification may ask for it,
			// but only the human can approve stronger authority.
			kind = tui.TransitionKindHandoff
		}
		model := ""
		if decision.Automatic() {
			model = held.roleModelRef(decision.Target)
		}
		return tui.TurnTransition{
			Kind:           kind,
			Current:        current.Label,
			Proposed:       proposed.Label,
			CurrentAccent:  current.Accent,
			ProposedAccent: proposed.Accent,
			Intent:         strings.ToUpper(string(requirement.Intent)),
			Strength:       string(requirement.Strength),
			Question:       decision.Question,
			Reason:         decision.Reason,
			Model:          model,
			Automatic:      decision.Automatic(),
		}, true
	}

	// The workspace decision stayed. A request can still carry a decision about
	// the execution path (for example, which implementation approach to take).
	// That proposal is independent of authority and uses the existing approval
	// surface. The decision frontier decides whether this is machine work or
	// consequential judgment: an adaptive session continues through a bounded,
	// reversible layout choice instead of asking.
	accumulated := proposalFacts(held.root)
	proposal, ok := workspace.AssessProposal(active, text, accumulated)
	if !ok {
		return tui.TurnTransition{}, false
	}
	if continueUnprompted(held, proposal, accumulated) {
		return tui.TurnTransition{}, false
	}
	prediction := workspace.ClassifyPrediction(text)
	return tui.TurnTransition{
		Kind:     tui.TransitionKindProposal,
		Proposal: &proposal,
		Intent:   strings.ToUpper(string(prediction.Intent)),
		Strength: string(prediction.Strength),
		Question: proposal.Question,
		Reason:   proposal.Reason,
	}, true
}

// continueUnprompted applies the decision frontier to a pending proposal.
//
// Only an adaptive session continues through a machine-resolvable choice. A
// manual session keeps the prior behaviour and asks, and no mode can continue
// through an authority move, an irreversible choice, or a trade-off the human
// opened.
func continueUnprompted(held *harness, proposal workspace.Proposal, facts workspace.ProposalFacts) bool {
	mode := autonomy.Manual
	if held != nil && held.security != nil {
		mode = held.security.AutonomyMode()
	}
	continueRun, _ := autonomy.ContinueUnprompted(mode, autonomy.DecisionFacts{
		UserNamedAlternatives: proposal.Dimension == workspace.ProposalAlternative,
		EstablishedConvention: facts.HasConvention,
		Bounded:               true,
	})
	return continueRun
}

// proposalFacts builds the generic workspace evidence a proposal assessment
// may consult: whether any visible entry exists. Hidden runtime directories
// (.ohgo, .git) do not count, so a freshly initialized empty workspace
// establishes no convention while a real project does.
//
// The probe never reads a file, classifies a language, or names a project
// kind. Presence is the whole evidence.
func proposalFacts(root string) workspace.ProposalFacts {
	var facts workspace.ProposalFacts
	if strings.TrimSpace(root) == "" {
		return facts
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return facts
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		facts.VisibleEntries++
	}
	facts.HasConvention = facts.VisibleEntries > 0
	return facts
}
