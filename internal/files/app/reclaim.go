package app

import (
	"context"
	"errors"
	"time"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// ReclaimObject runs one files.reclaim item: CAS the object to Expired if
// it just expired, sweep abandoned drafts past DraftOrphanTTL, delete its
// blob, then its row. Every step is safe to repeat.
type ReclaimObject struct {
	tx    txRepos
	blobs Blobs
	clock Clock
	cfg   Config
}

func NewReclaimObject(t store.Transactor, bind Binder, b Blobs, c Clock, cfg Config) *ReclaimObject {
	return &ReclaimObject{tx: txRepos{t, bind}, blobs: b, clock: c, cfg: cfg}
}

// Do returns a zero time when the item is done, else when to run it again.
func (u *ReclaimObject) Do(ctx context.Context, owner kernel.OwnerID, id domain.ObjectID, stage Stage) (time.Time, error) {
	var o domain.Object
	var v Version
	var act domain.ReclaimAction
	err := u.tx.doTx(ctx, func(tx store.Tx, s Store) (err error) {
		o, v, act = domain.Object{}, 0, domain.ReclaimAction{}
		if stage == StageDraft || stage == StageReleased {
			if err := s.LockOwnerNamespace(owner); err != nil {
				return err
			}
		}
		o, v, err = s.Object(owner, id)
		if errors.Is(err, domain.ErrNotFound) {
			act = domain.ReclaimAction{Kind: domain.Keep}
			return nil
		}
		if err != nil {
			return err
		}
		if stage == StageDraft {
			return u.reclaimDraft(tx, s, owner, &o, &v, &act)
		}
		// A released object belongs to its released item, which waits out
		// ReadGrace; the pending item leaves it alone.
		if stage == StagePending && o.State() == domain.Released {
			act = domain.ReclaimAction{Kind: domain.Keep}
			return nil
		}
		// Guard against racing references before deleting a released blob.
		if stage == StageReleased && o.State() == domain.Released {
			entries, err := s.CountEntriesByObject(owner, id)
			if err != nil {
				return err
			}
			refs, err := s.CountActiveRefsByObject(owner, id)
			if err != nil {
				return err
			}
			if entries > 0 || refs > 0 {
				act = domain.ReclaimAction{Kind: domain.Keep}
				return nil
			}
		}
		act = o.ReclaimStep(u.clock.Now())
		if act.Kind != domain.PersistExpired {
			return nil
		}
		if err := s.Apply(Changes{Objects: []ObjectWrite{{Obj: o, Expected: v}}}); err != nil {
			return err
		}
		v++
		return nil
	})
	if err != nil {
		return time.Time{}, err
	}
	// A named attachment may have a staging copy, also after its commit
	// froze the bytes at the final key: it goes once the signed PUT is spent.
	if stage == StagePending && o.StagedUpload() {
		cleanup := o.ExpiresAt().Add(u.cfg.policy.UploadGrace)
		if u.clock.Now().Before(cleanup) {
			return cleanup, nil
		}
		if err := u.blobs.Delete(ctx, blob.StagingKey(o.Key())); err != nil {
			return time.Time{}, err
		}
	}
	switch act.Kind {
	case domain.Keep:
		return time.Time{}, nil
	case domain.RetryAt:
		return act.At.Add(u.cfg.policy.UploadGrace), nil
	}
	if err := u.blobs.Delete(ctx, o.Key()); err != nil {
		return time.Time{}, err
	}
	u.cfg.invalidateURL(owner, o.Key())
	err = u.tx.do(ctx, func(s Store) error {
		return s.Apply(Changes{DropObjects: []ObjectRef{{Owner: owner, ID: id, Expected: v}}})
	})
	return time.Time{}, err
}

func (u *ReclaimObject) reclaimDraft(tx store.Tx, s Store, owner kernel.OwnerID, o *domain.Object, v *Version, act *domain.ReclaimAction) error {
	isDraftAttachment := o.Use() == domain.UseAttachment && o.State() == domain.Committed
	isSharedEntry := o.Use() == domain.UseEntry && o.Live() && o.AttachmentShared(o.Key())
	if !isDraftAttachment && !isSharedEntry {
		*act = domain.ReclaimAction{Kind: domain.Keep}
		return nil
	}
	if !o.ExpiresAt().IsZero() && u.clock.Now().Before(o.ExpiresAt()) {
		*act = domain.ReclaimAction{Kind: domain.RetryAt, At: o.ExpiresAt()}
		return nil
	}
	entries, err := s.CountEntriesByObject(owner, o.ID())
	if err != nil {
		return err
	}
	if entries > 0 {
		*act = domain.ReclaimAction{Kind: domain.Keep}
		return nil
	}
	refs, err := s.CountActiveRefsByObject(owner, o.ID())
	if err != nil {
		return err
	}
	if refs > 0 {
		*act = domain.ReclaimAction{Kind: domain.Keep}
		return nil
	}
	if isDraftAttachment {
		revoked, err := s.HasRevokedRefForObject(owner, o.ID())
		if err != nil {
			return err
		}
		if revoked {
			*act = domain.ReclaimAction{Kind: domain.Keep}
			return nil
		}
	}
	o.Release()
	if err := s.Apply(Changes{
		Objects: []ObjectWrite{{Obj: *o, Expected: *v}},
		Reclaim: []ReclaimAt{{Owner: owner, ID: o.ID(), Stage: StageReleased, At: u.clock.Now().Add(u.cfg.policy.ReadGrace)}},
	}); err != nil {
		return err
	}
	key := o.Key()
	tx.OnCommit(func() { u.cfg.invalidateURL(owner, key) })
	*act = domain.ReclaimAction{Kind: domain.Keep}
	return nil
}
