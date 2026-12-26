package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
)

type swappingListing struct {
	inner  app.ListingQuery
	onList func()
}

func (s *swappingListing) Models(ctx context.Context, owner kernel.OwnerID) ([]app.ModelEntry, error) {
	es, err := s.inner.Models(ctx, owner)
	if s.onList != nil {
		s.onList()
	}
	return es, err
}

func (s *swappingListing) Keys(ctx context.Context, ids []domain.ModelID) (map[domain.ModelID]string, error) {
	return s.inner.Keys(ctx, ids)
}

// TestModelsListUsesSingleBundleSnapshot verifies that GET /models captures one
// immutable ModelBundle snapshot per request even when the underlying
// BundleStore refreshes mid-request between Catalog.ListWithBundle and JSON
// projection.
func TestModelsListUsesSingleBundleSnapshot(t *testing.T) {
	t.Parallel()
	bundles := domain.NewBundleStore()
	bundleA := []byte(`{
		"version": 1,
		"catalog": [{"id": "snap-model", "name": "Snap A", "context_window": 100000}],
		"thinking_families": [{"name": "snap", "pattern": "^snap-", "official": ["low"]}]
	}`)
	bundleB := []byte(`{
		"version": 1,
		"catalog": [{"id": "snap-model", "name": "Snap B", "context_window": 100000}],
		"thinking_families": [{"name": "snap", "pattern": "^snap-", "official": ["high", "max"]}]
	}`)
	if err := bundles.Apply(bundleA); err != nil {
		t.Fatal(err)
	}

	env := newFakes()
	m, err := domain.NewCatalogModel("mdl_snap", domain.OwnerScope(alice.Owner), "Snap Model", app.UndeclaredCaps("snap-model", 100000))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.SetClientKey("snap-model"); err != nil {
		t.Fatal(err)
	}
	if err := env.catalog.Save(t.Context(), m); err != nil {
		t.Fatal(err)
	}

	swapped := false
	listing := &swappingListing{
		inner: env.catalog,
		onList: func() {
			if !swapped {
				swapped = true
				if err := bundles.Apply(bundleB); err != nil {
					t.Errorf("mid-request Apply(bundleB): %v", err)
				}
			}
		},
	}
	env.services.Catalog = app.NewCatalog(env.catalog, env.channels, listing, app.WithBundleStore(bundles))
	mux := newTestMux(env.services)

	rec := do(t, mux, alice, http.MethodGet, "/models", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /models = %d: %s", rec.Code, rec.Body.String())
	}
	if !swapped {
		t.Fatal("expected mid-request bundle swap to run")
	}

	var got []modelEntryJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d models, want 1", len(got))
	}
	// Must reflect bundleA consistently (not bundleB's ["high", "max"]).
	wantA := []kernel.ThinkingLevel{kernel.ThinkingLow}
	if !slices.Equal(got[0].OfficialThinkingLevels, wantA) {
		t.Fatalf("first GET /models mixed bundle snapshots: OfficialThinkingLevels = %v, want %v", got[0].OfficialThinkingLevels, wantA)
	}

	// Subsequent request observes bundleB cleanly.
	rec2 := do(t, mux, alice, http.MethodGet, "/models", "")
	if rec2.Code != http.StatusOK {
		t.Fatalf("second GET /models = %d: %s", rec2.Code, rec2.Body.String())
	}
	var got2 []modelEntryJSON
	if err := json.Unmarshal(rec2.Body.Bytes(), &got2); err != nil {
		t.Fatalf("unmarshal second response: %v", err)
	}
	wantB := []kernel.ThinkingLevel{kernel.ThinkingHigh, kernel.ThinkingMax}
	if len(got2) != 1 || !slices.Equal(got2[0].OfficialThinkingLevels, wantB) {
		t.Fatalf("second GET /models OfficialThinkingLevels = %v, want %v", got2[0].OfficialThinkingLevels, wantB)
	}
}
