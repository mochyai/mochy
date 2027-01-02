//go:build darwin || linux

package execenv_test

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/mochyai/mochy/internal/execenv"
)

func TestBrowserRefusesSymlinkToVirtualFS(t *testing.T) {
	h := startInprocTreeEnv(t, 1<<20, nil)
	br, err := h.world.Browser(t.Context())
	if err != nil || br == nil {
		t.Fatalf("machine world Browser = (%v, %v), want non-nil", br, err)
	}
	root := h.root

	// /dev exists on both macOS and Linux; a symlink inside root pointing to /dev
	// or /dev/null must be refused via EvalSymlinks RealPath enforcement.
	devLink := filepath.Join(root, "dev-link")
	if err := os.Symlink("/dev", devLink); err != nil {
		t.Fatal(err)
	}
	nullLink := filepath.Join(root, "null-link")
	if err := os.Symlink("/dev/null", nullLink); err != nil {
		t.Fatal(err)
	}

	if _, _, err := br.ListFiles(t.Context(), devLink, 10); !errors.Is(err, execenv.ErrPathRefused) {
		t.Fatalf("ListFiles(symlink -> /dev) = %v, want ErrPathRefused", err)
	}
	if _, err := br.OpenFile(t.Context(), nullLink); !errors.Is(err, execenv.ErrPathRefused) {
		t.Fatalf("OpenFile(symlink -> /dev/null) = %v, want ErrPathRefused", err)
	}
	if _, err := br.OpenFile(t.Context(), filepath.Join(devLink, "nonexistent")); !errors.Is(err, execenv.ErrPathRefused) {
		t.Fatalf("OpenFile(symlink -> /dev/nonexistent) = %v, want ErrPathRefused", err)
	}
}

func TestBrowserOpenFileRange(t *testing.T) {
	h := startInprocTreeEnv(t, 1<<20, nil)
	br, err := h.world.Browser(t.Context())
	if err != nil || br == nil {
		t.Fatalf("machine world Browser = (%v, %v), want non-nil", br, err)
	}
	payload := bytes.Repeat([]byte("0123456789abcdef"), 16<<10) // 256 KiB
	fpath := filepath.Join(h.root, "range.bin")
	if err := os.WriteFile(fpath, payload, 0o644); err != nil {
		t.Fatal(err)
	}

	// Non-zero offset and bounded length reads exact slice without reading from byte 0.
	bf, err := br.OpenFileRange(t.Context(), fpath, 100<<10, 4096)
	if err != nil {
		t.Fatalf("OpenFileRange: %v", err)
	}
	got, err := io.ReadAll(bf)
	if cerr := bf.Close(); err != nil || cerr != nil {
		t.Fatalf("read/close = %v / %v", err, cerr)
	}
	if bf.Entry.Size != int64(len(payload)) {
		t.Fatalf("Entry.Size = %d, want %d", bf.Entry.Size, len(payload))
	}
	if !bytes.Equal(got, payload[100<<10:100<<10+4096]) {
		t.Fatalf("range bytes mismatch (got %d bytes)", len(got))
	}

	// Zero-length open returns metadata and empty body.
	bf0, err := br.OpenFileRange(t.Context(), fpath, 0, 0)
	if err != nil {
		t.Fatalf("OpenFileRange(0, 0): %v", err)
	}
	got0, err := io.ReadAll(bf0)
	if cerr := bf0.Close(); err != nil || cerr != nil || len(got0) != 0 || bf0.Entry.Size != int64(len(payload)) {
		t.Fatalf("zero-len = (len=%d size=%d err=%v cerr=%v)", len(got0), bf0.Entry.Size, err, cerr)
	}

	// Negative offset refused.
	if _, err := br.OpenFileRange(t.Context(), fpath, -1, 10); err == nil {
		t.Fatal("want error for negative offset")
	}
}
