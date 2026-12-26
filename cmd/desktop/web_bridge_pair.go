//go:build darwin || linux || windows

package main

import (
	"encoding/json"
	"fmt"
	"runtime"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/mochyai/mochy/internal/hostui"
)

const defaultAutoConfirmTTL = 10 * time.Minute

// autoConfirmPairScript builds an origin-gated script that silently confirms a
// Desktop-initiated machine pairing once the main frame has an authenticated
// same-origin session. On 401 it retries every 1500ms while the same pairID
// remains active and within ttlMs (covering SPA password login without full
// page navigation).
func autoConfirmPairScript(expectedOrigin, pairID, token, code string, ttlMs int64) (string, error) {
	if ttlMs <= 0 {
		ttlMs = defaultAutoConfirmTTL.Milliseconds()
	}
	originJSON, err := json.Marshal(expectedOrigin)
	if err != nil {
		return "", err
	}
	idJSON, err := json.Marshal(pairID)
	if err != nil {
		return "", err
	}
	var payload map[string]string
	if token != "" {
		payload = map[string]string{"token": token, "name": ""}
	} else {
		payload = map[string]string{"code": code, "name": ""}
	}
	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`(function(expectedOrigin, pairID, payload, ttlMs) {
  if (window.location.origin !== expectedOrigin) return;
  if (window.__mochyAutoPairID === pairID) return;
  if (window.__mochyAutoPairTimer) {
    clearTimeout(window.__mochyAutoPairTimer);
    window.__mochyAutoPairTimer = 0;
  }
  window.__mochyAutoPairID = pairID;
  var deadline = Date.now() + ttlMs;

  `+desktopPostHelperJS+`

  function clear() {
    if (window.__mochyAutoPairID === pairID) {
      window.__mochyAutoPairID = '';
    }
    if (window.__mochyAutoPairTimer) {
      clearTimeout(window.__mochyAutoPairTimer);
      window.__mochyAutoPairTimer = 0;
    }
  }

  function schedule() {
    if (window.__mochyAutoPairID !== pairID) return;
    if (Date.now() >= deadline) {
      clear();
      return;
    }
    window.__mochyAutoPairTimer = setTimeout(attempt, 1500);
  }

  function attempt() {
    if (window.__mochyAutoPairID !== pairID) return;
    if (Date.now() >= deadline) {
      clear();
      return;
    }
    fetch('/api/machines/pair/confirm', {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload)
    }).then(function(resp) {
      if (window.__mochyAutoPairID !== pairID) return;
      if (resp.ok) {
        clear();
        post({ type: 'mochy:pair-confirmed', id: pairID });
        return;
      }
      if (resp.status === 401) {
        schedule();
        return;
      }
      clear();
    }).catch(function() {
      schedule();
    });
  }

  attempt();
})(%s, %s, %s, %d);`, originJSON, idJSON, payloadJSON, ttlMs), nil
}

// clearAutoConfirmPairScript stops any in-flight auto-confirm retry timer on
// matching origins when Desktop cancels pairing (pause, mode/server switch, or quit).
func clearAutoConfirmPairScript(expectedOrigin string) (string, error) {
	originJSON, err := json.Marshal(expectedOrigin)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`(function(expectedOrigin) {
  if (window.location.origin !== expectedOrigin) return;
  window.__mochyAutoPairID = '';
  if (window.__mochyAutoPairTimer) {
    clearTimeout(window.__mochyAutoPairTimer);
    window.__mochyAutoPairTimer = 0;
  }
})(%s);`, originJSON), nil
}

// machinesChangedScript notifies the frontend machineStore on matching origins
// that the local remote executor's pairing or online state changed.
func machinesChangedScript(expectedOrigin string) (string, error) {
	originJSON, err := json.Marshal(expectedOrigin)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`(function(expectedOrigin) {
  if (window.location.origin !== expectedOrigin) return;
  window.dispatchEvent(new CustomEvent('mochy:machines-changed'));
})(%s);`, originJSON), nil
}

func (w *windows) registerNavigationHook(win application.Window) {
	onNav := func(*application.WindowEvent) { w.onNavigationFinished(win) }
	switch runtime.GOOS {
	case "darwin":
		win.OnWindowEvent(events.Mac.WebViewDidFinishNavigation, onNav)
	case "windows":
		win.OnWindowEvent(events.Windows.WebViewNavigationCompleted, onNav)
	case "linux":
		win.OnWindowEvent(events.Linux.WindowLoadFinished, onNav)
	}
}

func (w *windows) navigationScripts(win application.Window) []string {
	w.mu.Lock()
	inWeb := w.mode == modeWeb
	onCard := w.card.matchesWindow(win)
	webURL := w.webURL
	hardReload := w.pendingHardReload
	if inWeb && !onCard && webURL != "" {
		w.pendingHardReload = false
	}
	w.mu.Unlock()
	if !inWeb || onCard || webURL == "" {
		return nil
	}
	origin := webOriginOf(webURL)
	if origin == "" {
		return nil
	}
	acc := hostui.AccessDefault
	if w.ui != nil {
		if a, err := w.ui.NotificationAccess(w.ctx); err == nil {
			acc = a
		}
	}
	script, err := webBridgeScript(origin, acc)
	if err != nil {
		return nil
	}
	scripts := []string{script}
	if w.ctrl != nil {
		if pairScript := w.ctrl.pendingPairScript(webURL); pairScript != "" {
			scripts = append(scripts, pairScript)
		}
	}
	if hardReload {
		scripts = append(scripts, hardReloadScript)
	}
	return scripts
}

func (w *windows) onNavigationFinished(win application.Window) {
	w.ensureWindowRuntimeReady(win)
	w.injectFrameScript(win)
	for _, script := range w.navigationScripts(win) {
		win.ExecJS(script)
	}
}

func (w *windows) handleRawMessage(win application.Window, message string, originInfo *application.OriginInfo) {
	w.ensureWindowRuntimeReady(win)
	if act, ok := parseFrameAction(message, w.windowFrameToken(win), originInfo); ok {
		w.handleFrameAction(win, act)
		return
	}
	w.mu.Lock()
	mode := w.mode
	card := w.card
	webURL := w.webURL
	w.mu.Unlock()
	if card.matchesWindow(win) {
		if act, ok := parseCardAction(message, card.nonce, originInfo); ok && w.ctrl != nil {
			go w.ctrl.handleCardAction(act)
		}
		return
	}
	var onAuthLogin func(win application.Window, returnTo, loginURL string, ack func())
	var onPairConfirmed func(pairID string)
	if w.ctrl != nil {
		onAuthLogin = func(src application.Window, returnTo, loginURL string, ack func()) {
			go w.ctrl.beginBrowserAuth(src, returnTo, loginURL, ack)
		}
		onPairConfirmed = func(pairID string) {
			w.ctrl.handlePairConfirmed(pairID)
		}
	}
	handleWebBridgeMessage(w.ctx, mode, false, webURL, w.ui, win, message, originInfo, onAuthLogin, onPairConfirmed)
}
