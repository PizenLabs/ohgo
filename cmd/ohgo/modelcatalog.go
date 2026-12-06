package main

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
	"github.com/PizenLabs/ohgo/internal/tui"
	tea "github.com/charmbracelet/bubbletea"
)

// catalogSnapshot builds the instant /model picker roster from the merged
// catalog snapshot: bundled rows plus cached live rosters, no network.
//
// Detail shows context size and verified pricing only when known; local
// (ollama) rows are marked; confirmed capability flags (reasoning, images)
// appear when set. Unpriced rows carry no price claim: the picker matches a
// "free" query against their names without ever rendering them as verified
// free. Ids stay native "provider/id" so selection resolves through the
// existing switcher without aliasing or fabrication.
func catalogSnapshot(registry *ai.Registry) tui.CatalogSnapshot {
	entries, stale := catalog.SnapshotAll()
	return buildCatalogSnapshot(registry, entries, stale)
}

// buildCatalogSnapshot normalizes one already-loaded roster into the TUI
// snapshot. It performs no disk or network I/O: the harness keeps the result
// behind an atomic pointer, and a refresh replaces that pointer once.
func buildCatalogSnapshot(registry *ai.Registry, entries []catalog.SnapshotEntry, stale bool) tui.CatalogSnapshot {
	options := make([]tui.ModelOption, 0, len(entries))
	for _, entry := range entries {
		model := entry.Model
		id := model.Ref()
		title := model.Name
		if title == "" {
			title = id
		}
		var bits []string
		if model.ContextWindow > 0 {
			bits = append(bits, formatTokens(model.ContextWindow)+" ctx")
		}
		switch {
		case entry.PriceKnown && entry.Free:
			bits = append(bits, "free")
		case entry.PriceKnown && (model.Cost.Input > 0 || model.Cost.Output > 0):
			bits = append(bits, fmt.Sprintf("$%.2f/$%.2f per 1M", model.Cost.Input, model.Cost.Output))
		}
		if model.Provider == "ollama" || model.Provider == "ollama-cloud" {
			bits = append(bits, "local")
		} else {
			bits = append(bits, "remote")
		}
		var caps []string
		if model.Reasoning {
			caps = append(caps, "reasoning")
		}
		for _, m := range model.InputModalities {
			if m == "image" {
				caps = append(caps, "images")
				break
			}
		}
		if len(caps) > 0 {
			bits = append(bits, strings.Join(caps, "+"))
		}
		options = append(options, tui.ModelOption{
			ID:              id,
			Provider:        model.Provider,
			Title:           title,
			Detail:          strings.Join(bits, " · "),
			Name:            model.Name,
			Context:         model.ContextWindow,
			PriceKnown:      entry.PriceKnown,
			Free:            entry.Free,
			Origin:          entry.Origin,
			Capabilities:    caps,
			MaxOutput:       model.MaxOutputTokens,
			CostInput:       model.Cost.Input,
			CostOutput:      model.Cost.Output,
			CostCacheRead:   model.Cost.CacheRead,
			CostCacheWrite:  model.Cost.CacheWrite,
			InputModalities: append([]string(nil), model.InputModalities...),
			ThinkingEfforts: thinkingEfforts(entry.Thinking),
			Reasoning:       model.Reasoning,
			ReasoningKnown:  entry.ReasoningKnown,
		})
	}
	for _, model := range endpointModels(registry) {
		var caps []string
		if model.Reasoning {
			caps = append(caps, "reasoning")
		}
		for _, modality := range model.InputModalities {
			if modality == "image" {
				caps = append(caps, "images")
				break
			}
		}
		detail := []string{formatTokens(model.ContextWindow) + " ctx", "configured endpoint"}
		if len(caps) > 0 {
			detail = append(detail, strings.Join(caps, "+"))
		}
		options = append(options, tui.ModelOption{
			ID:                 model.Ref(),
			Provider:           model.Provider,
			Title:              model.Name,
			Detail:             strings.Join(detail, " · "),
			Name:               model.Name,
			Context:            model.ContextWindow,
			ContextAutomatic:   model.ContextAutomatic,
			Origin:             "bundled",
			Capabilities:       caps,
			MaxOutput:          model.MaxOutputTokens,
			MaxOutputAutomatic: model.MaxOutputAutomatic,
			InputModalities:    append([]string(nil), model.InputModalities...),
			ThinkingEfforts:    append([]string(nil), model.ReasoningEfforts...),
			Reasoning:          model.Reasoning,
			ReasoningKnown:     model.Reasoning || len(model.ReasoningEfforts) > 0,
		})
	}
	origin := "live"
	if stale {
		origin = "cached"
	}
	if len(options) == 0 {
		origin = "loading"
	}
	sync := catalog.CatalogSyncStatus()
	return tui.CatalogSnapshot{
		Options:  options,
		Origin:   origin,
		Stale:    stale,
		SyncedAt: sync.LastSyncedAt,
		Added:    sync.Added,
		Removed:  sync.Removed,
	}.PrepareSearch()
}

// catalogView is one immutable catalog generation behind an atomic pointer.
// Entries feed provider counts and role facts; snapshot feeds the picker and
// control plane. Nothing mutates either after publication.
type catalogView struct {
	entries  []catalog.SnapshotEntry
	snapshot tui.CatalogSnapshot
}

// loadCatalogView returns the current catalog generation, building it from the
// pre-normalized disk cache on first use. Construction is disk-only: no
// provider is contacted, and a slow network can never block the first frame.
func (h *harness) loadCatalogView() *catalogView {
	if view := h.catalogCache.Load(); view != nil {
		return view
	}
	h.catalogMu.Lock()
	defer h.catalogMu.Unlock()
	if view := h.catalogCache.Load(); view != nil {
		return view
	}
	entries, stale := catalog.SnapshotAll()
	view := &catalogView{
		entries:  entries,
		snapshot: buildCatalogSnapshot(h.registry, entries, stale),
	}
	h.catalogCache.Store(view)
	return view
}

// primeCatalog loads the disk catalog before the TUI starts. It is the cold
// path the requirement allows to touch disk; it never touches the network.
func (h *harness) primeCatalog() {
	h.loadCatalogView()
}

// catalogSnapshot returns the cached immutable roster for /model.
func (h *harness) catalogSnapshot() tui.CatalogSnapshot {
	return h.loadCatalogView().snapshot
}

// catalogEntries returns the cached immutable snapshot rows.
func (h *harness) catalogEntries() []catalog.SnapshotEntry {
	return h.loadCatalogView().entries
}

// refreshCatalogView replaces the cached generation after a provider sync.
// It is the only writer on the refresh path; successful and partial failures
// both publish the roster SnapshotAll now serves.
func (h *harness) refreshCatalogView() tui.CatalogSnapshot {
	h.catalogMu.Lock()
	defer h.catalogMu.Unlock()
	entries, stale := catalog.SnapshotAll()
	snapshot := buildCatalogSnapshot(h.registry, entries, stale)
	h.catalogCache.Store(&catalogView{entries: entries, snapshot: snapshot})
	return snapshot
}

// publishCatalogSnapshot replaces the TUI snapshot while keeping the cached
// rows. It carries the refresh report (diff counts, failures, sync time) to
// the next /model open instead of letting the status fall back to stale
// per-provider numbers.
func (h *harness) publishCatalogSnapshot(snapshot tui.CatalogSnapshot) {
	h.catalogMu.Lock()
	defer h.catalogMu.Unlock()
	view := h.catalogCache.Load()
	if view == nil {
		return
	}
	h.catalogCache.Store(&catalogView{entries: view.entries, snapshot: snapshot})
}

// invalidateCatalogView drops the cached generation after a mutation that
// changes the underlying roster (a discovery cache write or endpoint edit).
func (h *harness) invalidateCatalogView() {
	h.catalogMu.Lock()
	defer h.catalogMu.Unlock()
	h.catalogCache.Store(nil)
}

// refreshModelCatalog fetches every dynamic provider's live roster off the
// update goroutine and reports back through the Bubble Tea command path.
//
// Public metadata needs no credential: OpenRouter's /models answers
// unauthenticated, so a missing key browses with "" rather than failing.
// Authenticated providers use their configured key when one resolves.
// Per-provider failures keep that provider's cached rows and surface one
// summary error; victories merge through the same snapshot the picker
// opened with, so newly added models appear without a binary rebuild.
func refreshModelCatalog(parent context.Context, held *harness, seq int) tea.Cmd {
	return func() tea.Msg {
		// The caller's context is the program lifetime: quitting the TUI
		// cancels the fetch instead of leaving provider requests running
		// behind a closed UI.
		ctx, cancel := context.WithTimeout(parent, 90*time.Second)
		defer cancel()
		providers := catalog.DynamicProviders()
		targets := make([]catalog.RefreshTarget, 0, len(providers))
		for _, provider := range providers {
			baseURL, _ := catalog.ProviderBaseURL(provider)
			if override, ok := held.registry.BaseURLOverride(provider); ok {
				baseURL = override
			}
			// A missing credential browses public metadata anonymously;
			// only inference requires authentication.
			key, _ := held.registry.ResolveAPIKey(provider)
			targets = append(targets, catalog.RefreshTarget{
				Provider: provider,
				BaseURL:  baseURL,
				APIKey:   key,
			})
		}
		report := catalog.RefreshProviders(ctx, nil, targets)
		var failures []string
		for _, outcome := range report.Providers {
			if outcome.Failed {
				failures = append(failures, outcome.Provider+": "+shortCatalogError(outcome.Err))
			}
		}
		snapshot := held.refreshCatalogView()
		snapshot.Origin = "live"
		snapshot.Stale = false
		snapshot.SyncedAt = report.SyncedAt
		snapshot.Added = report.Added
		snapshot.Removed = report.Removed
		snapshot.Failed = report.Failed
		errMsg := ""
		if len(failures) > 0 {
			errMsg = strings.Join(failures, "; ")
			// Partial failure: refreshed providers are live, the rest keep
			// cached rows. Claim "live" only when everything refreshed.
			if report.Failed == len(targets) {
				snapshot.Origin = "cached"
				snapshot.Stale = true
			}
		}
		held.publishCatalogSnapshot(snapshot)
		return tui.NewModelsRefreshedMsg(seq, snapshot, errMsg)
	}
}

// warmModelCatalog revalidates the disk catalog after the first frame when any
// dynamic provider is stale or has never synced. Fresh caches return nil, so
// startup does no network work at all in the common case.
func warmModelCatalog(parent context.Context, held *harness, seq int) tea.Cmd {
	sync := catalog.CatalogSyncStatus()
	if sync.Source == catalog.SyncSourceLive && len(sync.Providers) == len(catalog.DynamicProviders()) {
		return nil
	}
	return refreshModelCatalog(parent, held, seq)
}

// shortCatalogError compresses a fetch failure to one picker-status line.
func shortCatalogError(err error) string {
	msg := err.Error()
	if strings.Contains(msg, "HTTP 429") {
		return "rate-limited"
	}
	if strings.Contains(msg, "rejected the credential") {
		return "credential rejected"
	}
	if strings.Contains(msg, "no live discovery") {
		return "no live catalog"
	}
	if strings.Contains(msg, "empty model list") {
		return "empty roster"
	}
	if strings.Contains(msg, "context deadline") || strings.Contains(msg, "timeout") {
		return "timed out"
	}
	if strings.Contains(msg, "decode") {
		return "bad response"
	}
	if strings.Contains(msg, "no such host") || strings.Contains(msg, "network") || strings.Contains(msg, "connection refused") {
		return "offline"
	}
	return "unreachable"
}

// formatTokens renders a context window compactly for picker detail.
func formatTokens(n int) string {
	if n >= 1_000_000 {
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	}
	if n >= 1_000 {
		return fmt.Sprintf("%dk", n/1_000)
	}
	return fmt.Sprintf("%d", n)
}

// connectHooks builds the guided-setup providers from the harness.
func connectHooks(held *harness) tui.ConnectHooks {
	return tui.ConnectHooks{
		Providers: func() []tui.ProviderRow {
			return held.ProviderRows()
		},
		Validate: func(ctx context.Context, provider, key string) ([]string, string, error) {
			return held.validateProvider(ctx, provider, key)
		},
		Save: func(provider, key, model string) error {
			return held.SaveConnect(provider, key, provider+"/"+model)
		},
	}
}

// mentionLister builds the workspace roster offered by the "@" trigger. It
// walks the project with the search tools' own ignore rules, so the inline
// palette cannot suggest a path the read tool would refuse, and caps the roster
// so a large tree cannot stall discovery. A trailing slash marks a folder.
func mentionLister(root string) func() []string {
	return func() []string {
		paths := tools.WorkspaceMentions(context.Background(), root, 0)
		out := make([]string, 0, len(paths))
		for _, p := range paths {
			if p.Dir {
				out = append(out, p.Path+"/")
				continue
			}
			out = append(out, p.Path)
		}
		return out
	}
}

// mentionReader reads a workspace-relative file for "@" context injection,
// with the same root containment the read tool enforces: a reference outside
// the workspace, a directory, or an oversized file fails rather than attaching
// the wrong bytes to the model request.
func mentionReader(root string) func(path string) (string, error) {
	return func(path string) (string, error) {
		return tools.ReadWorkspaceFile(root, path)
	}
}

// mentionImageReader reads a workspace-relative image for "@" image input.
// Selection, readability, and observation stay distinct: the tool validates
// the bytes, and the TUI attaches them only when the active model advertises
// image support. Root containment is the same as the text reference.
func mentionImageReader(root string) func(path string) (ai.ImageContent, error) {
	return func(path string) (ai.ImageContent, error) {
		return tools.ReadWorkspaceImage(root, path)
	}
}

// validateProvider checks a credential and lists models: probe first (cheap,
// precise errors), discovery second. An empty key resolves the detected
// credential, so choosing "use detected" never pastes anything anywhere.
func (h *harness) validateProvider(ctx context.Context, provider, key string) ([]string, string, error) {
	if strings.TrimSpace(key) == "" {
		resolved, _, err := h.registry.ResolveAPIKeySource(provider)
		if err != nil {
			return nil, "", err
		}
		key = resolved
	}
	baseURL, _ := catalog.ProviderBaseURL(provider)
	api := providerAPI(provider)
	var declared []string
	if spec, ok := h.registry.Endpoint(provider); ok {
		baseURL = spec.BaseURL
		api = ai.APIOpenAIChatCompletions
		declared = make([]string, 0, len(spec.Models))
		for id := range spec.Models {
			declared = append(declared, id)
		}
		sort.Strings(declared)
	}
	if provider == "bedrock" {
		api = ai.APIBedrockConverse
	}
	baseURL = h.registry.EndpointFor(ai.Model{Provider: provider, API: api, BaseURL: baseURL})
	probe := ai.ProbeProvider(ctx, nil, api, baseURL, key)
	if !probe.Reachable || !probe.Authenticated {
		return nil, "", fmt.Errorf("%s", probe.Detail)
	}
	if len(declared) > 0 {
		return declared, probe.Detail, nil
	}
	if provider == "bedrock" {
		return h.bundledModelIDs(provider, probe.Detail)
	}
	models, err := catalog.DiscoverModels(ctx, nil, provider, baseURL, key)
	if err != nil {
		// Discovery failing after a good probe still validates the
		// credential: the connection works, only the roster fetch did not.
		// Fall back to bundled rows so setup can proceed.
		return h.bundledModelIDs(provider, probe.Detail)
	}
	h.invalidateCatalogView()
	var ids []string
	for _, model := range models {
		ids = append(ids, model.ID)
	}
	return ids, probe.Detail, nil
}

// bundledModelIDs lists a provider's bundled models after a successful probe.
func (h *harness) bundledModelIDs(provider, detail string) ([]string, string, error) {
	bundled, err := catalog.ListForProvider(provider)
	if err != nil || len(bundled) == 0 {
		return nil, "", err
	}
	var ids []string
	for _, model := range bundled {
		ids = append(ids, model.ID)
	}
	return ids, detail + " (bundled roster)", nil
}
