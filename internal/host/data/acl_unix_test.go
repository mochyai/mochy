//go:build unix

package data

import (
	"os"
	"path/filepath"
	"testing"
)

func mode(t *testing.T, d *Dir, name string) os.FileMode {
	t.Helper()
	fi, err := os.Stat(filepath.Join(d.path, name))
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

func assertPrivateFile(t *testing.T, d *Dir, name string) {
	t.Helper()
	if m := mode(t, d, name); m != 0o600 {
		t.Fatalf("%s mode = %v, want 0600", name, m)
	}
}

func TestOpenTightensExistingDirPermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "existing-state")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); err != nil {
		t.Fatalf("Open(existing 0755 dir) = %v", err)
	}
	fi, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if perm := fi.Mode().Perm(); perm != 0o700 {
		t.Fatalf("existing dir perm after Open = %04o, want 0700", perm)
	}

	filePath := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(filePath, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(filePath); err == nil {
		t.Fatal("Open on a regular file must fail")
	}
}
