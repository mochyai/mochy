package app_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/blob/localfs"
	"github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/store"
)

// Old file_handler.go:283: the key is u/<owner>/<path>/<filename>, built
// by UserScopedS3KeyWithPath (s15 golden: "u/pixel.png" without auth).
func TestUploadKeyFromPathAndName(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ dir, name, want string }{
		{"", "pixel.png", "u/u1/pixel.png"},
		{"docs/reports", "q 1.pdf", "u/u1/docs/reports/q_1.pdf"},
		{"../..", "../../etc/passwd", "u/u1/passwd"},
	} {
		t.Run(tt.dir+"/"+tt.name, func(t *testing.T) {
			runStore(t, func(t *testing.T, f *fx) {
				m, err := f.uploadIn(user, tt.dir, tt.name, []byte("x"))
				if err != nil {
					t.Fatalf("%s/%s: %v", tt.dir, tt.name, err)
				}
				if m.Key != tt.want || !f.has(tt.want) {
					t.Errorf("%q/%q: key %q (stored %v), want %q", tt.dir, tt.name, m.Key, f.has(tt.want), tt.want)
				}
				if obj, _, _ := f.object(user.Owner, m.ID); obj.State() != domain.Committed {
					t.Errorf("%q: state %s, want committed", tt.want, obj.State())
				}
				if _, ok := f.reclaim(m.ID, app.StagePending); !ok {
					t.Errorf("%q: no pending reclaim item enqueued with the row", tt.want)
				}
				f.clock.advance(pendingTTL + testPolicy.UploadGrace)
				if _, err := f.reclaimRun("u1", m.ID, app.StagePending); err != nil || !f.has(tt.want) {
					t.Errorf("%q: pending reclaim of a committed upload = %v, blob kept %v", tt.want, err, f.has(tt.want))
				}
			})
		})
	}
}

// The old store overwrote a name. Blobs here are create-only, so the same
// bytes are the same attachment, and other bytes under a taken name keep
// the file name under their own ID; the earlier attachment stays intact.
func TestUploadSameName(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		a, err := f.uploadIn(user, "", "a.txt", []byte("one"))
		if err != nil {
			t.Fatal(err)
		}
		again, err := f.uploadIn(user, "", "a.txt", []byte("one"))
		if err != nil || again != a {
			t.Fatalf("same bytes = %+v, %v; want %+v", again, err, a)
		}
		b, err := f.uploadIn(user, "", "a.txt", []byte("two"))
		if err != nil {
			t.Fatal(err)
		}
		if want := "u/u1/" + string(b.ID) + "/a.txt"; b.Key != want || b.Name != "a.txt" {
			t.Fatalf("other bytes: key %q name %q, want %q", b.Key, b.Name, want)
		}
		read := app.NewReadBytes(f.db, f.bind, f.blobs, f.cfg)
		for _, m := range []struct {
			key, want string
		}{{a.Key, "one"}, {b.Key, "two"}} {
			data, _, err := read.Do(f.ctx, user.Owner, m.key, app.MaxInlineBytes)
			if err != nil || string(data) != m.want {
				t.Errorf("read %q = %q, %v; want %q", m.key, data, err, m.want)
			}
		}
	})
}

// Platform row 11 for named keys: the owner's own named attachment passes
// as recorded, an own key without a record as it is (the old prefix rule),
// and another owner's is refused.
func TestKeyAccessNamed(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		mine, err := f.uploadIn(user, "d", "a.txt", []byte("a"))
		if err != nil {
			t.Fatal(err)
		}
		theirs, err := f.uploadIn(domain.Actor{Owner: "u10"}, "d", "a.txt", []byte("a"))
		if err != nil {
			t.Fatal(err)
		}
		// The old client uploads chat images with path images/uploaded, so a
		// named key can look like an ID key (a.png reads as ID "a").
		idShaped, err := f.uploadIn(user, "images/uploaded", "a.png", []byte("p"))
		if err != nil {
			t.Fatal(err)
		}
		access := app.NewKeyAccess(f.db, f.bind)
		for _, m := range []app.ObjectMeta{mine, idShaped} {
			if got, err := access.Do(f.ctx, user.Owner, m.Key); err != nil || got != m {
				t.Fatalf("own named key %q = %+v, %v; want %+v", m.Key, got, err, m)
			}
		}
		for _, key := range []string{"u/u1/d/none.txt", strings.Replace(mine.Key, "u/u1/", "u/u1/x/", 1)} {
			if got, err := access.Do(f.ctx, user.Owner, key); err != nil || got != (app.ObjectMeta{Key: key}) {
				t.Errorf("unrecorded own key %q = %+v, %v; want the key alone", key, got, err)
			}
		}
		if _, err := access.Do(f.ctx, user.Owner, theirs.Key); !errors.Is(err, domain.ErrForbiddenKey) || err.Error() != domain.ErrForbiddenKey.Error() {
			t.Errorf("foreign key %q: err = %v, want bare ErrForbiddenKey", theirs.Key, err)
		}
	})
}

// D-files-19: the Pending row lands before the blob, so a crash between
// them leaves a row that a retry completes or the pending reclaim removes.
func TestUploadNamedAfterCrash(t *testing.T) {
	t.Parallel()
	// crash commits the pending row and its reclaim the way UploadAttachment
	// does, then stops before the blob write.
	crash := func(f *fx, data string) domain.Object {
		f.t.Helper()
		d := domain.Declared{Size: int64(len(data)), Hash: domain.HashOf([]byte(data)), MediaType: "text/plain"}
		o, err := domain.NewNamedAttachment(user.Owner, "", "a.txt", d, f.clock.Now(), f.lim)
		if err != nil {
			f.t.Fatal(err)
		}
		ch := app.Changes{
			Objects: []app.ObjectWrite{{Obj: o}},
			Reclaim: []app.ReclaimAt{{Owner: o.Owner(), ID: o.ID(), Stage: app.StagePending,
				At: o.ExpiresAt().Add(testPolicy.UploadGrace)}},
		}
		if err := f.db.InTx(f.ctx, func(ctx context.Context, tx store.Tx) error { return f.bind.Bind(ctx, tx).Apply(ch) }); err != nil {
			f.t.Fatal(err)
		}
		return o
	}
	t.Run("same bytes complete the row", func(t *testing.T) {
		runStore(t, func(t *testing.T, f *fx) {
			o := crash(f, "one")
			m, err := f.uploadIn(user, "", "a.txt", []byte("one"))
			if err != nil || m.ID != o.ID() || m.Key != "u/u1/a.txt" {
				t.Fatalf("retry = %+v, %v; want the crashed row %s", m, err, o.ID())
			}
			if obj, _, _ := f.object(user.Owner, m.ID); obj.State() != domain.Committed {
				t.Errorf("state %s, want committed", obj.State())
			}
		})
	})
	t.Run("other bytes step aside", func(t *testing.T) {
		runStore(t, func(t *testing.T, f *fx) {
			o := crash(f, "one")
			m, err := f.uploadIn(user, "", "a.txt", []byte("two"))
			if err != nil || m.Key != "u/u1/"+string(m.ID)+"/a.txt" {
				t.Fatalf("retry = %+v, %v; want a stepped-aside key", m, err)
			}
			if _, ok := f.reclaim(o.ID(), app.StagePending); !ok {
				t.Error("the crashed row lost its pending reclaim")
			}
		})
	})
	t.Run("abandoned row is reclaimed", func(t *testing.T) {
		runStore(t, func(t *testing.T, f *fx) {
			o := crash(f, "one")
			if err := f.put(o.Key(), []byte("one"), putOpts(o.Declared())); err != nil {
				t.Fatal(err)
			}
			f.clock.advance(pendingTTL + testPolicy.UploadGrace)
			if _, err := f.reclaimRun("u1", o.ID(), app.StagePending); err != nil {
				t.Fatal(err)
			}
			if _, _, ok := f.object(user.Owner, o.ID()); ok || f.has(o.Key()) {
				t.Fatal("row or blob survived reclaim")
			}
		})
	})
}

func TestUploadLongFilenameOnLocalFS(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		b, err := localfs.New(localfs.Config{Root: t.TempDir(), BaseURL: "/blob"})
		if err != nil {
			t.Fatal(err)
		}
		defer b.Close()

		k := app.NewKeys(f.db, f.bind, b, false, f.clock, f.cfg)
		sp := app.NewSpace(f.db, f.bind, b, f.clock, f.cfg, []byte("secret"), 10*time.Minute)
		longName := strings.Repeat("a", 81) + ".txt"

		m1, err := sp.Upload(f.ctx, app.UploadRequest{
			Actor: user, Kind: app.UploadFile, Dir: "files", Filename: longName, MediaType: "text/plain", Data: []byte("first"),
		})
		if err != nil {
			t.Fatalf("upload 85-byte filename: %v", err)
		}
		if m1.Name != longName {
			t.Fatalf("meta Name = %q, want full %q", m1.Name, longName)
		}
		if got, _, err := k.Read(f.ctx, user.Owner, m1.Key); err != nil || string(got) != "first" {
			t.Fatalf("Read(%q) = %q, %v; want first", m1.Key, got, err)
		}
		if v, err := sp.Stat(f.ctx, user.Owner, path(t, "files/"+longName)); err != nil || v.Size != 5 {
			t.Fatalf("space Stat(%q) = %+v, %v", "files/"+longName, v, err)
		}

		// Uploading different bytes under the same long filename steps aside while
		// still satisfying localfs segment limits.
		m2, err := k.Upload(f.ctx, app.UploadRequest{
			Actor: user, Kind: app.UploadFile, Dir: "files", Filename: longName, MediaType: "text/plain", Data: []byte("second"),
		})
		if err != nil {
			t.Fatalf("step-aside upload 85-byte filename: %v", err)
		}
		if m2.Key == m1.Key || m2.Name != longName {
			t.Fatalf("step-aside meta = %+v, first key %q", m2, m1.Key)
		}
		if got2, _, err := k.Read(f.ctx, user.Owner, m2.Key); err != nil || string(got2) != "second" {
			t.Fatalf("stepped-aside Read(%q) = %q, %v; want second", m2.Key, got2, err)
		}
	})
}
