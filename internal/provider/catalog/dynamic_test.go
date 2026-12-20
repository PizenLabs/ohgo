package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// Dynamic discovery is the only source for some providers, so these tests
// prove the mapping against scripted servers rather than the live internet.

// TestDiscoverOpenRouterMapsRichEntries proves the full mapping: native ids,
// per-million pricing, tool filtering, and the thinking ladder.
func TestDiscoverOpenRouterMapsRichEntries(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			t.Errorf("path = %q, want the discovery endpoint", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer k" {
			t.Errorf("auth = %q, want the bearer key", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"data":[
			{"id":"anthropic/claude-sonnet-4-5","name":"Sonnet","context_length":1000000,
			 "pricing":{"prompt":"0.000003","completion":"0.000015","input_cache_read":"0.0000003","input_cache_write":"0.00000375"},
			 "architecture":{"input_modalities":["text","image"]},
			 "top_provider":{"max_completion_tokens":64000},
			 "supported_parameters":["tools","tool_choice","reasoning"],
			 "reasoning":{"supported_efforts":["low","medium","high"]}},
			{"id":"text-only/model","context_length":8000,
			 "pricing":{"prompt":"0","completion":"0"},
			 "supported_parameters":["temperature"]},
			{"id":"","context_length":100}
		]}`)
	}))
	defer server.Close()

	models, err := DiscoverModels(context.Background(), server.Client(), "openrouter", server.URL, "k")
	if err != nil {
		t.Fatalf("DiscoverModels: %v", err)
	}
	if len(models) != 1 {
		t.Fatalf("models = %d, want 1: the tool-less and empty ids must be skipped", len(models))
	}
	model := models[0]
	if model.ID != "anthropic/claude-sonnet-4-5" || model.Provider != "openrouter" {
		t.Errorf("model = %s/%s, want the native namespaced id", model.Provider, model.ID)
	}
	if model.API != ai.APIOpenAIChatCompletions {
		t.Errorf("api = %q, want the chat route, never the pseudo-API", model.API)
	}
	if model.ContextWindow != 1000000 || model.MaxOutputTokens != 64000 {
		t.Errorf("window = %d/%d, want 1000000/64000", model.ContextWindow, model.MaxOutputTokens)
	}
	if model.Cost.Input != 3 || model.Cost.Output != 15 {
		t.Errorf("cost = %+v, want per-token prices scaled to millions", model.Cost)
	}
	if len(model.InputModalities) != 2 {
		t.Errorf("modalities = %v, want text+image", model.InputModalities)
	}
}

// TestDiscoverGatewayMergesMinimalEntries proves minimal OpenAI ids merge
// with bundled facts, while an unknown minimal id is still served: the live
// upstream roster is authoritative, so a delayed aggregate snapshot must not
// hide a model the gateway already offers.
func TestDiscoverGatewayMergesMinimalEntries(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			t.Errorf("path = %q, want the upstream roster endpoint", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"data":[{"id":"deepseek-v4-pro"},{"id":"brand-new-model"}]}`)
	}))
	defer server.Close()

	models, err := DiscoverModels(context.Background(), server.Client(), "opencode-go", server.URL, "k")
	if err != nil {
		t.Fatalf("DiscoverModels: %v", err)
	}
	foundBundled, foundNew := false, false
	for _, model := range models {
		if model.ID == "deepseek-v4-pro" {
			foundBundled = true
			if model.ContextWindow != 1000000 {
				t.Errorf("bundled merge lost the facts: %+v", model)
			}
		}
		if model.ID == "brand-new-model" {
			foundNew = true
			if model.ContextWindow <= 0 || model.MaxOutputTokens <= 0 {
				t.Errorf("synthesized model lacks usable limits: %+v", model)
			}
			if len(model.InputModalities) == 0 || model.API != ai.APIOpenAIChatCompletions {
				t.Errorf("synthesized model lacks a callable route: %+v", model)
			}
		}
	}
	if !foundBundled {
		t.Error("the bundled id vanished from discovery")
	}
	if !foundNew {
		t.Error("an upstream id missing from bundled metadata was dropped")
	}
}

// TestDiscoverGatewayInfersFreeModels proves the three free signals a live
// gateway can publish: zero prompt/completion pricing, a zero Console cost
// map, and the gateway's "-free" id convention on a minimal entry.
func TestDiscoverGatewayInfersFreeModels(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"data":[
			{"id":"brand-new-free"},
			{"id":"priced/model","name":"Priced Model",
			 "context_length":131072,"top_provider":{"max_completion_tokens":16384},
			 "pricing":{"prompt":"0","completion":"0","input_cache_read":"0.5"},
			 "supported_parameters":["tools"]},
			{"id":"console-zero","name":"Console Zero",
			 "limit":{"context":65536,"output":8192},
			 "cost":{"text":{"input":{"price":0},"output":{"price":0}}},
			 "modalities":{"input":["text"]},
			 "api":{"chat-completions":{"base_url":"https://example.test/v1"}}},
			{"id":"paid/model","name":"Paid Model",
			 "context_length":131072,"top_provider":{"max_completion_tokens":16384},
			 "pricing":{"prompt":"0.0001","completion":"0.0002"},
			 "supported_parameters":["tools"]}
		]}`)
	}))
	defer server.Close()

	models, err := DiscoverModels(context.Background(), server.Client(), "opencode-go", server.URL, "k")
	if err != nil {
		t.Fatalf("DiscoverModels: %v", err)
	}
	byID := map[string]ai.Model{}
	for _, model := range models {
		byID[model.ID] = model
	}
	for _, id := range []string{"brand-new-free", "priced/model", "console-zero"} {
		model, ok := byID[id]
		if !ok {
			t.Fatalf("%s missing from the live roster: %v", id, byID)
		}
		if !model.Priced || model.Cost.Input != 0 || model.Cost.Output != 0 {
			t.Errorf("%s = priced:%v cost:%+v, want verified free", id, model.Priced, model.Cost)
		}
	}
	if model := byID["paid/model"]; !model.Priced || model.Cost.Input == 0 {
		t.Errorf("paid/model = priced:%v cost:%+v, want its published price kept", model.Priced, model.Cost)
	}
}

// TestDiscoverOllamaEnrichesViaShow proves tags plus per-model caps: the
// tags list carries no windows, so /api/show supplies them best-effort.
func TestDiscoverOllamaEnrichesViaShow(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("OHGO_LOCAL_NUM_CTX", "16384")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/tags" && r.Method == "GET":
			if auth := r.Header.Get("Authorization"); auth != "" {
				t.Errorf("auth = %q, want no header for local discovery", auth)
			}
			_, _ = fmt.Fprint(w, `{"models":[{"name":"llama3.1:latest","model":"llama3.1:latest"},{"name":"qwen","model":"qwen"}]}`)
		case r.URL.Path == "/api/show":
			var body struct {
				Model string `json:"model"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.Model == "llama3.1:latest" {
				_, _ = fmt.Fprint(w, `{"capabilities":["completion","vision"],"model_info":{"llama.context_length":8192}}`)
			} else {
				w.WriteHeader(404)
			}
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	models, err := DiscoverModels(context.Background(), server.Client(), "ollama", server.URL+"/v1", "")
	if err != nil {
		t.Fatalf("DiscoverModels: %v", err)
	}
	if len(models) != 2 {
		t.Fatalf("models = %d, want both tags", len(models))
	}
	var llama, qwen *ai.Model
	for i, model := range models {
		switch model.ID {
		case "llama3.1:latest":
			llama = &models[i]
		case "qwen":
			qwen = &models[i]
		}
	}
	if llama == nil || qwen == nil {
		t.Fatalf("models = %v, want both ids", models)
	}
	if llama.ContextWindow != 8192 || len(llama.InputModalities) != 2 {
		t.Errorf("llama = %+v, want the shown caps", llama)
	}
	if llama.API != ai.APIOllamaChat {
		t.Errorf("api = %q, want the native protocol", llama.API)
	}
	// A show failure falls back to the documented 128k ceiling, allocated at
	// the machine's bound rather than the model's trained maximum.
	if qwen.ContextWindow != 16384 || qwen.ContextCeiling != 16384 || qwen.MaxOutputTokens != 8192 {
		t.Errorf("qwen = %+v, want the documented fallback ceiling and a bounded allocation", qwen)
	}
	if qwen.MaxOutputTokens > qwen.ContextWindow {
		t.Errorf("qwen output %d exceeds context %d: validation would refuse it", qwen.MaxOutputTokens, qwen.ContextWindow)
	}
}

// TestDiscoverOllamaCloudCapsKnownIds pins the upstream output ceiling for
// the two DeepSeek deployments that reject wider num_predict with HTTP 400.
func TestDiscoverOllamaCloudCapsKnownIds(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/tags" {
			if r.Header.Get("Authorization") != "Bearer k" {
				t.Errorf("auth missing the cloud key")
			}
			_, _ = fmt.Fprint(w, `{"models":[{"name":"deepseek-v4-pro","model":"deepseek-v4-pro"}]}`)
			return
		}
		_, _ = fmt.Fprint(w, `{"capabilities":["completion"],"model_info":{"x.context_length":1000000}}`)
	}))
	defer server.Close()

	models, err := DiscoverModels(context.Background(), server.Client(), "ollama-cloud", server.URL, "k")
	if err != nil {
		t.Fatalf("DiscoverModels: %v", err)
	}
	if len(models) != 1 || models[0].MaxOutputTokens != 65_536 {
		t.Errorf("models = %+v, want the 65536 ceiling", models)
	}
}

// TestDiscoverCachesAndFallsBack proves the offline story: a fresh roster
// caches to disk, and a dead network serves the stale file rather than an
// error.
func TestDiscoverCachesAndFallsBack(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	hits := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"data":[{"id":"m/one","context_length":1000,
			"pricing":{"prompt":"0","completion":"0"},"supported_parameters":["tools"]}]}`)
	}))
	defer server.Close()

	first, err := DiscoverModels(context.Background(), server.Client(), "openrouter", server.URL, "k")
	if err != nil || len(first) != 1 {
		t.Fatalf("first = %v, %v", first, err)
	}
	if _, err := os.Stat(filepath.Join(home, ".ohgo", "cache", "openrouter-models.json")); err != nil {
		t.Errorf("no cache file written: %v", err)
	}

	// A second call within the TTL must not hit the network again.
	second, err := DiscoverModels(context.Background(), server.Client(), "openrouter", server.URL, "k")
	if err != nil || len(second) != 1 || hits != 1 {
		t.Errorf("second = %v, hits = %d, want the cache served", second, hits)
	}

	// A dead network with a stale cache still resolves: yesterday's roster
	// answers better than an error. Age the file past the TTL first.
	cacheFile := filepath.Join(home, ".ohgo", "cache", "openrouter-models.json")
	raw, _ := os.ReadFile(cacheFile)
	aged := `{"fetched_at":"2000-01-01T00:00:00Z","models":` + extractModels(raw) + `}`
	if err := os.WriteFile(cacheFile, []byte(aged), 0o644); err != nil {
		t.Fatal(err)
	}
	dead := "http://127.0.0.1:9"
	third, err := DiscoverModels(context.Background(), server.Client(), "openrouter", dead, "k")
	if err != nil || len(third) != 1 {
		t.Errorf("offline = %v, %v: want the stale roster, not an error", third, err)
	}
}

func extractModels(raw []byte) string {
	var cached struct {
		Models any `json:"models"`
	}
	_ = json.Unmarshal(raw, &cached)
	out, _ := json.Marshal(cached.Models)
	return string(out)
}

// TestResolveDynamicFindsDiscoveredIds proves end-to-end resolution of an id
// the bundle never saw, and a clear error for one discovery never listed.
func TestResolveDynamicFindsDiscoveredIds(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"data":[{"id":"new/model","context_length":5000,
			"pricing":{"prompt":"0","completion":"0"},"supported_parameters":["tools"]}]}`)
	}))
	defer server.Close()

	model, err := ResolveDynamic(context.Background(), server.Client(), "openrouter/new/model", server.URL, "k")
	if err != nil {
		t.Fatalf("ResolveDynamic: %v", err)
	}
	if model.ID != "new/model" || model.Provider != "openrouter" {
		t.Errorf("model = %s/%s, want the discovered id", model.Provider, model.ID)
	}

	_, err = ResolveDynamic(context.Background(), server.Client(), "openrouter/nope/nothing", server.URL, "k")
	if err == nil || !strings.Contains(err.Error(), "nope/nothing") {
		t.Errorf("err = %v, want it to name the missing id", err)
	}
	if !errors.Is(err, ErrUnknownModel) {
		t.Errorf("err = %v, want ErrUnknownModel so stale configured models can be identified", err)
	}
}

// TestResolveDynamicRejectsStaticProviders keeps the two resolvers apart: a
// bundled provider resolves through the bundle, never the network.
func TestResolveDynamicRejectsStaticProviders(t *testing.T) {
	_, err := ResolveDynamic(context.Background(), nil, "groq/llama-3.1-8b-instant", "", "")
	if err == nil {
		t.Error("a static provider resolved through discovery")
	}
}

func TestDynamicProviderSetCoversDiscovery(t *testing.T) {
	for _, provider := range []string{"ollama", "ollama-cloud", "openrouter", "opencode-zen", "opencode-go"} {
		if !DynamicProvider(provider) {
			t.Errorf("%s is not marked dynamic", provider)
		}
	}
	if DynamicProvider("groq") {
		t.Error("a static provider claims discovery")
	}
}

// TestGatewayDiscoveryReadsCurrentConsoleModels is the regression for the
// live OpenCode model shape: windows live under limit, prices under
// cost.text, modalities under modalities, and protocol under api. The previous
// parser only knew OpenRouter's fields, so every live row fell back to stale
// bundled facts or vanished.
func TestGatewayDiscoveryReadsCurrentConsoleModels(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"data":[
			{"id":"deepseek-v4.1-flash","name":"DeepSeek V4.1 Flash",
			 "limit":{"context":1000000,"output":384000},
			 "modalities":{"input":["text","image/jpeg"]},
			 "capabilities":{"reasoning":{"supported":true,"effort":["low","high","max"]}},
			 "cost":{"text":{"input":{"price":0.3,"cache":{"read":0.006}},"output":{"price":1.2}}},
			 "api":{"chat-completions":{"base_url":"https://opencode.ai/inference/openai/v1"}}},
			{"id":"claude-sonnet-4-5","name":"Claude Sonnet 4.5",
			 "limit":{"context":1000000,"output":64000},
			 "modalities":{"input":["text","image/png","application/pdf"]},
			 "capabilities":{"reasoning":{"supported":true}},
			 "cost":{"text":{"input":{"price":3,"cache":{"read":0.3,"write":3.75}},"output":{"price":15}}},
			 "api":{"messages":{"base_url":"https://opencode.ai/inference/anthropic/v1"}}},
			{"id":"big-pickle","name":"Big Pickle",
			 "limit":{"context":200000,"output":32000},
			 "modalities":{"input":["text"]},
			 "capabilities":{"reasoning":{"supported":true}},
			 "cost":{"text":{"input":{"price":0},"output":{"price":0}}},
			 "api":{"chat-completions":{"base_url":"https://opencode.ai/inference/openai/v1"}}},
			{"id":"responses-only","name":"Responses Only",
			 "limit":{"context":128000,"output":128000},
			 "modalities":{"input":["text"]},
			 "cost":{"text":{"input":{"price":1},"output":{"price":1}}},
			 "api":{"responses":{"base_url":"https://opencode.ai/inference/openai/v1"}}}
		]}`)
	}))
	defer server.Close()

	models, err := DiscoverModels(context.Background(), server.Client(), "opencode-zen", server.URL, "k")
	if err != nil {
		t.Fatalf("DiscoverModels: %v", err)
	}
	byID := map[string]ai.Model{}
	for _, model := range models {
		byID[model.ID] = model
	}
	if _, ok := byID["responses-only"]; ok {
		t.Error("a Responses-only model was mis-routed instead of excluded")
	}
	if _, ok := byID["big-pickle"]; ok {
		t.Error("a free-tier Zen model was offered even though only the OpenCode client can call it")
	}
	deepseek, ok := byID["deepseek-v4.1-flash"]
	if !ok {
		t.Fatal("the paid chat model is missing")
	}
	if deepseek.API != ai.APIOpenAIChatCompletions {
		t.Errorf("api = %q, want chat completions", deepseek.API)
	}
	if deepseek.ContextWindow != 1000000 || deepseek.MaxOutputTokens != 384000 {
		t.Errorf("window = %d/%d, want 1000000/384000", deepseek.ContextWindow, deepseek.MaxOutputTokens)
	}
	if deepseek.Cost.Input != 0.3 || deepseek.Cost.Output != 1.2 || deepseek.Cost.CacheRead != 0.006 {
		t.Errorf("cost = %+v, want Console's per-million prices", deepseek.Cost)
	}
	if !deepseek.SupportsImages() {
		t.Error("image/jpeg input was lost in modality normalization")
	}
	if deepseek.SessionHeader != "x-opencode-session" {
		t.Errorf("session header = %q, want the gateway's routing header", deepseek.SessionHeader)
	}
	claude, ok := byID["claude-sonnet-4-5"]
	if !ok {
		t.Fatal("the paid Messages model is missing")
	}
	if claude.API != ai.APIAnthropicMessages {
		t.Errorf("api = %q, want native Messages", claude.API)
	}
	if claude.BaseURL != "https://opencode.ai/inference/anthropic" {
		t.Errorf("base URL = %q, want the transport root without a duplicated /v1", claude.BaseURL)
	}
}

// TestBundledOpenCodeZenOmitsClientRestrictedModels guards the shipped
// fallback, which is what a first run sees before discovery: free Zen rows are
// unreachable outside OpenCode, and retired ids would produce a 400 instead of
// a model choice.
func TestBundledOpenCodeZenOmitsClientRestrictedModels(t *testing.T) {
	models := mustList(t, "opencode-zen")
	if len(models) == 0 {
		t.Fatal("the bundled Zen roster is empty")
	}
	for _, model := range models {
		if model.Cost.Input == 0 && model.Cost.Output == 0 && model.Cost.CacheRead == 0 && model.Cost.CacheWrite == 0 {
			t.Errorf("%s is a free-tier Zen model, which only the OpenCode client can call", model.ID)
		}
		if model.ID == "deepseek-v4-flash" || model.ID == "big-pickle" {
			t.Errorf("%s is retired or client-restricted and must not be offered", model.ID)
		}
	}
}

// TestBundledOpenCodeGoKeepsItsFreeModels is the counter-case: Go serves free
// models to outside harnesses, so filtering by price alone would remove a
// working choice.
func TestBundledOpenCodeGoKeepsItsFreeModels(t *testing.T) {
	models := mustList(t, "opencode-go")
	for _, model := range models {
		if model.ID == "beam-free" || model.ID == "longcat-2.5-free" {
			return
		}
	}
	t.Error("Go free models disappeared from the bundled roster")
}

// TestBundledOpenCodeGatewaysUseTheConsoleEndpoints pins the advertised
// endpoints and session header. The old /zen paths still redirect for some
// models, which is exactly why a silent drift would only fail at inference
// time.
func TestBundledOpenCodeGatewaysUseTheConsoleEndpoints(t *testing.T) {
	cases := []struct {
		provider string
		baseURL  string
	}{
		{"opencode-zen", "https://opencode.ai/inference/openai/v1"},
		{"opencode-go", "https://opencode.ai/inference/go/openai/v1"},
	}
	for _, tc := range cases {
		baseURL, ok := ProviderBaseURL(tc.provider)
		if !ok || baseURL != tc.baseURL {
			t.Errorf("%s base URL = %q, %v; want %q", tc.provider, baseURL, ok, tc.baseURL)
		}
		models := mustList(t, tc.provider)
		for _, model := range models {
			if model.SessionHeader != "x-opencode-session" {
				t.Errorf("%s/%s session header = %q, want x-opencode-session",
					tc.provider, model.ID, model.SessionHeader)
				break
			}
		}
	}
}

// TestDiscoverGatewayZenKeepsPaidOnly pins the Zen admission policy: its
// free tier is restricted to the OpenCode client, so both name-marked and
// zero-priced free rows are hidden, while a paid callable row remains.
func TestDiscoverGatewayZenKeepsPaidOnly(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"data":[
			{"id":"zen-paid","name":"Zen Paid",
			 "limit":{"context":200000,"output":64000},
			 "modalities":{"input":["text"]},
			 "cost":{"text":{"input":{"price":1},"output":{"price":2}}},
			 "api":{"chat-completions":{"base_url":"https://example.test/v1"}}},
			{"id":"zen-named-free","name":"Zen Named Free",
			 "limit":{"context":200000,"output":64000},
			 "modalities":{"input":["text"]},
			 "cost":{"text":{"input":{"price":1},"output":{"price":2}}},
			 "api":{"chat-completions":{"base_url":"https://example.test/v1"}}},
			{"id":"zen-zero","name":"Zen Zero",
			 "limit":{"context":200000,"output":64000},
			 "modalities":{"input":["text"]},
			 "cost":{"text":{"input":{"price":0},"output":{"price":0}}},
			 "api":{"chat-completions":{"base_url":"https://example.test/v1"}}}
		]}`)
	}))
	defer server.Close()

	models, err := DiscoverModels(context.Background(), server.Client(), "opencode-zen", server.URL, "k")
	if err != nil {
		t.Fatalf("DiscoverModels: %v", err)
	}
	ids := map[string]bool{}
	for _, model := range models {
		ids[model.ID] = true
	}
	if !ids["zen-paid"] {
		t.Error("a paid Zen model was hidden")
	}
	for _, hidden := range []string{"zen-named-free", "zen-zero"} {
		if ids[hidden] {
			t.Errorf("free Zen model %q was exposed", hidden)
		}
	}
}

// TestDiscoverGatewayGoAdmitsNewFreeRoster is the live-roster contract: every
// callable Go model is kept, including a newly released free model that is in
// no bundle, and a responses-declared model keeps its native protocol endpoint.
func TestDiscoverGatewayGoAdmitsNewFreeRoster(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	const total = 46
	entries := make([]map[string]any, 0, total)
	entries = append(entries, map[string]any{
		"id":   "subq-savant-1.4-free",
		"name": "SubQ Savant 1.4 Free",
		"type": "chat",
		"limit": map[string]any{
			"context": 4194304,
			"output":  4194304,
		},
		"modalities": map[string]any{"input": []any{"text", "image/png", "application/pdf"}},
		"cost": map[string]any{"text": map[string]any{
			"input":  map[string]any{"price": 0},
			"output": map[string]any{"price": 0},
		}},
		"api": map[string]any{"responses": map[string]any{
			"base_url": "https://opencode.ai/inference/go/openai/v1",
		}},
	})
	routes := []map[string]any{
		nil,
		{"responses": map[string]any{"base_url": "https://opencode.ai/inference/go/openai/v1"}},
		{"generate-content": map[string]any{"base_url": "https://opencode.ai/inference/go/google/v1beta"}},
		{"chat-completions": map[string]any{"base_url": "https://opencode.ai/inference/go/openai/v1"}},
	}
	for i := 0; len(entries) < total; i++ {
		entry := map[string]any{
			"id":   fmt.Sprintf("new-go-model-%02d", i),
			"name": fmt.Sprintf("New Go Model %02d", i),
			"type": "chat",
		}
		// Some rows carry a full Console shape, others only an id. Both must
		// be admitted: metadata absence is not a reason to hide a live model.
		if i%3 != 0 {
			entry["limit"] = map[string]any{"context": 131072, "output": 16384}
			entry["modalities"] = map[string]any{"input": []any{"text"}}
			entry["cost"] = map[string]any{"text": map[string]any{
				"input":  map[string]any{"price": 0.1},
				"output": map[string]any{"price": 0.2},
			}}
		}
		if route := routes[i%len(routes)]; route != nil {
			entry["api"] = route
		}
		entries = append(entries, entry)
	}
	raw, err := json.Marshal(map[string]any{"data": entries})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			t.Errorf("path = %q, want the direct upstream roster", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(raw)
	}))
	defer server.Close()

	models, err := DiscoverModels(context.Background(), server.Client(), "opencode-go", server.URL, "k")
	if err != nil {
		t.Fatalf("DiscoverModels: %v", err)
	}
	if len(models) != total {
		t.Fatalf("models = %d, want all %d live ids", len(models), total)
	}
	var subq ai.Model
	foundSubq := false
	for _, model := range models {
		if model.ID != "subq-savant-1.4-free" {
			continue
		}
		foundSubq = true
		subq = model
	}
	if !foundSubq {
		t.Fatal("SubQ Savant 1.4 Free was dropped from the live roster")
	}
	if !subq.Priced || subq.Cost.Input != 0 || subq.Cost.Output != 0 {
		t.Errorf("SubQ = priced:%v cost:%+v, want verified free pricing", subq.Priced, subq.Cost)
	}
	if subq.API != ai.APIOpenAIResponses {
		t.Errorf("SubQ route = %q, want the native Responses transport", subq.API)
	}
	if subq.BaseURL != "https://opencode.ai/inference/go/openai/v1" {
		t.Errorf("SubQ base = %q, want the declared responses endpoint", subq.BaseURL)
	}

	entriesOut, _ := SnapshotAll()
	foundSnapshot := false
	for _, entry := range entriesOut {
		if entry.Model.Provider == "opencode-go" && entry.Model.ID == "subq-savant-1.4-free" {
			foundSnapshot = true
			if !entry.PriceKnown || !entry.Free {
				t.Errorf("snapshot SubQ = known:%v free:%v, want verified free", entry.PriceKnown, entry.Free)
			}
		}
	}
	if !foundSnapshot {
		t.Error("SubQ is missing from the merged snapshot")
	}
}

// TestDiscoverGatewayInfersReasoningForSynthesizedModels proves a newly
// listed Go model with no Console capabilities still gets a thinking ladder
// from metadata or its family name, while explicit unsupported stays false.
func TestDiscoverGatewayInfersReasoningForSynthesizedModels(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"data":[
			{"id":"subq-savant-1.4-free","name":"SubQ Savant 1.4 Free"},
			{"id":"mystery-reasoner","name":"Mystery","supported_parameters":["reasoning"]},
			{"id":"plain-model","name":"Plain"},
			{"id":"savant-not-reasoning","name":"Savant Not Reasoning",
			 "capabilities":{"reasoning":{"supported":false}}}
		]}`)
	}))
	defer server.Close()

	models, err := DiscoverModels(context.Background(), server.Client(), "opencode-go", server.URL, "k")
	if err != nil {
		t.Fatalf("DiscoverModels: %v", err)
	}
	byID := map[string]ai.Model{}
	for _, model := range models {
		byID[model.ID] = model
	}
	for _, id := range []string{"subq-savant-1.4-free", "mystery-reasoner"} {
		model, ok := byID[id]
		if !ok {
			t.Fatalf("%s missing from roster", id)
		}
		if !model.Reasoning {
			t.Errorf("%s reasoning = false, want inferred support", id)
		}
		if len(model.ReasoningEfforts) == 0 {
			t.Errorf("%s has no effort ladder; selecting an effort would be suppressed", id)
		}
	}
	if byID["plain-model"].Reasoning {
		t.Error("plain-model inferred reasoning without any evidence")
	}
	if byID["savant-not-reasoning"].Reasoning {
		t.Error("explicit supported:false was overridden by the family heuristic")
	}
}

// TestGatewayRouteHonoursNativeProtocols pins the wire choice per declared
// protocol: Go speaks Responses natively, bridges generate-content through its
// chat route, and Zen accepts neither. The distinction is load-bearing because
// Go's Chat Completions translation delivers an empty tool output to a
// responses-native model.
func TestGatewayRouteHonoursNativeProtocols(t *testing.T) {
	responses := map[string]any{"api": map[string]any{
		"responses": map[string]any{"base_url": "https://opencode.ai/inference/go/openai/v1"},
	}}
	apiName, route, base, ok := gatewayRoute("opencode-go", responses)
	if !ok {
		t.Fatal("Go refused a responses-declared model")
	}
	if apiName != "openai-responses" || route != "openai-responses" {
		t.Errorf("responses route = %q/%q, want the native Responses API", apiName, route)
	}
	if base != "https://opencode.ai/inference/go/openai/v1" {
		t.Errorf("responses base = %q, want the declared endpoint", base)
	}

	gemini := map[string]any{"api": map[string]any{
		"generate-content": map[string]any{"base_url": "https://opencode.ai/inference/go/google/v1beta"},
	}}
	apiName, route, base, ok = gatewayRoute("opencode-go", gemini)
	if !ok || apiName != "openai-completions" || route != "openai-chat-completions" {
		t.Fatalf("generate-content route = %q/%q ok=%v, want the Go chat bridge", apiName, route, ok)
	}
	if base != "" {
		t.Errorf("bridged base = %q, want the provider default", base)
	}

	if _, _, _, ok := gatewayRoute("opencode-zen", responses); ok {
		t.Error("Zen accepted a Responses-only model it cannot speak")
	}
}
