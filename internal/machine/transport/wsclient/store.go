package wsclient

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

const legacyKeyFile = "key"

var (
	// ErrDirLocked reports that another process holds the exclusive OS lock on
	// the pairing directory.
	ErrDirLocked = errors.New("pairing directory is locked by another process")
	// ErrNotPaired reports that no paired machine identity is stored in the
	// directory. LoadPairing still returns any remembered Server in the pairing.
	ErrNotPaired = errors.New("not paired")
)

// StoredPairing is the persisted pairing state stored in <dir>/config.json.
// Its private key lives in a separate 0600 file so config.json can be
// inspected without exposing key material.
type StoredPairing struct {
	Server    string `json:"server"`
	MachineID string `json:"machine_id"`
	Name      string `json:"name,omitempty"`
	KeyFile   string `json:"key_file,omitempty"`
}

// DefaultDir returns MOCHY_HOME when set, otherwise <UserConfigDir>/mochy.
func DefaultDir(getenv func(string) string) (string, error) {
	if getenv != nil {
		if dir := getenv("MOCHY_HOME"); dir != "" {
			return dir, nil
		}
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "mochy"), nil
}

// ExecDir returns the hostexec state directory under the pairing directory.
func ExecDir(dir string) string {
	return filepath.Join(dir, "exec")
}

// MigrateLegacyDir moves <UserConfigDir>/eino-machine to <UserConfigDir>/mochy
// when MOCHY_HOME is unset and the target directory does not exist yet.
func MigrateLegacyDir(getenv func(string) string) error {
	if getenv != nil && getenv("MOCHY_HOME") != "" {
		return nil
	}
	dir, err := DefaultDir(getenv)
	if err != nil {
		return err
	}
	legacy := filepath.Join(filepath.Dir(dir), "eino-machine")
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if _, err := os.Stat(legacy); err != nil {
		return nil
	}
	if err := os.Rename(legacy, dir); err != nil {
		return fmt.Errorf("move the old eino-machine config to %s (stop any running eino-machine first): %w", dir, err)
	}
	return nil
}

// LoadPairing reads <dir>/config.json and its Ed25519 private key. When
// config.json is absent or MachineID is empty, it returns the parsed
// StoredPairing (retaining any remembered Server) alongside ErrNotPaired.
func LoadPairing(dir string) (*StoredPairing, ed25519.PrivateKey, error) {
	var cfg StoredPairing
	data, err := os.ReadFile(filepath.Join(dir, "config.json"))
	switch {
	case errors.Is(err, os.ErrNotExist):
		return &cfg, nil, ErrNotPaired
	case err != nil:
		return nil, nil, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, nil, fmt.Errorf("parse config: %w", err)
	}
	if cfg.MachineID == "" {
		return &cfg, nil, ErrNotPaired
	}
	name := cfg.KeyFile
	if name == "" {
		name = legacyKeyFile
	}
	if !validKeyFile(name) {
		return nil, nil, fmt.Errorf("config: invalid key_file %q", name)
	}
	key, err := readKey(filepath.Join(dir, name))
	if err != nil {
		return nil, nil, err
	}
	return &cfg, key, nil
}

// CommitPairing persists a finalized pairing atomically: first the 0600 seed
// file <dir>/key-<MachineID>, then <dir>/config.json pointing to it, then any
// older key* files in dir are removed.
func CommitPairing(dir string, p *StoredPairing, key ed25519.PrivateKey) error {
	if p == nil {
		return errors.New("nil pairing")
	}
	if len(key) != ed25519.PrivateKeySize {
		return errors.New("invalid ed25519 private key")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	p.KeyFile = "key-" + p.MachineID
	if !validKeyFile(p.KeyFile) {
		return fmt.Errorf("server returned an invalid machine id %q", p.MachineID)
	}
	if err := writeFileAtomic(filepath.Join(dir, p.KeyFile), key.Seed(), 0o600); err != nil {
		return err
	}
	if err := writePairingConfig(dir, p); err != nil {
		return err
	}
	return removeKeys(dir, p.KeyFile)
}

// ClearPairing drops a revoked machine's id and key while preserving its
// remembered Server. If a newer pairing with another MachineID is present, it
// is left untouched.
func ClearPairing(dir, machineID string) error {
	cfg, _, err := LoadPairing(dir)
	if err != nil || cfg.MachineID != machineID {
		return nil
	}
	if err := writePairingConfig(dir, &StoredPairing{Server: cfg.Server}); err != nil {
		return err
	}
	return removeKeys(dir, "")
}

// RemovePairing deletes config.json first and then every key* file in dir.
func RemovePairing(dir string) error {
	if err := os.Remove(filepath.Join(dir, "config.json")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return removeKeys(dir, "")
}

// LockDir acquires an exclusive non-blocking OS lock on <dir>/lock, creating
// dir on demand. The lock is released when the returned file is closed or the
// process exits.
func LockDir(dir string) (*os.File, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lockFile(f); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// TrySavePairingIfUnlocked acquires LockDir(dir), returning (false, nil) if
// another process holds the lock; otherwise it runs fn under the lock and
// releases it before returning.
func TrySavePairingIfUnlocked(dir string, fn func() error) (bool, error) {
	f, err := LockDir(dir)
	if errors.Is(err, ErrDirLocked) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	if err := fn(); err != nil {
		return true, err
	}
	return true, nil
}

func writePairingConfig(dir string, p *StoredPairing) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(dir, "config.json"), data, 0o600)
}

func removeKeys(dir, keep string) error {
	matches, err := filepath.Glob(filepath.Join(dir, "key*"))
	if err != nil {
		return err
	}
	for _, m := range matches {
		if filepath.Base(m) == keep {
			continue
		}
		if err := os.Remove(m); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func validKeyFile(name string) bool {
	if name == "" || len(name) > 128 || name == "." || name == ".." {
		return false
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
			return false
		}
	}
	return true
}

func readKey(path string) (ed25519.PrivateKey, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("read key: %w", err)
	}
	// Windows reports no permission bits; the user's profile ACL guards the key.
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("key file %s is accessible by other users (mode %o); run chmod 600", path, info.Mode().Perm())
	}
	seed, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("key file %s is corrupt", path)
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil { // on disk before the rename publishes it
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
