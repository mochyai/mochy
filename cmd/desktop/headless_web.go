//go:build darwin || linux || windows

package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/mochyai/mochy/internal/host/app"
	"github.com/mochyai/mochy/internal/machine/transport/wsclient"
	obspprof "github.com/mochyai/mochy/internal/obs/pprof"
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

	ctrlCtx, stopCtrl := context.WithCancel(context.Background())
	ctrlDone := make(chan struct{})
	go func() {
		defer close(ctrlDone)
		if err := inst.ServeControl(ctrlCtx, open); err != nil {
			fmt.Fprintf(stderr, "desktop: control channel: %v\n", err)
		}
	}()
	defer func() {
		stopCtrl()
		<-ctrlDone
	}()

	if cfg.PprofAddr != "" {
		pprofSrv, err := obspprof.Start(cfg.PprofAddr)
		if err != nil {
			return fmt.Errorf("desktop: pprof: %w", err)
		}
		defer pprofSrv.Close()
		slog.Info("desktop: pprof", "addr", pprofSrv.Addr())
	}

	defURL := resolvedDefaultWebURL()
	initialURL := cfg.WebURL
	if initialURL == "" {
		initialURL = defURL
	}
	st, err := loadOrInitShellState(stateDir, initialURL)
	if err != nil {
		return err
	}
	webURL := cfg.WebURL
	if webURL == "" {
		webURL = st.WebURL
	}

	revokedCh := make(chan error, 1)
	rm := newRemoteExecManager(stateDir, loginEnv(sigCtx), nil, func(server, machineID string) {
		if err := clearServerPairing(stateDir, st, server, machineID); err != nil {
			slog.Warn("desktop: clear revoked pairing", "err", err)
		}
		select {
		case revokedCh <- wsclient.ErrRevoked:
		default:
		}
	})
	defer rm.stop()

	if st.ExecutorEnabled && webURL != "" {
		if p, ok := st.Pairings[webURL]; ok {
			key, err := loadServerKey(stateDir, p)
			if err != nil {
				return err
			}
			if err := rm.start(sigCtx, webURL, p, key); err != nil {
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
