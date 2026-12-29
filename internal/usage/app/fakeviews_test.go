package app

import (
	"context"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/usage/domain"
)

func (db *fakeDB) OwnerHourly(_ context.Context, o kernel.OwnerID, from, to time.Time) ([]HourRow, error) {
	var out []HourRow
	for k, r := range db.rows {
		if k.View == domain.ViewOwnerHourly && k.Owner == o && !k.Hour.Before(from) && k.Hour.Before(to) {
			out = append(out, HourRow{k.Hour, k.CatalogModelID, k.ChannelID, r.c, r.tok})
		}
	}
	return out, nil
}

func (db *fakeDB) Tree(_ context.Context, o kernel.OwnerID, t kernel.TreeID) ([]TreeRow, error) {
	var out []TreeRow
	for k, r := range db.rows {
		if k.View == domain.ViewTree && k.Owner == o && k.TreeID == t {
			out = append(out, TreeRow{k.CatalogModelID, r.c, r.tok})
		}
	}
	return out, nil
}

func (db *fakeDB) Run(_ context.Context, o kernel.OwnerID, id kernel.RunID, s domain.Scope) (RunTotals, error) {
	var t RunTotals
	for k, r := range db.rows {
		if k.View == domain.ViewRun && k.Owner == o && k.RunID == id && k.Scope == s {
			t = RunTotals{t.Counts.Add(r.c), t.Tokens.Add(r.tok)}
		}
	}
	return t, nil
}

// Subtree walks the Self rows along ParentRunID, as the recursive CTE does.
func (db *fakeDB) Subtree(ctx context.Context, o kernel.OwnerID, id kernel.RunID) (RunTotals, error) {
	in := map[kernel.RunID]bool{id: true}
	for grew := true; grew; {
		grew = false
		for k := range db.rows {
			if k.View == domain.ViewRun && k.Scope == domain.ScopeSelf && k.Owner == o && in[k.ParentRunID] && !in[k.RunID] {
				in[k.RunID], grew = true, true
			}
		}
	}
	var t RunTotals
	for run := range in {
		s, _ := db.Run(ctx, o, run, domain.ScopeSelf)
		t = RunTotals{t.Counts.Add(s.Counts), t.Tokens.Add(s.Tokens)}
	}
	return t, nil
}

func (db *fakeDB) HasRun(_ context.Context, o kernel.OwnerID, id kernel.RunID) (bool, error) {
	for k := range db.rows {
		if k.View == domain.ViewRun && k.Owner == o && k.RunID == id && k.Scope == domain.ScopeSelf {
			return true, nil
		}
	}
	return false, nil
}

func (db *fakeDB) RunRequests(context.Context, kernel.OwnerID, kernel.RunID, string) (domain.Counts, error) {
	return domain.Counts{}, nil
}

func (db *fakeDB) SiteHourly(_ context.Context, from, to time.Time) ([]SiteRow, error) {
	sums := map[[2]string]*SiteRow{}
	for k, r := range db.rows {
		if k.View != domain.ViewOwnerHourly || k.Hour.Before(from) || !k.Hour.Before(to) {
			continue
		}
		key := [2]string{string(k.Owner), k.CatalogModelID}
		if sums[key] == nil {
			sums[key] = &SiteRow{Owner: k.Owner, CatalogModelID: k.CatalogModelID}
		}
		sums[key].Counts, sums[key].Tokens = sums[key].Counts.Add(r.c), sums[key].Tokens.Add(r.tok)
	}
	var out []SiteRow
	for _, r := range sums {
		out = append(out, *r)
	}
	return out, nil
}

func (db *fakeDB) Requests(context.Context, kernel.OwnerID, Filter, Cursor, int) ([]RequestRow, Cursor, error) {
	return nil, Cursor{}, nil
}

func (db *fakeDB) PositiveCreditedChannels(context.Context, store.Snapshot, kernel.OwnerID) ([]string, error) {
	return nil, nil
}

type captureRequestsViews struct {
	Views
	gotFilter Filter
}

func (c *captureRequestsViews) Requests(_ context.Context, _ kernel.OwnerID, f Filter, _ Cursor, _ int) ([]RequestRow, Cursor, error) {
	c.gotFilter = f
	return nil, Cursor{}, nil
}

// fakeClock is a kernel.Clock whose time moves only when set. Usage never
// waits, so the embedded nil Clock (NewTimer) is never called.
type fakeClock struct {
	kernel.Clock
	now time.Time
}

func (c *fakeClock) Now() time.Time { return c.now }
