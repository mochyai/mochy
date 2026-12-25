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

func isDefaultDesktopStateDir(stateDir string, getenv func(string) string) bool {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	if strings.TrimSpace(getenv("MOCHY_HOME")) != "" || strings.TrimSpace(getenv(StateDirEnv)) != "" {
		return false
	}
	def := absOrClean(defaultStateDir(func(string) string { return "" }))
	return filepath.Base(def) == "desktop" && absOrClean(stateDir) == def
}

// migrateLegacyCLIDir moves <UserConfigDir>/eino-machine to
// <UserConfigDir>/mochy before openLog creates <UserConfigDir>/mochy/desktop.
func migrateLegacyCLIDir(stateDir string, getenv func(string) string) error {
	if !isDefaultDesktopStateDir(stateDir, getenv) {
		return nil
	}
	return wsclient.MigrateLegacyDir(getenv)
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
	if isDefaultDesktopStateDir(stateDir, getenv) {
		return filepath.Dir(absOrClean(defaultStateDir(func(string) string { return "" })))
	}
	return ""
}

// syncInitialCLIDir adopts the remembered CLI server URL into shell.json on
// startup when no explicit or built-in server URL is configured yet.
func syncInitialCLIDir(stateDir, cliDir, cfgWebURL, defWebURL string, st *shellState) {
	if cliDir == "" || st == nil || st.WebURL != "" || cfgWebURL != "" || defWebURL != "" {
		return
	}
	cliCfg, _, _ := wsclient.LoadPairing(cliDir) // best-effort startup discovery; invalid CLI dir falls back to isolated dir
	if cliCfg == nil || cliCfg.Server == "" {
		return
	}
	normServer, err := wsclient.NormalizeServer(cliCfg.Server)
	if err != nil {
		return
	}
	st.WebURL = normServer
	if serr := saveShellState(stateDir, st); serr != nil {
		slog.Warn("desktop: save initial web url from cli dir", "err", serr)
	}
}

// pairingDirForServer returns the single authoritative wsclient pairing
// directory for webURL without mutating disk. When cliDir is actively paired
// to webURL it is shared; when cliDir is paired to a different server Desktop
// stays isolated in remoteServerDir. When cliDir is unpaired, any existing
// valid isolated pairing for webURL stays authoritative until cleared so
// mochy unpair on another server never hides Desktop's isolated pairing.
func pairingDirForServer(stateDir, cliDir, webURL string) (dir string, sharedCLI bool) {
	isoDir := remoteServerDir(stateDir, webURL)
	if cliDir != "" {
		cliCfg, _, lerr := wsclient.LoadPairing(cliDir)
		switch {
		case lerr == nil && cliCfg != nil && cliCfg.Server != "":
			if sameNormalizedServer(cliCfg.Server, webURL) {
				return cliDir, true
			}
			return isoDir, false
		case lerr == nil || errors.Is(lerr, wsclient.ErrNotPaired):
			if isoCfg, _, ierr := wsclient.LoadPairing(isoDir); ierr == nil && isoCfg != nil &&
				isoCfg.MachineID != "" && sameNormalizedServer(isoCfg.Server, webURL) {
				return isoDir, false
			}
			return cliDir, true
		default:
			slog.Warn("desktop: cli dir unavailable; using isolated pairing dir", "dir", cliDir, "err", lerr)
		}
	}
	return isoDir, false
}

// hasServerPairing reports whether the authoritative wsclient directory for
// webURL currently holds a valid pairing for webURL.
func hasServerPairing(stateDir, cliDir, webURL string) bool {
	if webURL == "" {
		return false
	}
	dir, _ := pairingDirForServer(stateDir, cliDir, webURL)
	cfg, _, err := wsclient.LoadPairing(dir)
	return err == nil && cfg != nil && cfg.MachineID != "" && sameNormalizedServer(cfg.Server, webURL)
}

// resolveServerPairing loads the authoritative pairing, private key, and
// wsclient directory for webURL. Broken non-shared pairings are cleared.
func resolveServerPairing(stateDir, cliDir, webURL string) (*wsclient.StoredPairing, ed25519.PrivateKey, string, bool, bool) {
	dir, sharedCLI := pairingDirForServer(stateDir, cliDir, webURL)
	cfg, key, err := wsclient.LoadPairing(dir)
	if err == nil && cfg != nil && sameNormalizedServer(cfg.Server, webURL) {
		return cfg, key, dir, sharedCLI, true
	}
	if err != nil && !errors.Is(err, wsclient.ErrNotPaired) {
		slog.Warn("desktop: invalid saved pairing; clearing if isolated", "server", webURL, "dir", dir, "err", err)
		if !sharedCLI {
			if rerr := wsclient.RemovePairing(dir); rerr != nil {
				slog.Warn("desktop: remove broken pairing", "dir", dir, "err", rerr)
			}
		}
	}
	return nil, nil, dir, sharedCLI, false
}

// clearRevokedPairing records AutoPairPrompted[server]=true in shell.json and
// clears machineID from the authoritative wsclient pairing directory.
func clearRevokedPairing(stateDir, cliDir string, st *shellState, server, machineID string) {
	if st != nil {
		st.ensureMaps()
		st.AutoPairPrompted[server] = true
		if err := saveShellState(stateDir, st); err != nil {
			slog.Warn("desktop: save revoked state", "server", server, "err", err)
		}
	}
	if server == "" || machineID == "" {
		return
	}
	dir, sharedCLI := pairingDirForServer(stateDir, cliDir, server)
	if sharedCLI {
		if _, err := wsclient.TrySavePairingIfUnlocked(dir, func() error {
			return wsclient.ClearPairing(dir, machineID)
		}); err != nil {
			slog.Warn("desktop: clear revoked cli pairing", "dir", dir, "machine_id", machineID, "err", err)
		}
		return
	}
	if err := wsclient.ClearPairing(dir, machineID); err != nil {
		slog.Warn("desktop: clear revoked pairing", "dir", dir, "machine_id", machineID, "err", err)
	}
}

func (c *controller) startPairedExecutorLocked(webURL string) bool {
	c.mu.Lock()
	cliDir := c.cliDir
	c.mu.Unlock()
	p, key, dir, sharedCLI, ok := resolveServerPairing(c.stateDir, cliDir, webURL)
	if !ok {
		return false
	}
	if err := c.remote.start(c.ctx, webURL, p, key, dir, sharedCLI); err != nil {
		slog.Warn("desktop: start remote executor", "server", webURL, "err", err)
	}
	return true
}

func (c *controller) handlePaired(server, machineID, name string, key ed25519.PrivateKey) {
	c.opMu.Lock()
	defer c.opMu.Unlock()
	if c.ctx.Err() != nil {
		return
	}
	c.mu.Lock()
	stillTarget := c.activeMode == modeWeb && c.activeWebURL == server && c.state.ExecutorEnabled
	cliDir := c.cliDir
	c.mu.Unlock()

	// Stop any superseded executor before writing cliDir so we never block our
	// own TrySavePairingIfUnlocked on re-pair.
	if stillTarget {
		c.remote.stopRun()
	}

	dir, sharedCLI := pairingDirForServer(c.stateDir, cliDir, server)
	p := &wsclient.StoredPairing{Server: server, MachineID: machineID, Name: name}
	if sharedCLI {
		wrote, err := wsclient.TrySavePairingIfUnlocked(dir, func() error {
			return wsclient.CommitPairing(dir, p, key)
		})
		if err != nil {
			slog.Error("desktop: commit shared pairing", "server", server, "dir", dir, "err", err)
			c.syncMenus()
			return
		}
		if !wrote {
			slog.Warn("desktop: cli holds lock; skipping pairing commit", "server", server, "dir", dir)
			c.syncMenus()
			return
		}
	} else {
		if err := wsclient.CommitPairing(dir, p, key); err != nil {
			slog.Error("desktop: commit pairing", "server", server, "dir", dir, "err", err)
			c.syncMenus()
			return
		}
	}

	c.mu.Lock()
	c.state.ensureMaps()
	c.state.AutoPairPrompted[server] = true
	if serr := saveShellState(c.stateDir, c.state); serr != nil {
		slog.Warn("desktop: save auto pair prompted", "server", server, "err", serr)
	}
	c.mu.Unlock()

	if stillTarget && c.ctx.Err() == nil {
		if serr := c.remote.start(c.ctx, server, p, key, dir, sharedCLI); serr != nil {
			slog.Warn("desktop: start remote executor after pair", "server", server, "err", serr)
		}
	}
	c.syncMenus()
	c.notifyMachinesChanged(server)
}

func (c *controller) handleRevoked(server, machineID string) {
	c.mu.Lock()
	cliDir := c.cliDir
	clearRevokedPairing(c.stateDir, cliDir, c.state, server, machineID)
	c.mu.Unlock()
	c.syncMenus()
	c.notifyMachinesChanged(server)
}

func (c *controller) pendingPairScript(webURL string) string {
	pairID, token, code, ttl, ok := c.remote.pendingPairFor(webURL)
	if !ok {
		return ""
	}
	origin := webOriginOf(webURL)
	if origin == "" {
		return ""
	}
	script, err := autoConfirmPairScript(origin, pairID, token, code, ttl.Milliseconds())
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

func (c *controller) clearPendingPairScript(server string) {
	if server == "" {
		return
	}
	origin := webOriginOf(server)
	if origin == "" {
		return
	}
	script, err := clearAutoConfirmPairScript(origin)
	if err != nil {
		return
	}
	c.w.execOnWebWindows(script)
}

func (c *controller) stopRemoteLocked() {
	c.mu.Lock()
	prevURL := c.activeWebURL
	c.mu.Unlock()
	c.clearPendingPairScript(prevURL)
	c.remote.stop()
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
