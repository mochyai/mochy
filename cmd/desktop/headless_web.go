//go:build darwin || linux || windows

package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"

	"github.com/mochyai/mochy/internal/host/app"
	"github.com/mochyai/mochy/internal/machine/transport/wsclient"
)

// runHeadlessWeb runs --headless --mode=web: claims the instance lock, serves
// the control channel, runs the paired remote executor if enabled and paired
// for the configured server, and exits cleanly on ctx cancellation or signal.
func runHeadlessWeb(ctx context.Context, cfg config, args []string, open func(app.OpenWindow) error) error {
	stateDir, err := filepath.Abs(cfg.StateDir)
	if err != nil {
		return err
	}
	inst, err := claim(ctx, cfg, args)
	if err != nil {
		return err
	}
	defer inst.Release()

	sigCtx, stopSig := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stopSig()

	defer startControlChannel(inst, open)()

	_, stopPprof, err := startPprof(cfg.PprofAddr)
	if err != nil {
		return err
	}
	defer stopPprof()

	defURL := resolvedDefaultWebURL()
	initialURL := cfg.WebURL
	if initialURL == "" {
		initialURL = defURL
	}
	st, err := loadOrInitShellState(stateDir, initialURL)
	if err != nil {
		return err
	}
	cliDir := resolveSharedCLIDir(stateDir, os.Getenv)
	if cliDir != "" {
		syncInitialCLIDir(stateDir, cliDir, cfg.WebURL, defURL, st)
	}
	webURL := cfg.WebURL
	if webURL == "" {
		webURL = st.WebURL
	}

	var stateMu sync.Mutex
	revokedCh := make(chan error, 1)
	rm := newRemoteExecManager(stateDir, loginEnv(sigCtx), nil, func(server, machineID string) {
		stateMu.Lock()
		st.ensureMaps()
		st.AutoPairPrompted[server] = true
		if err := clearServerPairing(stateDir, st, server, machineID); err != nil {
			slog.Warn("desktop: clear revoked pairing", "err", err)
		}
		if err := saveShellState(stateDir, st); err != nil {
			slog.Warn("desktop: save revoked shell state", "err", err)
		}
		stateMu.Unlock()
		clearCLIDirPairing(cliDir, machineID)
		select {
		case revokedCh <- wsclient.ErrRevoked:
		default:
		}
	})
	defer rm.stop()

	if st.ExecutorEnabled && webURL != "" {
		stateMu.Lock()
		p, key, sharedCLIDir, ok := resolveServerPairing(stateDir, cliDir, st, webURL)
		stateMu.Unlock()
		if ok {
			if err := rm.start(sigCtx, webURL, p, key, sharedCLIDir); err != nil {
				return err
			}
		}
	}

	select {
	case <-sigCtx.Done():
		return nil
	case err := <-revokedCh:
		return err
	}
}
