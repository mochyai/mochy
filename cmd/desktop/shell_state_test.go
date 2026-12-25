//go:build darwin || linux || windows

package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestLoadOrInitShellStateFirstRun(t *testing.T) {
	t.Parallel()

	t.Run("fresh install defaults to web mode", func(t *testing.T) {
		dir := t.TempDir()
		st, err := loadOrInitShellState(dir, "https://mochy.example.com/")
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode != modeWeb {
			t.Fatalf("Mode = %q, want %q", st.Mode, modeWeb)
		}
		if st.WebURL != "https://mochy.example.com" {
			t.Fatalf("WebURL = %q, want normalized origin", st.WebURL)
		}
		if !st.ExecutorEnabled {
			t.Fatal("ExecutorEnabled = false, want true")
		}
		info, err := os.Stat(shellStatePath(dir))
		if err != nil {
			t.Fatalf("shell.json not persisted: %v", err)
		}
		if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			t.Fatalf("shell.json mode = %o, want 0600", info.Mode().Perm())
		}
	})

	t.Run("legacy store.db falls back to local mode", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "store.db"), []byte("sqlite"), 0o600); err != nil {
			t.Fatal(err)
		}
		st, err := loadOrInitShellState(dir, "https://mochy.example.com")
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode != modeLocal {
			t.Fatalf("Mode = %q, want %q", st.Mode, modeLocal)
		}
		if st.WebURL != "https://mochy.example.com" {
			t.Fatalf("WebURL = %q, want https://mochy.example.com", st.WebURL)
		}
		if !st.ExecutorEnabled {
			t.Fatal("ExecutorEnabled = false, want true")
		}
	})

	t.Run("existing shell.json preserved", func(t *testing.T) {
		dir := t.TempDir()
		orig := &shellState{
			Mode:             modeWeb,
			WebURL:           "https://custom.example.com",
			ExecutorEnabled:  false,
			AutoPairPrompted: map[string]bool{"https://custom.example.com": true},
		}
		if err := saveShellState(dir, orig); err != nil {
			t.Fatal(err)
		}
		got, err := loadOrInitShellState(dir, "https://ignored.example.com")
		if err != nil {
			t.Fatal(err)
		}
		if got.Mode != modeWeb || got.WebURL != "https://custom.example.com" || got.ExecutorEnabled {
			t.Fatalf("loaded = %+v, want %+v", got, orig)
		}
		if !got.AutoPairPrompted["https://custom.example.com"] {
			t.Fatal("AutoPairPrompted not preserved")
		}
	})
}

func TestCommitLoadAndClearServerPairing(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	st, err := loadOrInitShellState(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	_, key1, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, key2, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	const srv = "https://mochy.example.com"
	if err := commitServerPairing(dir, st, srv, "mach-1", "My Mac", key1); err != nil {
		t.Fatal(err)
	}
	p, ok := st.Pairings[srv]
	if !ok || p.MachineID != "mach-1" || p.Name != "My Mac" || p.KeyFile != "key-mach-1" {
		t.Fatalf("pairing = %+v (ok=%v)", p, ok)
	}
	keyPath1 := filepath.Join(dir, pairingsDir, "key-mach-1")
	info, err := os.Stat(keyPath1)
	if err != nil {
		t.Fatalf("key file missing: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("key file perm = %o, want 0600", info.Mode().Perm())
	}
	loaded, err := loadServerKey(dir, p)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(loaded.Seed(), key1.Seed()) {
		t.Fatal("loaded key seed mismatch")
	}

	// Re-pairing rotates key and cleans up superseded key file.
	if err := commitServerPairing(dir, st, srv, "mach-2", "My Mac 2", key2); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(keyPath1); !os.IsNotExist(err) {
		t.Fatalf("superseded key file still exists: %v", err)
	}
	loaded2, err := loadServerKey(dir, st.Pairings[srv])
	if err != nil || !bytes.Equal(loaded2.Seed(), key2.Seed()) {
		t.Fatalf("loaded rotated key = %v", err)
	}

	// Clearing with mismatched machineID leaves newer pairing intact.
	if err := clearServerPairing(dir, st, srv, "mach-1"); err != nil {
		t.Fatal(err)
	}
	if _, ok := st.Pairings[srv]; !ok {
		t.Fatal("mismatched machineID cleared newer pairing")
	}

	// Clearing with matching machineID removes pairing and key file.
	if err := clearServerPairing(dir, st, srv, "mach-2"); err != nil {
		t.Fatal(err)
	}
	if _, ok := st.Pairings[srv]; ok {
		t.Fatal("pairing still present after clear")
	}
	if _, err := os.Stat(filepath.Join(dir, pairingsDir, "key-mach-2")); !os.IsNotExist(err) {
		t.Fatalf("cleared key file still exists: %v", err)
	}
}

func TestRemoteExecDirIsolatedPerServer(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	a := remoteExecDir(dir, "https://one.example.com")
	b := remoteExecDir(dir, "https://two.example.com")
	localDir := filepath.Join(dir, "exec")
	if a == b || a == localDir || b == localDir {
		t.Fatalf("dirs not isolated: a=%q b=%q local=%q", a, b, localDir)
	}
	if !strings.HasPrefix(a, filepath.Join(dir, remoteExecRoot)+string(filepath.Separator)) {
		t.Fatalf("remoteExecDir = %q, want under %s", a, remoteExecRoot)
	}
}
