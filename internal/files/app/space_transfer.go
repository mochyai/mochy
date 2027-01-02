package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

const maxObserveConcurrency = 8

// PublicURLReachable reports whether the underlying blob store issues
// client-reachable presigned URLs (external object storage rather than localfs
// or an internal-only endpoint).
func (s *Space) PublicURLReachable() bool {
	return s.blobs.Capabilities().PublicURLReachable
}

// Entries returns owner's readable cloud-space entries matching paths in one
// batched read transaction. Missing or unreadable paths are omitted.
func (s *Space) Entries(ctx context.Context, owner kernel.OwnerID, paths []domain.Path) (map[domain.Path]domain.EntryView, error) {
	if len(paths) == 0 {
		return map[domain.Path]domain.EntryView{}, nil
	}
	a := userOf(owner)
	var raw map[domain.Path]domain.EntryView
	err := s.tx.read(ctx, func(st Store) (err error) {
		raw = nil
		raw, err = st.Entries(owner, paths)
		return err
	})
	if err != nil {
		return nil, err
	}
	out := make(map[domain.Path]domain.EntryView, len(raw))
	for p, ev := range raw {
		if s.cfg.grants.CanRead(a, owner, p) == nil {
			out[p] = ev
		}
	}
	return out, nil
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
	var pending []domain.Object
	seenPending := make(map[domain.ObjectID]bool, len(ids))
	for _, id := range ids {
		o, ok := byID[id]
		if !ok || o.Owner() != owner {
			return nil, fmt.Errorf("%w: object %s", domain.ErrNotFound, id)
		}
		if o.Use() != domain.UseEntry {
			return nil, fmt.Errorf("%w: object %s is not a space entry", domain.ErrObjectMisbound, id)
		}
		if !o.NeedsObservation() || seenPending[id] {
			continue
		}
		seenPending[id] = true
		pending = append(pending, o)
	}
	observations, err := observeBatch(ctx, s.blobs, pending)
	if err != nil {
		return nil, err
	}

	a := userOf(owner)
	now := s.clock.Now()
	var (
		gatedAny    bool
		gatedAll    []NamespaceGate
		gatedSeen   = map[domain.Path]bool{}
		gatedEpochs = map[domain.ObjectID]*int64{}
	)
	for _, id := range ids {
		o := byID[id]
		og := s.cfg.matchingGates(o.Target())
		if len(og) == 0 {
			continue
		}
		be := o.BoundEpoch()
		if be == nil {
			return nil, ErrStaleGateCredential
		}
		gatedAny = true
		gatedEpochs[id] = be
		for _, g := range og {
			if !gatedSeen[g.Prefix()] {
				gatedSeen[g.Prefix()] = true
				gatedAll = append(gatedAll, g)
			}
		}
	}
	runCommit := func(lockAll bool) ([]domain.EntryView, error) {
		var committed []domain.EntryView
		txErr := s.tx.t.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			var lockedEpochs map[domain.Path]int64
			if lockAll {
				var gerr error
				lockedEpochs, gerr = s.cfg.checkAndLockGates(ctx, tx, owner, false, nil, s.cfg.gates)
				if gerr != nil {
					return gerr
				}
			} else if gatedAny {
				for _, id := range ids {
					be, ok := gatedEpochs[id]
					if !ok {
						continue
					}
					if _, err := s.cfg.checkAndLockGates(ctx, tx, owner, true, be, s.cfg.matchingGates(byID[id].Target())); err != nil {
						return err
					}
				}
			}
			st := s.tx.b.Bind(ctx, tx)
			if err := st.LockOwnerNamespace(owner); err != nil {
				return err
			}
			views := make([]domain.EntryView, 0, len(ids))
			var candidates []domain.ObjectID
			hitGate := false
			for _, id := range ids {
				o, v, err := st.Object(owner, id)
				if err != nil {
					return err
				}
				if o.Use() != domain.UseEntry {
					return fmt.Errorf("%w: object %s is not a space entry", domain.ErrObjectMisbound, id)
				}
				if og := s.cfg.matchingGates(o.Target()); len(og) > 0 {
					if !lockAll && !gatedAny {
						return errGateRetry
					}
					cur := o.BoundEpoch()
					if cur == nil {
						return ErrStaleGateCredential
					}
					if want, ok := gatedEpochs[id]; ok {
						if *cur != *want {
							return ErrStaleGateCredential
						}
					} else {
						for _, g := range og {
							ep, ok := lockedEpochs[g.Prefix()]
							if !ok || *cur != ep {
								return ErrStaleGateCredential
							}
						}
					}
					hitGate = true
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
				if err := s.cfg.releaseReplacedCandidates(tx, st, owner, candidates, now); err != nil {
					return err
				}
			}
			if gatedAny || hitGate {
				gatesToNotify := gatedAll
				if len(gatesToNotify) == 0 {
					gatesToNotify = s.cfg.gates
				}
				if err := s.cfg.afterMutateGates(ctx, tx, owner, gatesToNotify); err != nil {
					return err
				}
			}
			tx.OnCommit(func() {
				committed = views
			})
			return nil
		})
		return committed, txErr
	}
	committed, err := runCommit(false)
	if errors.Is(err, errGateRetry) {
		committed, err = runCommit(true)
	}
	if err != nil {
		return nil, err
	}
	return committed, nil
}

// observeBatch verifies distinct pending blobs outside any database
// transaction with bounded concurrency, cancelling remaining Stat calls on the
// first error.
func observeBatch(ctx context.Context, blobs Blobs, objects []domain.Object) (map[domain.ObjectID]*domain.Observed, error) {
	if len(objects) == 0 {
		return nil, nil
	}
	if len(objects) == 1 {
		obs, err := observe(ctx, blobs, objects[0].Key())
		if err != nil {
			return nil, err
		}
		return map[domain.ObjectID]*domain.Observed{objects[0].ID(): obs}, nil
	}
	obsCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	results := make([]*domain.Observed, len(objects))
	sem := make(chan struct{}, min(len(objects), maxObserveConcurrency))
	var wg sync.WaitGroup
	for i, obj := range objects {
		if obsCtx.Err() != nil {
			break
		}
		select {
		case sem <- struct{}{}:
		case <-obsCtx.Done():
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			if obsCtx.Err() != nil {
				return
			}
			obs, err := observe(obsCtx, blobs, obj.Key())
			if err != nil {
				cancel(err)
				return
			}
			results[i] = obs
		}()
	}
	wg.Wait()
	if err := context.Cause(obsCtx); err != nil {
		return nil, err
	}
	out := make(map[domain.ObjectID]*domain.Observed, len(objects))
	for i, o := range objects {
		out[o.ID()] = results[i]
	}
	return out, nil
}

// PutStreamUnique streams body into dir under filename without overwriting any
// existing entry: inside LockOwnerNamespace it atomically selects the first
// unoccupied path (filename, "stem (1).ext", "stem (2).ext", ...), keeping the
// immutable blob write outside the database transaction.
func (s *Space) PutStreamUnique(ctx context.Context, owner kernel.OwnerID, dir domain.Path, filename string, body io.ReadSeeker, mediaType string,
	check func(context.Context, store.Tx) error) (domain.EntryView, error) {
	return s.write.doUnique(ctx, WriteRequest{
		Actor:     userOf(owner),
		Body:      body,
		MediaType: mediaType,
		Check:     check,
	}, dir, filename)
}

// SaveReader spools r up to limit bytes in one pass (staying in memory up to
// spoolMemCap and spilling to a temporary file beyond that) and publishes it
// into dir under filename. When expectedSize >= 0, a size mismatch returns
// domain.ErrVersionConflict before any DB or blob write. When unique is true it
// atomically selects the first unoccupied path under LockOwnerNamespace;
// otherwise it overwrites any existing entry at dir/filename. Returns
// domain.ErrTooLarge if r exceeds the effective limit.
func (s *Space) SaveReader(ctx context.Context, owner kernel.OwnerID, dir domain.Path, filename string, r io.Reader, expectedSize, limit int64, mediaType string, unique bool) (domain.EntryView, error) {
	maxLimit := s.cfg.limits.MaxSize(domain.UseEntry)
	if limit <= 0 || limit > maxLimit {
		limit = maxLimit
	}
	stream, err := spoolBounded(r, limit)
	if err != nil {
		return domain.EntryView{}, err
	}
	defer func() {
		_ = stream.Close() // best-effort temp file cleanup
	}()
	if expectedSize >= 0 && stream.Size != expectedSize {
		return domain.EntryView{}, fmt.Errorf("%w: file size changed during read (%d != %d)", domain.ErrVersionConflict, stream.Size, expectedSize)
	}
	req := WriteRequest{
		Actor:     userOf(owner),
		measured:  stream,
		MediaType: mediaType,
	}
	if unique {
		return s.write.doUnique(ctx, req, dir, filename)
	}
	cleaned, err := domain.SpaceFilenameInDir(dir, filename, "")
	if err != nil {
		return domain.EntryView{}, err
	}
	target, err := joinDirFilename(dir, cleaned)
	if err != nil {
		return domain.EntryView{}, err
	}
	req.Path = target
	return s.put.Do(ctx, req)
}
