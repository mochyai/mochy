package app_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/files/domain"
)

// A presigned attachment commits the first time its key is used; until
// its bytes are uploaded it is refused, and another owner never may use it.
func TestKeysCommitOnFirstUse(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		k := f.keys(false)
		d := declOf("png")
		p, err := k.Presign(f.ctx, user.Owner, d)
		if err != nil {
			t.Fatal(err)
		}
		if ok, err := k.Allowed(f.ctx, user.Owner, p.Key); err != nil || ok {
			t.Fatalf("Allowed before the PUT = %v, %v; want refused", ok, err)
		}
		if err := f.put(p.Key, []byte("png"), putOpts(d)); err != nil {
			t.Fatal(err)
		}
		if ok, err := k.Allowed(f.ctx, other.Owner, p.Key); err != nil || ok {
			t.Fatalf("Allowed(other) = %v, %v; want refused", ok, err)
		}
		if ok, err := k.Allowed(f.ctx, user.Owner, p.Key); err != nil || !ok {
			t.Fatalf("Allowed after the PUT = %v, %v", ok, err)
		}
		if data, mime, err := k.Read(f.ctx, user.Owner, p.Key); err != nil || string(data) != "png" || mime != "text/plain" {
			t.Fatalf("Read = %q %q %v", data, mime, err)
		}
	})
}

// Every refusal is ErrForbiddenKey; the same bytes, or the same idemKey,
// of one owner are one key; HistoryBytes inlines only when upstreams
// cannot fetch signed URLs.
func TestKeysRefuseAndDedupe(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		k := f.keys(false)
		k1, err := k.PutImage(f.ctx, user.Owner, "image/png", strings.NewReader("img"))
		if err != nil {
			t.Fatal(err)
		}
		if k2, err := k.PutImage(f.ctx, user.Owner, "image/png", strings.NewReader("img")); err != nil || k2 != k1 {
			t.Fatalf("PutImage again = %q, %v; want %q", k2, err, k1)
		}
		a1, err := k.Put(f.ctx, user.Owner, "run/0", "image/webp", strings.NewReader("w"))
		if err != nil || a1 == k1 {
			t.Fatalf("Put = %q, %v", a1, err)
		}
		if a2, err := k.Put(f.ctx, user.Owner, "run/0", "image/webp", strings.NewReader("w")); err != nil || a2 != a1 {
			t.Fatalf("Put again = %q, %v; want %q", a2, err, a1)
		}
		if _, _, err := k.Read(f.ctx, other.Owner, k1); !errors.Is(err, domain.ErrForbiddenKey) {
			t.Fatalf("another owner's Read = %v, want ErrForbiddenKey", err)
		}
		if _, err := k.ModelURL(f.ctx, other.Owner, k1); !errors.Is(err, domain.ErrForbiddenKey) {
			t.Fatalf("another owner's ModelURL = %v, want ErrForbiddenKey", err)
		}
		if b, err := k.HistoryBytesBounded(f.ctx, user.Owner, k1, app.HistoryInlineBudget); err != nil || string(b) != "img" {
			t.Fatalf("HistoryBytesBounded on a private store = %q, %v", b, err)
		}
		if b, err := f.keys(true).HistoryBytesBounded(f.ctx, user.Owner, k1, app.HistoryInlineBudget); err != nil || b != nil {
			t.Fatalf("HistoryBytesBounded on public URLs = %q, %v; want nil", b, err)
		}
		if _, err := k.HistoryBytesBounded(f.ctx, other.Owner, k1, app.HistoryInlineBudget); !errors.Is(err, domain.ErrForbiddenKey) {
			t.Fatalf("another owner's HistoryBytesBounded = %v, want ErrForbiddenKey", err)
		}
		if b, mime, err := k.Read(f.ctx, user.Owner, k1); err != nil || string(b) != "img" || mime != "image/png" {
			t.Fatalf("Read = %q %q, %v", b, mime, err)
		}
	})
}

// An attachment larger than the attachment limit is refused unread.
func TestKeysPutBound(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		limit := f.lim.MaxSize(domain.UseAttachment)
		_, err := f.keys(false).PutImage(f.ctx, user.Owner, "image/png", strings.NewReader(strings.Repeat("x", int(limit)+1)))
		if !errors.Is(err, domain.ErrTooLarge) {
			t.Fatalf("PutImage over the limit = %v, want ErrTooLarge", err)
		}
	})
}

// An upload under a name reads back by its key, as its owner only.
func TestKeysReadNamedKeys(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		dir, name string
	}{
		{"files", "report.txt"},
		{"docs", "report.txt"},
		{"images/uploaded", "report.txt"},
		{"images/uploaded", "dot.png"},
		{"", strings.Repeat("a", 81) + ".txt"},
	} {
		t.Run(c.dir+"/"+c.name, func(t *testing.T) {
			runStore(t, func(t *testing.T, f *fx) {
				k := f.keys(false)
				m, err := k.Upload(f.ctx, app.UploadRequest{
					Actor: user, Kind: app.UploadFile, Dir: c.dir, Filename: c.name, MediaType: "text/plain", Data: []byte("hello"),
				})
				if err != nil {
					t.Fatal(err)
				}
				if b, _, err := k.Read(f.ctx, user.Owner, m.Key); err != nil || string(b) != "hello" {
					t.Fatalf("Read(%q) = %q, %v; want hello", m.Key, b, err)
				}
				got, err := app.NewKeyAccess(f.db, f.bind).Do(f.ctx, user.Owner, m.Key)
				if err != nil || got.ID != m.ID || got.Name != domain.SanitizeFilename(c.name) {
					t.Fatalf("KeyAccess(%q) = %+v, %v; want %+v", m.Key, got, err, m)
				}
				if _, _, err := k.Read(f.ctx, other.Owner, m.Key); !errors.Is(err, domain.ErrForbiddenKey) {
					t.Fatalf("foreign Read(%q) = %v, want ErrForbiddenKey", m.Key, err)
				}
			})
		})
	}
}

type noGetBlobs struct {
	app.Blobs
	gets    int
	getOpts []blob.GetOpts
}

func (b *noGetBlobs) Get(ctx context.Context, key string, o blob.GetOpts) (io.ReadCloser, blob.Info, error) {
	b.gets++
	b.getOpts = append(b.getOpts, o)
	return b.Blobs.Get(ctx, key, o)
}

func TestKeysStatAndHistoryBytesBounded(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		cb := &noGetBlobs{Blobs: f.blobs}
		k := app.NewKeys(f.db, f.bind, cb, false, f.clock, f.cfg)
		k1, err := k.PutImage(f.ctx, user.Owner, "image/webp", strings.NewReader("0123456789"))
		if err != nil {
			t.Fatal(err)
		}
		// Recorded attachment: Stat serves from DB without reading the blob stream.
		m, err := k.Stat(f.ctx, user.Owner, k1)
		if err != nil || m.Size != 10 || m.MediaType != "image/webp" || m.Key != k1 {
			t.Fatalf("Stat(recorded) = %+v, %v", m, err)
		}
		if cb.gets != 0 {
			t.Fatalf("Stat(recorded) called Get %d times, want 0", cb.gets)
		}
		// Foreign owner is denied.
		if _, err := k.Stat(f.ctx, other.Owner, k1); !errors.Is(err, domain.ErrNotFound) && !errors.Is(err, domain.ErrForbiddenKey) {
			t.Fatalf("Stat(foreign) = %v, want refusal", err)
		}
		// HistoryBytesBounded skips reading when budget < Size without calling Get.
		b, err := k.HistoryBytesBounded(f.ctx, user.Owner, k1, 5)
		if err != nil || b != nil {
			t.Fatalf("HistoryBytesBounded(under size) = %q, %v; want nil, nil", b, err)
		}
		if cb.gets != 0 {
			t.Fatalf("HistoryBytesBounded(under size) called Get %d times, want 0", cb.gets)
		}
		b, err = k.HistoryBytesBounded(f.ctx, user.Owner, k1, 10)
		if err != nil || string(b) != "0123456789" || cb.gets != 1 {
			t.Fatalf("HistoryBytesBounded(exact) = %q, %v, gets=%d", b, err, cb.gets)
		}
		if b, err := f.keys(true).HistoryBytesBounded(f.ctx, user.Owner, k1, 10); err != nil || b != nil {
			t.Fatalf("HistoryBytesBounded(public) = %q, %v; want nil, nil", b, err)
		}

		// Legacy unrecorded blob under owner prefix falls back to blobs.Stat (never Get).
		const legacyKey = "u/u1/legacy/stat.png"
		if _, err := f.blobs.Put(context.Background(), legacyKey, strings.NewReader("legacy"),
			blob.PutOpts{ContentType: "image/png", Size: 6, SHA256: sha256.Sum256([]byte("legacy"))}); err != nil {
			t.Fatal(err)
		}
		m, err = k.Stat(f.ctx, user.Owner, legacyKey)
		if err != nil || m.Size != 6 || m.MediaType != "image/png" || m.Key != legacyKey {
			t.Fatalf("Stat(legacy) = %+v, %v", m, err)
		}
		if cb.gets != 1 {
			t.Fatalf("Stat(legacy) called Get (total=%d), want 1", cb.gets)
		}
	})
}

// A caller reads an image within the bound it states, not the model
// boundary's MaxInlineBytes: a legacy blob just past that bound is refused
// by Read and by a smaller stated bound, and read whole under a larger one.
// Stat names an untyped legacy blob by its first bytes.
func TestKeysReadBoundedIsTheCallersLimit(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		const key = "u/u1/legacy/big.png"
		data := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, app.MaxInlineBytes)...)
		if _, err := f.blobs.Put(context.Background(), key, bytes.NewReader(data),
			blob.PutOpts{Size: int64(len(data)), SHA256: sha256.Sum256(data)}); err != nil {
			t.Fatal(err)
		}
		k := f.keys(false)
		if _, _, err := k.Read(f.ctx, user.Owner, key); !errors.Is(err, domain.ErrTooLarge) {
			t.Fatalf("Read past MaxInlineBytes = %v, want ErrTooLarge", err)
		}
		if _, _, err := k.ReadBounded(f.ctx, user.Owner, key, int64(len(data))-1); !errors.Is(err, domain.ErrTooLarge) {
			t.Fatalf("ReadBounded under the size = %v, want ErrTooLarge", err)
		}
		got, _, err := k.ReadBounded(f.ctx, user.Owner, key, 20<<20)
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("ReadBounded(20 MiB) = %d bytes, %v; want the whole image", len(got), err)
		}
		if _, _, err := k.ReadBounded(f.ctx, other.Owner, key, 20<<20); !errors.Is(err, domain.ErrNotFound) && !errors.Is(err, domain.ErrForbiddenKey) {
			t.Fatalf("ReadBounded(foreign) = %v, want refusal", err)
		}
		m, err := k.Stat(f.ctx, user.Owner, key)
		if err != nil || m.MediaType != "image/png" || m.Size != int64(len(data)) {
			t.Fatalf("Stat(untyped legacy) = %+v, %v; want image/png sniffed", m, err)
		}
	})
}

func TestKeysPutImageConcurrentSameOwner(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		k := f.keys(false)
		const workers = 8

		// 1. Concurrent PutImage calls for the same owner with distinct image payloads.
		distinctKeys := make([]string, workers)
		distinctErrs := make([]error, workers)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := range workers {
			payload := fmt.Sprintf("img-distinct-%d", i)
			wg.Go(func() {
				<-start
				distinctKeys[i], distinctErrs[i] = k.PutImage(f.ctx, user.Owner, "image/png", strings.NewReader(payload))
			})
		}
		close(start)
		wg.Wait()

		seen := make(map[string]bool, workers)
		for i := range workers {
			if distinctErrs[i] != nil {
				t.Fatalf("distinct PutImage[%d] failed: %v", i, distinctErrs[i])
			}
			if seen[distinctKeys[i]] {
				t.Fatalf("distinct PutImage[%d] collided on key %q", i, distinctKeys[i])
			}
			seen[distinctKeys[i]] = true
			want := fmt.Sprintf("img-distinct-%d", i)
			got, mime, err := k.Read(f.ctx, user.Owner, distinctKeys[i])
			if err != nil || string(got) != want || mime != "image/png" {
				t.Fatalf("Read(%q) = %q %q, %v; want %q image/png", distinctKeys[i], got, mime, err, want)
			}
		}

		// 2. Concurrent PutImage calls for the same owner with identical image bytes.
		sameKeys := make([]string, workers)
		sameErrs := make([]error, workers)
		startSame := make(chan struct{})
		for i := range workers {
			wg.Go(func() {
				<-startSame
				sameKeys[i], sameErrs[i] = k.PutImage(f.ctx, user.Owner, "image/png", strings.NewReader("img-identical"))
			})
		}
		close(startSame)
		wg.Wait()

		for i := range workers {
			if sameErrs[i] != nil {
				t.Fatalf("identical PutImage[%d] failed: %v", i, sameErrs[i])
			}
			if sameKeys[i] != sameKeys[0] {
				t.Fatalf("identical PutImage[%d] key = %q, want %q", i, sameKeys[i], sameKeys[0])
			}
		}
		if got, mime, err := k.Read(f.ctx, user.Owner, sameKeys[0]); err != nil || string(got) != "img-identical" || mime != "image/png" {
			t.Fatalf("Read(%q) = %q %q, %v", sameKeys[0], got, mime, err)
		}
	})
}

func TestKeysStatSniffIsBoundedAndSkipsZeroByte(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		cb := &noGetBlobs{Blobs: f.blobs}
		k := app.NewKeys(f.db, f.bind, cb, false, f.clock, f.cfg)

		// Large untyped legacy PNG: Stat sniffs only the first 512 bytes, never blob.Whole.Length.
		const pngKey = "u/u1/legacy/untyped.png"
		data := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 4096)...)
		if _, err := f.blobs.Put(f.ctx, pngKey, bytes.NewReader(data),
			blob.PutOpts{Size: int64(len(data)), SHA256: sha256.Sum256(data)}); err != nil {
			t.Fatal(err)
		}
		m, err := k.Stat(f.ctx, user.Owner, pngKey)
		if err != nil || m.MediaType != "image/png" || m.Size != int64(len(data)) {
			t.Fatalf("Stat(untyped png) = %+v, %v", m, err)
		}
		if cb.gets != 1 || cb.getOpts[0] != (blob.GetOpts{Offset: 0, Length: 512}) {
			t.Fatalf("Stat(untyped png) Get opts = %+v, want single bounded 0..512 read", cb.getOpts)
		}

		// Zero-byte untyped legacy object returns empty MediaType with 0 Get calls.
		const emptyKey = "u/u1/legacy/empty.bin"
		if _, err := f.blobs.Put(f.ctx, emptyKey, bytes.NewReader(nil),
			blob.PutOpts{Size: 0, SHA256: sha256.Sum256(nil)}); err != nil {
			t.Fatal(err)
		}
		m, err = k.Stat(f.ctx, user.Owner, emptyKey)
		if err != nil || m.MediaType != "" || m.Size != 0 {
			t.Fatalf("Stat(empty legacy) = %+v, %v", m, err)
		}
		if cb.gets != 1 {
			t.Fatalf("Stat(empty legacy) invoked Get (total=%d), want no additional Get", cb.gets)
		}
	})
}

func TestKeysOpenResolvedRejectsUnresolvedHandle(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		cb := &noGetBlobs{Blobs: f.blobs}
		k := app.NewKeys(f.db, f.bind, cb, false, f.clock, f.cfg)
		key, err := k.PutImage(f.ctx, user.Owner, "image/png", strings.NewReader("secret"))
		if err != nil {
			t.Fatal(err)
		}
		forged := app.ResolvedObject{ObjectMeta: app.ObjectMeta{Key: key, Size: 6, MediaType: "image/png"}}
		if _, err := k.OpenResolved(f.ctx, forged, 0, 6); !errors.Is(err, domain.ErrForbiddenKey) {
			t.Fatalf("OpenResolved(forged) = %v, want ErrForbiddenKey", err)
		}
		if cb.gets != 0 {
			t.Fatalf("OpenResolved(forged) read blob %d times, want 0", cb.gets)
		}
		resolved, err := k.ResolveObject(f.ctx, user.Owner, key)
		if err != nil {
			t.Fatalf("ResolveObject: %v", err)
		}
		rc, err := k.OpenResolved(f.ctx, resolved, 0, 6)
		if err != nil {
			t.Fatalf("OpenResolved(authorized): %v", err)
		}
		defer rc.Close()
		got, err := io.ReadAll(rc)
		if err != nil || string(got) != "secret" {
			t.Fatalf("OpenResolved read = %q, %v; want secret", got, err)
		}
	})
}
