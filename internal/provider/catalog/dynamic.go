package catalog

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/state"
)

// dynamicCacheTTL bounds how long a fetched roster is trusted. A day matches
// gateway catalog churn without re-fetching on every launch; a failed refresh
// falls back to the stale file rather than failing, because yesterday's
// roster answers "what can I call" far better than an error does.
const dynamicCacheTTL = 24 * time.Hour

// discoverCacheSchema is the on-disk shape version of a roster cache.
//
// It exists so a future change to the cached record can be detected instead of
// decoded as valid-but-wrong: a cache written by a newer build is ignored and
// refetched rather than trusted. Version 2 records explicit-disable and
// mandatory reasoning facts; version 3 records the native protocol a gateway
// model speaks, because a version-2 cache would keep routing responses models
// through the Chat Completions bridge that loses their tool results; version 4
// records the local allocation facts, because a version-3 row has no ceiling
// and would keep a local model starved at the pre-allocation window.
const discoverCacheSchema = 4

// openRouterDiscoveryNote: OpenRouter's /models answers the OpenAI-compatible
// list shape with rich extensions (context_length, pricing per token,
// architecture modalities, supported_parameters, reasoning ladders). Entries
// are kept only when they can actually serve a chat turn here.

// discoverOpenRouter fetches the live roster. Models without tool support
// are skipped: the harness always offers tools, and a model that cannot take
// them fails at request time with a confusing provider error instead.
func discoverOpenRouter(ctx context.Context, client *http.Client, baseURL, apiKey string) ([]record, error) {
	entries, err := getModelEntries(ctx, client, baseURL+"/models", apiKey, ai.OpenRouterAttribution())
	if err != nil {
		return nil, err
	}
	var out []record
	for _, entry := range entries {
		id, _ := entry["id"].(string)
		if strings.TrimSpace(id) == "" {
			continue
		}
		if params, ok := entry["supported_parameters"].([]any); ok && !hasString(params, "tools") {
			continue
		}
		rec := recordFromOpenRouterEntry(id, "openrouter", entry)
		if rec.Context > 0 && rec.MaxTokens > 0 {
			out = append(out, rec)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// recordFromOpenRouterEntry maps one rich entry. Pricing is per token on the
// wire and per million here; a missing price is zero, not an error, because
// free models price at zero legitimately.
func recordFromOpenRouterEntry(id, provider string, entry map[string]any) record {
	rec := record{ID: id, Provider: provider, API: "openrouter", Route: "openai-chat-completions"}
	if name, _ := entry["name"].(string); name != "" {
		rec.Name = name
	} else {
		rec.Name = id
	}
	rec.Context = intPos(num(entry["context_length"]))
	top := mapOf(entry["top_provider"])
	rec.MaxTokens = intPos(num(top["max_completion_tokens"]))
	if rec.MaxTokens == 0 {
		rec.MaxTokens = rec.Context
	}
	pricing := mapOf(entry["pricing"])
	rec.Cost = costJSON{
		Input:      num(pricing["prompt"]) * 1_000_000,
		Output:     num(pricing["completion"]) * 1_000_000,
		CacheRead:  num(pricing["input_cache_read"]) * 1_000_000,
		CacheWrite: num(pricing["input_cache_write"]) * 1_000_000,
	}
	// Priced is presence, not value: free models price at zero legitimately,
	// while a missing pricing object is "unknown", never "free".
	rec.Priced = len(pricing) > 0
	arch := mapOf(entry["architecture"])
	modalities := stringsOf(arch["input_modalities"])
	if len(modalities) == 0 {
		if strings.Contains(strings.ToLower(strOf(arch["modality"])), "image") {
			modalities = []string{"text", "image"}
		} else {
			modalities = []string{"text"}
		}
	}
	rec.Input = modalities
	reasoning, hasReasoning := entry["reasoning"].(map[string]any)
	params, _ := entry["supported_parameters"].([]any)
	if hasReasoning || hasString(params, "reasoning") {
		rec.Reasoning = true
	}
	if hasReasoning {
		efforts := stringsOf(reasoning["supported_efforts"])
		switch {
		case len(efforts) > 0:
			rec.Thinking = &Thinking{Mode: "effort", Efforts: efforts}
		case mandatory(reasoning):
			// The model reasons regardless of the request. Recording that
			// fact keeps a caller from claiming it disabled thinking.
			rec.Thinking = &Thinking{Mode: "effort", Mandatory: true}
		case provider == "openrouter":
			// OpenRouter accepts an explicit "none" even when it publishes no
			// effort ladder, and otherwise reasons by default. This is a
			// provider capability, not a model-specific rule.
			rec.Thinking = &Thinking{Mode: "effort", Disable: "none"}
		}
	}
	return rec
}

// discoverGateway fetches an OpenCode gateway roster (zen or go) directly from
// its /models endpoint. Entries may be the current Console shape (limit/cost/
// api maps, used by the public models endpoint), rich OpenRouter-shaped
// entries, or minimal OpenAI ids. Bundled facts enrich rows the bundle knows,
// but they never gate the roster: every id upstream returns is served, and a
// minimal id with no bundled row is synthesized from documented defaults
// rather than dropped. A delayed aggregate snapshot must not hide a model the
// gateway already offers.
//
// Free-tier Zen models are dropped. Console serves them only to the OpenCode
// client; other harnesses get HTTP 403/429 even with a valid API key, so
// offering them would produce a runtime failure the picker could have
// prevented. Go's free models are included: Go serves them to outside clients.
func discoverGateway(ctx context.Context, client *http.Client, provider, baseURL, apiKey string, bundled map[string]record) ([]record, error) {
	entries, err := getModelEntries(ctx, client, baseURL+"/models", apiKey, nil)
	if err != nil {
		return nil, err
	}
	var out []record
	for _, entry := range entries {
		id, _ := entry["id"].(string)
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		rec, ok := gatewayRecord(id, provider, entry, bundled)
		if !ok {
			continue
		}
		inferGatewayFree(&rec)
		if gatewayRosterExcludes(provider, rec) {
			continue
		}
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// gatewayPolicy is the provider-scoped admission contract. It exists because
// the two OpenCode gateways are not interchangeable: Zen hides its
// client-restricted free tier, while Go fronts both paid and free models
// through one OpenAI-compatible chat endpoint.
type gatewayPolicy struct {
	// allowFree reports free models are callable through this provider.
	allowFree bool
	// native names upstream protocols this build speaks directly, so the
	// declared protocol endpoint is used instead of the gateway's chat bridge.
	native map[string]struct{}
	// bridged names upstream protocols the provider's chat route can serve
	// even though this build has no native adapter for that envelope.
	bridged map[string]struct{}
}

var (
	// opencodeZenPolicy hides the client-restricted free tier.
	opencodeZenPolicy = gatewayPolicy{}
	// opencodeGoPolicy admits free models and speaks the protocols it can.
	opencodeGoPolicy = gatewayPolicy{
		allowFree: true,
		native: map[string]struct{}{
			// A Responses model's tool result travels as a
			// function_call_output item. Go's Chat Completions translation of
			// that item delivered an empty output to the model, so these rows
			// must use the native endpoint.
			"responses": {},
		},
		bridged: map[string]struct{}{
			"generate-content": {},
		},
	}
)

// gatewayPolicyFor returns the admission policy for one gateway provider.
//
// Go speaks OpenAI Responses natively and bridges Google generate-content
// through its OpenAI-compatible route; Zen does neither. Neither has an adapter
// for System One decisions or embeddings, so an entry that declares only those
// is rejected.
func gatewayPolicyFor(provider string) gatewayPolicy {
	if provider == "opencode-go" {
		return opencodeGoPolicy
	}
	return opencodeZenPolicy
}

// excludes reports a row this provider cannot offer. Zen's free tier is
// restricted to the OpenCode client; Go serves free models to outside clients.
func (p gatewayPolicy) excludes(rec record) bool {
	return !p.allowFree && rec.Priced && freeRecord(rec)
}

// gatewayRecord resolves one upstream gateway entry, preferring the facts the
// entry itself publishes, then bundled facts for the same id, and finally a
// synthesized text model so an unknown id still appears in the picker.
func gatewayRecord(id, provider string, entry map[string]any, bundled map[string]record) (record, bool) {
	if rec, ok := recordFromGatewayEntry(id, provider, entry); ok {
		return rec, true
	}
	// An entry that names only an unsupported envelope cannot be called by
	// this build; synthesizing a chat route would send a request it rejects.
	apiName, route, baseURL, ok := gatewayRoute(provider, entry)
	if !ok {
		return record{}, false
	}
	// Metadata-poor rows still keep the protocol they declare. A minimal
	// responses entry must not regress to the chat bridge merely because it
	// omits limits or capabilities.
	applyRoute := func(rec record) record {
		rec.Provider = provider
		rec.API, rec.Route, rec.BaseURL = apiName, route, baseURL
		return rec
	}
	rich := recordFromOpenRouterEntry(id, provider, entry)
	if rich.Context > 0 && rich.MaxTokens > 0 {
		return applyRoute(rich), true
	}
	if ref, ok := bundled[id]; ok {
		return applyRoute(ref), true
	}
	return applyRoute(synthesizedGatewayRecord(id, provider, entry)), true
}

// gatewayRoute resolves the wire route this build will use for an entry.
//
// A direct chat-completions or messages declaration keeps its own base URL. A
// natively supported protocol (Go's responses) keeps the declared protocol
// endpoint and gets its own transport; a protocol the gateway only serves
// through translation (generate-content) uses the provider's standard
// OpenAI-compatible base. An entry with no api map keeps the standard route by
// default.
func gatewayRoute(provider string, entry map[string]any) (apiName, route, baseURL string, ok bool) {
	apis := mapOf(entry["api"])
	if len(apis) == 0 {
		return "openai-completions", "openai-chat-completions", "", true
	}
	if chat := mapOf(apis["chat-completions"]); len(chat) > 0 {
		return "openai-completions", "openai-chat-completions", strings.TrimSpace(strOf(chat["base_url"])), true
	}
	if messages := mapOf(apis["messages"]); len(messages) > 0 {
		// AnthropicProvider appends /v1/messages, so the catalog base stops
		// at the version root rather than repeating it.
		base := strings.TrimSuffix(strings.TrimRight(strOf(messages["base_url"]), "/"), "/v1")
		return "anthropic-messages", "", base, true
	}
	policy := gatewayPolicyFor(provider)
	for _, native := range []string{"responses"} {
		if _, declared := apis[native]; !declared {
			continue
		}
		if _, supported := policy.native[native]; supported {
			// The declared base is the protocol root; the Responses transport
			// appends /responses. Keeping it also means the provider's session
			// header and endpoint override still apply.
			return "openai-responses", "openai-responses", strings.TrimSpace(strOf(mapOf(apis[native])["base_url"])), true
		}
	}
	for _, bridged := range []string{"generate-content"} {
		if _, declared := apis[bridged]; !declared {
			continue
		}
		if _, supported := policy.bridged[bridged]; supported {
			// Empty base URL lets the provider's catalog base fill in: the
			// declared base points at the upstream protocol root, not the
			// gateway's chat route.
			return "openai-completions", "openai-chat-completions", "", true
		}
	}
	return "", "", "", false
}

// gatewayFallbackContext and gatewayFallbackOutput are the conservative facts
// a synthesized gateway row carries. They are not claims about the upstream
// model; they keep compaction and output limits usable until the provider
// publishes precise values.
const (
	gatewayFallbackContext = 128000
	gatewayFallbackOutput  = 8192
)

// synthesizedGatewayRecord builds the minimum callable row for an upstream id
// that carries no usable metadata. The OpenAI Chat route is the gateway's
// default transport; pricing and reasoning facts present in the entry are
// preserved, and any explicit limit wins over the fallback.
func synthesizedGatewayRecord(id, provider string, entry map[string]any) record {
	rich := recordFromOpenRouterEntry(id, provider, entry)
	name := rich.Name
	if name == "" {
		name = id
	}
	rec := record{
		ID: id, Name: name, Provider: provider,
		API: "openai-completions", Route: "openai-chat-completions",
		Context: gatewayFallbackContext, MaxTokens: gatewayFallbackOutput,
		Input: []string{"text"},
	}
	limit := mapOf(entry["limit"])
	if contextWindow := intPos(num(limit["context"])); contextWindow > 0 {
		rec.Context = contextWindow
	}
	if maxTokens := intPos(num(limit["output"])); maxTokens > 0 {
		rec.MaxTokens = maxTokens
	}
	if rich.Context > 0 {
		rec.Context = rich.Context
	}
	if rich.MaxTokens > 0 {
		rec.MaxTokens = rich.MaxTokens
	}
	if rec.MaxTokens > rec.Context {
		rec.MaxTokens = rec.Context
	}
	if len(rich.Input) > 0 {
		rec.Input = rich.Input
	}
	if costText, priced := mapOf(entry["cost"])["text"].(map[string]any); priced {
		input := mapOf(costText["input"])
		output := mapOf(costText["output"])
		cache := mapOf(input["cache"])
		rich.Cost = costJSON{
			Input:      num(input["price"]),
			Output:     num(output["price"]),
			CacheRead:  num(cache["read"]),
			CacheWrite: num(cache["write"]),
		}
		rich.Priced = true
	}
	rec.Cost = rich.Cost
	rec.Priced = rich.Priced
	rec.Reasoning = rich.Reasoning
	rec.Thinking = rich.Thinking
	inferGatewayReasoning(&rec, entry, rec.API)
	return rec
}

// inferGatewayFree marks a gateway row as verified free when the upstream
// payload prices its prompt and completion at zero, or when the id/name names
// it free (the gateway's own free-tier convention). The first is monetary
// evidence; the second is the only signal a minimal model list carries.
func inferGatewayFree(rec *record) {
	lower := strings.ToLower(rec.ID + " " + rec.Name)
	namedFree := strings.Contains(lower, "free")
	switch {
	case namedFree:
		rec.Priced = true
		rec.Cost = costJSON{}
	case rec.Priced && rec.Cost.Input == 0 && rec.Cost.Output == 0:
		// Prompt and completion are both zero: the published schedule is a
		// free tier, so cache pricing cannot turn it into a paid row.
		rec.Cost = costJSON{}
	}
}

// gatewayRosterExcludes reports a row this harness cannot call. Only Zen has
// a free tier restricted to the OpenCode client; Go free models are available
// to other harnesses.
func gatewayRosterExcludes(provider string, rec record) bool {
	if provider != "opencode-zen" && provider != "opencode-go" {
		return false
	}
	return gatewayPolicyFor(provider).excludes(rec)
}

// recordFromGatewayEntry maps the current OpenCode Console model shape.
//
// It prefers Chat Completions for a model that names both protocols because
// that is the cheaper transport for OpenAI-family models; an Anthropic-only row
// keeps its native Messages route. A Responses row keeps its native endpoint on
// Go, while a Google generate-content row is routed through Go's
// OpenAI-compatible bridge. Zen rejects both because it advertises neither
// route.
func recordFromGatewayEntry(id, provider string, entry map[string]any) (record, bool) {
	apiName, route, baseURL, ok := gatewayRoute(provider, entry)
	if !ok {
		return record{}, false
	}

	limit := mapOf(entry["limit"])
	contextWindow := intPos(num(limit["context"]))
	maxTokens := intPos(num(limit["output"]))
	if maxTokens == 0 {
		maxTokens = contextWindow
	}
	modalities := gatewayModalities(mapOf(entry["modalities"])["input"])
	if contextWindow <= 0 || maxTokens <= 0 || maxTokens > contextWindow || len(modalities) == 0 {
		return record{}, false
	}

	name := strings.TrimSpace(strOf(entry["name"]))
	if name == "" {
		name = id
	}
	rec := record{
		ID: id, Name: name, API: apiName, Provider: provider,
		Route: route, BaseURL: baseURL,
		Context: contextWindow, MaxTokens: maxTokens,
		Input: modalities,
	}

	costText, priced := mapOf(entry["cost"])["text"].(map[string]any)
	rec.Priced = priced
	if priced {
		cost := mapOf(costText)
		input := mapOf(cost["input"])
		output := mapOf(cost["output"])
		cache := mapOf(input["cache"])
		rec.Cost = costJSON{
			Input:      num(input["price"]),
			Output:     num(output["price"]),
			CacheRead:  num(cache["read"]),
			CacheWrite: num(cache["write"]),
		}
	}

	capabilities := mapOf(entry["capabilities"])
	reasoning := mapOf(capabilities["reasoning"])
	supported, _ := reasoning["supported"].(bool)
	rec.Reasoning = supported
	if supported {
		rec.Thinking = gatewayThinking(apiName, stringsOf(reasoning["effort"]))
	}
	inferGatewayReasoning(&rec, entry, apiName)
	return rec, true
}

// inferGatewayReasoning fills reasoning capability for discovery rows whose
// upstream payload omits the Console capabilities object.
//
// It prefers explicit metadata (capabilities.reasoning, reasoning/thinking
// flags, supported_parameters) and falls back to the model's published family
// markers. Inference only ever adds a capability claim; an explicit
// supported:false stays authoritative.
func inferGatewayReasoning(rec *record, entry map[string]any, apiName string) {
	if rec.Reasoning {
		if rec.Thinking == nil {
			rec.Thinking = gatewayThinking(apiName, nil)
		}
		return
	}
	if supported, known, efforts := gatewayReasoningFacts(entry); known {
		if !supported {
			return
		}
		rec.Reasoning = true
		rec.Thinking = gatewayThinking(apiName, efforts)
		return
	}
	if gatewayReasoningName(rec) {
		rec.Reasoning = true
		rec.Thinking = gatewayThinking(apiName, nil)
	}
}

// gatewayReasoningFacts reads the provider-published reasoning signals. known
// reports that the entry made an explicit support decision in either
// direction; when it did, a family-name heuristic must not override it.
func gatewayReasoningFacts(entry map[string]any) (supported, known bool, efforts []string) {
	capabilities := mapOf(entry["capabilities"])
	if reasoning, ok := capabilities["reasoning"].(map[string]any); ok {
		if flag, present := reasoning["supported"].(bool); present {
			return flag, true, stringsOf(reasoning["effort"])
		}
	}
	for _, key := range []string{"reasoning", "thinking"} {
		switch value := entry[key].(type) {
		case bool:
			return value, true, nil
		case map[string]any:
			return true, true, stringsOf(value["supported_efforts"])
		}
	}
	for _, parameter := range stringsOf(entry["supported_parameters"]) {
		switch parameter {
		case "reasoning", "include_reasoning":
			return true, true, nil
		}
	}
	return false, false, nil
}

// gatewayReasoningName recognizes reasoning families when the roster carries
// no capability metadata at all. It is a family signal, not an allowlist:
// the model still has to come from the provider's live list.
func gatewayReasoningName(rec *record) bool {
	haystack := strings.ToLower(rec.ID + " " + rec.Name)
	for _, marker := range []string{
		"savant", "qwen3", "qwen4", "deepseek-r1", "minimax-m", "step-",
		"thinking", "reasoner",
	} {
		if strings.Contains(haystack, marker) {
			return true
		}
	}
	for _, marker := range []string{"o1", "o3", "o4"} {
		for _, bounded := range []string{
			" " + marker, "-" + marker, "/" + marker, "_" + marker,
		} {
			if strings.Contains(haystack, bounded) {
				return true
			}
		}
		if strings.HasPrefix(haystack, marker) {
			return true
		}
	}
	return false
}

// gatewayThinking turns the published effort ladder into the catalog shape.
//
// "none" is an explicit disable value, not an effort to offer alongside the
// ladder. A reasoning model that publishes no ladder still accepts the common
// budget names through the gateway, so it gets the same broad ladder bundled
// rows use rather than a fabricated per-model claim.
func gatewayThinking(apiName string, efforts []string) *Thinking {
	if apiName == "anthropic-messages" {
		return &Thinking{Mode: "budget", Efforts: []string{"minimal", "low", "medium", "high", "xhigh"}}
	}
	var ladder []string
	disable := ""
	for _, effort := range efforts {
		if effort == "none" {
			disable = "none"
			continue
		}
		if effort != "" {
			ladder = append(ladder, effort)
		}
	}
	if len(ladder) == 0 {
		ladder = []string{"minimal", "low", "medium", "high", "xhigh", "max"}
	}
	return &Thinking{Mode: "effort", Efforts: ladder, Disable: disable}
}

// gatewayModalities normalizes Console's media types to the block kinds this
// transport can send. Video, audio, and documents are not sendable yet, so
// naming them would promise input the request cannot carry.
func gatewayModalities(value any) []string {
	var out []string
	images := false
	for _, modality := range stringsOf(value) {
		switch {
		case modality == "text":
			out = append(out, "text")
		case strings.HasPrefix(modality, "image"):
			images = true
		}
	}
	if images {
		out = append(out, "image")
	}
	return out
}

// discoverOllama lists local or cloud models via /api/tags, enriching each
// with /api/show caps. Show failures fall back per id rather than failing
// the roster: one undocumented model must not hide every installed one.
func discoverOllama(ctx context.Context, client *http.Client, provider, nativeBase, apiKey string) ([]record, error) {
	var tags struct {
		Models []struct {
			Name  string `json:"name"`
			Model string `json:"model"`
		} `json:"models"`
	}
	if err := getJSON(ctx, client, nativeBase+"/api/tags", apiKey, &tags, nil); err != nil {
		return nil, err
	}
	var out []record
	for _, entry := range tags.Models {
		id := strings.TrimSpace(entry.Model)
		if id == "" {
			id = strings.TrimSpace(entry.Name)
		}
		if id == "" {
			continue
		}
		name := strings.TrimSpace(entry.Name)
		if name == "" {
			name = id
		}
		local := provider == localOllamaProvider
		meta := showOllamaModel(ctx, client, nativeBase, apiKey, id, local)
		rec := record{
			ID: id, Name: name, Provider: provider,
			API: "ollama-chat", Route: "ollama-chat",
			Context: meta.context, ContextCeiling: meta.ceiling,
			Local: local, Parameters: meta.parameters,
			MaxTokens: meta.maxTokens,
			Reasoning: meta.reasoning, Input: meta.input,
		}
		if provider == "ollama-cloud" && ollamaOutputCapped(id) {
			// Pinned upstream (ollama/ollama#16890): these deployments reject
			// num_predict above 65536 with HTTP 400 despite advertising
			// wider windows. The ceiling replaces the default output cap,
			// never the discovered window. The cap travels with the record,
			// not the code.
			rec.MaxTokens = min(rec.Context, 65_536)
		}
		if rec.MaxTokens > rec.Context {
			rec.MaxTokens = rec.Context
		}
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// ollamaOutputCapped names the deployments enforcing a 65536 output ceiling
// below their advertised window, by untagged base id.
func ollamaOutputCapped(id string) bool {
	base := id
	if i := strings.Index(id, ":"); i > 0 {
		base = id[:i]
	}
	return base == "deepseek-v4-flash" || base == "deepseek-v4-pro"
}

// ollamaMeta is one model's resolved capabilities.
type ollamaMeta struct {
	context    int
	ceiling    int
	parameters float64
	maxTokens  int
	reasoning  bool
	input      []string
}

// localOllamaProvider names the Ollama provider whose runtime allocates its
// context window per request on this machine. ollama-cloud's window is the
// deployment's, not the caller's, so it is never bounded or expanded here.
const localOllamaProvider = "ollama"

// showOllamaModel resolves one model's caps via /api/show, falling back to
// the documented defaults (128k window, 8192 output) when the endpoint is
// unavailable or omits them. A nil client means the default one, matching
// getJSON: every production caller passes nil, and a reachable /api/tags
// followed by a nil dereference here is a startup panic, not a fallback.
//
// local selects the allocation policy: the runtime then reports the window it
// will actually ask the server for, bounded by the machine, and keeps the
// model's trained window as the ceiling a request may still expand into.
func showOllamaModel(ctx context.Context, client *http.Client, nativeBase, apiKey, id string, local bool) ollamaMeta {
	if client == nil {
		client = &http.Client{}
	}
	fallback := ollamaMeta{context: 128_000, maxTokens: 8192, input: []string{"text"}}
	body, _ := json.Marshal(map[string]string{"model": id})
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, nativeBase+"/api/show", bytes.NewReader(body))
	if err != nil {
		return localOllamaMeta(fallback, local)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	if apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := client.Do(httpReq)
	if err != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if resp != nil {
			_ = resp.Body.Close()
		}
		return localOllamaMeta(fallback, local)
	}
	defer func() { _ = resp.Body.Close() }()
	var payload struct {
		Capabilities []string       `json:"capabilities"`
		ModelInfo    map[string]any `json:"model_info"`
		Details      struct {
			ParameterSize string `json:"parameter_size"`
		} `json:"details"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return localOllamaMeta(fallback, local)
	}
	meta := fallback
	if window := ollamaContextWindow(payload.ModelInfo); window > 0 {
		meta.context = window
		meta.maxTokens = min(window, 8192)
	}
	meta.parameters = parameterBillions(payload.Details.ParameterSize)
	for _, cap := range payload.Capabilities {
		switch cap {
		case "thinking":
			meta.reasoning = true
		case "vision":
			meta.input = []string{"text", "image"}
		}
	}
	return localOllamaMeta(meta, local)
}

// localOllamaMeta applies the local allocation policy to one resolved model.
//
// The policy runs after every path, including the fallback: a server that
// cannot answer /api/show still gets the same memory bound, so the client
// budget and the allocation it requests never depend on discovery succeeding.
func localOllamaMeta(meta ollamaMeta, local bool) ollamaMeta {
	if !local {
		return meta
	}
	meta.context, meta.ceiling = localContextAllocation(meta.context,
		localContextCeiling(os.Getenv(localCeilingEnv), availableMemory()))
	meta.maxTokens = min(meta.context, 8192)
	return meta
}

// parameterBillions parses a runtime's parameter-size label ("1.5B", "480b")
// into billions. A label with no number, or a mixture ("8x7B"), stays unknown
// rather than becoming a guess the advisory would report as measured.
func parameterBillions(label string) float64 {
	value := strings.TrimSpace(label)
	digits, ok := strings.CutSuffix(value, "B")
	if !ok {
		digits, ok = strings.CutSuffix(value, "b")
	}
	if !ok {
		return 0
	}
	billions, err := strconv.ParseFloat(strings.TrimSpace(digits), 64)
	if err != nil || billions <= 0 {
		return 0
	}
	return billions
}

// ollamaContextWindow scans model_info for a positive context-length field,
// matching upstream's key set.
func ollamaContextWindow(info map[string]any) int {
	for key, value := range info {
		if !isFloat(value) || num(value) <= 0 {
			continue
		}
		if strings.HasSuffix(key, ".context_length") || strings.HasSuffix(key, ".num_ctx") || strings.HasSuffix(key, ".context_window") {
			return int(num(value))
		}
	}
	return 0
}

// getModelEntries fetches an OpenAI-compatible models list, accepting both
// the rich extension shape and the minimal {id} shape.
func getModelEntries(ctx context.Context, client *http.Client, url, apiKey string, headers map[string]string) ([]map[string]any, error) {
	var payload struct {
		Data []map[string]any `json:"data"`
	}
	if err := getJSON(ctx, client, url, apiKey, &payload, headers); err != nil {
		return nil, err
	}
	return payload.Data, nil
}

// getJSON performs an authenticated GET with a bearer key when non-empty.
func getJSON(ctx context.Context, client *http.Client, url, apiKey string, target any, headers map[string]string) error {
	if client == nil {
		client = &http.Client{}
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("catalog: request %s: %w", url, err)
	}
	httpReq.Header.Set("Accept", "application/json")
	for key, value := range headers {
		httpReq.Header.Set(key, value)
	}
	if apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return fmt.Errorf("catalog: get %s: %w", url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case 401, 403:
		return fmt.Errorf("catalog: %s rejected the credential (HTTP %d)", url, resp.StatusCode)
	case 429:
		return fmt.Errorf("catalog: %s rate-limited discovery (HTTP 429)", url)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("catalog: %s answered HTTP %d", url, resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(target); err != nil {
		return fmt.Errorf("catalog: decode %s: %w", url, err)
	}
	return nil
}

// discoverCache is the on-disk roster.
type discoverCache struct {
	// SchemaVersion is the shape version the file was written with. Zero is a
	// file from before the field existed.
	SchemaVersion int       `json:"schema_version"`
	FetchedAt     time.Time `json:"fetched_at"`
	// Source records how the roster was obtained. A written cache is always a
	// successful live fetch; older files omit it and are treated as live.
	Source string `json:"source,omitempty"`
	// Added and Removed are the roster differences this fetch produced
	// against the previous cached roster. They are recorded once, at write
	// time, so a picker can report what a refresh changed without keeping a
	// second in-memory history.
	Added   int      `json:"added,omitempty"`
	Removed int      `json:"removed,omitempty"`
	Models  []record `json:"models"`
}

// Sync sources. A provider is "live" while its cached roster is inside the
// trust window, "cached" when the only roster on disk is stale, and
// "fallback" when no live fetch has ever succeeded and bundled rows answer.
const (
	SyncSourceLive     = "live"
	SyncSourceCached   = "cached"
	SyncSourceFallback = "fallback"
)

// ProviderSyncState describes one provider's roster provenance without
// touching the network.
type ProviderSyncState struct {
	// Provider is the provider key.
	Provider string
	// Models is the number of rows the provider currently serves: cached live
	// rows when present, else bundled fallback rows.
	Models int
	// LastSyncedAt is when the cached roster was fetched. Zero for fallback.
	LastSyncedAt time.Time
	// Age is how long ago LastSyncedAt was. Zero for fallback.
	Age time.Duration
	// Fresh reports the cached roster is inside the trust window.
	Fresh bool
	// Source is "live", "cached", or "fallback".
	Source string
	// Added and Removed are the differences the last successful fetch
	// produced, or zero for fallback rows.
	Added   int
	Removed int
}

// CatalogSyncState aggregates every dynamic provider's provenance.
type CatalogSyncState struct {
	// LastSyncedAt is the newest successful provider fetch, or zero.
	LastSyncedAt time.Time
	// Source is "live" only when every dynamic provider is fresh; otherwise
	// "cached" when any live roster exists, else "fallback".
	Source string
	// Added and Removed sum the last successful fetch differences.
	Added   int
	Removed int
	// Providers lists each dynamic provider's state in catalog order.
	Providers []ProviderSyncState
}

// RefreshTarget names one provider fetch a forced refresh should perform.
type RefreshTarget struct {
	// Provider is the provider key whose protocol discovery speaks.
	Provider string
	// BaseURL overrides the provider's default endpoint.
	BaseURL string
	// APIKey authenticates the roster request. Public metadata endpoints
	// accept an empty key.
	APIKey string
}

// ProviderRefresh is one provider's outcome from a forced refresh.
type ProviderRefresh struct {
	// Provider is the provider key.
	Provider string
	// Models is the resulting roster size: the new live count on success, the
	// preserved cached/fallback count on failure.
	Models int
	// Added and Removed are the roster differences on success.
	Added   int
	Removed int
	// LastSyncedAt is the last successful sync behind the served rows.
	LastSyncedAt time.Time
	// Source is "live", "cached", or "fallback".
	Source string
	// Failed reports the fetch failed and the previous roster was preserved.
	Failed bool
	// Err carries the fetch failure. Nil on success.
	Err error
}

// RefreshReport summarizes one forced refresh across providers.
type RefreshReport struct {
	// Providers is one outcome per target, in target order.
	Providers []ProviderRefresh
	// Added and Removed sum the successful providers' differences.
	Added   int
	Removed int
	// Failed counts providers whose fetch failed.
	Failed int
	// SyncedAt is the newest successful fetch time, or zero when every
	// target failed. A failure-only refresh must not claim a fresh sync.
	SyncedAt time.Time
}

// cacheSchemaCompatible reports whether a cache file's shape is one this build
// can read. Zero (pre-version) and the current version are accepted; anything
// else is treated as absent so it is refetched rather than mis-decoded.
func cacheSchemaCompatible(version int) bool {
	return version == 0 || version == discoverCacheSchema
}

// cachePath locates the roster file under the machine-level cache. Tests
// redirect HOME, which UserHomeDir follows, so no extra seam is needed.
func cachePath(provider string) (string, error) {
	return state.Path("cache", provider+"-models.json")
}

// readCacheFile reads and validates the on-disk roster shape. A broken or
// newer-schema file reads as absent: it must never outrank discovery.
func readCacheFile(provider string) (discoverCache, bool) {
	path, err := cachePath(provider)
	if err != nil {
		return discoverCache{}, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return discoverCache{}, false
	}
	var cached discoverCache
	if err := json.Unmarshal(raw, &cached); err != nil {
		return discoverCache{}, false
	}
	if !cacheSchemaCompatible(cached.SchemaVersion) {
		return discoverCache{}, false
	}
	if len(cached.Models) == 0 {
		return discoverCache{}, false
	}
	return cached, true
}

// readCache returns a fresh roster, or nil when missing, stale, or broken.
// A broken cache reads as absent: yesterday's bytes must never outrank
// today's discovery, and a corrupt file must not fail resolution.
func readCache(provider string) []record {
	cached, ok := readCacheFile(provider)
	if !ok || time.Since(cached.FetchedAt) > dynamicCacheTTL {
		return nil
	}
	return cached.Models
}

// readStaleCache returns any parseable roster regardless of age: the offline
// fallback of last resort.
func readStaleCache(provider string) []record {
	cached, ok := readCacheFile(provider)
	if !ok {
		return nil
	}
	return cached.Models
}

// rosterDiff counts ids added and removed between two rosters.
func rosterDiff(previous, next []record) (added, removed int) {
	before := make(map[string]struct{}, len(previous))
	for _, rec := range previous {
		before[rec.ID] = struct{}{}
	}
	after := make(map[string]struct{}, len(next))
	for _, rec := range next {
		if _, seen := after[rec.ID]; seen {
			continue
		}
		after[rec.ID] = struct{}{}
		if _, ok := before[rec.ID]; !ok {
			added++
		}
	}
	for id := range before {
		if _, ok := after[id]; !ok {
			removed++
		}
	}
	return added, removed
}

// writeCache persists a roster best-effort, recording its provenance and the
// difference against the roster it replaces. A cache failure must never fail
// the resolution it was meant to speed up, so the computed differences are
// returned even when the file cannot be written.
func writeCache(provider string, models []record) (added, removed int) {
	added, removed = rosterDiff(readStaleCache(provider), models)
	path, err := cachePath(provider)
	if err != nil {
		return added, removed
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return added, removed
	}
	raw, err := json.Marshal(discoverCache{
		SchemaVersion: discoverCacheSchema,
		FetchedAt:     time.Now(),
		Source:        SyncSourceLive,
		Added:         added,
		Removed:       removed,
		Models:        models,
	})
	if err != nil {
		return added, removed
	}
	_ = os.WriteFile(path, raw, 0o644)
	return added, removed
}

// CacheStatus reports the on-disk roster for a provider: how many rows, how
// old, and whether it is within the trust window. Zero rows reads as absent.
func CacheStatus(provider string) (count int, age time.Duration, fresh bool) {
	state := ProviderSyncStatus(provider)
	if state.Source == SyncSourceFallback {
		return 0, 0, false
	}
	return state.Models, state.Age, state.Fresh
}

// ProviderSyncStatus reports one provider's stored roster and provenance
// without touching the network. A provider with no live roster falls back to
// its bundled rows.
func ProviderSyncStatus(provider string) ProviderSyncState {
	state := ProviderSyncState{Provider: provider, Source: SyncSourceFallback}
	if cached, ok := readCacheFile(provider); ok {
		state.Models = len(cached.Models)
		state.LastSyncedAt = cached.FetchedAt
		state.Age = time.Since(cached.FetchedAt)
		state.Fresh = state.Age <= dynamicCacheTTL
		state.Added, state.Removed = cached.Added, cached.Removed
		state.Source = SyncSourceCached
		if state.Fresh {
			state.Source = SyncSourceLive
		}
		return state
	}
	if bundled, err := ListForProvider(provider); err == nil {
		state.Models = len(bundled)
	}
	return state
}

// CatalogSyncStatus aggregates every dynamic provider's provenance. The
// overall source is live only when every dynamic provider is fresh, matching
// what the picker may truthfully claim.
func CatalogSyncStatus() CatalogSyncState {
	providers := DynamicProviders()
	state := CatalogSyncState{Source: SyncSourceFallback, Providers: make([]ProviderSyncState, 0, len(providers))}
	live, known := 0, 0
	for _, provider := range providers {
		providerState := ProviderSyncStatus(provider)
		state.Providers = append(state.Providers, providerState)
		if providerState.LastSyncedAt.IsZero() {
			continue
		}
		known++
		state.Added += providerState.Added
		state.Removed += providerState.Removed
		if state.LastSyncedAt.Before(providerState.LastSyncedAt) {
			state.LastSyncedAt = providerState.LastSyncedAt
		}
		if providerState.Fresh {
			live++
		}
	}
	switch {
	case len(providers) > 0 && live == len(providers):
		state.Source = SyncSourceLive
	case known > 0:
		state.Source = SyncSourceCached
	}
	return state
}

// discoverAndReplace fetches one provider's roster and, on a valid non-empty
// response, replaces that provider's cached roster completely. An empty,
// malformed, or failed response is an error and leaves the previous cache
// untouched: a provider outage must never empty a usable list.
func discoverAndReplace(ctx context.Context, client *http.Client, provider, baseURL, apiKey string) ([]ai.Model, int, int, error) {
	records, err := fetchRoster(ctx, client, provider, baseURL, apiKey)
	if err != nil {
		return nil, 0, 0, err
	}
	valid, models, err := validatedRoster(provider, records)
	if err != nil {
		return nil, 0, 0, err
	}
	if len(models) == 0 {
		return nil, 0, 0, fmt.Errorf("catalog: %s returned an empty model list", provider)
	}
	added, removed := writeCache(provider, valid)
	return models, added, removed, nil
}

// DiscoverModelsFresh bypasses a fresh cache and fetches the live roster,
// persisting it on success. On failure it returns the stale cache when one
// exists (with the fetch error), so browsing degrades to cached rows rather
// than to nothing. Callers that need to distinguish must check the error.
func DiscoverModelsFresh(ctx context.Context, client *http.Client, provider, baseURL, apiKey string) ([]ai.Model, error) {
	models, _, _, err := discoverAndReplace(ctx, client, provider, baseURL, apiKey)
	if err != nil {
		if stale := readStaleCache(provider); stale != nil {
			if staleModels, convErr := toModels(provider, stale); convErr == nil && len(staleModels) > 0 {
				return staleModels, err
			}
		}
		return nil, err
	}
	return models, nil
}

// RefreshProviders force-fetches every target and replaces each successful
// provider's roster authoritatively. A failed provider keeps its previous
// cached rows and records the error; successful siblings are unaffected.
//
// This is the single refresh seam behind /model: callers get per-provider
// outcomes and aggregate diff counts, so the UI can report what changed
// without re-deriving it from disk.
func RefreshProviders(ctx context.Context, client *http.Client, targets []RefreshTarget) RefreshReport {
	report := RefreshReport{Providers: make([]ProviderRefresh, 0, len(targets))}
	for _, target := range targets {
		outcome := ProviderRefresh{Provider: target.Provider}
		pctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		models, added, removed, err := discoverAndReplace(pctx, client, target.Provider, target.BaseURL, target.APIKey)
		cancel()
		if err != nil {
			state := ProviderSyncStatus(target.Provider)
			outcome.Models = state.Models
			outcome.LastSyncedAt = state.LastSyncedAt
			outcome.Source = state.Source
			outcome.Failed = true
			outcome.Err = err
			report.Failed++
		} else {
			outcome.Models = len(models)
			outcome.Added = added
			outcome.Removed = removed
			outcome.LastSyncedAt = time.Now()
			outcome.Source = SyncSourceLive
			report.Added += added
			report.Removed += removed
			if report.SyncedAt.Before(outcome.LastSyncedAt) {
				report.SyncedAt = outcome.LastSyncedAt
			}
		}
		report.Providers = append(report.Providers, outcome)
	}
	return report
}

// SnapshotEntry is one merged roster row with its provenance.
type SnapshotEntry struct {
	// Model is the validated, transport-ready model.
	Model ai.Model
	// PriceKnown reports explicit pricing metadata backs the row.
	PriceKnown bool
	// Free reports verified zero pricing. Meaningless without PriceKnown.
	Free bool
	// Origin names the freshest source behind the row: "live" (recently
	// fetched), "cached" (stale disk roster), or "bundled" (shipped data).
	Origin string
	// Thinking is the effort ladder the source exposes, or nil when the
	// source carries no explicit ladder. A nil ladder is *not* the same as
	// "unsupported": ReasoningKnown decides that question.
	Thinking *Thinking
	// ReasoningKnown reports whether Model.Reasoning is authoritative.
	//
	// Bundled rows are curated facts, so their reasoning flag is a
	// determination in both directions. A discovered row only ever asserts
	// support (discovery sets Reasoning=true when a reasoning object is
	// present); its absence is "unknown", never "unsupported". This is what
	// lets the UI keep unsupported distinct from unknown.
	ReasoningKnown bool
}

// freeRecord reports verified zero pricing: every known price leg is zero.
func freeRecord(rec record) bool {
	return rec.Cost.Input == 0 && rec.Cost.Output == 0 &&
		rec.Cost.CacheRead == 0 && rec.Cost.CacheWrite == 0
}

// SnapshotAll merges bundled rows with cached live rosters across every
// provider, without touching the network.
//
// A live roster is authoritative for its provider: once a fetch has
// succeeded, bundled rows are not re-injected for ids that upstream dropped.
// Providers with no live roster still serve bundled fallback rows, flagged
// stale. Providers stay distinct: merging keys on (provider, id), never on
// display name, so the same underlying model under two providers remains two
// rows. The returned stale flag reports any dynamic provider is serving
// non-live data.
func SnapshotAll() (entries []SnapshotEntry, stale bool) {
	doc, err := load()
	if err != nil {
		return nil, true
	}
	type key struct {
		provider string
		id       string
	}
	// Each provider's roster is read once. Reading it per merged row made this
	// function quadratic in roster size: a 400-model cache was parsed once per
	// row, which is the difference between an instant picker and a multi-second
	// one.
	authoritative := make(map[string]map[string]record, len(DynamicProviders()))
	merged := map[key]SnapshotEntry{}
	for _, provider := range DynamicProviders() {
		cached := readCache(provider)
		origin := "live"
		if cached == nil {
			origin = "cached"
			cached = readStaleCache(provider)
			stale = true
		}
		if cached == nil {
			// No live roster at all: bundled rows (if any) stand, flagged
			// stale for dynamic providers that should discover.
			stale = true
			continue
		}
		// This provider's live list is the complete set. Bundled rows are
		// facts for rows discovery confirmed, not extra rows to keep alive.
		records := make(map[string]record, len(cached))
		for _, rec := range cached {
			rec.Provider = provider
			if gatewayRosterExcludes(provider, rec) {
				continue
			}
			if _, duplicate := records[rec.ID]; duplicate {
				continue
			}
			records[rec.ID] = rec
			merged[key{provider, rec.ID}] = SnapshotEntry{
				Origin:     origin,
				PriceKnown: rec.Priced,
				Free:       rec.Priced && freeRecord(rec),
			}
		}
		authoritative[provider] = records
	}
	// Bundled rows fill only providers without an authoritative live roster.
	for provider, models := range doc.Models {
		if _, discovered := authoritative[provider]; discovered {
			continue
		}
		for id, rec := range models {
			if gatewayRosterExcludes(provider, rec) {
				continue
			}
			k := key{provider, id}
			merged[k] = SnapshotEntry{Origin: "bundled", PriceKnown: rec.Priced, Free: rec.Priced && freeRecord(rec)}
		}
	}
	meta := doc.Providers
	for k, entry := range merged {
		var rec record
		found := false
		if records, ok := authoritative[k.provider]; ok {
			rec, found = records[k.id]
		}
		if !found {
			rec, found = doc.Models[k.provider][k.id]
		}
		if !found {
			continue
		}
		if rec.BaseURL == "" {
			rec.BaseURL = meta[k.provider].BaseURL
		}
		rec.Provider = k.provider
		model, err := rec.toModel(meta[k.provider])
		if err != nil {
			continue
		}
		entry.Model = model
		entry.Thinking = rec.Thinking
		// A bundled row is curated, so its reasoning flag is a determination
		// either way. A discovered row asserts support or says nothing.
		entry.ReasoningKnown = entry.Origin == "bundled" || rec.Reasoning
		entries = append(entries, entry)
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Model.Provider != entries[j].Model.Provider {
			return entries[i].Model.Provider < entries[j].Model.Provider
		}
		return entries[i].Model.ID < entries[j].Model.ID
	})
	return entries, stale
}

// authoritativeRoster returns the cached live roster for a dynamic provider,
// fresh or stale. A present roster is complete: callers must not fall back to
// bundled rows for ids it omits.
func authoritativeRoster(provider string) ([]record, bool) {
	if !DynamicProvider(provider) {
		return nil, false
	}
	if cached := readCache(provider); cached != nil {
		return cached, true
	}
	if cached := readStaleCache(provider); cached != nil {
		return cached, true
	}
	return nil, false
}

// DiscoverModels returns a provider's live roster, consulting the disk cache
// first and refreshing from the network. doc is the loaded static catalog,
// used for gateway reference merges and provider metadata.
func DiscoverModels(ctx context.Context, client *http.Client, provider, baseURL, apiKey string) ([]ai.Model, error) {
	// A local runtime is asked about its own models, on this machine, and its
	// allocation depends on this machine's memory and the current override. A
	// day-old roster would report a window the server is no longer asked for.
	if provider != localOllamaProvider {
		if cached := readCache(provider); cached != nil {
			return toModels(provider, cached)
		}
	}
	models, _, _, err := discoverAndReplace(ctx, client, provider, baseURL, apiKey)
	if err != nil {
		if stale := readStaleCache(provider); stale != nil {
			if staleModels, convErr := toModels(provider, stale); convErr == nil && len(staleModels) > 0 {
				return staleModels, nil
			}
		}
		return nil, err
	}
	return models, nil
}

// fetchRoster speaks the provider's discovery protocol.
func fetchRoster(ctx context.Context, client *http.Client, provider, baseURL, apiKey string) ([]record, error) {
	doc, err := load()
	if err != nil {
		return nil, err
	}
	switch provider {
	case "openrouter":
		return discoverOpenRouter(ctx, client, baseURL, apiKey)
	case "opencode-zen", "opencode-go":
		return discoverGateway(ctx, client, provider, baseURL, apiKey, doc.Models[provider])
	case "ollama":
		return discoverOllama(ctx, client, provider, ollamaNativeBase(baseURL), "")
	case "ollama-cloud":
		return discoverOllama(ctx, client, provider, ollamaCloudBase(baseURL), apiKey)
	default:
		return nil, fmt.Errorf("catalog: %s has no live discovery", provider)
	}
}

// ollamaNativeBase strips a /v1 suffix: chat lives under it, native APIs at
// the root.
func ollamaNativeBase(baseURL string) string {
	return strings.TrimSuffix(strings.TrimRight(strings.TrimSpace(baseURL), "/"), "/v1")
}

// ollamaCloudBase normalizes the cloud root the same way upstream does: an
// /api suffix is stripped, bare hosts kept.
func ollamaCloudBase(baseURL string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	return strings.TrimSuffix(trimmed, "/api")
}

// validatedRoster converts discovered records through the same validation
// bundled rows face and returns both the surviving cache records and their
// transport models. Validation keeps the cache and the served roster in
// agreement: a row that cannot be called must not be counted or persisted as
// part of an authoritative replacement.
func validatedRoster(provider string, records []record) ([]record, []ai.Model, error) {
	doc, err := load()
	if err != nil {
		return nil, nil, err
	}
	meta, ok := doc.Providers[provider]
	if !ok {
		return nil, nil, fmt.Errorf("catalog: unknown model: no provider %q", provider)
	}
	valid := make([]record, 0, len(records))
	models := make([]ai.Model, 0, len(records))
	seen := make(map[string]struct{}, len(records))
	for _, rec := range records {
		rec.Provider = provider
		if rec.BaseURL == "" {
			rec.BaseURL = meta.BaseURL
		}
		if gatewayRosterExcludes(provider, rec) {
			continue
		}
		if rec.ID == "" {
			continue
		}
		if _, duplicate := seen[rec.ID]; duplicate {
			continue
		}
		model, err := rec.toModel(meta)
		if err != nil {
			continue
		}
		seen[rec.ID] = struct{}{}
		valid = append(valid, rec)
		models = append(models, model)
	}
	sort.Slice(valid, func(i, j int) bool { return valid[i].ID < valid[j].ID })
	sort.Slice(models, func(i, j int) bool { return models[i].ID < models[j].ID })
	return valid, models, nil
}

// toModels converts records through the same validation bundled rows face:
// a discovered row that fails it is skipped, never served broken.
func toModels(provider string, records []record) ([]ai.Model, error) {
	_, models, err := validatedRoster(provider, records)
	return models, err
}

// ResolveDynamic resolves a reference through live discovery. Static hits
// are the caller's job to check first: bundled rows answer offline and fast,
// while discovery answers for ids the bundle never saw.
func ResolveDynamic(ctx context.Context, client *http.Client, ref, baseURL, apiKey string) (ai.Model, error) {
	provider, id, ok := strings.Cut(strings.TrimSpace(ref), "/")
	if !ok || provider == "" || id == "" {
		return ai.Model{}, fmt.Errorf(
			"catalog: %q is not a provider/model-id reference (e.g. openrouter/anthropic/claude-sonnet-4-5)", ref)
	}
	if !DynamicProvider(provider) {
		return ai.Model{}, fmt.Errorf("catalog: unknown model: %s (no live discovery for %q)", ref, provider)
	}
	models, err := DiscoverModels(ctx, client, provider, baseURL, apiKey)
	if err != nil {
		return ai.Model{}, err
	}
	for _, model := range models {
		if model.ID == id {
			return model, nil
		}
	}
	return ai.Model{}, fmt.Errorf("catalog: unknown model: %s (not in the live %s roster of %d models)",
		ref, provider, len(models))
}

// Small JSON helpers for discovery payloads, which mix strings and numbers.

func mapOf(value any) map[string]any {
	if m, ok := value.(map[string]any); ok {
		return m
	}
	return map[string]any{}
}

func strOf(value any) string {
	s, _ := value.(string)
	return s
}

func num(value any) float64 {
	switch n := value.(type) {
	case float64:
		return n
	case float32:
		return float64(n)
	case int:
		return float64(n)
	case int64:
		return float64(n)
	case json.Number:
		f, _ := n.Float64()
		return f
	case string:
		var f float64
		_, _ = fmt.Sscanf(strings.TrimSpace(n), "%f", &f)
		return f
	default:
		return 0
	}
}

func isFloat(value any) bool {
	switch value.(type) {
	case float64, float32, int, int64, json.Number:
		return true
	default:
		return false
	}
}

func intPos(value float64) int {
	if value <= 0 {
		return 0
	}
	return int(value)
}

func stringsOf(value any) []string {
	list, ok := value.([]any)
	if !ok {
		return nil
	}
	var out []string
	for _, item := range list {
		if s, ok := item.(string); ok && s != "" {
			out = append(out, s)
		}
	}
	return out
}

func hasString(list []any, want string) bool {
	for _, item := range list {
		if s, ok := item.(string); ok && s == want {
			return true
		}
	}
	return false
}

func mandatory(reasoning map[string]any) bool {
	flag, _ := reasoning["mandatory"].(bool)
	return flag
}
