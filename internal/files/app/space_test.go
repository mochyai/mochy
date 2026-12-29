package app_test

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/store"
)

// A directory lists its folders by path, then its own files, the newest
// first; a folder made empty is listed, and one level only. A query
// searches every file below the directory by name, letter case ignored
// (old internal/api/cloud_space_handler.go listFiles).
func TestBrowseSpace(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		f.mustWrite(user, "old.txt", "a", "")
		f.clock.advance(time.Minute)
		f.mustWrite(user, "new.txt", "b", "")
		f.mustWrite(user, "docs/Report.md", "c", "")
		f.mustWrite(user, "docs/deep/report-2.md", "d", "")
		must(t, app.NewMakeFolder(f.db, f.bind, f.cfg).Do(f.ctx, user, path(t, "empty/inner")))
		if got, want := names(f.browse("", "")), []string{"docs/", "empty/", "new.txt", "old.txt"}; !slices.Equal(got, want) {
			t.Fatalf("root = %v, want %v", got, want)
		}
		if got, want := names(f.browse("docs", "")), []string{"docs/deep/", "docs/Report.md"}; !slices.Equal(got, want) {
			t.Fatalf("docs = %v, want %v", got, want)
		}
		if got, want := names(f.browse("empty", "")), []string{"empty/inner/"}; !slices.Equal(got, want) {
			t.Fatalf("empty = %v, want %v", got, want)
		}
		got := names(f.browse("", "REPORT"))
		slices.Sort(got)
		if want := []string{"docs/Report.md", "docs/deep/report-2.md"}; !slices.Equal(got, want) {
			t.Fatalf("search = %v, want %v", got, want)
		}
		if got := names(f.browse("docs/deep", "nothing")); len(got) != 0 {
			t.Fatalf("search miss = %v", got)
		}
		if b := f.browse("", ""); !b.Entries[0].Modified.After(b.Entries[1].Modified) {
			t.Fatalf("entries not newest first: %+v", b.Entries)
		}
	})
}

// Another owner's files never show, and a consumer's prefix is hidden
// from another consumer.
func TestBrowseSpaceIsolation(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		f.mustWrite(user, "mine.txt", "a", "")
		f.mustWrite(mem, ".memory/m.md", "m", "")
		b, err := app.NewBrowseSpace(f.db, f.bind, f.cfg).Do(f.ctx, other, domain.Path{}, "")
		if err != nil || len(b.Dirs)+len(b.Entries) != 0 {
			t.Fatalf("other owner sees %+v, %v", b, err)
		}
		agent := domain.Actor{Owner: user.Owner, Consumer: domain.ConsumerAgent}
		b, err = app.NewBrowseSpace(f.db, f.bind, f.cfg).Do(f.ctx, agent, domain.Path{}, "")
		if err != nil || slices.Contains(names(b), ".memory/") {
			t.Fatalf("agent sees %v, %v", names(b), err)
		}
	})
}

// Deleting a folder removes every file below it and the folders made
// there, releasing each object; a file named like the folder, and the
// folder's siblings, stay.
func TestDeleteTree(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		a := f.mustWrite(user, "proj/a.txt", "a", "")
		f.mustWrite(user, "proj/sub/b.txt", "b", "")
		f.mustWrite(user, "proj", "file beside", "")
		f.mustWrite(user, "proj2/keep.txt", "k", "")
		must(t, app.NewMakeFolder(f.db, f.bind, f.cfg).Do(f.ctx, user, path(t, "proj/empty")))
		must(t, app.NewDeleteTree(f.db, f.bind, f.clock, f.cfg).Do(f.ctx, user, path(t, "proj")))
		if got, want := names(f.browse("", "")), []string{"proj2/", "proj"}; !slices.Equal(got, want) {
			t.Fatalf("after delete = %v, want %v", got, want)
		}
		if obj, _, _ := f.object(user.Owner, a.ObjectID); obj.State() != domain.Released {
			t.Fatalf("deleted file's object is %s", obj.State())
		}
		if _, ok := f.reclaim(a.ObjectID, app.StageReleased); !ok {
			t.Fatal("deleted file's object has no reclaim")
		}
		if err := app.NewDeleteTree(f.db, f.bind, f.clock, f.cfg).Do(f.ctx, user, domain.Path{}); !errors.Is(err, domain.ErrInvalidPath) {
			t.Fatalf("deleting the root = %v", err)
		}
		if err := app.NewDeleteTree(f.db, f.bind, f.clock, f.cfg).Do(f.ctx, user, path(t, ".memory")); !errors.Is(err, domain.ErrProtectedPrefix) {
			t.Fatalf("deleting a read-only prefix = %v", err)
		}
	})
}

// PutEntry overwrites whatever the path holds, as the old cloud space's
// Put did, and keeps the MD5 the old upload plan compares.
func TestPutEntryOverwrites(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		put := app.NewPutEntry(f.db, f.bind, f.blobs, f.clock, f.cfg)
		for _, s := range []string{"one", "two"} {
			v, err := put.Do(f.ctx, app.WriteRequest{Actor: user, Path: path(t, "a.txt"), Data: []byte(s), MediaType: "text/plain"})
			if err != nil || v.MD5 != domain.MD5Of([]byte(s)) {
				t.Fatalf("put %q = %+v, %v", s, v, err)
			}
		}
		v, err := app.NewStatEntry(f.db, f.bind, f.cfg).Do(f.ctx, user, path(t, "a.txt"))
		if err != nil || v.Size != 3 || v.Hash != domain.HashOf([]byte("two")) {
			t.Fatalf("stat = %+v, %v", v, err)
		}
		if _, err := app.NewStatEntry(f.db, f.bind, f.cfg).Do(f.ctx, other, path(t, "a.txt")); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("other owner's stat = %v", err)
		}
	})
}

// The old upload plan: the same size and MD5 is unchanged, an entry whose
// MD5 is not known is uploaded again, a bad path is rejected, and every
// upload gets a grant that writes exactly its path (old
// internal/api/cloud_space_upload_plan.go).
func TestPlanServerUpload(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		f.mustWrite(user, "dir/same.txt", "same", "")
		g := f.grants()
		item := func(p, content string) domain.ManifestItem {
			return domain.ManifestItem{Path: p, Size: int64(len(content)), MD5: domain.MD5Of([]byte(content)), MediaType: "text/plain"}
		}
		plan, err := g.PlanServerUpload(f.ctx, user, []domain.ManifestItem{
			item("dir/same.txt", "same"), item("dir/same.txt", "diff"), item("dir/new.txt", "new"),
			item("../x", "x"), {Path: "nomd5.txt", Size: 1, MediaType: "text/plain"},
			item(".memory/m.md", "m"), item("big", strings.Repeat("x", 33)),
		})
		must(t, err)
		want := []domain.Verdict{domain.Unchanged, domain.Upload, domain.Upload, domain.Rejected, domain.Upload, domain.Rejected, domain.Rejected}
		for i, w := range want {
			if plan[i].Item.Verdict != w || (w == domain.Upload) != (plan[i].Grant != "") {
				t.Errorf("item %d (%s) = %+v, want %v", i, plan[i].Item.Path, plan[i], w)
			}
		}
		if _, err := g.Put(f.ctx, plan[2].Grant, "text/plain", strings.NewReader("new")); err != nil {
			t.Fatalf("put through grant: %v", err)
		}
		v, err := app.NewStatEntry(f.db, f.bind, f.cfg).Do(f.ctx, user, path(t, "dir/new.txt"))
		if err != nil || v.MD5 != domain.MD5Of([]byte("new")) {
			t.Fatalf("granted write = %+v, %v", v, err)
		}
		again, err := g.PlanServerUpload(f.ctx, user, []domain.ManifestItem{item("dir/new.txt", "new")})
		if err != nil || again[0].Item.Verdict != domain.Unchanged {
			t.Fatalf("replan = %+v, %v", again, err)
		}
		for _, n := range []int{0, domain.MaxPlanItems + 1} {
			if _, err := g.PlanServerUpload(f.ctx, user, make([]domain.ManifestItem, n)); !errors.Is(err, app.ErrPlanSize) {
				t.Errorf("plan of %d items = %v", n, err)
			}
		}
	})
}

// A grant binds its owner, path and media type and expires; a forged,
// tampered, expired or mistyped one writes nothing, nor does a body over
// the entry limit.
func TestPutGrant(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		g := f.grants()
		tok, err := g.Mint(user.Owner, path(t, "a.txt"), "text/plain")
		must(t, err)
		body, sig, _ := strings.Cut(tok, ".")
		forged, err := app.NewPutGrants([]byte("other"), time.Minute, f.db, f.bind, f.blobs, f.clock, f.cfg).Mint(user.Owner, path(t, "a.txt"), "text/plain")
		must(t, err)
		for name, c := range map[string]struct{ tok, mt, body string }{
			"forged":       {forged, "text/plain", "x"},
			"tampered":     {body + "x." + sig, "text/plain", "x"},
			"no signature": {body, "text/plain", "x"},
			"other type":   {tok, "image/png", "x"},
		} {
			if _, err := g.Put(f.ctx, c.tok, c.mt, strings.NewReader(c.body)); !errors.Is(err, app.ErrBadGrant) {
				t.Errorf("%s: %v, want ErrBadGrant", name, err)
			}
		}
		if _, err := g.Put(f.ctx, tok, "text/plain", strings.NewReader(strings.Repeat("x", 33))); !errors.Is(err, domain.ErrTooLarge) {
			t.Errorf("over the limit: %v", err)
		}
		f.clock.advance(11 * time.Minute)
		if _, err := g.Put(f.ctx, tok, "text/plain", strings.NewReader("x")); !errors.Is(err, app.ErrBadGrant) {
			t.Errorf("expired: %v", err)
		}
		if n := f.blobCount(); n != 0 {
			t.Fatalf("refused puts stored %d blobs", n)
		}
	})
}

// An upload through the server is the attachment its key names and the
// same bytes at that key's path of the space, over what was there.
func TestSpaceUpload(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		f.mustWrite(user, "images/uploaded/a.png", "old", "")
		sp := app.NewSpace(f.db, f.bind, f.blobs, f.clock, f.cfg, []byte("k"), time.Minute)
		png := "\x89PNG\r\n\x1a\n"
		m, err := sp.Upload(f.ctx, app.UploadRequest{Actor: user, Kind: app.UploadImage, Dir: "images/uploaded", Filename: "a.png",
			MediaType: "image/png", Data: []byte(png)})
		must(t, err)
		if m.Key != "u/u1/images/uploaded/a.png" || m.Use != domain.UseAttachment {
			t.Fatalf("attachment %+v", m)
		}
		v, err := sp.Stat(f.ctx, user.Owner, path(t, "images/uploaded/a.png"))
		if err != nil || v.Hash != domain.HashOf([]byte(png)) || v.MediaType != "image/png" {
			t.Fatalf("entry %+v, %v", v, err)
		}
	})
}

func TestSpacePresignWithoutSizeOrHash(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		sp := app.NewSpace(f.db, f.bind, f.blobs, f.clock, f.cfg, []byte("k"), 10*time.Minute)
		k := f.keys(false)
		upload := func(pre app.Presigned, payload string) {
			t.Helper()
			b := []byte(payload)
			must(t, f.put(blob.StagingKey(pre.Key), b, blob.PutOpts{Size: int64(len(b)), SHA256: summaryHashes(b), ContentType: pre.Signed.Headers.Get("Content-Type")}))
		}
		pre, err := k.PresignNamed(f.ctx, user.Owner, "images/uploaded", "dot.png", "image/png")
		must(t, err)
		signed := f.blobs.signs()[0]
		u, err := url.Parse(pre.Signed.URL)
		must(t, err)
		if pre.Key != "u/u1/images/uploaded/dot.png" || u.Query().Get("unmeasured") != "true" || !signed.Unmeasured {
			t.Fatalf("presign = %+v (url %s)", pre, pre.Signed.URL)
		}
		if ok, err := k.Allowed(f.ctx, user.Owner, pre.Key); err != nil || ok {
			t.Fatalf("Allowed before PUT = %v, %v", ok, err)
		}
		payload := "\x89PNG\r\n\x1a\nok"
		upload(pre, payload)
		for range 2 {
			data, mime, err := k.Read(f.ctx, user.Owner, pre.Key)
			if err != nil || string(data) != payload || mime != "image/png" {
				t.Fatalf("Read = %q, %s, %v", data, mime, err)
			}
		}
		v, err := sp.Stat(f.ctx, user.Owner, path(t, "images/uploaded/dot.png"))
		if err != nil || v.Hash != domain.HashOf([]byte(payload)) {
			t.Fatalf("space = %+v, %v", v, err)
		}
		// Once committed, using the attachment again must not overwrite later edits.
		_, err = sp.Put(f.ctx, user.Owner, path(t, "images/uploaded/dot.png"), []byte("edited"), "text/plain", nil)
		must(t, err)
		_, _, err = k.Read(f.ctx, user.Owner, pre.Key)
		must(t, err)
		v, err = sp.Stat(f.ctx, user.Owner, path(t, "images/uploaded/dot.png"))
		if err != nil || v.Hash != domain.HashOf([]byte("edited")) {
			t.Fatalf("later edit = %+v, %v", v, err)
		}
		next, err := k.PresignNamed(f.ctx, user.Owner, "images/uploaded", "dot.png", "")
		must(t, err)
		if next.Key == pre.Key {
			t.Fatal("presign reused a reserved key")
		}
		upload(next, "updated text")
		if data, mime, err := k.Read(f.ctx, user.Owner, next.Key); err != nil || string(data) != "updated text" || mime != "text/plain; charset=utf-8" {
			t.Fatalf("next = %q, %v", data, err)
		}
		if data, _, err := k.Read(f.ctx, user.Owner, pre.Key); err != nil || string(data) != payload {
			t.Fatalf("original = %q, %v", data, err)
		}
		// A replay can only replace staging bytes; the committed key stays frozen.
		staging := blob.StagingKey(pre.Key)
		must(t, f.blobs.Delete(f.ctx, staging))
		replayed := []byte("replayed")
		must(t, f.put(staging, replayed, blob.PutOpts{Size: int64(len(replayed)), SHA256: summaryHashes(replayed), ContentType: "text/plain"}))
		if data, _, err := k.Read(f.ctx, user.Owner, pre.Key); err != nil || string(data) != payload {
			t.Fatalf("replay changed committed attachment: %q, %v", data, err)
		}
		m, err := app.NewKeyAccess(f.db, f.bind).Do(f.ctx, user.Owner, pre.Key)
		must(t, err)
		f.clock.advance(40 * time.Minute)
		_, err = app.NewReclaimObject(f.db, f.bind, f.blobs, f.clock, f.cfg).Do(f.ctx, user.Owner, m.ID, app.StagePending)
		must(t, err)
		if f.has(blob.StagingKey(pre.Key)) || !f.has(pre.Key) {
			t.Fatal("reclaim must remove only the expired staging object")
		}
		large, err := k.PresignNamed(f.ctx, user.Owner, "", "large", "text/plain")
		must(t, err)
		upload(large, strings.Repeat("x", 65))
		if _, _, err := k.Read(f.ctx, user.Owner, large.Key); !errors.Is(err, domain.ErrTooLarge) {
			t.Fatalf("oversized first use = %v", err)
		}
	})
}

// PutExpected writes conditionally on the entry token without retry-overwrite:
// empty expected creates only if absent, a matching token advances the entry,
// and any mismatch fails with ErrVersionConflict leaving the current bytes intact.
func TestSpacePutExpected(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		sp := app.NewSpace(f.db, f.bind, f.blobs, f.clock, f.cfg, []byte("secret"), time.Minute)
		p := path(t, "notes/a.md")

		v1, err := sp.PutExpected(f.ctx, user.Owner, p, []byte("one"), "text/markdown", "", nil)
		must(t, err)
		if v1.Token == "" || v1.Hash != domain.HashOf([]byte("one")) {
			t.Fatalf("create view = %+v", v1)
		}

		// Creating again with empty expected token conflicts instead of overwriting.
		if _, err := sp.PutExpected(f.ctx, user.Owner, p, []byte("dup"), "text/markdown", "", nil); !errors.Is(err, domain.ErrVersionConflict) {
			t.Fatalf("duplicate create = %v, want ErrVersionConflict", err)
		}

		// Updating with matching token succeeds and mints a new token.
		v2, err := sp.PutExpected(f.ctx, user.Owner, p, []byte("two"), "text/markdown", v1.Token, nil)
		must(t, err)
		if v2.Token == "" || v2.Token == v1.Token || v2.Hash != domain.HashOf([]byte("two")) {
			t.Fatalf("update view = %+v (prev %q)", v2, v1.Token)
		}

		// Reusing the stale token fails with ErrVersionConflict and leaves v2 intact.
		if _, err := sp.PutExpected(f.ctx, user.Owner, p, []byte("stale"), "text/markdown", v1.Token, nil); !errors.Is(err, domain.ErrVersionConflict) {
			t.Fatalf("stale update = %v, want ErrVersionConflict", err)
		}
		cur, err := sp.Stat(f.ctx, user.Owner, p)
		must(t, err)
		if cur.Token != v2.Token || cur.Hash != domain.HashOf([]byte("two")) {
			t.Fatalf("current view = %+v, want %+v", cur, v2)
		}

		// Protected prefixes are still enforced.
		if _, err := sp.PutExpected(f.ctx, user.Owner, path(t, ".memory/x.md"), []byte("x"), "text/markdown", "", nil); !errors.Is(err, domain.ErrProtectedPrefix) {
			t.Fatalf("protected prefix = %v, want ErrProtectedPrefix", err)
		}
	})
}

func TestDeleteImpactDriftCheckedWithoutForce(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		sp := app.NewSpace(f.db, f.bind, f.blobs, f.clock, f.cfg, []byte("secret"), time.Minute)

		// 1. 0-ref file edited after DeleteImpact: stale impact_token with force=false returns Drifted conflict.
		filePath := path(t, "docs/drift.txt")
		v1 := f.mustWrite(user, "docs/drift.txt", "v1", "")
		imp1, err := sp.DeleteImpact(f.ctx, user.Owner, filePath, false)
		must(t, err)
		if imp1.TotalRefs != 0 || imp1.ImpactToken == "" {
			t.Fatalf("file impact = %+v", imp1)
		}
		f.mustWrite(user, "docs/drift.txt", "v2", v1.Token)
		var ce *domain.DeleteConflictError
		err = sp.DeleteEntryWithImpact(f.ctx, user.Owner, filePath, "", false, imp1.ImpactToken, nil)
		if !errors.As(err, &ce) || !ce.Drifted {
			t.Fatalf("stale file delete (force=false) = %v, want Drifted DeleteConflictError", err)
		}
		// Fresh token succeeds with force=false.
		imp2, err := sp.DeleteImpact(f.ctx, user.Owner, filePath, false)
		must(t, err)
		if err := sp.DeleteEntryWithImpact(f.ctx, user.Owner, filePath, "", false, imp2.ImpactToken, nil); err != nil {
			t.Fatalf("fresh file delete (force=false): %v", err)
		}

		// 2. 0-ref folder with new file uploaded after DeleteImpact: stale impact_token with force=false returns Drifted conflict.
		dirPath := path(t, "folder-drift")
		f.mustWrite(user, "folder-drift/a.txt", "a", "")
		dirImp1, err := sp.DeleteImpact(f.ctx, user.Owner, dirPath, true)
		must(t, err)
		if dirImp1.TotalRefs != 0 || dirImp1.ImpactToken == "" {
			t.Fatalf("folder impact = %+v", dirImp1)
		}
		f.mustWrite(user, "folder-drift/b.txt", "b", "")
		ce = nil
		_, err = sp.DeleteTreeWithImpact(f.ctx, user.Owner, dirPath, false, dirImp1.ImpactToken, nil)
		if !errors.As(err, &ce) || !ce.Drifted {
			t.Fatalf("stale folder delete (force=false) = %v, want Drifted DeleteConflictError", err)
		}
		// Fresh token succeeds with force=false.
		dirImp2, err := sp.DeleteImpact(f.ctx, user.Owner, dirPath, true)
		must(t, err)
		if n, err := sp.DeleteTreeWithImpact(f.ctx, user.Owner, dirPath, false, dirImp2.ImpactToken, nil); err != nil || n != 2 {
			t.Fatalf("fresh folder delete = (%d, %v), want (2, nil)", n, err)
		}

		// 3. Unguarded delete (empty impact_token, force=false) still works when TotalRefs == 0.
		unguarded := path(t, "docs/unguarded.txt")
		f.mustWrite(user, "docs/unguarded.txt", "ok", "")
		if err := sp.DeleteEntryWithImpact(f.ctx, user.Owner, unguarded, "", false, "", nil); err != nil {
			t.Fatalf("unguarded 0-ref delete: %v", err)
		}
	})
}

func TestForceDeleteReleasesHistoricalEditedObjects(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		sp := app.NewSpace(f.db, f.bind, f.blobs, f.clock, f.cfg, []byte("secret"), time.Minute)
		refs := sp.Refs()

		// 1. Single file: v1 referenced in conversation -> edited to v2 -> force-deleted releases BOTH O1 and O2.
		pFile := path(t, "docs/edited.txt")
		v1 := f.mustWrite(user, "docs/edited.txt", "old", "")
		must(t, f.db.InTx(f.ctx, func(ctx context.Context, tx store.Tx) error {
			_, err := refs.BindConversationUploadsInTx(ctx, tx, app.BindUploadsRequest{
				Owner:    user.Owner,
				TreeID:   "t-ed",
				BranchID: "b-ed",
				Items: []app.UploadBindItem{{
					ObjectID:  v1.ObjectID,
					Key:       domain.ObjectKey(user.Owner, v1.ObjectID),
					FileID:    v1.FileID,
					Name:      "edited.txt",
					MediaType: "text/plain",
					NodeID:    "n-ed-1",
					PartIndex: 0,
				}},
			})
			return err
		}))
		v2 := f.mustWrite(user, "docs/edited.txt", "new", v1.Token)
		if obj1, _, _ := f.object(user.Owner, v1.ObjectID); !obj1.Live() {
			t.Fatalf("O1 should stay live while referenced: %s", obj1.State())
		}
		imp, err := sp.DeleteImpact(f.ctx, user.Owner, pFile, false)
		must(t, err)
		must(t, sp.DeleteEntryWithImpact(f.ctx, user.Owner, pFile, "", true, imp.ImpactToken, nil))
		for label, oid := range map[string]domain.ObjectID{"O1": v1.ObjectID, "O2": v2.ObjectID} {
			if obj, _, _ := f.object(user.Owner, oid); obj.State() != domain.Released {
				t.Fatalf("file force delete: %s state = %s, want Released", label, obj.State())
			}
			if _, ok := f.reclaim(oid, app.StageReleased); !ok {
				t.Fatalf("file force delete: %s missing StageReleased reclaim", label)
			}
		}

		// 2. Folder: file inside folder edited after ref -> folder force-delete releases BOTH O1 and O2.
		dirPath := path(t, "proj-hist")
		fv1 := f.mustWrite(user, "proj-hist/item.txt", "old", "")
		must(t, f.db.InTx(f.ctx, func(ctx context.Context, tx store.Tx) error {
			_, err := refs.BindConversationUploadsInTx(ctx, tx, app.BindUploadsRequest{
				Owner:    user.Owner,
				TreeID:   "t-ed-dir",
				BranchID: "b-ed-dir",
				Items: []app.UploadBindItem{{
					ObjectID:  fv1.ObjectID,
					Key:       domain.ObjectKey(user.Owner, fv1.ObjectID),
					FileID:    fv1.FileID,
					Name:      "item.txt",
					MediaType: "text/plain",
					NodeID:    "n-ed-dir-1",
					PartIndex: 0,
				}},
			})
			return err
		}))
		fv2 := f.mustWrite(user, "proj-hist/item.txt", "new", fv1.Token)
		dirImp, err := sp.DeleteImpact(f.ctx, user.Owner, dirPath, true)
		must(t, err)
		if _, err := sp.DeleteTreeWithImpact(f.ctx, user.Owner, dirPath, true, dirImp.ImpactToken, nil); err != nil {
			t.Fatalf("DeleteTreeWithImpact: %v", err)
		}
		for label, oid := range map[string]domain.ObjectID{"folder O1": fv1.ObjectID, "folder O2": fv2.ObjectID} {
			if obj, _, _ := f.object(user.Owner, oid); obj.State() != domain.Released {
				t.Fatalf("folder force delete: %s state = %s, want Released", label, obj.State())
			}
			if _, ok := f.reclaim(oid, app.StageReleased); !ok {
				t.Fatalf("folder force delete: %s missing StageReleased reclaim", label)
			}
		}
	})
}
