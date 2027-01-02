package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/files/domain"
)

// ErrInvalidRange: a read span falls outside the object.
var ErrInvalidRange = errors.New("files: invalid range")

// ObjectMeta describes a live object. Key is its blob key; Name is the
// sanitized upload name, empty for server-produced objects.
type ObjectMeta struct {
	ID        domain.ObjectID
	Use       domain.Use
	Key       string
	Size      int64
	Hash      domain.ContentHash
	MediaType string
	Name      string
	// Stat flags keys for which ModelURL has no public representation.
	ModelInlineOnly bool `json:"-"`
}

func metaOf(o domain.Object) ObjectMeta {
	d := o.Declared()
	return ObjectMeta{ID: o.ID(), Use: o.Use(), Key: o.Key(), Size: d.Size, Hash: d.Hash, MediaType: d.MediaType, Name: d.Name}
}

// Signed is a signed URL and the headers the client must send with it.
type Signed = blob.Signed

func sum(h domain.ContentHash) blob.SHA256 { return blob.SHA256(h) }

// observe reads what the provider verified at write time. A missing blob
// means the upload has not landed.
func observe(ctx context.Context, b Blobs, key string) (*domain.Observed, error) {
	info, err := b.Stat(ctx, key)
	if errors.Is(err, blob.ErrNotFound) {
		return nil, fmt.Errorf("%w: blob not written", domain.ErrObjectNotReady)
	}
	if err != nil {
		return nil, err
	}
	return &domain.Observed{Size: info.Size, Hash: domain.ContentHash(info.SHA256)}, nil
}

// put writes the blob of a pending object. A fresh Put returns the verified
// Info directly without an extra Stat; if the blob already existed from an
// earlier attempt of this same write, Stat reads its verified metadata.
func put(ctx context.Context, b Blobs, o domain.Object, r io.Reader) (*domain.Observed, error) {
	d := o.Declared()
	info, err := b.Put(ctx, o.Key(), r, blob.PutOpts{ContentType: d.MediaType, Size: d.Size, SHA256: sum(d.Hash)})
	switch {
	case err == nil:
		return &domain.Observed{Size: info.Size, Hash: domain.ContentHash(info.SHA256)}, nil
	case errors.Is(err, blob.ErrExists):
		return observe(ctx, b, o.Key())
	case errors.Is(err, blob.ErrMismatch):
		return nil, fmt.Errorf("%w: %v", domain.ErrContentMismatch, err)
	default:
		return nil, err
	}
}

func putBytes(ctx context.Context, b Blobs, o domain.Object, data []byte) (*domain.Observed, error) {
	return put(ctx, b, o, bytes.NewReader(data))
}

// signPut signs the upload of a pending object; the URL never outlives
// ExpiresAt.
func signPut(ctx context.Context, b Blobs, o domain.Object, ttl time.Duration, now time.Time) (Signed, error) {
	d := o.Declared()
	key := o.Key()
	if o.Unmeasured() {
		key = blob.StagingKey(key)
	}
	return b.SignedURL(ctx, key, blob.SignOpts{Method: http.MethodPut, TTL: min(ttl, o.ExpiresAt().Sub(now)),
		ContentType: d.MediaType, Size: d.Size, SHA256: sum(d.Hash), Unmeasured: o.Unmeasured()})
}

// open reads a span of key; the stream ends at the read deadline.
func open(ctx context.Context, b Blobs, key string, offset, length int64, deadline time.Duration) (io.ReadCloser, error) {
	rc, _, err := openInfo(ctx, b, key, offset, length, deadline)
	return rc, err
}

func openInfo(ctx context.Context, b Blobs, key string, offset, length int64, deadline time.Duration) (io.ReadCloser, blob.Info, error) {
	ctx, cancel := context.WithTimeout(ctx, deadline)
	rc, info, err := b.Get(ctx, key, blob.GetOpts{Offset: offset, Length: length})
	switch {
	case errors.Is(err, blob.ErrInvalidRange):
		cancel()
		return nil, blob.Info{}, fmt.Errorf("%w: %v", ErrInvalidRange, err)
	case errors.Is(err, blob.ErrNotFound):
		cancel()
		return nil, blob.Info{}, domain.ErrNotFound
	case err != nil:
		cancel()
		return nil, blob.Info{}, err
	}
	return &deadlineReader{ReadCloser: rc, cancel: cancel}, info, nil
}

type deadlineReader struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (r *deadlineReader) Close() error {
	defer r.cancel()
	return r.ReadCloser.Close()
}
