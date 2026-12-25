//go:build darwin || linux || windows

package main

import (
	"context"
	"crypto/ed25519"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mochyai/mochy/internal/host/app"
	"github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/machine/transport/wsclient"
)

const serverProbeTimeout = 4 * time.Second

// controller coordinates runtime mode switching (ModeWeb <-> ModeLocal),
// persisted shell state, the built-in connection card, and the embedded remote
// executor over a single process lifetime.
type controller struct {
	ctx           context.Context
	cfg           config
	stateDir      string
	defaultWebURL string
	env           func() localExecEnv
	w             *windows
	remote        *remoteExecManager
	onMetrics     func(http.Handler)

	// Injectable hooks for deterministic tests.
	probeFn   func(context.Context, string) error
	confirmFn func(title, action, msgOne, msgMany, msgUnknown string, onConfirm func())
	bootLocal func(ctx context.Context, onReady func(base string, ticket func() string, runs func(context.Context) (int, error))) (domain.StopReason, error)

	opMu sync.Mutex // serializes mode/server transitions and shutdown

	mu           sync.Mutex
	state        *shellState
	activeMode   shellMode
	activeWebURL string
	onCard       bool
	curCardMode  cardMode
	localCancel  context.CancelFunc
	localDone    chan struct{}
	fatalStop    chan localStopOutcome
}

type localStopOutcome struct {
	reason domain.StopReason
	err    error
}

func resolvedDefaultWebURL() string {
	raw := strings.TrimSpace(defaultWebURL)
	if raw == "" {
		return ""
	}
	norm, err := wsclient.NormalizeServer(raw)
	if err != nil {
		slog.Warn("desktop: invalid built-in default web url", "err", err)
		return ""
	}
	return norm
}

func windowTitleFor(mode shellMode, webURL, defURL string, onCard bool, cm cardMode) string {
	if mode == modeLocal {
		return "Mochy · 本地独立"
	}
	if webURL == "" || (onCard && cm == cardModeSetup) {
		return "Mochy"
	}
	if defURL != "" && webURL == defURL {
		return "Mochy"
	}
	if h := hostOf(webURL); h != "" {
		return "Mochy · " + h
	}
	return "Mochy"
}

func newController(ctx context.Context, cfg config, stateDir, defWebURL string, st *shellState, env func() localExecEnv, w *windows, onMetrics func(http.Handler)) *controller {
	c := &controller{
		ctx:           ctx,
		cfg:           cfg,
		stateDir:      stateDir,
		defaultWebURL: defWebURL,
		env:           env,
		w:             w,
		onMetrics:     onMetrics,
		state:         st,
		probeFn:       probeServer,
		fatalStop:     make(chan localStopOutcome, 1),
	}
	if w != nil {
		w.ctrl = c
		c.confirmFn = w.confirmIfBusy
	}
	c.remote = newRemoteExecManager(stateDir, env, c.syncMenus, c.handleRevoked)
	c.bootLocal = c.runLocalServer
	return c
}

// run serves the single-instance control channel for the entire process
// lifetime, enters the initial mode, and drains cleanly when ctx ends or
// SIGINT/SIGTERM arrives.
func (c *controller) run(inst *app.Instance) (domain.StopReason, error) {
	sigCtx, stopSig := signal.NotifyContext(c.ctx, os.Interrupt, syscall.SIGTERM)
	defer stopSig()

	openFn := app.LogOpenWindow(slog.Default())
	var drainingFn func()
	if c.w != nil {
		sh := c.w.shell()
		openFn = sh.open
		drainingFn = sh.draining
	}
	ctrlCtx, stopCtrl := context.WithCancel(context.Background())
	ctrlDone := make(chan struct{})
	go func() {
		defer close(ctrlDone)
		if err := inst.ServeControl(ctrlCtx, openFn); err != nil {
			fmt.Fprintf(stderr, "desktop: control channel: %v\n", err)
		}
	}()
	defer func() {
		stopCtrl()
		<-ctrlDone
	}()

	initMode, initURL := c.initialTarget()
	c.enterMode(initMode, initURL, true)

	select {
	case <-sigCtx.Done():
		if drainingFn != nil {
			drainingFn()
		}
		c.shutdown()
		return domain.StopDrained, nil
	case out := <-c.fatalStop:
		c.shutdown()
		return out.reason, out.err
	}
}

func (c *controller) initialTarget() (shellMode, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	mode := c.state.Mode
	if c.cfg.Mode != "" {
		mode = shellMode(c.cfg.Mode)
	}
	webURL := c.state.WebURL
	if c.cfg.WebURL != "" {
		webURL = c.cfg.WebURL
	}
	return mode, webURL
}

func (c *controller) shutdown() {
	c.opMu.Lock()
	defer c.opMu.Unlock()
	c.remote.stop()
	c.stopLocalLocked()
}

func (c *controller) enterMode(mode shellMode, webURL string, ensureWindow bool) {
	c.opMu.Lock()
	defer c.opMu.Unlock()
	if c.ctx.Err() != nil {
		return
	}
	if mode == modeLocal {
		c.enterLocalLocked()
		return
	}
	c.enterWebLocked(webURL, ensureWindow)
}

func (c *controller) enterLocalLocked() {
	c.remote.stop()
	c.stopLocalLocked()

	c.mu.Lock()
	c.activeMode = modeLocal
	c.onCard = false
	c.curCardMode = ""
	c.mu.Unlock()
	c.syncMenus()

	localCtx, cancel := context.WithCancel(c.ctx)
	done := make(chan struct{})
	c.mu.Lock()
	c.localCancel = cancel
	c.localDone = done
	c.mu.Unlock()

	go func() {
		defer close(done)
		reason, err := c.bootLocal(localCtx, func(base string, ticket func() string, runs func(context.Context) (int, error)) {
			if c.w != nil {
				c.w.serving(base, ticket, runs)
			}
			c.syncMenus()
		})
		if c.w != nil {
			c.w.clearLocalTarget()
		}
		if localCtx.Err() == nil && c.ctx.Err() == nil {
			select {
			case c.fatalStop <- localStopOutcome{reason: reason, err: err}:
			default:
			}
		}
	}()
}

func (c *controller) stopLocalLocked() {
	c.mu.Lock()
	cancel := c.localCancel
	done := c.localDone
	c.localCancel = nil
	c.localDone = nil
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

func (c *controller) runLocalServer(ctx context.Context, onReady func(string, func() string, func(context.Context) (int, error))) (domain.StopReason, error) {
	sh := c.w.shell()
	d, err := newDesktop(c.cfg, c.env, sh.ui, c.onMetrics)
	if err != nil {
		return "", err
	}
	r, err := d.boot.Run(ctx, d.in)
	if err != nil {
		return "", err
	}
	fmt.Fprintf(stderr, "desktop: listening on %s\n", r.RT.Addr())
	onReady("http://"+r.RT.Addr(), d.ticket, activeRuns(r))
	<-ctx.Done()
	if sh.drainGrace != nil {
		if g := sh.drainGrace(); g > 0 {
			d.drain.CapGrace(g)
		}
	}
	reason, derr := d.drain.Run(context.Background())
	fmt.Fprintf(stderr, "desktop: stopped (%s)\n", reason)
	return reason, derr
}

func (c *controller) enterWebLocked(webURL string, ensureWindow bool) {
	c.stopLocalLocked()
	c.remote.stop()

	c.mu.Lock()
	c.activeMode = modeWeb
	c.activeWebURL = webURL
	c.mu.Unlock()

	remoteRuns := func(context.Context) (int, error) { return c.remote.active(), nil }

	if webURL == "" {
		c.showCardLocked(modeWeb, cardModeSetup, "", "", remoteRuns)
		return
	}

	probeCtx, cancel := context.WithTimeout(c.ctx, serverProbeTimeout)
	err := c.probeFn(probeCtx, webURL)
	cancel()
	if err != nil {
		c.showCardLocked(modeWeb, cardModeError, webURL, err.Error(), remoteRuns)
		return
	}

	c.mu.Lock()
	c.onCard = false
	c.curCardMode = ""
	enabled := c.state.ExecutorEnabled
	pairing, paired := c.state.Pairings[webURL]
	prompted := c.state.AutoPairPrompted[webURL]
	c.mu.Unlock()

	navURL := webURL
	if enabled && paired {
		key, kerr := loadServerKey(c.stateDir, pairing)
		if kerr != nil {
			slog.Warn("desktop: invalid saved pairing key; clearing", "server", webURL, "err", kerr)
			c.clearPairing(webURL, pairing.MachineID)
			paired = false
		} else if serr := c.remote.start(c.ctx, webURL, pairing, key); serr != nil {
			slog.Warn("desktop: start remote executor", "server", webURL, "err", serr)
		}
	}
	if enabled && !paired && !prompted {
		c.markAutoPairPrompted(webURL)
		if vURL, perr := c.remote.beginPairing(c.ctx, webURL, c.handlePaired); perr == nil && vURL != "" {
			navURL = vURL
		} else if perr != nil {
			slog.Warn("desktop: auto pair start failed", "server", webURL, "err", perr)
		}
	}

	title := windowTitleFor(modeWeb, webURL, c.defaultWebURL, false, "")
	if c.w != nil {
		c.w.setWebURLTarget(webURL, navURL, title, remoteRuns, ensureWindow)
	}
	c.syncMenus()
}

func (c *controller) showCardLocked(mode shellMode, cm cardMode, currentURL, errMsg string, runs func(context.Context) (int, error)) {
	nonce := newCardNonce()
	html, err := renderConnectCard(connectCardData{
		Mode:         cm,
		CurrentURL:   currentURL,
		DefaultURL:   c.defaultWebURL,
		ErrorMessage: errMsg,
		Nonce:        nonce,
	})
	if err != nil {
		slog.Error("desktop: render connect card", "err", err)
		return
	}
	c.mu.Lock()
	c.onCard = true
	c.curCardMode = cm
	c.mu.Unlock()
	title := windowTitleFor(mode, currentURL, c.defaultWebURL, true, cm)
	if c.w != nil {
		c.w.setCardTarget(mode, currentURL, html, nonce, title, runs)
	}
	c.syncMenus()
}

func (c *controller) menuState() menuSnapshot {
	c.mu.Lock()
	mode := c.activeMode
	webURL := c.activeWebURL
	enabled := c.state.ExecutorEnabled
	_, paired := c.state.Pairings[webURL]
	c.mu.Unlock()
	canOpen := false
	if mode == modeWeb {
		canOpen = webURL != ""
	} else if c.w != nil {
		canOpen = c.w.ready()
	}
	return menuSnapshot{
		Mode:            mode,
		WebURL:          webURL,
		ExecutorEnabled: enabled,
		Paired:          paired,
		ExecState:       c.remote.status(),
		CanOpenBrowser:  canOpen,
	}
}

func (c *controller) syncMenus() {
	if c.w != nil {
		c.w.syncMenus(c.menuState())
	}
}

func (c *controller) handlePaired(server, machineID, name string, key ed25519.PrivateKey) {
	c.opMu.Lock()
	defer c.opMu.Unlock()
	c.mu.Lock()
	err := commitServerPairing(c.stateDir, c.state, server, machineID, name, key)
	stillTarget := c.activeMode == modeWeb && c.activeWebURL == server && c.state.ExecutorEnabled
	p := c.state.Pairings[server]
	c.mu.Unlock()
	if err != nil {
		slog.Error("desktop: commit pairing", "server", server, "err", err)
		return
	}
	if stillTarget && c.ctx.Err() == nil {
		if serr := c.remote.start(c.ctx, server, p, key); serr != nil {
			slog.Warn("desktop: start remote executor after pair", "server", server, "err", serr)
		}
	}
	c.syncMenus()
}
