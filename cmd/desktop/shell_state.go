//go:build darwin || linux || windows

package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/mochyai/mochy/internal/machine/transport/wsclient"
)

type shellMode string

const (
	modeWeb   shellMode = "web"
	modeLocal shellMode = "local"
)

const (
	shellStateFile = "shell.json"
	pairingsDir    = "pairings"
	remoteExecRoot = "remote-exec"
)

// serverPairing holds one server's paired machine identity and its key file
// name under <stateDir>/pairings/.
type serverPairing struct {
	MachineID string `json:"machine_id"`
	Name      string `json:"name,omitempty"`
	KeyFile   string `json:"key_file"`
}

// shellState is the persisted desktop shell configuration stored atomically at
// <stateDir>/shell.json with mode 0600.
type shellState struct {
	Mode             shellMode                `json:"mode"`
	WebURL           string                   `json:"web_url,omitempty"`
	ExecutorEnabled  bool                     `json:"executor_enabled"`
	Pairings         map[string]serverPairing `json:"pairings,omitempty"`
	AutoPairPrompted map[string]bool          `json:"auto_pair_prompted,omitempty"`
}

func (s *shellState) ensureMaps() {
	if s.Pairings == nil {
		s.Pairings = map[string]serverPairing{}
	}
	if s.AutoPairPrompted == nil {
		s.AutoPairPrompted = map[string]bool{}
	}
}

func shellStatePath(stateDir string) string {
	return filepath.Join(stateDir, shellStateFile)
}

// remoteExecDir returns an isolated per-server world directory for the
// embedded remote hostexec executor, separate from local mode's stateDir/exec
// and cmd/mochy's UserConfigDir/mochy.
func remoteExecDir(stateDir, serverOrigin string) string {
	sum := sha256.Sum256([]byte(serverOrigin))
	return filepath.Join(stateDir, remoteExecRoot, hex.EncodeToString(sum[:8]))
}

// loadOrInitShellState loads <stateDir>/shell.json or initializes and persists
// it on first run. When shell.json does not exist yet:
//   - If <stateDir>/store.db already exists, fall back to modeLocal so legacy
//     desktop users keep their local environment seamlessly.
//   - Otherwise, fresh installs start in modeWeb with ExecutorEnabled: true.
func loadOrInitShellState(stateDir, initialWebURL string) (*shellState, error) {
	path := shellStatePath(stateDir)
	raw, err := os.ReadFile(path)
	if err == nil {
		var st shellState
		if err := json.Unmarshal(raw, &st); err != nil {
			return nil, fmt.Errorf("parse %s: %w", shellStateFile, err)
		}
		if st.Mode != modeWeb && st.Mode != modeLocal {
			st.Mode = modeWeb
		}
		if st.WebURL != "" {
			if norm, err := wsclient.NormalizeServer(st.WebURL); err == nil {
				st.WebURL = norm
			} else {
				st.WebURL = ""
			}
		}
		st.ensureMaps()
		return &st, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read %s: %w", shellStateFile, err)
	}

	mode := modeWeb
	if _, statErr := os.Stat(filepath.Join(stateDir, "store.db")); statErr == nil {
		mode = modeLocal
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return nil, fmt.Errorf("check store.db: %w", statErr)
	}
	webURL := ""
	if initialWebURL != "" {
		if norm, normErr := wsclient.NormalizeServer(initialWebURL); normErr == nil {
			webURL = norm
		}
	}
	st := &shellState{
		Mode:             mode,
		WebURL:           webURL,
		ExecutorEnabled:  true,
		Pairings:         map[string]serverPairing{},
		AutoPairPrompted: map[string]bool{},
	}
	if err := saveShellState(stateDir, st); err != nil {
		return nil, err
	}
	return st, nil
}

// saveShellState writes st atomically to <stateDir>/shell.json with mode 0600.
func saveShellState(stateDir string, st *shellState) error {
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return err
	}
	st.ensureMaps()
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writeFileAtomic(shellStatePath(stateDir), data, 0o600)
}

// commitServerPairing writes the 32-byte Ed25519 seed atomically under
// <stateDir>/pairings/key-<machineID> (0600), updates st.Pairings[server],
// commits shell.json atomically, and removes any superseded key file.
func commitServerPairing(stateDir string, st *shellState, server, machineID, name string, key ed25519.PrivateKey) error {
	keyFile := "key-" + machineID
	if !validKeyFile(keyFile) {
		return fmt.Errorf("invalid machine id %q", machineID)
	}
	if len(key) != ed25519.PrivateKeySize {
		return errors.New("invalid ed25519 private key")
	}
	pdir := filepath.Join(stateDir, pairingsDir)
	if err := os.MkdirAll(pdir, 0o700); err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(pdir, keyFile), key.Seed(), 0o600); err != nil {
		return err
	}
	st.ensureMaps()
	prev := st.Pairings[server]
	st.Pairings[server] = serverPairing{
		MachineID: machineID,
		Name:      name,
		KeyFile:   keyFile,
	}
	if err := saveShellState(stateDir, st); err != nil {
		return err
	}
	if prev.KeyFile != "" && prev.KeyFile != keyFile && !keyFileReferenced(st, prev.KeyFile) {
		if err := os.Remove(filepath.Join(pdir, prev.KeyFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(stderr, "desktop: remove superseded key %s: %v\n", prev.KeyFile, err)
		}
	}
	return nil
}

// loadServerKey reads and validates the 32-byte Ed25519 seed for pairing p.
func loadServerKey(stateDir string, p serverPairing) (ed25519.PrivateKey, error) {
	if !validKeyFile(p.KeyFile) {
		return nil, fmt.Errorf("invalid key_file %q", p.KeyFile)
	}
	path := filepath.Join(stateDir, pairingsDir, p.KeyFile)
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("stat key: %w", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("key file %s has unsafe permissions %o", path, info.Mode().Perm())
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

// clearServerPairing removes server's pairing from st (if machineID is empty
// or matches the stored pairing), commits shell.json first, then deletes its
// key file when unreferenced.
func clearServerPairing(stateDir string, st *shellState, server, machineID string) error {
	st.ensureMaps()
	prev, ok := st.Pairings[server]
	if !ok {
		return nil
	}
	if machineID != "" && prev.MachineID != machineID {
		return nil
	}
	delete(st.Pairings, server)
	if err := saveShellState(stateDir, st); err != nil {
		return err
	}
	if validKeyFile(prev.KeyFile) && !keyFileReferenced(st, prev.KeyFile) {
		path := filepath.Join(stateDir, pairingsDir, prev.KeyFile)
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func keyFileReferenced(st *shellState, keyFile string) bool {
	for _, p := range st.Pairings {
		if p.KeyFile == keyFile {
			return true
		}
	}
	return false
}

// validKeyFile accepts plain file names only so shell.json cannot point at a
// file outside <stateDir>/pairings/.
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
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
