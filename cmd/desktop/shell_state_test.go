//go:build darwin || linux || windows

package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/machine/transport/wsclient"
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

func TestRemoteServerDirIsolatedPerServer(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	a := remoteServerDir(dir, "https://one.example.com")
	b := remoteServerDir(dir, "https://two.example.com")
	localDir := filepath.Join(dir, "exec")
	if a == b || a == localDir || b == localDir {
		t.Fatalf("dirs not isolated: a=%q b=%q local=%q", a, b, localDir)
	}
	if !strings.HasPrefix(a, filepath.Join(dir, remoteExecRoot)+string(filepath.Separator)) {
		t.Fatalf("remoteServerDir = %q, want under %s", a, remoteExecRoot)
	}
}

func TestPairingDirForServerSingleSourceOfTruth(t *testing.T) {
	t.Parallel()
	stateDir := t.TempDir()
	cliDir := filepath.Join(t.TempDir(), "cli")
	const srvA = "https://a.example.com"
	const srvB = "https://b.example.com"

	// Without cliDir, always uses isolated per-server dir.
	dir, shared := pairingDirForServer(stateDir, "", srvA)
	if shared || dir != remoteServerDir(stateDir, srvA) {
		t.Fatalf("no cliDir: got (%q, %v), want isolated", dir, shared)
	}

	// Empty cliDir is shared for srvA.
	dir, shared = pairingDirForServer(stateDir, cliDir, srvA)
	if !shared || dir != cliDir {
		t.Fatalf("empty cliDir: got (%q, %v), want (%q, true)", dir, shared, cliDir)
	}

	// When cliDir holds srvA pairing, srvA uses cliDir and srvB stays isolated.
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := wsclient.CommitPairing(cliDir, &wsclient.StoredPairing{
		Server:    srvA,
		MachineID: "mach-a",
		Name:      "Mac A",
	}, key); err != nil {
		t.Fatal(err)
	}
	dirA, sharedA := pairingDirForServer(stateDir, cliDir, srvA)
	if !sharedA || dirA != cliDir {
		t.Fatalf("srvA with cliDir bound to srvA: got (%q, %v)", dirA, sharedA)
	}
	dirB, sharedB := pairingDirForServer(stateDir, cliDir, srvB)
	if sharedB || dirB != remoteServerDir(stateDir, srvB) {
		t.Fatalf("srvB with cliDir bound to srvA: got (%q, %v), want isolated", dirB, sharedB)
	}
}

func TestMigrateLegacyCLIDirRunsBeforeOpenLog(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("AppData", filepath.Join(home, "AppData", "Roaming"))
	t.Setenv("MOCHY_HOME", "")
	t.Setenv(StateDirEnv, "")

	cfgBase, err := os.UserConfigDir()
	if err != nil {
		t.Fatalf("UserConfigDir: %v", err)
	}
	legacyDir := filepath.Join(cfgBase, "eino-machine")
	if err := os.MkdirAll(legacyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyDir, "config.json"), []byte(`{"server":"https://legacy.example.com"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	stateDir := defaultStateDir(os.Getenv)
	if err := migrateLegacyCLIDir(stateDir, os.Getenv); err != nil {
		t.Fatalf("migrateLegacyCLIDir: %v", err)
	}
	closeLog, err := openLog(stateDir, "info", "text")
	if err != nil {
		t.Fatalf("openLog: %v", err)
	}
	t.Cleanup(func() { _ = closeLog() })

	migratedCfg := filepath.Join(cfgBase, "mochy", "config.json")
	if _, err := os.Stat(migratedCfg); err != nil {
		t.Fatalf("legacy config.json was not migrated before openLog: %v", err)
	}
	if _, err := os.Stat(logFile(stateDir)); err != nil {
		t.Fatalf("desktop log missing after openLog: %v", err)
	}
}
