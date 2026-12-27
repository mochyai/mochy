//go:build darwin || linux || windows

package main

import (
	"io"
	"log/slog"
	"net/http"
	"runtime"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"
)

const hostPagePathPrefix = "/_host/"

type oneTimeHostPage struct {
	id   string
	html string
}

func hostPageBaseForOS(goos string) string {
	if goos == "windows" {
		return "http://wails.localhost" + hostPagePathPrefix
	}
	return "wails://localhost" + hostPagePathPrefix
}

func hostPageURLForOS(goos, id string) string {
	return hostPageBaseForOS(goos) + id
}

func hostPageURL(id string) string {
	return hostPageURLForOS(runtime.GOOS, id)
}

// isHostPageOrigin validates that a raw message originated from a desktop
// built-in host page served through Wails' in-memory asset scheme.
func isHostPageOrigin(goos string, info *application.OriginInfo) bool {
	if info == nil {
		return false
	}
	prefix := hostPageBaseForOS(goos)
	if !strings.HasPrefix(info.Origin, prefix) {
		return false
	}
	if goos == "windows" && info.TopOrigin != "" && !strings.HasPrefix(info.TopOrigin, prefix) {
		return false
	}
	return isNotSubframeOrigin(goos, info)
}

func newCardRenderState(cm cardMode, html, nonce string, single bool, target application.Window) cardRenderState {
	pageID := newCardNonce()
	return cardRenderState{
		active: true,
		mode:   cm,
		pageID: pageID,
		url:    hostPageURL(pageID),
		html:   html,
		nonce:  nonce,
		single: single,
		target: target,
	}
}

func (w *windows) clearHostPagesLocked() {
	w.card = cardRenderState{}
	w.oneTime = oneTimeHostPage{}
}

func (w *windows) registerOneTimePage(html string) string {
	id := newCardNonce()
	w.mu.Lock()
	w.oneTime = oneTimeHostPage{id: id, html: html}
	w.mu.Unlock()
	return hostPageURL(id)
}

// serveHostPage serves built-in desktop host pages (connection/auth cards and
// the one-time OIDC completion POST form) through Wails' in-memory asset
// handler without opening a local TCP port or calling SetHTML.
//
// The one-time page wipes its credential-bearing HTML immediately on the first
// GET while keeping its ID so a later Windows WebView2 crash recovery restoring
// lastNavigatedURL redirects cleanly to w.webURL instead of landing on a 404.
func (w *windows) serveHostPage(rw http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(rw, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id, ok := strings.CutPrefix(r.URL.Path, hostPagePathPrefix)
	if !ok || id == "" || strings.Contains(id, "/") {
		http.NotFound(rw, r)
		return
	}
	var body, redirectURL string
	var found bool
	w.mu.Lock()
	switch {
	case w.card.active && id == w.card.pageID:
		body = w.card.html
		found = true
	case id == w.oneTime.id && w.oneTime.html != "":
		body = w.oneTime.html
		found = true
		if r.Method == http.MethodGet {
			w.oneTime.html = ""
		}
	case id == w.oneTime.id && w.mode == modeWeb && !w.card.active && w.webURL != "":
		redirectURL = w.webURL
	}
	w.mu.Unlock()
	if redirectURL != "" {
		rw.Header().Set("Cache-Control", "no-store")
		http.Redirect(rw, r, redirectURL, http.StatusSeeOther)
		return
	}
	if !found {
		http.NotFound(rw, r)
		return
	}
	rw.Header().Set("Content-Type", "text/html; charset=utf-8")
	rw.Header().Set("Cache-Control", "no-store")
	rw.Header().Set("Referrer-Policy", "no-referrer")
	rw.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	if _, err := io.WriteString(rw, body); err != nil {
		slog.Warn("desktop: write host page", "err", err)
	}
}
