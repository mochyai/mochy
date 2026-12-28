package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// MaxInlineBytes bounds one non-image file read (Keys.Read) and history inline
// reads (HistoryBytesBounded). Inline model images use ReadForInline with
// domain.MaxInlineFitBytes / domain.MaxFitSourceBytes.
const MaxInlineBytes = domain.MaxInlineBytes

// KeyAccess checks a blob key a message or a client names, as the old
// ValidateS3KeyAccess: it must be safe and under owner's prefix. Staging keys
// and unrecorded or mismatched keys in the immutable u/<owner>/o/ namespace
// are refused with domain.ErrForbiddenKey. A legacy key this store has no
// record of (an object the old system stored) is allowed as it is, with only
// its key known, and reading it is the blob's question.
// A key that is unsafe, foreign or a recorded object's refused state is
// domain.ErrForbiddenKey, with one text for every reason.
type KeyAccess struct{ check *CheckAttachments }

func NewKeyAccess(t store.Transactor, bind Binder) *KeyAccess {
	return &KeyAccess{check: NewCheckAttachments(t, bind)}
}

func isStagingKey(owner kernel.OwnerID, key string) bool {
	if blob.IsStagingKey(key) {
		return true
	}
	rest, ok := strings.CutPrefix(key, domain.OwnerPrefix(owner))
	if !ok {
		return false
	}
	return rest == ".staging" ||
		strings.HasPrefix(rest, ".staging/") ||
		strings.Contains(rest, "/.staging/") ||
		strings.HasSuffix(rest, "/.staging")
}

func (u *KeyAccess) Do(ctx context.Context, owner kernel.OwnerID, key string) (ObjectMeta, error) {
	if !domain.OwnsKey(owner, key) || isStagingKey(owner, key) {
		return ObjectMeta{}, domain.ErrForbiddenKey
	}
	// A named key is looked up first: it is exact, while an ID key's ID
	// syntax also matches many names (images/uploaded/a.png reads as "a").
	if m, found, err := u.named(ctx, owner, key); found || err != nil {
		return m, err
	}
	rest := strings.TrimPrefix(key, domain.OwnerPrefix(owner))
	// The immutable u/<owner>/o/ namespace is never legacy unrecorded storage:
	// every accessible object under it must be a live committed attachment or a
	// UseEntry explicitly shared via ShareFileIDs at this exact key (or pending,
	// so presigned uploads commit on first use). Unshared UseEntry objects,
	// missing IDs, and key mismatches fail closed.
	if strings.HasPrefix(rest, "o/") {
		id, err := domain.ParseObjectKey(owner, key)
		if err != nil {
			return ObjectMeta{}, domain.ErrForbiddenKey
		}
		return u.checkObjectKey(ctx, owner, id, key)
	}
	unrecorded := ObjectMeta{Key: key}
	id, err := domain.ParseAttachmentKey(owner, key)
	if err != nil {
		return unrecorded, nil
	}
	ms, err := u.check.Do(ctx, owner, []domain.ObjectID{id})
	switch {
	case errors.Is(err, domain.ErrNotFound):
		return unrecorded, nil
	case errors.Is(err, domain.ErrObjectMisbound):
		return ObjectMeta{}, domain.ErrForbiddenKey
	case err != nil:
		return ObjectMeta{}, err
	case ms[0].Key != key:
		// The ID names an object stored under another key: this key is
		// not that object's, and the store has no record of it.
		return unrecorded, nil
	}
	return ms[0], nil
}

// checkObjectKey verifies an immutable u/<owner>/o/<id> key fail-closed.
func (u *KeyAccess) checkObjectKey(ctx context.Context, owner kernel.OwnerID, id domain.ObjectID, key string) (ObjectMeta, error) {
	var o domain.Object
	err := u.check.tx.read(ctx, func(s Store) (err error) {
		o = domain.Object{}
		o, _, err = s.Object(owner, id)
		return err
	})
	switch {
	case errors.Is(err, domain.ErrNotFound):
		return ObjectMeta{}, domain.ErrForbiddenKey
	case err != nil:
		return ObjectMeta{}, err
	case o.Owner() != owner || !o.AttachmentShared(key):
		return ObjectMeta{}, domain.ErrForbiddenKey
	case o.State() == domain.Pending:
		return ObjectMeta{}, fmt.Errorf("%w: object %s is %s", domain.ErrObjectNotReady, o.ID(), o.State())
	case !o.Live():
		return ObjectMeta{}, domain.ErrForbiddenKey
	}
	return metaOf(o), nil
}

// named reads the recorded attachment or shared entry object of owner stored
// under key; found is false when there is none.
func (u *KeyAccess) named(ctx context.Context, owner kernel.OwnerID, key string) (ObjectMeta, bool, error) {
	var o domain.Object
	err := u.check.tx.read(ctx, func(s Store) (err error) {
		o = domain.Object{}
		o, _, err = s.ObjectByKey(owner, key)
		return err
	})
	switch {
	case errors.Is(err, domain.ErrNotFound):
		return ObjectMeta{}, false, nil
	case err != nil:
		return ObjectMeta{}, true, err
	case o.State() == domain.Pending:
		return ObjectMeta{}, true, fmt.Errorf("%w: object %s is %s", domain.ErrObjectNotReady, o.ID(), o.State())
	case !o.AttachmentShared(key):
		return ObjectMeta{}, true, domain.ErrForbiddenKey
	case !o.Live():
		return ObjectMeta{}, true, domain.ErrForbiddenKey
	}
	return metaOf(o), true, nil
}

// ReadBytes reads a whole attachment by key into memory, refusing one
// larger than limit.
type ReadBytes struct {
	access *KeyAccess
	blobs  Blobs
	cfg    Config
}

func NewReadBytes(t store.Transactor, bind Binder, b Blobs, cfg Config) *ReadBytes {
	return &ReadBytes{access: NewKeyAccess(t, bind), blobs: b, cfg: cfg}
}

func (u *ReadBytes) Do(ctx context.Context, owner kernel.OwnerID, key string, limit int64) ([]byte, ObjectMeta, error) {
	m, err := u.access.Do(ctx, owner, key)
	if err != nil {
		return nil, ObjectMeta{}, err
	}
	if m.Size > limit {
		return nil, ObjectMeta{}, fmt.Errorf("%w: %d > %d", domain.ErrTooLarge, m.Size, limit)
	}
	rc, err := open(ctx, u.blobs, key, 0, blob.Whole.Length, u.cfg.policy.ReadDeadline)
	if err != nil {
		return nil, ObjectMeta{}, err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil {
		return nil, ObjectMeta{}, err
	}
	if int64(len(data)) > limit {
		return nil, ObjectMeta{}, fmt.Errorf("%w: more than %d bytes", domain.ErrTooLarge, limit)
	}
	return data, m, nil
}
