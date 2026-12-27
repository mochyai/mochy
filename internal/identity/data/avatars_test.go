package data_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/blob/blobtest"
	"github.com/mochyai/mochy/internal/blob/localfs"
	"github.com/mochyai/mochy/internal/identity/app"
	identitydata "github.com/mochyai/mochy/internal/identity/data"
	"github.com/mochyai/mochy/internal/identity/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

func TestAvatarsDirectBlobRoundTrip(t *testing.T) {
	providers := []struct {
		name string
		open func(t *testing.T) blob.Store
	}{
		{
			name: "mem",
			open: func(t *testing.T) blob.Store { return blobtest.NewMem(t) },
		},
		{
			name: "localfs",
			open: func(t *testing.T) blob.Store {
				st, err := localfs.New(localfs.Config{Root: t.TempDir(), BaseURL: "/blob"})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = st.Close() })
				return st
			},
		},
	}

	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDRavatar")
	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			ctx := context.Background()
			bs := p.open(t)
			av := identitydata.NewAvatars(bs)
			owner := kernel.OwnerID("own-1")

			key, err := av.Put(ctx, owner, "image/png", png)
			if err != nil {
				t.Fatalf("Put: %v", err)
			}
			if !strings.HasPrefix(string(key), domain.AvatarPrefix+"avatar-") {
				t.Fatalf("key = %q, want prefix %q", key, domain.AvatarPrefix+"avatar-")
			}
			wantBlobKey, err := domain.AvatarBlobKey(owner, key)
			if err != nil {
				t.Fatalf("AvatarBlobKey: %v", err)
			}
			if info, err := bs.Stat(ctx, wantBlobKey); err != nil || info.ContentType != "image/png" || info.Size != int64(len(png)) {
				t.Fatalf("Stat(%q) = (%+v, %v), want image/png len=%d", wantBlobKey, info, err, len(png))
			}

			rc, ct, err := av.Open(ctx, owner, key)
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			got, err := io.ReadAll(rc)
			_ = rc.Close()
			if err != nil || ct != "image/png" || !bytes.Equal(got, png) {
				t.Fatalf("Open = (%q, %q, %v), want (%q, image/png, nil)", got, ct, err, png)
			}

			// Other owners cannot read owner's avatar key.
			if _, _, err := av.Open(ctx, "own-2", key); !errors.Is(err, app.ErrNotFound) {
				t.Fatalf("cross-owner Open err = %v, want ErrNotFound", err)
			}

			// Invalid keys and owners fail cleanly on Put/Open and are no-ops on Delete.
			for _, badKey := range []domain.FileKey{"", "other/x", ".profile/", ".profile/../x", `.profile/a\b`} {
				if _, _, err := av.Open(ctx, owner, badKey); !errors.Is(err, app.ErrNotFound) {
					t.Fatalf("Open(%q) err = %v, want ErrNotFound", badKey, err)
				}
				if err := av.Delete(ctx, owner, badKey); err != nil {
					t.Fatalf("Delete(%q) err = %v, want nil", badKey, err)
				}
			}
			for _, badOwner := range []kernel.OwnerID{"", ".", "..", "a/b", `a\b`} {
				if _, err := av.Put(ctx, badOwner, "image/png", png); err == nil {
					t.Fatalf("Put(bad owner %q) = nil, want error", badOwner)
				}
				if _, _, err := av.Open(ctx, badOwner, key); !errors.Is(err, app.ErrNotFound) {
					t.Fatalf("Open(bad owner %q) err = %v, want ErrNotFound", badOwner, err)
				}
				if err := av.Delete(ctx, badOwner, key); err != nil {
					t.Fatalf("Delete(bad owner %q) err = %v, want nil", badOwner, err)
				}
			}

			// Delete removes the blob and is idempotent on repeat calls.
			if err := av.Delete(ctx, owner, key); err != nil {
				t.Fatalf("Delete: %v", err)
			}
			if err := av.Delete(ctx, owner, key); err != nil {
				t.Fatalf("second Delete: %v", err)
			}
			if _, _, err := av.Open(ctx, owner, key); !errors.Is(err, app.ErrNotFound) {
				t.Fatalf("Open after Delete err = %v, want ErrNotFound", err)
			}
		})
	}
}
