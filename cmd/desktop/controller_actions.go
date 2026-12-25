//go:build darwin || linux || windows

package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/mochyai/mochy/internal/machine/transport/wsclient"
)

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

func (c *controller) markAutoPairPrompted(server string) {
	c.mu.Lock()
	c.state.ensureMaps()
	c.state.AutoPairPrompted[server] = true
	if err := saveShellState(c.stateDir, c.state); err != nil {
		slog.Warn("desktop: save shell state", "err", err)
	}
	c.mu.Unlock()
}

func (c *controller) clearPairing(server, machineID string) {
	c.mu.Lock()
	if err := clearServerPairing(c.stateDir, c.state, server, machineID); err != nil {
		slog.Warn("desktop: clear pairing", "server", server, "err", err)
	}
	c.mu.Unlock()
}

func (c *controller) handleRevoked(server, machineID string) {
	c.clearPairing(server, machineID)
	c.syncMenus()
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
	c.confirm(
		"Switch mode?",
		"Switch",
		"1 task is running. Switching mode interrupts it.",
		"%d tasks are running. Switching mode interrupts them.",
		"Tasks may still be running. Switching mode interrupts them.",
		func() {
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
	c.opMu.Lock()
	defer c.opMu.Unlock()
	c.mu.Lock()
	mode := c.activeMode
	curURL := c.activeWebURL
	if curURL == "" {
		curURL = c.state.WebURL
	}
	wasAuth := c.curCard.active && c.curCard.mode == cardModeAuth
	if wasAuth {
		c.preEditCard = nil
	} else if !c.curCard.active || c.curCard.mode != cardModeEdit {
		prev := c.curCard
		c.preEditCard = &prev
	}
	c.mu.Unlock()
	if wasAuth {
		c.auth.cancel()
	}
	c.showCardOverlayLocked(mode, cardModeEdit, curURL, "")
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
	case "reopen-auth":
		c.reopenBrowserAuth()
	case "in-window-auth":
		c.switchToInWindowAuth()
	case "edit-server":
		c.openEditServerCard()
	case "restore_default":
		if c.defaultWebURL != "" {
			c.applyWebURLChange(c.defaultWebURL)
		}
	case "connect":
		norm, err := wsclient.NormalizeServer(act.URL)
		if err != nil {
			c.opMu.Lock()
			c.mu.Lock()
			mode, cm := c.activeMode, c.curCard.mode
			c.mu.Unlock()
			c.showCardOverlayLocked(mode, cm, act.URL, err.Error())
			c.opMu.Unlock()
			return
		}
		c.applyWebURLChange(norm)
	}
}

func (c *controller) cancelCard() {
	c.opMu.Lock()
	defer c.opMu.Unlock()
	c.mu.Lock()
	mode := c.activeMode
	webURL := c.activeWebURL
	prev := c.preEditCard
	c.preEditCard = nil
	c.curCard = cardSnapshot{}
	c.mu.Unlock()
	if mode == modeLocal {
		c.w.restoreLocalView(windowTitleFor(modeLocal, "", "", false, ""))
		c.syncMenus()
		return
	}
	if prev != nil && prev.active && (prev.mode == cardModeError || prev.mode == cardModeSetup) {
		c.showWebCardLocked(webURL, prev.mode, prev.errMsg, c.remoteRuns())
		return
	}
	if webURL == "" {
		c.showWebCardLocked("", cardModeSetup, "", c.remoteRuns())
		return
	}
	title := windowTitleFor(modeWeb, webURL, c.defaultWebURL, false, "")
	c.w.setWebMode(webURL, "", title, c.remoteRuns(), true)
	c.syncMenus()
}

func (c *controller) applyWebURLChange(norm string) {
	c.confirm(
		"Change server?",
		"Switch",
		"1 task is running. Changing server interrupts it.",
		"%d tasks are running. Changing server interrupts them.",
		"Tasks may still be running. Changing server interrupts them.",
		func() {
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
		c.confirm(
			"Pause local executor?",
			"Pause",
			"1 task is running. Pausing the local executor interrupts it.",
			"%d tasks are running. Pausing the local executor interrupts them.",
			"Tasks may still be running. Pausing the local executor interrupts them.",
			func() {
				c.opMu.Lock()
				defer c.opMu.Unlock()
				c.mu.Lock()
				c.state.ExecutorEnabled = false
				if err := saveShellState(c.stateDir, c.state); err != nil {
					slog.Warn("desktop: save executor state", "err", err)
				}
				c.mu.Unlock()
				c.remote.stop()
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
	pairing, paired := c.state.Pairings[webURL]
	prompted := c.state.AutoPairPrompted[webURL]
	c.mu.Unlock()
	if mode == modeWeb && !onCard && webURL != "" {
		if paired {
			key, err := loadServerKey(c.stateDir, pairing)
			if err != nil {
				slog.Warn("desktop: invalid saved pairing key; clearing", "server", webURL, "err", err)
				c.clearPairing(webURL, pairing.MachineID)
				paired = false
			} else if serr := c.remote.start(c.ctx, webURL, pairing, key); serr != nil {
				slog.Warn("desktop: start remote executor", "server", webURL, "err", serr)
			}
		}
		if !paired && !prompted {
			c.markAutoPairPrompted(webURL)
			if vURL, err := c.remote.beginPairing(c.ctx, webURL, c.handlePaired); err == nil && vURL != "" {
				title := windowTitleFor(modeWeb, webURL, c.defaultWebURL, false, "")
				c.w.openOneShotURL(vURL, title)
			}
		}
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
	c.confirm(
		"Re-pair local executor?",
		"Re-pair",
		"1 task is running. Re-pairing the local executor interrupts it.",
		"%d tasks are running. Re-pairing the local executor interrupts them.",
		"Tasks may still be running. Re-pairing the local executor interrupts them.",
		func() {
			c.opMu.Lock()
			defer c.opMu.Unlock()
			c.mu.Lock()
			c.state.ExecutorEnabled = true
			c.state.ensureMaps()
			c.state.AutoPairPrompted[webURL] = true
			if err := saveShellState(c.stateDir, c.state); err != nil {
				slog.Warn("desktop: save shell state", "err", err)
			}
			c.mu.Unlock()
			// Keep any currently running executor alive until the user confirms
			// pairing; handlePaired replaces it cleanly once finalized.
			vURL, err := c.remote.beginPairing(c.ctx, webURL, c.handlePaired)
			if err != nil {
				slog.Warn("desktop: pair start failed", "server", webURL, "err", err)
				c.syncMenus()
				return
			}
			title := windowTitleFor(modeWeb, webURL, c.defaultWebURL, false, "")
			c.w.openOneShotURL(vURL, title)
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
