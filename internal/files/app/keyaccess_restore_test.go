package app_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/files/domain"
)

// Restores old internal/ctxutil/ctxutil.go:331-357: a key the caller names
// is checked only for safety and the u/<owner>/ prefix, so an object the
// files store has no record of (one the old system stored) is allowed,
// read and signed by its key; whether it exists is the read's question.
func TestKeyAccessUnrecorded(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		const old = "u/u1/images/legacy-upload.png"
		if _, err := f.blobs.Put(context.Background(), old, strings.NewReader("png"),
			blob.PutOpts{Size: 3, SHA256: sha256.Sum256([]byte("png"))}); err != nil {
			t.Fatal(err)
		}
		mine, err := f.upload(user, app.UploadImage, "a.png", "image/png", pngBytes)
		if err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{old, "u/u1/files/NOSUCHOBJECT", strings.Replace(mine.Key, ".png", ".gif", 1)} {
			m, err := app.NewKeyAccess(f.db, f.bind).Do(f.ctx, user.Owner, key)
			if err != nil || m.Key != key {
				t.Errorf("key %q = %+v, %v; want allowed", key, m, err)
			}
		}
		data, _, err := app.NewReadBytes(f.db, f.bind, f.blobs, f.cfg).Do(f.ctx, user.Owner, old, app.MaxInlineBytes)
		if err != nil || string(data) != "png" {
			t.Fatalf("read = %q, %v", data, err)
		}
		if _, _, err := app.NewReadBytes(f.db, f.bind, f.blobs, f.cfg).Do(f.ctx, user.Owner, old, 2); !errors.Is(err, domain.ErrTooLarge) {
			t.Fatalf("over the bound = %v, want ErrTooLarge", err)
		}
		if _, err := app.NewKeyURL(f.db, f.bind, f.blobs, f.clock).Do(f.ctx, user.Owner, old); err != nil {
			t.Fatalf("sign = %v", err)
		}
		for _, key := range []string{old, "u/u1/../u2/a.png", "/u/u1/a.png"} {
			if _, err := app.NewKeyAccess(f.db, f.bind).Do(f.ctx, other.Owner, key); !errors.Is(err, domain.ErrForbiddenKey) {
				t.Errorf("key %q of u2 = %v, want ErrForbiddenKey", key, err)
			}
		}
	})
}

func TestKeyAccessFailClosedStagingAndObjectKeys(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		ka := app.NewKeyAccess(f.db, f.bind)

		// 1. Staging keys are always rejected with ErrForbiddenKey.
		for _, key := range []string{
			"u/u1/.staging/draft.png",
			"u/u1/sub/.staging/draft.png",
			"u/u1/.staging",
			blob.StagingKey("u/u1/a.png"),
		} {
			if _, err := ka.Do(f.ctx, user.Owner, key); !errors.Is(err, domain.ErrForbiddenKey) {
				t.Errorf("staging key %q = %v, want ErrForbiddenKey", key, err)
			}
		}

		// 2. Unrecorded u/<owner>/o/<id> keys fail closed even when a blob exists.
		unrecordedObjKey := domain.ObjectKey(user.Owner, domain.NewObjectID())
		if _, err := f.blobs.Put(context.Background(), unrecordedObjKey, strings.NewReader("raw"),
			blob.PutOpts{Size: 3, SHA256: sha256.Sum256([]byte("raw"))}); err != nil {
			t.Fatal(err)
		}
		if _, err := ka.Do(f.ctx, user.Owner, unrecordedObjKey); !errors.Is(err, domain.ErrForbiddenKey) {
			t.Errorf("unrecorded object key %q = %v, want ErrForbiddenKey", unrecordedObjKey, err)
		}
		if _, err := ka.Do(f.ctx, user.Owner, "u/u1/o/not-recorded/file.png"); !errors.Is(err, domain.ErrForbiddenKey) {
			t.Errorf("unrecorded nested o/ key = %v, want ErrForbiddenKey", err)
		}

		// 3. UseEntry objects stored at u/<owner>/o/<id> are rejected by KeyAccess.
		ev := f.mustWrite(user, "docs/secret.txt", "secret", "")
		entryObjKey := domain.ObjectKey(user.Owner, ev.ObjectID)
		if _, err := ka.Do(f.ctx, user.Owner, entryObjKey); !errors.Is(err, domain.ErrForbiddenKey) {
			t.Errorf("UseEntry key %q = %v, want ErrForbiddenKey", entryObjKey, err)
		}

		// 4. Key-mismatched u/<owner>/o/<id> (object exists as named attachment
		// under another key) fails closed.
		named, err := f.upload(user, app.UploadImage, "pic.png", "image/png", pngBytes)
		if err != nil {
			t.Fatal(err)
		}
		mismatchKey := domain.ObjectKey(user.Owner, named.ID)
		if _, err := ka.Do(f.ctx, user.Owner, mismatchKey); !errors.Is(err, domain.ErrForbiddenKey) {
			t.Errorf("key-mismatched object key %q = %v, want ErrForbiddenKey", mismatchKey, err)
		}

		// 5. Legitimate committed u/<owner>/o/<id> draft attachment and
		// stepped-aside named attachment under o/ are allowed.
		k := f.keys(false)
		draft, err := k.UploadDraft(f.ctx, app.UploadRequest{
			Actor: user, Kind: app.UploadImage, Filename: "shot.png", MediaType: "image/png", Data: pngBytes,
		}, "draft-ok")
		if err != nil {
			t.Fatal(err)
		}
		got, err := ka.Do(f.ctx, user.Owner, draft.Key)
		if err != nil || got.ID != draft.ID {
			t.Fatalf("live draft object key %q = %+v, %v; want %s", draft.Key, got, err, draft.ID)
		}
		stepped, err := k.Upload(f.ctx, app.UploadRequest{
			Actor: user, Kind: app.UploadFile, Dir: "o", Filename: "note.txt", MediaType: "text/plain", Data: []byte("hi"),
		})
		if err != nil {
			t.Fatal(err)
		}
		if got, err := ka.Do(f.ctx, user.Owner, stepped.Key); err != nil || got.ID != stepped.ID {
			t.Fatalf("stepped-aside named key %q = %+v, %v; want %s", stepped.Key, got, err, stepped.ID)
		}
	})
}
