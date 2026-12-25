//go:build darwin || linux || windows

package main

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/machine/proto"
	"github.com/mochyai/mochy/internal/machine/transport/wsclient"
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

func (m *remoteExecManager) pendingPairFor(server string) (pairID, token, code string, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pendingPair == nil || m.pendingPair.server != server {
		return "", "", "", false
	}
	return m.pendingPair.pairID, m.pendingPair.token, m.pendingPair.code, true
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

func (m *remoteExecManager) defaultWaitPair(ctx context.Context, hc *http.Client, started *wsclient.StartedPair) (proto.PairPollResponse, error) {
	clk := wallclock.Clock{}
	deadline := clk.Now().Add(started.TTL)
	interval := m.pairPollInterval
	if interval <= 0 {
		interval = defaultPairPollInterval
	}
	var nudge <-chan struct{}
	m.mu.Lock()
	if m.pendingPair != nil && m.pendingPair.pairID == started.Resp.PairID {
		nudge = m.pendingPair.nudge
	}
	m.mu.Unlock()

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	var lastErr error
	for {
		if clk.Now().After(deadline) {
			if lastErr != nil {
				return proto.PairPollResponse{}, fmt.Errorf("pairing expired before confirmation (last error: %w)", lastErr)
			}
			return proto.PairPollResponse{}, errors.New("pairing expired before confirmation")
		}
		poll, err := wsclient.PollPair(ctx, hc, started)
		switch {
		case err == nil && poll.Status == proto.PairConfirmed:
			return poll, nil
		case err == nil:
			lastErr = nil
		case ctx.Err() != nil:
			return proto.PairPollResponse{}, ctx.Err()
		case !wsclient.Transient(err):
			return proto.PairPollResponse{}, fmt.Errorf("poll pairing: %w", err)
		default:
			if lastErr == nil {
				slog.Warn("desktop: pair poll transient error", "err", err)
			}
			lastErr = err
		}
		select {
		case <-ctx.Done():
			return proto.PairPollResponse{}, ctx.Err()
		case <-nudge:
		case <-ticker.C:
		}
	}
}

// beginPairing starts pairing synchronously through StartPair so the caller
// immediately knows the pending pair token/code for same-origin auto-confirm,
// then polls for confirmation and runs FinalizePair in the background.
func (m *remoteExecManager) beginPairing(
	parent context.Context,
	server string,
	onPaired func(server, machineID, name string, key ed25519.PrivateKey),
) error {
	m.cancelPairing()

	pairCtx, cancel := context.WithCancel(parent)
	started, err := m.startPair(pairCtx, m.http, server, version)
	if err != nil {
		cancel()
		return err
	}

	info := &pendingPairInfo{
		server: server,
		pairID: started.Resp.PairID,
		token:  extractPairToken(started.Resp.VerifyURL),
		code:   started.Resp.Code,
		nudge:  make(chan struct{}, 1),
	}
	done := make(chan struct{})
	m.mu.Lock()
	m.pairCancel = cancel
	m.pairDone = done
	m.pendingPair = info
	m.mu.Unlock()

	go func() {
		var (
			paired      bool
			machineID   string
			machineName string
		)
		func() {
			defer func() {
				m.mu.Lock()
				if m.pairDone == done {
					m.pairCancel = nil
					m.pairDone = nil
					m.pendingPair = nil
				}
				m.mu.Unlock()
				cancel()
				close(done)
			}()
			poll, err := m.waitPair(pairCtx, m.http, started)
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
		}()
		// Invoke onPaired after closing m.pairDone so cancelPairing under
		// controller.opMu can never AB-BA deadlock with handlePaired.
		if paired && onPaired != nil {
			onPaired(server, machineID, machineName, started.Key)
		}
	}()
	return nil
}
