//go:build darwin || linux || windows

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/mochyai/mochy/internal/kernel/atomicfile"
	"github.com/mochyai/mochy/internal/machine/transport/wsclient"
)

type shellMode string

const (
	modeWeb   shellMode = "web"
	modeLocal shellMode = "local"
)

const (
	shellStateFile = "shell.json"
	remoteExecRoot = "remote-exec"
)

// shellState is the persisted desktop shell configuration stored atomically at
// <stateDir>/shell.json with mode 0600. Machine pairings live solely in
// wsclient pairing directories (no mirror is kept in shell.json).
type shellState struct {
	Mode             shellMode       `json:"mode"`
	Locale           string          `json:"locale,omitempty"`
	Theme            string          `json:"theme,omitempty"`
	WebURL           string          `json:"web_url,omitempty"`
	ExecutorEnabled  bool            `json:"executor_enabled"`
	AutoPairPrompted map[string]bool `json:"auto_pair_prompted,omitempty"`
}

func normalizeStoredTheme(raw string) string {
	switch raw {
	case "light", "dark":
		return raw
	default:
		return ""
	}
}

func (s *shellState) ensureMaps() {
	if s.AutoPairPrompted == nil {
		s.AutoPairPrompted = map[string]bool{}
	}
}

func shellStatePath(stateDir string) string {
	return filepath.Join(stateDir, shellStateFile)
}

// remoteServerDir returns an isolated per-server wsclient directory for the
// embedded remote executor (holding config.json, key-<id>, and exec/),
// separate from local mode's stateDir/exec and cmd/mochy's UserConfigDir/mochy.
func remoteServerDir(stateDir, serverOrigin string) string {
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
		if loc, ok := parseStoredLocale(st.Locale); ok {
			st.Locale = string(loc)
		} else {
			st.Locale = ""
		}
		st.Theme = normalizeStoredTheme(st.Theme)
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
	return atomicfile.Write(shellStatePath(stateDir), data, 0o600)
}

// bootstrapShell resolves the built-in default URL, loads or initializes
// shell.json, resolves any shared CLI directory, and adopts an initial CLI
// server URL when no URL is configured yet.
func bootstrapShell(stateDir string, cfg config, getenv func(string) string) (*shellState, string, string, error) {
	defURL := resolvedDefaultWebURL()
	cliDir := resolveSharedCLIDir(stateDir, getenv)
	initialURL := cfg.WebURL
	if initialURL == "" {
		initialURL = defURL
	}
	var cliServer string
	if initialURL == "" && cliDir != "" {
		cliServer = readInitialCLIServer(cliDir)
		initialURL = cliServer
	}
	st, err := loadOrInitShellState(stateDir, initialURL)
	if err != nil {
		return nil, "", "", err
	}
	if cliServer != "" && st.WebURL == "" {
		st.WebURL = cliServer
		if serr := saveShellState(stateDir, st); serr != nil {
			slog.Warn("desktop: save initial web url from cli dir", "err", serr)
		}
	}
	return st, cliDir, defURL, nil
}
