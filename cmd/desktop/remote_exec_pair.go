//go:build darwin || linux || windows

package main

import (
	"context"
	"crypto/ed25519"
	"log/slog"
	"net/url"
	"time"
)

func extractPairToken(verifyURL string) string {
	if verifyURL == "" {
		return ""
	}
	u, err := url.Parse(verifyURL)
	if err != nil {
		return ""
	}
	return u.Query().Get("pair")
}

func (m *remoteExecManager) pendingPairFor(server string) (pairID, token, code string, ttl time.Duration, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pendingPair == nil || m.pendingPair.server != server {
		return "", "", "", 0, false
	}
	return m.pendingPair.pairID, m.pendingPair.token, m.pendingPair.code, m.pendingPair.ttl, true
}

func (m *remoteExecManager) nudgePair(pairID string) {
	m.mu.Lock()
	p := m.pendingPair
	m.mu.Unlock()
	if p == nil || (pairID != "" && p.pairID != pairID) {
		return
	}
	select {
	case p.nudge <- struct{}{}:
	default:
	}
}

// cancelPairing cancels any in-flight pairing poll and waits for it to finish.
func (m *remoteExecManager) cancelPairing() {
	m.mu.Lock()
	cancel := m.pairCancel
	done := m.pairDone
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

// beginPairing starts StartPair, WaitConfirmedWithWake, and FinalizePair
// entirely in the background so controller transitions never block on network
// I/O. Once StartPair returns, pendingPair is stored and onReady(server) is
// invoked so open web windows receive the auto-confirm script immediately.
func (m *remoteExecManager) beginPairing(
	parent context.Context,
	server string,
	onReady func(server string),
	onPaired func(server, machineID, name string, key ed25519.PrivateKey),
) {
	m.cancelPairing()

	pairCtx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	m.mu.Lock()
	m.pairCancel = cancel
	m.pairDone = done
	m.pairServer = server
	m.pendingPair = nil
	m.mu.Unlock()

	go func() {
		var (
			paired      bool
			machineID   string
			machineName string
			key         ed25519.PrivateKey
		)
		func() {
			defer func() {
				m.mu.Lock()
				if m.pairDone == done {
					m.pairCancel = nil
					m.pairDone = nil
					m.pairServer = ""
					m.pendingPair = nil
				}
				m.mu.Unlock()
				cancel()
				close(done)
			}()
			started, err := m.startPair(pairCtx, m.http, server, version)
			if err != nil {
				if pairCtx.Err() == nil {
					slog.Warn("desktop: pairing start failed", "server", server, "err", err)
				}
				return
			}
			info := &pendingPairInfo{
				server: server,
				pairID: started.Resp.PairID,
				token:  extractPairToken(started.Resp.VerifyURL),
				code:   started.Resp.Code,
				ttl:    started.TTL,
				nudge:  make(chan struct{}, 1),
			}
			m.mu.Lock()
			if m.pairDone == done {
				m.pendingPair = info
			}
			m.mu.Unlock()
			if onReady != nil && pairCtx.Err() == nil {
				onReady(server)
			}

			poll, err := m.waitPair(pairCtx, m.http, started, info.nudge)
			if err != nil {
				if pairCtx.Err() == nil {
					slog.Warn("desktop: pairing confirmation ended", "server", server, "err", err)
				}
				return
			}
			fin, err := m.finalizePair(pairCtx, m.http, started)
			if err != nil {
				if pairCtx.Err() == nil {
					slog.Warn("desktop: pairing finalize failed", "server", server, "err", err)
				}
				return
			}
			if pairCtx.Err() != nil {
				return
			}
			paired = true
			machineID = fin.MachineID
			machineName = poll.MachineName
			key = started.Key
		}()
		// Invoke onPaired after closing m.pairDone so cancelPairing under
		// controller.opMu can never AB-BA deadlock with handlePaired.
		if paired && onPaired != nil {
			onPaired(server, machineID, machineName, key)
		}
	}()
}
