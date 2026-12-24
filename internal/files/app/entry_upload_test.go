package app_test

import (
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/files/domain"
)

func TestCommitEntryUploadReplaces(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		first := f.uploadEntry("docs/a.txt", "v1")
		c1, err := f.commit(user, first, "")
		if err != nil || c1.Entry == nil || c1.Entry.ObjectID != first || c1.Entry.Token != domain.FormatEntryToken(first, 1) {
			t.Fatalf("first commit = %+v, %v", c1, err)
		}
		if obj, _, _ := f.object(user.Owner, first); obj.State() != domain.Bound {
			t.Fatalf("first state %s", obj.State())
		}

		second := f.uploadEntry("docs/a.txt", "v2")
		if _, err := f.commit(user, second, ""); !errors.Is(err, domain.ErrVersionConflict) {
			t.Fatalf("commit with stale token = %v, want ErrVersionConflict", err)
		}
		f.clock.advance(time10s)
		c2, err := f.commit(user, second, c1.Entry.Token)
		if err != nil || c2.Entry.ObjectID != second || c2.Entry.Token != domain.FormatEntryToken(second, 2) {
			t.Fatalf("replace = %+v, %v", c2, err)
		}
		if obj, _, _ := f.object(user.Owner, first); obj.State() != domain.Released {
			t.Fatalf("replaced object state %s", obj.State())
		}
		at, ok := f.reclaim(first, app.StageReleased)
		if !ok || !at.Equal(t0.Add(time10s+testPolicy.ReadGrace)) {
			t.Fatalf("released reclaim = %v, %v", at, ok)
		}

		// Retrying the successful commit returns the same entry, even with the
		// token the client sent the first time.
		again, err := f.commit(user, second, c1.Entry.Token)
		if err != nil || again.Entry.Token != c2.Entry.Token {
			t.Fatalf("retry = %+v, %v", again, err)
		}
	})
}

func TestCommitEntryContentMismatchIsCaughtByProvider(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		d := declOf("good")
		up, err := f.begin(user, domain.UseEntry, d, "a")
		if err != nil {
			t.Fatal(err)
		}
		if err := f.put(domain.ObjectKey(user.Owner, up.ID), []byte("evil"), putOpts(d)); err == nil {
			t.Fatal("provider accepted content that does not match the signed hash")
		}
		if _, err := f.commit(user, up.ID, ""); !errors.Is(err, domain.ErrObjectNotReady) {
			t.Fatalf("commit = %v, want ErrObjectNotReady", err)
		}
	})
}

func TestPlanUploadDedupesByContentHash(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		cur := f.mustWrite(user, "docs/same.txt", "same", "")
		f.mustWrite(user, "docs/old.txt", "old", "")
		items := []domain.ManifestItem{
			{Path: "docs/same.txt", Size: 4, Hash: domain.HashOf([]byte("same")), MediaType: "text/plain"},
			{Path: "docs/old.txt", Size: 3, Hash: domain.HashOf([]byte("new")), MediaType: "text/plain"},
			{Path: "docs/fresh.txt", Size: 4, Hash: domain.HashOf([]byte("same")), MediaType: "text/plain"},
			{Path: ".memory/m", Size: 1, Hash: domain.HashOf([]byte("m")), MediaType: "text/plain"},
			{Path: "bad//path", Size: 1, Hash: domain.HashOf([]byte("m")), MediaType: "text/plain"},
		}
		before := f.blobs.signCount()
		got, err := app.NewPlanUpload(f.db, f.bind, f.blobs, f.clock, f.cfg).Do(f.ctx, user, items)
		if err != nil {
			t.Fatal(err)
		}
		want := []domain.Verdict{domain.Unchanged, domain.Upload, domain.Upload, domain.Rejected, domain.Rejected}
		for i, w := range want {
			if got[i].Item.Verdict != w || (got[i].Upload != nil) != (w == domain.Upload) {
				t.Errorf("item %d: %+v, want %v", i, got[i], w)
			}
		}
		if got[0].Item.Current != cur.Token {
			t.Errorf("unchanged item token %q, want %q", got[0].Item.Current, cur.Token)
		}
		if n := f.blobs.signCount() - before; n != 2 {
			t.Fatalf("signed %d PUTs, want 2", n)
		}
		for _, i := range []int{1, 2} {
			obj, _, ok := f.object(user.Owner, got[i].Upload.ID)
			if !ok || obj.State() != domain.Pending || obj.Target().String() != items[i].Path {
				t.Errorf("item %d pending row %+v", i, obj.Snapshot())
			}
			if _, ok := f.reclaim(got[i].Upload.ID, app.StagePending); !ok {
				t.Errorf("item %d has no pending reclaim", i)
			}
		}
	})
}

func TestPlanUploadAllUnchangedWritesNothing(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		f.mustWrite(user, "a", "same", "")
		applies := f.applies
		got, err := app.NewPlanUpload(f.db, f.bind, f.blobs, f.clock, f.cfg).Do(f.ctx, user,
			[]domain.ManifestItem{{Path: "a", Size: 4, Hash: domain.HashOf([]byte("same")), MediaType: "text/plain"}})
		if err != nil || got[0].Item.Verdict != domain.Unchanged || f.applies != applies {
			t.Fatalf("plan = %+v, %v; applies %d -> %d", got, err, applies, f.applies)
		}
	})
}
