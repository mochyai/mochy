//go:build darwin || linux || windows

package main

import (
	"context"
	"runtime"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/mochyai/mochy/internal/hostui"
)

func (w *windows) setLocalReadyBackground(base string, ticket func() string, runs func(context.Context) (int, error)) {
	w.mu.Lock()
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
	w.card = cardRenderState{}
	w.windowTitle = title
	w.mu.Unlock()
	w.post(w.firstWindow)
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
		if !w.ready() {
			return
		}
		w.tray()
		all := w.app.Window.GetAll()
		if len(all) == 0 {
			if !ensureWindow {
				return
			}
			if win := w.newWindow(); win != nil {
				win.Focus()
			}
			return
		}
		for _, win := range all {
			win.SetTitle(title)
			if serverURL != "" {
				win.SetURL(serverURL)
			}
		}
		if ensureWindow {
			all[0].Show()
			all[0].Focus()
		}
	})
}

// openAuthResultURL clears any active card and navigates ONLY the front/single
// window (or creates one focused window) to targetURL without mutating w.webURL
// or racing secondary unauthenticated windows against serverURL.
func (w *windows) openAuthResultURL(targetURL, title string, runs func(context.Context) (int, error)) {
	w.mu.Lock()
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
		if !w.ready() {
			return
		}
		w.tray()
		all := w.app.Window.GetAll()
		if len(all) == 0 {
			w.createWindow(title, targetURL, "").Focus()
			return
		}
		all[0].SetTitle(title)
		all[0].SetURL(targetURL)
		all[0].Show()
		all[0].Focus()
	})
}

// openAuthCompletePost clears any active card and loads an auto-submitting
// POST form into ONLY the front/single window (or one newly focused window)
// so handoff and verifier are submitted strictly in the POST body without
// mutating w.webURL or racing secondary windows.
func (w *windows) openAuthCompletePost(html, script, title string, runs func(context.Context) (int, error)) {
	w.mu.Lock()
	w.card = cardRenderState{}
	w.windowTitle = title
	if runs != nil {
		w.runs = runs
	}
	w.mu.Unlock()
	w.startKeepAwake()
	if html == "" || w.app == nil {
		return
	}
	w.post(func() {
		if !w.ready() {
			return
		}
		w.tray()
		all := w.app.Window.GetAll()
		if len(all) == 0 {
			w.createWindow(title, "", html).Focus()
			return
		}
		all[0].SetTitle(title)
		all[0].SetHTML(html)
		if script != "" {
			all[0].ExecJS(script)
		}
		all[0].Show()
		all[0].Focus()
	})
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

// execOnWebWindows runs script on every open window while in ModeWeb without
// an active connection card.
func (w *windows) execOnWebWindows(script string) {
	if script == "" || w.app == nil {
		return
	}
	w.post(func() {
		if !w.ready() {
			return
		}
		w.mu.Lock()
		ok := w.mode == modeWeb && !w.card.active
		w.mu.Unlock()
		if !ok {
			return
		}
		for _, win := range w.app.Window.GetAll() {
			win.ExecJS(script)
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
	w.renderCardOnMain(html, script, title)
}

// showCardOverlay displays or updates a connection card without modifying
// w.mode or w.webURL (so unvalidated draft URLs never overwrite w.webURL).
func (w *windows) showCardOverlay(cm cardMode, html, script, nonce, title string) {
	w.mu.Lock()
	w.card = cardRenderState{active: true, mode: cm, html: html, script: script, nonce: nonce}
	w.windowTitle = title
	w.mu.Unlock()
	w.renderCardOnMain(html, script, title)
}

func (w *windows) renderCardOnMain(html, script, title string) {
	if w.app == nil {
		return
	}
	w.post(func() {
		if !w.ready() {
			return
		}
		w.tray()
		all := w.app.Window.GetAll()
		if len(all) == 0 {
			if win := w.newWindow(); win != nil {
				win.Focus()
			}
			return
		}
		for _, win := range all {
			win.SetTitle(title)
			win.SetHTML(html)
			if script != "" {
				// Windows Wails v3.1.0 SetHTML uses innerHTML, which skips
				// inline <script> tags; ExecJS runs the idempotent init script.
				win.ExecJS(script)
			}
		}
		all[0].Show()
		all[0].Focus()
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

func (w *windows) triggerWebReload(had bool, openNew, execReload func()) {
	if !had {
		w.mu.Lock()
		w.pendingHardReload = true
		w.mu.Unlock()
		openNew()
		return
	}
	execReload()
}

func (w *windows) navigationScripts() []string {
	w.mu.Lock()
	inWeb := w.mode == modeWeb
	onCard := w.card.active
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
	for _, script := range w.navigationScripts() {
		win.ExecJS(script)
	}
}

func (w *windows) handleRawMessage(win application.Window, message string, originInfo *application.OriginInfo) {
	w.mu.Lock()
	mode := w.mode
	card := w.card
	webURL := w.webURL
	w.mu.Unlock()
	if card.active {
		if act, ok := parseCardAction(message, card.nonce, originInfo); ok && w.ctrl != nil {
			go w.ctrl.handleCardAction(act)
		}
		return
	}
	var onAuthLogin func(returnTo, loginURL string, ack func())
	var onPairConfirmed func(pairID string)
	if w.ctrl != nil {
		onAuthLogin = func(returnTo, loginURL string, ack func()) {
			go w.ctrl.beginBrowserAuth(returnTo, loginURL, ack)
		}
		onPairConfirmed = func(pairID string) {
			w.ctrl.handlePairConfirmed(pairID)
		}
	}
	handleWebBridgeMessage(w.ctx, mode, card.active, webURL, w.ui, win, message, originInfo, onAuthLogin, onPairConfirmed)
}
