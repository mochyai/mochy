//go:build darwin || linux || windows

package main

import (
	"context"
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
		clearRevokedPairing(stateDir, cliDir, st, server, machineID)
		stateMu.Unlock()
		select {
		case revokedCh <- wsclient.ErrRevoked:
		default:
		}
	})
	defer rm.stop()

	if st.ExecutorEnabled && webURL != "" {
		if p, key, dir, sharedCLI, ok := resolveServerPairing(stateDir, cliDir, webURL); ok {
			if err := rm.start(sigCtx, webURL, p, key, dir, sharedCLI); err != nil {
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
