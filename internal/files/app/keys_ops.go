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

// Presigned is a pending attachment and the signed PUT that fills it.
type Presigned struct {
	ObjectID domain.ObjectID
	Key      string
	Signed   Signed
}

// Presign declares one attachment and signs its PUT; it commits via Commit or
// when its key is first used.
func (k *Keys) Presign(ctx context.Context, owner kernel.OwnerID, d domain.Declared) (Presigned, error) {
	return k.PresignIdem(ctx, owner, d, "")
}

// PresignIdem declares one attachment with an optional idempotency key and
// signs its PUT at ObjectKey(owner, id).
func (k *Keys) PresignIdem(ctx context.Context, owner kernel.OwnerID, d domain.Declared, idemKey string) (Presigned, error) {
	up, err := NewBeginUpload(k.tx, k.bind, k.blobs, k.clock, k.cfg).Do(ctx,
		BeginRequest{Actor: domain.Actor{Owner: owner}, Use: domain.UseAttachment, Declared: d, IdemKey: idemKey})
	if err != nil {
		return Presigned{}, err
	}
	key, err := k.keyOf(ctx, owner, up.ID)
	return Presigned{ObjectID: up.ID, Key: key, Signed: up.Signed}, err
}

// Commit finalizes a presigned draft upload by verifying the uploaded blob's
// size and SHA-256 at ObjectKey(owner, id) without creating any space entry yet.
func (k *Keys) Commit(ctx context.Context, owner kernel.OwnerID, id domain.ObjectID) (ObjectMeta, error) {
	c, err := k.commit.Do(ctx, domain.Actor{Owner: owner}, id, "")
	if err != nil {
		return ObjectMeta{}, err
	}
	return c.Object, nil
}

// UploadDraft stores a single-write app-relay draft attachment at
// ObjectKey(owner, id) without creating any space entry yet.
func (k *Keys) UploadDraft(ctx context.Context, r UploadRequest, idemKey string) (ObjectMeta, error) {
	return NewUploadAttachment(k.tx, k.bind, k.blobs, k.clock, k.cfg).DoDraft(ctx, r, idemKey)
}

// PresignNamed reserves a named attachment for clients that presign without
// declaring size or SHA-256; it commits when its key is first used.
func (k *Keys) PresignNamed(ctx context.Context, owner kernel.OwnerID, dir, name, mediaType string) (Presigned, error) {
	return NewBeginUpload(k.tx, k.bind, k.blobs, k.clock, k.cfg).Named(ctx, owner, dir, name, mediaType)
}

// Upload stores a whole upload as a new committed attachment.
func (k *Keys) Upload(ctx context.Context, r UploadRequest) (ObjectMeta, error) {
	return NewUploadAttachment(k.tx, k.bind, k.blobs, k.clock, k.cfg).Do(ctx, r)
}

// PutImage creates an attachment keyed by the bytes' digest, so the same
// bytes of one owner are one object.
func (k *Keys) PutImage(ctx context.Context, owner kernel.OwnerID, mime string, r io.Reader) (string, error) {
	data, err := k.readBounded(r)
	if err != nil {
		return "", err
	}
	return k.put(ctx, owner, "image:"+domain.HashOf(data).String(), mime, data)
}

// Put stores model output media: the same idemKey of one owner is one
// object. The "loop:" namespace is the one stored keys already carry.
func (k *Keys) Put(ctx context.Context, owner kernel.OwnerID, idemKey, mime string, r io.Reader) (string, error) {
	data, err := k.readBounded(r)
	if err != nil {
		return "", err
	}
	return k.put(ctx, owner, "loop:"+idemKey, mime, data)
}

func (k *Keys) put(ctx context.Context, owner kernel.OwnerID, idem, mime string, data []byte) (string, error) {
	id, err := k.attached.Do(ctx, domain.Actor{Owner: owner}, idem, data, mime)
	if err != nil {
		return "", err
	}
	return k.keyOf(ctx, owner, id)
}

// Sign is a signed GET of the owner's attachment key, reused for most of
// its life; a key the owner may not use is ErrForbiddenKey.
func (k *Keys) Sign(ctx context.Context, owner kernel.OwnerID, key string) (Signed, error) {
	var s Signed
	err := k.committed(ctx, owner, key, func() (err error) {
		s, err = k.keyURL.Do(ctx, owner, key)
		return err
	})
	if err != nil {
		return Signed{}, forbidden(err)
	}
	return s, nil
}

// SignBatch signs a set of owner attachment keys in one read snapshot for all
// cache misses, falling back to single-key auto-commit only for keys whose
// upload is still pending.
func (k *Keys) SignBatch(ctx context.Context, owner kernel.OwnerID, keys []string) (map[string]Signed, map[string]error) {
	out, errs := k.keyURL.DoBatch(ctx, owner, keys)
	for key, err := range errs {
		if errors.Is(err, domain.ErrObjectNotReady) {
			s, serr := k.Sign(ctx, owner, key)
			if serr == nil {
				out[key] = s
				delete(errs, key)
			} else {
				errs[key] = serr
			}
			continue
		}
		errs[key] = forbidden(err)
	}
	return out, errs
}

// Allowed reports whether owner may name key in a message.
func (k *Keys) Allowed(ctx context.Context, owner kernel.OwnerID, key string) (bool, error) {
	_, err := k.access(ctx, owner, key)
	if refused(err) {
		return false, nil
	}
	return err == nil, err
}

// readReadableFileEntry loads owner's readable space entry and live object for id.
func (k *Keys) readReadableFileEntry(st Store, owner kernel.OwnerID, id domain.FileID) (domain.EntryView, domain.Object, Version, error) {
	e, err := st.EntryByFileID(owner, id)
	if err != nil {
		return domain.EntryView{}, domain.Object{}, 0, err
	}
	if err := e.Readable(userOf(owner), k.cfg.grants); err != nil {
		return domain.EntryView{}, domain.Object{}, 0, err
	}
	o, ver, err := st.Object(owner, e.Object())
	if err != nil {
		return domain.EntryView{}, domain.Object{}, 0, err
	}
	if !o.Live() {
		return domain.EntryView{}, domain.Object{}, 0, domain.ErrObjectDeleted
	}
	return e.View(), o, ver, nil
}

// LookupFileID resolves an owner's logical file ID to its live space entry and
// underlying immutable blob key in a pure read snapshot with zero write side
// effects. Call ShareFileIDs after admission succeeds to authorize unshared
// UseEntry objects for KeyAccess.
func (k *Keys) LookupFileID(ctx context.Context, owner kernel.OwnerID, id domain.FileID) (domain.EntryView, string, error) {
	if !domain.IsFileID(string(id)) {
		return domain.EntryView{}, "", domain.ErrNotFound
	}
	txr := txRepos{k.tx, k.bind}
	var (
		outView domain.EntryView
		outKey  string
	)
	err := txr.read(ctx, func(st Store) error {
		outView, outKey = domain.EntryView{}, ""
		view, o, _, err := k.readReadableFileEntry(st, owner, id)
		if err != nil {
			return err
		}
		outView = view
		outKey = o.Key()
		return nil
	})
	if err != nil {
		return domain.EntryView{}, "", err
	}
	return outView, outKey, nil
}

// FileShareTarget binds a logical file_id resolved in Phase 1 to the exact
// ObjectID observed during lookup so Phase 3 rejects concurrent replacement.
type FileShareTarget struct {
	FileID   domain.FileID
	ObjectID domain.ObjectID
}

// errShareTargetChanged marks an entry whose current ObjectID no longer matches
// the Phase 1 lookup target; it wraps domain.ErrVersionConflict and must not be
// retried as a CAS race.
type errShareTargetChanged struct {
	fileID domain.FileID
}

func (e errShareTargetChanged) Error() string {
	return fmt.Sprintf("%v: file %s changed concurrently", domain.ErrVersionConflict, e.fileID)
}

func (e errShareTargetChanged) Unwrap() error { return domain.ErrVersionConflict }

func dedupeShareTargets(targets []FileShareTarget) ([]FileShareTarget, error) {
	uniq := make([]FileShareTarget, 0, len(targets))
	seen := make(map[domain.FileID]domain.ObjectID, len(targets))
	for _, t := range targets {
		if !domain.IsFileID(string(t.FileID)) {
			return nil, domain.ErrNotFound
		}
		if t.ObjectID == "" {
			return nil, errShareTargetChanged{fileID: t.FileID}
		}
		if prev, ok := seen[t.FileID]; ok {
			if prev != t.ObjectID {
				return nil, errShareTargetChanged{fileID: t.FileID}
			}
			continue
		}
		seen[t.FileID] = t.ObjectID
		uniq = append(uniq, t)
	}
	return uniq, nil
}

// VerifyFileIDTarget verifies in a pure read snapshot (zero writes) that
// target still resolves to owner's readable live entry at target.ObjectID.
func (k *Keys) VerifyFileIDTarget(ctx context.Context, owner kernel.OwnerID, target FileShareTarget) error {
	if !domain.IsFileID(string(target.FileID)) {
		return domain.ErrNotFound
	}
	if target.ObjectID == "" {
		return errShareTargetChanged{fileID: target.FileID}
	}
	txr := txRepos{k.tx, k.bind}
	return txr.read(ctx, func(st Store) error {
		_, o, _, err := k.readReadableFileEntry(st, owner, target.FileID)
		if err != nil {
			return err
		}
		if o.ID() != target.ObjectID {
			return errShareTargetChanged{fileID: target.FileID}
		}
		return nil
	})
}

// ProbeFileIDImage verifies target in a pure read snapshot and probes the
// image stream header without requiring or creating an attachment share grant.
func (k *Keys) ProbeFileIDImage(ctx context.Context, owner kernel.OwnerID, target FileShareTarget) (ImageProbe, error) {
	if !domain.IsFileID(string(target.FileID)) {
		return ImageProbe{}, domain.ErrNotFound
	}
	if target.ObjectID == "" {
		return ImageProbe{}, errShareTargetChanged{fileID: target.FileID}
	}
	txr := txRepos{k.tx, k.bind}
	var key string
	if err := txr.read(ctx, func(st Store) error {
		key = ""
		_, o, _, err := k.readReadableFileEntry(st, owner, target.FileID)
		if err != nil {
			return err
		}
		if o.ID() != target.ObjectID {
			return errShareTargetChanged{fileID: target.FileID}
		}
		key = o.Key()
		return nil
	}); err != nil {
		return ImageProbe{}, err
	}
	rc, _, err := openInfo(ctx, k.blobs, key, 0, blob.Whole.Length, k.cfg.policy.ReadDeadline)
	if err != nil {
		return ImageProbe{}, forbidden(err)
	}
	defer rc.Close()
	return ProbeImageStream(rc)
}

// ShareFileIDs verifies that each target (FileID, ObjectID) still resolves to
// owner's readable live entry pointing at that exact ObjectID and authorizes
// any unshared UseEntry objects for KeyAccess inside the caller's transaction
// so admission and sharing commit or roll back atomically.
func (k *Keys) ShareFileIDs(ctx context.Context, tx store.Tx, owner kernel.OwnerID, targets []FileShareTarget) error {
	if len(targets) == 0 {
		return nil
	}
	if tx == nil {
		return errors.New("files: ShareFileIDs requires a transaction")
	}
	uniq, err := dedupeShareTargets(targets)
	if err != nil {
		return err
	}
	st := k.bind.Bind(ctx, tx)
	if err := st.LockOwnerNamespace(owner); err != nil {
		return err
	}
	now := k.clock.Now()
	var writes []ObjectWrite
	var reclaims []ReclaimAt
	seenObj := make(map[domain.ObjectID]bool, len(uniq))
	for _, t := range uniq {
		_, o, ver, err := k.readReadableFileEntry(st, owner, t.FileID)
		if err != nil {
			return err
		}
		if o.ID() != t.ObjectID {
			return errShareTargetChanged{fileID: t.FileID}
		}
		if seenObj[o.ID()] || (o.Use() != domain.UseEntry && o.Use() != domain.UseAttachment) {
			continue
		}
		if o.AttachmentShared(o.Key()) && !o.ExpiresAt().Before(now.Add(DraftOrphanTTL/2)) {
			continue
		}
		seenObj[o.ID()] = true
		o.ShareAsAttachment()
		o.SetDraftExpiry(now.Add(DraftOrphanTTL))
		writes = append(writes, ObjectWrite{Obj: o, Expected: ver})
		reclaims = append(reclaims, k.cfg.draftReclaim(o, now))
	}
	if len(writes) == 0 {
		return nil
	}
	return st.Apply(Changes{Objects: writes, Reclaim: reclaims})
}

// Read reads the owner's attachment key whole, within MaxInlineBytes. Used for
// non-image files (such as file parts) that must not enter image decoding.
func (k *Keys) Read(ctx context.Context, owner kernel.OwnerID, key string) ([]byte, string, error) {
	return k.ReadBounded(ctx, owner, key, MaxInlineBytes)
}

// Open verifies owner's access to key (committing any staged upload) and opens
// its underlying blob as a stream without reading it into memory. For legacy
// unrecorded keys whose ObjectMeta lacks Size or MediaType, those fields are
// populated from the blob store's info.
// Open streams the whole object key names for owner.
func (k *Keys) Open(ctx context.Context, owner kernel.OwnerID, key string) (ObjectMeta, io.ReadCloser, error) {
	return k.OpenRange(ctx, owner, key, 0, blob.Whole.Length)
}

// ResolvedObject is an authorized attachment handle bound to the key verified
// during ResolveObject. Only ResolveObject populates blobKey, preventing
// callers from forging arbitrary blob opens.
type ResolvedObject struct {
	ObjectMeta
	blobKey string
}

// ResolveObject verifies owner's access to key and returns its authoritative
// metadata. Recorded objects (m.ID != "") are answered from the database with
// zero blob Stat calls; legacy unrecorded keys fall back to blob Stat once so
// callers can plan exact bounded byte ranges.
func (k *Keys) ResolveObject(ctx context.Context, owner kernel.OwnerID, key string) (ResolvedObject, error) {
	m, err := k.access(ctx, owner, key)
	if err != nil {
		return ResolvedObject{}, forbidden(err)
	}
	if m.Key == "" {
		m.Key = key
	}
	if m.ID == "" {
		info, err := k.blobs.Stat(ctx, key)
		if err != nil {
			return ResolvedObject{}, forbidden(err)
		}
		m.Size = info.Size
		if m.MediaType == "" {
			m.MediaType = info.ContentType
		}
	}
	return ResolvedObject{ObjectMeta: m, blobKey: m.Key}, nil
}

// OpenResolved opens length bytes starting at offset from a ResolvedObject
// already authorized by ResolveObject without repeating database access checks.
func (k *Keys) OpenResolved(ctx context.Context, r ResolvedObject, offset, length int64) (io.ReadCloser, error) {
	if r.blobKey == "" {
		return nil, domain.ErrForbiddenKey
	}
	rc, err := open(ctx, k.blobs, r.blobKey, offset, length, k.cfg.policy.ReadDeadline)
	if err != nil {
		return nil, forbidden(err)
	}
	return rc, nil
}

// OpenRange streams length bytes of key starting at offset for owner (length < 0
// reads to EOF), returning the object's full metadata.
func (k *Keys) OpenRange(ctx context.Context, owner kernel.OwnerID, key string, offset, length int64) (ObjectMeta, io.ReadCloser, error) {
	m, err := k.access(ctx, owner, key)
	if err != nil {
		return ObjectMeta{}, nil, forbidden(err)
	}
	rc, info, err := openInfo(ctx, k.blobs, key, offset, length, k.cfg.policy.ReadDeadline)
	if err != nil {
		return ObjectMeta{}, nil, forbidden(err)
	}
	if m.Size <= 0 {
		m.Size = info.Size
	}
	if m.MediaType == "" {
		m.MediaType = info.ContentType
	}
	if m.Key == "" {
		m.Key = key
	}
	return m, rc, nil
}

// ReadForInline reads an owner's image attachment for inline model delivery,
// fitting it within maxBytes when it exceeds passthrough bounds and is at most
// domain.MaxFitSourceBytes. Pure-image reference calls (pureImage=true) use
// PureImageFitLimits so model byte caps apply without chat's 2000px caps.
// Fitted results (with dimensions and passthrough state) and deterministic
// fit-limit failures are cached in an in-process LRU keyed by
// (key, maxBytes, pureImage); owner access is always checked before cache use.
func (k *Keys) ReadForInline(ctx context.Context, owner kernel.OwnerID, key string, maxBytes int64, pureImage bool) (FittedImage, error) {
	m, err := k.access(ctx, owner, key)
	if err != nil {
		return FittedImage{}, forbidden(err)
	}
	if m.Key == "" {
		m.Key = key
	}
	return k.readForInlineMeta(ctx, m, maxBytes, pureImage)
}

func (k *Keys) readForInlineMeta(ctx context.Context, m ObjectMeta, maxBytes int64, pureImage bool) (FittedImage, error) {
	if maxBytes <= 0 {
		if pureImage {
			maxBytes = domain.MaxInlineBytes
		} else {
			maxBytes = domain.MaxInlineFitBytes
		}
	}
	if m.Size > domain.MaxFitSourceBytes {
		return FittedImage{}, &domain.ImageTooLargeError{Size: m.Size, Limit: domain.MaxFitSourceBytes}
	}
	ck := inlineCacheKey{key: m.Key, maxBytes: maxBytes, pureImage: pureImage}
	if cached, cerr, ok := k.fitCache.get(ck); ok {
		return cached, cerr
	}
	rc, info, err := openInfo(ctx, k.blobs, m.Key, 0, blob.Whole.Length, k.cfg.policy.ReadDeadline)
	if err != nil {
		return FittedImage{}, forbidden(err)
	}
	if info.Size > domain.MaxFitSourceBytes {
		_ = rc.Close()
		tooLarge := &domain.ImageTooLargeError{Size: info.Size, Limit: domain.MaxFitSourceBytes}
		k.fitCache.putErr(ck, tooLarge)
		return FittedImage{}, tooLarge
	}
	raw, err := io.ReadAll(io.LimitReader(rc, domain.MaxFitSourceBytes+1))
	_ = rc.Close()
	if err != nil {
		return FittedImage{}, err
	}
	if int64(len(raw)) > domain.MaxFitSourceBytes {
		tooLarge := &domain.ImageTooLargeError{Size: 0, Limit: domain.MaxFitSourceBytes}
		k.fitCache.putErr(ck, tooLarge)
		return FittedImage{}, tooLarge
	}
	limits := InlineFitLimits(maxBytes)
	if pureImage {
		limits = PureImageFitLimits(maxBytes)
	}
	fitted, err := FitImage(ctx, raw, limits)
	if err != nil {
		k.fitCache.putErr(ck, err)
		return FittedImage{}, err
	}
	k.fitCache.put(ck, fitted)
	return fitted, nil
}

// ProbeImage opens the owner's image attachment as a stream and verifies its
// header format and pixel count without cutting at a fixed small prefix.
func (k *Keys) ProbeImage(ctx context.Context, owner kernel.OwnerID, key string) (ImageProbe, error) {
	if _, err := k.access(ctx, owner, key); err != nil {
		return ImageProbe{}, forbidden(err)
	}
	rc, _, err := openInfo(ctx, k.blobs, key, 0, blob.Whole.Length, k.cfg.policy.ReadDeadline)
	if err != nil {
		return ImageProbe{}, forbidden(err)
	}
	defer rc.Close()
	return ProbeImageStream(rc)
}

// ReadBounded reads the owner's image key whole; one over limit bytes is
// domain.ErrTooLarge, refused from its recorded size before its bytes are
// read when it has one. A key the owner may not use is ErrForbiddenKey.
func (k *Keys) ReadBounded(ctx context.Context, owner kernel.OwnerID, key string, limit int64) ([]byte, string, error) {
	var data []byte
	var m ObjectMeta
	err := k.committed(ctx, owner, key, func() (err error) {
		data, m, err = k.bytes.Do(ctx, owner, key, limit)
		return err
	})
	if err != nil {
		return nil, "", forbidden(err)
	}
	return data, m.MediaType, nil
}

// HistoryInlineBudget bounds the raw image bytes one history response
// inlines (HistoryBytesBounded); the images past it show by signed URL.
const HistoryInlineBudget int64 = 8 << 20

// HistoryBytesBounded inlines an owner's image key for history responses when
// the deployment does not serve public signed URLs and the image fits within
// maxBytes, what is left of the response's HistoryInlineBudget (old
// ImageURLConverter with canSign false). It returns nil, nil on public
// deployments or when the image exceeds maxBytes so callers can fall back
// to a signed GET URL without reading oversized bytes into memory.
func (k *Keys) HistoryBytesBounded(ctx context.Context, owner kernel.OwnerID, key string, maxBytes int64) ([]byte, error) {
	if k.public || maxBytes <= 0 {
		return nil, nil
	}
	limit := min(maxBytes, int64(MaxInlineBytes))
	var data []byte
	err := k.committed(ctx, owner, key, func() error {
		var rerr error
		data, _, rerr = k.bytes.Do(ctx, owner, key, limit)
		return rerr
	})
	if errors.Is(err, domain.ErrTooLarge) {
		return nil, nil
	}
	if err != nil {
		return nil, forbidden(err)
	}
	return data, nil
}

// Stat is the size and media type of the owner's attachment key without
// reading its bytes: verifies the underlying blob exists (so a deleted blob
// whose DB row still exists is reported missing), then serves metadata from
// the DB row or falls back to blob stat + header sniff for legacy keys.
func (k *Keys) Stat(ctx context.Context, owner kernel.OwnerID, key string) (ObjectMeta, error) {
	m, err := k.access(ctx, owner, key)
	if err != nil {
		return ObjectMeta{}, forbidden(err)
	}
	info, err := k.blobs.Stat(ctx, key)
	if err != nil {
		return ObjectMeta{}, err
	}
	m.ModelInlineOnly = !k.public && !k.canGrant(owner, m)
	if m.ID != "" {
		return m, nil
	}
	m.Key, m.MediaType, m.Size = key, info.ContentType, info.Size
	if m.MediaType == "" {
		m.MediaType, err = k.sniff(ctx, key, info.Size)
	}
	return m, err
}

// sniffBytes is as much of a blob as kernel.SniffImage needs.
const sniffBytes = 512

// sniff is the image media type key's first bytes name, empty for none.
func (k *Keys) sniff(ctx context.Context, key string, size int64) (string, error) {
	if size <= 0 {
		return "", nil
	}
	rc, err := open(ctx, k.blobs, key, 0, min(size, int64(sniffBytes)), k.cfg.policy.ReadDeadline)
	if err != nil {
		return "", err
	}
	defer rc.Close()
	head, err := io.ReadAll(io.LimitReader(rc, sniffBytes))
	if err != nil {
		return "", err
	}
	return kernel.SniffImage(head), nil
}
