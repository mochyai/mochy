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
