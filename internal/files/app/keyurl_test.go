package app_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/files/domain"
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
