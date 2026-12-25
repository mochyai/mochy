package app

import (
	"context"
	"io"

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
	MediaType string
	// Expected is the entry's present token; "" requires the path empty.
	Expected domain.EntryToken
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

func NewWriteEntry(t Transactor, bind Binder, b Blobs, c Clock, cfg Config) *WriteEntry {
	return &WriteEntry{tx: txRepos{t, bind}, blobs: b, clock: c, cfg: cfg}
}

// PreparedEntry is a prepared blob and its conditional entry publication.
// ApplyIn joins the caller's transaction; it performs no blob I/O.
type PreparedEntry struct {
	bind       Binder
	engine     store.Engine
	owner      kernel.OwnerID
	changes    Changes
	candidates []domain.ObjectID
	cfg        Config
	clock      Clock
	view       domain.EntryView
}

// View returns the EntryView that ApplyIn will publish.
func (w *PreparedEntry) View() domain.EntryView { return w.view }

func (w *PreparedEntry) ApplyIn(ctx context.Context, tx store.Tx) error {
	s := w.bind.Bind(ctx, tx)
	if err := s.LockOwnerNamespace(w.engine, w.owner); err != nil {
		return err
	}
	if err := s.Apply(w.changes); err != nil {
		return err
	}
	return w.cfg.releaseCandidates(tx, s, w.owner, w.candidates, w.clock.Now())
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

// Prepare writes the immutable blob; ApplyIn publishes it under the caller's
// transaction conditions. Unpublished objects use the normal reclaim path.
func (u *WriteEntry) Prepare(ctx context.Context, r WriteRequest) (*PreparedEntry, error) {
	if err := u.cfg.grants.CanWrite(r.Actor, r.Actor.Owner, r.Path); err != nil {
		return nil, err
	}
	var (
		d      domain.Declared
		stream *measuredStream
		err    error
	)
	if r.Body != nil {
		stream, err = measureReadSeeker(r.Body, u.cfg.limits.MaxSize(domain.UseEntry))
		if err != nil {
			return nil, err
		}
		d = domain.Declared{Size: stream.Size, Hash: stream.Hash, MD5: stream.MD5, MediaType: r.MediaType}
	} else {
		d = domain.Declared{Size: int64(len(r.Data)), Hash: domain.HashOf(r.Data), MD5: domain.MD5Of(r.Data), MediaType: r.MediaType}
	}
	o, err := domain.NewPending(r.Actor.Owner, domain.UseEntry, d, r.Path, u.clock.Now(), u.cfg.limits)
	if err != nil {
		return nil, err
	}
	var cur slot
	err = u.tx.do(ctx, func(s Store) (err error) {
		cur = slot{}
		if cur, err = readSlot(s, r.Actor.Owner, r.Path); err != nil {
			return err
		}
		return u.cfg.newPending(s, o, "")
	})
	if err != nil {
		return nil, err
	}
	var obs *domain.Observed
	if stream != nil {
		rd, rerr := stream.Reader()
		if rerr != nil {
			return nil, rerr
		}
		obs, err = put(ctx, u.blobs, o, io.LimitReader(rd, stream.Size))
	} else {
		obs, err = putBytes(ctx, u.blobs, o, r.Data)
	}
	if err != nil {
		return nil, err
	}
	now := u.clock.Now()
	pl, err := domain.PlaceEntry(r.Actor, r.Path, cur.entry, cur.obj, o, obs, r.Expected, u.cfg.grants, now)
	if err != nil {
		return nil, err
	}
	versions := map[domain.ObjectID]Version{o.ID(): firstVersion}
	ch := u.cfg.placementChanges(pl, versions, now)
	return &PreparedEntry{
		bind:       u.tx.b,
		engine:     engineOf(u.tx.t),
		owner:      r.Actor.Owner,
		changes:    ch,
		candidates: pl.CandidateRelease,
		cfg:        u.cfg,
		clock:      u.clock,
		view:       pl.Entry.View(),
	}, nil
}

// DeleteEntry removes an entry and releases its object when unreferenced.
type DeleteEntry struct {
	tx    txRepos
	clock Clock
	cfg   Config
}

func NewDeleteEntry(t Transactor, bind Binder, c Clock, cfg Config) *DeleteEntry {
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
	s := u.tx.b.Bind(ctx, tx)
	if err := s.LockOwnerNamespace(engineOf(u.tx.t), a.Owner); err != nil {
		return err
	}
	cur, err := readSlot(s, a.Owner, p)
	if err != nil {
		return err
	}
	if cur.entry == nil {
		return domain.ErrNotFound
	}
	pl, err := domain.RemoveEntry(a, *cur.entry, *cur.obj, expected, u.cfg.grants)
	if err != nil {
		return err
	}
	now := u.clock.Now()
	if err := s.Apply(u.cfg.placementChanges(pl, nil, now)); err != nil {
		return err
	}
	if fid := cur.entry.FileID(); fid != "" {
		if err := s.RevokeReferencesByFiles(a.Owner, []domain.FileID{fid}, now); err != nil {
			return err
		}
		owner := a.Owner
		tx.OnCommit(func() { u.cfg.invalidateOwnerURLs(owner) })
	}
	return u.cfg.releaseCandidates(tx, s, a.Owner, pl.CandidateRelease, now)
}
