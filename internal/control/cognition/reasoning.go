package cognition

import (
	"strings"

	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// Reasoning demand is the control plane's abstract estimate of how much
// thinking the current work needs. It is deliberately not a provider value:
// every provider publishes its own vocabulary, and a runtime that names one
// universal ladder either invents a level or sends one the model rejects.
//
// The demand is independent of the role. An ASK analysis of a race condition
// and a BUILD refactor of the task lifecycle may both need high reasoning; a
// one-line BUILD rename needs none. Role is authority, not difficulty.
type ReasoningDemand int

// Reasoning demands, from least to most.
const (
	// ReasoningMinimal is enough for a direct answer or a single mechanical
	// change.
	ReasoningMinimal ReasoningDemand = iota
	// ReasoningModerate is enough for multi-step work with a verification or a
	// staged objective.
	ReasoningModerate
	// ReasoningHigh is warranted when several independent components interact,
	// the objective is ambiguous, or the task carries unresolved evidence.
	ReasoningHigh
)

// Valid reports whether the demand is one this vocabulary defines.
func (d ReasoningDemand) Valid() bool {
	switch d {
	case ReasoningMinimal, ReasoningModerate, ReasoningHigh:
		return true
	}
	return false
}

// Label is the diagnostic name of the demand.
func (d ReasoningDemand) Label() string {
	switch d {
	case ReasoningMinimal:
		return "minimal"
	case ReasoningModerate:
		return "moderate"
	case ReasoningHigh:
		return "high"
	}
	return "unknown"
}

// ReasoningInput is the deterministic evidence the demand assessment reads.
//
// It contains no role and no model: the same work has the same demand whatever
// authority performs it. The investigation flag describes the required
// capability; it does not grant it.
type ReasoningInput struct {
	// Intent is the user-derived completion contract for the work.
	Intent *contract.IntentContract
	// Investigate reports that the work requires autonomous investigation.
	// Running a single mechanical command is not a complexity signal: the
	// verification requirement and the blast radius are.
	Investigate bool
	// OpenTodos is the number of unfinished task items.
	OpenTodos int
	// OpenHypotheses is the number of hypotheses still awaiting evidence.
	OpenHypotheses int
	// UnresolvedQuestions is the number of open task questions.
	UnresolvedQuestions int
	// RemainingTurns is the run's remaining model exchanges, or -1 when the
	// dimension is unmetered.
	RemainingTurns int
	// RemainingModelCalls is the run's remaining provider requests, or -1.
	RemainingModelCalls int
	// ContextWindow is the model's total context, or zero when unknown.
	ContextWindow int
	// ContextUsed is the estimated current request size, or zero when unknown.
	ContextUsed int
}

// AssessReasoningDemand derives the demand from the work's structure.
//
// The signals are structural on purpose: a keyword table would turn vocabulary
// into difficulty, and role-based defaults would make an ASK architecture
// analysis permanently shallow. Every signal is evidence the runtime already
// holds; nothing here calls a model or reads a repository.
func AssessReasoningDemand(in ReasoningInput) ReasoningDemand {
	signals := 0
	if intent := in.Intent; intent != nil {
		if len(intent.Targets) >= 2 || len(intent.ExpectedChanges) >= 2 {
			signals++
		}
		// Every mutation contract carries at least a generic "observed change"
		// requirement. Only a check the request itself named adds reasoning:
		// the implicit requirement is what makes a mechanical rename verifiable,
		// not what makes it hard.
		if intent.BehavioralObjective || namedVerification(intent.Verification) {
			signals++
		}
		if intent.ConditionalMutation {
			signals++
		}
		// A mutation with no verifiable target or behavioural check is
		// ambiguous about scope. When it is more than a terse one-liner, the
		// model has to resolve what to change before it can act; that is
		// deliberation the demand estimate should fund.
		if intent.Kind == contract.ObjectiveMutation && intent.Ambiguous &&
			len(strings.Fields(intent.Objective)) >= 5 {
			signals++
		}
		if len(intent.RequiredFacets) >= 2 {
			signals++
		}
		if intent.ExecutionMode == contract.ExecutionRuntime {
			signals++
		}
		if len(intent.Verification) >= 2 {
			signals++
		}
		if grounding := intent.Grounding; grounding != nil {
			if len(grounding.Actions) >= 3 || len(grounding.Entities) >= 4 {
				signals++
			}
			// An unresolved dimension only adds reasoning when it changes what
			// may be executed. A merely unverifiable target ("this variable")
			// is handled by the completion contract, not by a deeper model
			// deliberation.
			if grounding.HasMaterialAmbiguity() {
				signals++
			}
			if len(grounding.Assumptions) >= 2 {
				signals++
			}
		}
		// Eight words is the point where the objective usually carries more
		// than one clause or deliverable. The old forty-word threshold was
		// almost unreachable from real extraction, leaving broad requests at
		// the lowest rung.
		if len(strings.Fields(intent.Objective)) >= 8 {
			signals++
		}
	}
	if in.Investigate {
		signals++
	}
	if in.OpenTodos >= 3 || in.OpenHypotheses >= 2 || in.UnresolvedQuestions >= 2 {
		signals++
	}
	switch {
	case signals >= 3:
		return ReasoningHigh
	case signals >= 1:
		return ReasoningModerate
	default:
		return ReasoningMinimal
	}
}

// namedVerification reports whether any requirement names a concrete check or
// scope, rather than the generic "something changed" requirement every mutation
// contract carries.
func namedVerification(requirements []contract.VerificationRequirement) bool {
	for _, requirement := range requirements {
		if requirement.Kind == contract.VerifyScope || requirement.EffectiveCheck() != contract.CheckAny {
			return true
		}
	}
	return false
}

// ClampReasoningDemand lowers a demand to what the run can afford.
//
// It only reduces. A high demand does not imply unlimited reasoning: a run with
// one remaining request or a nearly full context must not spend its last
// capacity thinking instead of answering. Unmetered dimensions are reported as
// -1 and impose no cap.
func ClampReasoningDemand(demand ReasoningDemand, in ReasoningInput) ReasoningDemand {
	demand = clampDemand(demand, in.RemainingTurns, in.RemainingModelCalls)
	if in.ContextWindow <= 0 || in.ContextUsed <= 0 {
		return demand
	}
	usedPercent := in.ContextUsed * 100 / in.ContextWindow
	switch {
	case usedPercent >= 90:
		return ReasoningMinimal
	case usedPercent >= 75 && demand == ReasoningHigh:
		return ReasoningModerate
	}
	return demand
}

// clampDemand applies the remaining-turn and remaining-model-call caps.
func clampDemand(demand ReasoningDemand, turns, calls int) ReasoningDemand {
	for _, remaining := range []int{turns, calls} {
		switch {
		case remaining == 1:
			return ReasoningMinimal
		case remaining > 1 && remaining <= 3 && demand == ReasoningHigh:
			demand = ReasoningModerate
		}
	}
	return demand
}

// ReasoningRequest names the authority that chose a request's reasoning
// configuration. It is diagnostic, not durable: AUTO is a policy and an
// explicit level is a preference, but a resolved native value belongs to one
// request.
type ReasoningRequest string

// Reasoning request sources.
const (
	// ReasoningAuto is the per-request demand policy.
	ReasoningAuto ReasoningRequest = "auto"
	// ReasoningExplicit is a human-selected native level.
	ReasoningExplicit ReasoningRequest = "explicit"
	// ReasoningOff asks the model to stop reasoning where it can.
	ReasoningOff ReasoningRequest = "off"
	// ReasoningDefault is a global or invocation policy with no role level.
	ReasoningDefault ReasoningRequest = "default"
)

// ReasoningResolution is one explainable reasoning decision.
//
// Requested names the source, Demand records the AUTO estimate (zero for fixed
// policies), Supported aliases the model's own ladder, and Enabled/Effort are
// the native configuration to send. Enabled means "send a reasoning setting",
// not "the model is thinking": a provider-native disable value is enabled in
// this sense so the request carries the provider's own off token.
//
// Supported is not copied. Callers must treat it as read-only.
type ReasoningResolution struct {
	Requested ReasoningRequest
	Demand    ReasoningDemand
	Model     string
	Supported []string
	Enabled   bool
	Effort    string
	Reason    string
}

// ResolveDemand maps an AUTO demand onto the model's native reasoning
// controls and explains the choice.
//
// Both values are omitted when the model publishes no safe value: a missing
// ladder is unknown capability, not an invitation to invent "medium". The
// ladder is the catalog's own ordered list, lowest first, so the selected value
// is always one the model advertises.
//
// A model whose reasoning is mandatory is never reported as disabled. When it
// publishes an effort ladder, its lowest rung is the closest available control
// and is sent as an enabled level, not as a disable value; only a mandatory
// model with no ladder omits the configuration.
func ResolveDemand(model ai.Model, demand ReasoningDemand) ReasoningResolution {
	resolution := ReasoningResolution{
		Requested: ReasoningAuto,
		Demand:    demand,
		Model:     model.Ref(),
		Supported: model.ReasoningEfforts,
	}
	ladder := model.ReasoningEfforts
	switch {
	case !model.Reasoning:
		resolution.Reason = "model exposes no reasoning control"
		return resolution
	case !demand.Valid():
		resolution.Reason = "unknown reasoning demand"
		return resolution
	}
	if demand == ReasoningMinimal {
		switch {
		case model.ReasoningMandatory && len(ladder) == 0:
			resolution.Reason = "model reasons regardless of an effort setting"
		case model.ReasoningDisable != "" && !model.ReasoningMandatory:
			resolution.Enabled = true
			resolution.Effort = model.ReasoningDisable
			resolution.Reason = "provider-native disable value"
		case len(ladder) == 0:
			resolution.Reason = "model publishes no effort ladder"
		default:
			resolution.Enabled = true
			resolution.Effort = ladder[0]
			if model.ReasoningMandatory {
				resolution.Reason = "lowest supported effort; model reasons regardless of an effort setting"
			} else {
				resolution.Reason = "lowest supported effort"
			}
		}
		return resolution
	}
	if len(ladder) == 0 {
		resolution.Reason = "model publishes no effort ladder"
		return resolution
	}
	resolution.Enabled = true
	switch demand {
	case ReasoningModerate:
		resolution.Effort = ladder[len(ladder)/2]
		resolution.Reason = "middle supported effort"
	case ReasoningHigh:
		resolution.Effort = ladder[len(ladder)-1]
		resolution.Reason = "highest supported effort"
	}
	return resolution
}

// ResolveExplicit validates a human-selected level against the model.
//
// A level the published ladder does not contain is omitted instead of sent:
// silently clamping it would spend a different amount of reasoning than the
// human asked for, and forwarding it would be rejected or ignored by the
// provider. The preference itself is not rewritten; if the user switches back
// to a model that exposes it, the level applies again.
//
// An empty ladder is unknown capability, not proof of absence. An explicit
// level is preserved in that case because the user named it and the model
// advertises a reasoning control; AUTO still omits, because AUTO may not
// invent a native value.
func ResolveExplicit(model ai.Model, level string) ReasoningResolution {
	return resolveFixed(model, ReasoningExplicit, level)
}

// ResolveOff asks the current model to stop reasoning. A published native
// disable value is used when one exists. A model with a published effort
// ladder reasons by default: omitting the field selects the provider default,
// which can be the heaviest level, so off selects the lowest rung instead.
// Thinking is opt-in for the Anthropic and Bedrock transports, where omitting
// the thinking block is already a true disable and no rung is sent.
func ResolveOff(model ai.Model) ReasoningResolution {
	return resolveFixed(model, ReasoningOff, "off")
}

// thinkingOptIn reports a transport that only reasons when the request asks it
// to. An omitted thinking block is already a true disable for these APIs, so
// translating off into an effort rung would enable a thinking budget instead.
func thinkingOptIn(api ai.API) bool {
	return api == ai.APIAnthropicMessages || api == ai.APIBedrockConverse
}

// resolveFixed is the one explicit/off mapping. Both paths must agree on what
// a model's ladder and disable value mean.
func resolveFixed(model ai.Model, requested ReasoningRequest, level string) ReasoningResolution {
	resolution := ReasoningResolution{
		Requested: requested,
		Model:     model.Ref(),
		Supported: model.ReasoningEfforts,
	}
	level = strings.ToLower(strings.TrimSpace(level))
	switch {
	case !model.Reasoning:
		resolution.Reason = "model exposes no reasoning control"
		return resolution
	case level == "":
		resolution.Reason = "no reasoning level requested"
		return resolution
	case level == "off":
		switch {
		case model.ReasoningMandatory && len(model.ReasoningEfforts) > 0:
			resolution.Enabled = true
			resolution.Effort = model.ReasoningEfforts[0]
			resolution.Reason = "lowest supported effort; model reasons regardless of an effort setting"
		case model.ReasoningMandatory:
			resolution.Reason = "model reasons regardless of an effort setting"
		case model.ReasoningDisable != "":
			resolution.Enabled = true
			resolution.Effort = model.ReasoningDisable
			resolution.Reason = "provider-native disable value"
		case thinkingOptIn(model.API):
			resolution.Reason = "omitted; thinking is opt-in for this transport"
		case len(model.ReasoningEfforts) > 0:
			resolution.Enabled = true
			resolution.Effort = model.ReasoningEfforts[0]
			resolution.Reason = "lowest supported effort; the model reasons by default"
		default:
			resolution.Reason = "omitted; model exposes no native disable"
		}
		return resolution
	}
	if native, ok := model.NativeEffort(level); ok {
		resolution.Enabled = true
		resolution.Effort = native
		resolution.Reason = "explicit level supported by the model"
		return resolution
	}
	if len(model.ReasoningEfforts) == 0 {
		// Unknown capability is not proof of absence. The model advertises a
		// reasoning control but publishes no ladder, so the human's explicit
		// value is preserved rather than silently dropped.
		resolution.Enabled = true
		resolution.Effort = level
		resolution.Reason = "explicit level preserved; model publishes no ladder"
		return resolution
	}
	resolution.Reason = "requested level is not in the model's ladder; omitted"
	return resolution
}

// ReasoningSetting maps a demand onto a model's native reasoning controls.
//
// It returns (enabled, effort). Both are omitted when the model publishes no
// safe value: a missing ladder is unknown capability, not an invitation to
// invent "medium". The ladder is the catalog's own ordered list, lowest first,
// so the selected value is always one the model advertises.
//
// A model whose reasoning is mandatory is never reported as disabled. When it
// publishes an effort ladder, its lowest rung is sent as an enabled level;
// only a mandatory model with no ladder omits the configuration.
func ReasoningSetting(model ai.Model, demand ReasoningDemand) (bool, string) {
	resolution := ResolveDemand(model, demand)
	return resolution.Enabled, resolution.Effort
}
