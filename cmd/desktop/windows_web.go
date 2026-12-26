//go:build darwin || linux || windows

package main

import (
	"context"
	"net/http"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"
)

type windowContentSpec struct {
	title        string
	pageURL      func() string // per-window URL (mints per-window local ticket or returns fixed URL)
	html         string
	script       string
	singleTarget bool
	target       application.Window
	ensureWindow bool
	bindCardWin  bool
}

// enterLocalPending atomically transitions windows into pending ModeLocal
// before the local loopback server finishes booting, clearing any ModeWeb
// target so browserURL/pageURL/ready reflect the pending local state.
func (w *windows) enterLocalPending(title string) {
	w.mu.Lock()
	w.mode = modeLocal
	w.base = ""
	w.ticket = nil
	w.runs = nil
	w.webReady = false
	w.webURL = ""
	w.card = cardRenderState{}
	w.pendingHardReload = false
	w.windowTitle = title
	w.mu.Unlock()
}

func (w *windows) setLocalReadyBackground(base string, ticket func() string, runs func(context.Context) (int, error)) {
	w.mu.Lock()
	w.mode = modeLocal
	w.base, w.ticket, w.runs = base, ticket, runs
	w.mu.Unlock()
	w.startKeepAwake()
}

func (w *windows) clearLocalTarget() {
	w.mu.Lock()
	w.base = ""
	w.ticket = nil
	if w.mode != modeWeb {
		w.runs = nil
	}
	w.mu.Unlock()
}

func (w *windows) restoreLocalView(title string) {
	w.mu.Lock()
	w.mode = modeLocal
	w.card = cardRenderState{}
	w.windowTitle = title
	w.mu.Unlock()
	w.post(w.firstWindow)
}

func (w *windows) applyOnMain(spec windowContentSpec) {
	if !w.ready() || w.app == nil {
		return
	}
	w.tray()
	w.applyWindowSpecTo(w.app.Window.GetAll(), w.createWindow, spec)
}

func (w *windows) applyWindowSpecTo(all []application.Window, create func(title, u, html string) application.Window, spec windowContentSpec) {
	title := spec.title
	if title == "" {
		title = "Mochy"
	}
	if len(all) == 0 {
		if !spec.ensureWindow {
			return
		}
		u := ""
		if spec.html == "" && spec.pageURL != nil {
			u = spec.pageURL()
		}
		if spec.html == "" && u == "" {
			return
		}
		win := create(title, u, spec.html)
		if win == nil {
			return
		}
		if spec.html != "" && spec.script != "" {
			win.ExecJS(spec.script)
		}
		if spec.html != "" {
			w.injectFrameScript(win)
		}
		if spec.bindCardWin {
			w.mu.Lock()
			if w.card.active && w.card.single {
				w.card.target = win
			}
			w.mu.Unlock()
		}
		win.Focus()
		return
	}
	applyOne := func(win application.Window) {
		win.SetTitle(title)
		if spec.html != "" {
			w.clearPendingInitialURL(win)
			win.SetHTML(spec.html)
			if spec.script != "" {
				// Windows Wails v3.1.0 SetHTML uses innerHTML, which skips
				// inline <script> tags; ExecJS runs the idempotent init script.
				win.ExecJS(spec.script)
			}
			w.injectFrameScript(win)
			return
		}
		if spec.pageURL != nil {
			if u := spec.pageURL(); u != "" {
				w.navigateWindowURL(win, u)
			}
		}
	}
	if spec.singleTarget {
		win := all[0]
		if spec.target != nil {
			for _, candidate := range all {
				if candidate == spec.target {
					win = candidate
					break
				}
			}
		}
		if spec.bindCardWin {
			w.mu.Lock()
			if w.card.active && w.card.single {
				w.card.target = win
			}
			w.mu.Unlock()
		}
		applyOne(win)
		win.Show()
		win.Focus()
		return
	}
	for _, win := range all {
		applyOne(win)
	}
	if spec.ensureWindow {
		all[0].Show()
		all[0].Focus()
	}
}

// setWebMode configures ModeWeb to serve a validated normalized serverURL.
func (w *windows) setWebMode(serverURL, title string, runs func(context.Context) (int, error), ensureWindow bool) {
	w.mu.Lock()
	w.mode = modeWeb
	w.webReady = true
	w.webURL = serverURL
	w.card = cardRenderState{}
	w.pendingHardReload = false
	w.windowTitle = title
	w.runs = runs
	w.mu.Unlock()
	w.startKeepAwake()
	if w.app == nil {
		return
	}
	w.post(func() {
		w.applyOnMain(windowContentSpec{
			title:        title,
			pageURL:      func() string { return serverURL },
			ensureWindow: ensureWindow,
		})
	})
}

func (w *windows) finishAuthWindow(target application.Window, targetURL, html, script, title string, runs func(context.Context) (int, error)) {
	w.mu.Lock()
	if target == nil {
		target = w.card.target
	}
	w.card = cardRenderState{}
	w.windowTitle = title
	if runs != nil {
		w.runs = runs
	}
	w.mu.Unlock()
	w.startKeepAwake()
	if (html == "" && targetURL == "") || w.app == nil {
		return
	}
	var urlFn func() string
	if targetURL != "" {
		urlFn = func() string { return targetURL }
	}
	w.post(func() {
		w.applyOnMain(windowContentSpec{
			title:        title,
			pageURL:      urlFn,
			html:         html,
			script:       script,
			singleTarget: true,
			target:       target,
			ensureWindow: true,
		})
	})
}

// openAuthResultURL clears any active card and navigates ONLY the targeted
// window (or creates one focused window) to targetURL without mutating w.webURL.
func (w *windows) openAuthResultURL(target application.Window, targetURL, title string, runs func(context.Context) (int, error)) {
	w.finishAuthWindow(target, targetURL, "", "", title, runs)
}

// interceptLoginNavigation filters non-main-frame and non-GET requests at the
// WebView navigation policy boundary and delegates auth policy to controller.
func (w *windows) interceptLoginNavigation(win application.Window, method, rawURL string, isMainFrame bool) bool {
	if !isMainFrame || (method != "" && !strings.EqualFold(method, http.MethodGet)) {
		return false
	}
	ctrl := w.ctrl
	if ctrl == nil {
		return false
	}
	return ctrl.interceptLoginNavigation(win, rawURL)
}

// openAuthCompletePost clears any active card and loads an auto-submitting
// POST form into ONLY the targeted window so handoff and verifier stay in the
// POST body without mutating w.webURL or disturbing secondary windows.
func (w *windows) openAuthCompletePost(target application.Window, html, script, title string, runs func(context.Context) (int, error)) {
	w.finishAuthWindow(target, "", html, script, title, runs)
}

// ensureWebWindow opens a focused web window only when none is open, leaving
// existing windows on their current route.
func (w *windows) ensureWebWindow(title string) {
	w.mu.Lock()
	w.windowTitle = title
	w.mu.Unlock()
	if w.app == nil {
		return
	}
	w.post(func() {
		if !w.ready() {
			return
		}
		w.tray()
		if len(w.app.Window.GetAll()) == 0 {
			if win := w.newWindow(); win != nil {
				win.Focus()
			}
		}
	})
}

// execOnWebWindows runs script on every open ModeWeb window that is not
// currently displaying a connection/auth card.
func (w *windows) execOnWebWindows(script string) {
	if script == "" || w.app == nil {
		return
	}
	w.post(func() {
		if !w.ready() {
			return
		}
		w.mu.Lock()
		inWeb := w.mode == modeWeb
		card := w.card
		w.mu.Unlock()
		if !inWeb {
			return
		}
		for _, win := range w.app.Window.GetAll() {
			if !card.matchesWindow(win) {
				win.ExecJS(script)
			}
		}
	})
}

// setWebCard enters ModeWeb displaying a setup or error connection card for
// the validated serverURL (which may be "" on setup).
func (w *windows) setWebCard(serverURL string, cm cardMode, html, script, nonce, title string, runs func(context.Context) (int, error)) {
	w.mu.Lock()
	w.mode = modeWeb
	w.webReady = true
	w.webURL = serverURL
	w.card = cardRenderState{active: true, mode: cm, html: html, script: script, nonce: nonce}
	w.pendingHardReload = false
	w.windowTitle = title
	if runs != nil {
		w.runs = runs
	}
	w.mu.Unlock()
	w.startKeepAwake()
	if w.app == nil {
		return
	}
	w.post(func() {
		w.applyOnMain(windowContentSpec{
			title:        title,
			html:         html,
			script:       script,
			ensureWindow: true,
		})
	})
}

// showCardOverlay displays or updates a connection card without modifying
// w.mode or w.webURL (so unvalidated draft URLs never overwrite w.webURL).
func (w *windows) showCardOverlay(cm cardMode, html, script, nonce, title string, single bool, target application.Window) {
	w.mu.Lock()
	w.card = cardRenderState{
		active: true,
		mode:   cm,
		html:   html,
		script: script,
		nonce:  nonce,
		single: single,
		target: target,
	}
	w.windowTitle = title
	w.mu.Unlock()
	if w.app == nil {
		return
	}
	w.post(func() {
		w.applyOnMain(windowContentSpec{
			title:        title,
			html:         html,
			script:       script,
			singleTarget: single,
			target:       target,
			ensureWindow: true,
			bindCardWin:  single,
		})
	})
}

func (w *windows) browserURL() string {
	w.mu.Lock()
	inWeb := w.mode == modeWeb
	webURL := w.webURL
	w.mu.Unlock()
	if w.quitting() {
		return ""
	}
	if inWeb {
		return webURL
	}
	return w.pageURL()
}
