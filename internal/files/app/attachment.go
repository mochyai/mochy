package app

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// attachmentRetries bounds the CAS retry loop when concurrent attachment
// writes collide.
const attachmentRetries = 16

// CreateAttachment stores server-produced bytes as a committed attachment.
// idemKey makes it idempotent: a retry with the same key and content
// returns the same ObjectID.
type CreateAttachment struct {
	tx    txRepos
	blobs Blobs
	clock Clock
	cfg   Config
}

func NewCreateAttachment(t store.Transactor, bind Binder, b Blobs, c Clock, cfg Config) *CreateAttachment {
	return &CreateAttachment{tx: txRepos{t, bind}, blobs: b, clock: c, cfg: cfg}
}

func (u *CreateAttachment) Do(ctx context.Context, a domain.Actor, idemKey string, data []byte, mediaType string) (domain.ObjectID, error) {
	if idemKey == "" {
		return "", fmt.Errorf("%w: empty idempotency key", domain.ErrInvalidDeclaration)
	}
	d := domain.Declared{Size: int64(len(data)), Hash: domain.HashOf(data), MediaType: mediaType}
	var id domain.ObjectID
	err := kernel.RetryConflict(attachmentRetries, domain.ErrVersionConflict, func() error {
		o, v, err := u.findOrCreate(ctx, a, idemKey, d)
		if err != nil || o.State() == domain.Committed {
			id = o.ID()
			return err
		}
		obs, err := putBytes(ctx, u.blobs, o, data)
		if err != nil {
			return err
		}
		id = o.ID()
		return commitAttachment(ctx, u.tx, o, v, *obs, u.clock)
	})
	if err != nil {
		return "", err
	}
	return id, nil
}

// findOrCreate returns the object of idemKey, creating it as pending if
// absent.
func (u *CreateAttachment) findOrCreate(ctx context.Context, a domain.Actor, idemKey string, d domain.Declared) (domain.Object, Version, error) {
	var o domain.Object
	var v Version
	err := u.tx.do(ctx, func(s Store) (err error) {
		o, v = domain.Object{}, 0
		o, v, err = s.ObjectByIdem(a.Owner, idemKey)
		if !errors.Is(err, domain.ErrNotFound) {
			return err
		}
		o, err = domain.NewPending(a.Owner, domain.UseAttachment, d, domain.Path{}, u.clock.Now(), u.cfg.limits)
		if err != nil {
			return err
		}
		v = firstVersion
		return u.cfg.newPending(s, o, idemKey)
	})
	if err != nil {
		return domain.Object{}, 0, err
	}
	if got := o.Declared(); got.Hash != d.Hash || got.Size != d.Size {
		return domain.Object{}, 0, fmt.Errorf("%w: idempotency key %q holds other content", domain.ErrContentMismatch, idemKey)
	}
	return o, v, nil
}

// commitAttachment commits a pending attachment whose blob is written.
func commitAttachment(ctx context.Context, at txRepos, o domain.Object, v Version, obs domain.Observed, c Clock) error {
	if err := o.Commit(obs, c.Now()); err != nil {
		return err
	}
	return at.do(ctx, func(s Store) error {
		return s.Apply(Changes{Objects: []ObjectWrite{{Obj: o, Expected: v}}})
	})
}

// AttachEntry copies a space entry into a new attachment, so the message
// keeps its content after the entry is replaced or deleted.
type AttachEntry struct {
	tx    txRepos
	blobs Blobs
	clock Clock
	cfg   Config
}

func NewAttachEntry(t store.Transactor, bind Binder, b Blobs, c Clock, cfg Config) *AttachEntry {
	return &AttachEntry{tx: txRepos{t, bind}, blobs: b, clock: c, cfg: cfg}
}

func (u *AttachEntry) Do(ctx context.Context, a domain.Actor, p domain.Path) (domain.ObjectID, error) {
	var src domain.SpaceEntry
	var o domain.Object
	err := kernel.RetryConflict(attachmentRetries, domain.ErrVersionConflict, func() error {
		return u.tx.do(ctx, func(s Store) (err error) {
			src, o = domain.SpaceEntry{}, domain.Object{}
			if src, err = s.Entry(a.Owner, p); err != nil {
				return err
			}
			if err = src.Readable(a, u.cfg.grants); err != nil {
				return err
			}
			v := src.View()
			d := domain.Declared{Size: v.Size, Hash: v.Hash, MediaType: v.MediaType}
			if o, err = domain.NewPending(a.Owner, domain.UseAttachment, d, domain.Path{}, u.clock.Now(), u.cfg.limits); err != nil {
				return err
			}
			return u.cfg.newPending(s, o, "")
		})
	})
	if err != nil {
		return "", err
	}
	rc, _, err := u.blobs.Get(ctx, src.Key(), blob.Whole)
	if errors.Is(err, blob.ErrNotFound) {
		return "", domain.ErrNotFound
	}
	if err != nil {
		return "", err
	}
	obs, err := copyInto(ctx, u.blobs, o, rc)
	if err != nil {
		return "", err
	}
	return o.ID(), commitAttachment(ctx, u.tx, o, firstVersion, *obs, u.clock)
}

func copyInto(ctx context.Context, b Blobs, o domain.Object, rc io.ReadCloser) (*domain.Observed, error) {
	defer rc.Close()
	return put(ctx, b, o, rc)
}
