//go:build darwin || linux || windows

package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/mochyai/mochy/internal/host/hostui"
	"github.com/mochyai/mochy/internal/machine/transport/wsclient"
)

const defaultAutoConfirmTTL = 10 * time.Minute

// windowsNavGuardJS is registered via WebView2's
// AddScriptToExecuteOnDocumentCreated (and re-injected idempotently after
// navigation so WebView2 crash rebuilds stay guarded) so main-frame in-page GET
// navigations to /api/auth/login (including subpath deployments) are
// intercepted before any page script or cached Service Worker leaves WebView2.
// If the Go host decides not to intercept (ModeLocal, non-matching subpath, or
// permitted fallback), it immediately invokes __mochyAllowLoginNav(url).
const windowsNavGuardJS = `(function() {
  if (window !== window.top || window.__mochyWinAuthGuard) return;
  if (!window.navigation || typeof window.navigation.addEventListener !== 'function') return;
  if (!window.chrome || !window.chrome.webview || typeof window.chrome.webview.postMessage !== 'function') return;
  window.__mochyWinAuthGuard = true;
  var bypassHref = '';
  window.__mochyAllowLoginNav = function(url) {
    if (!url) return;
    bypassHref = String(url);
    window.location.replace(bypassHref);
  };
  window.navigation.addEventListener('navigate', function(event) {
    if (!event || !event.cancelable || event.hashChange || event.downloadRequest != null || event.formData) return;
    var destUrl = event.destination && event.destination.url;
    if (!destUrl) return;
    var resolved;
    try {
      resolved = new URL(String(destUrl), window.location.href);
    } catch (_) {
      return;
    }
    if (resolved.origin !== window.location.origin) return;
    if (!/\/api\/auth\/login$/.test(resolved.pathname)) return;
    if (resolved.searchParams.has('desktop_attempt')) return;
    if (bypassHref === resolved.href) {
      bypassHref = '';
      return;
    }
    event.preventDefault();
    window.chrome.webview.postMessage(JSON.stringify({
      type: 'mochy:auth-login',
      url: resolved.href
    }));
  });
})();`

// parseLoginNavMessage validates a mochy:auth-login raw message (emitted by
// windowsNavGuardJS on Windows) from a main-frame http(s) document and returns
// the normalized same-origin /api/auth/login URL.
func parseLoginNavMessage(goos, message string, info *application.OriginInfo) (string, bool) {
	if !isMainFrameOriginInfo(goos, info) {
		return "", false
	}
	var msg bridgeMessage
	if err := json.Unmarshal([]byte(message), &msg); err != nil || msg.Type != bridgeMsgAuthLogin {
		return "", false
	}
	raw := strings.TrimSpace(msg.URL)
	if raw == "" {
		return "", false
	}
	base, err := url.Parse(strings.TrimSpace(info.Origin))
	if err != nil || base.Host == "" {
		return "", false
	}
	ref, err := url.Parse(raw)
	if err != nil {
		return "", false
	}
	resolved := base.ResolveReference(ref)
	if (resolved.Scheme != "http" && resolved.Scheme != "https") || resolved.Host == "" || resolved.User != nil {
		return "", false
	}
	if !sameOrigin(resolved.String(), info.Origin) || !strings.HasSuffix(resolved.Path, "/api/auth/login") {
		return "", false
	}
	return resolved.String(), true
}

func allowLoginNavScript(allowedURL string) (string, error) {
	urlJSON, err := json.Marshal(allowedURL)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("window.__mochyAllowLoginNav && window.__mochyAllowLoginNav(%s);", urlJSON), nil
}

func windowsBootstrapHTML(dark bool) string {
	bg := "#ededf1"
	if dark {
		bg = "#0d0d0e"
	}
	return fmt.Sprintf(`<!doctype html><html><head><style>html,body{margin:0;background:%s}</style></head><body></body></html>`, bg)
}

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

// clearAutoConfirmPairScript stops any in-flight auto-confirm or session-ready
// retry timers on matching origins when Desktop cancels pairing (pause,
// mode/server switch, or quit).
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
  window.__mochySessionProbe = '';
  if (window.__mochySessionProbeTimer) {
    clearTimeout(window.__mochySessionProbeTimer);
    window.__mochySessionProbeTimer = 0;
  }
})(%s);`, originJSON), nil
}

// sessionReadyProbeScript builds an origin-gated script injected only when
// first-time automatic pairing is still pending for webURL. It posts
// mochy:session-ready only after confirming either a no-auth (identity=local)
// server or a 200 OK same-origin /api/auth/userinfo session. On 401 for
// builtin password servers it polls until login completes inside the SPA; on
// 401 for OIDC servers it stops immediately without triggering pairing.
func sessionReadyProbeScript(expectedOrigin, capsURL, userinfoURL string, ttlMs int64) (string, error) {
	if ttlMs <= 0 {
		ttlMs = defaultAutoConfirmTTL.Milliseconds()
	}
	originJSON, err := json.Marshal(expectedOrigin)
	if err != nil {
		return "", err
	}
	capsJSON, err := json.Marshal(capsURL)
	if err != nil {
		return "", err
	}
	userinfoJSON, err := json.Marshal(userinfoURL)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`(function(expectedOrigin, capsURL, userinfoURL, ttlMs) {
  if (window.location.origin !== expectedOrigin) return;
  if (window.__mochySessionProbe === expectedOrigin) return;
  if (window.__mochySessionProbeTimer) {
    clearTimeout(window.__mochySessionProbeTimer);
    window.__mochySessionProbeTimer = 0;
  }
  window.__mochySessionProbe = expectedOrigin;
  var deadline = Date.now() + ttlMs;

  `+desktopPostHelperJS+`

  function clear() {
    if (window.__mochySessionProbe === expectedOrigin) {
      window.__mochySessionProbe = '';
    }
    if (window.__mochySessionProbeTimer) {
      clearTimeout(window.__mochySessionProbeTimer);
      window.__mochySessionProbeTimer = 0;
    }
  }

  function schedule(fn) {
    if (window.__mochySessionProbe !== expectedOrigin) return;
    if (Date.now() >= deadline) {
      clear();
      return;
    }
    window.__mochySessionProbeTimer = setTimeout(fn, 1500);
  }

  function isJSON(resp) {
    if (!resp || !resp.ok || resp.redirected) return false;
    var ct = (resp.headers && resp.headers.get('content-type')) || '';
    return ct.toLowerCase().indexOf('application/json') !== -1;
  }

  function checkUserInfo(identity) {
    if (window.__mochySessionProbe !== expectedOrigin) return;
    fetch(userinfoURL, { credentials: 'same-origin', redirect: 'error' }).then(function(resp) {
      if (window.__mochySessionProbe !== expectedOrigin) return;
      if (isJSON(resp)) {
        return resp.json().then(function(u) {
          if (window.__mochySessionProbe !== expectedOrigin) return;
          if (u && typeof u.sub === 'string' && u.sub.length > 0) {
            clear();
            post({ type: 'mochy:session-ready' });
            return;
          }
          clear();
        }).catch(function() { clear(); });
      }
      if ((resp.status === 401 && identity === 'builtin') || resp.status >= 500) {
        schedule(function() { checkUserInfo(identity); });
        return;
      }
      clear();
    }).catch(function() {
      schedule(function() { checkUserInfo(identity); });
    });
  }

  function checkCaps() {
    if (window.__mochySessionProbe !== expectedOrigin) return;
    fetch(capsURL, { credentials: 'same-origin', redirect: 'error' }).then(function(resp) {
      if (window.__mochySessionProbe !== expectedOrigin) return;
      if (resp.status >= 500) {
        schedule(checkCaps);
        return;
      }
      if (!isJSON(resp)) {
        checkUserInfo('');
        return;
      }
      return resp.json().then(function(caps) {
        if (window.__mochySessionProbe !== expectedOrigin) return;
        var identity = caps && typeof caps.identity === 'string' ? caps.identity : '';
        if (identity === 'local') {
          clear();
          post({ type: 'mochy:session-ready' });
          return;
        }
        checkUserInfo(identity);
      }).catch(function() {
        checkUserInfo('');
      });
    }).catch(function() {
      schedule(checkCaps);
    });
  }

  checkCaps();
})(%s, %s, %s, %d);`, originJSON, capsJSON, userinfoJSON, ttlMs), nil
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
	onCommit := func(*application.WindowEvent) { w.onNavigationCommitted(win) }
	onFinish := func(*application.WindowEvent) { w.onNavigationFinished(win) }
	switch runtime.GOOS {
	case "darwin":
		win.OnWindowEvent(events.Mac.WebViewDidCommitNavigation, onCommit)
		win.OnWindowEvent(events.Mac.WebViewDidFinishNavigation, onFinish)
	case "windows":
		win.OnWindowEvent(events.Windows.WebViewNavigationCompleted, onFinish)
	case "linux":
		win.OnWindowEvent(events.Linux.WindowLoadCommitted, onCommit)
		win.OnWindowEvent(events.Linux.WindowLoadFinished, onFinish)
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
		} else if w.ctrl.needsSessionReady(webURL) {
			if probeScript, perr := sessionReadyProbeScript(
				origin,
				wsclient.APIURL(webURL, "/capabilities"),
				wsclient.APIURL(webURL, "/auth/userinfo"),
				defaultAutoConfirmTTL.Milliseconds(),
			); perr == nil {
				scripts = append(scripts, probeScript)
			}
		}
	}
	if hardReload {
		scripts = append(scripts, hardReloadScript)
	}
	return scripts
}

func (w *windows) setPendingInitialURL(win application.Window, u string) {
	if win == nil || u == "" {
		return
	}
	w.mu.Lock()
	if st := w.frames[win.ID()]; st != nil {
		st.pendingInitialURL = u
	}
	w.mu.Unlock()
}

func (w *windows) takePendingInitialURL(win application.Window) string {
	if win == nil {
		return ""
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if st := w.frames[win.ID()]; st != nil && st.pendingInitialURL != "" {
		u := st.pendingInitialURL
		st.pendingInitialURL = ""
		return u
	}
	return ""
}

// navigateWindowURL calls win.SetURL(u), or updates the deferred Windows
// bootstrap URL if win has not yet finished its initial bootstrap load.
func (w *windows) navigateWindowURL(win application.Window, u string) {
	if win == nil || u == "" {
		return
	}
	w.mu.Lock()
	if st := w.frames[win.ID()]; st != nil && st.pendingInitialURL != "" {
		st.pendingInitialURL = u
		w.mu.Unlock()
		return
	}
	w.mu.Unlock()
	win.SetURL(u)
}

func (w *windows) onNavigationCommitted(win application.Window) {
	w.ensureWindowRuntimeReady(win)
	w.injectFrameScript(win)
}

func (w *windows) onNavigationFinished(win application.Window) {
	if initURL := w.takePendingInitialURL(win); initURL != "" {
		win.SetURL(initURL)
		return
	}
	w.ensureWindowRuntimeReady(win)
	w.injectFrameScript(win)
	scripts := w.navigationScripts(win)
	for _, script := range scripts {
		win.ExecJS(script)
	}
	if runtime.GOOS == "windows" && len(scripts) > 0 {
		win.ExecJS(windowsNavGuardJS)
	}
}

func (w *windows) handleRawMessage(win application.Window, message string, originInfo *application.OriginInfo) {
	w.ensureWindowRuntimeReady(win)
	if act, ok := parseFrameAction(message, w.windowFrameToken(win), originInfo); ok {
		w.handleFrameAction(win, act, originInfo)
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
	if w.handleLoginNavMessageForOS(runtime.GOOS, win, message, originInfo) {
		return
	}
	var onPairConfirmed func(pairID string)
	var onSessionReady func(webURL string)
	if w.ctrl != nil {
		onPairConfirmed = func(pairID string) {
			w.ctrl.handlePairConfirmed(pairID)
		}
		onSessionReady = w.ctrl.handleSessionReady
	}
	handleWebBridgeMessage(w.ctx, mode, webURL, w.ui, win, message, originInfo, onPairConfirmed, onSessionReady)
}

func (w *windows) handleLoginNavMessageForOS(goos string, win application.Window, message string, originInfo *application.OriginInfo) bool {
	loginURL, ok := parseLoginNavMessage(goos, message, originInfo)
	if !ok {
		return false
	}
	if !w.interceptLoginNavigation(win, http.MethodGet, loginURL, true) && goos == "windows" && win != nil {
		if script, err := allowLoginNavScript(loginURL); err == nil {
			win.ExecJS(script)
		}
	}
	return true
}
