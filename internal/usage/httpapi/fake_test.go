package httpapi_test

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/usage/app"
	"github.com/mochyai/mochy/internal/usage/domain"
)

// ownerData is everything one owner has recorded.
type ownerData struct {
	hours    []app.HourRow
	trees    map[kernel.TreeID][]app.TreeRow
	runs     map[kernel.RunID]map[domain.Scope]app.RunTotals
	requests []app.RequestRow // in (StartedAt, ID) order
}

// views is an app.Views that keeps each owner's data apart, so a handler
// that asked with the wrong owner would see the other owner's rows.
type views struct {
	data map[kernel.OwnerID]ownerData
	err  error
	// lastFilter is the Filter of the last Requests call.
	lastFilter app.Filter
}

var errStorage = errors.New("fake storage failure")

func (v *views) OwnerHourly(_ context.Context, o kernel.OwnerID, from, to time.Time) ([]app.HourRow, error) {
	var out []app.HourRow
	for _, h := range v.data[o].hours {
		if !h.Hour.Before(from) && h.Hour.Before(to) {
			out = append(out, h)
		}
	}
	return out, v.err
}

func (v *views) Tree(_ context.Context, o kernel.OwnerID, t kernel.TreeID) ([]app.TreeRow, error) {
	return v.data[o].trees[t], v.err
}

func (v *views) Run(_ context.Context, o kernel.OwnerID, r kernel.RunID, s domain.Scope) (app.RunTotals, error) {
	return v.data[o].runs[r][s], v.err
}

func (v *views) Subtree(_ context.Context, o kernel.OwnerID, r kernel.RunID) (app.RunTotals, error) {
	return v.data[o].runs[r][domain.ScopeSubtree], v.err
}

func (v *views) HasRun(_ context.Context, o kernel.OwnerID, r kernel.RunID) (bool, error) {
	_, ok := v.data[o].runs[r][domain.ScopeSelf]
	return ok, v.err
}

func (v *views) RunRequests(context.Context, kernel.OwnerID, kernel.RunID, string) (domain.Counts, error) {
	return domain.Counts{}, v.err
}

func (v *views) SiteHourly(_ context.Context, from, to time.Time) ([]app.SiteRow, error) {
	var out []app.SiteRow
	for o, d := range v.data {
		for _, h := range d.hours {
			if !h.Hour.Before(from) && h.Hour.Before(to) {
				out = append(out, app.SiteRow{Owner: o, CatalogModelID: h.CatalogModelID, Counts: h.Counts, Tokens: h.Tokens})
			}
		}
	}
	return out, v.err
}

func (v *views) Requests(_ context.Context, o kernel.OwnerID, f app.Filter, c app.Cursor, limit int) ([]app.RequestRow, app.Cursor, error) {
	v.lastFilter = f
	var rows []app.RequestRow
	for _, r := range v.data[o].requests {
		if f.ChannelID != "" && r.Attribution.ChannelID != f.ChannelID {
			continue
		}
		rows = append(rows, r)
	}
	if f.Desc {
		slices.Reverse(rows)
	}
	if c != (app.Cursor{}) {
		i := slices.IndexFunc(rows, func(r app.RequestRow) bool {
			if f.Desc {
				return r.StartedAt.Before(c.StartedAt) || r.StartedAt.Equal(c.StartedAt) && r.ID < c.RequestID
			}
			return r.StartedAt.After(c.StartedAt) || r.StartedAt.Equal(c.StartedAt) && r.ID > c.RequestID
		})
		if i < 0 {
			i = len(rows)
		}
		rows = rows[i:]
	}
	if len(rows) <= limit {
		return rows, app.Cursor{}, v.err
	}
	last := rows[limit-1]
	return rows[:limit], app.Cursor{StartedAt: last.StartedAt, RequestID: last.ID}, v.err
}

func (v *views) PositiveCreditedChannels(context.Context, store.Snapshot, kernel.OwnerID) ([]string, error) {
	return nil, v.err
}
