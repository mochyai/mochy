package app_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/store"
)

// directTestBlobs wraps testBlobs to advertise PublicURLReachable == true and
// record SignOpts passed to SignedURL.
type directTestBlobs struct {
	*testBlobs
	lastOpts []blob.SignOpts
}

func (d *directTestBlobs) Capabilities() blob.Caps {
	return blob.Caps{PublicURLReachable: true}
}

func (d *directTestBlobs) SignedURL(ctx context.Context, key string, o blob.SignOpts) (blob.Signed, error) {
	d.lastOpts = append(d.lastOpts, o)
	sg, err := d.testBlobs.SignedURL(ctx, key, o)
	if err != nil {
		return blob.Signed{}, err
	}
	sg.URL = "https://storage.example.test/" + key
	return sg, nil
}

func TestDirectPlanAndCommitEntryUploads(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		dbBlobs := &directTestBlobs{testBlobs: f.blobs}
		sp := app.NewSpace(f.db, f.bind, dbBlobs, f.clock, f.cfg, []byte("k"), time.Minute)
		if !sp.PublicURLReachable() {
			t.Fatal("PublicURLReachable = false, want true")
		}

		// Local non-reachable blob store reports PublicURLReachable == false.
		localSp := app.NewSpace(f.db, f.bind, f.blobs, f.clock, f.cfg, []byte("k"), time.Minute)
		if localSp.PublicURLReachable() {
			t.Fatal("local PublicURLReachable = true, want false")
		}

		// Initial upload via direct PlanServerUpload with SHA-256.
		body1 := []byte("v1 content")
		body2 := []byte("v2 content")
		items := []domain.ManifestItem{
			{Path: "docs/a.txt", Size: int64(len(body1)), Hash: domain.HashOf(body1), MediaType: "text/plain"},
			{Path: "docs/b.txt", Size: int64(len(body2)), Hash: domain.HashOf(body2), MediaType: "text/plain"},
			{Path: "docs/md5only.txt", Size: 3, MD5: domain.MD5Of([]byte("abc")), MediaType: "text/plain"},
			{Path: ".memory/a.md", Size: 3, Hash: domain.HashOf([]byte("abc")), MediaType: "text/markdown"},
		}
		plans, err := sp.PlanServerUpload(f.ctx, user.Owner, items)
		must(t, err)
		if plans[0].Upload == nil || plans[0].Grant != "" || !strings.HasPrefix(plans[0].Upload.Signed.URL, "https://") {
			t.Fatalf("plan[0] = %+v, want direct upload", plans[0])
		}
		if plans[1].Upload == nil || plans[1].Grant != "" {
			t.Fatalf("plan[1] = %+v, want direct upload", plans[1])
		}
		if plans[2].Upload != nil || plans[2].Grant == "" {
			t.Fatalf("plan[2] (md5 only) = %+v, want legacy grant", plans[2])
		}
		if plans[3].Item.Verdict != domain.Rejected {
			t.Fatalf("plan[3] (protected prefix) = %+v, want Rejected", plans[3])
		}

		// Simulate client direct PUTs into blob store at each pending object key.
		k1 := strings.TrimPrefix(plans[0].Upload.Signed.URL, "https://storage.example.test/")
		k2 := strings.TrimPrefix(plans[1].Upload.Signed.URL, "https://storage.example.test/")
		if _, err := f.blobs.Put(f.ctx, k1, bytes.NewReader(body1), blob.PutOpts{Size: int64(len(body1)), SHA256: sha256.Sum256(body1), ContentType: "text/plain"}); err != nil {
			t.Fatal(err)
		}
		if _, err := f.blobs.Put(f.ctx, k2, bytes.NewReader(body2), blob.PutOpts{Size: int64(len(body2)), SHA256: sha256.Sum256(body2), ContentType: "text/plain"}); err != nil {
			t.Fatal(err)
		}

		views, err := sp.CommitEntryUploads(f.ctx, user.Owner, []domain.ObjectID{plans[0].Upload.ID, plans[1].Upload.ID})
		must(t, err)
		if len(views) != 2 || views[0].Path.String() != "docs/a.txt" || views[1].Path.String() != "docs/b.txt" {
			t.Fatalf("committed views = %+v", views)
		}
		origFileID := views[0].FileID

		// Overwrite docs/a.txt via PlanServerUpload + CommitEntryUploads preserves FileID and bumps Version.
		body1v2 := []byte("v1 updated content")
		plans2, err := sp.PlanServerUpload(f.ctx, user.Owner, []domain.ManifestItem{
			{Path: "docs/a.txt", Size: int64(len(body1v2)), Hash: domain.HashOf(body1v2), MediaType: "text/plain"},
		})
		must(t, err)
		if plans2[0].Upload == nil {
			t.Fatalf("overwrite plan = %+v, want direct upload", plans2[0])
		}
		k3 := strings.TrimPrefix(plans2[0].Upload.Signed.URL, "https://storage.example.test/")
		if _, err := f.blobs.Put(f.ctx, k3, bytes.NewReader(body1v2), blob.PutOpts{Size: int64(len(body1v2)), SHA256: sha256.Sum256(body1v2), ContentType: "text/plain"}); err != nil {
			t.Fatal(err)
		}

		committed2, err := sp.CommitEntryUploads(f.ctx, user.Owner, []domain.ObjectID{plans2[0].Upload.ID})
		must(t, err)
		if len(committed2) != 1 || committed2[0].FileID != origFileID || committed2[0].Version != views[0].Version+1 {
			t.Fatalf("overwrite view = %+v, want fileID=%s version=%d", committed2[0], origFileID, views[0].Version+1)
		}

		// Re-planning with same SHA-256 reports Unchanged.
		replan, err := sp.PlanServerUpload(f.ctx, user.Owner, []domain.ManifestItem{
			{Path: "docs/a.txt", Size: int64(len(body1v2)), Hash: domain.HashOf(body1v2), MediaType: "text/plain"},
		})
		must(t, err)
		if replan[0].Item.Verdict != domain.Unchanged {
			t.Fatalf("replan verdict = %v, want Unchanged", replan[0].Item.Verdict)
		}

		// URL forces Attachment: true with Filename set.
		dbBlobs.lastOpts = nil
		if _, _, err := sp.URL(f.ctx, user.Owner, path(t, "docs/a.txt")); err != nil {
			t.Fatal(err)
		}
		if len(dbBlobs.lastOpts) != 1 || !dbBlobs.lastOpts[0].Attachment || dbBlobs.lastOpts[0].Filename != "a.txt" {
			t.Fatalf("URL sign opts = %+v, want Attachment=true Filename=a.txt", dbBlobs.lastOpts)
		}
		if dbBlobs.lastOpts[0].Method != http.MethodGet {
			t.Fatalf("URL method = %q, want GET", dbBlobs.lastOpts[0].Method)
		}
	})
}

func TestPutStreamUniqueRootSubdirAndCheck(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		sp := app.NewSpace(f.db, f.bind, f.blobs, f.clock, f.cfg, []byte("k"), time.Minute)

		// Root directory collision sequence: note.txt, note (1).txt, note (2).txt.
		for _, want := range []string{"note.txt", "note (1).txt", "note (2).txt"} {
			v, err := sp.PutStreamUnique(f.ctx, user.Owner, domain.Path{}, "note.txt", bytes.NewReader([]byte(want)), "text/plain", nil)
			must(t, err)
			if v.Path.String() != want {
				t.Fatalf("root PutStreamUnique path = %q, want %q", v.Path, want)
			}
		}

		// Subdirectory extensionless filename: docs/README, docs/README (1).
		dir := path(t, "docs")
		for _, want := range []string{"docs/README", "docs/README (1)"} {
			v, err := sp.PutStreamUnique(f.ctx, user.Owner, dir, "README", bytes.NewReader([]byte(want)), "text/plain", nil)
			must(t, err)
			if v.Path.String() != want {
				t.Fatalf("subdir PutStreamUnique path = %q, want %q", v.Path, want)
			}
		}

		// Check failure prevents publication and leaves next slot unoccupied.
		sentinel := errors.New("reject publish")
		_, err := sp.PutStreamUnique(f.ctx, user.Owner, dir, "README", bytes.NewReader([]byte("blocked")), "text/plain",
			func(context.Context, store.Tx) error { return sentinel })
		if !errors.Is(err, sentinel) {
			t.Fatalf("check error = %v, want %v", err, sentinel)
		}
		v, err := sp.PutStreamUnique(f.ctx, user.Owner, dir, "README", bytes.NewReader([]byte("ok")), "text/plain", nil)
		must(t, err)
		if v.Path.String() != "docs/README (2)" {
			t.Fatalf("post-reject path = %q, want %q", v.Path, "docs/README (2)")
		}
	})
}
