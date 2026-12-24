package httpapi

import (
	"context"
	"net/http"
	"testing"
	"time"

	identityapp "github.com/mochyai/mochy/internal/identity/app"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
	usageapp "github.com/mochyai/mochy/internal/usage/app"
	usagedomain "github.com/mochyai/mochy/internal/usage/domain"
)

type fixedClock struct{ now time.Time }

func (c fixedClock) Now() time.Time                    { return c.now }
func (fixedClock) NewTimer(time.Duration) kernel.Timer { return nil }

type fakeUsageViews struct {
	usageapp.Views
	rows    []usageapp.SiteRow
	gotFrom time.Time
	gotTo   time.Time
	called  int
}

func (f *fakeUsageViews) SiteHourly(_ context.Context, from, to time.Time) ([]usageapp.SiteRow, error) {
	f.called++
	f.gotFrom, f.gotTo = from, to
	return f.rows, nil
}

type fakeDirectoryNames struct {
	entries map[kernel.OwnerID]identityapp.Entry
}

func (f fakeDirectoryNames) Names(_ context.Context, owners []kernel.OwnerID) (map[kernel.OwnerID]identityapp.Entry, error) {
	out := map[kernel.OwnerID]identityapp.Entry{}
	for _, o := range owners {
		if e, ok := f.entries[o]; ok {
			out[o] = e
		}
	}
	return out, nil
}

func TestAdminUsageSummary(t *testing.T) {
	t.Parallel()
	f := newFakes()
	f.catalog.seed(domain.CatalogModelSnapshot{
		ID: "mdl_claude", ClientKey: "claude-opus-5-5", Scope: domain.OwnerScope("own_alice"), Name: "Claude",
	})
	views := &fakeUsageViews{
		rows: []usageapp.SiteRow{
			{
				Owner: "own_alice", CatalogModelID: "mdl_claude",
				Counts: usagedomain.Counts{Completed: 3, Failed: 1},
				Tokens: usagedomain.Tokens{Input: 1000, CachedInput: 200, CacheWrite: 50, Output: 500},
			},
			{
				Owner: "own_bob", CatalogModelID: "deleted-model",
				Counts: usagedomain.Counts{Completed: 1, Cancelled: 1},
				Tokens: usagedomain.Tokens{Input: 3000, Output: 1000},
			},
		},
	}
	dir := identityapp.NewDirectory(fakeDirectoryNames{
		entries: map[kernel.OwnerID]identityapp.Entry{
			"own_alice": {Subject: "sub_alice", DisplayName: "Alice"},
		},
	})
	now := time.Date(2026, 11, 22, 15, 30, 0, 0, time.UTC)
	f.services.SiteStats = usageapp.NewSiteStats(views)
	f.services.Directory = dir
	f.services.Clock = fixedClock{now: now}
	h := f.handler()

	// Unauthenticated -> 401; non-admin -> 403 without touching DB.
	if w := do(t, h, nil, "GET", "/admin/usage/summary", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauth = %d", w.Code)
	}
	if w := do(t, h, alice, "GET", "/admin/usage/summary", ""); w.Code != http.StatusForbidden {
		t.Fatalf("non-admin = %d %s", w.Code, w.Body)
	}
	if views.called != 0 {
		t.Fatalf("non-admin reached SiteHourly")
	}

	// Admin with no params: defaults to=next UTC hour, from=to-MaxStatsSpan.
	w := do(t, h, admin, "GET", "/admin/usage/summary", "")
	if w.Code != http.StatusOK {
		t.Fatalf("admin summary = %d %s", w.Code, w.Body)
	}
	wantTo := time.Date(2026, 11, 22, 16, 0, 0, 0, time.UTC)
	wantFrom := wantTo.Add(-usageapp.MaxStatsSpan)
	if !views.gotTo.Equal(wantTo) || !views.gotFrom.Equal(wantFrom) {
		t.Fatalf("window = [%v, %v), want [%v, %v)", views.gotFrom, views.gotTo, wantFrom, wantTo)
	}
	cells := jsonOf[[]usageCellJSON](t, w)
	if len(cells) != 2 {
		t.Fatalf("cells = %+v", cells)
	}
	// Sorted descending by total_tokens: bob (4000) before alice (1500).
	if cells[0].UserID != "own_bob" || cells[0].Model != "deleted-model" || cells[0].TotalTokens != 4000 || cells[0].Calls != 2 || cells[0].Failures != 1 {
		t.Fatalf("cell[0] = %+v", cells[0])
	}
	if cells[1].UserID != "sub_alice" || cells[1].UserName != "Alice" || cells[1].Model != "claude-opus-5-5" ||
		cells[1].Calls != 4 || cells[1].Failures != 1 || cells[1].CachedTokens != 200 || cells[1].CacheWriteTokens != 50 {
		t.Fatalf("cell[1] = %+v", cells[1])
	}
	if cells[1].CostUSD != usagedomain.EstimateUSD("claude-opus-5-5", 1500) {
		t.Fatalf("cost_usd = %v, want %v", cells[1].CostUSD, usagedomain.EstimateUSD("claude-opus-5-5", 1500))
	}

	// Inverted range returns empty JSON array [].
	w = do(t, h, admin, "GET", "/admin/usage/summary?from=2026-11-23T00:00:00Z&to=2026-11-22T00:00:00Z", "")
	if w.Code != http.StatusOK || w.Body.String() != "[]\n" {
		t.Fatalf("inverted range = %d %q", w.Code, w.Body.String())
	}
}
