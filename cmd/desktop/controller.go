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
	"sync"
	"syscall"
	"time"

	"github.com/mochyai/mochy/internal/host/app"
	"github.com/mochyai/mochy/internal/host/domain"
)

const serverProbeTimeout = 4 * time.Second

type cardSnapshot struct {
	active bool
	mode   cardMode
	errMsg string
}

type localStopOutcome struct {
	reason domain.StopReason
	err    error
}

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
	auth          *authHandoffManager
	onMetrics     func(http.Handler)

	// Injectable hooks for deterministic tests.
	probeFn   func(context.Context, string) error
	confirmFn func(title, action, msgOne, msgMany, msgUnknown string, onConfirm func())
	bootLocal func(ctx context.Context, onReady func(base string, ticket func() string, runs func(context.Context) (int, error))) (domain.StopReason, error)

	opMu sync.Mutex // serializes mode/server transitions and shutdown

	mu                sync.Mutex
	state             *shellState
	activeMode        shellMode
	activeWebURL      string
	curCard           cardSnapshot
	preEditCard       *cardSnapshot
	allowInWindowAuth bool
	localCancel       context.CancelFunc
	localResult       chan localStopOutcome
	fatalStop         chan localStopOutcome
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
	w.ctrl = c
	c.confirmFn = w.confirmIfBusy
	c.remote = newRemoteExecManager(stateDir, env, c.syncMenus, c.handleRevoked)
	c.initAuthHandoff()
	c.bootLocal = c.runLocalServer
	return c
}

// run serves the single-instance control channel for the entire process
// lifetime, enters the initial mode, and drains cleanly when ctx ends or
// SIGINT/SIGTERM arrives.
func (c *controller) run(inst *app.Instance) (domain.StopReason, error) {
	sigCtx, stopSig := signal.NotifyContext(c.ctx, os.Interrupt, syscall.SIGTERM)
	defer stopSig()

	sh := c.w.shell()
	defer startControlChannel(inst, sh.open)()

	initMode, initURL := c.initialTarget()
	c.enterMode(initMode, initURL, true)

	select {
	case <-sigCtx.Done():
		sh.draining()
		return c.shutdown()
	case out := <-c.fatalStop:
		_, _ = c.shutdown() // fatalStop already holds the primary stop outcome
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

func (c *controller) shutdown() (domain.StopReason, error) {
	c.opMu.Lock()
	defer c.opMu.Unlock()
	c.auth.cancel()
	c.remote.stop()
	reason, err, hadLocal := c.stopLocalLocked()
	if hadLocal {
		return reason, err
	}
	return domain.StopDrained, nil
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
	c.auth.cancel()
	c.remote.stop()
	if reason, err, had := c.stopLocalLocked(); had && err != nil {
		slog.Warn("desktop: local server drain", "reason", reason, "err", err)
	}

	c.mu.Lock()
	c.activeMode = modeLocal
	c.curCard = cardSnapshot{}
	c.preEditCard = nil
	c.mu.Unlock()
	c.syncMenus()

	localCtx, cancel := context.WithCancel(c.ctx)
	resCh := make(chan localStopOutcome, 1)
	c.mu.Lock()
	c.localCancel = cancel
	c.localResult = resCh
	c.mu.Unlock()

	go func() {
		reason, err := c.bootLocal(localCtx, func(base string, ticket func() string, runs func(context.Context) (int, error)) {
			c.mu.Lock()
			onCard := c.curCard.active
			c.mu.Unlock()
			if onCard {
				c.w.setLocalReadyBackground(base, ticket, runs)
			} else {
				c.w.serving(base, ticket, runs)
			}
			c.syncMenus()
		})
		c.w.clearLocalTarget()
		out := localStopOutcome{reason: reason, err: err}
		resCh <- out
		if localCtx.Err() == nil && c.ctx.Err() == nil {
			select {
			case c.fatalStop <- out:
			default:
			}
		}
	}()
}

func (c *controller) stopLocalLocked() (domain.StopReason, error, bool) {
	c.mu.Lock()
	cancel := c.localCancel
	resCh := c.localResult
	c.localCancel = nil
	c.localResult = nil
	c.mu.Unlock()
	if cancel == nil || resCh == nil {
		return "", nil, false
	}
	cancel()
	out := <-resCh
	return out.reason, out.err, true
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

func (c *controller) remoteRuns() func(context.Context) (int, error) {
	return func(context.Context) (int, error) { return c.remote.active(), nil }
}

func (c *controller) enterWebLocked(webURL string, ensureWindow bool) {
	if reason, err, had := c.stopLocalLocked(); had && err != nil {
		slog.Warn("desktop: local server drain on mode switch", "reason", reason, "err", err)
	}
	c.auth.cancel()
	c.remote.stop()

	c.mu.Lock()
	c.activeMode = modeWeb
	c.activeWebURL = webURL
	c.preEditCard = nil
	c.allowInWindowAuth = false
	c.mu.Unlock()

	if webURL == "" {
		c.showWebCardLocked("", cardModeSetup, "", c.remoteRuns())
		return
	}

	probeCtx, cancel := context.WithTimeout(c.ctx, serverProbeTimeout)
	err := c.probeFn(probeCtx, webURL)
	cancel()
	if err != nil {
		c.showWebCardLocked(webURL, cardModeError, err.Error(), c.remoteRuns())
		return
	}

	c.mu.Lock()
	c.curCard = cardSnapshot{}
	enabled := c.state.ExecutorEnabled
	pairing, paired := c.state.Pairings[webURL]
	prompted := c.state.AutoPairPrompted[webURL]
	c.mu.Unlock()

	oneShotURL := ""
	if enabled && paired {
		paired = c.startPairedExecutorLocked(webURL, pairing)
	}
	if enabled && !paired && !prompted {
		c.markAutoPairPrompted(webURL)
		if vURL, perr := c.remote.beginPairing(c.ctx, webURL, c.handlePaired); perr == nil && vURL != "" && vURL != webURL {
			oneShotURL = vURL
		} else if perr != nil {
			slog.Warn("desktop: auto pair start failed", "server", webURL, "err", perr)
		}
	}

	title := windowTitleFor(modeWeb, webURL, c.defaultWebURL, false, "")
	c.w.setWebMode(webURL, oneShotURL, title, c.remoteRuns(), ensureWindow)
	c.syncMenus()
}

// startPairedExecutorLocked loads the saved key for pairing and starts the
// remote executor. If the key file is missing or corrupt it clears the broken
// pairing and returns false.
func (c *controller) startPairedExecutorLocked(webURL string, pairing serverPairing) bool {
	key, err := loadServerKey(c.stateDir, pairing)
	if err != nil {
		slog.Warn("desktop: invalid saved pairing key; clearing", "server", webURL, "err", err)
		c.clearPairing(webURL, pairing.MachineID)
		return false
	}
	if err := c.remote.start(c.ctx, webURL, pairing, key); err != nil {
		slog.Warn("desktop: start remote executor", "server", webURL, "err", err)
	}
	return true
}

func (c *controller) showWebCardLocked(serverURL string, cm cardMode, errMsg string, runs func(context.Context) (int, error)) {
	nonce := newCardNonce()
	html, script, err := renderConnectCard(connectCardData{
		Mode:         cm,
		CurrentURL:   serverURL,
		DefaultURL:   c.defaultWebURL,
		ErrorMessage: errMsg,
		Nonce:        nonce,
	})
	if err != nil {
		slog.Error("desktop: render connect card", "err", err)
		return
	}
	c.mu.Lock()
	c.curCard = cardSnapshot{active: true, mode: cm, errMsg: errMsg}
	c.mu.Unlock()
	title := windowTitleFor(modeWeb, serverURL, c.defaultWebURL, true, cm)
	c.w.setWebCard(serverURL, cm, html, script, nonce, title, runs)
	c.syncMenus()
}

func (c *controller) showCardOverlayLocked(mode shellMode, cm cardMode, draftURL, errMsg string) {
	nonce := newCardNonce()
	html, script, err := renderConnectCard(connectCardData{
		Mode:         cm,
		CurrentURL:   draftURL,
		DefaultURL:   c.defaultWebURL,
		ErrorMessage: errMsg,
		Nonce:        nonce,
	})
	if err != nil {
		slog.Error("desktop: render connect card", "err", err)
		return
	}
	c.mu.Lock()
	c.curCard = cardSnapshot{active: true, mode: cm, errMsg: errMsg}
	activeURL := c.activeWebURL
	c.mu.Unlock()
	title := windowTitleFor(mode, activeURL, c.defaultWebURL, true, cm)
	c.w.showCardOverlay(cm, html, script, nonce, title)
	c.syncMenus()
}

func (c *controller) menuState() menuSnapshot {
	c.mu.Lock()
	mode := c.activeMode
	webURL := c.activeWebURL
	if webURL == "" {
		webURL = c.state.WebURL
	}
	enabled := c.state.ExecutorEnabled
	_, paired := c.state.Pairings[webURL]
	onCard := c.curCard.active
	c.mu.Unlock()
	canOpen := false
	if mode == modeWeb {
		canOpen = webURL != ""
	} else {
		canOpen = c.w.ready()
	}
	return menuSnapshot{
		Mode:            mode,
		WebURL:          webURL,
		ExecutorEnabled: enabled,
		Paired:          paired,
		ExecState:       c.remote.status(),
		CanOpenBrowser:  canOpen,
		OnCard:          onCard,
	}
}

func (c *controller) syncMenus() {
	c.w.syncMenus(c.menuState())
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
