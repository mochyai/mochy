//go:build darwin || linux || windows

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/mochyai/mochy/internal/host/app"
	"github.com/mochyai/mochy/internal/host/domain"
)

const serverProbeTimeout = 4 * time.Second

type cardSnapshot struct {
	active   bool
	mode     cardMode
	errMsg   string
	nonce    string
	draftURL string
	single   bool
}

type localStopOutcome struct {
	reason domain.StopReason
	err    error
}

// controller coordinates runtime mode switching (ModeWeb <-> ModeLocal),
// persisted shell state, the built-in connection card, and the embedded remote
// executor over a single process lifetime.
type authWaitWindow struct {
	win      application.Window
	returnTo string
}

type controller struct {
	ctx           context.Context
	cancel        context.CancelFunc
	cfg           config
	stateDir      string
	cliDir        string
	defaultWebURL string
	env           func() localExecEnv
	w             *windows
	remote        *remoteExecManager
	auth          *authHandoffManager
	onMetrics     func(http.Handler)

	// Injectable hooks for deterministic tests.
	probeFn      func(context.Context, string) error
	confirmFn    func(title, action, msgOne, msgMany, msgUnknown string, onConfirm func())
	bootLocal    func(ctx context.Context, onReady func(base string, ticket func() string, runs func(context.Context) (int, error))) (domain.StopReason, error)
	systemLocale func() desktopLocale

	opMu sync.Mutex // serializes mode/server transitions and shutdown

	mu                 sync.Mutex
	state              *shellState
	activeMode         shellMode
	activeWebURL       string
	curCard            cardSnapshot
	preEditCard        *cardSnapshot
	authWin            application.Window
	authWaitWins       []authWaitWindow
	inWindowNavPermits map[uint]string
	probeCancel        context.CancelFunc
	localCancel        context.CancelFunc
	localResult        chan localStopOutcome
	fatalStop          chan localStopOutcome
}

func newController(parent context.Context, cfg config, stateDir, cliDir, defWebURL string, st *shellState, env func() localExecEnv, w *windows, onMetrics func(http.Handler)) *controller {
	ctx, cancel := context.WithCancel(parent)
	initLoc := w.currentLocale()
	initPref := "system"
	if savedLoc, ok := parseStoredLocale(st.Locale); ok {
		initLoc = savedLoc
		initPref = string(savedLoc)
	}
	w.setLocale(initLoc, initPref)
	w.setThemePref(st.Theme)
	c := &controller{
		ctx:           ctx,
		cancel:        cancel,
		cfg:           cfg,
		stateDir:      stateDir,
		cliDir:        cliDir,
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
	c.remote.onStateChange = func(server string, _ remoteExecState) {
		c.notifyMachinesChanged(server)
	}
	c.initAuthHandoff()
	c.bootLocal = c.runLocalServer
	c.systemLocale = func() desktopLocale {
		return resolveDesktopLocale("", os.Getenv, osPreferredLanguage)
	}
	return c
}

func (c *controller) resolveSystemLocale() desktopLocale {
	if c.systemLocale != nil {
		return c.systemLocale()
	}
	return resolveDesktopLocale("", os.Getenv, osPreferredLanguage)
}

func (c *controller) syncWebTheme(raw string) {
	stored := normalizeStoredTheme(raw)
	c.mu.Lock()
	if c.state.Theme != stored {
		c.state.Theme = stored
		if err := saveShellState(c.stateDir, c.state); err != nil {
			slog.Warn("desktop: save theme", "err", err)
		}
	}
	c.mu.Unlock()
	c.w.setThemePref(stored)
}

func (c *controller) syncWebLocale(pref string) {
	wantedPref, ok := normalizeLocalePref(pref)
	if !ok {
		wantedPref = "system"
	}
	wantedStored := ""
	effectiveLoc := c.resolveSystemLocale()
	if wantedPref != "system" {
		wantedStored = wantedPref
		effectiveLoc = desktopLocale(wantedPref)
	}

	c.mu.Lock()
	prevLoc := c.w.currentLocale()
	changedState := c.state.Locale != wantedStored
	if changedState {
		c.state.Locale = wantedStored
		if err := saveShellState(c.stateDir, c.state); err != nil {
			slog.Warn("desktop: save locale", "err", err)
		}
	}
	c.w.setLocale(effectiveLoc, wantedPref)
	mode := c.activeMode
	onCard := c.curCard.active
	c.mu.Unlock()

	if prevLoc != effectiveLoc {
		if mode == modeLocal && !onCard {
			c.w.updateWindowTitle(windowTitleForLocale(effectiveLoc, modeLocal, "", "", false, ""))
		}
		c.syncMenus()
	} else {
		c.w.pushAllFrameSnapshots()
	}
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

func (c *controller) setProbeCancel(cancel context.CancelFunc) {
	c.mu.Lock()
	c.probeCancel = cancel
	c.mu.Unlock()
}

func (c *controller) cancelProbe() {
	c.mu.Lock()
	cancel := c.probeCancel
	c.probeCancel = nil
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (c *controller) shutdown() (domain.StopReason, error) {
	c.cancel()
	c.opMu.Lock()
	defer c.opMu.Unlock()
	c.auth.cancel()
	c.stopRemoteLocked()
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
	c.stopRemoteLocked()
	if reason, err, had := c.stopLocalLocked(); had && err != nil {
		slog.Warn("desktop: local server drain", "reason", reason, "err", err)
	}

	c.mu.Lock()
	c.activeMode = modeLocal
	c.curCard = cardSnapshot{}
	c.preEditCard = nil
	c.authWin = nil
	c.clearAuthWaitLocked()
	c.clearInWindowAuthLocked()
	c.mu.Unlock()
	c.w.enterLocalPending(windowTitleForLocale(c.w.currentLocale(), modeLocal, "", "", false, ""))
	c.showCardOverlayLocked(modeLocal, cardModeLaunch, "", "", false, nil)

	localCtx, cancel := context.WithCancel(c.ctx)
	resCh := make(chan localStopOutcome, 1)
	c.mu.Lock()
	c.localCancel = cancel
	c.localResult = resCh
	c.mu.Unlock()

	go func() {
		reason, err := c.bootLocal(localCtx, func(base string, ticket func() string, runs func(context.Context) (int, error)) {
			c.mu.Lock()
			keepCard := c.curCard.active && c.curCard.mode != cardModeLaunch
			if !keepCard {
				c.curCard = cardSnapshot{}
			}
			dispatch := c.w.prepareLocalReady(base, ticket, runs, keepCard)
			c.mu.Unlock()
			dispatch()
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

func (c *controller) needsAutoPair(webURL string) bool {
	if webURL == "" {
		return false
	}
	c.mu.Lock()
	active := c.activeMode == modeWeb && c.activeWebURL == webURL
	enabled := c.state.ExecutorEnabled
	prompted := c.state.AutoPairPrompted[webURL]
	cliDir := c.cliDir
	c.mu.Unlock()
	if !active || !enabled || prompted || c.remote.activeFor(webURL) {
		return false
	}
	return !hasServerPairing(c.stateDir, cliDir, webURL)
}

func (c *controller) ensureSessionExecutorLocked(webURL string) {
	if webURL == "" || c.ctx.Err() != nil {
		return
	}
	c.mu.Lock()
	stillTarget := c.activeMode == modeWeb && c.activeWebURL == webURL
	enabled := c.state.ExecutorEnabled
	prompted := c.state.AutoPairPrompted[webURL]
	c.mu.Unlock()
	if !stillTarget || !enabled || c.remote.activeFor(webURL) {
		return
	}
	if c.startPairedExecutorLocked(webURL) {
		return
	}
	if !prompted {
		c.remote.beginPairing(c.ctx, webURL, c.pushPendingPairScript, c.handlePaired)
	}
}

func (c *controller) needsSessionReady(webURL string) bool {
	if webURL == "" {
		return false
	}
	if c.needsAutoPair(webURL) {
		return true
	}
	c.mu.Lock()
	waiting := c.activeMode == modeWeb && c.activeWebURL == webURL && len(c.authWaitWins) > 0
	c.mu.Unlock()
	return waiting
}

func (c *controller) handleSessionReady(webURL string) {
	c.opMu.Lock()
	defer c.opMu.Unlock()
	c.ensureSessionExecutorLocked(webURL)
	var waiting []authWaitWindow
	c.mu.Lock()
	if c.activeMode == modeWeb && c.activeWebURL == webURL && len(c.authWaitWins) > 0 {
		waiting = c.authWaitWins
		c.authWaitWins = nil
	}
	c.mu.Unlock()
	if len(waiting) > 0 {
		c.w.restoreWaitingWindows(waiting)
	}
}

func (c *controller) enterWebLocked(webURL string, ensureWindow bool) {
	if reason, err, had := c.stopLocalLocked(); had && err != nil {
		slog.Warn("desktop: local server drain on mode switch", "reason", reason, "err", err)
	}
	c.auth.cancel()
	c.stopRemoteLocked()

	c.mu.Lock()
	c.activeMode = modeWeb
	c.activeWebURL = webURL
	c.preEditCard = nil
	c.authWin = nil
	c.clearAuthWaitLocked()
	c.clearInWindowAuthLocked()
	c.mu.Unlock()

	if webURL == "" {
		c.showWebCardLocked("", cardModeSetup, "", c.remoteRuns())
		return
	}

	if ensureWindow {
		c.showWebCardLocked(webURL, cardModeLaunch, "", c.remoteRuns())
	}

	probeCtx, cancel := context.WithTimeout(c.ctx, serverProbeTimeout)
	c.setProbeCancel(cancel)
	err := c.probeFn(probeCtx, webURL)
	c.setProbeCancel(nil)
	canceled := errors.Is(probeCtx.Err(), context.Canceled)
	cancel()
	if canceled {
		return
	}
	ensureAfterProbe := ensureWindow && !c.w.takeLaunchDismissed()
	if err != nil {
		c.showWebCardWithEnsureLocked(webURL, cardModeError, err.Error(), c.remoteRuns(), ensureAfterProbe)
		return
	}

	c.mu.Lock()
	c.curCard = cardSnapshot{}
	enabled := c.state.ExecutorEnabled
	c.mu.Unlock()

	if enabled {
		c.startPairedExecutorLocked(webURL)
	}

	title := windowTitleForLocale(c.w.currentLocale(), modeWeb, webURL, c.defaultWebURL, false, "")
	c.w.setWebMode(webURL, title, c.remoteRuns(), ensureAfterProbe)
	c.syncMenus()
}

func (c *controller) showWebCardLocked(serverURL string, cm cardMode, errMsg string, runs func(context.Context) (int, error)) {
	c.showWebCardWithEnsureLocked(serverURL, cm, errMsg, runs, true)
}

func (c *controller) showWebCardWithEnsureLocked(serverURL string, cm cardMode, errMsg string, runs func(context.Context) (int, error), ensureWindow bool) {
	loc := c.w.currentLocale()
	nonce := newCardNonce()
	html, err := renderConnectCard(connectCardData{
		Mode:         cm,
		Locale:       loc,
		Theme:        c.w.currentThemePref(),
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
	c.curCard = cardSnapshot{active: true, mode: cm, errMsg: errMsg, nonce: nonce}
	c.authWin = nil
	c.clearAuthWaitLocked()
	c.mu.Unlock()
	title := windowTitleForLocale(loc, modeWeb, serverURL, c.defaultWebURL, true, cm)
	c.w.setWebCard(serverURL, cm, html, nonce, title, runs, ensureWindow)
	c.syncMenus()
}

func (c *controller) showCardOverlayLocked(mode shellMode, cm cardMode, draftURL, errMsg string, single bool, target application.Window) {
	loc := c.w.currentLocale()
	nonce := newCardNonce()
	html, err := renderConnectCard(connectCardData{
		Mode:         cm,
		Locale:       loc,
		Theme:        c.w.currentThemePref(),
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
	c.curCard = cardSnapshot{active: true, mode: cm, errMsg: errMsg, nonce: nonce, draftURL: draftURL, single: single}
	activeURL := c.activeWebURL
	c.mu.Unlock()
	title := windowTitleForLocale(loc, mode, activeURL, c.defaultWebURL, true, cm)
	c.w.showCardOverlay(cm, html, nonce, title, single, target)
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
	onCard := c.curCard.active
	cliDir := c.cliDir
	c.mu.Unlock()
	loc := c.w.currentLocale()
	paired := hasServerPairing(c.stateDir, cliDir, webURL)
	canOpen := false
	if mode == modeWeb {
		canOpen = webURL != ""
	} else {
		canOpen = c.w.localServing()
	}
	return menuSnapshot{
		Locale:          loc,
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
