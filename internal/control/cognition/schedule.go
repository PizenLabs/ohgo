package cognition

import (
	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// Scheduler inputs derived from model capability are bounded slack on top of
// the built-in windows. The windows themselves never shrink for a weaker model
// and never drop a verification step: a model with a smaller execution
// envelope gets more bounded attempts to produce the same proof.
const (
	// smallEnvelopeVerificationSlack is added to the verification-boundary
	// turn window when the model's execution envelope is below the default.
	smallEnvelopeVerificationSlack = 2
	// smallEnvelopeProbeSlack is added to the read-only quarantine probe
	// budget for the same model class.
	smallEnvelopeProbeSlack = 1
)

// ScheduleForModel derives the projector's step budgets from the model's
// declared capability fields. Model differences are scheduler inputs — extra
// bounded turns and probes for a model whose per-call envelope is smaller —
// never a reason to lower the verification bar or let a model stop checking.
//
// A model with a small execution envelope enters degraded design mode: the
// repository-design evidence depth is reduced (broad survey and extra test
// reading are not demanded), while every safety invariant — mutation scope,
// post-change verification, failure handling, and process cleanup — remains
// unchanged. Degraded mode never fabricates a passing result.
//
// It reads only ai.Model capability fields; the model id, provider name, and
// any per-model table are deliberately ignored, so two models with the same
// declared capacity receive the same schedule.
func ScheduleForModel(model ai.Model) ProjectorOptions {
	options := DefaultProjectorOptions()
	envelope := agent.EnvelopeForModel(model)
	if envelope.MaxArgumentBytes > 0 && envelope.MaxArgumentBytes < agent.DefaultArgumentEnvelopeBytes {
		options.Degraded = true
		options.VerificationTurns += smallEnvelopeVerificationSlack
		options.QuarantineProbes += smallEnvelopeProbeSlack
	}
	return options
}
