//go:build darwin || linux || windows

package main

import (
	"crypto/subtle"
	_ "embed"
	"encoding/json"
	"fmt"
	"log/slog"
	"runtime"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

//go:embed window_chrome.js
var windowFrameScriptFn string

const frameActionMessageType = "mochy:frame-action"

// frameSnapshot is the live desktop state pushed to the injected frameless
// chrome overlay via window.__mochyUpdateDesktopFrame(snap).
type frameSnapshot struct {
	OS              string          `json:"os"`
	Locale          desktopLocale   `json:"locale,omitempty"`
	LocalePref      string          `json:"localePref,omitempty"`
	ExpectedOrigin  string          `json:"expectedOrigin,omitempty"`
	Mode            shellMode       `json:"mode"`
	WebURL          string          `json:"webURL"`
	Host            string          `json:"host"`
	ExecutorEnabled bool            `json:"executorEnabled"`
	Paired          bool            `json:"paired"`
	ExecState       remoteExecState `json:"execState"`
	CanOpenBrowser  bool            `json:"canOpenBrowser"`
	OnCard          bool            `json:"onCard"`
	Maximised       bool            `json:"maximised"`
	Fullscreen      bool            `json:"fullscreen"`
}

// frameAction is a validated control action posted from the closed Shadow Root
// chrome overlay or double-click/theme/locale listeners.
type frameAction struct {
	Type       string `json:"type"`
	Token      string `json:"token"`
	Action     string `json:"action"`
	Mode       string `json:"mode,omitempty"`
	Dark       bool   `json:"dark,omitempty"`
	ThemePref  string `json:"themePref,omitempty"`
	LocalePref string `json:"localePref,omitempty"`
}

func windowBackgroundColor(dark bool) application.RGBA {
	if dark {
		return application.NewRGB(13, 13, 14)
	}
	return application.NewRGB(237, 237, 241)
}

// windowsDocumentCreatedJS combines the origin-scoped initial desktop locale
// seed (so index.html's first-paint script reads the authoritative shell.json
// + OS locale before painting) with windowsNavGuardJS for WebView2's
// AddScriptToExecuteOnDocumentCreated.
func (w *windows) windowsDocumentCreatedJS(targetURL string) string {
	w.mu.Lock()
	loc := w.locale
	pref := w.localePref
	origin := ""
	if w.mode == modeWeb {
		origin = webOriginOf(w.webURL)
	} else {
		origin = webOriginOf(w.base)
	}
	w.mu.Unlock()
	if loc != localeZhCN {
		loc = localeEn
	}
	if normalized, ok := normalizeLocalePref(pref); ok {
		pref = normalized
	} else {
		pref = "system"
	}
	if origin == "" {
		origin = webOriginOf(targetURL)
	}
	if origin == "" {
		return windowsNavGuardJS
	}
	originJSON, err1 := json.Marshal(origin)
	locJSON, err2 := json.Marshal(string(loc))
	prefJSON, err3 := json.Marshal(pref)
	if err1 != nil || err2 != nil || err3 != nil {
		return windowsNavGuardJS
	}
	seed := fmt.Sprintf(
		`(function(o,l,p){if(window.location.origin!==o)return;var s=null;try{var r=sessionStorage.getItem('mochy:desktop-locale');if(r){var d=JSON.parse(r);if(d&&(d.locale==='zh-CN'||d.locale==='en')&&(d.localePref==='zh-CN'||d.localePref==='en'||d.localePref==='system'))s={locale:d.locale,localePref:d.localePref};}}catch(_){}if(!window.__mochyDesktopLocale){window.__mochyDesktopLocale=s||{locale:l,localePref:p};}})(%s,%s,%s);`+"\n",
		originJSON, locJSON, prefJSON,
	)
	return seed + windowsNavGuardJS
}

func (w *windows) buildWindowOptions(goos string, dark bool, title, u string) application.WebviewWindowOptions {
	if title == "" {
		title = "Mochy"
	}
	opts := application.WebviewWindowOptions{
		Title:              title,
		Width:              1200,
		Height:             800,
		MinWidth:           420,
		MinHeight:          520,
		UseApplicationMenu: goos == "darwin",
		Frameless:          goos != "darwin",
		BackgroundColour:   windowBackgroundColor(dark),
		URL:                u,
		Mac: application.MacWindow{
			TitleBar: application.MacTitleBarHidden,
		},
		Windows: application.WindowsWindow{
			DisableFramelessWindowDecorations: false,
			DisableMenu:                       true,
		},
	}
	if goos == "windows" {
		opts.JS = w.windowsDocumentCreatedJS(u)
		if u != "" {
			opts.HTML = windowsBootstrapHTML(dark)
			opts.URL = ""
		}
	}
	if goos != "darwin" {
		opts.KeyBindings = map[string]func(application.Window){
			"cmdorctrl+n": func(application.Window) {
				if w.ready() {
					w.newWindow()
				}
			},
			"cmdorctrl+r": func(application.Window) { w.reload() },
			"f5":          func(application.Window) { w.reload() },
			"cmdorctrl+q": func(application.Window) { w.requestQuit() },
			"cmdorctrl+w": func(win application.Window) {
				if win != nil {
					win.Close()
				}
			},
		}
	}
	return opts
}

func (w *windows) registerFrameToken(win application.Window, token string) {
	if win == nil || token == "" {
		return
	}
	w.mu.Lock()
	if w.frames == nil {
		w.frames = map[uint]*windowFrameState{}
	}
	w.frames[win.ID()] = &windowFrameState{token: token}
	w.mu.Unlock()
}

func (w *windows) deleteFrameToken(win application.Window) {
	if win == nil {
		return
	}
	w.mu.Lock()
	var cleanup func()
	if st := w.frames[win.ID()]; st != nil {
		cleanup = st.cleanupNavGuard
		delete(w.frames, win.ID())
	}
	w.mu.Unlock()
	if cleanup != nil {
		cleanup()
	}
	if w.ctrl != nil {
		w.ctrl.deleteWindowNavPermit(win)
	}
}

func (w *windows) setWindowNavGuardCleanup(win application.Window, cleanup func()) {
	if win == nil || cleanup == nil {
		return
	}
	w.mu.Lock()
	if st := w.frames[win.ID()]; st != nil {
		st.cleanupNavGuard = cleanup
	}
	w.mu.Unlock()
}

func (w *windows) windowFrameToken(win application.Window) string {
	if win == nil {
		return ""
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.frames) == 0 {
		return ""
	}
	if st := w.frames[win.ID()]; st != nil {
		return st.token
	}
	return ""
}

// ensureWindowRuntimeReady signals wails:runtime:ready once per window on its
// first completed navigation or first incoming raw message. Mochy loads
// standard web pages and self-contained HTML cards without bundling
// @wailsio/runtime; without this signal Wails v3 leaves
// WebviewWindow.runtimeLoaded false and queues every ExecJS call in pendingJS
// forever.
func (w *windows) ensureWindowRuntimeReady(win application.Window) {
	if win == nil {
		return
	}
	w.mu.Lock()
	var st *windowFrameState
	if len(w.frames) > 0 {
		st = w.frames[win.ID()]
	}
	w.mu.Unlock()
	if st == nil {
		return
	}
	st.readyOnce.Do(func() {
		win.HandleMessage("wails:runtime:ready")
	})
}

func (w *windows) frameSnapshotFor(win application.Window, maximised, fullscreen bool) frameSnapshot {
	w.mu.Lock()
	mode := w.mode
	if mode == "" {
		mode = modeLocal
	}
	loc := localeEn
	if w.locale == localeZhCN {
		loc = localeZhCN
	}
	localePref := w.localePref
	if localePref == "" {
		localePref = "system"
	}
	last := w.lastMenu
	webURL := w.webURL
	base := w.base
	onCard := w.card.matchesWindow(win)
	oneTime := w.oneTime.html != ""
	hasMenu := w.hasMenu
	canOpen := base != ""
	if mode == modeWeb {
		canOpen = webURL != ""
	}
	w.mu.Unlock()

	expectedOrigin := ""
	if !onCard && !oneTime {
		if mode == modeWeb {
			expectedOrigin = webOriginOf(webURL)
		} else {
			expectedOrigin = webOriginOf(base)
		}
	}

	snap := frameSnapshot{
		OS:             runtime.GOOS,
		Locale:         loc,
		LocalePref:     localePref,
		ExpectedOrigin: expectedOrigin,
		Mode:           mode,
		WebURL:         webURL,
		Host:           hostOf(webURL),
		CanOpenBrowser: canOpen,
		OnCard:         onCard,
		Maximised:      maximised,
		Fullscreen:     fullscreen,
	}
	if hasMenu {
		if last.WebURL != "" && snap.WebURL == "" {
			snap.WebURL = last.WebURL
			snap.Host = hostOf(last.WebURL)
		}
		snap.ExecutorEnabled = last.ExecutorEnabled
		snap.Paired = last.Paired
		snap.ExecState = last.ExecState
		snap.CanOpenBrowser = last.CanOpenBrowser
	}
	return snap
}

func (w *windows) injectFrameScript(win application.Window) {
	tok := w.windowFrameToken(win)
	if tok == "" {
		return
	}
	script, err := windowFrameScript(tok, w.frameSnapshotFor(win, win.IsMaximised(), win.IsFullscreen()))
	if err != nil {
		slog.Warn("desktop: build window frame script", "err", err)
		return
	}
	win.ExecJS(script)
}

func (w *windows) pushFrameSnapshotTo(win application.Window) {
	if win == nil {
		return
	}
	snapJSON, err := json.Marshal(w.frameSnapshotFor(win, win.IsMaximised(), win.IsFullscreen()))
	if err != nil {
		return
	}
	win.ExecJS(fmt.Sprintf("window.__mochyUpdateDesktopFrame && window.__mochyUpdateDesktopFrame(%s);", snapJSON))
}

func (w *windows) pushFrameSnapshotAllOnMain() {
	if w.app == nil {
		return
	}
	for _, win := range w.app.Window.GetAll() {
		w.pushFrameSnapshotTo(win)
	}
}

func (w *windows) pushAllFrameSnapshots() {
	if w.app == nil {
		return
	}
	w.post(w.pushFrameSnapshotAllOnMain)
}

func (w *windows) registerFrameHooks(win application.Window) {
	push := func(*application.WindowEvent) { w.pushFrameSnapshotTo(win) }
	for _, ev := range []events.WindowEventType{
		events.Common.WindowMaximise,
		events.Common.WindowUnMaximise,
		events.Common.WindowRestore,
		events.Common.WindowFullscreen,
		events.Common.WindowUnFullscreen,
	} {
		win.OnWindowEvent(ev, push)
	}
}

// parseFrameAction validates a mochy:frame-action raw message using constant-time
// per-window token verification and OS-appropriate main-frame checks.
func parseFrameAction(message, expectedToken string, originInfo *application.OriginInfo) (frameAction, bool) {
	return parseFrameActionForOS(runtime.GOOS, message, expectedToken, originInfo)
}

func parseFrameActionForOS(goos, message, expectedToken string, originInfo *application.OriginInfo) (frameAction, bool) {
	if expectedToken == "" || !isNotSubframeOrigin(goos, originInfo) {
		return frameAction{}, false
	}
	var act frameAction
	if err := json.Unmarshal([]byte(message), &act); err != nil {
		return frameAction{}, false
	}
	if act.Type != frameActionMessageType || subtle.ConstantTimeCompare([]byte(act.Token), []byte(expectedToken)) != 1 {
		return frameAction{}, false
	}
	switch act.Action {
	case "win-minimise", "win-toggle-maximise", "win-close", "titlebar-doubleclick",
		"sync-bg", "edit-server", "toggle-executor", "pair-executor",
		"reload", "new-window", "open-browser", "show-log":
		return act, true
	case "sync-locale":
		if _, pok := normalizeLocalePref(act.LocalePref); pok {
			return act, true
		}
	case "switch-mode":
		if act.Mode == string(modeWeb) || act.Mode == string(modeLocal) {
			return act, true
		}
	}
	return frameAction{}, false
}

func (w *windows) handleFrameAction(win application.Window, act frameAction, originInfo *application.OriginInfo) {
	switch act.Action {
	case "win-minimise":
		if win != nil {
			w.post(func() { win.Minimise() })
		}
	case "win-toggle-maximise":
		if win != nil {
			w.post(func() { win.ToggleMaximise() })
		}
	case "win-close":
		if win != nil {
			w.post(func() { win.Close() })
		}
	case "titlebar-doubleclick":
		if win != nil {
			w.post(func() {
				if runtime.GOOS == "darwin" {
					win.HandleMessage("wails:drag:doubleclick")
				} else {
					win.ToggleMaximise()
				}
			})
		}
	case "sync-bg":
		if win != nil {
			dark := act.Dark
			w.post(func() { win.SetBackgroundColour(windowBackgroundColor(dark)) })
		}
		if act.ThemePref == "light" || act.ThemePref == "dark" || act.ThemePref == "system" {
			expectedOrigin := w.activeAppOriginForWindow(win)
			if expectedOrigin != "" && mainFrameMatchesOrigin(runtime.GOOS, originInfo, expectedOrigin) {
				if w.ctrl != nil {
					w.ctrl.syncWebTheme(act.ThemePref)
				} else {
					w.setThemePref(act.ThemePref)
				}
			}
		}
	case "sync-locale":
		expectedOrigin := w.activeAppOriginForWindow(win)
		if expectedOrigin == "" || !mainFrameMatchesOrigin(runtime.GOOS, originInfo, expectedOrigin) {
			return
		}
		if w.ctrl != nil {
			w.ctrl.syncWebLocale(act.LocalePref)
		} else {
			pref, ok := normalizeLocalePref(act.LocalePref)
			if !ok {
				pref = "system"
			}
			loc := w.currentLocale()
			if explicit, ok := parseStoredLocale(pref); ok {
				loc = explicit
			}
			w.setLocale(loc, pref)
		}
	case "switch-mode":
		w.onMenuSwitchMode(shellMode(act.Mode))
	case "edit-server":
		w.onMenuEditServer()
	case "toggle-executor":
		w.onMenuToggleExecutor()
	case "pair-executor":
		w.onMenuPairExecutor()
	case "reload":
		w.reload()
	case "new-window":
		w.post(func() {
			if w.ready() {
				w.newWindow()
			}
		})
	case "open-browser":
		w.post(func() { w.openInBrowser() })
	case "show-log":
		w.post(func() {
			if w.app != nil {
				showLog(w.app, w.logFile)
			}
		})
	}
}

// windowFrameScript builds the idempotent universal desktop chrome IIFE
// injected on every window and navigation. token stays inside the closure.
func windowFrameScript(token string, snap frameSnapshot) (string, error) {
	tokJSON, err := json.Marshal(token)
	if err != nil {
		return "", err
	}
	snapJSON, err := json.Marshal(snap)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s(%s, %s);", strings.TrimSpace(windowFrameScriptFn), tokJSON, snapJSON), nil
}
