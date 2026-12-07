package catalog

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// openRouterRoster renders a valid /models payload for the given ids. Each row
// carries the minimum facts discovery requires, so a refresh failure is never
// mistaken for a malformed fixture.
func openRouterRoster(ids ...string) string {
	rows := make([]string, 0, len(ids))
	for _, id := range ids {
		rows = append(rows, `{"id":"`+id+`","name":"`+id+`",`+
			`"context_length":131072,"top_provider":{"max_completion_tokens":16384},`+
			`"pricing":{"prompt":"0.1","completion":"0.2"},"supported_parameters":["tools"]}`)
	}
	return `{"data":[` + strings.Join(rows, ",") + `]}`
}

// stalePayloadServer serves whatever payload the test currently holds. The
// mutex keeps the handler read and the test write race-free.
func stalePayloadServer(t *testing.T, payload *string, mu *sync.Mutex) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		body := *payload
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
}

// TestRefreshProvidersPurgesUpstreamRemovedModels is the pruning contract: a
// successful live list is the whole provider, not an addition to the previous
// list or the bundled fallback. Two removed ids disappear, one new id appears,
// and the counts report the difference.
func TestRefreshProvidersPurgesUpstreamRemovedModels(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var mu sync.Mutex
	payload := openRouterRoster("vendor/keep", "vendor/old-a", "vendor/old-b")
	server := stalePayloadServer(t, &payload, &mu)
	defer server.Close()

	first := RefreshProviders(context.Background(), server.Client(), []RefreshTarget{{
		Provider: "openrouter", BaseURL: server.URL, APIKey: "k",
	}})
	if first.Failed != 0 || first.Providers[0].Models != 3 {
		t.Fatalf("first refresh = %+v, want 3 live models", first)
	}
	if first.Added != 3 || first.Removed != 0 {
		t.Errorf("first diff = +%d / -%d, want +3 / -0", first.Added, first.Removed)
	}

	mu.Lock()
	payload = openRouterRoster("vendor/keep", "vendor/new-c")
	mu.Unlock()

	second := RefreshProviders(context.Background(), server.Client(), []RefreshTarget{{
		Provider: "openrouter", BaseURL: server.URL, APIKey: "k",
	}})
	if second.Failed != 0 {
		t.Fatalf("second refresh failed: %+v", second.Providers[0].Err)
	}
	if second.Added != 1 || second.Removed != 2 {
		t.Errorf("second diff = +%d / -%d, want +1 / -2", second.Added, second.Removed)
	}
	if got := second.Providers[0].Models; got != 2 {
		t.Errorf("provider roster = %d, want 2", got)
	}

	entries, _ := SnapshotAll()
	openrouter := map[string]bool{}
	for _, entry := range entries {
		if entry.Model.Provider == "openrouter" {
			openrouter[entry.Model.ID] = true
		}
	}
	if len(openrouter) != 2 || !openrouter["vendor/keep"] || !openrouter["vendor/new-c"] {
		t.Errorf("openrouter roster = %v, want exactly keep + new-c", openrouter)
	}
	for _, dead := range []string{"vendor/old-a", "vendor/old-b"} {
		if openrouter[dead] {
			t.Errorf("removed model %q survived the authoritative replacement", dead)
		}
	}

	state := ProviderSyncStatus("openrouter")
	if state.Models != 2 || state.Added != 1 || state.Removed != 2 {
		t.Errorf("sync state = %+v, want 2 rows with +1 / -2", state)
	}
	if state.Source != SyncSourceLive || !state.Fresh {
		t.Errorf("sync source = %q fresh=%v, want live/fresh", state.Source, state.Fresh)
	}
}

// TestRefreshProvidersKeepsFailedProviderRoster pins partial-failure safety:
// a dead provider keeps every row it had, while a successful sibling replaces
// its own roster. One provider's outage must never poison another's catalog.
func TestRefreshProvidersKeepsFailedProviderRoster(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var mu sync.Mutex
	openrouterPayload := openRouterRoster("vendor/keep", "vendor/gone")
	gatewayPayload := openRouterRoster("go/keep-a", "go/keep-b")
	openrouterServer := stalePayloadServer(t, &openrouterPayload, &mu)
	defer openrouterServer.Close()
	gatewayServer := stalePayloadServer(t, &gatewayPayload, &mu)
	defer gatewayServer.Close()

	seed := RefreshProviders(context.Background(), openrouterServer.Client(), []RefreshTarget{
		{Provider: "openrouter", BaseURL: openrouterServer.URL, APIKey: "k"},
		{Provider: "opencode-go", BaseURL: gatewayServer.URL, APIKey: "k"},
	})
	if seed.Failed != 0 {
		t.Fatalf("seed refresh failed: %+v", seed.Providers)
	}

	mu.Lock()
	openrouterPayload = openRouterRoster("vendor/keep")
	mu.Unlock()

	report := RefreshProviders(context.Background(), openrouterServer.Client(), []RefreshTarget{
		{Provider: "openrouter", BaseURL: openrouterServer.URL, APIKey: "k"},
		{Provider: "opencode-go", BaseURL: "http://127.0.0.1:9", APIKey: "k"},
	})
	if report.Failed != 1 {
		t.Fatalf("failed providers = %d, want 1", report.Failed)
	}
	if !report.Providers[1].Failed || report.Providers[1].Err == nil {
		t.Errorf("failed provider outcome = %+v, want the fetch error recorded", report.Providers[1])
	}
	if report.Providers[1].Source == SyncSourceFallback || report.Providers[1].Models != 2 {
		t.Errorf("failed provider state = %+v, want its 2 cached rows preserved", report.Providers[1])
	}

	entries, _ := SnapshotAll()
	gateway := map[string]bool{}
	openrouter := map[string]bool{}
	for _, entry := range entries {
		switch entry.Model.Provider {
		case "opencode-go":
			gateway[entry.Model.ID] = true
		case "openrouter":
			openrouter[entry.Model.ID] = true
		}
	}
	if len(gateway) != 2 || !gateway["go/keep-a"] || !gateway["go/keep-b"] {
		t.Errorf("failed provider roster = %v, want both previous rows intact", gateway)
	}
	if len(openrouter) != 1 || !openrouter["vendor/keep"] || openrouter["vendor/gone"] {
		t.Errorf("successful provider roster = %v, want the pruned live list", openrouter)
	}
	if state := ProviderSyncStatus("opencode-go"); state.Source != SyncSourceLive || state.Models != 2 {
		t.Errorf("failed provider cache = %+v, want the previous live rows kept", state)
	}
	if state := ProviderSyncStatus("openrouter"); state.Models != 1 || state.Removed != 1 {
		t.Errorf("successful provider cache = %+v, want one removed row recorded", state)
	}
}

// TestEmptyLiveRosterPreservesCache pins the empty-response edge: HTTP 200
// with no usable rows is a provider failure, not permission to wipe a working
// roster.
func TestEmptyLiveRosterPreservesCache(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var mu sync.Mutex
	payload := openRouterRoster("vendor/keep")
	server := stalePayloadServer(t, &payload, &mu)
	defer server.Close()

	if report := RefreshProviders(context.Background(), server.Client(), []RefreshTarget{{
		Provider: "openrouter", BaseURL: server.URL, APIKey: "k",
	}}); report.Failed != 0 {
		t.Fatalf("seed refresh failed: %+v", report.Providers)
	}

	mu.Lock()
	payload = `{"data":[]}`
	mu.Unlock()

	if _, err := DiscoverModelsFresh(context.Background(), server.Client(), "openrouter", server.URL, "k"); err == nil {
		t.Fatal("an empty live list reported success")
	}
	entries, _ := SnapshotAll()
	found := false
	for _, entry := range entries {
		if entry.Model.Provider == "openrouter" && entry.Model.ID == "vendor/keep" {
			found = true
		}
	}
	if !found {
		t.Error("an empty live response erased the previous roster")
	}
	if state := ProviderSyncStatus("openrouter"); state.Models != 1 || time.Since(state.LastSyncedAt) > time.Minute {
		t.Errorf("cache after empty response = %+v, want the previous sync intact", state)
	}
}

// TestRefreshProvidersPersistsNewGoFreeModel proves a Ctrl+R refresh writes
// the synthesized opencode-go roster to the disk cache: a later read with a
// dead network still serves SubQ Savant 1.4 Free, marked free.
func TestRefreshProvidersPersistsNewGoFreeModel(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"subq-savant-1.4-free","name":"SubQ Savant 1.4 Free",
			"limit":{"context":4194304,"output":4194304},
			"modalities":{"input":["text","image/png","application/pdf"]},
			"cost":{"text":{"input":{"price":0},"output":{"price":0}}},
			"api":{"responses":{"base_url":"https://opencode.ai/inference/go/openai/v1"}}}]}`))
	}))
	defer server.Close()

	report := RefreshProviders(context.Background(), server.Client(), []RefreshTarget{{
		Provider: "opencode-go", BaseURL: server.URL, APIKey: "k",
	}})
	if report.Failed != 0 || report.Providers[0].Models != 1 {
		t.Fatalf("refresh = %+v, want one live Go model", report)
	}

	// A dead endpoint must not matter: the fresh cache answers first.
	models, err := DiscoverModels(context.Background(), nil, "opencode-go", "http://127.0.0.1:9", "k")
	if err != nil {
		t.Fatalf("cached DiscoverModels: %v", err)
	}
	if len(models) != 1 || models[0].ID != "subq-savant-1.4-free" {
		t.Fatalf("cached models = %+v, want SubQ persisted", models)
	}
	if !models[0].Priced || models[0].Cost.Input != 0 || models[0].Cost.Output != 0 {
		t.Errorf("persisted SubQ = priced:%v cost:%+v, want free", models[0].Priced, models[0].Cost)
	}
	if models[0].API != ai.APIOpenAIResponses {
		t.Errorf("persisted SubQ route = %q, want the native Responses transport", models[0].API)
	}
}
