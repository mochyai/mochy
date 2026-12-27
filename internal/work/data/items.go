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

// Orphans returns all Running items of kinds held by this process's current
// identity, ordered oldest-first by (started_at, id).
func (s *Store) Orphans(ctx context.Context, kinds []domain.KindName) ([]domain.ClaimableView, error) {
	if len(kinds) == 0 {
		return nil, nil
	}
	var out []domain.ClaimableView
	err := s.read(ctx, func(h store.Snapshot) (err error) {
		out, err = s.queryViews(query.Of(h),
			`state = 2 AND holder = ? AND kind IN `+s.inJSON()+` ORDER BY started_at, id`,
			s.db.Process().Holder(), kindsJSON(kinds))
		return err
	})
	return out, err
}

func (s *Store) views(q query.Q, where string, limit int, args ...any) ([]domain.ClaimableView, error) {
	if limit <= 0 {
		return nil, nil
	}
	return s.queryViews(q, where+` LIMIT ?`, append(args, int64(limit))...)
}

func (s *Store) queryViews(q query.Q, where string, args ...any) ([]domain.ClaimableView, error) {
	rs, err := q.Query(`SELECT id, kind, state, due, fence_key FROM work_items WHERE `+where, args...)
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
