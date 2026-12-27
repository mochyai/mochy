//go:build darwin || linux || windows

package main

import (
	"context"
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

func (c *controller) deleteWindowNavPermit(win application.Window) {
	if win == nil {
		return
	}
	c.mu.Lock()
	delete(c.inWindowNavPermits, win.ID())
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
// rawURL should be cancelled and handed off to system-browser OIDC login.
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
	go c.startBrowserAuth(win, ret, loginURL, false)
	return true
}

func (c *controller) startBrowserAuth(win application.Window, returnTo, fallbackLoginURL string, forceRestart bool) {
	c.opMu.Lock()
	defer c.opMu.Unlock()
	if c.ctx.Err() != nil {
		return
	}
	c.mu.Lock()
	mode := c.activeMode
	webURL := c.activeWebURL
	alreadyActive := c.curCard.active && c.curCard.mode == cardModeAuth && c.activeWebURL == webURL
	if mode != modeWeb || webURL == "" || (!forceRestart && alreadyActive) {
		c.mu.Unlock()
		return
	}
	if win != nil {
		c.authWin = win
	}
	targetWin := c.authWin
	c.mu.Unlock()
	if err := c.auth.start(c.ctx, webURL, returnTo, fallbackLoginURL); err != nil {
		slog.Info("desktop: browser auth handoff unavailable; falling back in-window", "server", webURL, "err", err)
		c.handleAuthFallbackInWindowLocked(targetWin, webURL, resolveFallbackLoginURL(webURL, returnTo, fallbackLoginURL))
		return
	}
	c.showCardOverlayLocked(modeWeb, cardModeAuth, webURL, "", true, targetWin)
}

func (c *controller) handleAuthComplete(webURL, handoff, verifier string) {
	c.opMu.Lock()
	defer c.opMu.Unlock()
	if c.ctx.Err() != nil {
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
	html, err := renderAuthCompleteFormForLocale(loc, wsclient.APIURL(webURL, "/auth/desktop/complete"), handoff, verifier)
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

func (c *controller) reopenBrowserAuth() {
	webURL, returnTo, fallbackURL := c.auth.lastParams()
	c.mu.Lock()
	c.clearInWindowAuthLocked()
	if webURL == "" {
		webURL = c.activeWebURL
	}
	c.mu.Unlock()
	if webURL == "" {
		return
	}
	c.startBrowserAuth(nil, returnTo, fallbackURL, true)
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
	c.mu.Lock()
	match := c.curCard.active && c.curCard.mode == cardModeAuth && (nonce == "" || c.curCard.nonce == nonce)
	if match {
		c.curCard = cardSnapshot{}
		c.preEditCard = nil
		c.authWin = nil
		c.clearInWindowAuthLocked()
	}
	c.mu.Unlock()
	if !match {
		return
	}
	c.auth.cancel()
	c.syncMenus()
}
