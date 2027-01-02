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
	id, err := domain.ParseAttachmentKey(owner, key)
	if err != nil {
		return ObjectMeta{Key: key}, nil
	}
	var (
		o     domain.Object
		found bool
	)
	err = u.check.tx.read(ctx, func(s Store) error {
		o, found = domain.Object{}, false
		got, _, gerr := s.Object(owner, id)
		if errors.Is(gerr, domain.ErrNotFound) {
			return nil
		}
		if gerr != nil {
			return gerr
		}
		o, found = got, true
		return nil
	})
	if err != nil {
		return ObjectMeta{}, err
	}
	return evalLegacyAttachment(owner, key, o, found)
}

// DoBatch checks a set of owner blob keys in a single read snapshot, returning
// resolved metadata for allowed keys and per-key errors for rejected keys so
// one invalid key never blocks valid sibling keys.
func (u *KeyAccess) DoBatch(ctx context.Context, owner kernel.OwnerID, keys []string) (map[string]ObjectMeta, map[string]error) {
	metas := make(map[string]ObjectMeta, len(keys))
	errs := make(map[string]error)
	if len(keys) == 0 {
		return metas, errs
	}
	seen := make(map[string]struct{}, len(keys))
	candidates := make([]string, 0, len(keys))
	for _, key := range keys {
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		if !domain.OwnsKey(owner, key) || isStagingKey(owner, key) {
			errs[key] = domain.ErrForbiddenKey
			continue
		}
		candidates = append(candidates, key)
	}
	if len(candidates) == 0 {
		return metas, errs
	}

	var (
		objsByKey map[string]domain.Object
		objsByID  map[domain.ObjectID]domain.Object
		parsedIDs = make(map[string]domain.ObjectID)
	)
	prefix := domain.OwnerPrefix(owner)
	parseFallbackID := func(key string) (domain.ObjectID, bool) {
		if strings.HasPrefix(strings.TrimPrefix(key, prefix), "o/") {
			id, perr := domain.ParseObjectKey(owner, key)
			return id, perr == nil
		}
		id, perr := domain.ParseAttachmentKey(owner, key)
		return id, perr == nil
	}
	err := u.check.tx.read(ctx, func(s Store) error {
		objsByKey, objsByID = nil, nil
		clear(parsedIDs)
		byKey, err := s.ObjectsByKeys(owner, candidates)
		if err != nil {
			return err
		}
		idSeen := make(map[domain.ObjectID]struct{})
		var fallbackIDs []domain.ObjectID
		for _, key := range candidates {
			if _, ok := byKey[key]; ok {
				continue
			}
			id, ok := parseFallbackID(key)
			if !ok {
				continue
			}
			parsedIDs[key] = id
			if _, dup := idSeen[id]; dup {
				continue
			}
			idSeen[id] = struct{}{}
			fallbackIDs = append(fallbackIDs, id)
		}
		byID := make(map[domain.ObjectID]domain.Object, len(fallbackIDs))
		if len(fallbackIDs) > 0 {
			objs, err := s.Objects(owner, fallbackIDs)
			if err != nil {
				return err
			}
			for _, o := range objs {
				byID[o.ID()] = o
			}
		}
		objsByKey, objsByID = byKey, byID
		return nil
	})
	if err != nil {
		for _, key := range candidates {
			errs[key] = err
		}
		return metas, errs
	}

	for _, key := range candidates {
		if o, ok := objsByKey[key]; ok {
			m, aerr := evalSharedObject(owner, key, o)
			if aerr != nil {
				errs[key] = aerr
			} else {
				metas[key] = m
			}
			continue
		}
		rest := strings.TrimPrefix(key, prefix)
		if strings.HasPrefix(rest, "o/") {
			id, ok := parsedIDs[key]
			if !ok {
				errs[key] = domain.ErrForbiddenKey
				continue
			}
			o, ok := objsByID[id]
			if !ok {
				errs[key] = domain.ErrForbiddenKey
				continue
			}
			m, aerr := evalSharedObject(owner, key, o)
			if aerr != nil {
				errs[key] = aerr
			} else {
				metas[key] = m
			}
			continue
		}
		unrecorded := ObjectMeta{Key: key}
		id, ok := parsedIDs[key]
		if !ok {
			metas[key] = unrecorded
			continue
		}
		o, ok := objsByID[id]
		m, aerr := evalLegacyAttachment(owner, key, o, ok)
		if aerr != nil {
			errs[key] = aerr
		} else {
			metas[key] = m
		}
	}
	return metas, errs
}

func evalLegacyAttachment(owner kernel.OwnerID, key string, o domain.Object, ok bool) (ObjectMeta, error) {
	unrecorded := ObjectMeta{Key: key}
	switch {
	case !ok || o.Owner() != owner:
		return unrecorded, nil
	case o.Use() != domain.UseAttachment:
		return ObjectMeta{}, domain.ErrForbiddenKey
	case o.State() != domain.Committed:
		return ObjectMeta{}, fmt.Errorf("%w: object %s is %s", domain.ErrObjectNotReady, o.ID(), o.State())
	case o.Key() != key:
		// The ID names an object stored under another key: this key is
		// not that object's, and the store has no record of it.
		return unrecorded, nil
	default:
		return metaOf(o), nil
	}
}

func evalSharedObject(owner kernel.OwnerID, key string, o domain.Object) (ObjectMeta, error) {
	switch {
	case o.Owner() != owner || !o.AttachmentShared(key):
		return ObjectMeta{}, domain.ErrForbiddenKey
	case o.State() == domain.Pending:
		return ObjectMeta{}, fmt.Errorf("%w: object %s is %s", domain.ErrObjectNotReady, o.ID(), o.State())
	case !o.Live():
		return ObjectMeta{}, domain.ErrForbiddenKey
	default:
		return metaOf(o), nil
	}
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
	}
	return evalSharedObject(owner, key, o)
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
	}
	m, aerr := evalSharedObject(owner, key, o)
	return m, true, aerr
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
