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
