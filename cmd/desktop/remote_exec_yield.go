//go:build darwin || linux || windows

package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"log/slog"
	"os"
	"sync/atomic"
	"time"

	"github.com/mochyai/mochy/internal/machine/transport/wsclient"
)

type sharedReloadAction int

const (
	reloadUnchanged sharedReloadAction = iota
	reloadUpdated
	reloadRevoked
	reloadSwitchedServer
)

func (m *remoteExecManager) acquireCLILock(ctx context.Context, done chan struct{}, dir string) (*os.File, bool, bool) {
	lockFn := m.lockDir
	if lockFn == nil {
		lockFn = wsclient.LockDir
	}
	f, err := lockFn(dir)
	if err == nil {
		return f, false, true
	}
	if !errors.Is(err, wsclient.ErrDirLocked) {
		slog.Warn("desktop: acquire cli dir lock", "dir", dir, "err", err)
		return nil, false, false
	}
	m.setStateIfCurrent(done, execStateCLIActive)

	interval := m.lockRetryInterval
	if interval <= 0 {
		interval = defaultLockRetryInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, true, false
		case <-ticker.C:
			f, err := lockFn(dir)
			if err == nil {
				return f, true, true
			}
			if !errors.Is(err, wsclient.ErrDirLocked) {
				slog.Warn("desktop: acquire cli dir lock", "dir", dir, "err", err)
				return nil, true, false
			}
		}
	}
}

func (m *remoteExecManager) reloadSharedPairing(done chan struct{}, sharedCLIDir, server string, cur wsclient.StoredPairing, curKey ed25519.PrivateKey) (wsclient.StoredPairing, ed25519.PrivateKey, sharedReloadAction) {
	cliCfg, cliKey, lerr := wsclient.LoadPairing(sharedCLIDir)
	switch {
	case errors.Is(lerr, wsclient.ErrNotPaired):
		return cur, curKey, reloadRevoked
	case lerr == nil && cliCfg != nil && sameNormalizedServer(cliCfg.Server, server):
		m.mu.Lock()
		if m.runDone == done {
			m.machineID = cliCfg.MachineID
		}
		m.mu.Unlock()
		return *cliCfg, cliKey, reloadUpdated
	case lerr == nil && cliCfg != nil && cliCfg.Server != "" && !sameNormalizedServer(cliCfg.Server, server):
		// CLI switched to a different server while we waited; release the
		// shared lock and run isolated in Desktop's own server dir.
		return cur, curKey, reloadSwitchedServer
	default:
		return cur, curKey, reloadUnchanged
	}
}

func persistIsolatedPairing(pairingDir, server string, p wsclient.StoredPairing, key ed25519.PrivateKey) {
	if existing, existingKey, err := wsclient.LoadPairing(pairingDir); err == nil && existing != nil &&
		sameNormalizedServer(existing.Server, server) &&
		existing.MachineID == p.MachineID &&
		bytes.Equal(existingKey, key) {
		return
	}
	if err := wsclient.CommitPairing(pairingDir, &wsclient.StoredPairing{
		Server:    server,
		MachineID: p.MachineID,
		Name:      p.Name,
	}, key); err != nil {
		slog.Warn("desktop: persist isolated pairing after cli server switch", "server", server, "dir", pairingDir, "err", err)
	}
}

func (m *remoteExecManager) tryCloseIdleExec() (int, bool) {
	m.mu.Lock()
	x := m.exec
	m.mu.Unlock()
	if x == nil {
		return 0, true
	}
	return x.TryCloseIdle()
}

func (m *remoteExecManager) startYieldListener(
	runCtx context.Context,
	done chan struct{},
	sharedCLIDir string,
	yieldedToCLI *atomic.Bool,
	sessionCancel context.CancelFunc,
	sessionDone <-chan struct{},
	closeLock func(),
) (context.CancelFunc, <-chan struct{}) {
	yieldCtx, yieldCancel := context.WithCancel(runCtx)
	yieldDone := make(chan struct{})
	if sharedCLIDir == "" {
		close(yieldDone)
		return yieldCancel, yieldDone
	}
	go func() {
		defer close(yieldDone)
		err := wsclient.ServeYield(yieldCtx, sharedCLIDir, func(req wsclient.YieldRequest) wsclient.YieldResponse {
			if !req.Takeover {
				if active, closed := m.tryCloseIdleExec(); !closed {
					return wsclient.YieldResponse{Yielded: false, Active: active}
				}
			}
			yieldedToCLI.Store(true)
			m.setStateIfCurrent(done, execStateCLIActive)
			sessionCancel()
			<-sessionDone
			closeLock()
			return wsclient.YieldResponse{Yielded: true}
		})
		if err != nil && yieldCtx.Err() == nil {
			slog.Warn("desktop: serve yield channel", "dir", sharedCLIDir, "err", err)
		}
	}()
	return yieldCancel, yieldDone
}
