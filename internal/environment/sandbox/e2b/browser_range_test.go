//go:build darwin || linux

package e2b_test

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/mochyai/mochy/internal/environment/sandbox/e2b"
	"github.com/mochyai/mochy/internal/execenv"
)

func TestBrowserOpenFileRange_HelperFastPathAndFallback(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	srv := newMockE2BServer(t)

	// 1. With mochy-helper staged, bounded range reads use `mochy-helper slice`
	// and never issue an envd GET /files full-file transfer.
	p := newTestProvider(t, srv, nil)
	ref, err := p.Ensure(ctx, "k-range-helper", execenv.Spec{Owner: "o1", Label: "l1"})
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	w, err := p.Open(ctx, ref)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	payload := bytes.Repeat([]byte("0123456789abcdef"), 8<<10) // 128 KiB
	tg, err := w.FS().Resolve(ctx, "big.bin")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if _, err := w.FS().Write(ctx, tg, payload, execenv.Any()); err != nil {
		t.Fatalf("Write: %v", err)
	}
	br, err := w.Browser(ctx)
	if err != nil || br == nil {
		t.Fatalf("Browser = (%v, %v)", br, err)
	}

	beforeGets := srv.fileGetCalls.Load()
	bf, err := br.OpenFileRange(ctx, tg.Path, 1000, 515)
	if err != nil {
		t.Fatalf("OpenFileRange(helper): %v", err)
	}
	got, err := io.ReadAll(bf)
	if cerr := bf.Close(); err != nil || cerr != nil {
		t.Fatalf("read/close: %v / %v", err, cerr)
	}
	if !bytes.Equal(got, payload[1000:1515]) || bf.Entry.Size != int64(len(payload)) {
		t.Fatalf("helper slice mismatch: len=%d size=%d", len(got), bf.Entry.Size)
	}
	if srv.fileGetCalls.Load() != beforeGets {
		t.Fatalf("bounded OpenFileRange with helper issued %d GET /files calls, want 0", srv.fileGetCalls.Load()-beforeGets)
	}

	// Full stream (length < 0) streams through envd GET /files.
	bfFull, err := br.OpenFileRange(ctx, tg.Path, 0, -1)
	if err != nil {
		t.Fatalf("OpenFileRange(full): %v", err)
	}
	gotFull, err := io.ReadAll(bfFull)
	if cerr := bfFull.Close(); err != nil || cerr != nil {
		t.Fatalf("full read/close: %v / %v", err, cerr)
	}
	if !bytes.Equal(gotFull, payload) {
		t.Fatalf("full stream len=%d, want %d", len(gotFull), len(payload))
	}
	if srv.fileGetCalls.Load() != beforeGets+1 {
		t.Fatalf("full OpenFileRange GET /files calls = %d, want 1", srv.fileGetCalls.Load()-beforeGets)
	}

	// 2. When helper does not support `slice` (non-zero exit), bounded range
	// falls back seamlessly to envd GET /files + offset skip.
	stubDir := t.TempDir()
	stubBin := filepath.Join(stubDir, "sandbox-helper."+runtime.GOARCH)
	if err := os.WriteFile(stubBin, []byte("#!/bin/sh\nexit 2\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	pFallback := newTestProvider(t, srv, func(cfg *e2b.Config) {
		cfg.HelperDir = stubDir
	})
	ref2, err := pFallback.Ensure(ctx, "k-range-fallback", execenv.Spec{Owner: "o1", Label: "l1"})
	if err != nil {
		t.Fatalf("Ensure fallback: %v", err)
	}
	w2, err := pFallback.Open(ctx, ref2)
	if err != nil {
		t.Fatalf("Open fallback: %v", err)
	}
	tg2, err := w2.FS().Resolve(ctx, filepath.Join("sub", "data.bin"))
	if err != nil {
		t.Fatalf("Resolve fallback: %v", err)
	}
	if _, err := w2.FS().Write(ctx, tg2, payload, execenv.Any()); err != nil {
		t.Fatalf("Write fallback: %v", err)
	}
	br2, err := w2.Browser(ctx)
	if err != nil || br2 == nil {
		t.Fatalf("Browser fallback = (%v, %v)", br2, err)
	}
	beforeFallback := srv.fileGetCalls.Load()
	bf2, err := br2.OpenFileRange(ctx, tg2.Path, 2048, 300)
	if err != nil {
		t.Fatalf("OpenFileRange(fallback): %v", err)
	}
	got2, err := io.ReadAll(bf2)
	if cerr := bf2.Close(); err != nil || cerr != nil {
		t.Fatalf("fallback read/close: %v / %v", err, cerr)
	}
	if !bytes.Equal(got2, payload[2048:2348]) || bf2.Entry.Size != int64(len(payload)) {
		t.Fatalf("fallback slice mismatch: len=%d size=%d", len(got2), bf2.Entry.Size)
	}
	if srv.fileGetCalls.Load() != beforeFallback+1 {
		t.Fatalf("fallback GET /files calls = %d, want 1", srv.fileGetCalls.Load()-beforeFallback)
	}
	// Zero-length and out-of-bounds reads short-circuit before calling helper or GET /files.
	for _, tc := range []struct{ off, len int64 }{{0, 0}, {int64(len(payload)), 10}} {
		bfEmpty, err := br2.OpenFileRange(ctx, tg2.Path, tc.off, tc.len)
		if err != nil {
			t.Fatalf("OpenFileRange(%d, %d): %v", tc.off, tc.len, err)
		}
		gotEmpty, err := io.ReadAll(bfEmpty)
		if cerr := bfEmpty.Close(); err != nil || cerr != nil {
			t.Fatalf("empty read/close: %v / %v", err, cerr)
		}
		if len(gotEmpty) != 0 || bfEmpty.Entry.Size != int64(len(payload)) {
			t.Fatalf("empty(%d, %d): len=%d size=%d", tc.off, tc.len, len(gotEmpty), bfEmpty.Entry.Size)
		}
	}
	if srv.fileGetCalls.Load() != beforeFallback+1 {
		t.Fatalf("short-circuit GET /files calls = %d, want 1", srv.fileGetCalls.Load()-beforeFallback)
	}
	if _, err := br2.OpenFileRange(ctx, tg2.Path, -1, 10); err == nil {
		t.Fatal("want error for negative offset")
	}
}
