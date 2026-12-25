package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/mochyai/mochy/internal/files/domain"
)

// UploadKind is what a user upload is for.
type UploadKind int

const (
	// UploadFile is a chat attachment of any type.
	UploadFile UploadKind = iota
	// UploadImage is a chat image: png, jpeg, webp or gif only.
	UploadImage
)

// UploadRequest is one user upload through the server. An empty MediaType
// is detected from the bytes. Dir and Filename name the attachment's key
// (domain.NamedKey). When Body is non-nil it is streamed in bounded memory
// instead of reading Data.
type UploadRequest struct {
	Actor     domain.Actor
	Kind      UploadKind
	Dir       string
	Filename  string
	MediaType string
	Data      []byte
	Body      io.ReadSeeker
}

// UploadAttachment stores a user's upload as a committed attachment under
// domain.NamedKey. Like every server write it lands the Pending row and
// its reclaim item first, then the blob (D-files-19). The unique
// (owner, key) row reserves the name: the same bytes under it are the
// attachment already there, and other bytes step aside to
// <dir>/<id>/<name>, so blobs are never overwritten.
type UploadAttachment struct {
	tx    txRepos
	blobs Blobs
	clock Clock
	cfg   Config
}

func NewUploadAttachment(t Transactor, bind Binder, b Blobs, c Clock, cfg Config) *UploadAttachment {
	return &UploadAttachment{tx: txRepos{t, bind}, blobs: b, clock: c, cfg: cfg}
}

func (u *UploadAttachment) Do(ctx context.Context, r UploadRequest) (ObjectMeta, error) {
	var (
		stream *measuredStream
		sniff  []byte
		size   int64
		hash   domain.ContentHash
		err    error
	)
	if r.Body != nil {
		stream, err = measureReadSeeker(r.Body, u.cfg.limits.MaxSize(domain.UseAttachment))
		if err != nil {
			return ObjectMeta{}, err
		}
		sniff, size, hash = stream.Sniff, stream.Size, stream.Hash
	} else {
		sniff, size, hash = r.Data, int64(len(r.Data)), domain.HashOf(r.Data)
	}
	mt := r.MediaType
	if mt == "" && r.Kind == UploadFile {
		mt = http.DetectContentType(sniff)
	}
	if r.Kind == UploadImage {
		var ok bool
		if mt, ok = domain.ImageMediaType(mt); !ok {
			return ObjectMeta{}, fmt.Errorf("%w: %q", domain.ErrMediaUnsupported, r.MediaType)
		}
	}
	d := domain.Declared{Size: size, Hash: hash, MediaType: mt}
	o, err := domain.NewNamedAttachment(r.Actor.Owner, r.Dir, r.Filename, d, u.clock.Now(), u.cfg.limits)
	if err != nil {
		return ObjectMeta{}, err
	}
	o, v, err := u.reserve(ctx, o)
	if err != nil || o.State() != domain.Pending {
		return metaOf(o), err
	}
	var obs *domain.Observed
	if stream != nil {
		rd, rerr := stream.Reader()
		if rerr != nil {
			return ObjectMeta{}, rerr
		}
		obs, err = put(ctx, u.blobs, o, io.LimitReader(rd, stream.Size))
	} else {
		obs, err = putBytes(ctx, u.blobs, o, r.Data)
	}
	if err != nil {
		return ObjectMeta{}, err
	}
	err = commitAttachment(ctx, u.tx, o, v, *obs, u.clock)
	if errors.Is(err, domain.ErrVersionConflict) {
		// A concurrent upload of the same bytes committed this row first.
		got, _, err := u.byKey(ctx, o)
		if err == nil && !got.Live() {
			err = fmt.Errorf("%w: key %s is %s", domain.ErrObjectExpired, o.Key(), got.State())
		}
		return metaOf(got), err
	}
	return metaOf(o), err
}

// DoDraft stores a single-write draft upload at ObjectKey(owner, id) without
// creating any space entry yet. Retrying with the same idemKey and content
// returns the existing committed attachment.
func (u *UploadAttachment) DoDraft(ctx context.Context, r UploadRequest, idemKey string) (ObjectMeta, error) {
	var (
		stream *measuredStream
		sniff  []byte
		size   int64
		hash   domain.ContentHash
		md5Sum domain.MD5Sum
		err    error
	)
	if r.Body != nil {
		stream, err = measureReadSeeker(r.Body, u.cfg.limits.MaxSize(domain.UseAttachment))
		if err != nil {
			return ObjectMeta{}, err
		}
		sniff, size, hash, md5Sum = stream.Sniff, stream.Size, stream.Hash, stream.MD5
	} else {
		sniff, size, hash, md5Sum = r.Data, int64(len(r.Data)), domain.HashOf(r.Data), domain.MD5Of(r.Data)
	}
	mt := r.MediaType
	if mt == "" {
		mt = http.DetectContentType(sniff)
	}
	d := domain.Declared{
		Size:      size,
		Hash:      hash,
		MD5:       md5Sum,
		MediaType: mt,
		Name:      domain.SanitizeFilename(r.Filename),
	}
	o, v, err := u.reserveDraft(ctx, r.Actor, idemKey, d)
	if err != nil || o.State() == domain.Committed {
		return metaOf(o), err
	}
	var obs *domain.Observed
	if stream != nil {
		rd, rerr := stream.Reader()
		if rerr != nil {
			return ObjectMeta{}, rerr
		}
		obs, err = put(ctx, u.blobs, o, io.LimitReader(rd, stream.Size))
	} else {
		obs, err = putBytes(ctx, u.blobs, o, r.Data)
	}
	if err != nil {
		return ObjectMeta{}, err
	}
	now := u.clock.Now()
	if err := o.Commit(*obs, now); err != nil {
		return ObjectMeta{}, err
	}
	o.SetDraftExpiry(now.Add(DraftOrphanTTL))
	err = u.tx.do(ctx, func(s Store) error {
		return s.Apply(Changes{
			Objects: []ObjectWrite{{Obj: o, Expected: v}},
			Reclaim: []ReclaimAt{u.cfg.draftReclaim(o, now)},
		})
	})
	if errors.Is(err, domain.ErrVersionConflict) && idemKey != "" {
		var got domain.Object
		err = u.tx.read(ctx, func(s Store) (rerr error) {
			got = domain.Object{}
			got, _, rerr = s.ObjectByIdem(r.Actor.Owner, idemKey)
			return rerr
		})
		if err == nil && !got.Live() {
			err = fmt.Errorf("%w: object %s is %s", domain.ErrObjectExpired, got.ID(), got.State())
		}
		return metaOf(got), err
	}
	return metaOf(o), err
}

func (u *UploadAttachment) reserveDraft(ctx context.Context, a domain.Actor, idemKey string, d domain.Declared) (domain.Object, Version, error) {
	if idemKey == "" {
		o, err := domain.NewPending(a.Owner, domain.UseAttachment, d, domain.Path{}, u.clock.Now(), u.cfg.limits)
		if err != nil {
			return domain.Object{}, 0, err
		}
		if err := u.tx.do(ctx, func(s Store) error { return u.cfg.newPending(s, o, "") }); err != nil {
			return domain.Object{}, 0, err
		}
		return o, firstVersion, nil
	}
	for attempt := 0; ; attempt++ {
		var o domain.Object
		var v Version
		err := u.tx.do(ctx, func(s Store) error {
			o, v = domain.Object{}, 0
			got, gv, err := s.ObjectByIdem(a.Owner, idemKey)
			if err == nil {
				o, v = got, gv
				return nil
			}
			if !errors.Is(err, domain.ErrNotFound) {
				return err
			}
			created, err := domain.NewPending(a.Owner, domain.UseAttachment, d, domain.Path{}, u.clock.Now(), u.cfg.limits)
			if err != nil {
				return err
			}
			o, v = created, firstVersion
			return u.cfg.newPending(s, created, idemKey)
		})
		if errors.Is(err, domain.ErrVersionConflict) && attempt == 0 {
			continue
		}
		if err != nil {
			return domain.Object{}, 0, err
		}
		if got := o.Declared(); got.Hash != d.Hash || got.Size != d.Size {
			return domain.Object{}, 0, fmt.Errorf("%w: idempotency key %q holds other content", domain.ErrContentMismatch, idemKey)
		}
		return o, v, nil
	}
}

// reserve inserts o as pending with its reclaim item. When o's key is
// taken, the row there is returned if it holds the same bytes and is not
// expired; otherwise o steps aside to its own ID's key, which is free.
func (u *UploadAttachment) reserve(ctx context.Context, o domain.Object) (domain.Object, Version, error) {
	err := u.tx.do(ctx, func(s Store) error { return u.cfg.newPending(s, o, "") })
	if !errors.Is(err, domain.ErrVersionConflict) {
		return o, firstVersion, err
	}
	got, v, err := u.byKey(ctx, o)
	switch {
	case err == nil && got.Declared().Hash == o.Declared().Hash && (got.Live() || got.State() == domain.Pending):
		return got, v, nil
	case err != nil && !errors.Is(err, domain.ErrNotFound):
		return domain.Object{}, 0, err
	}
	o.StepAside()
	err = u.tx.do(ctx, func(s Store) error { return u.cfg.newPending(s, o, "") })
	return o, firstVersion, err
}

func (u *UploadAttachment) byKey(ctx context.Context, o domain.Object) (got domain.Object, v Version, err error) {
	err = u.tx.read(ctx, func(s Store) error {
		got, v = domain.Object{}, 0
		got, v, err = s.ObjectByKey(o.Owner(), o.Key())
		return err
	})
	return got, v, err
}
