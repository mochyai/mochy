package main

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/mochyai/mochy/internal/machine/transport/wsclient"
)

// config is the persisted client state. The private key lives in a separate
// 0600 file so config.json can be inspected without exposing it.
type config struct {
	Server    string `json:"server"` // origin, e.g. https://devops.example.com
	MachineID string `json:"machine_id"`
	Name      string `json:"name,omitempty"`
	// KeyFile names the key file in the config dir. Each pairing writes its
	// own, so the atomic config write is the single commit point: a crash
	// before it leaves the old config and its key intact. Empty means "key",
	// the name used before key files were per machine.
	KeyFile string `json:"key_file,omitempty"`
}

const legacyKeyFile = "key"

// errLocked means another mochy already serves this config.
var errLocked = errors.New("another mochy is already running for this configuration (stop it first, or set MOCHY_HOME to pair a separate one)")

// errNotPaired: no machine in the config. The server may still be known, from
// an earlier pairing that was revoked.
var errNotPaired = errors.New("not paired")

func configDir() (string, error) {
	if dir := os.Getenv("MOCHY_HOME"); dir != "" {
		return dir, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "mochy"), nil
}

// migrateLegacyConfig moves the config dir of the client's former name,
// eino-machine, to mochy's, so a paired computer stays paired. It does nothing
// once the mochy dir exists, or when MOCHY_HOME picks the dir.
func migrateLegacyConfig() error {
	if os.Getenv("MOCHY_HOME") != "" {
		return nil
	}
	dir, err := configDir()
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

// loadConfig returns the pairing and its key. When not paired it returns the
// config anyway, for the server it remembers, with an errNotPaired error.
func loadConfig() (*config, ed25519.PrivateKey, error) {
	dir, err := configDir()
	if err != nil {
		return nil, nil, err
	}
	var cfg config
	data, err := os.ReadFile(filepath.Join(dir, "config.json"))
	switch {
	case errors.Is(err, os.ErrNotExist):
		return &cfg, nil, notPaired(&cfg)
	case err != nil:
		return nil, nil, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, nil, fmt.Errorf("parse config: %w", err)
	}
	if cfg.MachineID == "" {
		return &cfg, nil, notPaired(&cfg)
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

// lockConfig takes the single-instance lock for the config dir. The lock is
// held until the returned file is closed or the process exits.
func lockConfig() (*os.File, error) {
	dir, err := configDir()
	if err != nil {
		return nil, err
	}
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

func saveConfig(cfg *config) error {
	dir, err := configDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(dir, "config.json"), data, 0o600)
}

// commitPairing persists a finalized pairing: first the machine's own key
// file, then config.json pointing at it (the commit point), then the old key
// files are removed. A crash at any step leaves a config whose key exists.
func commitPairing(cfg *config, key ed25519.PrivateKey) error {
	dir, err := configDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	cfg.KeyFile = "key-" + cfg.MachineID
	if !validKeyFile(cfg.KeyFile) {
		return fmt.Errorf("server returned an invalid machine id %q", cfg.MachineID)
	}
	if err := writeFileAtomic(filepath.Join(dir, cfg.KeyFile), key.Seed(), 0o600); err != nil {
		return err
	}
	if err := saveConfig(cfg); err != nil {
		return err
	}
	return removeKeys(dir, cfg.KeyFile)
}

// removeKeys deletes every key file in dir except keep (empty: all of them),
// including key.pending left by older releases.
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

// validKeyFile accepts plain file names only, so a config cannot point the
// client at a file outside its dir.
func validKeyFile(name string) bool {
	if name == "" || len(name) > 128 {
		return false
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
			return false
		}
	}
	return name != "." && name != ".."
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

func notPaired(cfg *config) error {
	if cfg.Server != "" {
		return fmt.Errorf("%w: run `mochy` to pair with %s", errNotPaired, cfg.Server)
	}
	return fmt.Errorf("%w: run `mochy --server <url>` to pair", errNotPaired)
}

// clearPairing drops a revoked machine's id and key but keeps the server, so
// running mochy again pairs anew. A pairing made meanwhile, for another
// machine id, is left alone.
func clearPairing(machineID string) error {
	cfg, _, err := loadConfig()
	if err != nil || cfg.MachineID != machineID {
		return nil
	}
	if err := saveConfig(&config{Server: cfg.Server}); err != nil {
		return err
	}
	dir, err := configDir()
	if err != nil {
		return err
	}
	return removeKeys(dir, "")
}

func removeState() error {
	dir, err := configDir()
	if err != nil {
		return err
	}
	// Config first: without it nothing points at a key any more.
	if err := os.Remove(filepath.Join(dir, "config.json")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return removeKeys(dir, "")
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

// normalizeServer validates the origin. Plain http is only allowed for
// loopback so the key exchange can never run in clear text over a network.
func normalizeServer(raw string) (string, error) {
	return wsclient.NormalizeServer(raw)
}
