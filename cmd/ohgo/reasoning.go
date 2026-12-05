package main

import (
	"strings"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/continuity/task"
	"github.com/PizenLabs/ohgo/internal/control/cognition"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/tui"
)

// reasoningForWork resolves the reasoning setting for one turn.
//
// It is the composition boundary, not a second policy: cognition owns the
// demand assessment and the native mapping, and the loop owns the request.
// This function only supplies the runtime facts and preserves human overrides.
//
// A nil task is a standalone turn (one-shot, plain REPL): the request's own
// capabilities and the contract are still enough to estimate demand.
func (h *harness) reasoningForWork(intent contract.IntentContract, requirement workspace.Requirement, current *task.Task, facts agent.ReasoningFacts) (bool, string) {
	if h == nil || h.loop == nil {
		return false, ""
	}
	model := h.requestModel(facts)
	// A human effort on the active role is the most specific preference and
	// always wins. It is the reason /effort exists.
	role := h.sessionRole()
	if explicit := h.roleEffortFor(role); explicit != "" {
		h.clearLastReasoning()
		return h.fixedReasoning(model, explicit)
	}
	// Demand is the default per role. It is disabled only by a role Auto
	// choice overridden by an invocation flag, or by a global/invocation
	// policy. The session's starting role no longer has a vote.
	if !h.demandActive(role) {
		h.clearLastReasoning()
		resolution := h.nonDemandResolutionFor(model)
		h.recordReasoningResolution(resolution)
		return resolution.Enabled, resolution.Effort
	}

	input := cognition.ReasoningInput{
		Intent:      &intent,
		Investigate: requirement.Capability == workspace.CapabilityInvestigate,
	}
	// A persisted objective can require investigation after the current phase.
	// Counting that need is part of the work's demand, not a grant to run it.
	for _, need := range intent.RequiredCapabilities() {
		if need.Capability == workspace.CapabilityInvestigate {
			input.Investigate = true
		}
	}
	if current != nil {
		for _, todo := range current.Todos {
			if todo.Status != task.TodoDone {
				input.OpenTodos++
			}
		}
		for _, hypothesis := range current.Context.Hypotheses {
			if hypothesis.Status == task.HypothesisActive {
				input.OpenHypotheses++
			}
		}
		for _, question := range current.Context.Questions {
			if question.Status == task.QuestionOpen {
				input.UnresolvedQuestions++
			}
		}
	}
	input.RemainingTurns = facts.RemainingTurns
	input.RemainingModelCalls = facts.RemainingModelCalls
	input.ContextWindow = facts.ContextWindow
	input.ContextUsed = facts.ContextUsed

	demand := cognition.ClampReasoningDemand(cognition.AssessReasoningDemand(input), input)
	resolution := cognition.ResolveDemand(model, demand)
	h.recordReasoningResolution(resolution)
	h.recordReasoningSelection(model, resolution.Enabled, resolution.Effort)
	return resolution.Enabled, resolution.Effort
}

// requestModel is the model that will actually receive this request. The loop's
// fact is authoritative: a tool-boundary handoff or a host switch can move it
// after the harness recorded its own assignment, and resolving against the old
// model would send a level the new one does not publish.
func (h *harness) requestModel(facts agent.ReasoningFacts) ai.Model {
	if modelKnown(facts.Model) {
		return facts.Model
	}
	return h.activeModel()
}

// activeModel is the model the loop will call next, falling back to the
// harness's assignment when no loop is attached (a bare test harness).
func (h *harness) activeModel() ai.Model {
	if h.loop != nil {
		if model := h.loop.Model(); modelKnown(model) {
			return model
		}
	}
	return h.model
}

// modelKnown reports whether a model carries an identity. It does not use
// Ref() because an empty model still formats as "/", a non-empty string.
func modelKnown(model ai.Model) bool {
	return model.Provider != "" || model.ID != ""
}

// fixedResolution maps a human or global level through the current model's
// native controls without touching the diagnostic trace. Display projections
// use it so merely reading the header cannot rewrite what the last request
// actually sent.
func (h *harness) fixedResolution(model ai.Model, level string) cognition.ReasoningResolution {
	if strings.EqualFold(strings.TrimSpace(level), tui.EffortOff) {
		return cognition.ResolveOff(model)
	}
	return cognition.ResolveExplicit(model, level)
}

// fixedReasoning is the request/apply path: it resolves and records the
// decision. An unsupported level is omitted rather than forwarded; the stored
// preference is untouched, so switching back to a capable model applies it
// again without pretending AUTO was chosen.
func (h *harness) fixedReasoning(model ai.Model, level string) (bool, string) {
	resolution := h.fixedResolution(model, level)
	h.recordReasoningResolution(resolution)
	return resolution.Enabled, resolution.Effort
}

// demandActive reports whether this role's effort comes from the work rather
// than a fixed policy.
//
// Precedence is explicit role level, role Auto, invocation flags, global
// policy, then demand. Auto is role-scoped: choosing it for BUILD cannot make
// ASK shallow, and clearing a BUILD override cannot disable ASK.
func (h *harness) demandActive(role string) bool {
	if h.roleEffortFor(role) != "" {
		return false
	}
	forced := h.autoForcedFor(role)
	if h.settingsOrDefault().RoleAuto(role) {
		// The human selected Auto for this role. A persisted Auto yields to an
		// invocation flag, but a runtime /effort auto is the later human act
		// and wins for the rest of the session.
		if forced {
			return true
		}
		return !h.hardReasoning()
	}
	if h.hardReasoning() {
		return false
	}
	settings := h.settingsOrDefault()
	if settings.Reasoning {
		return false
	}
	return !strings.EqualFold(strings.TrimSpace(settings.ReasoningEffort), "off")
}

// hardReasoning reports an invocation-level reasoning override. These are
// flags, not durable configuration, so they are separate from settings.
func (h *harness) hardReasoning() bool {
	return h.reasoningFlag || strings.TrimSpace(h.effortFlag) != ""
}

// nonDemandReasoningFor resolves the fixed setting after demand has been ruled
// out. An invocation flag wins over global configuration, and both are mapped
// through the model that will actually receive the request.
func (h *harness) nonDemandReasoningFor(model ai.Model) (bool, string) {
	resolution := h.nonDemandResolutionFor(model)
	return resolution.Enabled, resolution.Effort
}

// nonDemandResolutionFor is the pure projection behind the fixed policy. It
// records nothing: a reader must be able to display the current configuration
// without claiming it was the last request's applied setting.
func (h *harness) nonDemandResolutionFor(model ai.Model) cognition.ReasoningResolution {
	if flag := strings.TrimSpace(h.effortFlag); flag != "" {
		return h.fixedResolution(model, flag)
	}
	settings := h.settingsOrDefault()
	if h.reasoningFlag {
		level := strings.TrimSpace(settings.ReasoningEffort)
		if strings.EqualFold(level, "off") {
			return cognition.ReasoningResolution{
				Requested: cognition.ReasoningDefault,
				Model:     model.Ref(), Supported: model.ReasoningEfforts,
				Reason: "invocation disabled reasoning",
			}
		}
		if level == "" {
			return cognition.ReasoningResolution{
				Requested: cognition.ReasoningDefault,
				Model:     model.Ref(), Supported: model.ReasoningEfforts,
				Enabled: true, Reason: "invocation enabled reasoning without a level",
			}
		}
		return h.fixedResolution(model, level)
	}
	level := strings.TrimSpace(settings.ReasoningEffort)
	if !settings.Reasoning {
		return cognition.ReasoningResolution{
			Requested: cognition.ReasoningDefault,
			Model:     model.Ref(), Supported: model.ReasoningEfforts,
			Reason: "global configuration disabled reasoning",
		}
	}
	if strings.EqualFold(level, "off") {
		return cognition.ResolveOff(model)
	}
	if level == "" {
		return cognition.ReasoningResolution{
			Requested: cognition.ReasoningDefault,
			Model:     model.Ref(), Supported: model.ReasoningEfforts,
			Enabled: true, Reason: "global reasoning enabled without a level",
		}
	}
	return h.fixedResolution(model, level)
}

// reasoningFor is the one mapping from a stored level (or the absence of one)
// to the current model's native control. An empty level defers to the fixed
// policy; a level is capability-validated against the model.
func (h *harness) reasoningFor(model ai.Model, effort string) (bool, string) {
	if strings.TrimSpace(effort) == "" {
		return h.nonDemandReasoningFor(model)
	}
	return h.fixedReasoning(model, effort)
}

// autoForcedFor reports a runtime Auto selection for one role.
func (h *harness) autoForcedFor(role string) bool {
	h.reasoningMu.RLock()
	defer h.reasoningMu.RUnlock()
	return h.autoForced[strings.ToLower(strings.TrimSpace(role))]
}

// recordReasoningSelection stores the last demand-selected level for the
// header badge. A native disable value is not a level: reporting it as one
// would claim the model is thinking at a named effort when it was told to stop.
func (h *harness) recordReasoningSelection(model ai.Model, enabled bool, level string) {
	last := ""
	if enabled && level != "" && !isNativeDisable(model, level) {
		last = level
	}
	h.reasoningMu.Lock()
	h.lastReasoningEffort = last
	h.reasoningMu.Unlock()
}

// recordReasoningResolution stores the explainable decision behind the next
// request. It is read by /status and by tests; it is never persisted.
func (h *harness) recordReasoningResolution(resolution cognition.ReasoningResolution) {
	h.reasoningMu.Lock()
	h.lastResolution = resolution
	h.reasoningMu.Unlock()
}

// lastReasoningResolution reads the last decision recorded before a request.
func (h *harness) lastReasoningResolution() cognition.ReasoningResolution {
	h.reasoningMu.RLock()
	defer h.reasoningMu.RUnlock()
	return h.lastResolution
}

// clearLastReasoning drops a level selected for different work or a different
// model. The next demand calculation will record a fresh one.
func (h *harness) clearLastReasoning() {
	h.reasoningMu.Lock()
	h.lastReasoningEffort = ""
	h.lastResolution = cognition.ReasoningResolution{}
	h.reasoningMu.Unlock()
}

// lastReasoningLevel reads the last demand-selected level for display.
func (h *harness) lastReasoningLevel() string {
	h.reasoningMu.RLock()
	defer h.reasoningMu.RUnlock()
	return h.lastReasoningEffort
}

// reasoningDiagnosis answers "why did this request receive this reasoning
// configuration" from the resolver's decision plus the loop's applied trace.
// It distinguishes requested, supported, resolved, and actually sent so a
// model switch or a conversational projection cannot be mistaken for a level
// the provider received.
func (h *harness) reasoningDiagnosis() string {
	if h == nil || h.loop == nil {
		return ""
	}
	resolved := h.lastReasoningResolution()
	applied := h.loop.LastReasoning()
	if resolved.Requested == "" && applied.Model == "" {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("reasoning: ")
	if resolved.Requested == "" {
		sb.WriteString("no resolution yet")
	} else {
		sb.WriteString(string(resolved.Requested))
		if resolved.Requested == cognition.ReasoningAuto {
			sb.WriteString(" demand=")
			sb.WriteString(resolved.Demand.Label())
		}
		sb.WriteString(" model=")
		sb.WriteString(resolved.Model)
		sb.WriteString(" supports=[")
		sb.WriteString(strings.Join(resolved.Supported, " "))
		sb.WriteString("] resolved=")
		sb.WriteString(formatReasoningSetting(resolved.Enabled, resolved.Effort))
		if resolved.Reason != "" {
			sb.WriteString(" (")
			sb.WriteString(resolved.Reason)
			sb.WriteString(")")
		}
	}
	if applied.Model == "" {
		sb.WriteString(" applied=pending")
		return sb.String()
	}
	sb.WriteString(" applied-model=")
	sb.WriteString(applied.Model)
	sb.WriteString(" applied=")
	sb.WriteString(formatReasoningSetting(applied.Enabled, applied.Effort))
	return sb.String()
}

// formatReasoningSetting names an omitted, default, or native configuration.
func formatReasoningSetting(enabled bool, effort string) string {
	if !enabled {
		return "omitted"
	}
	if strings.TrimSpace(effort) == "" {
		return "default"
	}
	return strings.TrimSpace(effort)
}

// effortMode names the authority that currently owns this role's effort. It is
// what the /effort card and report show, so "auto" is never used for a global
// or invocation policy that merely has no role override.
func (h *harness) effortMode(role string) string {
	if level := h.roleEffortFor(role); level != "" {
		if level == tui.EffortOff {
			return tui.EffortModeOff
		}
		return tui.EffortModeExplicit
	}
	if h.demandActive(role) {
		return tui.EffortModeAuto
	}
	if h.hardReasoning() {
		return tui.EffortModeInvocation
	}
	settings := h.settingsOrDefault()
	if settings.Reasoning {
		return tui.EffortModeGlobal
	}
	if strings.EqualFold(strings.TrimSpace(settings.ReasoningEffort), "off") {
		return tui.EffortModeOff
	}
	return tui.EffortModeGlobal
}
