package app_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"io"
	"sync/atomic"
	"testing"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/files/domain"
)

type countingGetBlobs struct {
	app.Blobs
	gets atomic.Int64
}

func (b *countingGetBlobs) Get(ctx context.Context, key string, o blob.GetOpts) (io.ReadCloser, blob.Info, error) {
	b.gets.Add(1)
	return b.Blobs.Get(ctx, key, o)
}

func encodePNGForKeysTest(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 100, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestKeysReadForInlineLRUCacheAndLimits(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		lim, err := domain.NewLimits(map[domain.Use]int64{domain.UseAttachment: 40 << 20, domain.UseEntry: 1 << 20}, pendingTTL)
		if err != nil {
			t.Fatal(err)
		}
		g, err := domain.NewGrantTable()
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := app.NewConfig(lim, g, testPolicy)
		if err != nil {
			t.Fatal(err)
		}
		counting := &countingGetBlobs{Blobs: f.blobs}
		k := app.NewKeys(f.db, f.bind, counting, false, f.clock, cfg)

		raw := encodePNGForKeysTest(t, 64, 64)
		key, err := k.PutImage(f.ctx, user.Owner, "image/png", bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}

		// First ReadForInline hits blob store.
		got1, err := k.ReadForInline(f.ctx, user.Owner, key, domain.MaxInlineFitBytes, false)
		if err != nil || got1.MIME != "image/png" || len(got1.Data) == 0 || got1.OrigWidth != 64 || got1.OrigHeight != 64 || !got1.Passthrough {
			t.Fatalf("first ReadForInline = (%+v, %v)", got1, err)
		}
		if counting.gets.Load() != 1 {
			t.Fatalf("blob gets after first call = %d, want 1", counting.gets.Load())
		}

		// Second call with identical params hits in-process LRU (0 extra blob Get calls)
		// and preserves original/fitted dimensions and passthrough state.
		got2, err := k.ReadForInline(f.ctx, user.Owner, key, domain.MaxInlineFitBytes, false)
		if err != nil || got2.MIME != got1.MIME || !bytes.Equal(got1.Data, got2.Data) || got2.OrigWidth != 64 || got2.Width != 64 || !got2.Passthrough {
			t.Fatalf("second ReadForInline = (%+v, %v)", got2, err)
		}
		if counting.gets.Load() != 1 {
			t.Fatalf("blob gets after cached call = %d, want 1", counting.gets.Load())
		}

		// Different fitting param (maxBytes or pureImage) misses cache and reads again.
		if _, err := k.ReadForInline(f.ctx, user.Owner, key, domain.MaxInlineBytes, false); err != nil {
			t.Fatal(err)
		}
		if counting.gets.Load() != 2 {
			t.Fatalf("blob gets after different maxBytes = %d, want 2", counting.gets.Load())
		}
		if _, err := k.ReadForInline(f.ctx, user.Owner, key, domain.MaxInlineBytes, true); err != nil {
			t.Fatal(err)
		}
		if counting.gets.Load() != 3 {
			t.Fatalf("blob gets after pureImage=true = %d, want 3", counting.gets.Load())
		}

		// Foreign owner cannot hit the LRU entry.
		if _, err := k.ReadForInline(f.ctx, other.Owner, key, domain.MaxInlineFitBytes, false); !errors.Is(err, domain.ErrForbiddenKey) {
			t.Fatalf("foreign ReadForInline = %v, want ErrForbiddenKey", err)
		}

		// Streaming ProbeImage succeeds on valid PNG and rejects corrupt data.
		probe, err := k.ProbeImage(f.ctx, user.Owner, key)
		if err != nil || probe.MIME != "image/png" || probe.Width != 64 || probe.Height != 64 {
			t.Fatalf("ProbeImage = (%+v, %v)", probe, err)
		}
		badKey, err := k.PutImage(f.ctx, user.Owner, "image/png", bytes.NewReader([]byte("\x89PNG\r\n\x1a\ncorrupt")))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := k.ProbeImage(f.ctx, user.Owner, badKey); !errors.Is(err, domain.ErrImageDecode) {
			t.Fatalf("ProbeImage(corrupt) = %v, want ErrImageDecode", err)
		}

		// Keys.Stat must detect when the underlying blob was deleted even though the DB row remains.
		if err := f.blobs.Delete(f.ctx, key); err != nil {
			t.Fatal(err)
		}
		if _, err := k.Stat(f.ctx, user.Owner, key); !errors.Is(err, blob.ErrNotFound) {
			t.Fatalf("Stat after blob deletion = %v, want blob.ErrNotFound", err)
		}

		// Keys.Open streams attachments >32 MiB and rejects foreign owners.
		const legacyBigKey = "u/u1/legacy/big_open.bin"
		bigPayload := bytes.Repeat([]byte("A"), 33<<20)
		if _, err := f.blobs.Put(f.ctx, legacyBigKey, bytes.NewReader(bigPayload),
			blob.PutOpts{ContentType: "application/octet-stream", Size: int64(len(bigPayload)), SHA256: sha256.Sum256(bigPayload)}); err != nil {
			t.Fatal(err)
		}
		meta, rc, err := k.Open(f.ctx, user.Owner, legacyBigKey)
		if err != nil {
			t.Fatalf("Open(legacy >32 MiB) = %v", err)
		}
		n, err := io.Copy(io.Discard, rc)
		_ = rc.Close()
		if err != nil || meta.Size != int64(len(bigPayload)) || n != int64(len(bigPayload)) {
			t.Fatalf("Open stream = (meta.Size=%d, copied=%d, err=%v)", meta.Size, n, err)
		}
		if _, _, err := k.Open(f.ctx, other.Owner, legacyBigKey); !errors.Is(err, domain.ErrForbiddenKey) {
			t.Fatalf("Open(foreign) = %v, want ErrForbiddenKey", err)
		}

		// Negative cache in ReadForInline remembers deterministic fit-limit errors
		// without re-reading the blob, and does not cache context cancellation.
		bombKey, err := k.PutImage(f.ctx, user.Owner, "image/png", bytes.NewReader(makeTinyPixelBombPNGForKeys(t, 9000, 9000)))
		if err != nil {
			t.Fatal(err)
		}
		beforeBomb := counting.gets.Load()
		var pe *domain.ImagePixelsError
		if _, err := k.ReadForInline(f.ctx, user.Owner, bombKey, domain.MaxInlineFitBytes, false); !errors.As(err, &pe) {
			t.Fatalf("first ReadForInline(pixel bomb) = %v, want *ImagePixelsError", err)
		}
		if counting.gets.Load() != beforeBomb+1 {
			t.Fatalf("gets after first pixel bomb = %d, want %d", counting.gets.Load(), beforeBomb+1)
		}
		if _, err := k.ReadForInline(f.ctx, user.Owner, bombKey, domain.MaxInlineFitBytes, false); !errors.As(err, &pe) {
			t.Fatalf("second ReadForInline(pixel bomb) = %v, want cached *ImagePixelsError", err)
		}
		if counting.gets.Load() != beforeBomb+1 {
			t.Fatalf("second pixel bomb hit blob store (gets=%d, want %d)", counting.gets.Load(), beforeBomb+1)
		}

		// Canceled context must NOT be negatively cached: a subsequent call succeeds.
		cancelKey, err := k.PutImage(f.ctx, user.Owner, "image/png", bytes.NewReader(encodePNGForKeysTest(t, 48, 48)))
		if err != nil {
			t.Fatal(err)
		}
		canceledCtx, cancel := context.WithCancel(f.ctx)
		cancel()
		if _, err := k.ReadForInline(canceledCtx, user.Owner, cancelKey, domain.MaxInlineFitBytes, false); !errors.Is(err, context.Canceled) {
			t.Fatalf("ReadForInline(canceled) = %v, want context.Canceled", err)
		}
		got, err := k.ReadForInline(f.ctx, user.Owner, cancelKey, domain.MaxInlineFitBytes, false)
		if err != nil || got.Width != 48 || got.Height != 48 {
			t.Fatalf("ReadForInline(after cancel) = (%+v, %v), want 48x48", got, err)
		}
	})
}

func makeTinyPixelBombPNGForKeys(t *testing.T, w, h uint32) []byte {
	t.Helper()
	raw := encodePNGForKeysTest(t, 1, 1)
	out := bytes.Clone(raw)
	out[16], out[17], out[18], out[19] = byte(w>>24), byte(w>>16), byte(w>>8), byte(w)
	out[20], out[21], out[22], out[23] = byte(h>>24), byte(h>>16), byte(h>>8), byte(h)
	sum := crc32.ChecksumIEEE(out[12:29])
	out[29], out[30], out[31], out[32] = byte(sum>>24), byte(sum>>16), byte(sum>>8), byte(sum)
	return out
}
