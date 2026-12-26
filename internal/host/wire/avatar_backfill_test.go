package wire

import (
	"bytes"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/blob/blobtest"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdata "github.com/mochyai/mochy/internal/files/data"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	filesworker "github.com/mochyai/mochy/internal/files/worker"
	"github.com/mochyai/mochy/internal/host/app"
	hostdomain "github.com/mochyai/mochy/internal/host/domain"
	identityapp "github.com/mochyai/mochy/internal/identity/app"
	identitydata "github.com/mochyai/mochy/internal/identity/data"
	identitydomain "github.com/mochyai/mochy/internal/identity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdata "github.com/mochyai/mochy/internal/work/data"
)

// TestLegacyAvatarBackfillEndToEnd verifies the full Assembler.Assemble ->
// Runtime.Start wiring on both SQLite and PostgreSQL: an avatar seeded via
// legacy files/app.Space.Put is migrated by the real startup step in
// assembler.go so pure-L0 identity/data.Avatars serves and deletes it cleanly
// while legacy files_entries stays intact for rollback safety.
func TestLegacyAvatarBackfillEndToEnd(t *testing.T) {
	matrix.Run(t, Migrations(), func(t *testing.T, db store.DB) {
		ctx := t.Context()
		clk := logicalclock.New(time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC))
		blobs := blobtest.NewMem(t)

		kinds := workapp.NewRegistry()
		for _, k := range filesworker.Kinds(nil) {
			if err := kinds.Register(k); err != nil {
				t.Fatal(err)
			}
		}
		workStore := workdata.New(db, workdata.Options{Kinds: kinds.Spec})
		queue := workapp.NewQueue(workStore, clk)
		cfg, err := filesapp.DeploymentConfig(10<<20, 15*time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		bind := filesapp.Binder{Rows: filesdata.Bind, Work: queue}
		sp := filesapp.NewSpace(db, bind, blobs, clk, cfg, []byte("put-key"), 15*time.Minute)

		owner := kernel.OwnerID("own-legacy")
		const avatarKey = identitydomain.FileKey(".profile/avatar-0123456789abcdef01234567")
		png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDRlegacy-avatar")

		p, err := filesdomain.ParsePath(string(avatarKey))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := sp.Put(ctx, owner, p, png, "image/png", nil); err != nil {
			t.Fatalf("legacy Space.Put: %v", err)
		}

		// Before Assembler startup runs, pure L0 identitydata.Avatars cannot see the legacy entry.
		avatars := identitydata.NewAvatars(blobs)
		if _, _, err := avatars.Open(ctx, owner, avatarKey); !errors.Is(err, identityapp.ErrNotFound) {
			t.Fatalf("Open before startup = %v, want ErrNotFound", err)
		}

		// Assemble and start the real runtime wired over the same db + shared blob store.
		cat := catalog(&localExt)
		cat.Blob = map[hostdomain.BlobKind]func(hostdomain.RawConfig) (app.BlobProvider, error){
			hostdomain.BlobLocalFS: func(hostdomain.RawConfig) (app.BlobProvider, error) {
				return app.BlobProvider{Store: blobs}, nil
			},
		}
		plan := testPlan(t, hostdomain.BinaryServer, hostdomain.FormSingle, "avatar-backfill-root-key")
		rt, err := New(cat, nil, nil, Options{}).Assemble(ctx, plan, db, booting)
		if err != nil {
			t.Fatalf("Assemble: %v", err)
		}
		if err := rt.Start(ctx); err != nil {
			t.Fatalf("Runtime.Start: %v", err)
		}
		stop(t, rt)

		// Pure L0 identitydata.Avatars now reads exact bytes and MIME type.
		rc, ct, err := avatars.Open(ctx, owner, avatarKey)
		if err != nil {
			t.Fatalf("Open after Runtime.Start: %v", err)
		}
		got, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil || ct != "image/png" || !bytes.Equal(got, png) {
			t.Fatalf("Open = (%q, %q, %v), want (%q, image/png, nil)", got, ct, err, png)
		}

		// Legacy Space.Read still succeeds for rollback safety.
		v, lrc, err := sp.Read(ctx, owner, p, 0, -1)
		if err != nil {
			t.Fatalf("legacy Space.Read after backfill: %v", err)
		}
		lgot, err := io.ReadAll(lrc)
		_ = lrc.Close()
		if err != nil || v.MediaType != "image/png" || !bytes.Equal(lgot, png) {
			t.Fatalf("legacy Space.Read = (%q, %q, %v)", lgot, v.MediaType, err)
		}

		// Delete via pure L0 removes the direct blob cleanly.
		if err := avatars.Delete(ctx, owner, avatarKey); err != nil {
			t.Fatalf("Delete: %v", err)
		}
		if _, _, err := avatars.Open(ctx, owner, avatarKey); !errors.Is(err, identityapp.ErrNotFound) {
			t.Fatalf("Open after Delete = %v, want ErrNotFound", err)
		}
	})
}
