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
	waitPair          func(context.Context, *http.Client, *wsclient.StartedPair) (proto.PairPollResponse, error)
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
	m.waitPair = m.defaultWaitPair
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

// start launches the remote hostexec executor + wsclient loop for server.
// When sharedCLIDir is non-empty it coordinates with cmd/mochy via an exclusive
// OS lock on sharedCLIDir and shares wsclient.ExecDir(sharedCLIDir). Any
// previously running executor is stopped cleanly first.
func (m *remoteExecManager) start(parent context.Context, server string, p serverPairing, key ed25519.PrivateKey, sharedCLIDir string) error {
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

	go m.runLoop(runCtx, done, server, p, key, sharedCLIDir, home)
	return nil
}

func (m *remoteExecManager) runLoop(runCtx context.Context, done chan struct{}, server string, p serverPairing, key ed25519.PrivateKey, sharedCLIDir, home string) {
	var lock *os.File
	closeLock := func() {
		if lock != nil {
			if cerr := lock.Close(); cerr != nil {
				slog.Warn("desktop: close cli dir lock", "dir", sharedCLIDir, "err", cerr)
			}
			lock = nil
		}
	}
	defer close(done)
	defer closeLock()

	execDir := remoteExecDir(m.stateDir, server)
	if sharedCLIDir != "" {
		f, waited, ok := m.acquireCLILock(runCtx, done, sharedCLIDir)
		if !ok {
			m.finishRun(done, server)
			return
		}
		lock = f
		execDir = wsclient.ExecDir(sharedCLIDir)
		if waited {
			cliCfg, cliKey, lerr := wsclient.LoadPairing(sharedCLIDir)
			switch {
			case errors.Is(lerr, wsclient.ErrNotPaired):
				m.finishRun(done, server)
				closeLock()
				if m.onRevoked != nil {
					m.onRevoked(server, p.MachineID)
				}
				return
			case lerr == nil && cliCfg != nil && sameNormalizedServer(cliCfg.Server, server):
				p.MachineID = cliCfg.MachineID
				p.Name = cliCfg.Name
				key = cliKey
				m.mu.Lock()
				if m.runDone == done {
					m.machineID = p.MachineID
				}
				m.mu.Unlock()
			case lerr == nil && cliCfg != nil && cliCfg.Server != "" && !sameNormalizedServer(cliCfg.Server, server):
				// CLI switched to a different server while we waited; release
				// the shared lock and run isolated in Desktop's own exec dir.
				closeLock()
				execDir = remoteExecDir(m.stateDir, server)
			}
			m.mu.Lock()
			if m.runDone == done {
				m.state = execStateConnecting
			}
			m.mu.Unlock()
			m.notifyStatus()
		}
	}

	le := m.env()
	x, err := hostexec.New(hostexec.Config{
		Dir:   execDir,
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
			next := mapWSState(st)
			changed := false
			m.mu.Lock()
			if m.runDone == done && m.state != next {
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

	err = m.runClient(runCtx, cfg)
	x.Close()
	wasActive := m.finishRun(done, server)
	// Release the OS lock before invoking onRevoked so ClearPairing can acquire it.
	closeLock()
	if errors.Is(err, wsclient.ErrRevoked) {
		slog.Warn("desktop: remote machine revoked", "server", server, "machine_id", p.MachineID)
		if m.onRevoked != nil {
			m.onRevoked(server, p.MachineID)
		}
	} else if err != nil && runCtx.Err() == nil {
		slog.Warn("desktop: remote executor stopped", "server", server, "err", err)
	}
	if wasActive {
		m.notifyStateChange(server, execStateStopped)
	}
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
	m.mu.Lock()
	if m.runDone == done {
		m.state = execStateCLIActive
	}
	m.mu.Unlock()
	m.notifyStatus()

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
