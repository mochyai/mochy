//go:build darwin || linux || windows

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/mochyai/mochy/internal/machine/transport/wsclient"
)

func windowTitleForLocale(loc desktopLocale, mode shellMode, webURL, defURL string, onCard bool, cm cardMode) string {
	if mode == modeLocal {
		return copyForLocale(loc).WindowTitleLocal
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

func (c *controller) confirm(title, action, msgOne, msgMany, msgUnknown string, fn func()) {
	if c.confirmFn != nil {
		c.confirmFn(title, action, msgOne, msgMany, msgUnknown, fn)
		return
	}
	fn()
}

func (c *controller) requestSwitchMode(target shellMode) {
	c.mu.Lock()
	cur := c.activeMode
	card := c.curCard
	c.mu.Unlock()
	if cur == target {
		switch {
		case card.active && card.mode == cardModeEdit:
			c.cancelCard()
		case card.active && card.mode == cardModeError:
			c.retryCurrentWebURL()
		default:
			c.syncMenus()
		}
		return
	}
	cp := copyForLocale(c.w.currentLocale())
	c.confirm(
		cp.SwitchModeTitle,
		cp.SwitchAction,
		cp.SwitchModeOne,
		cp.SwitchModeMany,
		cp.SwitchModeUnknown,
		func() {
			c.cancelProbe()
			c.opMu.Lock()
			defer c.opMu.Unlock()
			if c.ctx.Err() != nil {
				return
			}
			c.mu.Lock()
			c.state.Mode = target
			targetURL := c.activeWebURL
			if targetURL == "" {
				targetURL = c.state.WebURL
			}
			if err := saveShellState(c.stateDir, c.state); err != nil {
				slog.Warn("desktop: save mode", "err", err)
			}
			c.mu.Unlock()
			if target == modeLocal {
				c.enterLocalLocked()
				return
			}
			c.enterWebLocked(targetURL, true)
		},
	)
}

func (c *controller) openEditServerCard() {
	c.cancelProbe()
	c.opMu.Lock()
	defer c.opMu.Unlock()
	c.mu.Lock()
	mode := c.activeMode
	curURL := c.activeWebURL
	if curURL == "" {
		curURL = c.state.WebURL
	}
	wasAuth := c.curCard.active && c.curCard.mode == cardModeAuth
	single := c.curCard.active && c.curCard.single
	var targetWin application.Window
	if single {
		targetWin = c.authWin
	}
	if wasAuth {
		prev := cardSnapshot{active: true, mode: cardModeSignIn, single: true}
		c.preEditCard = &prev
	} else if !c.curCard.active || c.curCard.mode != cardModeEdit {
		prev := c.curCard
		c.preEditCard = &prev
	}
	c.mu.Unlock()
	if wasAuth {
		c.auth.cancel()
	}
	c.showCardOverlayLocked(mode, cardModeEdit, curURL, "", single, targetWin)
}

func (c *controller) retryCurrentWebURL() {
	c.mu.Lock()
	webURL := c.activeWebURL
	c.mu.Unlock()
	c.enterMode(modeWeb, webURL, true)
}

func (c *controller) handleCardAction(act cardAction) {
	switch act.Action {
	case "switch_local":
		c.requestSwitchMode(modeLocal)
	case "cancel":
		c.cancelCard()
	case "start-auth", "reopen-auth":
		c.startBrowserAuth()
	case "in-window-auth":
		c.switchToInWindowAuth()
	case "cancel-auth":
		c.cancelBrowserAuth()
	case "edit-server":
		c.openEditServerCard()
	case "set-locale":
		c.setCardLocale(act.Locale, act.Draft)
	case "restore_default":
		if c.defaultWebURL != "" {
			c.applyWebURLChange(c.defaultWebURL)
		}
	case "connect":
		norm, err := wsclient.NormalizeServer(act.URL)
		if err != nil {
			c.opMu.Lock()
			c.mu.Lock()
			mode, cm, single := c.activeMode, c.curCard.mode, c.curCard.single
			var targetWin application.Window
			if single {
				targetWin = c.authWin
			}
			c.mu.Unlock()
			c.showCardOverlayLocked(mode, cm, act.URL, err.Error(), single, targetWin)
			c.opMu.Unlock()
			return
		}
		c.mu.Lock()
		singleRetry := c.activeMode == modeWeb && c.curCard.active && c.curCard.single && c.curCard.mode == cardModeError && norm == c.activeWebURL
		targetWin := c.authWin
		c.mu.Unlock()
		if singleRetry {
			c.retrySingleWindowWeb(targetWin, norm)
			return
		}
		c.applyWebURLChange(norm)
	}
}

func (c *controller) retrySingleWindowWeb(targetWin application.Window, webURL string) {
	c.opMu.Lock()
	defer c.opMu.Unlock()
	if c.ctx.Err() != nil {
		return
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
	c.mu.Lock()
	stillTarget := c.activeMode == modeWeb && c.activeWebURL == webURL && c.curCard.active && c.curCard.single && c.curCard.mode == cardModeError
	if stillTarget && err == nil {
		c.curCard = cardSnapshot{}
		c.preEditCard = nil
		c.authWin = nil
	}
	c.mu.Unlock()
	if !stillTarget {
		return
	}
	if err != nil {
		c.showCardOverlayLocked(modeWeb, cardModeError, webURL, err.Error(), true, targetWin)
		return
	}
	title := windowTitleForLocale(c.w.currentLocale(), modeWeb, webURL, c.defaultWebURL, false, "")
	c.w.openAuthResultURL(targetWin, webURL, title, c.remoteRuns(), nil)
	c.syncMenus()
}

func (c *controller) setCardLocale(raw string, draftOverride *string) {
	if _, ok := parseStoredLocale(raw); !ok {
		return
	}
	c.opMu.Lock()
	defer c.opMu.Unlock()
	c.syncWebLocale(raw)
	c.mu.Lock()
	mode := c.activeMode
	webURL := c.activeWebURL
	card := c.curCard
	targetWin := c.authWin
	c.mu.Unlock()
	if !card.active {
		return
	}
	draft := card.draftURL
	if draftOverride != nil {
		draft = *draftOverride
	} else if draft == "" {
		draft = webURL
	}
	if !card.single {
		targetWin = nil
	}
	c.showCardOverlayLocked(mode, card.mode, draft, card.errMsg, card.single, targetWin)
}

func (c *controller) cancelCard() {
	c.opMu.Lock()
	defer c.opMu.Unlock()
	c.mu.Lock()
	mode := c.activeMode
	webURL := c.activeWebURL
	prev := c.preEditCard
	targetWin := c.authWin
	c.mu.Unlock()
	loc := c.w.currentLocale()
	if mode == modeLocal {
		title := windowTitleForLocale(loc, modeLocal, "", "", false, "")
		var dispatch func()
		c.mu.Lock()
		c.preEditCard = nil
		c.authWin = nil
		if c.w.localServing() {
			c.curCard = cardSnapshot{}
			dispatch = c.w.prepareRestoreLocalView(title)
		} else {
			launchNonce := newCardNonce()
			launchHTML, err := renderConnectCard(connectCardData{
				Mode:       cardModeLaunch,
				Locale:     loc,
				Theme:      c.w.currentThemePref(),
				DefaultURL: c.defaultWebURL,
				Nonce:      launchNonce,
			})
			if err != nil {
				c.mu.Unlock()
				slog.Error("desktop: render local launch page", "err", err)
				return
			}
			c.curCard = cardSnapshot{active: true, mode: cardModeLaunch, nonce: launchNonce}
			dispatch = c.w.prepareCardOverlay(cardModeLaunch, launchHTML, launchNonce, title, false, nil)
		}
		c.mu.Unlock()
		dispatch()
		c.syncMenus()
		return
	}
	c.mu.Lock()
	c.preEditCard = nil
	c.curCard = cardSnapshot{}
	c.authWin = nil
	c.mu.Unlock()
	if prev != nil && prev.active {
		switch prev.mode {
		case cardModeSignIn, cardModeError:
			if prev.single {
				c.mu.Lock()
				c.authWin = targetWin
				c.mu.Unlock()
				c.showCardOverlayLocked(modeWeb, prev.mode, webURL, prev.errMsg, true, targetWin)
				return
			}
			c.showWebCardLocked(webURL, prev.mode, prev.errMsg, c.remoteRuns())
			return
		case cardModeSetup:
			c.showWebCardLocked(webURL, prev.mode, prev.errMsg, c.remoteRuns())
			return
		case cardModeLaunch:
			c.enterWebLocked(webURL, true)
			return
		}
	}
	if webURL == "" {
		c.showWebCardLocked("", cardModeSetup, "", c.remoteRuns())
		return
	}
	title := windowTitleForLocale(loc, modeWeb, webURL, c.defaultWebURL, false, "")
	c.w.setWebMode(webURL, title, c.remoteRuns(), true)
	c.syncMenus()
}

func (c *controller) applyWebURLChange(norm string) {
	cp := copyForLocale(c.w.currentLocale())
	c.confirm(
		cp.ChangeSrvTitle,
		cp.SwitchAction,
		cp.ChangeSrvOne,
		cp.ChangeSrvMany,
		cp.ChangeSrvUnknown,
		func() {
			c.cancelProbe()
			c.opMu.Lock()
			defer c.opMu.Unlock()
			if c.ctx.Err() != nil {
				return
			}
			c.mu.Lock()
			c.state.Mode = modeWeb
			c.state.WebURL = norm
			if err := saveShellState(c.stateDir, c.state); err != nil {
				slog.Warn("desktop: save server url", "err", err)
			}
			c.mu.Unlock()
			c.enterWebLocked(norm, true)
		},
	)
}

func (c *controller) requestToggleExecutor() {
	c.mu.Lock()
	enabled := c.state.ExecutorEnabled
	c.mu.Unlock()
	if enabled {
		cp := copyForLocale(c.w.currentLocale())
		c.confirm(
			cp.PauseExecTitle,
			cp.PauseExecAction,
			cp.PauseExecOne,
			cp.PauseExecMany,
			cp.PauseExecUnknown,
			func() {
				c.opMu.Lock()
				defer c.opMu.Unlock()
				c.mu.Lock()
				c.state.ExecutorEnabled = false
				if err := saveShellState(c.stateDir, c.state); err != nil {
					slog.Warn("desktop: save executor state", "err", err)
				}
				c.mu.Unlock()
				c.stopRemoteLocked()
				c.syncMenus()
			},
		)
		return
	}
	c.opMu.Lock()
	defer c.opMu.Unlock()
	c.mu.Lock()
	c.state.ExecutorEnabled = true
	if err := saveShellState(c.stateDir, c.state); err != nil {
		slog.Warn("desktop: save executor state", "err", err)
	}
	mode := c.activeMode
	onCard := c.curCard.active
	webURL := c.activeWebURL
	c.mu.Unlock()
	if mode == modeWeb && !onCard && webURL != "" {
		c.startPairedExecutorLocked(webURL)
	}
	c.syncMenus()
}

func (c *controller) requestPairExecutor() {
	c.mu.Lock()
	webURL := c.activeWebURL
	c.mu.Unlock()
	if webURL == "" {
		return
	}
	cp := copyForLocale(c.w.currentLocale())
	c.confirm(
		cp.RePairExecTitle,
		cp.RePairExecAction,
		cp.RePairExecOne,
		cp.RePairExecMany,
		cp.RePairExecUnknown,
		func() {
			c.opMu.Lock()
			defer c.opMu.Unlock()
			c.mu.Lock()
			c.state.ExecutorEnabled = true
			if err := saveShellState(c.stateDir, c.state); err != nil {
				slog.Warn("desktop: save shell state", "err", err)
			}
			c.mu.Unlock()
			// Keep any currently running executor alive until the user confirms
			// pairing; handlePaired replaces it cleanly once finalized.
			c.remote.beginPairing(c.ctx, webURL, c.pushPendingPairScript, c.handlePaired)
			title := windowTitleForLocale(c.w.currentLocale(), modeWeb, webURL, c.defaultWebURL, false, "")
			c.w.ensureWebWindow(title)
			c.syncMenus()
		},
	)
}

// probeServer checks reachability via GET <serverURL>/api/capabilities.
// Transport/TLS/DNS failures and 502/503/504 responses are treated as
// unreachable; other HTTP status codes indicate a reachable server.
func probeServer(ctx context.Context, serverURL string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, wsclient.APIURL(serverURL, "/capabilities"), nil)
	if err != nil {
		return err
	}
	hc := &http.Client{Timeout: serverProbeTimeout}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return fmt.Errorf("server unavailable (HTTP %d)", resp.StatusCode)
	default:
		return nil
	}
}
