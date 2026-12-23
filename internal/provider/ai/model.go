package ai

import "strings"

// Cost is the per-million-token price schedule for one model, in USD.
//
// A zero value means "price unknown" and yields a zero computed cost rather
// than a division or a fabricated number.
type Cost struct {
	Input      float64
	Output     float64
	CacheRead  float64
	CacheWrite float64
}

// Total returns the dollar cost of the given usage under this schedule.
func (c Cost) Total(u Usage) float64 {
	const m = 1_000_000.0
	return float64(u.Input)*c.Input/m +
		float64(u.Output)*c.Output/m +
		float64(u.CacheRead)*c.CacheRead/m +
		float64(u.CacheWrite)*c.CacheWrite/m
}

// API identifies the wire protocol a model speaks.
//
// The agent loop never branches on this; only providers do. A model whose API
// has no registered provider fails at resolve time with ErrNoProvider rather
// than at call time.
type API string

// Supported wire protocols.
const (
	// APIAnthropicMessages is the Anthropic Messages API.
	APIAnthropicMessages API = "anthropic-messages"
	// APIOpenAIChatCompletions is the OpenAI Chat Completions API.
	APIOpenAIChatCompletions API = "openai-chat-completions"
	// APIOpenAIResponses is the OpenAI Responses API.
	APIOpenAIResponses API = "openai-responses"
)

// Model is one addressable model on one provider.
//
// Capability fields are policy, not identity: they are resolved from the
// catalog's rule tree and must never be re-derived by string matching on the
// model id at a call site.
type Model struct {
	// ID is the provider-scoped model identifier, e.g. "claude-sonnet-4-5".
	ID string
	// Name is the human-readable display name, e.g. "Claude Sonnet 4.5".
	Name string
	// Provider is the provider key, e.g. "anthropic".
	Provider string
	// API selects the wire protocol.
	API API
	// BaseURL overrides the provider default when non-empty.
	BaseURL string
	// ContextWindow is the maximum total tokens the model accepts.
	ContextWindow int
	// ContextCeiling is the largest window the provider itself declares, when
	// that is larger than ContextWindow. A local runtime allocates its window
	// per request for memory safety, so ContextWindow may sit below the
	// model's trained limit; the ceiling is the bound that window may still
	// grow into when the request overhead needs it. Zero means ContextWindow
	// is the provider's own limit.
	ContextCeiling int
	// Local reports the model runs on this machine. It distinguishes a server
	// whose allocation the caller controls from a hosted API that already
	// allocates what it announces.
	Local bool
	// ParameterBillions is the model's parameter count in billions when the
	// local runtime publishes it. Zero means unknown. It is advisory input for
	// a capability note, never a capability gate.
	ParameterBillions float64
	// ContextAutomatic reports ContextWindow is a conservative fallback,
	// not discovered or user-verified metadata. Display-only.
	ContextAutomatic bool
	// MaxOutputTokens is the largest completion the model will emit.
	MaxOutputTokens int
	// MaxOutputAutomatic reports MaxOutputTokens is a conservative fallback.
	MaxOutputAutomatic bool
	// Cost is the price schedule.
	Cost Cost
	// Priced reports explicit pricing metadata backs Cost. A zero Cost with
	// Priced false is "price unknown", never "free"; a zero Cost with Priced
	// true is a verified free model.
	Priced bool
	// Reasoning reports whether the model accepts a thinking budget.
	Reasoning bool
	// ReasoningEfforts is the model's effort ladder, lowest first. Empty means
	// the provider publishes no ladder, not that reasoning is unsupported.
	ReasoningEfforts []string
	// ReasoningDisable is the provider-native effort value that explicitly
	// turns reasoning off. Empty means the provider exposes no such value, so
	// omitting the effort is the only disable.
	ReasoningDisable string
	// ReasoningMandatory reports a model that reasons whether or not an effort
	// is sent. A caller must not claim it disabled reasoning for this model.
	ReasoningMandatory bool
	// InputModalities lists the content kinds the model accepts, e.g. "text", "image".
	InputModalities []string
	// Tokenizer names the encoding family the catalog records for this model,
	// e.g. "o200k_base". Empty means no verified encoding is cataloged, so
	// counting uses the heuristic fallback.
	//
	// This is catalog data, not a model-identity branch: a row declares the
	// encoding and the tokens registry resolves it to an encoder when one is
	// installed.
	Tokenizer string
	// SessionHeader names the request header that carries a stable session ID
	// for providers that use one for routing or prompt caching. Empty means the
	// provider has no such header.
	//
	// This is catalog data, not a provider-name branch: gateways that require
	// the header name it in their metadata, and every transport applies it the
	// same way.
	SessionHeader string
}

// Ref returns the canonical provider/model-id reference for the model.
func (m Model) Ref() string { return Ref(m.Provider, m.ID) }

// Ref formats a provider/model-id reference from its parts.
//
// The reference is the inverse of the first-slash split used by every parser
// (catalog.Resolve, config.splitModel), so a model id that itself contains a
// slash — an OpenRouter id, for example — survives the round trip unchanged.
// The reference is persisted in session rows and in settings.Roles, so its
// shape is a compatibility contract: formatting one anywhere else is a second
// definition of that contract.
func Ref(provider, id string) string { return provider + "/" + id }

// SupportsImages reports whether the model accepts image content blocks.
func (m Model) SupportsImages() bool {
	for _, modality := range m.InputModalities {
		if modality == "image" {
			return true
		}
	}
	return false
}

// NativeEffort returns the model's own spelling of a supported reasoning
// value, or false when the model does not publish it.
//
// A provider-native disable value is a supported value: it is the token that
// turns reasoning off, not a thinking level. An empty ladder supports nothing,
// because an unpublished level is unknown capability rather than evidence
// that the provider accepts it. Callers that preserve an explicit level on an
// unknown ladder do so deliberately; this method only reports published
// capability.
func (m Model) NativeEffort(level string) (string, bool) {
	level = strings.TrimSpace(level)
	if level == "" {
		return "", false
	}
	if m.ReasoningDisable != "" && strings.EqualFold(level, m.ReasoningDisable) {
		return m.ReasoningDisable, true
	}
	for _, candidate := range m.ReasoningEfforts {
		if strings.EqualFold(strings.TrimSpace(candidate), level) {
			return strings.TrimSpace(candidate), true
		}
	}
	return "", false
}

// SupportsEffort reports whether the model publishes the level as one of its
// native reasoning values.
func (m Model) SupportsEffort(level string) bool {
	_, ok := m.NativeEffort(level)
	return ok
}

// Usage is the token accounting for one completed turn.
type Usage struct {
	Input      int
	Output     int
	CacheRead  int
	CacheWrite int
	// Reasoning is the subset of Output the provider reports as hidden
	// reasoning tokens. It stays zero when the provider does not distinguish
	// them, rather than being inferred from Output.
	Reasoning int
	// Total is Input + Output + CacheRead, excluding cache-write tokens which
	// are billed separately by most providers.
	Total int
}

// Cost returns the dollar cost of this usage under the model's price schedule.
func (u Usage) Cost(m Model) float64 {
	return m.Cost.Total(u)
}
