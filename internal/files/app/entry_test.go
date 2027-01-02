package app_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/store"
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
		if last.Filename != "report.txt" || last.TTL != testPolicy.SignGetTTL || last.ContentType != "text/plain" {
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

func TestDeepDirUniqueFilenamesAndSessionFolderFallback(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		sp := app.NewSpace(f.db, f.bind, f.blobs, f.clock, f.cfg, []byte("secret"), time.Minute)
		refs := sp.Refs()
		k := f.keys(false)

		// 1. 900B Chinese dir + 40-char Chinese .txt with PutStreamUnique collisions.
		seg := strings.Repeat("目", 75) // 225B
		deepDir := path(t, strings.Join([]string{seg, seg, seg, seg}, "/"))
		name40 := strings.Repeat("文", 40) + ".txt"
		seen := map[domain.Path]bool{}
		for i := range 3 {
			ev, err := sp.PutStreamUnique(f.ctx, user.Owner, deepDir, name40, bytes.NewReader([]byte("ok")), "text/plain", nil)
			if err != nil {
				t.Fatalf("PutStreamUnique %d: %v", i, err)
			}
			if len(ev.Path.String()) > domain.MaxPathLen || !utf8.ValidString(ev.Path.String()) || !strings.HasSuffix(ev.Path.String(), ".txt") {
				t.Fatalf("PutStreamUnique %d path = %q (len=%d)", i, ev.Path, len(ev.Path.String()))
			}
			if seen[ev.Path] {
				t.Fatalf("PutStreamUnique %d collided on %q", i, ev.Path)
			}
			seen[ev.Path] = true
		}

		// 2. BindConversationUploadsInTx into a 900B user-moved session folder handles 40-char Chinese collisions.
		must(t, f.db.InTx(f.ctx, func(ctx context.Context, tx store.Tx) error {
			return f.bind.Bind(ctx, tx).UpsertSessionFolder(domain.SessionFolder{
				Owner:      user.Owner,
				TreeID:     "tree-deep",
				FolderPath: deepDir,
				UserMoved:  true,
				CreatedAt:  t0,
			})
		}))
		var boundDeep []domain.Path
		for i := range 2 {
			draft, err := k.UploadDraft(f.ctx, app.UploadRequest{
				Actor: user, Kind: app.UploadFile, Filename: name40, MediaType: "text/plain", Data: []byte("hi"),
			}, "deep-draft-"+string(rune('a'+i)))
			if err != nil {
				t.Fatal(err)
			}
			var got []app.BoundUpload
			must(t, f.db.InTx(f.ctx, func(ctx context.Context, tx store.Tx) error {
				var err error
				got, err = refs.BindConversationUploadsInTx(ctx, tx, app.BindUploadsRequest{
					Owner:    user.Owner,
					TreeID:   "tree-deep",
					BranchID: "b-deep",
					Items: []app.UploadBindItem{{
						ObjectID:  draft.ID,
						Key:       draft.Key,
						Name:      name40,
						MediaType: "text/plain",
						NodeID:    "n-deep",
						PartIndex: i,
					}},
				})
				return err
			}))
			if len(got) != 1 || !got[0].Path.Within(deepDir) || len(got[0].Path.String()) > domain.MaxPathLen {
				t.Fatalf("bind %d = %+v", i, got)
			}
			boundDeep = append(boundDeep, got[0].Path)
		}
		if boundDeep[0] == boundDeep[1] {
			t.Fatalf("deep BindConversationUploadsInTx collided: %v", boundDeep)
		}

		// 3. >990B user-moved session folder falls back cleanly to a fresh Uploads/<uuid> folder.
		tooDeepDir := path(t, strings.TrimSuffix(strings.Repeat(strings.Repeat("a", 248)+"/", 4), "/")) // 995B (1024-995-1 = 28 < 48)
		must(t, f.db.InTx(f.ctx, func(ctx context.Context, tx store.Tx) error {
			return f.bind.Bind(ctx, tx).UpsertSessionFolder(domain.SessionFolder{
				Owner:      user.Owner,
				TreeID:     "tree-too-deep",
				FolderPath: tooDeepDir,
				UserMoved:  true,
				CreatedAt:  t0,
			})
		}))
		draftFallback, err := k.UploadDraft(f.ctx, app.UploadRequest{
			Actor: user, Kind: app.UploadFile, Filename: "note.txt", MediaType: "text/plain", Data: []byte("hi"),
		}, "too-deep-draft")
		if err != nil {
			t.Fatal(err)
		}
		var boundFallback []app.BoundUpload
		must(t, f.db.InTx(f.ctx, func(ctx context.Context, tx store.Tx) error {
			var err error
			boundFallback, err = refs.BindConversationUploadsInTx(ctx, tx, app.BindUploadsRequest{
				Owner:    user.Owner,
				TreeID:   "tree-too-deep",
				BranchID: "b-too-deep",
				Items: []app.UploadBindItem{{
					ObjectID:  draftFallback.ID,
					Key:       draftFallback.Key,
					Name:      "note.txt",
					MediaType: "text/plain",
					NodeID:    "n-too-deep",
					PartIndex: 0,
				}},
			})
			return err
		}))
		if len(boundFallback) != 1 || !strings.HasPrefix(boundFallback[0].Path.String(), "Uploads/") {
			t.Fatalf("fallback bind = %+v, want Uploads/<uuid>/note.txt", boundFallback)
		}
	})
}

func TestBindConversationUploadsVerifiesFileIDAuthenticity(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		sp := app.NewSpace(f.db, f.bind, f.blobs, f.clock, f.cfg, []byte("secret"), time.Minute)
		refs := sp.Refs()
		k := f.keys(false)

		// 1. Spoofed file_id belonging to another entry must not poison victim's references.
		victim := f.mustWrite(user, "docs/victim.txt", "victim", "")
		draft, err := k.UploadDraft(f.ctx, app.UploadRequest{
			Actor: user, Kind: app.UploadFile, Filename: "attacker.txt", MediaType: "text/plain", Data: []byte("att"),
		}, "spoof-draft")
		if err != nil {
			t.Fatal(err)
		}
		var spoofOut []app.BoundUpload
		must(t, f.db.InTx(f.ctx, func(ctx context.Context, tx store.Tx) error {
			var err error
			spoofOut, err = refs.BindConversationUploadsInTx(ctx, tx, app.BindUploadsRequest{
				Owner:    user.Owner,
				TreeID:   "t-spoof",
				BranchID: "b-spoof",
				Items: []app.UploadBindItem{{
					ObjectID:  draft.ID,
					Key:       draft.Key,
					FileID:    victim.FileID,
					Name:      "attacker.txt",
					MediaType: "text/plain",
					NodeID:    "n-spoof",
					PartIndex: 0,
				}},
			})
			return err
		}))
		if len(spoofOut) != 1 || spoofOut[0].FileID != "" {
			t.Fatalf("spoof bind = %+v, want cleared file_id (no duplicate Uploads entry)", spoofOut)
		}
		victimRefs, err := sp.ListEntryReferences(f.ctx, user.Owner, victim.Path)
		if err != nil {
			t.Fatal(err)
		}
		if len(victimRefs) != 0 {
			t.Fatalf("victim refs poisoned by spoofed file_id: %+v", victimRefs)
		}

		// 2. Legitimate historical snapshot quote: O1 referenced under f_1 even after f_1 moved to O2 preserves f_1.
		v1 := f.mustWrite(user, "docs/hist.txt", "v1", "")
		must(t, f.db.InTx(f.ctx, func(ctx context.Context, tx store.Tx) error {
			return k.ShareFileIDs(ctx, tx, user.Owner, []app.FileShareTarget{{FileID: v1.FileID, ObjectID: v1.ObjectID}})
		}))
		// First turn binds (O1, f_1) while f_1 -> O1.
		must(t, f.db.InTx(f.ctx, func(ctx context.Context, tx store.Tx) error {
			_, err := refs.BindConversationUploadsInTx(ctx, tx, app.BindUploadsRequest{
				Owner:    user.Owner,
				TreeID:   "t-hist",
				BranchID: "b-hist",
				Items: []app.UploadBindItem{{
					ObjectID:  v1.ObjectID,
					Key:       domain.ObjectKey(user.Owner, v1.ObjectID),
					FileID:    v1.FileID,
					Name:      "hist.txt",
					MediaType: "text/plain",
					NodeID:    "n-hist-1",
					PartIndex: 0,
				}},
			})
			return err
		}))
		// Edit f_1 so it now points to O2 while O1 stays live via active ref.
		v2 := f.mustWrite(user, "docs/hist.txt", "v2", v1.Token)
		if v2.FileID != v1.FileID || v2.ObjectID == v1.ObjectID {
			t.Fatalf("expected edit to keep file_id and swap object_id: v1=%+v v2=%+v", v1, v2)
		}
		// Second turn quotes historical snapshot (O1, f_1): f_1 MUST be preserved.
		var histOut []app.BoundUpload
		must(t, f.db.InTx(f.ctx, func(ctx context.Context, tx store.Tx) error {
			var err error
			histOut, err = refs.BindConversationUploadsInTx(ctx, tx, app.BindUploadsRequest{
				Owner:    user.Owner,
				TreeID:   "t-hist",
				BranchID: "b-hist",
				Items: []app.UploadBindItem{{
					ObjectID:  v1.ObjectID,
					Key:       domain.ObjectKey(user.Owner, v1.ObjectID),
					FileID:    v1.FileID,
					Name:      "hist.txt",
					MediaType: "text/plain",
					NodeID:    "n-hist-2",
					PartIndex: 0,
				}},
			})
			return err
		}))
		if len(histOut) != 1 || histOut[0].FileID != v1.FileID || histOut[0].Path != v2.Path {
			t.Fatalf("historical snapshot bind = %+v, want file_id=%s path=%s", histOut, v1.FileID, v2.Path)
		}

		// 3. First-time queued File Space entry edited while queued keeps f_1
		// and does not spawn a duplicate Uploads/<session>/ entry.
		q1 := f.mustWrite(user, "docs/first-queued.txt", "q-v1", "")
		must(t, f.db.InTx(f.ctx, func(ctx context.Context, tx store.Tx) error {
			return k.ShareFileIDs(ctx, tx, user.Owner, []app.FileShareTarget{{FileID: q1.FileID, ObjectID: q1.ObjectID}})
		}))
		q2 := f.mustWrite(user, "docs/first-queued.txt", "q-v2", q1.Token)
		if q2.FileID != q1.FileID || q2.ObjectID == q1.ObjectID {
			t.Fatalf("expected queued edit to swap object only: q1=%+v q2=%+v", q1, q2)
		}
		var firstQueuedOut []app.BoundUpload
		must(t, f.db.InTx(f.ctx, func(ctx context.Context, tx store.Tx) error {
			var err error
			firstQueuedOut, err = refs.BindConversationUploadsInTx(ctx, tx, app.BindUploadsRequest{
				Owner:    user.Owner,
				TreeID:   "t-first-queued",
				BranchID: "b-first-queued",
				Items: []app.UploadBindItem{{
					ObjectID:  q1.ObjectID,
					Key:       domain.ObjectKey(user.Owner, q1.ObjectID),
					FileID:    q1.FileID,
					Name:      "first-queued.txt",
					MediaType: "text/plain",
					NodeID:    "n-first-queued",
					PartIndex: 0,
				}},
			})
			return err
		}))
		if len(firstQueuedOut) != 1 || firstQueuedOut[0].FileID != q1.FileID || firstQueuedOut[0].ObjectID != q1.ObjectID || firstQueuedOut[0].Path != q2.Path {
			t.Fatalf("first-time queued bind = %+v, want file_id=%s object=%s path=%s", firstQueuedOut, q1.FileID, q1.ObjectID, q2.Path)
		}
		uploadsDir, _ := domain.ParseDir("Uploads")
		var listedUploads []domain.EntryView
		must(t, f.db.InTx(f.ctx, func(ctx context.Context, tx store.Tx) error {
			var err error
			listedUploads, err = sp.EntriesBelowLockedInTx(ctx, tx, user.Owner, uploadsDir)
			return err
		}))
		if len(listedUploads) != 0 {
			t.Fatalf("expected zero duplicate Uploads/ entries for file_id-referenced turns, got %+v", listedUploads)
		}
	})
}

type statCountBlobs struct {
	app.Blobs
	stats          int
	existsOnce     bool
	existsInjected bool
}

func (b *statCountBlobs) Stat(ctx context.Context, key string) (blob.Info, error) {
	b.stats++
	return b.Blobs.Stat(ctx, key)
}

func (b *statCountBlobs) Put(ctx context.Context, key string, r io.Reader, o blob.PutOpts) (blob.Info, error) {
	if b.existsOnce && !b.existsInjected {
		b.existsInjected = true
		if _, err := b.Blobs.Put(ctx, key, r, o); err != nil {
			return blob.Info{}, err
		}
		return blob.Info{}, blob.ErrExists
	}
	return b.Blobs.Put(ctx, key, r, o)
}

func TestPutFreshSkipsStatAndErrExistsFallsBackToStat(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		cb := &statCountBlobs{Blobs: f.blobs}
		w := app.NewWriteEntry(f.db, f.bind, cb, f.clock, f.cfg)

		// Fresh WriteEntry Put uses blob.Info returned by Put directly: 0 Stat calls.
		v, err := w.Do(f.ctx, app.WriteRequest{
			Actor:     user,
			Path:      path(t, "fresh.txt"),
			Data:      []byte("fresh bytes"),
			MediaType: "text/plain",
		})
		must(t, err)
		if v.Size != int64(len("fresh bytes")) || v.Hash != domain.HashOf([]byte("fresh bytes")) {
			t.Fatalf("fresh view = %+v", v)
		}
		if cb.stats != 0 {
			t.Fatalf("fresh Put issued %d Stat calls, want 0", cb.stats)
		}

		// When Put reports ErrExists (retry of earlier write), put() falls back to Stat.
		cb.existsOnce = true
		v2, err := w.Do(f.ctx, app.WriteRequest{
			Actor:     user,
			Path:      path(t, "retry.txt"),
			Data:      []byte("retry bytes"),
			MediaType: "text/plain",
		})
		must(t, err)
		if v2.Size != int64(len("retry bytes")) {
			t.Fatalf("retry view = %+v", v2)
		}
		if cb.stats != 1 {
			t.Fatalf("ErrExists retry issued %d Stat calls, want 1", cb.stats)
		}
	})
}
