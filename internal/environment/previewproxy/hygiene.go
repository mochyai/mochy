package previewproxy

import (
	"net/http"
	"strings"
)

// isMochyCookie reports whether name is a reserved Mochy platform cookie that
// must never be forwarded upstream or set by an upstream preview app.
func isMochyCookie(name string) bool {
	low := strings.ToLower(strings.TrimSpace(name))
	switch low {
	case "mochy_session", "mochy_launch", "mochy_preview", "__host-mochy_preview":
		return true
	}
	return strings.HasPrefix(low, "mochy_login_") || strings.HasPrefix(low, "mochy_preview_")
}

// isWebSocketUpgrade reports whether r asks to upgrade to WebSocket.
func isWebSocketUpgrade(r *http.Request) bool {
	if !strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), "websocket") {
		return false
	}
	for _, tok := range strings.Split(r.Header.Get("Connection"), ",") {
		if strings.EqualFold(strings.TrimSpace(tok), "upgrade") {
			return true
		}
	}
	return false
}

// isMutatingMethod reports whether HTTP method mutates state and therefore
// requires a matching preview Origin header to block cross-site CSRF.
func isMutatingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

// checkOrigin enforces strict preview-origin isolation via Origin and
// Sec-Fetch-Site headers:
//   - Whenever an Origin header is sent (on any method), it must match
//     expectedOrigin (never "null" or a foreign/sibling origin).
//   - Whenever Sec-Fetch-Site is sent by a browser, same-site and cross-site
//     requests are rejected except for top-level GET document navigations
//     (needed for the 303 redirect immediately following /_mochy_preview_auth),
//     blocking cross-origin and same-site sibling preview iframes, subresources,
//     fetches, mutating CSRF, and WebSockets.
//   - WebSocket upgrades and mutating methods always require a matching Origin
//     header and may never come from Sec-Fetch-Site: none/same-site/cross-site.
func checkOrigin(r *http.Request, expectedOrigin string) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin != "" {
		if strings.EqualFold(origin, "null") || !strings.EqualFold(origin, expectedOrigin) {
			return false
		}
	}

	if sfsValues, ok := r.Header["Sec-Fetch-Site"]; ok {
		if len(sfsValues) != 1 {
			return false
		}
		switch strings.ToLower(strings.TrimSpace(sfsValues[0])) {
		case "same-origin":
		case "none":
			if isMutatingMethod(r.Method) || isWebSocketUpgrade(r) {
				return false
			}
		case "same-site", "cross-site":
			if r.Method != http.MethodGet ||
				isWebSocketUpgrade(r) ||
				!strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Mode")), "navigate") ||
				!strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Dest")), "document") {
				return false
			}
		default:
			return false
		}
	}

	if !isWebSocketUpgrade(r) && !isMutatingMethod(r.Method) {
		return true
	}
	return origin != "" && !strings.EqualFold(origin, "null") && strings.EqualFold(origin, expectedOrigin)
}

// sanitizeUpstreamRequest strips Mochy credentials, identity headers, and
// platform cookies before forwarding to the previewed service.
func sanitizeUpstreamRequest(r *http.Request) {
	r.Header.Del("Authorization")
	r.Header.Del("Proxy-Authorization")
	r.Header.Del("X-Forwarded-User")
	r.Header.Del("X-Forwarded-Email")
	r.Header.Del("X-Forwarded-Groups")
	r.Header.Del("Remote-User")
	for k := range r.Header {
		if strings.HasPrefix(strings.ToLower(k), "x-auth-") {
			r.Header.Del(k)
		}
	}

	rawCookies := r.Header.Values("Cookie")
	if len(rawCookies) == 0 {
		return
	}
	var kept []string
	for _, header := range rawCookies {
		for _, pair := range strings.Split(header, ";") {
			pair = strings.TrimSpace(pair)
			if pair == "" {
				continue
			}
			name, _, _ := strings.Cut(pair, "=")
			if isMochyCookie(name) {
				continue
			}
			kept = append(kept, pair)
		}
	}
	r.Header.Del("Cookie")
	if len(kept) > 0 {
		r.Header.Set("Cookie", strings.Join(kept, "; "))
	}
}

// sanitizeUpstreamResponse enforces Service Worker blocking headers, cookie
// scoping, CORS credential rules, and privacy headers on every proxied response.
func sanitizeUpstreamResponse(resp *http.Response, previewOrigin string) {
	h := resp.Header

	// Service Worker cache-safe defense: prevent cached SW script registration
	// and strip upstream scope widening.
	h.Del("Service-Worker-Allowed")
	addVary(h, "Service-Worker")

	// Privacy and crawl protection: same-origin preserves Origin on same-origin
	// form POSTs inside previews while stripping referrer on cross-origin links.
	h.Set("Referrer-Policy", "same-origin")
	h.Set("X-Robots-Tag", "noindex, nofollow")

	// Guard Access-Control-Allow-Credentials against permissive upstream CORS.
	if strings.EqualFold(strings.TrimSpace(h.Get("Access-Control-Allow-Credentials")), "true") {
		acao := strings.TrimSpace(h.Get("Access-Control-Allow-Origin"))
		if !strings.EqualFold(acao, previewOrigin) {
			h.Del("Access-Control-Allow-Credentials")
			h.Del("Access-Control-Allow-Origin")
		}
	}

	// Sanitize upstream Set-Cookie headers: drop reserved Mochy cookies and
	// strip Domain= attributes so app cookies stay strictly host-only.
	rawSet := h.Values("Set-Cookie")
	if len(rawSet) > 0 {
		h.Del("Set-Cookie")
		for _, sc := range rawSet {
			if cleaned, ok := sanitizeSetCookie(sc); ok {
				h.Add("Set-Cookie", cleaned)
			}
		}
	}
}

func sanitizeSetCookie(raw string) (string, bool) {
	parts := strings.Split(raw, ";")
	if len(parts) == 0 {
		return "", false
	}
	first := strings.TrimSpace(parts[0])
	name, _, ok := strings.Cut(first, "=")
	if !ok || strings.TrimSpace(name) == "" || isMochyCookie(name) {
		return "", false
	}
	kept := make([]string, 0, len(parts))
	kept = append(kept, first)
	for _, attr := range parts[1:] {
		attr = strings.TrimSpace(attr)
		if attr == "" {
			continue
		}
		k, _, _ := strings.Cut(attr, "=")
		if strings.EqualFold(strings.TrimSpace(k), "Domain") {
			continue
		}
		kept = append(kept, attr)
	}
	return strings.Join(kept, "; "), true
}

func addVary(h http.Header, token string) {
	for _, v := range h.Values("Vary") {
		for _, item := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(item), token) {
				return
			}
		}
	}
	h.Add("Vary", token)
}
