package agent

import (
	"strings"

	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// ReasoningFacts is the runtime evidence available before one provider
// request. It is deliberately neutral: the loop reports capacity, context, and
// the model that will answer, while the host owns the policy that maps work
// onto that model's effort ladder.
type ReasoningFacts struct {
	// Model is the model the request will be sent to. A handoff or a host
	// switch can move it between requests, so a policy that resolves against
	// this field cannot carry one model's native level onto another.
	Model ai.Model
	// RemainingTurns is the run's remaining model exchanges, or -1 when
	// unmetered.
	RemainingTurns int
	// RemainingModelCalls is the run's remaining provider requests, or -1.
	RemainingModelCalls int
	// ContextWindow is the model's total context, or zero when unknown.
	ContextWindow int
	// ContextUsed is the measured input cost of the request about to be sent.
	ContextUsed int
}

// ReasoningPolicy selects the thinking setting for one provider request.
//
// Returning (false, "") omits reasoning configuration. The policy is consulted
// immediately before each request, after the request shape and budget are
// known, so a host can lower effort for the last calls in a run or raise it as
// task evidence accumulates. It must not block: it runs on the request path.
type ReasoningPolicy func(ReasoningFacts) (enabled bool, effort string)

// SetReasoningPolicy installs the per-request reasoning selector, or nil to
// use the loop's configured setting. The policy is read before every provider
// request; it does not mutate the loop's stored configuration.
func (l *Loop) SetReasoningPolicy(policy ReasoningPolicy) {
	l.cfg.ReasoningPolicy = policy
}

// ReasoningApplied is the exact reasoning configuration the loop sent with
// its most recent provider request. It is diagnostic: the host's resolution is
// what it asked for, not proof of what crossed the wire.
type ReasoningApplied struct {
	// Model is the reference of the model the request named.
	Model string
	// Enabled reports whether a reasoning setting was sent.
	Enabled bool
	// Effort is the native effort value sent, or "" when none was.
	Effort string
}

// LastReasoning returns the configuration sent with the most recent request.
//
// A zero value means no request has been made since the loop was created. The
// mutex is only needed because the UI reads the trace while the request
// goroutine writes it.
func (l *Loop) LastReasoning() ReasoningApplied {
	l.reasoningMu.Lock()
	defer l.reasoningMu.Unlock()
	return l.lastReasoning
}

// recordReasoningApplied publishes the request-path truth for the next read.
func (l *Loop) recordReasoningApplied(model ai.Model, enabled bool, effort string) {
	l.reasoningMu.Lock()
	l.lastReasoning = ReasoningApplied{Model: model.Ref(), Enabled: enabled, Effort: effort}
	l.reasoningMu.Unlock()
}

// capabilityReasoning confines a resolved setting to the model's published
// native controls before it can reach a provider.
//
// A host policy, an invocation flag, or a persisted setting can outlive the
// model it was chosen for. An advertised ladder is authoritative: a value
// outside it is dropped rather than sent to be rejected or silently ignored.
// An empty ladder is unknown capability, not evidence that the value is
// invalid, so an explicit level survives it. A native disable value is always
// valid because it is the provider's own token.
func capabilityReasoning(model ai.Model, enabled bool, effort string) (bool, string) {
	if !enabled {
		return false, ""
	}
	if !model.Reasoning {
		return false, ""
	}
	effort = strings.TrimSpace(effort)
	if effort == "" {
		return true, ""
	}
	if native, ok := model.NativeEffort(effort); ok {
		return true, native
	}
	if len(model.ReasoningEfforts) == 0 {
		return true, effort
	}
	return false, ""
}

// RequestFacts reports the capacity and context a policy would see for the
// supplied conversation. It is the same measurement the loop uses before a
// request, so a host can make a turn-level initial decision without inventing
// a second context estimate.
func (l *Loop) RequestFacts(messages []Message) ReasoningFacts {
	return l.requestFacts(messages, l.model())
}

// requestFacts is the request path's view of the same measurement. The model is
// passed in so a policy and the request it governs cannot observe two different
// models when ModelFn changes.
func (l *Loop) requestFacts(messages []Message, model ai.Model) ReasoningFacts {
	facts := ReasoningFacts{Model: model, RemainingTurns: -1, RemainingModelCalls: -1}
	if l.budget != nil {
		snapshot := l.budget.Snapshot()
		facts.RemainingTurns = snapshot.Remaining.Turns
		facts.RemainingModelCalls = snapshot.Remaining.ModelCalls
	}
	window := model.ContextWindow
	if window <= 0 {
		return facts
	}
	measurement := l.measureContextFor(model, messages, window, l.cfg.Compaction)
	facts.ContextWindow = measurement.Window
	facts.ContextUsed = measurement.ContextTokens + measurement.SystemTokens +
		measurement.ToolTokens + measurement.TaskStateTokens
	return facts
}
