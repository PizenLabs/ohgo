package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/PizenLabs/ohgo/internal/provider/catalog"
)

// TestCatalogSnapshotServesSynthesizedFreeGatewayModel proves the whole path
// from a minimal upstream roster to the picker snapshot: opencode-go fetches
// its own /models endpoint, an id absent from bundled metadata is synthesized,
// and its "-free" convention reaches the row as verified zero pricing.
func TestCatalogSnapshotServesSynthesizedFreeGatewayModel(t *testing.T) {
	h, _ := modelControlHarness(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			t.Errorf("path = %q, want the direct upstream roster endpoint", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"data":[{"id":"brand-new-free"}]}`)
	}))
	defer server.Close()

	if _, err := catalog.DiscoverModelsFresh(context.Background(), server.Client(), "opencode-go", server.URL, "k"); err != nil {
		t.Fatalf("DiscoverModelsFresh: %v", err)
	}
	h.invalidateCatalogView()
	snapshot := h.catalogSnapshot()

	found := false
	for _, option := range snapshot.Options {
		if option.Provider != "opencode-go" || option.ID != "opencode-go/brand-new-free" {
			continue
		}
		found = true
		if !option.PriceKnown || !option.Free {
			t.Errorf("synthesized option = %+v, want verified free", option)
		}
		if option.Context <= 0 || option.MaxOutput <= 0 || len(option.InputModalities) == 0 {
			t.Errorf("synthesized option lacks callable facts: %+v", option)
		}
	}
	if !found {
		t.Fatal("the synthesized upstream model is missing from the picker snapshot")
	}
}

// TestCatalogSnapshotIsCachedUntilInvalidated pins the startup contract: a
// second open is a pointer-backed read of the same rows, not another disk
// parse, and an explicit invalidation publishes a new generation.
func TestCatalogSnapshotIsCachedUntilInvalidated(t *testing.T) {
	h, _ := modelControlHarness(t)
	first := h.catalogSnapshot()
	if len(first.Options) == 0 {
		t.Fatal("empty catalog snapshot")
	}
	second := h.catalogSnapshot()
	if &first.Options[0] != &second.Options[0] {
		t.Error("a second snapshot rebuilt the roster instead of reusing the cached generation")
	}

	h.invalidateCatalogView()
	third := h.catalogSnapshot()
	if len(third.Options) == 0 {
		t.Fatal("invalidated snapshot did not reload")
	}
	if &first.Options[0] == &third.Options[0] {
		t.Error("invalidation did not publish a fresh generation")
	}
}
