package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// WriteRequest is a server-side write of a whole entry. When Body is non-nil
// it is streamed in bounded memory instead of reading Data.
type WriteRequest struct {
	Actor     domain.Actor
	Path      domain.Path
	Data      []byte
	Body      io.ReadSeeker
	measured  *measuredStream
	MediaType string
	// Expected is the entry's present token; "" requires the path empty.
	Expected domain.EntryToken
	// ExpectedFileID, when set alongside Expected, additionally pins the
	// existing entry's immutable FileID so a deleted-and-copied sibling sharing
	// the same ObjectID cannot be clobbered.
	ExpectedFileID domain.FileID
	// HasBoundEpoch and BoundEpoch optionally pin an initiation-time namespace
	// epoch across multi-step writes and retries.
	HasBoundEpoch bool
	BoundEpoch    int64
	// Check, when set, runs in the transaction that publishes the entry,
	// before LockOwnerNamespace and before publication; an error leaves the
	// entry unpublished.
	Check func(context.Context, store.Tx) error
}

// WriteEntry writes bytes to a path: pending row first, then the blob,
// then the bind that swaps the entry and checks candidate object release.
type WriteEntry struct {
	tx    txRepos
	blobs Blobs
	clock Clock
	cfg   Config
}

func NewWriteEntry(t store.Transactor, bind Binder, b Blobs, c Clock, cfg Config) *WriteEntry {
	return &WriteEntry{tx: txRepos{t, bind}, blobs: b, clock: c, cfg: cfg}
}

// PreparedEntry is a prepared blob and its conditional entry publication.
// ApplyIn joins the caller's transaction; it performs no blob I/O.
type PreparedEntry struct {
	bind       Binder
	owner      kernel.OwnerID
	path       domain.Path
	boundEpoch *int64
	changes    Changes
	candidates []domain.ObjectID
	cfg        Config
	clock      Clock
	view       domain.EntryView
}

// View returns the EntryView that ApplyIn will publish.
func (w *PreparedEntry) View() domain.EntryView { return w.view }

func (w *PreparedEntry) ApplyIn(ctx context.Context, tx store.Tx) error {
	return publishEntryInTx(ctx, tx, w.bind, w.cfg, w.clock, w.owner, w.cfg.matchingGates(w.path), w.boundEpoch,
		func(Store) (Changes, []domain.ObjectID, error) {
			return w.changes, w.candidates, nil
		})
}

func (u *WriteEntry) Do(ctx context.Context, r WriteRequest) (domain.EntryView, error) {
	w, err := u.Prepare(ctx, r)
	if err != nil {
		return domain.EntryView{}, err
	}
	err = u.tx.t.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		if r.Check != nil {
			if err := r.Check(ctx, tx); err != nil {
				return err
			}
		}
		return w.ApplyIn(ctx, tx)
	})
	if err != nil {
		return domain.EntryView{}, err
	}
	return w.view, nil
}

type stagedEntry struct {
	obj        domain.Object
	obs        *domain.Observed
	cur        slot
	gates      []NamespaceGate
	boundEpoch *int64
}

// stage runs phases 1 and 2 of an entry write: validates access, measures the
// payload, records the pending object (and optional current slot) under gate
// fencing, and writes the immutable blob outside any database transaction.
func (u *WriteEntry) stage(ctx context.Context, r WriteRequest, readExisting bool) (*stagedEntry, error) {
	if err := u.cfg.grants.CanWrite(r.Actor, r.Actor.Owner, r.Path); err != nil {
		return nil, err
	}
	maxSize := u.cfg.limits.MaxSize(domain.UseEntry)
	var (
		stream *measuredStream
		err    error
	)
	if r.measured != nil {
		if r.measured.Size > maxSize {
			return nil, fmt.Errorf("%w: more than %d bytes", domain.ErrTooLarge, maxSize)
		}
		stream = r.measured
	} else {
		stream, err = measureUpload(r.Body, r.Data, maxSize)
		if err != nil {
			return nil, err
		}
	}
	d := domain.Declared{Size: stream.Size, Hash: stream.Hash, MD5: stream.MD5, MediaType: r.MediaType}
	o, err := domain.NewPending(r.Actor.Owner, domain.UseEntry, d, r.Path, u.clock.Now(), u.cfg.limits)
	if err != nil {
		return nil, err
	}
	var initEpoch *int64
	if r.HasBoundEpoch {
		ep := r.BoundEpoch
		initEpoch = &ep
	}
	var (
		cur        slot
		boundEpoch = initEpoch
	)
	gates := u.cfg.matchingGates(r.Path)
	err = u.tx.doTx(ctx, func(tx store.Tx, s Store) error {
		pendingObj := o
		nextEpoch := initEpoch
		var nextCur slot
		if len(gates) > 0 {
			epochs, gerr := u.cfg.checkAndLockGates(ctx, tx, r.Actor.Owner, false, nextEpoch, gates)
			if gerr != nil {
				return gerr
			}
			if err := s.LockOwnerNamespace(r.Actor.Owner); err != nil {
				return err
			}
			ep := epochs[gates[0].Prefix()]
			nextEpoch = &ep
			pendingObj = pendingObj.WithBoundEpoch(ep)
		}
		if readExisting {
			var rerr error
			if nextCur, rerr = readSlot(s, r.Actor.Owner, r.Path); rerr != nil {
				return rerr
			}
		}
		if err := u.cfg.newPending(s, pendingObj, ""); err != nil {
			return err
		}
		tx.OnCommit(func() {
			o = pendingObj
			boundEpoch = nextEpoch
			cur = nextCur
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	obs, err := putMeasured(ctx, u.blobs, o, stream)
	if err != nil {
		return nil, err
	}
	return &stagedEntry{
		obj:        o,
		obs:        obs,
		cur:        cur,
		gates:      gates,
		boundEpoch: boundEpoch,
	}, nil
}

// publishEntryInTx enforces gate verification, owner namespace locking,
// mutation application, candidate object release, and post-mutation gate
// notification in the canonical lock order inside tx.
func publishEntryInTx(
	ctx context.Context,
	tx store.Tx,
	bind Binder,
	cfg Config,
	clock Clock,
	owner kernel.OwnerID,
	gates []NamespaceGate,
	boundEpoch *int64,
	mutate func(Store) (Changes, []domain.ObjectID, error),
) error {
	if len(gates) > 0 {
		if _, err := cfg.checkAndLockGates(ctx, tx, owner, true, boundEpoch, gates); err != nil {
			return err
		}
	}
	s := bind.Bind(ctx, tx)
	if err := s.LockOwnerNamespace(owner); err != nil {
		return err
	}
	ch, candidates, err := mutate(s)
	if err != nil {
		return err
	}
	if err := s.Apply(ch); err != nil {
		return err
	}
	if len(candidates) > 0 {
		if err := cfg.releaseReplacedCandidates(tx, s, owner, candidates, clock.Now()); err != nil {
			return err
		}
	}
	return cfg.afterMutateGates(ctx, tx, owner, gates)
}

// Prepare writes the immutable blob; ApplyIn publishes it under the caller's
// transaction conditions. Unpublished objects use the normal reclaim path.
func (u *WriteEntry) Prepare(ctx context.Context, r WriteRequest) (*PreparedEntry, error) {
	staged, err := u.stage(ctx, r, true)
	if err != nil {
		return nil, err
	}
	now := u.clock.Now()
	if r.Expected != "" && r.ExpectedFileID != "" && (staged.cur.entry == nil || staged.cur.entry.FileID() != r.ExpectedFileID) {
		return nil, domain.ErrVersionConflict
	}
	pl, err := domain.PlaceEntry(r.Actor, r.Path, staged.cur.entry, staged.cur.obj, staged.obj, staged.obs, r.Expected, u.cfg.grants, now)
	if err != nil {
		return nil, err
	}
	versions := map[domain.ObjectID]Version{staged.obj.ID(): firstVersion}
	ch := u.cfg.placementChanges(pl, versions, now)
	if r.Expected != "" && r.ExpectedFileID != "" {
		for i := range ch.Entries {
			if !ch.Entries[i].Delete {
				ch.Entries[i].ExpectedFileID = r.ExpectedFileID
			}
		}
	}
	return &PreparedEntry{
		bind:       u.tx.b,
		owner:      r.Actor.Owner,
		path:       r.Path,
		boundEpoch: staged.boundEpoch,
		changes:    ch,
		candidates: pl.CandidateRelease,
		cfg:        u.cfg,
		clock:      u.clock,
		view:       pl.Entry.View(),
	}, nil
}

// doUnique streams r into dir under filename without overwriting any existing
// entry: it stages the pending object and immutable blob outside the database
// transaction, then atomically selects the first unoccupied path under
// LockOwnerNamespace before publishing.
func (u *WriteEntry) doUnique(ctx context.Context, r WriteRequest, dir domain.Path, filename string) (domain.EntryView, error) {
	initialName, err := domain.SpaceFilenameInDir(dir, filename, "")
	if err != nil {
		return domain.EntryView{}, err
	}
	initialTarget, err := joinDirFilename(dir, initialName)
	if err != nil {
		return domain.EntryView{}, err
	}
	r.Path = initialTarget
	staged, err := u.stage(ctx, r, false)
	if err != nil {
		return domain.EntryView{}, err
	}
	var out domain.EntryView
	err = u.tx.t.InTx(ctx, func(txCtx context.Context, tx store.Tx) error {
		if r.Check != nil {
			if err := r.Check(txCtx, tx); err != nil {
				return err
			}
		}
		var view domain.EntryView
		if err := publishEntryInTx(txCtx, tx, u.tx.b, u.cfg, u.clock, r.Actor.Owner, staged.gates, staged.boundEpoch,
			func(st Store) (Changes, []domain.ObjectID, error) {
				targetPath, err := pickUniquePath(st, r.Actor.Owner, dir, filename, 1)
				if err != nil {
					return Changes{}, nil, err
				}
				if err := u.cfg.grants.CanWrite(r.Actor, r.Actor.Owner, targetPath); err != nil {
					return Changes{}, nil, err
				}
				curObj, objVer, err := st.Object(r.Actor.Owner, staged.obj.ID())
				if err != nil {
					return Changes{}, nil, err
				}
				if targetPath != curObj.Target() {
					curObj.SetTarget(targetPath)
					if err := st.UpdateObjectTarget(r.Actor.Owner, curObj.ID(), targetPath); err != nil {
						return Changes{}, nil, err
					}
				}
				now := u.clock.Now()
				pl, err := domain.PlaceEntry(r.Actor, targetPath, nil, nil, curObj, staged.obs, "", u.cfg.grants, now)
				if err != nil {
					return Changes{}, nil, err
				}
				view = pl.Entry.View()
				return u.cfg.placementChanges(pl, map[domain.ObjectID]Version{curObj.ID(): objVer}, now), pl.CandidateRelease, nil
			}); err != nil {
			return err
		}
		tx.OnCommit(func() { out = view })
		return nil
	})
	return out, err
}

func joinDirFilename(dir domain.Path, name string) (domain.Path, error) {
	if dir.IsRoot() {
		return domain.ParsePath(name)
	}
	return domain.ParsePath(dir.String() + "/" + name)
}

// pickUniquePath returns the first unoccupied path under dir (root or
// subdirectory) for filename: cleaned filename first, then
// "stem (startSuffix).ext", "stem (startSuffix+1).ext", ... up to 1000,
// falling back to a unique object-id suffix.
func pickUniquePath(s Store, owner kernel.OwnerID, dir domain.Path, filename string, startSuffix int) (domain.Path, error) {
	for n := startSuffix - 1; n <= 1000; n++ {
		suffix := ""
		if n >= startSuffix {
			suffix = fmt.Sprintf(" (%d)", n)
		}
		name, err := domain.SpaceFilenameInDir(dir, filename, suffix)
		if err != nil {
			return domain.Path{}, err
		}
		p, err := joinDirFilename(dir, name)
		if err != nil {
			return domain.Path{}, err
		}
		_, err = s.Entry(owner, p)
		if errors.Is(err, domain.ErrNotFound) {
			return p, nil
		}
		if err != nil {
			return domain.Path{}, err
		}
	}
	fallback, err := domain.SpaceFilenameInDir(dir, filename, "-"+string(domain.NewObjectID()))
	if err != nil {
		return domain.Path{}, err
	}
	return joinDirFilename(dir, fallback)
}

// DeleteEntry removes an entry and releases its object when unreferenced.
type DeleteEntry struct {
	tx    txRepos
	clock Clock
	cfg   Config
}

func NewDeleteEntry(t store.Transactor, bind Binder, c Clock, cfg Config) *DeleteEntry {
	return &DeleteEntry{tx: txRepos{t, bind}, clock: c, cfg: cfg}
}

func (u *DeleteEntry) Do(ctx context.Context, a domain.Actor, p domain.Path, expected domain.EntryToken, check func(context.Context, store.Tx) error) error {
	return u.tx.t.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		if check != nil {
			if err := check(ctx, tx); err != nil {
				return err
			}
		}
		return u.DeleteIn(ctx, tx, a, p, expected)
	})
}

// DeleteIn removes an entry and releases its object inside the caller's
// transaction.
func (u *DeleteEntry) DeleteIn(ctx context.Context, tx store.Tx, a domain.Actor, p domain.Path, expected domain.EntryToken) error {
	return u.DeleteInWithFileID(ctx, tx, a, p, expected, "")
}

// DeleteInWithFileID removes an entry matching both expected token and (when
// non-empty) expectedFileID inside the caller's transaction.
func (u *DeleteEntry) DeleteInWithFileID(ctx context.Context, tx store.Tx, a domain.Actor, p domain.Path, expected domain.EntryToken, expectedFileID domain.FileID) error {
	gates := u.cfg.matchingGates(p)
	if len(gates) > 0 {
		if _, err := u.cfg.checkAndLockGates(ctx, tx, a.Owner, false, nil, gates); err != nil {
			return err
		}
	}
	s := u.tx.b.Bind(ctx, tx)
	if err := s.LockOwnerNamespace(a.Owner); err != nil {
		return err
	}
	cur, err := readSlot(s, a.Owner, p)
	if err != nil {
		return err
	}
	if cur.entry == nil {
		return domain.ErrNotFound
	}
	if expectedFileID != "" && cur.entry.FileID() != expectedFileID {
		return domain.ErrVersionConflict
	}
	pl, err := domain.RemoveEntry(a, *cur.entry, *cur.obj, expected, u.cfg.grants)
	if err != nil {
		return err
	}
	now := u.clock.Now()
	ch := u.cfg.placementChanges(pl, nil, now)
	if expectedFileID != "" {
		for i := range ch.Entries {
			if ch.Entries[i].Delete {
				ch.Entries[i].ExpectedFileID = expectedFileID
			}
		}
	}
	if err := s.Apply(ch); err != nil {
		return err
	}
	candidates := slices.Clone(pl.CandidateRelease)
	if fid := cur.entry.FileID(); fid != "" {
		revokedObjIDs, err := s.RevokeReferencesByFiles(a.Owner, []domain.FileID{fid}, now)
		if err != nil {
			return err
		}
		candidates = append(candidates, revokedObjIDs...)
		owner := a.Owner
		tx.OnCommit(func() { u.cfg.invalidateOwnerURLs(owner) })
	}
	if err := u.cfg.releaseCandidates(tx, s, a.Owner, candidates, now); err != nil {
		return err
	}
	return u.cfg.afterMutateGates(ctx, tx, a.Owner, gates)
}
