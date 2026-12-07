package tui

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// refreshSnapshot replaces the fixture's roster with two rows: the surviving
// Anthropic model and one new OpenRouter model. Two fixture rows disappeared,
// which is exactly the pruned-catalog case the plane must render.
func refreshSnapshot() CatalogSnapshot {
	return CatalogSnapshot{
		Options: []ModelOption{
			{
				ID: "anthropic/claude-sonnet-4-5", Provider: "anthropic", Name: "Claude Sonnet 4.5",
				Context: 1000000, MaxOutput: 64000, PriceKnown: true, CostInput: 3, CostOutput: 15,
				InputModalities: []string{"text", "image"}, Reasoning: true, ReasoningKnown: true,
			},
			{
				ID: "openrouter/vendor/new", Provider: "openrouter", Name: "New Model",
				Context: 128000, MaxOutput: 8192, PriceKnown: true,
				InputModalities: []string{"text"}, ReasoningKnown: true,
			},
		},
		Origin:   "live",
		SyncedAt: time.Now(),
		Added:    1,
		Removed:  2,
	}
}

// TestPlaneRefreshPrunesRowsAndCounts proves a completed refresh swaps the
// roster and immediately updates both the provider pane counts and the total
// model count, without reopening the modal.
func TestPlaneRefreshPrunesRowsAndCounts(t *testing.T) {
	p := openPlaneProgram(t)
	p.Update(modelsRefreshedMsg{seq: p.modelSeq, snapshot: refreshSnapshot()})

	plane := p.state.Plane
	if got := len(plane.Models); got != 2 {
		t.Fatalf("models after refresh = %d, want 2", got)
	}
	counts := map[string]int{}
	for _, row := range plane.Providers {
		counts[row.ID] = row.Count
	}
	if counts[AllProviders] != 2 || counts["anthropic"] != 1 || counts["openrouter"] != 1 {
		t.Errorf("provider counts = %v, want all=2 anthropic=1 openrouter=1", counts)
	}
	out := Render(p.state)
	if !strings.Contains(out, "2 of 2 models") {
		t.Errorf("model total did not update in place:\n%s", out)
	}
	for _, want := range []string{"synced just now (+1 / -2)", "live"} {
		if !strings.Contains(out, want) {
			t.Errorf("sync telemetry missing %q:\n%s", want, out)
		}
	}
	if !strings.Contains(out, "Ctrl+R refresh") {
		t.Errorf("footer does not advertise the refresh key:\n%s", out)
	}
}

// TestPlaneRefreshRerunsActiveFilter proves a refresh does not require the
// user to clear or edit Search / Filter: a newly discovered free model from a
// provider without bundled rows appears in the filtered MODEL list at once,
// and the cursor stays inside the new slice.
func TestPlaneRefreshRerunsActiveFilter(t *testing.T) {
	p := openPlaneProgram(t)
	p.state.Plane.Providers = append(p.state.Plane.Providers, ProviderRow{
		ID: "opencode-go", Name: "OpenCode Go",
	})
	p.state.Plane.SetFilter("free")
	if got := len(p.state.Plane.VisibleModels()); got == 0 {
		t.Fatal("the fixture has no free row to establish the active filter")
	}

	snapshot := CatalogSnapshot{
		Options: []ModelOption{{
			ID: "opencode-go/brand-new-free", Provider: "opencode-go",
			Title: "Brand New Free", Name: "Brand New Free",
			Detail: "128k ctx · free · remote", Context: 128000,
			PriceKnown: true, Free: true,
			InputModalities: []string{"text"}, ReasoningKnown: true,
		}},
		Origin:   "live",
		SyncedAt: time.Now(),
		Added:    1,
	}
	p.Update(modelsRefreshedMsg{seq: p.modelSeq, snapshot: snapshot})

	plane := p.state.Plane
	if plane.Filter != "free" {
		t.Fatalf("filter = %q, want the active query preserved", plane.Filter)
	}
	visible := plane.VisibleModels()
	if len(visible) != 1 || visible[0].ID != "opencode-go/brand-new-free" {
		t.Fatalf("visible free models = %+v, want the new upstream free model", visible)
	}
	if plane.ModelCursor < 0 || plane.ModelCursor >= len(visible) {
		t.Errorf("cursor = %d, want it clamped into the %d filtered rows", plane.ModelCursor, len(visible))
	}
	counts := map[string]int{}
	for _, row := range plane.Providers {
		counts[row.ID] = row.Count
	}
	if counts["opencode-go"] != 1 || counts[AllProviders] != 1 {
		t.Errorf("provider counts = %v, want opencode-go=1 and all=1", counts)
	}
	if out := Render(p.state); !strings.Contains(out, "Brand New Free") {
		t.Errorf("filtered MODEL list does not show the new free model:\n%s", out)
	}
}

// TestPlaneFailedRefreshKeepsRows proves a failed fetch is reported without
// touching the rows: an outage must not look like an empty catalog.
func TestPlaneFailedRefreshKeepsRows(t *testing.T) {
	p := openPlaneProgram(t)
	p.Update(modelsRefreshedMsg{seq: p.modelSeq, errMsg: "provider offline"})

	plane := p.state.Plane
	if got := len(plane.Models); got != 3 {
		t.Fatalf("models after failed refresh = %d, want the cached 3", got)
	}
	if !strings.Contains(Render(p.state), "refresh failed (provider offline)") {
		t.Errorf("failure was not surfaced:\n%s", Render(p.state))
	}
}

// TestPlaneRefreshMarksRemovedActiveAndRoles proves a pruned active/role model
// is reported instead of silently rewritten: configuration stays put, the
// model and role panes both mark it unavailable, and nothing panics.
func TestPlaneRefreshMarksRemovedActiveAndRoles(t *testing.T) {
	const active = "anthropic/claude-sonnet-4-5"
	p := openPlaneProgram(t)
	p.currentModel = func() string { return active }
	snapshot := refreshSnapshot()
	snapshot.Options = snapshot.Options[1:] // only the new OpenRouter row survives

	p.Update(modelsRefreshedMsg{seq: p.modelSeq, snapshot: snapshot})

	plane := p.state.Plane
	if plane.ActiveMissing != active {
		t.Errorf("ActiveMissing = %q, want the pruned active model", plane.ActiveMissing)
	}
	for _, role := range plane.Roles {
		if role.Model != active {
			t.Fatalf("role %s was rewritten to %q by a refresh", role.Role, role.Model)
		}
	}
	out := Render(p.state)
	if !strings.Contains(out, "no longer listed") {
		t.Errorf("detail view does not mark the removed active model:\n%s", out)
	}

	plane.ToggleMode()
	rolesOut := Render(p.state)
	if !strings.Contains(rolesOut, "(unavailable)") {
		t.Errorf("roles pane does not mark the removed model:\n%s", rolesOut)
	}
	if !strings.Contains(rolesOut, "no longer listed") {
		t.Errorf("assignment detail does not explain the removal:\n%s", rolesOut)
	}
}

// TestPlaneRefreshKeys pins the manual triggers: Ctrl+R works from the search
// box, r works on the provider/model lists, and r stays text in the query.
func TestPlaneRefreshKeys(t *testing.T) {
	newProgram := func() (*Program, *int) {
		p := openPlaneProgram(t)
		calls := 0
		p.SetCatalogHooks(CatalogHooks{
			Refresh: func(_ context.Context, seq int) tea.Cmd {
				calls++
				return func() tea.Msg { return modelsRefreshedMsg{seq: seq} }
			},
		})
		return p, &calls
	}

	t.Run("ctrl+r from search", func(t *testing.T) {
		p, calls := newProgram()
		p.state.Apply(PlaneFocusSet{Focus: PlaneFocusSearch})
		p.Update(keyMsg(tea.KeyCtrlR))
		if *calls != 1 {
			t.Errorf("refresh calls = %d, want 1", *calls)
		}
		if p.state.Plane.Filter != "" {
			t.Errorf("filter = %q, want Ctrl+R to leave the query untouched", p.state.Plane.Filter)
		}
		if !p.state.Plane.Refreshing {
			t.Error("plane does not report the in-flight refresh")
		}
	})

	t.Run("r on model list", func(t *testing.T) {
		p, calls := newProgram()
		p.state.Apply(PlaneFocusSet{Focus: PlaneFocusModels})
		p.Update(planeKey("r"))
		if *calls != 1 {
			t.Errorf("refresh calls = %d, want 1", *calls)
		}
		if p.state.Plane.Filter != "" {
			t.Errorf("filter = %q, want r to refresh rather than type", p.state.Plane.Filter)
		}
	})

	t.Run("r on providers", func(t *testing.T) {
		p, calls := newProgram()
		p.state.Apply(PlaneFocusSet{Focus: PlaneFocusProviders})
		p.Update(planeKey("r"))
		if *calls != 1 {
			t.Errorf("refresh calls = %d, want 1", *calls)
		}
	})

	t.Run("r is text in search", func(t *testing.T) {
		p, calls := newProgram()
		p.state.Apply(PlaneFocusSet{Focus: PlaneFocusSearch})
		p.Update(planeKey("r"))
		if *calls != 0 {
			t.Errorf("refresh calls = %d, want typing to stay inert", *calls)
		}
		if p.state.Plane.Filter != "r" {
			t.Errorf("filter = %q, want the typed r", p.state.Plane.Filter)
		}
	})
}

// TestProgramInitWarmsStaleCatalog proves stale-while-revalidate starts with
// the first frame as a command, not on the startup path. A fresh cache returns
// no command and therefore performs no network work.
func TestProgramInitWarmsStaleCatalog(t *testing.T) {
	p := NewProgram(nil, "anthropic/claude-sonnet-4-5", 0)
	calls := 0
	var gotSeq int
	p.SetCatalogHooks(CatalogHooks{
		Warm: func(_ context.Context, seq int) tea.Cmd {
			calls++
			gotSeq = seq
			return func() tea.Msg { return nil }
		},
	})
	p.Init()
	if calls != 1 || gotSeq != 1 || !p.modelRefreshing {
		t.Fatalf("warm calls=%d seq=%d refreshing=%v, want one in-flight startup refresh", calls, gotSeq, p.modelRefreshing)
	}
}

// TestProgramInitLeavesFreshCatalogAlone proves a warm cache skips discovery:
// the hook returns nil and no refresh generation is issued.
func TestProgramInitLeavesFreshCatalogAlone(t *testing.T) {
	p := NewProgram(nil, "anthropic/claude-sonnet-4-5", 0)
	calls := 0
	p.SetCatalogHooks(CatalogHooks{
		Warm: func(context.Context, int) tea.Cmd {
			calls++
			return nil
		},
	})
	p.Init()
	if calls != 1 || p.modelRefreshing || p.modelSeq != 0 {
		t.Fatalf("warm calls=%d seq=%d refreshing=%v, want a skipped revalidation", calls, p.modelSeq, p.modelRefreshing)
	}
}

// TestPlaneRefreshingIndicator proves the status line says a fetch is running
// instead of claiming a static live catalog.
func TestPlaneRefreshingIndicator(t *testing.T) {
	p := openPlaneProgram(t)
	p.state.Plane.Refreshing = true
	if out := Render(p.state); !strings.Contains(out, "refreshing providers") {
		t.Errorf("in-flight status missing:\n%s", out)
	}
}

// TestPlaneRefreshSurfacesSubQFreeUnderFreeFilter proves the modal path for a
// newly released Go free model: a 45-row live roster replaces the modal rows,
// the active "free" query is re-run, and SubQ Savant 1.4 Free is visible
// without clearing or editing the filter.
func TestPlaneRefreshSurfacesSubQFreeUnderFreeFilter(t *testing.T) {
	p := openPlaneProgram(t)
	p.state.Plane.Providers = append(p.state.Plane.Providers, ProviderRow{
		ID: "opencode-go", Name: "OpenCode Go",
	})
	options := make([]ModelOption, 0, 46)
	options = append(options, ModelOption{
		ID: "opencode-go/subq-savant-1.4-free", Provider: "opencode-go",
		Title: "SubQ Savant 1.4 Free", Name: "SubQ Savant 1.4 Free",
		Detail: "4.0M ctx · free · remote", Context: 4194304,
		PriceKnown: true, Free: true,
		InputModalities: []string{"text", "image"}, ReasoningKnown: true,
	})
	for i := 0; i < 44; i++ {
		options = append(options, ModelOption{
			ID: fmt.Sprintf("opencode-go/new-go-model-%02d", i), Provider: "opencode-go",
			Title: fmt.Sprintf("New Go Model %02d", i), Name: fmt.Sprintf("New Go Model %02d", i),
			Detail: "131k ctx · $0.10/$0.20 per 1M · remote", Context: 131072,
			PriceKnown: true, InputModalities: []string{"text"}, ReasoningKnown: true,
		})
	}
	p.state.Plane.SetFilter("free")
	p.Update(modelsRefreshedMsg{seq: p.modelSeq, snapshot: CatalogSnapshot{
		Options: options, Origin: "live", SyncedAt: time.Now(), Added: 45,
	}})

	visible := p.state.Plane.VisibleModels()
	if len(visible) != 1 || visible[0].ID != "opencode-go/subq-savant-1.4-free" {
		t.Fatalf("visible free models = %+v, want only SubQ Savant 1.4 Free", visible)
	}
	if out := Render(p.state); !strings.Contains(out, "SubQ Savant 1.4 Free") {
		t.Errorf("modal does not render SubQ under the free filter:\n%s", out)
	}
}
