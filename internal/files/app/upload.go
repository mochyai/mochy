package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// Upload is a pending object and the signed PUT that fills it.
// Signed.ExpiresAt is the upload deadline.
type Upload struct {
	ID     domain.ObjectID
	Signed Signed
}

// BeginRequest declares one client upload. Target is required for
// UseEntry and must be the root for UseAttachment.
type BeginRequest struct {
	Actor    domain.Actor
	Use      domain.Use
	Declared domain.Declared
	Target   domain.Path
	IdemKey  string
}

// BeginUpload creates a pending object and signs its PUT.
type BeginUpload struct {
	tx    txRepos
	blobs Blobs
	clock Clock
	cfg   Config
}

func NewBeginUpload(t store.Transactor, bind Binder, b Blobs, c Clock, cfg Config) *BeginUpload {
	return &BeginUpload{tx: txRepos{t, bind}, blobs: b, clock: c, cfg: cfg}
}

func (u *BeginUpload) Do(ctx context.Context, r BeginRequest) (Upload, error) {
	now := u.clock.Now()
	if r.Use == domain.UseEntry && !r.Target.IsRoot() {
		if err := u.cfg.grants.CanWrite(r.Actor, r.Actor.Owner, r.Target); err != nil {
			return Upload{}, err
		}
	}
	var o domain.Object
	var err error
	if r.IdemKey != "" {
		o, err = u.findOrCreateIdem(ctx, r, r.IdemKey, now)
	} else {
		o, err = domain.NewPending(r.Actor.Owner, r.Use, r.Declared, r.Target, now, u.cfg.limits)
		if err == nil {
			gates := u.cfg.matchingGates(r.Target)
			err = u.tx.doTx(ctx, func(tx store.Tx, s Store) error {
				if len(gates) > 0 {
					epochs, gerr := u.cfg.checkAndLockGates(ctx, tx, r.Actor.Owner, false, nil, gates)
					if gerr != nil {
						return gerr
					}
					if err := s.LockOwnerNamespace(r.Actor.Owner); err != nil {
						return err
					}
					o = o.WithBoundEpoch(epochs[gates[0].Prefix()])
				}
				return u.cfg.newPending(s, o, "")
			})
		}
	}
	if err != nil {
		return Upload{}, err
	}
	signed, err := signPut(ctx, u.blobs, o, u.cfg.policy.SignTTL, now)
	if err != nil {
		return Upload{}, err
	}
	return Upload{ID: o.ID(), Signed: signed}, nil
}

func (u *BeginUpload) findOrCreateIdem(ctx context.Context, r BeginRequest, idemKey string, now time.Time) (domain.Object, error) {
	for attempt := 0; ; attempt++ {
		var o domain.Object
		gates := u.cfg.matchingGates(r.Target)
		err := u.tx.doTx(ctx, func(tx store.Tx, s Store) error {
			o = domain.Object{}
			var boundEpoch *int64
			if len(gates) > 0 {
				epochs, gerr := u.cfg.checkAndLockGates(ctx, tx, r.Actor.Owner, false, nil, gates)
				if gerr != nil {
					return gerr
				}
				if err := s.LockOwnerNamespace(r.Actor.Owner); err != nil {
					return err
				}
				ep := epochs[gates[0].Prefix()]
				boundEpoch = &ep
			}
			got, _, err := s.ObjectByIdem(r.Actor.Owner, idemKey)
			if err == nil {
				if boundEpoch != nil && (got.BoundEpoch() == nil || *got.BoundEpoch() != *boundEpoch) {
					return ErrStaleGateCredential
				}
				o = got
				return nil
			}
			if !errors.Is(err, domain.ErrNotFound) {
				return err
			}
			created, err := domain.NewPending(r.Actor.Owner, r.Use, r.Declared, r.Target, now, u.cfg.limits)
			if err != nil {
				return err
			}
			if boundEpoch != nil {
				created = created.WithBoundEpoch(*boundEpoch)
			}
			o = created
			return u.cfg.newPending(s, created, idemKey)
		})
		if errors.Is(err, domain.ErrVersionConflict) && attempt == 0 {
			continue
		}
		if err != nil {
			return domain.Object{}, err
		}
		if got := o.Declared(); got.Hash != r.Declared.Hash || got.Size != r.Declared.Size {
			return domain.Object{}, domain.ErrContentMismatch
		}
		return o, nil
	}
}

// PlanResult is the decision for one manifest item; Upload is set when
// the verdict is domain.Upload.
type PlanResult struct {
	Item   domain.PlanItem
	Upload *Upload
}

// PlanUpload decides a manifest against the present entries and begins an
// upload for every item that needs one. An entry changed after planning
// is caught by the token CAS at commit.
type PlanUpload struct {
	tx    txRepos
	blobs Blobs
	clock Clock
	cfg   Config
}

func NewPlanUpload(t store.Transactor, bind Binder, b Blobs, c Clock, cfg Config) *PlanUpload {
	return &PlanUpload{tx: txRepos{t, bind}, blobs: b, clock: c, cfg: cfg}
}

func (u *PlanUpload) Do(ctx context.Context, a domain.Actor, items []domain.ManifestItem) ([]PlanResult, error) {
	var paths []domain.Path
	for _, it := range items {
		if p, err := domain.ParsePath(it.Path); err == nil {
			paths = append(paths, p)
		}
	}
	var (
		current    map[domain.Path]domain.EntryView
		boundEpoch *int64
		snapEp     int64
		snapBusy   bool
	)
	gates := u.cfg.matchingGates(paths...)
	err := u.tx.readSnapshot(ctx, func(rCtx context.Context, sn store.Snapshot, s Store) error {
		current = nil
		if len(gates) > 0 {
			var gerr error
			snapEp, snapBusy, gerr = snapshotGateEpoch(rCtx, sn, a.Owner, gates)
			if gerr != nil {
				return gerr
			}
		}
		var rerr error
		current, rerr = s.Entries(a.Owner, paths)
		return rerr
	})
	if err != nil {
		return nil, err
	}
	if len(gates) > 0 {
		if snapBusy {
			return nil, fmt.Errorf("%w: reset in progress", domain.ErrVersionConflict)
		}
		boundEpoch = &snapEp
		fence, _ := gateFenceFromContext(ctx)
		fence.BoundEpoch = boundEpoch
		ctx = WithGateFence(ctx, fence)
	}
	now := u.clock.Now()
	planned := domain.PlanUpload(a, items, current, u.cfg.grants, u.cfg.limits)
	out := make([]PlanResult, len(planned))
	var pending []domain.Object
	var idx []int
	for i, pi := range planned {
		out[i].Item = pi
		if pi.Verdict != domain.Upload {
			continue
		}
		o, err := domain.NewPending(a.Owner, domain.UseEntry, pi.Declared, pi.Target, now, u.cfg.limits)
		if err != nil {
			return nil, err
		}
		if boundEpoch != nil && len(u.cfg.matchingGates(pi.Target)) > 0 {
			o = o.WithBoundEpoch(*boundEpoch)
		}
		pending = append(pending, o)
		idx = append(idx, i)
	}
	uploads, err := stagePendingUploads(ctx, u.tx, u.blobs, u.cfg, a.Owner, now, pending)
	if err != nil {
		return nil, err
	}
	for j, up := range uploads {
		uCopy := up
		out[idx[j]].Upload = &uCopy
	}
	return out, nil
}

// stagePendingUploads persists pending UseEntry rows in one transaction and
// signs a direct PUT URL for each object.
func stagePendingUploads(ctx context.Context, tx txRepos, blobs Blobs, cfg Config, owner kernel.OwnerID, now time.Time, pending []domain.Object) ([]Upload, error) {
	if len(pending) == 0 {
		return nil, nil
	}
	var gatedPaths []domain.Path
	for _, o := range pending {
		gatedPaths = append(gatedPaths, o.Target())
	}
	gates := cfg.matchingGates(gatedPaths...)
	ch := Changes{
		Objects: make([]ObjectWrite, len(pending)),
		Reclaim: make([]ReclaimAt, len(pending)),
	}
	for i, o := range pending {
		ch.Objects[i] = ObjectWrite{Obj: o}
		ch.Reclaim[i] = cfg.pendingReclaim(o)
	}
	if err := tx.doTx(ctx, func(t store.Tx, s Store) error {
		if len(gates) > 0 {
			epochs, gerr := cfg.checkAndLockGates(ctx, t, owner, false, nil, gates)
			if gerr != nil {
				return gerr
			}
			if err := s.LockOwnerNamespace(owner); err != nil {
				return err
			}
			for i := range ch.Objects {
				if mg := cfg.matchingGates(ch.Objects[i].Obj.Target()); len(mg) > 0 {
					ch.Objects[i].Obj = ch.Objects[i].Obj.WithBoundEpoch(epochs[mg[0].Prefix()])
					pending[i] = ch.Objects[i].Obj
				}
			}
		}
		return s.Apply(ch)
	}); err != nil {
		return nil, err
	}
	uploads := make([]Upload, len(pending))
	for i, o := range pending {
		signed, err := signPut(ctx, blobs, o, cfg.policy.SignTTL, now)
		if err != nil {
			return nil, err
		}
		uploads[i] = Upload{ID: o.ID(), Signed: signed}
	}
	return uploads, nil
}

// Named begins the old client's upload without a size or digest declaration.
func (u *BeginUpload) Named(ctx context.Context, owner kernel.OwnerID, dir, name, mediaType string) (Presigned, error) {
	now := u.clock.Now()
	o, err := domain.NewUnmeasuredAttachment(owner, dir, name, mediaType, now, u.cfg.limits)
	if err != nil {
		return Presigned{}, err
	}
	if !o.Target().IsRoot() {
		if err := u.cfg.grants.CanWrite(userOf(owner), owner, o.Target()); err != nil {
			return Presigned{}, err
		}
	}
	if _, err := u.blobs.Stat(ctx, o.Key()); err == nil {
		o.StepAside()
	} else if !errors.Is(err, blob.ErrNotFound) {
		return Presigned{}, err
	}
	gates := u.cfg.matchingGates(o.Target())
	insert := func() error {
		return u.tx.doTx(ctx, func(tx store.Tx, s Store) error {
			if len(gates) > 0 {
				epochs, gerr := u.cfg.checkAndLockGates(ctx, tx, owner, false, nil, gates)
				if gerr != nil {
					return gerr
				}
				if err := s.LockOwnerNamespace(owner); err != nil {
					return err
				}
				o = o.WithBoundEpoch(epochs[gates[0].Prefix()])
			}
			return u.cfg.newPending(s, o, "")
		})
	}
	err = insert()
	if errors.Is(err, domain.ErrVersionConflict) {
		o.StepAside()
		err = insert()
	}
	if err != nil {
		return Presigned{}, err
	}
	signed, err := signPut(ctx, u.blobs, o, u.cfg.policy.SignTTL, now)
	return Presigned{ObjectID: o.ID(), Key: o.Key(), Signed: signed}, err
}
