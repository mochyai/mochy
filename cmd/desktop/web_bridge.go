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

	"github.com/mochyai/mochy/internal/host/hostui"
)

const (
	bridgeMsgOpen          = "mochy:host-open"
	bridgeMsgNotifyRequest = "mochy:host-notify-request"
	bridgeMsgNotify        = "mochy:host-notify"
	bridgeMsgHardReload    = "mochy:hard-reload"
	bridgeMsgAuthLogin     = "mochy:auth-login"
	bridgeMsgPairConfirmed = "mochy:pair-confirmed"
	bridgeMsgSessionReady  = "mochy:session-ready"
)

// desktopPostHelperJS posts a JSON message across Wails' WebKit/WebView2 raw
// message bridge and reports whether a native handler was present.
const desktopPostHelperJS = `function post(payload) {
  var msg = JSON.stringify(payload);
  if (window.webkit && window.webkit.messageHandlers && window.webkit.messageHandlers.external) {
    window.webkit.messageHandlers.external.postMessage(msg);
    return true;
  }
  if (window.chrome && window.chrome.webview) {
    window.chrome.webview.postMessage(msg);
    return true;
  }
  return false;
}`

type bridgeMessage struct {
	Type  string `json:"type"`
	ID    string `json:"id,omitempty"`
	URL   string `json:"url,omitempty"`
	Title string `json:"title,omitempty"`
	Body  string `json:"body,omitempty"`
	Tag   string `json:"tag,omitempty"`
	Path  string `json:"path,omitempty"`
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
// finishes in ModeWeb. The shim activates ONLY when window.location.origin
// equals expectedOrigin, bridging window.open, external links, and
// window.Notification through Wails' raw message channel.
func webBridgeScript(expectedOrigin string, notifAccess hostui.Access) (string, error) {
	originJSON, err := json.Marshal(expectedOrigin)
	if err != nil {
		return "", err
	}
	permJSON, err := json.Marshal(accessToBrowserPermission(notifAccess))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`(function(expectedOrigin, initialPerm) {
  if (window.location.origin !== expectedOrigin) return;
  window.__mochyNotifPerm = initialPerm;
  if (window.__mochyDesktopBridge === expectedOrigin) return;
  window.__mochyDesktopBridge = expectedOrigin;

  `+desktopPostHelperJS+`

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
})(%s, %s);`, originJSON, permJSON), nil
}

// isNotSubframeOrigin enforces Wails v3's per-OS main-frame signals when info
// is present (only macOS populates IsMainFrame; Windows populates Origin and
// TopOrigin; Linux uses Wails' child-frame guard).
func isNotSubframeOrigin(goos string, info *application.OriginInfo) bool {
	if info == nil {
		return true
	}
	switch goos {
	case "darwin":
		return info.IsMainFrame
	case "windows":
		return info.TopOrigin == "" || info.Origin == "" || info.Origin == info.TopOrigin || sameOrigin(info.Origin, info.TopOrigin)
	case "linux":
		return true
	default:
		return info.IsMainFrame
	}
}

// isMainFrameOriginInfo reports whether info identifies a main-frame http(s)
// page according to Wails v3's per-OS OriginInfo fields.
func isMainFrameOriginInfo(goos string, info *application.OriginInfo) bool {
	if info == nil {
		return false
	}
	if _, ok := canonicalOrigin(info.Origin); !ok {
		return false
	}
	return isNotSubframeOrigin(goos, info)
}

// mainFrameMatchesOrigin validates that a raw WebView message originated from
// the expected server's main frame.
func mainFrameMatchesOrigin(goos string, info *application.OriginInfo, expectedOrigin string) bool {
	return isMainFrameOriginInfo(goos, info) && sameOrigin(info.Origin, expectedOrigin)
}

// hardReloadScript unregisters Service Workers and clears Cache Storage, then
// requests a cache-bypassing ForceReload via the host bridge when on the
// bridged origin (falling back to window.location.reload elsewhere).
const hardReloadScript = `(function() {
  ` + desktopPostHelperJS + `
  var done = function() {
    if (window.__mochyDesktopBridge && post({ type: 'mochy:hard-reload' })) {
      return;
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
// host bridge messages and delegates through hostui.NewScreen(ui),
// onPairConfirmed, or onSessionReady.
func handleWebBridgeMessage(ctx context.Context, mode shellMode, webURL string,
	ui hostui.UI, win application.Window, message string, originInfo *application.OriginInfo,
	onPairConfirmed func(pairID string), onSessionReady func(webURL string)) bool {
	return handleWebBridgeMessageForOS(ctx, runtime.GOOS, mode, webURL, ui, win, message, originInfo, onPairConfirmed, onSessionReady)
}

func handleWebBridgeMessageForOS(ctx context.Context, goos string, mode shellMode, webURL string,
	ui hostui.UI, win application.Window, message string, originInfo *application.OriginInfo,
	onPairConfirmed func(pairID string), onSessionReady func(webURL string)) bool {
	if mode != modeWeb || webURL == "" {
		return false
	}
	if !mainFrameMatchesOrigin(goos, originInfo, webURL) {
		return false
	}
	var msg bridgeMessage
	if err := json.Unmarshal([]byte(message), &msg); err != nil {
		return false
	}
	switch msg.Type {
	case bridgeMsgPairConfirmed:
		if onPairConfirmed == nil {
			return false
		}
		onPairConfirmed(msg.ID)
		return true
	case bridgeMsgSessionReady:
		if onSessionReady == nil {
			return false
		}
		go onSessionReady(webURL)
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
