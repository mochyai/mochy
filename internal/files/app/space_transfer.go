package app

import (
	"context"
	"fmt"

	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// PublicURLReachable reports whether the underlying blob store issues
// client-reachable presigned URLs (external object storage rather than localfs
// or an internal-only endpoint).
func (s *Space) PublicURLReachable() bool {
	return s.blobs.Capabilities().PublicURLReachable
}

// CommitEntryUploads verifies uploaded UseEntry blobs via metadata-only Stat
// outside any database transaction, then binds them in ONE locked transaction
// via domain.PlaceEntry (overwriting any existing entry while preserving its
// FileID, bumping Version, and releasing unreferenced replaced objects).
func (s *Space) CommitEntryUploads(ctx context.Context, owner kernel.OwnerID, ids []domain.ObjectID) ([]domain.EntryView, error) {
	if len(ids) == 0 {
		return nil, domain.ErrInvalidDeclaration
	}
	var loaded []domain.Object
	err := s.tx.read(ctx, func(st Store) (err error) {
		loaded = nil
		loaded, err = st.Objects(owner, ids)
		return err
	})
	if err != nil {
		return nil, err
	}
	byID := make(map[domain.ObjectID]domain.Object, len(loaded))
	for _, o := range loaded {
		byID[o.ID()] = o
	}
	observations := make(map[domain.ObjectID]*domain.Observed, len(ids))
	for _, id := range ids {
		o, ok := byID[id]
		if !ok || o.Owner() != owner {
			return nil, fmt.Errorf("%w: object %s", domain.ErrNotFound, id)
		}
		if o.Use() != domain.UseEntry {
			return nil, fmt.Errorf("%w: object %s is not a space entry", domain.ErrObjectMisbound, id)
		}
		if _, done := observations[id]; done || !o.NeedsObservation() {
			continue
		}
		obs, err := observe(ctx, s.blobs, o.Key())
		if err != nil {
			return nil, err
		}
		observations[id] = obs
	}

	a := userOf(owner)
	engine := engineOf(s.tx.t)
	now := s.clock.Now()
	var committed []domain.EntryView
	err = s.tx.t.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		st := s.tx.b.Bind(ctx, tx)
		if err := st.LockOwnerNamespace(engine, owner); err != nil {
			return err
		}
		views := make([]domain.EntryView, 0, len(ids))
		var candidates []domain.ObjectID
		for _, id := range ids {
			o, v, err := st.Object(owner, id)
			if err != nil {
				return err
			}
			if o.Use() != domain.UseEntry {
				return fmt.Errorf("%w: object %s is not a space entry", domain.ErrObjectMisbound, id)
			}
			cur, err := readSlot(st, owner, o.Target())
			if err != nil {
				return err
			}
			var expected domain.EntryToken
			if cur.entry != nil {
				expected = cur.entry.Token()
			}
			pl, err := domain.PlaceEntry(a, o.Target(), cur.entry, cur.obj, o, observations[id], expected, s.cfg.grants, now)
			if err != nil {
				return err
			}
			views = append(views, pl.Entry.View())
			if pl.Noop {
				continue
			}
			ch := s.cfg.placementChanges(pl, map[domain.ObjectID]Version{o.ID(): v}, now)
			if err := st.Apply(ch); err != nil {
				return err
			}
			candidates = append(candidates, pl.CandidateRelease...)
		}
		if len(candidates) > 0 {
			if err := s.cfg.releaseCandidates(tx, st, owner, candidates, now); err != nil {
				return err
			}
		}
		tx.OnCommit(func() {
			committed = views
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return committed, nil
}
