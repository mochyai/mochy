//go:build darwin || linux || windows

package main

import (
	"crypto/ed25519"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"

	"github.com/mochyai/mochy/internal/machine/transport/wsclient"
)

func absOrClean(p string) string {
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(p)
}

func sameNormalizedServer(a, b string) bool {
	na, errA := wsclient.NormalizeServer(a)
	nb, errB := wsclient.NormalizeServer(b)
	return errA == nil && errB == nil && na == nb
}

// resolveSharedCLIDir returns the shared CLI pairing directory when Desktop is
// running against the default state directory (or MOCHY_HOME is explicitly
// set). Custom --state-dir / MOCHY_STATE_DIR runs without MOCHY_HOME return ""
// so isolated tests never read or mutate the host user's real config dir.
func resolveSharedCLIDir(stateDir string, getenv func(string) string) string {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	if h := strings.TrimSpace(getenv("MOCHY_HOME")); h != "" {
		return absOrClean(h)
	}
	def := absOrClean(defaultStateDir(func(string) string { return "" }))
	if strings.TrimSpace(getenv(StateDirEnv)) == "" && filepath.Base(def) == "desktop" && absOrClean(stateDir) == def {
		if err := wsclient.MigrateLegacyDir(getenv); err != nil {
			slog.Warn("desktop: migrate legacy cli dir", "err", err)
		}
		return filepath.Dir(def)
	}
	return ""
}

// syncInitialCLIDir adopts any existing CLI server/pairing from cliDir into
// shell.json on startup when cliDir is configured.
func syncInitialCLIDir(stateDir, cliDir, cfgWebURL, defWebURL string, st *shellState) {
	if cliDir == "" || st == nil {
		return
	}
	cliCfg, cliKey, err := wsclient.LoadPairing(cliDir)
	if cliCfg == nil || cliCfg.Server == "" {
		return
	}
	normServer, nerr := wsclient.NormalizeServer(cliCfg.Server)
	if nerr != nil {
		return
	}
	if st.WebURL == "" && cfgWebURL == "" && defWebURL == "" {
		st.WebURL = normServer
		if serr := saveShellState(stateDir, st); serr != nil {
			slog.Warn("desktop: save initial web url from cli dir", "err", serr)
		}
	}
	if err == nil && st.Pairings[normServer].MachineID != cliCfg.MachineID {
		if cerr := commitServerPairing(stateDir, st, normServer, cliCfg.MachineID, cliCfg.Name, cliKey); cerr != nil {
			slog.Warn("desktop: adopt initial cli pairing", "server", normServer, "err", cerr)
		}
	}
}

// resolveServerPairing resolves the machine identity, private key, and optional
// shared CLI directory to use for webURL, synchronizing between cliDir and
// shell.json whenever both refer to the same server.
func resolveServerPairing(stateDir, cliDir string, st *shellState, webURL string) (serverPairing, ed25519.PrivateKey, string, bool) {
	if cliDir != "" {
		cliCfg, cliKey, err := wsclient.LoadPairing(cliDir)
		switch {
		case err == nil && cliCfg != nil && sameNormalizedServer(cliCfg.Server, webURL):
			p, ok := st.Pairings[webURL]
			needCommit := !ok || p.MachineID != cliCfg.MachineID || p.Name != cliCfg.Name
			if !needCommit {
				if _, kerr := loadServerKey(stateDir, p); kerr != nil {
					needCommit = true
				}
			}
			if needCommit {
				if cerr := commitServerPairing(stateDir, st, webURL, cliCfg.MachineID, cliCfg.Name, cliKey); cerr != nil {
					slog.Warn("desktop: adopt cli pairing", "server", webURL, "err", cerr)
				} else {
					p = st.Pairings[webURL]
				}
			}
			if p.MachineID == "" {
				p = serverPairing{MachineID: cliCfg.MachineID, Name: cliCfg.Name}
			}
			return p, cliKey, cliDir, true

		case (err == nil || errors.Is(err, wsclient.ErrNotPaired)) && (cliCfg == nil || cliCfg.Server == "" || sameNormalizedServer(cliCfg.Server, webURL)):
			p, key, ok := loadOrClearDesktopPairing(stateDir, st, webURL)
			if !ok {
				return serverPairing{}, nil, "", false
			}
			syncPairingToCLIDir(cliDir, webURL, p.MachineID, p.Name, key)
			return p, key, cliDir, true

		case cliCfg != nil && cliCfg.Server != "" && !sameNormalizedServer(cliCfg.Server, webURL):
			// CLI is paired to a different server; keep cliDir untouched.
		default:
			if err != nil && !errors.Is(err, wsclient.ErrNotPaired) {
				slog.Warn("desktop: load cli pairing", "dir", cliDir, "err", err)
			}
		}
	}
	p, key, ok := loadOrClearDesktopPairing(stateDir, st, webURL)
	if !ok {
		return serverPairing{}, nil, "", false
	}
	return p, key, "", true
}

func loadOrClearDesktopPairing(stateDir string, st *shellState, webURL string) (serverPairing, ed25519.PrivateKey, bool) {
	p, ok := st.Pairings[webURL]
	if !ok {
		return serverPairing{}, nil, false
	}
	key, err := loadServerKey(stateDir, p)
	if err != nil {
		slog.Warn("desktop: invalid saved pairing key; clearing", "server", webURL, "err", err)
		if cerr := clearServerPairing(stateDir, st, webURL, p.MachineID); cerr != nil {
			slog.Warn("desktop: clear broken pairing", "server", webURL, "err", cerr)
		}
		return serverPairing{}, nil, false
	}
	return p, key, true
}

func syncPairingToCLIDir(cliDir, server, machineID, name string, key ed25519.PrivateKey) {
	if cliDir == "" {
		return
	}
	if _, err := wsclient.TrySavePairingIfUnlocked(cliDir, func() error {
		return wsclient.CommitPairing(cliDir, &wsclient.StoredPairing{
			Server:    server,
			MachineID: machineID,
			Name:      name,
		}, key)
	}); err != nil {
		slog.Warn("desktop: sync pairing to cli dir", "server", server, "err", err)
	}
}

func clearCLIDirPairing(cliDir, machineID string) {
	if cliDir == "" || machineID == "" {
		return
	}
	if _, err := wsclient.TrySavePairingIfUnlocked(cliDir, func() error {
		return wsclient.ClearPairing(cliDir, machineID)
	}); err != nil {
		slog.Warn("desktop: clear cli dir pairing", "dir", cliDir, "machine_id", machineID, "err", err)
	}
}

func (c *controller) startPairedExecutorLocked(webURL string) bool {
	c.mu.Lock()
	p, key, sharedCLIDir, ok := resolveServerPairing(c.stateDir, c.cliDir, c.state, webURL)
	c.mu.Unlock()
	if !ok {
		return false
	}
	if err := c.remote.start(c.ctx, webURL, p, key, sharedCLIDir); err != nil {
		slog.Warn("desktop: start remote executor", "server", webURL, "err", err)
	}
	return true
}

func (c *controller) handlePaired(server, machineID, name string, key ed25519.PrivateKey) {
	c.opMu.Lock()
	defer c.opMu.Unlock()
	c.mu.Lock()
	err := commitServerPairing(c.stateDir, c.state, server, machineID, name, key)
	if err == nil {
		c.state.ensureMaps()
		c.state.AutoPairPrompted[server] = true
		if serr := saveShellState(c.stateDir, c.state); serr != nil {
			slog.Warn("desktop: save auto pair prompted", "server", server, "err", serr)
		}
	}
	stillTarget := c.activeMode == modeWeb && c.activeWebURL == server && c.state.ExecutorEnabled
	p := c.state.Pairings[server]
	cliDir := c.cliDir
	c.mu.Unlock()
	if err != nil {
		slog.Error("desktop: commit pairing", "server", server, "err", err)
		return
	}
	// Stop any superseded executor before writing cliDir so we never block our
	// own TrySavePairingIfUnlocked on re-pair.
	if stillTarget {
		c.remote.stopRun()
	}
	sharedCLIDir := ""
	if cliDir != "" {
		cliCfg, _, lerr := wsclient.LoadPairing(cliDir)
		if lerr != nil || cliCfg == nil || cliCfg.Server == "" || sameNormalizedServer(cliCfg.Server, server) {
			syncPairingToCLIDir(cliDir, server, machineID, name, key)
			sharedCLIDir = cliDir
		}
	}
	if stillTarget && c.ctx.Err() == nil {
		if serr := c.remote.start(c.ctx, server, p, key, sharedCLIDir); serr != nil {
			slog.Warn("desktop: start remote executor after pair", "server", server, "err", serr)
		}
	}
	c.syncMenus()
	c.notifyMachinesChanged(server)
}

func (c *controller) handleRevoked(server, machineID string) {
	c.mu.Lock()
	c.state.ensureMaps()
	c.state.AutoPairPrompted[server] = true
	if err := clearServerPairing(c.stateDir, c.state, server, machineID); err != nil {
		slog.Warn("desktop: clear pairing", "server", server, "err", err)
	}
	if err := saveShellState(c.stateDir, c.state); err != nil {
		slog.Warn("desktop: save revoked state", "server", server, "err", err)
	}
	cliDir := c.cliDir
	c.mu.Unlock()
	clearCLIDirPairing(cliDir, machineID)
	c.syncMenus()
	c.notifyMachinesChanged(server)
}

func (c *controller) pendingPairScript(webURL string) string {
	pairID, token, code, ok := c.remote.pendingPairFor(webURL)
	if !ok {
		return ""
	}
	origin := webOriginOf(webURL)
	if origin == "" {
		return ""
	}
	script, err := autoConfirmPairScript(origin, pairID, token, code)
	if err != nil {
		slog.Warn("desktop: build auto pair script", "err", err)
		return ""
	}
	return script
}

func (c *controller) pushPendingPairScript(webURL string) {
	if script := c.pendingPairScript(webURL); script != "" {
		c.w.execOnWebWindows(script)
	}
}

func (c *controller) handlePairConfirmed(pairID string) {
	c.remote.nudgePair(pairID)
}

func (c *controller) notifyMachinesChanged(server string) {
	c.mu.Lock()
	active := c.activeMode == modeWeb && !c.curCard.active && c.activeWebURL == server && server != ""
	c.mu.Unlock()
	if !active {
		return
	}
	origin := webOriginOf(server)
	if origin == "" {
		return
	}
	script, err := machinesChangedScript(origin)
	if err != nil {
		return
	}
	c.w.execOnWebWindows(script)
}
