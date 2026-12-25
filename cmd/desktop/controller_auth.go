//go:build darwin || linux || windows

package main

import (
	"context"
	"log/slog"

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

func (c *controller) beginBrowserAuth(returnTo, fallbackLoginURL string, ack func()) {
	c.opMu.Lock()
	defer c.opMu.Unlock()
	if c.ctx.Err() != nil {
		return
	}
	c.mu.Lock()
	mode := c.activeMode
	webURL := c.activeWebURL
	allowInWin := c.allowInWindowAuth
	if allowInWin {
		c.allowInWindowAuth = false
	}
	c.mu.Unlock()
	if mode != modeWeb || webURL == "" {
		return
	}
	if ack != nil {
		ack()
	}
	// Preserve active pairing VerifyURL so completing login in a fresh WebView
	// (e.g. if the window was closed during browser login) still lands directly
	// on the pairing confirmation route.
	if pv := c.remote.pendingVerifyURL(); pv != "" {
		returnTo = pv
	}
	if allowInWin {
		c.handleAuthFallbackInWindowLocked(webURL, resolveFallbackLoginURL(webURL, returnTo, fallbackLoginURL))
		return
	}
	if err := c.auth.start(c.ctx, webURL, returnTo, fallbackLoginURL); err != nil {
		slog.Info("desktop: browser auth handoff unavailable; falling back in-window", "server", webURL, "err", err)
		c.handleAuthFallbackInWindowLocked(webURL, resolveFallbackLoginURL(webURL, returnTo, fallbackLoginURL))
		return
	}
	c.showCardOverlayLocked(modeWeb, cardModeAuth, webURL, "")
}

func (c *controller) handleAuthComplete(webURL, handoff, verifier string) {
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
	c.w.openAuthCompletePost(html, script, title, c.remoteRuns())
	c.syncMenus()
}

func (c *controller) handleAuthFallbackInWindowLocked(webURL, fallbackURL string) {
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
	title := windowTitleFor(modeWeb, webURL, c.defaultWebURL, false, "")
	c.w.openAuthResultURL(fallbackURL, title, c.remoteRuns())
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
	c.beginBrowserAuth(returnTo, fallbackURL, nil)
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
	c.allowInWindowAuth = true
	c.mu.Unlock()
	if webURL == "" {
		return
	}
	if returnTo == "" {
		returnTo = webURL
	}
	fallbackURL = resolveFallbackLoginURL(webURL, returnTo, fallbackURL)
	c.handleAuthFallbackInWindowLocked(webURL, fallbackURL)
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
	c.allowInWindowAuth = false
	c.mu.Unlock()
	if mode != modeWeb || webURL == "" {
		return
	}
	title := windowTitleFor(modeWeb, webURL, c.defaultWebURL, false, "")
	c.w.setWebMode(webURL, "", title, c.remoteRuns(), true)
	c.syncMenus()
}
