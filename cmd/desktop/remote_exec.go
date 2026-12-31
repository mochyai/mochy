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
	"sync/atomic"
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
	execStateCLIActive    remoteExecState = "cli_active"
)

const (
	defaultLockRetryInterval = 2 * time.Second
	defaultPairPollInterval  = 2 * time.Second
)

type pendingPairInfo struct {
	server string
	pairID string
	token  string
	code   string
	ttl    time.Duration
	nudge  chan struct{}
}

// remoteExecManager owns the embedded remote hostexec executor, its wsclient
// connection loop, and any background pairing flow for ModeWeb.
type remoteExecManager struct {
	stateDir string
	env      func() localExecEnv
	http     *http.Client

	onStatus      func()
	onRevoked     func(server, machineID string)
	onStateChange func(server string, state remoteExecState)

	// Injectable hooks for deterministic unit testing.
	lockRetryInterval time.Duration
	pairPollInterval  time.Duration
	lockDir           func(string) (*os.File, error)
	runClient         func(context.Context, wsclient.Config) error
	startPair         func(context.Context, *http.Client, string, string) (*wsclient.StartedPair, error)
	waitPair          func(context.Context, *http.Client, *wsclient.StartedPair, <-chan struct{}) (proto.PairPollResponse, error)
	finalizePair      func(context.Context, *http.Client, *wsclient.StartedPair) (proto.PairFinalizeResponse, error)

	mu        sync.Mutex
	state     remoteExecState
	server    string
	machineID string
	exec      *hostexec.Executor
	runCancel context.CancelFunc
	runDone   chan struct{}

	pairCancel  context.CancelFunc
	pairDone    chan struct{}
	pairServer  string
	pendingPair *pendingPairInfo
}

func newRemoteExecManager(stateDir string, env func() localExecEnv, onStatus func(), onRevoked func(server, machineID string)) *remoteExecManager {
	m := &remoteExecManager{
		stateDir:          stateDir,
		env:               env,
		http:              &http.Client{Timeout: 30 * time.Second},
		onStatus:          onStatus,
		onRevoked:         onRevoked,
		state:             execStateStopped,
		lockRetryInterval: defaultLockRetryInterval,
		pairPollInterval:  defaultPairPollInterval,
		lockDir:           wsclient.LockDir,
		runClient:         wsclient.Run,
		startPair:         wsclient.StartPair,
		finalizePair: func(ctx context.Context, hc *http.Client, started *wsclient.StartedPair) (proto.PairFinalizeResponse, error) {
			return wsclient.FinalizePair(ctx, hc, started)
		},
	}
	m.waitPair = func(ctx context.Context, hc *http.Client, started *wsclient.StartedPair, wake <-chan struct{}) (proto.PairPollResponse, error) {
		clk := wallclock.Clock{}
		interval := m.pairPollInterval
		if interval <= 0 {
			interval = defaultPairPollInterval
		}
		return wsclient.WaitConfirmedWithWake(ctx, hc, clk, started, interval, clk.Now().Add(started.TTL), wake, func(err error) {
			if err != nil {
				slog.Warn("desktop: pair poll transient error", "err", err)
			}
		})
	}
	return m
}

func (m *remoteExecManager) activeFor(server string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.runCancel != nil && m.server == server {
		return true
	}
	return m.pairCancel != nil && m.pairServer == server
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

func (m *remoteExecManager) notifyStatus() {
	if m.onStatus != nil {
		m.onStatus()
	}
}

func (m *remoteExecManager) notifyStateChange(server string, st remoteExecState) {
	if m.onStateChange != nil {
		m.onStateChange(server, st)
	}
}

// start launches the remote hostexec executor + wsclient loop for server using
// pairingDir. When sharedCLI is true it coordinates with cmd/mochy via an
// exclusive OS lock and local yield channel on pairingDir. Any previously
// running executor is stopped cleanly first.
func (m *remoteExecManager) start(parent context.Context, server string, p *wsclient.StoredPairing, key ed25519.PrivateKey, pairingDir string, sharedCLI bool) error {
	m.stopRun()

	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("remote exec home dir: %w", err)
	}

	runCtx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	m.mu.Lock()
	m.server = server
	m.machineID = p.MachineID
	m.state = execStateConnecting
	m.runCancel = cancel
	m.runDone = done
	m.mu.Unlock()
	m.notifyStatus()

	go m.runLoop(runCtx, done, server, *p, key, pairingDir, sharedCLI, home)
	return nil
}

func (m *remoteExecManager) runLoop(runCtx context.Context, done chan struct{}, server string, p wsclient.StoredPairing, key ed25519.PrivateKey, pairingDir string, sharedCLI bool, home string) {
	var (
		lockMu sync.Mutex
		lock   *os.File
	)
	setLock := func(f *os.File) {
		lockMu.Lock()
		lock = f
		lockMu.Unlock()
	}
	closeLock := func() {
		lockMu.Lock()
		f := lock
		lock = nil
		lockMu.Unlock()
		if f != nil {
			if cerr := f.Close(); cerr != nil {
				slog.Warn("desktop: close cli dir lock", "dir", pairingDir, "err", cerr)
			}
		}
	}
	defer close(done)
	defer closeLock()

	reloadAfterYield := false
	for runCtx.Err() == nil {
		if sharedCLI {
			f, waited, ok := m.acquireCLILock(runCtx, done, pairingDir)
			if !ok {
				m.finishRun(done, server)
				return
			}
			setLock(f)
			if waited || reloadAfterYield {
				reloadAfterYield = false
				nextP, nextKey, action := m.reloadSharedPairing(done, pairingDir, server, p, key)
				switch action {
				case reloadRevoked:
					m.finishRun(done, server)
					closeLock()
					if m.onRevoked != nil {
						m.onRevoked(server, p.MachineID)
					}
					return
				case reloadSwitchedServer:
					closeLock()
					sharedCLI = false
					pairingDir = remoteServerDir(m.stateDir, server)
					persistIsolatedPairing(pairingDir, server, p, key)
					m.notifyStatus()
				case reloadUpdated:
					p = nextP
					key = nextKey
				}
				m.setStateIfCurrent(done, execStateConnecting)
			}
		}

		le := m.env()
		x, err := hostexec.New(hostexec.Config{
			Dir:   wsclient.ExecDir(pairingDir),
			Root:  home,
			Shell: le.shell,
			Env:   userEnv(le.env),
		})
		if err != nil {
			slog.Warn("desktop: create remote hostexec", "server", server, "err", err)
			m.finishRun(done, server)
			return
		}
		m.mu.Lock()
		if m.runDone == done {
			m.exec = x
		}
		m.mu.Unlock()

		var (
			yieldedToCLI atomic.Bool
			wasConnected atomic.Bool
			sessionErr   error
		)
		sessionCtx, sessionCancel := context.WithCancel(runCtx)
		sessionDone := make(chan struct{})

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
				if yieldedToCLI.Load() {
					return
				}
				next := mapWSState(st)
				if next == execStateConnected {
					wasConnected.Store(true)
				}
				changed := false
				m.mu.Lock()
				if m.runDone == done && !yieldedToCLI.Load() && m.state != next {
					m.state = next
					changed = true
				}
				m.mu.Unlock()
				m.notifyStatus()
				if changed && (next == execStateConnected || next == execStateStopped) {
					m.notifyStateChange(server, next)
				}
			},
		}

		go func() {
			defer close(sessionDone)
			sessionErr = m.runClient(sessionCtx, cfg)
			x.Close()
			m.mu.Lock()
			if m.runDone == done && m.exec == x {
				m.exec = nil
			}
			m.mu.Unlock()
		}()

		yieldDir := ""
		if sharedCLI {
			yieldDir = pairingDir
		}
		yieldCancel, yieldDone := m.startYieldListener(runCtx, done, yieldDir, &yieldedToCLI, sessionCancel, sessionDone, closeLock)

		<-sessionDone
		sessionCancel()
		if yieldedToCLI.Load() {
			<-yieldDone
			yieldCancel()
			if wasConnected.Load() {
				m.notifyStateChange(server, execStateStopped)
			}
			reloadAfterYield = true
			continue
		}

		yieldCancel()
		<-yieldDone
		wasActive := m.finishRun(done, server)
		// Release the OS lock before invoking onRevoked so ClearPairing can acquire it.
		closeLock()
		if errors.Is(sessionErr, wsclient.ErrRevoked) {
			slog.Warn("desktop: remote machine revoked", "server", server, "machine_id", p.MachineID)
			if m.onRevoked != nil {
				m.onRevoked(server, p.MachineID)
			}
		} else if sessionErr != nil && runCtx.Err() == nil {
			slog.Warn("desktop: remote executor stopped", "server", server, "err", sessionErr)
		}
		if wasActive || wasConnected.Load() {
			m.notifyStateChange(server, execStateStopped)
		}
		return
	}
	m.finishRun(done, server)
}

func (m *remoteExecManager) setStateIfCurrent(done chan struct{}, next remoteExecState) {
	m.mu.Lock()
	if m.runDone == done {
		m.state = next
	}
	m.mu.Unlock()
	m.notifyStatus()
}

func (m *remoteExecManager) finishRun(done chan struct{}, _ string) bool {
	var wasConnected bool
	m.mu.Lock()
	if m.runDone == done {
		wasConnected = m.state == execStateConnected
		m.exec = nil
		m.state = execStateStopped
		m.runCancel = nil
		m.runDone = nil
	}
	m.mu.Unlock()
	m.notifyStatus()
	return wasConnected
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

// stop stops both any in-flight pairing flow and any active remote executor.
func (m *remoteExecManager) stop() {
	m.cancelPairing()
	m.stopRun()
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
