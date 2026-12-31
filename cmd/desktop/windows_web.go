//go:build darwin || linux || windows

package main

import (
	"context"
	"net/http"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"
)

type windowContentSpec struct {
	title          string
	pageURL        func() string // per-window URL (local ticket, remote URL, or in-memory host page)
	beforeNavigate func(application.Window)
	singleTarget   bool
	target         application.Window
	ensureWindow   bool
	bindCardWin    bool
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
	w.clearHostPagesLocked()
	w.pendingHardReload = false
	w.windowTitle = title
	w.mu.Unlock()
}

// prepareRestoreLocalView clears any active host card under w.mu and returns a
// dispatch callback to navigate windows back to the running local server after
// callers release their own locks.
func (w *windows) prepareRestoreLocalView(title string) func() {
	w.mu.Lock()
	w.mode = modeLocal
	w.clearHostPagesLocked()
	w.windowTitle = title
	w.mu.Unlock()
	return func() { w.post(w.firstWindow) }
}

// prepareLocalReady records the ready local loopback target under w.mu and
// returns a dispatch callback to open the local window (when !keepCard) and
// start keep-awake after callers release their own locks.
func (w *windows) prepareLocalReady(base string, ticket func() string, runs func(context.Context) (int, error), keepCard bool) func() {
	w.mu.Lock()
	w.mode = modeLocal
	w.base, w.ticket, w.runs = base, ticket, runs
	ensureWin := !w.launchDismissed
	w.launchDismissed = false
	if !keepCard {
		w.clearHostPagesLocked()
		w.pendingHardReload = false
		loc := localeEn
		if w.locale == localeZhCN {
			loc = localeZhCN
		}
		w.windowTitle = windowTitleForLocale(loc, modeLocal, "", "", false, "")
	}
	w.mu.Unlock()
	return func() {
		if !keepCard {
			w.post(func() { w.firstWindowWithEnsure(ensureWin) })
		}
		w.startKeepAwake()
	}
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

func (w *windows) applyOnMain(spec windowContentSpec) {
	if !w.ready() || w.app == nil {
		return
	}
	w.tray()
	w.applyWindowSpecTo(w.app.Window.GetAll(), w.createWindow, spec)
}

func (w *windows) applyWindowSpecTo(all []application.Window, create func(title, u string) application.Window, spec windowContentSpec) {
	title := spec.title
	if title == "" {
		title = "Mochy"
	}
	if len(all) == 0 {
		if !spec.ensureWindow || spec.pageURL == nil {
			return
		}
		u := spec.pageURL()
		if u == "" {
			return
		}
		win := create(title, u)
		if win == nil {
			return
		}
		if spec.beforeNavigate != nil {
			spec.beforeNavigate(win)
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
		if spec.beforeNavigate != nil {
			spec.beforeNavigate(win)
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
	w.clearHostPagesLocked()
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

// openAuthResultURL clears any active card and navigates ONLY the targeted
// window (or creates one focused window) to targetURL without mutating w.webURL.
func (w *windows) openAuthResultURL(target application.Window, targetURL, title string, runs func(context.Context) (int, error), beforeNavigate func(application.Window)) {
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
	if targetURL == "" || w.app == nil {
		return
	}
	w.post(func() {
		w.applyOnMain(windowContentSpec{
			title:          title,
			pageURL:        func() string { return targetURL },
			beforeNavigate: beforeNavigate,
			singleTarget:   true,
			target:         target,
			ensureWindow:   true,
		})
	})
}

// openAuthCompletePost registers a one-time in-memory host page for the
// auto-submitting POST form and navigates ONLY the targeted window to it so
// handoff and verifier stay strictly in the POST body.
func (w *windows) openAuthCompletePost(target application.Window, html, title string, runs func(context.Context) (int, error)) {
	if html == "" {
		return
	}
	w.openAuthResultURL(target, w.registerOneTimePage(html), title, runs, nil)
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

// restoreWaitingWindows reloads sibling windows whose /api/auth/login
// navigations were paused while another window completed login, without
// stealing focus from the active window.
func (w *windows) restoreWaitingWindows(waiting []authWaitWindow) {
	if len(waiting) == 0 || w.app == nil {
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
		open := w.app.Window.GetAll()
		for _, item := range waiting {
			if item.win == nil || item.returnTo == "" || card.matchesWindow(item.win) {
				continue
			}
			for _, candidate := range open {
				if candidate == item.win {
					w.navigateWindowURL(candidate, item.returnTo)
					break
				}
			}
		}
	})
}

// setWebCard enters ModeWeb displaying a setup, launch, or error connection
// card for the validated serverURL (which may be "" on setup).
func (w *windows) setWebCard(serverURL string, cm cardMode, html, nonce, title string, runs func(context.Context) (int, error), ensureWindow bool) {
	w.mu.Lock()
	w.mode = modeWeb
	w.webReady = true
	w.webURL = serverURL
	w.oneTime = oneTimeHostPage{}
	w.card = newCardRenderState(cm, html, nonce, false, nil)
	if cm == cardModeLaunch {
		w.launchDismissed = false
	}
	cardURL := w.card.url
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
		if !w.cardStillActive(cardURL) {
			return
		}
		w.applyOnMain(windowContentSpec{
			title:        title,
			pageURL:      func() string { return cardURL },
			ensureWindow: ensureWindow,
		})
	})
}

func (w *windows) cardStillActive(cardURL string) bool {
	w.mu.Lock()
	ok := w.card.active && w.card.url == cardURL
	w.mu.Unlock()
	return ok
}

// prepareCardOverlay updates the active host card under w.mu without modifying
// w.mode or w.webURL, returning a dispatch callback to apply the navigation on
// the main thread after callers release their own locks.
func (w *windows) prepareCardOverlay(cm cardMode, html, nonce, title string, single bool, target application.Window) func() {
	w.mu.Lock()
	w.card = newCardRenderState(cm, html, nonce, single, target)
	if cm == cardModeLaunch {
		w.launchDismissed = false
	}
	cardURL := w.card.url
	w.windowTitle = title
	w.mu.Unlock()
	if w.app == nil {
		return func() {}
	}
	return func() {
		w.post(func() {
			if !w.cardStillActive(cardURL) {
				return
			}
			w.applyOnMain(windowContentSpec{
				title:        title,
				pageURL:      func() string { return cardURL },
				singleTarget: single,
				target:       target,
				ensureWindow: true,
				bindCardWin:  single,
			})
		})
	}
}

// showCardOverlay displays or updates a connection card without modifying
// w.mode or w.webURL (so unvalidated draft URLs never overwrite w.webURL).
func (w *windows) showCardOverlay(cm cardMode, html, nonce, title string, single bool, target application.Window) {
	w.prepareCardOverlay(cm, html, nonce, title, single, target)()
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
