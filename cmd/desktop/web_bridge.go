//go:build darwin || linux || windows

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"runtime"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/mochyai/mochy/internal/hostui"
)

const (
	bridgeMsgOpen          = "mochy:host-open"
	bridgeMsgNotifyRequest = "mochy:host-notify-request"
	bridgeMsgNotify        = "mochy:host-notify"
	bridgeMsgHardReload    = "mochy:hard-reload"
	bridgeMsgAuthLogin     = "mochy:auth-login"
	bridgeMsgExternalAuth  = "mochy:external-auth"
)

type bridgeMessage struct {
	Type     string `json:"type"`
	ID       string `json:"id,omitempty"`
	URL      string `json:"url,omitempty"`
	LoginURL string `json:"loginUrl,omitempty"`
	ReturnTo string `json:"returnTo,omitempty"`
	Title    string `json:"title,omitempty"`
	Body     string `json:"body,omitempty"`
	Tag      string `json:"tag,omitempty"`
	Path     string `json:"path,omitempty"`
}

type bridgeAuthCallbacks struct {
	onAuthLogin    func(returnTo, loginURL string)
	onExternalAuth func()
}

// sameOrigin reports whether originA and originB resolve to the same
// scheme+host+effective-port origin.
func sameOrigin(originA, originB string) bool {
	a, okA := canonicalOrigin(originA)
	b, okB := canonicalOrigin(originB)
	return okA && okB && a == b
}

func canonicalOrigin(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", false
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" {
		return scheme + "://" + host + ":" + port, true
	}
	return scheme + "://" + host, true
}

// webOriginOf returns the scheme://host[:port] origin portion of serverURL.
func webOriginOf(serverURL string) string {
	o, _ := canonicalOrigin(serverURL)
	return o
}

// hostOf returns the host[:port] display label of serverURL.
func hostOf(serverURL string) string {
	u, err := url.Parse(strings.TrimSpace(serverURL))
	if err != nil {
		return ""
	}
	return u.Host
}

// webBridgeScript builds the idempotent JS shim injected after navigation
// finishes in ModeWeb. On external http(s) origins it posts a single
// mochy:external-auth signal (unless skipDesktopAuth is set); on expectedOrigin
// it bridges window.open, external links, and window.Notification.
func webBridgeScript(expectedOrigin string, notifAccess hostui.Access, skipDesktopAuth bool) (string, error) {
	originJSON, err := json.Marshal(expectedOrigin)
	if err != nil {
		return "", err
	}
	permJSON, err := json.Marshal(accessToBrowserPermission(notifAccess))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`(function(expectedOrigin, initialPerm, skipDesktopAuth) {
  function post(payload) {
    var msg = JSON.stringify(payload);
    if (window.webkit && window.webkit.messageHandlers && window.webkit.messageHandlers.external) {
      window.webkit.messageHandlers.external.postMessage(msg);
    } else if (window.chrome && window.chrome.webview) {
      window.chrome.webview.postMessage(msg);
    }
  }
  if (window.location.origin !== expectedOrigin) {
    if ((window.location.protocol === 'http:' || window.location.protocol === 'https:') && !skipDesktopAuth && !window.__mochyExtAuthSent) {
      window.__mochyExtAuthSent = true;
      post({ type: 'mochy:external-auth', url: window.location.href });
    }
    return;
  }
  if (skipDesktopAuth) {
    window.__mochySkipDesktopAuthHandoff = true;
  }
  window.__mochyNotifPerm = initialPerm;
  if (window.__mochyDesktopBridge === expectedOrigin) return;
  window.__mochyDesktopBridge = expectedOrigin;

  var pendingPerm = {};
  var nextPermId = 1;
  window.__mochyResolveNotifPerm = function(id, perm) {
    window.__mochyNotifPerm = perm;
    var list = pendingPerm[id];
    delete pendingPerm[id];
    if (list) {
      for (var i = 0; i < list.length; i++) {
        try { list[i](perm); } catch (_) {}
      }
    }
  };

  function isAuthHref(url, anchor) {
    if (anchor && anchor.hasAttribute && anchor.hasAttribute('data-auth')) return true;
    var lower = (url.pathname + url.search).toLowerCase();
    return lower.indexOf('/oauth') !== -1 || lower.indexOf('/oidc') !== -1 ||
      lower.indexOf('/authorize') !== -1 || lower.indexOf('/saml') !== -1 ||
      lower.indexOf('/sso') !== -1 || lower.indexOf('redirect_uri=') !== -1 ||
      lower.indexOf('client_id=') !== -1 || lower.indexOf('response_type=') !== -1;
  }

  var origOpen = window.open;
  window.open = function(rawUrl, target, features) {
    if (!rawUrl || rawUrl === 'about:blank') {
      if (target === '_blank') return null;
      return origOpen ? origOpen.apply(this, arguments) : null;
    }
    try {
      var resolved = new URL(String(rawUrl), window.location.href);
      if (resolved.protocol === 'http:' || resolved.protocol === 'https:') {
        post({ type: 'mochy:host-open', url: resolved.href });
        return null;
      }
    } catch (_) {}
    return origOpen ? origOpen.apply(this, arguments) : null;
  };

  document.addEventListener('click', function(event) {
    if (event.defaultPrevented || event.button !== 0) return;
    if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
    var target = event.target;
    var anchor = target && target.closest ? target.closest('a[href]') : null;
    if (!anchor || anchor.hasAttribute('download')) return;
    var resolved;
    try {
      resolved = new URL(anchor.href, window.location.href);
    } catch (_) {
      return;
    }
    if (resolved.protocol !== 'http:' && resolved.protocol !== 'https:') return;
    var isExternal = resolved.origin !== window.location.origin;
    var isBlank = anchor.target === '_blank';
    if (!isBlank && (!isExternal || isAuthHref(resolved, anchor))) return;
    event.preventDefault();
    post({ type: 'mochy:host-open', url: resolved.href });
  }, false);

  function MochyNotification(title, options) {
    var opts = options || {};
    var path = '/';
    if (opts.data && typeof opts.data.path === 'string' && opts.data.path.charAt(0) === '/') {
      path = opts.data.path;
    }
    this.title = String(title || '');
    this.body = String(opts.body || '');
    this.tag = String(opts.tag || '');
    post({
      type: 'mochy:host-notify',
      title: this.title,
      body: this.body,
      tag: this.tag,
      path: path
    });
  }
  MochyNotification.prototype.close = function() {};
  Object.defineProperty(MochyNotification, 'permission', {
    get: function() { return window.__mochyNotifPerm || 'default'; },
    configurable: true
  });
  MochyNotification.requestPermission = function(cb) {
    return new Promise(function(resolve) {
      var id = String(nextPermId++);
      pendingPerm[id] = [function(perm) {
        if (typeof cb === 'function') {
          try { cb(perm); } catch (_) {}
        }
        resolve(perm);
      }];
      post({ type: 'mochy:host-notify-request', id: id });
    });
  };
  try {
    Object.defineProperty(window, 'Notification', {
      value: MochyNotification,
      writable: true,
      configurable: true
    });
  } catch (_) {
    window.Notification = MochyNotification;
  }
})(%s, %s, %t);`, originJSON, permJSON, skipDesktopAuth), nil
}

// mainFrameMatchesOrigin validates that a raw WebView message originated from
// the expected server's main frame, accounting for Wails v3.1.0 per-OS
// OriginInfo fields (only macOS sets IsMainFrame; Windows sets Origin and
// TopOrigin; Linux sets Origin with its child-frame guard).
func mainFrameMatchesOrigin(goos string, info *application.OriginInfo, expectedOrigin string) bool {
	if info == nil || !sameOrigin(info.Origin, expectedOrigin) {
		return false
	}
	switch goos {
	case "darwin":
		return info.IsMainFrame
	case "windows":
		return info.TopOrigin == "" || sameOrigin(info.TopOrigin, expectedOrigin)
	case "linux":
		return true
	default:
		return info.IsMainFrame
	}
}

// hardReloadScript unregisters Service Workers and clears Cache Storage, then
// requests a cache-bypassing ForceReload via the host bridge when on the
// bridged origin (falling back to window.location.reload elsewhere).
const hardReloadScript = `(function() {
  var done = function() {
    if (window.__mochyDesktopBridge) {
      var msg = JSON.stringify({ type: 'mochy:hard-reload' });
      if (window.webkit && window.webkit.messageHandlers && window.webkit.messageHandlers.external) {
        window.webkit.messageHandlers.external.postMessage(msg);
        return;
      }
      if (window.chrome && window.chrome.webview) {
        window.chrome.webview.postMessage(msg);
        return;
      }
    }
    try { window.location.reload(); } catch (_) {}
  };
  var tasks = [];
  if (navigator.serviceWorker && navigator.serviceWorker.getRegistrations) {
    tasks.push(navigator.serviceWorker.getRegistrations().then(function(rs) {
      return Promise.all(rs.map(function(r) { return r.unregister(); }));
    }).catch(function() {}));
  }
  if (window.caches && window.caches.keys) {
    tasks.push(window.caches.keys().then(function(ks) {
      return Promise.all(ks.map(function(k) { return caches.delete(k); }));
    }).catch(function() {}));
  }
  Promise.all(tasks).then(done, done);
})();`

func accessToBrowserPermission(acc hostui.Access) string {
	switch acc {
	case hostui.AccessGranted:
		return "granted"
	case hostui.AccessDenied, hostui.AccessUnsupported:
		return "denied"
	default:
		return "default"
	}
}

func resolveNotifPermScript(reqID string, acc hostui.Access) (string, error) {
	idJSON, err := json.Marshal(reqID)
	if err != nil {
		return "", err
	}
	permJSON, err := json.Marshal(accessToBrowserPermission(acc))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("window.__mochyResolveNotifPerm && window.__mochyResolveNotifPerm(%s, %s);", idJSON, permJSON), nil
}

// handleWebBridgeMessage validates origin and frame requirements for ModeWeb
// host bridge messages and delegates through hostui.NewScreen(ui) or auth callbacks.
func handleWebBridgeMessage(ctx context.Context, mode shellMode, onCard bool, webURL string,
	ui hostui.UI, win application.Window, message string, originInfo *application.OriginInfo, auth bridgeAuthCallbacks) bool {
	return handleWebBridgeMessageForOS(ctx, runtime.GOOS, mode, onCard, webURL, ui, win, message, originInfo, auth)
}

func handleWebBridgeMessageForOS(ctx context.Context, goos string, mode shellMode, onCard bool, webURL string,
	ui hostui.UI, win application.Window, message string, originInfo *application.OriginInfo, auth bridgeAuthCallbacks) bool {
	if mode != modeWeb || onCard || webURL == "" {
		return false
	}
	var msg bridgeMessage
	if err := json.Unmarshal([]byte(message), &msg); err != nil {
		return false
	}
	if msg.Type == bridgeMsgExternalAuth {
		if !externalMainFrameMatches(goos, originInfo, webURL) {
			return false
		}
		if auth.onExternalAuth != nil {
			auth.onExternalAuth()
		}
		return true
	}
	if !mainFrameMatchesOrigin(goos, originInfo, webURL) {
		return false
	}
	switch msg.Type {
	case bridgeMsgAuthLogin:
		if win != nil {
			win.ExecJS("window.__mochyDesktopAuthAck && window.__mochyDesktopAuthAck();")
		}
		loginURL := msg.LoginURL
		if loginURL == "" {
			loginURL = msg.URL
		}
		if auth.onAuthLogin != nil {
			auth.onAuthLogin(msg.ReturnTo, loginURL)
		}
		return true
	case bridgeMsgHardReload:
		if win != nil {
			win.ForceReload()
		}
		return true
	}
	if ui == nil {
		return false
	}
	screen := hostui.NewScreen(ui)
	switch msg.Type {
	case bridgeMsgOpen:
		if err := screen.OpenURL(ctx, msg.URL); err != nil {
			fmt.Fprintf(stderr, "desktop: bridge open url: %v\n", err)
		}
		return true
	case bridgeMsgNotify:
		path := msg.Path
		if path == "" {
			path = "/"
		}
		if err := screen.Notify(ctx, hostui.Notice{
			Title: msg.Title,
			Body:  msg.Body,
			Tag:   msg.Tag,
			Path:  path,
		}); err != nil {
			fmt.Fprintf(stderr, "desktop: bridge notify: %v\n", err)
		}
		return true
	case bridgeMsgNotifyRequest:
		reqID := msg.ID
		go func() {
			acc, err := screen.RequestNotificationAccess(ctx)
			if err != nil {
				fmt.Fprintf(stderr, "desktop: bridge notify permission: %v\n", err)
				acc = hostui.AccessDenied
			}
			if win == nil {
				return
			}
			script, err := resolveNotifPermScript(reqID, acc)
			if err != nil {
				return
			}
			win.ExecJS(script)
		}()
		return true
	default:
		return false
	}
}
