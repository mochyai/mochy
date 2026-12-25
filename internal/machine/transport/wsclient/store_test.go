package wsclient

import (
	"bytes"
	"crypto/ed25519"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestStoreCommitLoadClearRemove(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	// Missing config returns ErrNotPaired.
	if p, key, err := LoadPairing(dir); !errors.Is(err, ErrNotPaired) || p == nil || key != nil {
		t.Fatalf("empty LoadPairing = (%+v, %v, %v), want ErrNotPaired", p, key, err)
	}

	key1, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	key2, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}

	p1 := &StoredPairing{Server: "https://mochy.example.com", MachineID: "m-1", Name: "Work Mac"}
	if err := CommitPairing(dir, p1, key1); err != nil {
		t.Fatal(err)
	}
	if p1.KeyFile != "key-m-1" {
		t.Fatalf("KeyFile = %q, want key-m-1", p1.KeyFile)
	}
	loaded, gotKey, err := LoadPairing(dir)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Server != p1.Server || loaded.MachineID != "m-1" || loaded.Name != "Work Mac" || !bytes.Equal(gotKey.Seed(), key1.Seed()) {
		t.Fatalf("loaded = %+v, key match = %v", loaded, bytes.Equal(gotKey.Seed(), key1.Seed()))
	}
	if runtime.GOOS != "windows" {
		for _, name := range []string{"config.json", "key-m-1"} {
			info, err := os.Stat(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm() != 0o600 {
				t.Fatalf("%s mode = %o, want 0600", name, info.Mode().Perm())
			}
		}
	}

	// Re-committing rotates key and cleans up superseded key file.
	p2 := &StoredPairing{Server: "https://mochy.example.com", MachineID: "m-2", Name: "Work Mac 2"}
	if err := CommitPairing(dir, p2, key2); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "key-m-1")); !os.IsNotExist(err) {
		t.Fatalf("old key-m-1 still exists: %v", err)
	}

	// ClearPairing with mismatched machineID leaves newer pairing intact.
	if err := ClearPairing(dir, "m-1"); err != nil {
		t.Fatal(err)
	}
	if loaded, _, err := LoadPairing(dir); err != nil || loaded.MachineID != "m-2" {
		t.Fatalf("mismatched ClearPairing affected newer pairing: %+v %v", loaded, err)
	}

	// ClearPairing with matching machineID drops key & machineID but keeps Server.
	if err := ClearPairing(dir, "m-2"); err != nil {
		t.Fatal(err)
	}
	cleared, key, err := LoadPairing(dir)
	if !errors.Is(err, ErrNotPaired) || key != nil || cleared.Server != "https://mochy.example.com" || cleared.MachineID != "" {
		t.Fatalf("after ClearPairing = (%+v, %v, %v)", cleared, key, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "key-m-2")); !os.IsNotExist(err) {
		t.Fatalf("cleared key-m-2 still exists: %v", err)
	}

	// Commit again then RemovePairing deletes both config.json and key files.
	if err := CommitPairing(dir, &StoredPairing{Server: "https://mochy.example.com", MachineID: "m-3"}, key1); err != nil {
		t.Fatal(err)
	}
	if err := RemovePairing(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "config.json")); !os.IsNotExist(err) {
		t.Fatalf("config.json still exists after RemovePairing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "key-m-3")); !os.IsNotExist(err) {
		t.Fatalf("key-m-3 still exists after RemovePairing: %v", err)
	}
	if got := ExecDir(dir); got != filepath.Join(dir, "exec") {
		t.Fatalf("ExecDir = %q, want %q", got, filepath.Join(dir, "exec"))
	}
}

func TestLoadPairingRejectsUnsafeKeyPermissionsAndTraversal(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	key, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	if err := CommitPairing(dir, &StoredPairing{Server: "https://x.example", MachineID: "m-1"}, key); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		keyPath := filepath.Join(dir, "key-m-1")
		if err := os.Chmod(keyPath, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, _, err := LoadPairing(dir); err == nil || !strings.Contains(err.Error(), "chmod 600") {
			t.Fatalf("unsafe key perm err = %v, want chmod 600 message", err)
		}
		if err := os.Chmod(keyPath, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Legacy empty key_file defaults to "key".
	if err := os.WriteFile(filepath.Join(dir, "key"), key.Seed(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"server":"https://x.example","machine_id":"m-1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, got, err := LoadPairing(dir); err != nil || !bytes.Equal(got.Seed(), key.Seed()) {
		t.Fatalf("legacy key file load = %v", err)
	}
	// Path traversal key_file rejected.
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"server":"https://x.example","machine_id":"m-1","key_file":"../escape"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadPairing(dir); err == nil || !strings.Contains(err.Error(), "invalid key_file") {
		t.Fatalf("traversal key_file err = %v", err)
	}
	// Invalid ed25519 key rejected by CommitPairing.
	if err := CommitPairing(dir, &StoredPairing{Server: "https://x.example", MachineID: "m-2"}, ed25519.PrivateKey("short")); err == nil {
		t.Fatal("expected error for short key")
	}
}

func TestDefaultDirAndMigrateLegacyDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("AppData", filepath.Join(home, "AppData"))
	base, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}

	none := func(string) string { return "" }
	legacy := filepath.Join(base, "eino-machine")
	if err := os.MkdirAll(legacy, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "config.json"), []byte(`{"server":"https://old"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// MOCHY_HOME bypasses migration and overrides DefaultDir.
	custom := t.TempDir()
	withHome := func(k string) string {
		if k == "MOCHY_HOME" {
			return custom
		}
		return ""
	}
	if err := MigrateLegacyDir(withHome); err != nil {
		t.Fatal(err)
	}
	if got, err := DefaultDir(withHome); err != nil || got != custom {
		t.Fatalf("DefaultDir(MOCHY_HOME) = (%q, %v), want %q", got, err, custom)
	}
	if _, err := os.Stat(legacy); err != nil {
		t.Fatalf("legacy dir moved while MOCHY_HOME set: %v", err)
	}

	// Without MOCHY_HOME, MigrateLegacyDir renames eino-machine -> mochy.
	if err := MigrateLegacyDir(none); err != nil {
		t.Fatal(err)
	}
	target, err := DefaultDir(none)
	if err != nil || target != filepath.Join(base, "mochy") {
		t.Fatalf("DefaultDir = (%q, %v)", target, err)
	}
	if raw, err := os.ReadFile(filepath.Join(target, "config.json")); err != nil || string(raw) != `{"server":"https://old"}` {
		t.Fatalf("migrated config.json = (%q, %v)", raw, err)
	}
}

func TestLockDirAndTrySavePairingIfUnlocked(t *testing.T) {
	if os.Getenv("WSCLIENT_LOCK_CHILD") == "1" {
		dir := os.Getenv("WSCLIENT_LOCK_DIR")
		if _, err := LockDir(dir); errors.Is(err, ErrDirLocked) {
			os.Exit(3)
		} else if err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}

	dir := filepath.Join(t.TempDir(), "nested")
	held, err := LockDir(dir)
	if err != nil {
		t.Fatal(err)
	}

	// Same-process contention returns ErrDirLocked.
	if _, err := LockDir(dir); !errors.Is(err, ErrDirLocked) {
		t.Fatalf("second LockDir = %v, want ErrDirLocked", err)
	}

	// TrySavePairingIfUnlocked skips fn and returns (false, nil) while locked.
	ran := false
	ok, err := TrySavePairingIfUnlocked(dir, func() error { ran = true; return nil })
	if ok || err != nil || ran {
		t.Fatalf("TrySavePairingIfUnlocked while locked = (%v, %v) ran=%v, want (false, nil, false)", ok, err, ran)
	}

	// Cross-process contention returns exit 3 (ErrDirLocked).
	cmd := exec.Command(os.Args[0], "-test.run=^TestLockDirAndTrySavePairingIfUnlocked$")
	cmd.Env = append(os.Environ(), "WSCLIENT_LOCK_CHILD=1", "WSCLIENT_LOCK_DIR="+dir)
	err = cmd.Run()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 3 {
		t.Fatalf("child lock check = %v, want exit 3", err)
	}

	// Releasing lock lets TrySavePairingIfUnlocked run fn and return (true, nil).
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	ok, err = TrySavePairingIfUnlocked(dir, func() error { ran = true; return nil })
	if !ok || err != nil || !ran {
		t.Fatalf("TrySavePairingIfUnlocked after unlock = (%v, %v) ran=%v, want (true, nil, true)", ok, err, ran)
	}
}
