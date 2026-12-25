//go:build darwin || linux || windows

package main

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/machine/hostexec"
	"github.com/mochyai/mochy/internal/machine/proto"
	"github.com/mochyai/mochy/internal/machine/transport/wsclient"
)

type remoteExecState string

const (
	execStateStopped      remoteExecState = "stopped"
	execStateConnecting   remoteExecState = "connecting"
	execStateConnected    remoteExecState = "connected"
	execStateReconnecting remoteExecState = "reconnecting"
)

// remoteExecManager owns the embedded remote hostexec executor, its wsclient
// connection loop, and any background pairing flow for ModeWeb.
type remoteExecManager struct {
	stateDir string
	env      func() localExecEnv
	http     *http.Client

	onStatus  func()
	onRevoked func(server, machineID string)

	// Injectable hooks for deterministic unit testing.
	runClient    func(context.Context, wsclient.Config) error
	startPair    func(context.Context, *http.Client, string, string) (*wsclient.StartedPair, error)
	waitPair     func(context.Context, *http.Client, *wsclient.StartedPair) (proto.PairPollResponse, error)
	finalizePair func(context.Context, *http.Client, *wsclient.StartedPair) (proto.PairFinalizeResponse, error)

	mu        sync.Mutex
	state     remoteExecState
	server    string
	machineID string
	exec      *hostexec.Executor
	runCancel context.CancelFunc
	runDone   chan struct{}

	pairCancel    context.CancelFunc
	pairDone      chan struct{}
	pairVerifyURL string
}

func newRemoteExecManager(stateDir string, env func() localExecEnv, onStatus func(), onRevoked func(server, machineID string)) *remoteExecManager {
	m := &remoteExecManager{
		stateDir:  stateDir,
		env:       env,
		http:      &http.Client{Timeout: 30 * time.Second},
		onStatus:  onStatus,
		onRevoked: onRevoked,
		state:     execStateStopped,
		runClient: wsclient.Run,
		startPair: wsclient.StartPair,
		finalizePair: func(ctx context.Context, hc *http.Client, started *wsclient.StartedPair) (proto.PairFinalizeResponse, error) {
			return wsclient.FinalizePair(ctx, hc, started)
		},
	}
	m.waitPair = func(ctx context.Context, hc *http.Client, started *wsclient.StartedPair) (proto.PairPollResponse, error) {
		clk := wallclock.Clock{}
		return wsclient.WaitConfirmed(ctx, hc, clk, started, 2*time.Second, clk.Now().Add(started.TTL), func(err error) {
			if err != nil {
				slog.Warn("desktop: pair poll transient error", "err", err)
			}
		})
	}
	return m
}

func (m *remoteExecManager) active() int {
	m.mu.Lock()
	x := m.exec
	m.mu.Unlock()
	if x == nil {
		return 0
	}
	return x.Active()
}

func (m *remoteExecManager) status() remoteExecState {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state
}

func (m *remoteExecManager) pendingVerifyURL() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.pairVerifyURL
}

func (m *remoteExecManager) notifyStatus() {
	if m.onStatus != nil {
		m.onStatus()
	}
}

// start launches the remote hostexec executor + wsclient loop for server.
// Any previously running executor is stopped cleanly first.
func (m *remoteExecManager) start(parent context.Context, server string, p serverPairing, key ed25519.PrivateKey) error {
	m.stopRun()

	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("remote exec home dir: %w", err)
	}
	le := m.env()
	x, err := hostexec.New(hostexec.Config{
		Dir:   remoteExecDir(m.stateDir, server),
		Root:  home,
		Shell: le.shell,
		Env:   userEnv(le.env),
	})
	if err != nil {
		return fmt.Errorf("remote hostexec: %w", err)
	}

	runCtx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	m.mu.Lock()
	m.exec = x
	m.server = server
	m.machineID = p.MachineID
	m.state = execStateConnecting
	m.runCancel = cancel
	m.runDone = done
	m.mu.Unlock()
	m.notifyStatus()

	host, _ := os.Hostname() // display only; empty when unreadable
	cfg := wsclient.Config{
		Server:        server,
		MachineID:     p.MachineID,
		Key:           key,
		Exec:          x,
		WorkDir:       filepath.ToSlash(home),
		Hostname:      host,
		ClientVersion: version,
		Logger:        slog.Default(),
		Clock:         wallclock.Clock{},
		OnState: func(st wsclient.State, _ error) {
			m.mu.Lock()
			if m.runDone == done {
				m.state = mapWSState(st)
			}
			m.mu.Unlock()
			m.notifyStatus()
		},
	}

	go func() {
		defer close(done)
		err := m.runClient(runCtx, cfg)
		x.Close()
		m.mu.Lock()
		if m.runDone == done {
			m.exec = nil
			m.state = execStateStopped
			m.runCancel = nil
			m.runDone = nil
		}
		m.mu.Unlock()
		if errors.Is(err, wsclient.ErrRevoked) {
			slog.Warn("desktop: remote machine revoked", "server", server, "machine_id", p.MachineID)
			if m.onRevoked != nil {
				m.onRevoked(server, p.MachineID)
			}
		} else if err != nil && runCtx.Err() == nil {
			slog.Warn("desktop: remote executor stopped", "server", server, "err", err)
		}
		m.notifyStatus()
	}()
	return nil
}

// stopRun stops any running remote executor and waits for its goroutine.
func (m *remoteExecManager) stopRun() {
	m.mu.Lock()
	cancel := m.runCancel
	done := m.runDone
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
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

// stop stops both any in-flight pairing flow and any active remote executor.
func (m *remoteExecManager) stop() {
	m.cancelPairing()
	m.stopRun()
}

// beginPairing starts pairing synchronously through StartPair so the caller
// receives the verification URL immediately, then polls WaitConfirmed and
// FinalizePair in the background until confirmed, failed, or cancelled.
func (m *remoteExecManager) beginPairing(
	parent context.Context,
	server string,
	onPaired func(server, machineID, name string, key ed25519.PrivateKey),
) (string, error) {
	m.cancelPairing()

	pairCtx, cancel := context.WithCancel(parent)
	started, err := m.startPair(pairCtx, m.http, server, version)
	if err != nil {
		cancel()
		return "", err
	}

	verifyURL := started.Resp.VerifyURL
	if verifyURL == "" {
		verifyURL = started.Resp.DevicesURL
	}
	if verifyURL == "" {
		verifyURL = server
	}

	done := make(chan struct{})
	m.mu.Lock()
	m.pairCancel = cancel
	m.pairDone = done
	m.pairVerifyURL = verifyURL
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
					m.pairVerifyURL = ""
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
	return verifyURL, nil
}

func mapWSState(st wsclient.State) remoteExecState {
	switch st {
	case wsclient.StateConnected:
		return execStateConnected
	case wsclient.StateConnecting:
		return execStateConnecting
	case wsclient.StateReconnecting:
		return execStateReconnecting
	default:
		return execStateStopped
	}
}
