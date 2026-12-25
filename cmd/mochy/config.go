package main

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"os"

	"github.com/mochyai/mochy/internal/machine/transport/wsclient"
)

// config is the persisted client state. The private key lives in a separate
// 0600 file so config.json can be inspected without exposing it.
type config = wsclient.StoredPairing

// errLocked means another mochy already serves this config.
var errLocked = fmt.Errorf("another mochy is already running for this configuration (stop it first, or set MOCHY_HOME to pair a separate one): %w", wsclient.ErrDirLocked)

// errNotPaired: no machine in the config. The server may still be known, from
// an earlier pairing that was revoked.
var errNotPaired = wsclient.ErrNotPaired

func configDir() (string, error) {
	return wsclient.DefaultDir(os.Getenv)
}

// migrateLegacyConfig moves the config dir of the client's former name,
// eino-machine, to mochy's, so a paired computer stays paired. It does nothing
// once the mochy dir exists, or when MOCHY_HOME picks the dir.
func migrateLegacyConfig() error {
	return wsclient.MigrateLegacyDir(os.Getenv)
}

// loadConfig returns the pairing and its key. When not paired it returns the
// config anyway, for the server it remembers, with an errNotPaired error.
func loadConfig() (*config, ed25519.PrivateKey, error) {
	dir, err := configDir()
	if err != nil {
		return nil, nil, err
	}
	cfg, key, err := wsclient.LoadPairing(dir)
	if errors.Is(err, wsclient.ErrNotPaired) {
		return cfg, nil, notPaired(cfg)
	}
	return cfg, key, err
}

// lockConfigWithYield takes the single-instance lock for the config dir,
// asking Mochy desktop to yield cleanly when it currently holds the shared
// directory. The lock is held until the returned file is closed or the process
// exits.
func lockConfigWithYield(ctx context.Context, takeover bool) (*os.File, error) {
	dir, err := configDir()
	if err != nil {
		return nil, err
	}
	f, err := wsclient.AcquireDirLock(ctx, dir, takeover)
	if errors.Is(err, wsclient.ErrDirLocked) {
		return nil, errLocked
	}
	return f, err
}

// commitPairing persists a finalized pairing atomically via wsclient.
func commitPairing(cfg *config, key ed25519.PrivateKey) error {
	dir, err := configDir()
	if err != nil {
		return err
	}
	return wsclient.CommitPairing(dir, cfg, key)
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
	dir, err := configDir()
	if err != nil {
		return err
	}
	return wsclient.ClearPairing(dir, machineID)
}

func removeState(ctx context.Context, takeover bool) error {
	dir, err := configDir()
	if err != nil {
		return err
	}
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	lock, err := lockConfigWithYield(ctx, takeover)
	if err != nil {
		return err
	}
	defer lock.Close()
	return wsclient.RemovePairing(dir)
}

// normalizeServer validates the origin. Plain http is only allowed for
// loopback so the key exchange can never run in clear text over a network.
func normalizeServer(raw string) (string, error) {
	return wsclient.NormalizeServer(raw)
}
