package app

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// Keys is files as the other contexts name it: by blob key, an attachment
// key (u/<owner>/...). A presigned attachment is committed the first time its key is
// used: the old client PUTs and then names the key, with no commit call.
type Keys struct {
	tx       store.Transactor
	bind     Binder
	blobs    Blobs
	public   bool
	clock    Clock
	cfg      Config
	keyURL   *KeyURL
	bytes    *ReadBytes
	commit   *CommitUpload
	attached *CreateAttachment
	fitCache *inlineCache
}

// NewKeys builds Keys; publicURLs is the blob store's PublicURLReachable:
// upstreams fetch its signed URLs themselves.
func NewKeys(t store.Transactor, bind Binder, b Blobs, publicURLs bool, c Clock, cfg Config) *Keys {
	ku := NewKeyURL(t, bind, b, c)
	if cfg.urlCache != nil {
		ku.cache = cfg.urlCache
	}
	return &Keys{tx: t, bind: bind, blobs: b, public: publicURLs, clock: c, cfg: cfg, keyURL: ku,
		bytes: NewReadBytes(t, bind, b, cfg), commit: NewCommitUpload(t, bind, b, c, cfg),
		attached: NewCreateAttachment(t, bind, b, c, cfg), fitCache: newInlineCache(inlineCacheMaxBytes)}
}

// refusals are the errors that mean "this caller may not use this key";
// each is shown as domain.ErrForbiddenKey.
var refusals = []error{domain.ErrForbiddenKey, domain.ErrNotFound, domain.ErrObjectNotReady,
	domain.ErrObjectExpired, domain.ErrObjectMisbound, domain.ErrContentMismatch}

func refused(err error) bool {
	for _, r := range refusals {
		if errors.Is(err, r) {
			return true
		}
	}
	return false
}

// forbidden shows a refusal as ErrForbiddenKey.
func forbidden(err error) error {
	if refused(err) {
		return fmt.Errorf("%w: %w", domain.ErrForbiddenKey, err)
	}
	return err
}

// committed runs fn on key; when the key names an attachment still
// pending, it commits it once (the blob must hold the declared bytes)
// and runs fn again.
func (k *Keys) committed(ctx context.Context, owner kernel.OwnerID, key string, fn func() error) error {
	err := fn()
	if !errors.Is(err, domain.ErrObjectNotReady) {
		return err
	}
	id, perr := k.pendingID(ctx, owner, key)
	if perr != nil {
		return err
	}
	if _, cerr := k.commit.Do(ctx, domain.Actor{Owner: owner}, id, ""); cerr != nil {
		return cerr
	}
	return fn()
}

func (k *Keys) pendingID(ctx context.Context, owner kernel.OwnerID, key string) (domain.ObjectID, error) {
	var id domain.ObjectID
	err := txRepos{k.tx, k.bind}.read(ctx, func(s Store) error {
		id = ""
		o, _, err := s.ObjectByKey(owner, key)
		id = o.ID()
		return err
	})
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, domain.ErrNotFound) {
		return "", err
	}
	if oid, perr := domain.ParseObjectKey(owner, key); perr == nil {
		return oid, nil
	}
	return domain.ParseAttachmentKey(owner, key)
}

// access checks key as an attachment of owner, committing a presigned one.
func (k *Keys) access(ctx context.Context, owner kernel.OwnerID, key string) (ObjectMeta, error) {
	var m ObjectMeta
	err := k.committed(ctx, owner, key, func() (err error) {
		m, err = NewKeyAccess(k.tx, k.bind).Do(ctx, owner, key)
		return err
	})
	return m, err
}

// Refs returns a RefService sharing Keys' database, binder, clock, and config.
func (k *Keys) Refs() *RefService {
	return NewRefService(k.tx, k.bind, k.clock, k.cfg)
}

// PublicURLReachable reports whether the underlying blob store's signed PUT/GET
// URLs are directly reachable from clients (e.g. S3 direct upload vs local proxy).
func (k *Keys) PublicURLReachable() bool { return k.public }

// keyOf reads the blob key of owner's object id: BeginUpload and
// CreateAttachment return only the id.
func (k *Keys) keyOf(ctx context.Context, owner kernel.OwnerID, id domain.ObjectID) (string, error) {
	var key string
	err := txRepos{k.tx, k.bind}.read(ctx, func(s Store) error {
		key = ""
		o, _, err := s.Object(owner, id)
		key = o.Key()
		return err
	})
	return key, err
}

// readBounded reads r whole, refusing more than an attachment may hold.
func (k *Keys) readBounded(r io.Reader) ([]byte, error) {
	limit := k.cfg.limits.MaxSize(domain.UseAttachment)
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err == nil && int64(len(data)) > limit {
		err = fmt.Errorf("%w: more than %d bytes", domain.ErrTooLarge, limit)
	}
	return data, err
}
