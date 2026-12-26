package data

import (
	"context"
	"encoding/json"
	"time"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/work/app"
	"github.com/mochyai/mochy/internal/work/domain"
)

// Candidates reads the whole round in one snapshot: Running items whose
// holder is not among the live holders (D-r2-7, on the (state, holder)
// index), due Scheduled items in the rest of limit, and the earliest Due
// after now. Takeovers and NextDue are exact; Due leaves out the items
// waiting for a key a live holder keeps.
func (s *Store) Candidates(ctx context.Context, kinds []domain.KindName, now time.Time, limit int) (app.Round, error) {
	if len(kinds) == 0 {
		return app.Round{}, nil
	}
	ks := kindsJSON(kinds)
	var r app.Round
	err := s.read(ctx, func(h store.Snapshot) (err error) {
		q := query.Of(h)
		live, _, err := s.db.Process().Live(h)
		if err != nil {
			return err
		}
		r.Takeovers, err = s.views(q, `state = 2 AND holder NOT IN `+s.inJSON()+` AND kind IN `+s.inJSON()+`
			ORDER BY started_at`, limit, stringsJSON(live), ks)
		if err != nil {
			return err
		}
		// An item whose FenceKey a live holder's Running item keeps cannot be
		// claimed, so it is not read: left in, the oldest such items fill
		// the limit and hide every claimable one behind them.
		r.Due, err = s.views(q, `state = 1 AND due <= ? AND kind IN `+s.inJSON()+`
			AND fence_key NOT IN (SELECT fence_key FROM work_items WHERE state = 2 AND holder IN `+s.inJSON()+`)
			ORDER BY due`, limit-len(r.Takeovers), now, ks, stringsJSON(live))
		if err != nil {
			return err
		}
		// A due item the round left waits for its FenceKey, not for a time.
		var next *time.Time
		err = q.QueryRow(`SELECT MIN(due) FROM work_items WHERE state = 1 AND due > ? AND kind IN `+s.inJSON(),
			now, ks).Scan(&next)
		if next != nil {
			r.NextDue, r.HasNext = *next, true
		}
		return err
	})
	if err != nil {
		return app.Round{}, err
	}
	return r, nil
}

// defaultOrphanLimit bounds Orphans when callers pass limit <= 0 so scans are
// never unbounded.
const defaultOrphanLimit = 256

// Orphans returns one bounded page of Running items of kinds held by this
// identity, ordered by (started_at, id), excluding exclude in SQL and starting
// strictly after after (when after.ID != "").
func (s *Store) Orphans(ctx context.Context, kinds []domain.KindName, exclude []domain.ItemID, after app.OrphanCursor, limit int) (app.OrphanPage, error) {
	if len(kinds) == 0 {
		return app.OrphanPage{}, nil
	}
	if limit <= 0 {
		limit = defaultOrphanLimit
	}
	var page app.OrphanPage
	err := s.read(ctx, func(h store.Snapshot) error {
		q := query.Of(h)
		where := `state = 2 AND holder = ? AND kind IN ` + s.inJSON()
		args := []any{s.db.Process().Holder(), kindsJSON(kinds)}
		if len(exclude) > 0 {
			// PostgreSQL plans NOT EXISTS over jsonb_array_elements_text as a
			// Hash Anti Join; SQLite uses an ephemeral B-tree for NOT IN json_each.
			where += query.Pick(s.db.Engine(),
				` AND NOT EXISTS (SELECT 1 FROM jsonb_array_elements_text(CAST(? AS jsonb)) AS ex(id) WHERE ex.id = work_items.id)`,
				` AND id NOT IN (SELECT value FROM json_each(?))`)
			args = append(args, itemIDsJSON(exclude))
		}
		if after.ID != "" {
			where += ` AND (started_at > ? OR (started_at = ? AND id > ?))`
			args = append(args, after.StartedAt, after.StartedAt, string(after.ID))
		}
		stmt := `SELECT id, kind, state, due, fence_key, started_at FROM work_items WHERE ` + where + ` ORDER BY started_at, id LIMIT ?`
		args = append(args, int64(limit+1))
		rs, err := q.Query(stmt, args...)
		if err != nil {
			return err
		}
		defer rs.Close()
		var out []domain.ClaimableView
		var last app.OrphanCursor
		var more bool
		for rs.Next() {
			var v domain.ClaimableView
			var state int64
			var started *time.Time
			if err := rs.Scan(&v.ID, &v.Kind, &state, &v.Due, &v.FenceKey, &started); err != nil {
				return err
			}
			if len(out) == limit {
				more = true
				break
			}
			v.State = domain.ItemState(state)
			v.StartedAt = timeOf(started)
			out = append(out, v)
			last = app.OrphanCursor{StartedAt: v.StartedAt, ID: v.ID}
		}
		if err := rs.Err(); err != nil {
			return err
		}
		page = app.OrphanPage{Views: out, Next: last, More: more}
		return nil
	})
	if err != nil {
		return app.OrphanPage{}, err
	}
	return page, nil
}

func (s *Store) views(q query.Q, where string, limit int, args ...any) ([]domain.ClaimableView, error) {
	if limit <= 0 {
		return nil, nil
	}
	stmt := `SELECT id, kind, state, due, fence_key FROM work_items WHERE ` + where + ` LIMIT ?`
	args = append(args, int64(limit))
	rs, err := q.Query(stmt, args...)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []domain.ClaimableView
	for rs.Next() {
		var v domain.ClaimableView
		var state int64
		if err := rs.Scan(&v.ID, &v.Kind, &state, &v.Due, &v.FenceKey); err != nil {
			return nil, err
		}
		v.State = domain.ItemState(state)
		out = append(out, v)
	}
	return out, rs.Err()
}

func itemIDsJSON(ids []domain.ItemID) string {
	b, _ := json.Marshal(ids) // a []string always marshals
	return string(b)
}

func kindsJSON(kinds []domain.KindName) string {
	b, _ := json.Marshal(kinds) // a []string always marshals
	return string(b)
}

func stringsJSON(xs []string) string {
	if xs == nil {
		xs = []string{}
	}
	b, _ := json.Marshal(xs) // a []string always marshals
	return string(b)
}
