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

func (w *windows) setWebURLTarget(serverURL, navURL, title string, runs func(context.Context) (int, error), ensureWindow bool) {
	w.mu.Lock()
	w.mode = modeWeb
	w.webReady = true
	w.webURL = serverURL
	w.navURL = navURL
	w.cardHTML = ""
	w.cardNonce = ""
	w.windowTitle = title
	w.originLoaded = false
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
			if ensureWindow {
				w.newWindow()
			}
			return
		}
		for _, win := range all {
			win.SetTitle(title)
			if navURL != "" {
				win.SetURL(navURL)
			}
		}
		if ensureWindow {
			all[0].Show()
			all[0].Focus()
		}
	})
}

func (w *windows) setCardTarget(mode shellMode, serverURL, html, nonce, title string, runs func(context.Context) (int, error)) {
	w.mu.Lock()
	w.mode = mode
	if mode == modeWeb {
		w.webReady = true
		w.webURL = serverURL
		w.navURL = ""
	}
	w.cardHTML = html
	w.cardNonce = nonce
	w.windowTitle = title
	w.originLoaded = false
	if runs != nil {
		w.runs = runs
	}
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
			w.newWindow()
			return
		}
		for _, win := range all {
			win.SetTitle(title)
			win.SetHTML(html)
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

func (w *windows) onNavigationFinished(win application.Window) {
	w.mu.Lock()
	inWeb := w.mode == modeWeb
	onCard := w.cardHTML != ""
	webURL := w.webURL
	w.mu.Unlock()
	if !inWeb || onCard || webURL == "" {
		return
	}
	origin := webOriginOf(webURL)
	if origin == "" {
		return
	}
	acc := hostui.AccessDefault
	if w.ui != nil {
		if a, err := w.ui.NotificationAccess(w.ctx); err == nil {
			acc = a
		}
	}
	script, err := webBridgeScript(origin, acc)
	if err != nil {
		return
	}
	w.mu.Lock()
	w.originLoaded = true
	w.mu.Unlock()
	win.ExecJS(script)
}

func (w *windows) handleRawMessage(win application.Window, message string, originInfo *application.OriginInfo) {
	w.mu.Lock()
	mode := w.mode
	onCard := w.cardHTML != ""
	nonce := w.cardNonce
	webURL := w.webURL
	w.mu.Unlock()
	if onCard {
		if act, ok := parseCardAction(message, nonce, originInfo); ok && w.ctrl != nil {
			go w.ctrl.handleCardAction(act)
		}
		return
	}
	handleWebBridgeMessage(w.ctx, mode, onCard, webURL, w.ui, win, message, originInfo)
}
