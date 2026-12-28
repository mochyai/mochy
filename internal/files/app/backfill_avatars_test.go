package app_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/files/domain"
	identitydomain "github.com/mochyai/mochy/internal/identity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

type countingBlobs struct {
	app.Blobs
	stats     atomic.Int64
	gets      atomic.Int64
	puts      atomic.Int64
	putExists bool
	onStat    func(ctx context.Context, key string, n int64)
	getWrap   func(key string, rc io.ReadCloser, info blob.Info) (io.ReadCloser, blob.Info)
}

func (c *countingBlobs) Stat(ctx context.Context, key string) (blob.Info, error) {
	n := c.stats.Add(1)
	if c.onStat != nil {
		c.onStat(ctx, key, n)
	}
	return c.Blobs.Stat(ctx, key)
}

func (c *countingBlobs) Get(ctx context.Context, key string, o blob.GetOpts) (io.ReadCloser, blob.Info, error) {
	c.gets.Add(1)
	rc, info, err := c.Blobs.Get(ctx, key, o)
	if err != nil {
		return nil, blob.Info{}, err
	}
	if c.getWrap != nil {
		rc, info = c.getWrap(key, rc, info)
	}
	return rc, info, nil
}

func (c *countingBlobs) Put(ctx context.Context, key string, r io.Reader, o blob.PutOpts) (blob.Info, error) {
	c.puts.Add(1)
	if c.putExists {
		return blob.Info{}, blob.ErrExists
	}
	return c.Blobs.Put(ctx, key, r, o)
}

type boundedTrackingReader struct {
	total  int64
	read   atomic.Int64
	closed atomic.Bool
}

func (r *boundedTrackingReader) Read(p []byte) (int, error) {
	rem := r.total - r.read.Load()
	if rem <= 0 {
		return 0, io.EOF
	}
	n := len(p)
	if int64(n) > rem {
		n = int(rem)
	}
	for i := 0; i < n; i++ {
		p[i] = 'x'
	}
	r.read.Add(int64(n))
	return n, nil
}

func (r *boundedTrackingReader) Close() error {
	r.closed.Store(true)
	return nil
}

func newAvatarTestSpace(t *testing.T, f *fx, maxSize int64) *app.Space {
	t.Helper()
	lim, err := domain.NewLimits(map[domain.Use]int64{
		domain.UseAttachment: maxSize,
		domain.UseEntry:      maxSize,
	}, pendingTTL)
	must(t, err)
	g, err := domain.NewGrantTable()
	must(t, err)
	cfg, err := app.NewConfig(lim, g, testPolicy)
	must(t, err)
	return app.NewSpace(f.db, f.bind, f.blobs, f.clock, cfg, []byte("k"), time10s)
}

func TestAvatarBackfillerMigratesLegacyEntriesAndIsIdempotent(t *testing.T) {
	runStore(t, func(t *testing.T, f *fx) {
		sp := newAvatarTestSpace(t, f, 10<<20)

		png1 := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDRu1")
		gif2 := []byte("GIF89aavatar2")
		doc := []byte("hello world")

		// Seed legacy cloud-space avatars across two owners plus a normal cloud-space file.
		v1, err := sp.Put(f.ctx, "u1", path(t, ".profile/avatar-aaa"), png1, "image/png", nil)
		must(t, err)
		v2, err := sp.Put(f.ctx, "u2", path(t, ".profile/avatar-bbb"), gif2, "image/gif", nil)
		must(t, err)
		_, err = sp.Put(f.ctx, "u1", path(t, "Documents/note.txt"), doc, "text/plain", nil)
		must(t, err)
		// Seed a mixed-case ".PROFILE/skip" entry to verify exact case-sensitive prefix matching.
		_, err = sp.Put(f.ctx, "u1", path(t, ".PROFILE/skip"), png1, "image/png", nil)
		must(t, err)
		// Seed a legacy entry whose source blob was manually deleted (must warn+skip without failing).
		vMissing, err := sp.Put(f.ctx, "u1", path(t, ".profile/avatar-missing"), png1, "image/png", nil)
		must(t, err)
		must(t, f.blobs.Delete(f.ctx, domain.ObjectKey("u1", vMissing.ObjectID)))
		// Seed an oversized legacy entry (> 5 MiB; must warn+skip without failing).
		oversized := append(bytes.Clone(png1), make([]byte, int(identitydomain.DefaultAvatarPolicy.MaxBytes)+1-len(png1))...)
		_, err = sp.Put(f.ctx, "u2", path(t, ".profile/avatar-huge"), oversized, "image/png", nil)
		must(t, err)

		cb := &countingBlobs{Blobs: f.blobs}
		bf := app.NewAvatarBackfiller(f.db, f.bind, cb, f.clock, slog.New(slog.DiscardHandler))
		must(t, bf.Run(f.ctx))

		// Verify direct blob keys received exact bytes, SHA-256, and ContentType.
		for _, want := range []struct {
			owner kernel.OwnerID
			key   identitydomain.FileKey
			ct    string
			data  []byte
		}{
			{"u1", ".profile/avatar-aaa", "image/png", png1},
			{"u2", ".profile/avatar-bbb", "image/gif", gif2},
		} {
			dst, err := identitydomain.AvatarBlobKey(want.owner, want.key)
			must(t, err)
			rc, info, err := f.blobs.Get(f.ctx, dst, blob.Whole)
			must(t, err)
			got, err := io.ReadAll(rc)
			_ = rc.Close()
			must(t, err)
			if !bytes.Equal(got, want.data) || info.ContentType != want.ct || info.SHA256 != blob.SHA256(sha256.Sum256(want.data)) {
				t.Fatalf("direct blob %q = (%q, %q), want (%q, %q)", dst, got, info.ContentType, want.data, want.ct)
			}
		}

		// Oversized, missing, and mixed-case entries must not have been copied to direct keys.
		for _, absent := range []struct {
			owner kernel.OwnerID
			key   identitydomain.FileKey
		}{
			{"u1", ".profile/avatar-missing"},
			{"u2", ".profile/avatar-huge"},
		} {
			dst, err := identitydomain.AvatarBlobKey(absent.owner, absent.key)
			must(t, err)
			if _, err := f.blobs.Stat(f.ctx, dst); !errors.Is(err, blob.ErrNotFound) {
				t.Fatalf("Stat(%q) = %v, want ErrNotFound", dst, err)
			}
		}
		if _, err := f.blobs.Stat(f.ctx, "u/u1/.PROFILE/skip"); !errors.Is(err, blob.ErrNotFound) {
			t.Fatalf("mixed-case .PROFILE/skip was copied: err = %v", err)
		}

		// Legacy files_entries and source blobs stay intact for rollback safety.
		for _, legacy := range []struct {
			owner kernel.OwnerID
			p     string
			objID domain.ObjectID
		}{
			{"u1", ".profile/avatar-aaa", v1.ObjectID},
			{"u2", ".profile/avatar-bbb", v2.ObjectID},
		} {
			if _, err := sp.Stat(f.ctx, legacy.owner, path(t, legacy.p)); err != nil {
				t.Fatalf("legacy entry %s/%s missing after backfill: %v", legacy.owner, legacy.p, err)
			}
			if _, err := f.blobs.Stat(f.ctx, domain.ObjectKey(legacy.owner, legacy.objID)); err != nil {
				t.Fatalf("legacy source blob %s missing after backfill: %v", legacy.objID, err)
			}
		}

		// Completion is persisted: a second Run issues zero blob calls.
		statsBefore, getsBefore, putsBefore := cb.stats.Load(), cb.gets.Load(), cb.puts.Load()
		must(t, bf.Run(f.ctx))
		if cb.stats.Load() != statsBefore || cb.gets.Load() != getsBefore || cb.puts.Load() != putsBefore {
			t.Fatalf("second Run issued blob calls: stats +%d gets +%d puts +%d",
				cb.stats.Load()-statsBefore, cb.gets.Load()-getsBefore, cb.puts.Load()-putsBefore)
		}
	})
}

func TestAvatarBackfillerMultiPageSkippedPageAndRestart(t *testing.T) {
	runStore(t, func(t *testing.T, f *fx) {
		sp := newAvatarTestSpace(t, f, 10<<20)
		png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDRmulti")
		oversized := append(bytes.Clone(png), make([]byte, int(identitydomain.DefaultAvatarPolicy.MaxBytes)+1-len(png))...)

		// 6 entries across 3 owners ordered by (owner, path) with batch=2:
		// Page 1: (u1, a1) ok, (u1, a2) ok
		// Page 2: (u2, b1) missing source, (u2, b2) oversized -> entire page skipped
		// Page 3: (u3, c1) ok, (u3, c2) ok
		_, err := sp.Put(f.ctx, "u1", path(t, ".profile/a1"), png, "image/png", nil)
		must(t, err)
		_, err = sp.Put(f.ctx, "u1", path(t, ".profile/a2"), png, "image/png", nil)
		must(t, err)
		vMiss, err := sp.Put(f.ctx, "u2", path(t, ".profile/b1"), png, "image/png", nil)
		must(t, err)
		must(t, f.blobs.Delete(f.ctx, domain.ObjectKey("u2", vMiss.ObjectID)))
		_, err = sp.Put(f.ctx, "u2", path(t, ".profile/b2"), oversized, "image/png", nil)
		must(t, err)
		_, err = sp.Put(f.ctx, "u3", path(t, ".profile/c1"), png, "image/png", nil)
		must(t, err)
		_, err = sp.Put(f.ctx, "u3", path(t, ".profile/c2"), png, "image/png", nil)
		must(t, err)

		// Malformed persisted cursor must fail explicitly rather than silently restarting.
		must(t, f.db.InTx(f.ctx, func(_ context.Context, tx store.Tx) error {
			_, err := query.Of(tx).Exec(`INSERT INTO files_backfill_state (name, cursor, completed_at) VALUES (?, ?, NULL)`,
				domain.BackfillNameIdentityAvatars, "not-json")
			return err
		}))
		bfBad := app.NewAvatarBackfiller(f.db, f.bind, f.blobs, f.clock, slog.New(slog.DiscardHandler))
		if err := bfBad.Run(f.ctx); err == nil {
			t.Fatal("Run with malformed persisted cursor = nil, want explicit error")
		}

		// Reset and simulate a crash/restart after page 1 by cancelling on the 3rd Stat (start of page 2).
		must(t, f.db.InTx(f.ctx, func(_ context.Context, tx store.Tx) error {
			_, err := query.Of(tx).Exec(`DELETE FROM files_backfill_state WHERE name = ?`, domain.BackfillNameIdentityAvatars)
			return err
		}))
		ctx1, cancel1 := context.WithCancel(f.ctx)
		cb1 := &countingBlobs{
			Blobs: f.blobs,
			onStat: func(_ context.Context, _ string, n int64) {
				if n == 3 {
					cancel1()
				}
			},
		}
		bf1 := app.NewAvatarBackfiller(f.db, f.bind, cb1, f.clock, slog.New(slog.DiscardHandler))
		app.SetAvatarBackfillBatchForTest(bf1, 2)
		if err := bf1.Run(ctx1); !errors.Is(err, context.Canceled) {
			t.Fatalf("first run err = %v, want context.Canceled", err)
		}

		// Verify persisted JSON cursor recorded page 1's last entry (u1, .profile/a2).
		var cur string
		var done bool
		must(t, f.db.Read(f.ctx, func(_ context.Context, s store.Snapshot) error {
			var rerr error
			cur, done, rerr = f.bind.Rows(s).BackfillState(domain.BackfillNameIdentityAvatars)
			return rerr
		}))
		if done {
			t.Fatal("backfill marked completed after partial run")
		}
		var parsed struct {
			O string `json:"o"`
			P string `json:"p"`
		}
		if err := json.Unmarshal([]byte(cur), &parsed); err != nil || parsed.O != "u1" || parsed.P != ".profile/a2" {
			t.Fatalf("persisted JSON cursor = %q (%+v, %v), want u1/.profile/a2", cur, parsed, err)
		}

		// Resume with a fresh backfiller (batch=2): must skip page 1, advance past all-skipped page 2,
		// and copy page 3 (u3/c1, u3/c2) without re-statting page 1.
		cb2 := &countingBlobs{Blobs: f.blobs}
		bf2 := app.NewAvatarBackfiller(f.db, f.bind, cb2, f.clock, slog.New(slog.DiscardHandler))
		app.SetAvatarBackfillBatchForTest(bf2, 2)
		must(t, bf2.Run(f.ctx))
		if cb2.stats.Load() != 4 {
			t.Fatalf("resumed run stat count = %d, want 4 (pages 2 and 3 only)", cb2.stats.Load())
		}
		for _, okEntry := range []struct {
			owner kernel.OwnerID
			key   identitydomain.FileKey
		}{
			{"u1", ".profile/a1"},
			{"u1", ".profile/a2"},
			{"u3", ".profile/c1"},
			{"u3", ".profile/c2"},
		} {
			dst, err := identitydomain.AvatarBlobKey(okEntry.owner, okEntry.key)
			must(t, err)
			if _, err := f.blobs.Stat(f.ctx, dst); err != nil {
				t.Fatalf("Stat(%q) = %v, want present", dst, err)
			}
		}
	})
}

func TestAvatarBackfillerConcurrentCASMonotonicAndIrreversible(t *testing.T) {
	runStore(t, func(t *testing.T, f *fx) {
		sp := newAvatarTestSpace(t, f, 1<<20)
		png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDRcas")

		for _, item := range []struct {
			owner kernel.OwnerID
			p     string
		}{
			{"u1", ".profile/a1"},
			{"u1", ".profile/a2"},
			{"u2", ".profile/b1"},
			{"u2", ".profile/b2"},
		} {
			_, err := sp.Put(f.ctx, item.owner, path(t, item.p), png, "image/png", nil)
			must(t, err)
		}

		// 1. Direct SaveBackfillStateCAS monotonicity and irreversible completion.
		cur1 := `{"o":"u1","p":".profile/a2"}`
		cur2 := `{"o":"u2","p":".profile/b2"}`
		var adv bool
		must(t, f.db.InTx(f.ctx, func(ctx context.Context, tx store.Tx) error {
			var err error
			adv, err = f.bind.Bind(ctx, tx).SaveBackfillStateCAS("cas_test", "", cur1, nil)
			return err
		}))
		if !adv {
			t.Fatal("initial SaveBackfillStateCAS advanced = false, want true")
		}
		// Stale expectedCursor "" must not overwrite cur1.
		must(t, f.db.InTx(f.ctx, func(ctx context.Context, tx store.Tx) error {
			var err error
			adv, err = f.bind.Bind(ctx, tx).SaveBackfillStateCAS("cas_test", "", `{"o":"u0","p":".profile/a0"}`, nil)
			return err
		}))
		if adv {
			t.Fatal("stale SaveBackfillStateCAS advanced = true, want false")
		}
		// Matching expectedCursor advances and marks completed.
		compAt := f.clock.Now()
		must(t, f.db.InTx(f.ctx, func(ctx context.Context, tx store.Tx) error {
			var err error
			adv, err = f.bind.Bind(ctx, tx).SaveBackfillStateCAS("cas_test", cur1, cur2, &compAt)
			return err
		}))
		if !adv {
			t.Fatal("completing SaveBackfillStateCAS advanced = false, want true")
		}
		// Once completed, even matching expectedCursor must never reopen or overwrite.
		must(t, f.db.InTx(f.ctx, func(ctx context.Context, tx store.Tx) error {
			var err error
			adv, err = f.bind.Bind(ctx, tx).SaveBackfillStateCAS("cas_test", cur2, `{"o":"u9","p":".profile/z9"}`, nil)
			return err
		}))
		if adv {
			t.Fatal("SaveBackfillStateCAS reopened completed row")
		}

		// 2. Concurrent runner advances persisted cursor while bf is scanning page 1:
		// bf must detect !advanced, adopt the newer cursor without regressing, and complete.
		var injected atomic.Bool
		cb := &countingBlobs{
			Blobs: f.blobs,
			onStat: func(ctx context.Context, _ string, n int64) {
				if n == 1 && injected.CompareAndSwap(false, true) {
					must(t, f.db.InTx(ctx, func(txCtx context.Context, tx store.Tx) error {
						_, err := f.bind.Bind(txCtx, tx).SaveBackfillStateCAS(domain.BackfillNameIdentityAvatars, "", `{"o":"u2","p":".profile/b1"}`, nil)
						return err
					}))
				}
			},
		}
		bf := app.NewAvatarBackfiller(f.db, f.bind, cb, f.clock, slog.New(slog.DiscardHandler))
		app.SetAvatarBackfillBatchForTest(bf, 2)
		must(t, bf.Run(f.ctx))

		var finalCur string
		var finalDone bool
		must(t, f.db.Read(f.ctx, func(_ context.Context, s store.Snapshot) error {
			var err error
			finalCur, finalDone, err = f.bind.Rows(s).BackfillState(domain.BackfillNameIdentityAvatars)
			return err
		}))
		if !finalDone || finalCur != cur2 {
			t.Fatalf("after concurrent CAS advance: cursor=%q done=%v, want %q done=true", finalCur, finalDone, cur2)
		}
		// Entry after the concurrently advanced cursor (u2/.profile/b2) was copied.
		dstB2, err := identitydomain.AvatarBlobKey("u2", ".profile/b2")
		must(t, err)
		if _, err := f.blobs.Stat(f.ctx, dstB2); err != nil {
			t.Fatalf("Stat(%q) = %v, want copied", dstB2, err)
		}

		// 3. Concurrent runner advances persisted cursor to a DB-ordered key
		// that is lexicographically smaller in Go byte order (".profile/Z" < ".profile/a"):
		// the stale runner must unconditionally adopt the DB cursor rather than
		// overwriting it with its own stale Go-order cursor.
		must(t, f.db.InTx(f.ctx, func(_ context.Context, tx store.Tx) error {
			_, err := query.Of(tx).Exec(`DELETE FROM files_backfill_state WHERE name = ?`, domain.BackfillNameIdentityAvatars)
			return err
		}))
		_, err = sp.Put(f.ctx, "u1", path(t, ".profile/Z"), png, "image/png", nil)
		must(t, err)
		var a1Stats atomic.Int64
		var injectedZ atomic.Bool
		dstA1, err := identitydomain.AvatarBlobKey("u1", ".profile/a1")
		must(t, err)
		cbZ := &countingBlobs{
			Blobs: f.blobs,
			onStat: func(ctx context.Context, key string, n int64) {
				if n == 1 && injectedZ.CompareAndSwap(false, true) {
					must(t, f.db.InTx(ctx, func(txCtx context.Context, tx store.Tx) error {
						_, err := f.bind.Bind(txCtx, tx).SaveBackfillStateCAS(domain.BackfillNameIdentityAvatars, "", `{"o":"u1","p":".profile/Z"}`, nil)
						return err
					}))
				}
				if key == dstA1 {
					a1Stats.Add(1)
				}
			},
		}
		bfZ := app.NewAvatarBackfiller(f.db, f.bind, cbZ, f.clock, slog.New(slog.DiscardHandler))
		app.SetAvatarBackfillBatchForTest(bfZ, 2)
		must(t, bfZ.Run(f.ctx))
		// Verify bfZ adopted the DB cursor {"o":"u1","p":".profile/Z"} rather
		// than overwriting it via Go byte order: .profile/a1 is visited on both
		// the stale first page and the reloaded page after .profile/Z.
		if got := a1Stats.Load(); got != 2 {
			t.Fatalf("Stat(%q) count = %d, want 2 (proving unconditional DB cursor adoption)", dstA1, got)
		}
		dstZ, err := identitydomain.AvatarBlobKey("u1", ".profile/Z")
		must(t, err)
		if _, err := f.blobs.Stat(f.ctx, dstZ); err != nil {
			t.Fatalf("Stat(%q) = %v, want present", dstZ, err)
		}
		must(t, f.db.Read(f.ctx, func(_ context.Context, s store.Snapshot) error {
			var err error
			finalCur, finalDone, err = f.bind.Rows(s).BackfillState(domain.BackfillNameIdentityAvatars)
			return err
		}))
		if !finalDone || finalCur != cur2 {
			t.Fatalf("after concurrent Z-cursor adopt: cursor=%q done=%v, want %q done=true", finalCur, finalDone, cur2)
		}

		// 4. Concurrent ErrExists on Put is treated as success.
		must(t, f.db.InTx(f.ctx, func(_ context.Context, tx store.Tx) error {
			_, err := query.Of(tx).Exec(`DELETE FROM files_backfill_state WHERE name = ?`, domain.BackfillNameIdentityAvatars)
			return err
		}))
		must(t, f.blobs.Delete(f.ctx, dstB2))
		cbExists := &countingBlobs{Blobs: f.blobs, putExists: true}
		bfExists := app.NewAvatarBackfiller(f.db, f.bind, cbExists, f.clock, slog.New(slog.DiscardHandler))
		must(t, bfExists.Run(f.ctx))
	})
}

func TestAvatarBackfillerMIMEPrecedenceAndBoundedOversizedRead(t *testing.T) {
	runStore(t, func(t *testing.T, f *fx) {
		sp := newAvatarTestSpace(t, f, 1<<20)
		pngBytes := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDRmime")

		// Tier 1: entry.MediaType ("image/gif") wins over blob info.ContentType ("image/webp") and PNG bytes.
		v1, err := sp.Put(f.ctx, "u1", path(t, ".profile/t1"), pngBytes, "image/webp", nil)
		must(t, err)
		must(t, f.db.InTx(f.ctx, func(_ context.Context, tx store.Tx) error {
			_, err := query.Of(tx).Exec(`UPDATE files_entries SET media_type = 'image/gif' WHERE owner = 'u1' AND path = '.profile/t1'`)
			return err
		}))
		_ = v1

		// Tier 2: entry.MediaType == "" -> blob info.ContentType ("image/webp") wins over PNG bytes.
		_, err = sp.Put(f.ctx, "u1", path(t, ".profile/t2"), pngBytes, "image/webp", nil)
		must(t, err)
		must(t, f.db.InTx(f.ctx, func(_ context.Context, tx store.Tx) error {
			_, err := query.Of(tx).Exec(`UPDATE files_entries SET media_type = '' WHERE owner = 'u1' AND path = '.profile/t2'`)
			return err
		}))

		// Tier 3: entry.MediaType == "" and blob info.ContentType == "" -> http.DetectContentType sniffs "image/png".
		v3, err := sp.Put(f.ctx, "u1", path(t, ".profile/t3"), pngBytes, "image/webp", nil)
		must(t, err)
		must(t, f.db.InTx(f.ctx, func(_ context.Context, tx store.Tx) error {
			_, err := query.Of(tx).Exec(`UPDATE files_entries SET media_type = '' WHERE owner = 'u1' AND path = '.profile/t3'`)
			return err
		}))
		src3 := domain.ObjectKey("u1", v3.ObjectID)

		// Oversized entry: substitute a 10 MiB tracking reader on Get to prove bounded read (<= 5 MiB + 1).
		vBig, err := sp.Put(f.ctx, "u1", path(t, ".profile/t4-big"), pngBytes, "image/png", nil)
		must(t, err)
		srcBig := domain.ObjectKey("u1", vBig.ObjectID)
		bigReader := &boundedTrackingReader{total: 10 << 20}

		cb := &countingBlobs{
			Blobs: f.blobs,
			getWrap: func(key string, rc io.ReadCloser, info blob.Info) (io.ReadCloser, blob.Info) {
				switch key {
				case src3:
					info.ContentType = ""
					return rc, info
				case srcBig:
					_ = rc.Close()
					info.Size = bigReader.total
					return bigReader, info
				default:
					return rc, info
				}
			},
		}

		bf := app.NewAvatarBackfiller(f.db, f.bind, cb, f.clock, slog.New(slog.DiscardHandler))
		must(t, bf.Run(f.ctx))

		for _, tc := range []struct {
			key    identitydomain.FileKey
			wantCT string
		}{
			{".profile/t1", "image/gif"},
			{".profile/t2", "image/webp"},
			{".profile/t3", "image/png"},
		} {
			dst, err := identitydomain.AvatarBlobKey("u1", tc.key)
			must(t, err)
			info, err := f.blobs.Stat(f.ctx, dst)
			must(t, err)
			if info.ContentType != tc.wantCT {
				t.Fatalf("%s ContentType = %q, want %q", tc.key, info.ContentType, tc.wantCT)
			}
		}

		limitPlusOne := identitydomain.DefaultAvatarPolicy.MaxBytes + 1
		if got := bigReader.read.Load(); got != limitPlusOne {
			t.Fatalf("oversized source bytes read = %d, want exactly %d (MaxBytes+1)", got, limitPlusOne)
		}
		if !bigReader.closed.Load() {
			t.Fatal("oversized source reader was not closed")
		}
		dstBig, err := identitydomain.AvatarBlobKey("u1", ".profile/t4-big")
		must(t, err)
		if _, err := f.blobs.Stat(f.ctx, dstBig); !errors.Is(err, blob.ErrNotFound) {
			t.Fatalf("oversized avatar unexpectedly copied: err = %v", err)
		}
	})
}
