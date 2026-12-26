//go:build darwin || linux || windows

package main

import (
	"context"
	"log/slog"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/mochyai/mochy/internal/hostui"
	"github.com/mochyai/mochy/internal/machine/transport/wsclient"
)

func (c *controller) initAuthHandoff() {
	openBrowser := func(ctx context.Context, rawURL string) error {
		if c.w.ui == nil {
			return nil
		}
		return hostui.NewScreen(c.w.ui).OpenURL(ctx, rawURL)
	}
	c.auth = newAuthHandoffManager(openBrowser, c.handleAuthComplete)
}

func (c *controller) beginBrowserAuth(win application.Window, returnTo, fallbackLoginURL string, ack func()) {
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
	if win != nil {
		c.authWin = win
	}
	targetWin := c.authWin
	allowInWin := c.allowInWindowAuth
	if allowInWin {
		c.allowInWindowAuth = false
	}
	c.mu.Unlock()
	if mode != modeWeb || webURL == "" {
		return
	}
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
		c.allowInWindowAuth = false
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
	c.allowInWindowAuth = false
	if webURL == "" {
		webURL = c.activeWebURL
	}
	c.mu.Unlock()
	if webURL == "" {
		return
	}
	c.beginBrowserAuth(nil, returnTo, fallbackURL, nil)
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
	c.allowInWindowAuth = false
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
		c.allowInWindowAuth = false
	}
	c.mu.Unlock()
	if !match {
		return
	}
	c.auth.cancel()
	c.syncMenus()
}
