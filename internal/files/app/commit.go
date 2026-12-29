package app

import (
	"context"
	"errors"
	"io"
	"net/http"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// slot is the present state of a path: its entry and that entry's object,
// both nil when the path is empty.
type slot struct {
	entry   *domain.SpaceEntry
	obj     *domain.Object
	version Version
}

func readSlot(s Store, owner kernel.OwnerID, p domain.Path) (slot, error) {
	e, err := s.Entry(owner, p)
	if errors.Is(err, domain.ErrNotFound) {
		return slot{}, nil
	}
	if err != nil {
		return slot{}, err
	}
	o, v, err := s.Object(owner, e.Object())
	if err != nil {
		return slot{}, err
	}
	return slot{entry: &e, obj: &o, version: v}, nil
}

// Committed is the outcome of CommitUpload. Entry is set for UseEntry.
type Committed struct {
	Object ObjectMeta
	Entry  *domain.EntryView
}

// CommitUpload checks a finished client upload against its declaration and
// commits it; an entry object is bound to its target in the same write.
// A retry after success returns the same result.
type CommitUpload struct {
	tx    txRepos
	blobs Blobs
	clock Clock
	cfg   Config
}

func NewCommitUpload(t store.Transactor, bind Binder, b Blobs, c Clock, cfg Config) *CommitUpload {
	return &CommitUpload{tx: txRepos{t, bind}, blobs: b, clock: c, cfg: cfg}
}

// Do commits id. expected is the target entry's token, used for UseEntry
// only ("" = the path must be empty).
func (u *CommitUpload) Do(ctx context.Context, a domain.Actor, id domain.ObjectID, expected domain.EntryToken) (Committed, error) {
	o, v, cur, err := u.load(ctx, a.Owner, id)
	if err != nil {
		return Committed{}, err
	}
	if o.State() == domain.Pending && o.StagedUpload() {
		return u.commitMeasured(ctx, o, v, cur)
	}
	var obs *domain.Observed
	if o.NeedsObservation() {
		if obs, err = observe(ctx, u.blobs, o.Key()); err != nil {
			return Committed{}, err
		}
	}
	if o.Use() == domain.UseAttachment {
		return u.commitAttachment(ctx, o, v, obs)
	}
	return u.commitEntry(ctx, a, o, v, cur, obs, expected)
}

func (u *CommitUpload) load(ctx context.Context, owner kernel.OwnerID, id domain.ObjectID) (domain.Object, Version, slot, error) {
	var o domain.Object
	var v Version
	var cur slot
	err := u.tx.read(ctx, func(s Store) (err error) {
		o, v, cur = domain.Object{}, 0, slot{}
		if o, v, err = s.Object(owner, id); err != nil {
			return err
		}
		if !o.Target().IsRoot() {
			cur, err = readSlot(s, owner, o.Target())
		}
		return err
	})
	return o, v, cur, err
}

func (u *CommitUpload) commitAttachment(ctx context.Context, o domain.Object, v Version, obs *domain.Observed) (Committed, error) {
	if o.State() == domain.Committed {
		return Committed{Object: metaOf(o)}, nil
	}
	if obs == nil {
		obs = &domain.Observed{}
	}
	now := u.clock.Now()
	if err := o.Commit(*obs, now); err != nil {
		return Committed{}, err
	}
	ch := Changes{Objects: []ObjectWrite{{Obj: o, Expected: v}}}
	// Draft-safe single-write uploads stay committed without a space entry until
	// a message binds them; schedule an orphan check after DraftOrphanTTL.
	if o.Target().IsRoot() && o.Key() == domain.ObjectKey(o.Owner(), o.ID()) {
		o.SetDraftExpiry(now.Add(DraftOrphanTTL))
		ch.Objects[0].Obj = o
		ch.Reclaim = append(ch.Reclaim, u.cfg.draftReclaim(o, now))
	}
	err := u.tx.do(ctx, func(s Store) error {
		return s.Apply(ch)
	})
	if err != nil {
		return Committed{}, err
	}
	return Committed{Object: metaOf(o)}, nil
}

func (u *CommitUpload) commitEntry(ctx context.Context, a domain.Actor, o domain.Object, v Version,
	cur slot, obs *domain.Observed, expected domain.EntryToken) (Committed, error) {
	gates := u.cfg.matchingGates(o.Target())
	if len(gates) > 0 && o.BoundEpoch() == nil {
		return Committed{}, ErrStaleGateCredential
	}
	now := u.clock.Now()
	pl, err := domain.PlaceEntry(a, o.Target(), cur.entry, cur.obj, o, obs, expected, u.cfg.grants, now)
	if err != nil {
		return Committed{}, err
	}
	view := pl.Entry.View()
	if pl.Noop && len(gates) == 0 {
		return Committed{Object: metaOf(o), Entry: &view}, nil
	}
	var ch Changes
	if !pl.Noop {
		versions := map[domain.ObjectID]Version{o.ID(): v}
		ch = u.cfg.placementChanges(pl, versions, now)
	}
	err = u.tx.doTx(ctx, func(tx store.Tx, s Store) error {
		if len(gates) > 0 {
			if _, err := u.cfg.checkAndLockGates(ctx, tx, a.Owner, true, o.BoundEpoch(), gates); err != nil {
				return err
			}
		}
		if err := s.LockOwnerNamespace(a.Owner); err != nil {
			return err
		}
		if pl.Noop {
			return nil
		}
		if err := s.Apply(ch); err != nil {
			return err
		}
		if err := u.cfg.releaseReplacedCandidates(tx, s, a.Owner, pl.CandidateRelease, now); err != nil {
			return err
		}
		return u.cfg.afterMutateGates(ctx, tx, a.Owner, gates)
	})
	if err != nil {
		return Committed{}, err
	}
	if pl.Noop {
		return Committed{Object: metaOf(o), Entry: &view}, nil
	}
	return Committed{Object: metaOf(pl.Objects[0]), Entry: &view}, nil
}

func (u *CommitUpload) commitMeasured(ctx context.Context, o domain.Object, v Version, cur slot) (Committed, error) {
	for try := 0; ; try++ {
		c, retry, err := u.tryCommitMeasured(ctx, o, v, cur)
		if !retry {
			return c, err
		}
		var loadErr error
		o, v, cur, loadErr = u.load(ctx, o.Owner(), o.ID())
		if loadErr != nil {
			return Committed{}, loadErr
		}
		if o.State() == domain.Committed {
			return Committed{Object: metaOf(o)}, nil
		}
		if try == overwriteTries {
			return Committed{}, err
		}
		if o.State() != domain.Pending {
			return u.commitAttachment(ctx, o, v, nil)
		}
	}
}

// tryCommitMeasured pins the measured digest in the database before writing
// the final blob key, so concurrent commit attempts never race distinct bytes
// onto o.Key() even when the object store allows overwrites.
func (u *CommitUpload) tryCommitMeasured(ctx context.Context, o domain.Object, v Version, cur slot) (Committed, bool, error) {
	rc, _, err := openInfo(ctx, u.blobs, o.Key(), 0, WholeFile, u.cfg.policy.ReadDeadline)
	frozen := err == nil
	if errors.Is(err, domain.ErrNotFound) {
		rc, _, err = openInfo(ctx, u.blobs, blob.StagingKey(o.Key()), 0, WholeFile, u.cfg.policy.ReadDeadline)
	}
	if err != nil {
		return Committed{}, false, err
	}
	defer rc.Close()
	limit := u.cfg.limits.MaxSize(domain.UseAttachment)
	stream, err := spoolBounded(rc, limit)
	if err != nil {
		return Committed{}, false, err
	}
	defer stream.Close()
	obs := domain.Observed{Size: stream.Size, Hash: stream.Hash}
	if o.Unmeasured() {
		mediaType := o.Declared().MediaType
		if mediaType == "" {
			mediaType = http.DetectContentType(stream.Sniff)
		}
		if err := o.Measure(obs, stream.MD5, mediaType, u.cfg.limits, u.clock.Now()); err != nil {
			return Committed{}, false, err
		}
		err = u.tx.do(ctx, func(s Store) error {
			return s.Apply(Changes{Objects: []ObjectWrite{{Obj: o, Expected: v}}})
		})
		if errors.Is(err, domain.ErrVersionConflict) {
			return Committed{}, true, err
		}
		if err != nil {
			return Committed{}, false, err
		}
		v++
	}
	if err := o.Commit(obs, u.clock.Now()); err != nil {
		return Committed{}, false, err
	}
	if !frozen {
		rd, rerr := stream.Reader()
		if rerr != nil {
			return Committed{}, false, rerr
		}
		_, err = u.blobs.Put(ctx, o.Key(), io.LimitReader(rd, obs.Size), blob.PutOpts{ContentType: o.Declared().MediaType, Size: obs.Size, SHA256: sum(obs.Hash)})
		if errors.Is(err, blob.ErrExists) {
			return Committed{}, true, err
		}
		if err != nil {
			return Committed{}, false, err
		}
	}
	var (
		entry   *PreparedEntry
		prepCtx = ctx
	)
	if !o.Target().IsRoot() {
		wReq := WriteRequest{
			Actor:     userOf(o.Owner()),
			Path:      o.Target(),
			MediaType: o.Declared().MediaType,
		}
		gates := u.cfg.matchingGates(o.Target())
		if len(gates) > 0 {
			if o.BoundEpoch() == nil {
				return Committed{}, false, ErrStaleGateCredential
			}
			fence, _ := gateFenceFromContext(prepCtx)
			fence.BoundEpoch = o.BoundEpoch()
			prepCtx = WithGateFence(prepCtx, fence)
			wReq.HasBoundEpoch = true
			wReq.BoundEpoch = *o.BoundEpoch()
		}
		if cur.entry != nil {
			wReq.Expected = cur.entry.Token()
		}
		rd, rerr := stream.Reader()
		if rerr != nil {
			return Committed{}, false, rerr
		}
		wReq.Body = rd
		entry, err = NewWriteEntry(u.tx.t, u.tx.b, u.blobs, u.clock, u.cfg).Prepare(prepCtx, wReq)
		if errors.Is(err, domain.ErrVersionConflict) {
			return Committed{}, true, err
		}
		if err != nil {
			return Committed{}, false, err
		}
	}
	err = u.tx.t.InTx(prepCtx, func(ctx context.Context, tx store.Tx) error {
		if entry != nil {
			if err := entry.ApplyIn(ctx, tx); err != nil {
				return err
			}
		}
		return u.tx.b.Bind(ctx, tx).Apply(Changes{Objects: []ObjectWrite{{Obj: o, Expected: v}}})
	})
	if errors.Is(err, domain.ErrVersionConflict) {
		return Committed{}, true, err
	}
	if err != nil {
		return Committed{}, false, err
	}
	return Committed{Object: metaOf(o)}, false, nil
}
