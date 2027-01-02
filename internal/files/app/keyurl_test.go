package app_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/store"
)

// Platform row 20, second half: within 80% of the 5 minute TTL one key
// keeps its URL; past it the URL is signed again.
func TestKeyURLCache(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		m, err := f.upload(user, app.UploadImage, "hello world.png", "image/png", pngBytes)
		if err != nil {
			t.Fatal(err)
		}
		u := app.NewKeyURL(f.db, f.bind, f.blobs, f.clock)
		first, err := u.Do(f.ctx, user.Owner, m.Key)
		if err != nil {
			t.Fatal(err)
		}
		before := f.blobs.signCount()
		signs := f.blobs.signs()
		o := signs[before-1]
		if o.Method != http.MethodGet || o.TTL != app.KeyURLTTL || o.Filename != "hello_world.png" || app.KeyURLTTL != 5*time.Minute {
			t.Fatalf("sign opts %+v", o)
		}
		f.clock.advance(4 * time.Minute)
		second, err := u.Do(f.ctx, user.Owner, m.Key)
		if err != nil || second.URL != first.URL || !second.ExpiresAt.Equal(first.ExpiresAt) || f.blobs.signCount() != before {
			t.Fatalf("within 4 min: %+v, %v, signs %d->%d; want the cached URL", second, err, before, f.blobs.signCount())
		}
		f.clock.advance(time.Second)
		if _, err := u.Do(f.ctx, user.Owner, m.Key); err != nil || f.blobs.signCount() != before+1 {
			t.Fatalf("past 80%%: %v, signs %d; want a fresh signature", err, f.blobs.signCount())
		}
		if _, err := u.Do(f.ctx, other.Owner, m.Key); !errors.Is(err, domain.ErrForbiddenKey) {
			t.Fatalf("other owner with a cached key = %v, want ErrForbiddenKey", err)
		}
	})
}

type shortCredBlobs struct {
	*testBlobs
	credTTL time.Duration
	calls   int
}

func (s *shortCredBlobs) SignedURL(ctx context.Context, key string, o blob.SignOpts) (blob.Signed, error) {
	sg, err := s.testBlobs.SignedURL(ctx, key, o)
	if err != nil {
		return blob.Signed{}, err
	}
	s.calls++
	sg.URL = sg.URL + "?n=" + fmt.Sprint(s.calls)
	if exp := s.Now().Add(s.credTTL); exp.Before(sg.ExpiresAt) {
		sg.ExpiresAt = exp
	}
	return sg, nil
}

// A 1-minute credential cap triggers a fresh signature at 2 minutes
// instead of serving a dead cached link.
func TestKeyURLResignsBeforeCredentialExpiry(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		m, err := f.upload(user, app.UploadImage, "pic.png", "image/png", pngBytes)
		if err != nil {
			t.Fatal(err)
		}
		sb := &shortCredBlobs{testBlobs: f.blobs, credTTL: time.Minute}
		u := app.NewKeyURL(f.db, f.bind, sb, f.clock)
		first, err := u.Do(f.ctx, user.Owner, m.Key)
		if err != nil {
			t.Fatal(err)
		}
		f.clock.advance(30 * time.Second)
		hit, err := u.Do(f.ctx, user.Owner, m.Key)
		if err != nil || hit.URL != first.URL || sb.calls != 1 {
			t.Fatalf("at 30s = %+v, %v (calls %d), want cached URL", hit, err, sb.calls)
		}
		f.clock.advance(90 * time.Second) // t0 + 2m, past the 1m credential expiry
		fresh, err := u.Do(f.ctx, user.Owner, m.Key)
		if err != nil || fresh.URL == first.URL || !fresh.ExpiresAt.After(f.clock.Now()) || sb.calls != 2 {
			t.Fatalf("at 2m = %+v, %v (calls %d), want re-signed URL", fresh, err, sb.calls)
		}
	})
}

// Deleting a bound entry that releases its backing attachment immediately
// invalidates cached signed URLs without waiting for TTL expiry.
func TestKeyURLInvalidatedOnDeleteAndRevoke(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		k := f.keys(true)
		sp := app.NewSpace(f.db, f.bind, f.blobs, f.clock, f.cfg, []byte("secret-key-32-bytes-0123456789ab"), 10*time.Minute)

		draft, err := k.UploadDraft(f.ctx, app.UploadRequest{
			Actor: user, Kind: app.UploadImage, Filename: "cached.png", MediaType: "image/png", Data: pngBytes,
		}, "keyurl-invalidate-1")
		if err != nil {
			t.Fatal(err)
		}
		p := path(t, "Uploads/s1/cached.png")
		if _, err := sp.CopyAttachment(f.ctx, user.Owner, draft.Key, p, nil); err != nil {
			t.Fatal(err)
		}

		// Warm the signed URL cache.
		first, err := k.Sign(f.ctx, user.Owner, draft.Key)
		if err != nil || first.URL == "" {
			t.Fatalf("initial Sign = %+v, %v", first, err)
		}
		signsBefore := f.blobs.signCount()
		if hit, err := k.Sign(f.ctx, user.Owner, draft.Key); err != nil || hit.URL != first.URL || f.blobs.signCount() != signsBefore {
			t.Fatalf("cached Sign = %+v, %v, signs=%d->%d", hit, err, signsBefore, f.blobs.signCount())
		}

		// Delete the space entry (releasing the object on commit) without advancing the clock.
		if err := sp.DeleteEntryWithImpact(f.ctx, user.Owner, p, "", false, "", nil); err != nil {
			t.Fatalf("DeleteEntryWithImpact: %v", err)
		}

		// Cache must be invalidated immediately so Sign fails closed instead of returning the stale URL.
		if got, err := k.Sign(f.ctx, user.Owner, draft.Key); !errors.Is(err, domain.ErrForbiddenKey) {
			t.Fatalf("Sign after delete = %+v, %v; want ErrForbiddenKey", got, err)
		}
	})
}

func TestKeyURLPassesContentTypeForRecordedAndEmptyForLegacy(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		m, err := f.upload(user, app.UploadImage, "pic.png", "image/png", pngBytes)
		if err != nil {
			t.Fatal(err)
		}
		u := app.NewKeyURL(f.db, f.bind, f.blobs, f.clock)
		if _, err := u.Do(f.ctx, user.Owner, m.Key); err != nil {
			t.Fatal(err)
		}
		signs := f.blobs.signs()
		if got := signs[len(signs)-1].ContentType; got != "image/png" {
			t.Fatalf("recorded attachment SignOpts.ContentType = %q, want image/png", got)
		}

		// Legacy unrecorded key under owner prefix leaves ContentType empty so providers fall back to Stat.
		const legacyKey = "u/u1/legacy/old.png"
		if err := f.put(legacyKey, pngBytes, blob.PutOpts{
			ContentType: "image/png",
			Size:        int64(len(pngBytes)),
			SHA256:      summaryHashes(pngBytes),
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := u.Do(f.ctx, user.Owner, legacyKey); err != nil {
			t.Fatal(err)
		}
		signs = f.blobs.signs()
		if got := signs[len(signs)-1].ContentType; got != "" {
			t.Fatalf("legacy unrecorded key SignOpts.ContentType = %q, want empty", got)
		}
	})
}

type countingDB struct {
	store.DB
	reads atomic.Int64
	txs   atomic.Int64
}

func (c *countingDB) Read(ctx context.Context, fn func(context.Context, store.Snapshot) error) error {
	c.reads.Add(1)
	return c.DB.Read(ctx, fn)
}

func (c *countingDB) InTx(ctx context.Context, fn func(context.Context, store.Tx) error, opts ...store.TxOption) error {
	c.txs.Add(1)
	return c.DB.InTx(ctx, fn, opts...)
}

type statCountingBlobs struct {
	*testBlobs
	stats atomic.Int64
	gets  atomic.Int64
}

func (b *statCountingBlobs) Stat(ctx context.Context, key string) (blob.Info, error) {
	b.stats.Add(1)
	return b.testBlobs.Stat(ctx, key)
}

func (b *statCountingBlobs) Get(ctx context.Context, key string, opts blob.GetOpts) (io.ReadCloser, blob.Info, error) {
	b.gets.Add(1)
	return b.testBlobs.Get(ctx, key, opts)
}

func TestKeyAccessDoBatchParityAndSingleRead(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		k := f.keys(true)
		sp := app.NewSpace(f.db, f.bind, f.blobs, f.clock, f.cfg, []byte("secret-key-32-bytes-0123456789ab"), 10*time.Minute)

		// 1. Committed draft attachment (u/u1/o/<id>)
		committed, err := k.UploadDraft(f.ctx, app.UploadRequest{
			Actor: user, Kind: app.UploadImage, Filename: "ok.png", MediaType: "image/png", Data: pngBytes,
		}, "batch-ka-ok")
		if err != nil {
			t.Fatal(err)
		}
		// 2. Named uploaded attachment
		named, err := f.upload(user, app.UploadImage, "named.png", "image/png", pngBytes)
		if err != nil {
			t.Fatal(err)
		}
		// 3. Shared UseEntry (explicitly shared via ShareFileIDs)
		sharedEntry := f.mustWrite(user, "Docs/shared.txt", "hello shared", "")
		sharedKey := domain.ObjectKey(user.Owner, sharedEntry.ObjectID)
		if err := f.db.InTx(f.ctx, func(ctx context.Context, tx store.Tx) error {
			return k.ShareFileIDs(ctx, tx, user.Owner, []app.FileShareTarget{{
				FileID:   sharedEntry.FileID,
				ObjectID: sharedEntry.ObjectID,
			}})
		}); err != nil {
			t.Fatal(err)
		}
		// 4. Unshared UseEntry at u/u1/o/<id> -> must fail closed
		unsharedEntry := f.mustWrite(user, "Docs/private.txt", "private bytes", "")
		unsharedKey := domain.ObjectKey(user.Owner, unsharedEntry.ObjectID)
		// 5. Pending UseAttachment -> ErrObjectNotReady
		pendingDecl := domain.Declared{Size: int64(len(pngBytes)), Hash: domain.HashOf(pngBytes), MediaType: "image/png", Name: "pending.png"}
		pendingPresigned, err := k.Presign(f.ctx, user.Owner, pendingDecl)
		if err != nil {
			t.Fatal(err)
		}
		// 6. Released (deleted) attachment -> ErrForbiddenKey
		released, err := k.UploadDraft(f.ctx, app.UploadRequest{
			Actor: user, Kind: app.UploadImage, Filename: "gone.png", MediaType: "image/png", Data: pngBytes,
		}, "batch-ka-gone")
		if err != nil {
			t.Fatal(err)
		}
		gonePath := path(t, "Uploads/gone.png")
		if _, err := sp.CopyAttachment(f.ctx, user.Owner, released.Key, gonePath, nil); err != nil {
			t.Fatal(err)
		}
		if err := sp.DeleteEntryWithImpact(f.ctx, user.Owner, gonePath, "", false, "", nil); err != nil {
			t.Fatal(err)
		}
		// 7. Mismatched legacy key for Pending and Released objects (o.Key() != key)
		// must match KeyAccess.Do state-before-key ordering.
		pendingMismatchedKey := "u/u1/images/uploaded/" + string(pendingPresigned.ObjectID) + ".jpg"
		releasedMismatchedKey := "u/u1/images/uploaded/" + string(released.ID) + ".jpg"
		// 8. Missing u/u1/o/<id>, legacy unrecorded key, foreign key, unsafe key, staging key
		missingObjKey := domain.ObjectKey(user.Owner, domain.NewObjectID())
		legacyKey := "u/u1/images/uploaded/legacy-unrecorded.png"
		foreignKey := "u/u2/o/" + string(committed.ID)
		unsafeKey := "../escape"
		stagingKey := "uploads/abc123"
		ownerStagingKey := "u/u1/.staging/temp"

		batch := []string{
			committed.Key,
			committed.Key, // duplicate
			named.Key,
			sharedKey,
			unsharedKey,
			pendingPresigned.Key,
			released.Key,
			pendingMismatchedKey,
			releasedMismatchedKey,
			missingObjKey,
			legacyKey,
			foreignKey,
			unsafeKey,
			stagingKey,
			ownerStagingKey,
		}

		cdb := &countingDB{DB: f.db}
		ka := app.NewKeyAccess(cdb, f.bind)
		metas, errs := ka.DoBatch(f.ctx, user.Owner, batch)
		if got := cdb.reads.Load(); got != 1 {
			t.Fatalf("KeyAccess.DoBatch DB reads = %d, want 1", got)
		}
		if got := cdb.txs.Load(); got != 0 {
			t.Fatalf("KeyAccess.DoBatch write txs = %d, want 0", got)
		}

		// Exact parity with single-key KeyAccess.Do on every unique key.
		single := app.NewKeyAccess(f.db, f.bind)
		for _, key := range batch {
			wantMeta, wantErr := single.Do(f.ctx, user.Owner, key)
			gotMeta, gotOK := metas[key]
			gotErr := errs[key]
			if wantErr != nil {
				if gotOK || gotErr == nil {
					t.Errorf("key %q: got (%+v, %v), want err %v", key, gotMeta, gotErr, wantErr)
					continue
				}
				for _, sentinel := range []error{domain.ErrForbiddenKey, domain.ErrObjectNotReady} {
					if errors.Is(wantErr, sentinel) && !errors.Is(gotErr, sentinel) {
						t.Errorf("key %q: got err %v, want %v", key, gotErr, sentinel)
					}
				}
				continue
			}
			if !gotOK || gotErr != nil || gotMeta != wantMeta {
				t.Errorf("key %q: got (%+v, ok=%v, err=%v), want %+v", key, gotMeta, gotOK, gotErr, wantMeta)
			}
		}
	})
}

func TestKeysSignBatchColdCacheSingleRead(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		sb := &statCountingBlobs{testBlobs: f.blobs}
		cdb := &countingDB{DB: f.db}
		k := app.NewKeys(cdb, f.bind, sb, true, f.clock, f.cfg)

		// Upload 12 distinct committed PNG attachments.
		const n = 12
		validKeys := make([]string, n)
		for i := range n {
			data := append(append([]byte(nil), pngBytes...), byte(i))
			m, err := k.UploadDraft(f.ctx, app.UploadRequest{
				Actor: user, Kind: app.UploadImage,
				Filename: fmt.Sprintf("pic-%02d.png", i), MediaType: "image/png", Data: data,
			}, fmt.Sprintf("signbatch-%02d", i))
			if err != nil {
				t.Fatal(err)
			}
			validKeys[i] = m.Key
		}
		legacyKey := "u/u1/images/uploaded/old-photo.png"
		if err := f.put(legacyKey, pngBytes, blob.PutOpts{
			ContentType: "image/png", Size: int64(len(pngBytes)), SHA256: summaryHashes(pngBytes),
		}); err != nil {
			t.Fatal(err)
		}
		foreignKey := "u/u2/images/uploaded/secret.png"

		// Cold-cache SignBatch across 12 recorded images + 1 legacy key + 1 foreign key.
		batch := append(append([]string(nil), validKeys...), legacyKey, foreignKey, validKeys[0])
		cdb.reads.Store(0)
		cdb.txs.Store(0)
		sb.stats.Store(0)
		sb.gets.Store(0)
		signsBefore := sb.signCount()

		signed, errs := k.SignBatch(f.ctx, user.Owner, batch)
		if got := cdb.reads.Load(); got != 1 {
			t.Fatalf("cold-cache SignBatch reads = %d, want 1", got)
		}
		if got := cdb.txs.Load(); got != 0 {
			t.Fatalf("cold-cache SignBatch write txs = %d, want 0", got)
		}
		if sb.stats.Load() != 0 || sb.gets.Load() != 0 {
			t.Fatalf("cold-cache SignBatch blob stats=%d gets=%d, want 0/0", sb.stats.Load(), sb.gets.Load())
		}
		if !errors.Is(errs[foreignKey], domain.ErrForbiddenKey) || len(errs) != 1 {
			t.Fatalf("errs = %+v, want only foreignKey ErrForbiddenKey", errs)
		}
		if len(signed) != n+1 {
			t.Fatalf("signed len = %d, want %d", len(signed), n+1)
		}
		newSigns := sb.signs()[signsBefore:]
		if len(newSigns) != n+1 {
			t.Fatalf("SignedURL calls = %d, want %d", len(newSigns), n+1)
		}
		for i := range n {
			if newSigns[i].ContentType != "image/png" {
				t.Fatalf("recorded sign[%d] ContentType = %q, want image/png", i, newSigns[i].ContentType)
			}
		}
		if newSigns[n].ContentType != "" {
			t.Fatalf("legacy unrecorded sign ContentType = %q, want empty", newSigns[n].ContentType)
		}

		// Warm-cache SignBatch: 0 DB reads and 0 new SignedURL calls for cached keys.
		cdb.reads.Store(0)
		signsWarmBefore := sb.signCount()
		cached, cachedErrs := k.SignBatch(f.ctx, user.Owner, validKeys)
		if cdb.reads.Load() != 0 || sb.signCount() != signsWarmBefore || len(cachedErrs) != 0 || len(cached) != n {
			t.Fatalf("warm SignBatch reads=%d signs=%d->%d errs=%v len=%d",
				cdb.reads.Load(), signsWarmBefore, sb.signCount(), cachedErrs, len(cached))
		}
		for _, key := range validKeys {
			if cached[key].URL != signed[key].URL {
				t.Fatalf("cached URL mismatch for %s", key)
			}
		}

		// Pending presigned attachment falls back to single-key auto-commit while
		// already-cached or already-committed siblings succeed alongside it.
		pendingData := bytes.Repeat([]byte("p"), 16)
		decl := domain.Declared{Size: int64(len(pendingData)), Hash: domain.HashOf(pendingData), MediaType: "image/png", Name: "late.png"}
		ps, err := k.Presign(f.ctx, user.Owner, decl)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.put(ps.Key, pendingData, putOpts(decl)); err != nil {
			t.Fatal(err)
		}
		signed2, errs2 := k.SignBatch(f.ctx, user.Owner, []string{validKeys[0], ps.Key})
		if len(errs2) != 0 || signed2[ps.Key].URL == "" || signed2[validKeys[0]].URL == "" {
			t.Fatalf("pending fallback SignBatch = (%+v, %+v)", signed2, errs2)
		}
	})
}
