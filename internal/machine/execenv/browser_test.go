//go:build darwin || linux

package execenv_test

import (
	"errors"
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
