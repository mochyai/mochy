//go:build darwin || linux || windows

package main

import (
	"context"
	"errors"
	"log/slog"
	"runtime"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/mochyai/mochy/internal/host/hostui"
	"github.com/mochyai/mochy/internal/machine/transport/wsclient"
)

func (c *controller) clearInWindowAuthLocked() {
	c.inWindowNavPermits = nil
}

// permitInWindowNavForOS grants a one-shot in-window /api/auth/login permit
// for a concrete window on platforms with native WebView navigation guards
// (macOS/Linux). Windows win.SetURL natively bypasses JS NavigateEvent and
// never consumes a permit.
func (c *controller) permitInWindowNavForOS(goos string, win application.Window, webURL string) {
	if goos == "windows" || win == nil || webURL == "" {
		return
	}
	c.mu.Lock()
	if c.activeMode == modeWeb && c.activeWebURL == webURL {
		if c.inWindowNavPermits == nil {
			c.inWindowNavPermits = map[uint]string{}
		}
		c.inWindowNavPermits[win.ID()] = webURL
	}
	c.mu.Unlock()
}

func (c *controller) consumeInWindowNavPermitLocked(win application.Window, webURL string) bool {
	if win == nil || len(c.inWindowNavPermits) == 0 {
		return false
	}
	id := win.ID()
	if c.inWindowNavPermits[id] == webURL {
		delete(c.inWindowNavPermits, id)
		return true
	}
	return false
}

func (c *controller) clearAuthWaitLocked() {
	c.authWaitWins = nil
}

func (c *controller) addAuthWaitLocked(win application.Window, returnTo string) {
	if win == nil {
		return
	}
	id := win.ID()
	for i := range c.authWaitWins {
		if c.authWaitWins[i].win != nil && c.authWaitWins[i].win.ID() == id {
			c.authWaitWins[i] = authWaitWindow{win: win, returnTo: returnTo}
			return
		}
	}
	c.authWaitWins = append(c.authWaitWins, authWaitWindow{win: win, returnTo: returnTo})
}

func (c *controller) removeAuthWaitLocked(win application.Window) {
	if win == nil || len(c.authWaitWins) == 0 {
		return
	}
	id := win.ID()
	dst := c.authWaitWins[:0]
	for _, item := range c.authWaitWins {
		if item.win != nil && item.win.ID() != id {
			dst = append(dst, item)
		}
	}
	c.authWaitWins = dst
}

func (c *controller) deleteWindowNavPermit(win application.Window) {
	if win == nil {
		return
	}
	c.mu.Lock()
	delete(c.inWindowNavPermits, win.ID())
	c.removeAuthWaitLocked(win)
	c.mu.Unlock()
}

func (c *controller) initAuthHandoff() {
	openBrowser := func(ctx context.Context, rawURL string) error {
		if c.w.ui == nil {
			return nil
		}
		return hostui.NewScreen(c.w.ui).OpenURL(ctx, rawURL)
	}
	c.auth = newAuthHandoffManager(c.w.currentLocale, openBrowser, c.handleAuthComplete)
}

// interceptLoginNavigation decides whether a main-frame GET navigation to
// rawURL should be cancelled and transitioned to the built-in sign-in card
// (waiting for an explicit user click before launching the system browser).
// Per-window one-shot permits recorded by handleAuthFallbackInWindowLocked
// allow explicit in-window login fallbacks through without looping.
func (c *controller) interceptLoginNavigation(win application.Window, rawURL string) bool {
	c.mu.Lock()
	if c.activeMode != modeWeb || c.activeWebURL == "" {
		c.mu.Unlock()
		return false
	}
	webURL := c.activeWebURL
	ret, loginURL, ok := matchLoginNavigationURL(webURL, rawURL)
	if !ok {
		c.mu.Unlock()
		return false
	}
	if c.consumeInWindowNavPermitLocked(win, webURL) {
		c.mu.Unlock()
		return false
	}
	c.mu.Unlock()
	go c.presentLoginCard(win, ret, loginURL)
	return true
}

func (c *controller) presentLoginCard(win application.Window, returnTo, fallbackLoginURL string) {
	c.opMu.Lock()
	defer c.opMu.Unlock()
	if c.ctx.Err() != nil {
		return
	}
	c.mu.Lock()
	mode := c.activeMode
	webURL := c.activeWebURL
	if mode != modeWeb || webURL == "" {
		c.mu.Unlock()
		return
	}
	resolvedRet := resolveReturnToURL(webURL, returnTo)
	if c.curCard.active {
		if c.curCard.single && win != nil && win != c.authWin {
			c.addAuthWaitLocked(win, resolvedRet)
		}
		c.mu.Unlock()
		return
	}
	if win != nil {
		c.authWin = win
		c.removeAuthWaitLocked(win)
	}
	targetWin := c.authWin
	c.mu.Unlock()

	c.auth.rememberTarget(webURL, resolvedRet, fallbackLoginURL)
	c.showCardOverlayLocked(modeWeb, cardModeSignIn, webURL, "", true, targetWin)
}

func (c *controller) cancelBrowserAuth() {
	c.opMu.Lock()
	defer c.opMu.Unlock()
	c.auth.cancel()
	c.mu.Lock()
	mode := c.activeMode
	webURL := c.activeWebURL
	activeAuth := c.curCard.active && c.curCard.mode == cardModeAuth
	targetWin := c.authWin
	if activeAuth {
		c.clearInWindowAuthLocked()
	}
	c.mu.Unlock()
	if !activeAuth || mode != modeWeb || webURL == "" {
		return
	}
	c.showCardOverlayLocked(modeWeb, cardModeSignIn, webURL, "", true, targetWin)
}

func (c *controller) startBrowserAuth() {
	c.opMu.Lock()
	defer c.opMu.Unlock()
	if c.ctx.Err() != nil {
		return
	}
	webURL, returnTo, fallbackLoginURL := c.auth.lastParams()
	c.mu.Lock()
	mode := c.activeMode
	activeURL := c.activeWebURL
	targetWin := c.authWin
	c.clearInWindowAuthLocked()
	c.mu.Unlock()
	if mode != modeWeb || activeURL == "" {
		return
	}
	if webURL == "" || webURL != activeURL {
		webURL = activeURL
		returnTo = activeURL
		fallbackLoginURL = ""
	}
	if err := c.auth.start(c.ctx, webURL, returnTo, fallbackLoginURL); err != nil {
		if errors.Is(err, errAuthServerUnreachable) {
			slog.Warn("desktop: browser auth server unreachable", "server", webURL, "err", err)
			c.showCardOverlayLocked(modeWeb, cardModeError, webURL, err.Error(), true, targetWin)
			return
		}
		slog.Info("desktop: browser auth handoff unavailable; falling back in-window", "server", webURL, "err", err)
		c.handleAuthFallbackInWindowLocked(targetWin, webURL, resolveFallbackLoginURL(webURL, returnTo, fallbackLoginURL))
		return
	}
	c.showCardOverlayLocked(modeWeb, cardModeAuth, webURL, "", true, targetWin)
}

func (c *controller) handleAuthComplete(attemptID uint64, webURL, handoff, verifier string) {
	c.opMu.Lock()
	defer c.opMu.Unlock()
	if c.ctx.Err() != nil || !c.auth.consumeAttempt(attemptID) {
		return
	}
	c.mu.Lock()
	stillTarget := c.activeMode == modeWeb && c.activeWebURL == webURL
	var targetWin application.Window
	if stillTarget {
		targetWin = c.authWin
		c.curCard = cardSnapshot{}
		c.preEditCard = nil
		c.authWin = nil
		c.clearInWindowAuthLocked()
	}
	c.mu.Unlock()
	if !stillTarget {
		return
	}
	loc := c.w.currentLocale()
	html, err := renderAuthCompleteFormForLocale(loc, c.w.currentThemePref(), wsclient.APIURL(webURL, "/auth/desktop/complete"), handoff, verifier)
	if err != nil {
		slog.Error("desktop: render auth complete form", "err", err)
		return
	}
	title := windowTitleForLocale(loc, modeWeb, webURL, c.defaultWebURL, false, "")
	c.w.openAuthCompletePost(targetWin, html, title, c.remoteRuns())
	c.syncMenus()
}

func (c *controller) handleAuthFallbackInWindowLocked(targetWin application.Window, webURL, fallbackURL string) {
	c.mu.Lock()
	stillTarget := c.activeMode == modeWeb && c.activeWebURL == webURL
	if stillTarget {
		c.curCard = cardSnapshot{}
		c.preEditCard = nil
		c.authWin = nil
	}
	c.mu.Unlock()
	if !stillTarget {
		return
	}
	title := windowTitleForLocale(c.w.currentLocale(), modeWeb, webURL, c.defaultWebURL, false, "")
	c.w.openAuthResultURL(targetWin, fallbackURL, title, c.remoteRuns(), func(win application.Window) {
		c.permitInWindowNavForOS(runtime.GOOS, win, webURL)
	})
	c.syncMenus()
}

func (c *controller) switchToInWindowAuth() {
	c.opMu.Lock()
	defer c.opMu.Unlock()
	webURL, returnTo, fallbackURL := c.auth.lastParams()
	c.auth.cancel()
	c.mu.Lock()
	if webURL == "" {
		webURL = c.activeWebURL
	}
	targetWin := c.authWin
	c.mu.Unlock()
	if webURL == "" {
		return
	}
	if returnTo == "" {
		returnTo = webURL
	}
	c.handleAuthFallbackInWindowLocked(targetWin, webURL, resolveFallbackLoginURL(webURL, returnTo, fallbackURL))
}

func (c *controller) cancelAuthAndReload() {
	c.opMu.Lock()
	defer c.opMu.Unlock()
	c.auth.cancel()
	c.mu.Lock()
	mode := c.activeMode
	webURL := c.activeWebURL
	targetWin := c.authWin
	c.curCard = cardSnapshot{}
	c.preEditCard = nil
	c.authWin = nil
	c.clearInWindowAuthLocked()
	c.mu.Unlock()
	if mode != modeWeb || webURL == "" {
		return
	}
	title := windowTitleForLocale(c.w.currentLocale(), modeWeb, webURL, c.defaultWebURL, false, "")
	c.w.openAuthResultURL(targetWin, webURL, title, c.remoteRuns(), nil)
	c.syncMenus()
}

func (c *controller) cancelAuthOnWindowClose(nonce string) {
	c.opMu.Lock()
	defer c.opMu.Unlock()
	var promote *authWaitWindow
	c.mu.Lock()
	match := c.curCard.active && c.curCard.single && (nonce == "" || c.curCard.nonce == nonce)
	if match {
		c.curCard = cardSnapshot{}
		c.preEditCard = nil
		c.authWin = nil
		c.clearInWindowAuthLocked()
		if len(c.authWaitWins) > 0 {
			next := c.authWaitWins[0]
			c.authWaitWins = c.authWaitWins[1:]
			promote = &next
		}
	}
	c.mu.Unlock()
	if !match {
		return
	}
	c.auth.cancel()
	c.syncMenus()
	if promote != nil && promote.win != nil {
		go c.presentLoginCard(promote.win, promote.returnTo, "")
	}
}
