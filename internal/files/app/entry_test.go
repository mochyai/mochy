package app_test

import (
	"errors"
	"io"
	"net/http"
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/files/domain"
)

func TestWriteEntry(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		v1 := f.mustWrite(mem, ".memory/notes.md", "one", "")
		if v1.Size != 3 || v1.Hash != domain.HashOf([]byte("one")) {
			t.Fatalf("view %+v", v1)
		}
		if _, err := f.write(mem, ".memory/notes.md", "two", ""); !errors.Is(err, domain.ErrVersionConflict) {
			t.Fatalf("stale write = %v, want ErrVersionConflict", err)
		}
		v2 := f.mustWrite(mem, ".memory/notes.md", "two", v1.Token)
		if obj, _, _ := f.object(mem.Owner, v1.ObjectID); obj.State() != domain.Released {
			t.Fatalf("old object %s", obj.State())
		}
		if _, ok := f.reclaim(v1.ObjectID, app.StageReleased); !ok {
			t.Fatal("no released reclaim for the replaced object")
		}
		if obj, ver, _ := f.object(mem.Owner, v2.ObjectID); obj.State() != domain.Bound || ver != 2 {
			t.Fatalf("new object %+v v%d", obj.Snapshot(), ver)
		}
	})
}

func TestWriteEntryRejects(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		tests := []struct {
			name    string
			a       domain.Actor
			p, data string
			want    error
		}{
			{"user on read-only prefix", user, ".memory/x", "x", domain.ErrProtectedPrefix},
			{"consumer on other prefix", mem, "skills/x", "x", domain.ErrNotFound},
			{"too large", user, "big", string(make([]byte, 33)), domain.ErrTooLarge},
		}
		for _, tt := range tests {
			if _, err := f.write(tt.a, tt.p, tt.data, ""); !errors.Is(err, tt.want) {
				t.Errorf("%s: err = %v, want %v", tt.name, err, tt.want)
			}
		}
		if n := f.blobCount(); n != 0 {
			t.Fatalf("rejected writes stored %d blobs", n)
		}
	})
}

// A failed bind leaves a pending row, its blob and its pending reclaim;
// a retried write starts a new object and succeeds.
func TestWriteEntryRetryAfterFailedBind(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		base := f.ctx
		f.ctx = f.fault.At(base, 2, errors.New("commit lost"), false, nil)
		if _, err := f.write(user, "a", "x", ""); err == nil {
			t.Fatal("injected failure not returned")
		}
		f.ctx = base
		var orphan domain.ObjectID
		for id := range f.pendingReclaimIDs() {
			orphan = id
		}
		if orphan == "" {
			t.Fatal("the failed bind left no pending reclaim")
		}
		if obj, _, ok := f.object(user.Owner, orphan); !ok || obj.State() != domain.Pending {
			t.Fatalf("orphan row %+v, %v", obj.Snapshot(), ok)
		}
		if v := f.mustWrite(user, "a", "x", ""); v.Token == domain.EntryToken(orphan) {
			t.Fatalf("retry reused the orphan %s", orphan)
		}
	})
}

func TestDeleteEntry(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		v := f.mustWrite(user, "a", "x", "")
		del := app.NewDeleteEntry(f.db, f.bind, f.clock, f.cfg)
		tests := []struct {
			name     string
			a        domain.Actor
			p        string
			expected domain.EntryToken
			want     error
		}{
			{"other owner", other, "a", v.Token, domain.ErrNotFound},
			{"stale token", user, "a", "old", domain.ErrVersionConflict},
			{"missing path", user, "b", "", domain.ErrNotFound},
			{"owner", user, "a", v.Token, nil},
			{"already deleted", user, "a", v.Token, domain.ErrNotFound},
		}
		for _, tt := range tests {
			if err := del.Do(f.ctx, tt.a, path(t, tt.p), tt.expected, nil); !errors.Is(err, tt.want) {
				t.Errorf("%s: err = %v, want %v", tt.name, err, tt.want)
			}
		}
		if obj, _, _ := f.object(user.Owner, v.ObjectID); obj.State() != domain.Released {
			t.Fatalf("deleted entry's object %s", obj.State())
		}
		if _, ok := f.reclaim(v.ObjectID, app.StageReleased); !ok {
			t.Fatal("no released reclaim after delete")
		}
		if _, ok := f.entry(user.Owner, path(t, "a")); ok {
			t.Fatal("entry row still there")
		}
	})
}

func TestReadEntryAndURL(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		f.mustWrite(user, "docs/report.txt", "0123456789", "")
		read := app.NewReadEntry(f.db, f.bind, f.blobs, f.cfg)
		v, rc, err := read.Do(f.ctx, user, path(t, "docs/report.txt"), 2, 3)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := io.ReadAll(rc)
		rc.Close()
		if string(got) != "234" || v.Size != 10 {
			t.Fatalf("read %q view %+v", got, v)
		}
		if _, _, err := read.Do(f.ctx, user, path(t, "docs/report.txt"), 8, 5); !errors.Is(err, app.ErrInvalidRange) {
			t.Fatalf("bad range = %v, want ErrInvalidRange", err)
		}
		s, _, err := app.NewEntryURL(f.db, f.bind, f.blobs, f.cfg).Do(f.ctx, user, path(t, "docs/report.txt"))
		if err != nil || s.Method != http.MethodGet {
			t.Fatalf("url = %+v, %v", s, err)
		}
		signs := f.blobs.signs()
		last := signs[len(signs)-1]
		if last.Filename != "report.txt" || last.TTL != testPolicy.SignGetTTL {
			t.Fatalf("sign opts %+v", last)
		}
	})
}

func TestListSpaceFiltersByAccess(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		f.mustWrite(user, "docs/a", "a", "")
		f.mustWrite(user, "top", "t", "")
		f.mustWrite(mem, ".memory/m", "m", "")
		f.mustWrite(user, "skills/s/SKILL.md", "s", "")
		list := app.NewListSpace(f.db, f.bind, f.cfg)
		paths := func(l app.Listing) (es, ds []string) {
			for _, e := range l.Entries {
				es = append(es, e.Path.String())
			}
			for _, d := range l.Dirs {
				ds = append(ds, d.String())
			}
			return es, ds
		}
		tests := []struct {
			name     string
			a        domain.Actor
			es, dirs []string
		}{
			{"user sees all", user, []string{".memory/m", "docs/a", "skills/s/SKILL.md", "top"}, []string{".memory", "docs", "skills"}},
			{"memory hides agent prefix", mem, []string{".memory/m", "docs/a", "top"}, []string{".memory", "docs"}},
			{"other owner sees nothing", other, nil, nil},
		}
		for _, tt := range tests {
			l, err := list.Do(f.ctx, tt.a, domain.Path{}, "", 0)
			if err != nil {
				t.Fatal(err)
			}
			es, ds := paths(l)
			if !slices.Equal(es, tt.es) || !slices.Equal(ds, tt.dirs) {
				t.Errorf("%s: entries %v dirs %v, want %v %v", tt.name, es, ds, tt.es, tt.dirs)
			}
		}
		if _, err := list.Do(f.ctx, mem, path(t, "skills"), "", 10); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("listing another consumer's prefix = %v, want ErrNotFound", err)
		}
	})
}
