//go:build darwin || linux || windows

package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/mochyai/mochy/internal/hostui"
	"github.com/mochyai/mochy/internal/machine/transport/wsclient"
)

const inWindowAuthPermitTTL = 15 * time.Second

func winPermitID(win application.Window) uint {
	if win == nil {
		return 0
	}
	return win.ID()
}

func (c *controller) clearInWindowAuthLocked() {
	c.allowInWindowAuth = false
	c.allowInWindowWin = nil
	c.allowInWindowUntil = time.Time{}
	c.inWindowNavPermits = nil
}

func (c *controller) permitInWindowNavLocked(target application.Window, webURL string) {
	if c.inWindowNavPermits == nil {
		c.inWindowNavPermits = map[uint]string{}
	}
	c.inWindowNavPermits[winPermitID(target)] = webURL
}

func (c *controller) consumeAllowInWindowLocked(win application.Window) bool {
	if !c.allowInWindowAuth {
		return false
	}
	if !c.allowInWindowUntil.IsZero() && time.Now().After(c.allowInWindowUntil) {
		c.allowInWindowAuth = false
		c.allowInWindowWin = nil
		c.allowInWindowUntil = time.Time{}
		return false
	}
	if c.allowInWindowWin != nil && win != nil && c.allowInWindowWin != win {
		return false
	}
	c.allowInWindowAuth = false
	c.allowInWindowWin = nil
	c.allowInWindowUntil = time.Time{}
	return true
}

func (c *controller) initAuthHandoff() {
	openBrowser := func(ctx context.Context, rawURL string) error {
		if c.w.ui == nil {
			return nil
		}
		return hostui.NewScreen(c.w.ui).OpenURL(ctx, rawURL)
	}
	c.auth = newAuthHandoffManager(openBrowser, c.handleAuthComplete)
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
	id := winPermitID(win)
	if c.inWindowNavPermits != nil {
		if c.inWindowNavPermits[id] == webURL {
			delete(c.inWindowNavPermits, id)
			c.consumeAllowInWindowLocked(win)
			c.mu.Unlock()
			return false
		}
		if id != 0 && c.inWindowNavPermits[0] == webURL {
			delete(c.inWindowNavPermits, 0)
			c.consumeAllowInWindowLocked(win)
			c.mu.Unlock()
			return false
		}
	}
	c.mu.Unlock()
	go c.beginBrowserAuth(win, ret, loginURL, nil)
	return true
}

func (c *controller) beginBrowserAuth(win application.Window, returnTo, fallbackLoginURL string, ack func()) {
	c.startBrowserAuth(win, returnTo, fallbackLoginURL, ack, false)
}

func (c *controller) startBrowserAuth(win application.Window, returnTo, fallbackLoginURL string, ack func(), forceRestart bool) {
	if c.ctx.Err() != nil {
		return
	}
	c.mu.Lock()
	canTakeOver := c.activeMode == modeWeb && c.activeWebURL != ""
	c.mu.Unlock()
	if !canTakeOver {
		return
	}
	if ack != nil {
		ack()
	}

	c.opMu.Lock()
	defer c.opMu.Unlock()
	if c.ctx.Err() != nil {
		return
	}
	c.mu.Lock()
	mode := c.activeMode
	webURL := c.activeWebURL
	allowInWin := c.consumeAllowInWindowLocked(win)
	alreadyActive := c.curCard.active && c.curCard.mode == cardModeAuth && c.activeWebURL == webURL
	if mode != modeWeb || webURL == "" || (!forceRestart && !allowInWin && alreadyActive) {
		c.mu.Unlock()
		return
	}
	if win != nil {
		c.authWin = win
	}
	targetWin := c.authWin
	c.mu.Unlock()
	if allowInWin {
		c.handleAuthFallbackInWindowLocked(targetWin, webURL, resolveFallbackLoginURL(webURL, returnTo, fallbackLoginURL))
		return
	}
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
	html, script, err := renderAuthCompleteForm(wsclient.APIURL(webURL, "/auth/desktop/complete"), handoff, verifier)
	if err != nil {
		slog.Error("desktop: render auth complete form", "err", err)
		return
	}
	title := windowTitleFor(modeWeb, webURL, c.defaultWebURL, false, "")
	c.w.openAuthCompletePost(targetWin, html, script, title, c.remoteRuns())
	c.syncMenus()
}

func (c *controller) handleAuthFallbackInWindowLocked(targetWin application.Window, webURL, fallbackURL string) {
	c.mu.Lock()
	stillTarget := c.activeMode == modeWeb && c.activeWebURL == webURL
	if stillTarget {
		c.curCard = cardSnapshot{}
		c.preEditCard = nil
		c.authWin = nil
		c.permitInWindowNavLocked(targetWin, webURL)
	}
	c.mu.Unlock()
	if !stillTarget {
		return
	}
	title := windowTitleFor(modeWeb, webURL, c.defaultWebURL, false, "")
	c.w.openAuthResultURL(targetWin, fallbackURL, title, c.remoteRuns())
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
	c.startBrowserAuth(nil, returnTo, fallbackURL, nil, true)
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
	c.allowInWindowAuth = true
	c.allowInWindowWin = targetWin
	c.allowInWindowUntil = time.Now().Add(inWindowAuthPermitTTL)
	c.mu.Unlock()
	if webURL == "" {
		return
	}
	if returnTo == "" {
		returnTo = webURL
	}
	fallbackURL = resolveFallbackLoginURL(webURL, returnTo, fallbackURL)
	c.handleAuthFallbackInWindowLocked(targetWin, webURL, fallbackURL)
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
	title := windowTitleFor(modeWeb, webURL, c.defaultWebURL, false, "")
	c.w.openAuthResultURL(targetWin, webURL, title, c.remoteRuns())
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
