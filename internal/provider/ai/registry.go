package ai

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/PizenLabs/ohgo/internal/provider/creds"
)

// DefaultResponseHeaderTimeout bounds how long a provider may take to start
// answering a request.
//
// It is a header bound, not a request bound: a completion legitimately streams
// for minutes after its headers, so a total client timeout would cut a healthy
// stream. A request that has not produced headers is also the one shape the
// runtime cannot distinguish from a hung connection; bounding it here turns a
// silent provider into the same transport failure the retry policy already
// classifies. Inactivity mid-stream is bounded separately by
// DefaultStreamIdleTimeout.
const DefaultResponseHeaderTimeout = 5 * time.Minute

// newHTTPClient builds a provider HTTP client with a bounded wait for response
// headers and no total timeout.
//
// Client.Timeout covers the whole exchange including the body, so it cannot be
// used to bound headers without also aborting a long generation. The transport
// is cloned from the standard one so proxy, keep-alive, and HTTP/2 defaults are
// preserved.
func newHTTPClient(headerTimeout time.Duration) *http.Client {
	transport, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return &http.Client{}
	}
	cloned := transport.Clone()
	cloned.ResponseHeaderTimeout = headerTimeout
	return &http.Client{Transport: cloned}
}

// ErrMissingAPIKey means no credential was found for the requested provider.
var ErrMissingAPIKey = errors.New("ai: missing API key for provider")

// errUnknownProvider reports a provider with no registered credentials.
var errUnknownProvider = errors.New("ai: unknown provider")

// Registry resolves API keys and providers by provider key.
//
// A Registry is safe for concurrent use.
type Registry struct {
	mu sync.RWMutex
	// apiKeys maps provider key to credential.
	apiKeys map[string]string
	// baseURLs maps provider key to an endpoint override.
	baseURLs map[string]string
	// providers caches constructed providers keyed by "provider|baseURL".
	providers map[string]Provider
	// endpoints holds user-declared OpenAI-compatible providers and their
	// model facts. They resolve before the bundled catalog so an internal
	// gateway can shadow a public provider without a rebuild.
	endpoints map[string]EndpointSpec
	// providerEnv holds declared credential variable names for endpoint
	// providers that are not in creds' built-in table.
	providerEnv map[string][]string
	// keyOptional marks endpoint providers that work without a credential.
	keyOptional map[string]bool
	// sessionIDs assigns one stable fallback session identity per provider, so
	// a gateway that requires the header still works when the host has no
	// session store.
	sessionIDs map[string]string
	// sessionSeq makes fallback identities unique within one process.
	sessionSeq uint64
	// httpClient is shared so connections are pooled across providers.
	httpClient *http.Client
	// credFile overrides the credential-file path. Empty means the default
	// (~/.ohgo/credentials.json). Tests point it at a temp file so the suite
	// never touches the real home directory.
	credFile string
	// shellOnce caches parsed startup-file assignments: the files are read at
	// most once per registry, because re-reading on every tool call would
	// turn each turn into a filesystem scan.
	shellOnce   sync.Once
	shellValues map[string]string
	shellSource string
}

// NewRegistry returns an empty registry with pooled HTTP defaults.
func NewRegistry() *Registry {
	return &Registry{
		apiKeys:     map[string]string{},
		baseURLs:    map[string]string{},
		providers:   map[string]Provider{},
		endpoints:   map[string]EndpointSpec{},
		providerEnv: map[string][]string{},
		keyOptional: map[string]bool{},
		sessionIDs:  map[string]string{},
		httpClient:  newHTTPClient(DefaultResponseHeaderTimeout),
	}
}

// SetAPIKey records the credential used for a provider.
func (r *Registry) SetAPIKey(provider, apiKey string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.apiKeys[provider] = apiKey
}

// SetBaseURL records an endpoint override for a provider.
//
// The override replaces the provider's base URL entirely, version prefix
// included. A base rooted at "/v1" therefore yields "/v1/chat/completions",
// while one without it yields "/chat/completions". That is deliberate — the
// alternative, appending a prefix to whatever was given, would make an endpoint
// impossible to express — but it means anyone adding a user-facing flag for this
// must say so in its help text, or a gateway rooted at /v1 will return a 404
// with nothing on screen to explain it.
func (r *Registry) SetBaseURL(provider, baseURL string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.baseURLs[provider] = baseURL
}

// BaseURLOverride reports the endpoint override for a provider, if any.
// Discovery uses it so a test server or gateway override applies to the
// roster fetch exactly as it does to completions.
func (r *Registry) BaseURLOverride(provider string) (string, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	override, ok := r.baseURLs[provider]
	return override, ok && override != ""
}

// APIKey returns the credential for a provider, or an empty string.
func (r *Registry) APIKey(provider string) string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.apiKeys[provider]
}

// sessionID returns the registry's stable fallback identity for a provider.
//
// It is stable for the lifetime of this registry, which is what a routing or
// cache header needs; the agent loop supplies the real per-session ID whenever
// it has one.
func (r *Registry) sessionID(provider string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if id := r.sessionIDs[provider]; id != "" {
		return id
	}
	r.sessionSeq++
	id := fmt.Sprintf("ses_ohgo_%s_%d", provider, r.sessionSeq)
	r.sessionIDs[provider] = id
	return id
}

// SetCredentialsFile overrides where the file store is read from. Tests use
// it to isolate from the real home directory; production leaves it empty for
// the default.
func (r *Registry) SetCredentialsFile(path string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.credFile = path
}

// envAPIKeyVars is kept as documentation of the concept; the authoritative
// table lives in creds.ProviderEnvVars so environment and shell discovery
// share it. Nothing here may reintroduce a second copy.

// ResolveAPIKey finds the credential for a provider through the precedence
// chain: explicit registry keys, the credential file, the environment, then
// parsed shell startup files.
//
// The environment lookup is case-insensitive on the variable name only; the
// provider key itself is matched exactly.
func (r *Registry) ResolveAPIKey(provider string) (string, error) {
	key, _, err := r.ResolveAPIKeySource(provider)
	return key, err
}

// ResolveAPIKeySource resolves like ResolveAPIKey and names the winning
// source, e.g. "environment (OPENROUTER_API_KEY)". Diagnostics and the
// connect flow need the source; the transport only needs the key.
func (r *Registry) ResolveAPIKeySource(provider string) (key, source string, err error) {
	for _, name := range creds.CredentialProviders(provider) {
		if key := r.APIKey(name); key != "" {
			return key, "explicit", nil
		}
	}
	vars, known, optional := r.credentialVars(provider)
	if !known {
		return "", "", fmt.Errorf("%w: %q", errUnknownProvider, provider)
	}
	if store := r.credentialStore(); store != nil {
		for _, name := range creds.CredentialProviders(provider) {
			if value, ok := store.Get(name); ok {
				return value, "credential file", nil
			}
		}
	}
	for _, name := range vars {
		if value := strings.TrimSpace(os.Getenv(name)); value != "" {
			return value, "environment (" + name + ")", nil
		}
	}
	r.shellOnce.Do(func() {
		home, homeErr := os.UserHomeDir()
		if homeErr != nil || home == "" {
			return
		}
		values, sources := creds.DiscoverShellAssignments(home)
		r.shellValues = values
		if len(sources) > 0 {
			r.shellSource = sources[0]
		}
	})
	for _, name := range vars {
		if value := strings.TrimSpace(r.shellValues[name]); value != "" {
			source := "shell file"
			if r.shellSource != "" {
				source += " (" + r.shellSource + ")"
			}
			return value, source, nil
		}
	}
	if len(vars) == 0 || optional {
		return "", "none required", nil
	}
	return "", "", fmt.Errorf("%w: %s (set %s)", ErrMissingAPIKey, provider, strings.Join(vars, " or "))
}

// credentialVars reports the credential names and keylessness for a provider.
// A registered endpoint owns its declaration; everything else consults the
// single authoritative creds table.
func (r *Registry) credentialVars(provider string) (vars []string, known, optional bool) {
	r.mu.RLock()
	vars, declared := r.providerEnv[provider]
	optional = r.keyOptional[provider]
	r.mu.RUnlock()
	if declared {
		return vars, true, optional
	}
	vars, known = creds.ProviderEnvVars(provider)
	return vars, known, optional
}

// credentialStore opens the file store, or returns nil when it cannot be
// located or parsed. A broken store must not break resolution for everyone
// else: doctor reports it separately, where the fix belongs.
func (r *Registry) credentialStore() *creds.Store {
	r.mu.RLock()
	path := r.credFile
	r.mu.RUnlock()
	if path == "" {
		var err error
		path, err = creds.DefaultPath()
		if err != nil {
			return nil
		}
	}
	store, err := creds.Open(path)
	if err != nil {
		return nil
	}
	return store
}

// ProviderFor returns the provider that speaks a model's wire protocol.
//
// The same provider instance is returned for repeated calls with the same
// provider key and base URL.
func (r *Registry) ProviderFor(model Model) (Provider, error) {
	// An explicit registry override wins over the model's own BaseURL.
	//
	// The catalog ships a BaseURL as a *default*; SetBaseURL is the operator's
	// choice, whether for a gateway or a test server. When Model.BaseURL won
	// instead, any registry override was silently ignored and requests went to
	// the provider's public endpoint with whatever credential happened to be
	// present.
	baseURL := model.BaseURL
	if override := r.baseURLs[model.Provider]; override != "" {
		baseURL = override
	}
	baseURL = r.endpointFor(model, baseURL)

	// The cache key is the endpoint actually used plus the wire protocol.
	//
	// Keying on model.BaseURL while resolving the endpoint from an override
	// meant two different overrides for one provider collided: the second
	// caller got the provider built for the first's endpoint, and every request
	// silently went to the wrong host. The protocol is part of the identity
	// too: a gateway can expose chat-completions and responses models at the
	// same base URL, and reusing the first transport would send the second
	// protocol to the wrong endpoint.
	cacheKey := model.Provider + "|" + string(model.API) + "|" + baseURL

	r.mu.RLock()
	if provider, ok := r.providers[cacheKey]; ok {
		r.mu.RUnlock()
		return provider, nil
	}
	r.mu.RUnlock()

	var provider Provider
	switch model.API {
	case APIAnthropicMessages:
		key, keyErr := r.ResolveAPIKey(model.Provider)
		if keyErr != nil {
			return nil, keyErr
		}
		anthropic := NewAnthropicProvider(key)
		anthropic.Client = r.httpClient
		anthropic.BaseURL = baseURL
		anthropic.SessionID = r.sessionID(model.Provider)
		// A bearer-token environment variable means the deployment is a gateway
		// that rejects x-api-key.
		if model.Provider == "anthropic" && os.Getenv("ANTHROPIC_AUTH_TOKEN") != "" && os.Getenv("ANTHROPIC_API_KEY") == "" {
			anthropic.AuthToken = key
			anthropic.APIKey = ""
		}
		provider = anthropic
	case APIOpenAIChatCompletions:
		key, keyErr := r.ResolveAPIKey(model.Provider)
		if keyErr != nil {
			return nil, keyErr
		}
		openai := NewOpenAIProvider(key)
		openai.Client = r.httpClient
		openai.BaseURL = baseURL
		openai.SessionID = r.sessionID(model.Provider)
		// OpenRouter identifies an application through request attribution.
		// These are application constants, never user data.
		if model.Provider == "openrouter" {
			openai.ExtraHeaders = OpenRouterAttribution()
		}
		provider = openai
	case APIOpenAIResponses:
		key, keyErr := r.ResolveAPIKey(model.Provider)
		if keyErr != nil {
			return nil, keyErr
		}
		responses := NewOpenAIResponsesProvider(key)
		responses.Client = r.httpClient
		responses.BaseURL = baseURL
		responses.SessionID = r.sessionID(model.Provider)
		provider = responses
	case APIOllamaChat:
		// Local Ollama needs no key: ResolveAPIKey reports "none required"
		// rather than an error, and the transport omits the auth header.
		key, keyErr := r.ResolveAPIKey(model.Provider)
		if keyErr != nil {
			return nil, keyErr
		}
		ollama := NewOllamaProvider(key)
		ollama.Client = r.httpClient
		ollama.BaseURL = baseURL
		provider = ollama
	case APIBedrockConverse:
		key, keyErr := r.ResolveAPIKey(model.Provider)
		if keyErr != nil {
			return nil, keyErr
		}
		bedrock := NewBedrockProvider(key)
		bedrock.Client = r.httpClient
		bedrock.BaseURL = baseURL
		provider = bedrock
	default:
		return nil, unknownAPIError{API: model.API}
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if existing, ok := r.providers[cacheKey]; ok {
		return existing, nil
	}
	r.providers[cacheKey] = provider
	return provider, nil
}

// EndpointFor returns the endpoint a request for model actually uses.
//
// It is the one endpoint-resolution path: the registry override wins, then a
// Bedrock region default, then the model's own base. Diagnostics and probes
// call it so they never claim to check a host the transport would not use.
func (r *Registry) EndpointFor(model Model) string {
	base := model.BaseURL
	if override, ok := r.BaseURLOverride(model.Provider); ok {
		base = override
	}
	return r.endpointFor(model, base)
}

func (r *Registry) endpointFor(model Model, base string) string {
	if model.API != APIBedrockConverse {
		return base
	}
	// Only the catalog's unregioned default follows AWS_REGION. An explicit
	// endpoint — a gateway, a test server, or a pinned regional host — stays
	// exactly where the caller put it.
	if base != "" && base != BedrockDefaultBaseURL {
		return base
	}
	for _, name := range BedrockRegionEnv {
		if region := strings.TrimSpace(os.Getenv(name)); region != "" {
			return BedrockBaseURL(region)
		}
	}
	return base
}

// StreamFn opens a completion. Implementations must return a non-nil stream
// whenever err is nil.
//
// The agent loop depends on this seam so tests can substitute a scripted
// provider without an HTTP server.
type StreamFn func(ctx context.Context, req Request) (*Stream, error)

// RegistryStream adapts a Registry to StreamFn.
//
// This is the production boundary from a provider's wire representation to
// ohgo's canonical events. Every stream opened here is normalized: a serialized
// tool call emitted inside assistant text becomes the same ai.ToolCall a native
// tool call uses, before the agent loop, the authority gate, or the TUI sees
// it. A provider that already emits native calls is unchanged.
func (r *Registry) StreamFn() StreamFn {
	return func(ctx context.Context, req Request) (*Stream, error) {
		// Every production request crosses this boundary before any transport
		// serializes it. The same malformed state is therefore rejected once,
		// with the same classification, whatever provider would have received
		// it; no adapter is allowed to translate invalid canonical content into
		// a wire shape the provider then rejects.
		if err := ValidateMessages(req.Messages, nil); err != nil {
			return nil, err
		}
		provider, err := r.ProviderFor(req.Model)
		if err != nil {
			return nil, err
		}
		stream, err := provider.Stream(ctx, req)
		if err != nil {
			return nil, err
		}
		return NormalizeStream(ctx, stream, NormalizeOptions{
			Tools:    req.Tools,
			Provider: req.Model.Provider,
		}), nil
	}
}

// Well-known models live in the catalog package.
//
// They used to be hand-written structs here, and they had drifted: the context
// windows and prices no longer matched the providers. A wrong context window
// makes compaction fire at the wrong time and a wrong price makes the cost
// display a lie, and neither shows a symptom. Resolve models through
// catalog.Resolve instead of adding them back here.

// StreamFn opens a completion. Implementations must return a non-nil stream
// whenever err is nil.
