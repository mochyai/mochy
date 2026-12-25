//go:build darwin || linux || windows

package main

import (
	"context"
	"log/slog"

	"github.com/mochyai/mochy/internal/hostui"
)

func (c *controller) initAuthHandoff() {
	openBrowser := func(ctx context.Context, rawURL string) error {
		if c.w.ui == nil {
			return nil
		}
		return hostui.NewScreen(c.w.ui).OpenURL(ctx, rawURL)
	}
	c.auth = newAuthHandoffManager(openBrowser, c.handleAuthWaiting, c.handleAuthComplete, c.handleAuthFallbackInWindow)
}

func (c *controller) beginBrowserAuth(returnTo, fallbackLoginURL string, fromExternalOrigin bool) {
	c.opMu.Lock()
	defer c.opMu.Unlock()
	if c.ctx.Err() != nil {
		return
	}
	c.mu.Lock()
	mode := c.activeMode
	webURL := c.activeWebURL
	c.mu.Unlock()
	if mode != modeWeb || webURL == "" {
		return
	}
	if fromExternalOrigin {
		if c.w.inWindowAuthAllowed() {
			return
		}
		if vURL := c.remote.pendingVerifyURL(); vURL != "" {
			returnTo = vURL
		} else {
			returnTo = webURL
		}
		fallbackLoginURL = ""
	}
	c.w.setAllowInWindowAuth(false)
	if err := c.auth.start(c.ctx, webURL, returnTo, fallbackLoginURL, fromExternalOrigin); err != nil {
		slog.Warn("desktop: start browser auth", "server", webURL, "err", err)
		if !fromExternalOrigin {
			c.handleAuthFallbackInWindow(webURL, resolveFallbackLoginURL(webURL, returnTo, fallbackLoginURL))
		}
	}
}

func (c *controller) handleAuthWaiting(webURL string) {
	c.showCardOverlayLocked(modeWeb, cardModeAuth, webURL, "")
}

func (c *controller) handleAuthComplete(webURL, completeURL string) {
	c.opMu.Lock()
	defer c.opMu.Unlock()
	if c.ctx.Err() != nil {
		return
	}
	c.mu.Lock()
	stillTarget := c.activeMode == modeWeb && c.activeWebURL == webURL
	if stillTarget {
		c.curCard = cardSnapshot{}
		c.preEditCard = nil
	}
	c.mu.Unlock()
	if !stillTarget {
		return
	}
	c.w.setAllowInWindowAuth(false)
	title := windowTitleFor(modeWeb, webURL, c.defaultWebURL, false, "")
	c.w.setWebMode(webURL, completeURL, title, c.remoteRuns(), true)
	c.syncMenus()
}

func (c *controller) handleAuthFallbackInWindow(webURL, fallbackURL string) {
	c.mu.Lock()
	stillTarget := c.activeMode == modeWeb && c.activeWebURL == webURL
	if stillTarget {
		c.curCard = cardSnapshot{}
		c.preEditCard = nil
	}
	c.mu.Unlock()
	if !stillTarget {
		return
	}
	c.w.setAllowInWindowAuth(true)
	title := windowTitleFor(modeWeb, webURL, c.defaultWebURL, false, "")
	c.w.setWebMode(webURL, fallbackURL, title, c.remoteRuns(), true)
	c.syncMenus()
}

func (c *controller) reopenBrowserAuth() {
	webURL, returnTo, fallbackURL := c.auth.lastParams()
	if webURL == "" {
		c.mu.Lock()
		webURL = c.activeWebURL
		c.mu.Unlock()
	}
	if webURL == "" {
		return
	}
	c.beginBrowserAuth(returnTo, fallbackURL, false)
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
	c.mu.Unlock()
	if webURL == "" {
		return
	}
	if returnTo == "" {
		returnTo = webURL
	}
	fallbackURL = resolveFallbackLoginURL(webURL, returnTo, fallbackURL)
	c.handleAuthFallbackInWindow(webURL, fallbackURL)
}

func (c *controller) cancelAuthAndReload() {
	c.opMu.Lock()
	defer c.opMu.Unlock()
	c.auth.cancel()
	c.mu.Lock()
	mode := c.activeMode
	webURL := c.activeWebURL
	c.curCard = cardSnapshot{}
	c.preEditCard = nil
	c.mu.Unlock()
	if mode != modeWeb || webURL == "" {
		return
	}
	c.w.setAllowInWindowAuth(false)
	title := windowTitleFor(modeWeb, webURL, c.defaultWebURL, false, "")
	c.w.setWebMode(webURL, "", title, c.remoteRuns(), true)
	c.syncMenus()
}
