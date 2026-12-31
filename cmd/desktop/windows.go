//go:build darwin || linux || windows

package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/mochyai/mochy/internal/host/app"
	"github.com/mochyai/mochy/internal/host/hostui"
	hostuiwails "github.com/mochyai/mochy/internal/host/hostui/wails"
	"github.com/mochyai/mochy/internal/identity/local"
)

type windowFrameState struct {
	token             string
	readyOnce         sync.Once
	cleanupNavGuard   func()
	pendingInitialURL string
}

// windows is the window layer of a windowed launch: it renders either the
// local loopback server (ModeLocal) or a remote server / built-in connection
// card (ModeWeb), keeps the app menu bar and system tray synchronized, and
// coordinates graceful drain on quit.
type windows struct {
	app          *application.App
	ctx          context.Context
	stop         context.CancelFunc
	drained      atomic.Bool
	asking       atomic.Bool
	sessionGrace atomic.Int64
	ui           hostui.UI
	logFile      string
	awake        awake
	started      chan struct{}
	ended        chan struct{}
	stopped      chan struct{}
	postMain     func(func())
	showConfirm  func(title, message, actionLabel string, onConfirm, onCancel func())
	hideOnce     sync.Once
	trayOnce     sync.Once
	awakeOnce    sync.Once
	ctrl         *controller

	mu                sync.Mutex
	locale            desktopLocale
	localePref        string
	themePref         string
	mode              shellMode // "" behaves as modeLocal for backward compatibility
	base              string    // ModeLocal loopback origin
	ticket            func() string
	runs              func(context.Context) (int, error)
	webReady          bool
	webURL            string // ModeWeb validated normalized server origin (or "")
	card              cardRenderState
	oneTime           oneTimeHostPage
	launchDismissed   bool
	windowTitle       string
	pendingHardReload bool
	framed            bool
	saveFrame         func()
	frames            map[uint]*windowFrameState
	appMenu           *menuHandles
	trayMenu          *menuHandles
	lastMenu          menuSnapshot
	hasMenu           bool
}

func newWindows(ctx context.Context, stop context.CancelFunc, stateDir, logFile string, loc desktopLocale, localePref string) *windows {
	if loc != localeZhCN {
		loc = localeEn
	}
	if normalized, ok := normalizeLocalePref(localePref); ok {
		localePref = normalized
	} else {
		localePref = "system"
	}
	w := &windows{
		ctx:        ctx,
		stop:       stop,
		logFile:    logFile,
		locale:     loc,
		localePref: localePref,
		started:    make(chan struct{}),
		ended:      make(chan struct{}),
		stopped:    make(chan struct{}),
	}
	opts := application.Options{
		Name: "Mochy",
		// The controller drains on its own signal handler first.
		DisableDefaultSignalHandler: true,
		ShouldQuit:                  w.shouldQuit,
		RawMessageHandler:           w.handleRawMessage,
		Assets: application.AssetOptions{
			Handler: http.HandlerFunc(w.serveHostPage),
		},
	}
	configureAppOptions(&opts, stateDir)
	w.app = application.New(opts)
	w.ui = hostuiwails.New(w.app, downloadsDir(), w.front, slog.Default())
	if runtime.GOOS == "darwin" {
		w.app.Menu.Set(w.menu())
	}
	w.app.Event.OnApplicationEvent(events.Mac.ApplicationShouldHandleReopen, func(*application.ApplicationEvent) { w.front() })
	markStarted := sync.OnceFunc(func() { close(w.started) })
	w.app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) { markStarted() })
	return w
}

// shell is what serve reports to these windows.
func (w *windows) shell() shell {
	return shell{open: w.open, serving: w.serving, draining: w.drain, drainGrace: w.drainGrace, ui: w.ui}
}

func (w *windows) post(fn func()) {
	if w.postMain != nil {
		w.postMain(fn)
		return
	}
	application.InvokeAsync(fn)
}

func (w *windows) startKeepAwake() {
	w.awakeOnce.Do(func() { go w.keepAwake() })
}

func downloadsDir() string {
	if dir := application.Path(application.PathDownload); dir != "" {
		if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
			return dir
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintf(stderr, "desktop: downloads folder: %v\n", err)
		return ""
	}
	return filepath.Join(home, "Downloads")
}

func (w *windows) run() error {
	defer close(w.ended)
	return w.app.Run()
}

func (w *windows) over() bool {
	select {
	case <-w.ended:
		return true
	default:
		return false
	}
}

func (w *windows) currentLocale() desktopLocale {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.locale == localeZhCN {
		return localeZhCN
	}
	return localeEn
}

func (w *windows) setLocale(loc desktopLocale, pref string) {
	if loc != localeZhCN {
		loc = localeEn
	}
	if normalized, ok := normalizeLocalePref(pref); ok {
		pref = normalized
	} else {
		pref = "system"
	}
	w.mu.Lock()
	w.locale = loc
	w.localePref = pref
	if w.hasMenu {
		w.lastMenu.Locale = loc
	}
	w.mu.Unlock()
}

func (w *windows) setThemePref(pref string) {
	w.mu.Lock()
	w.themePref = normalizeStoredTheme(pref)
	w.mu.Unlock()
}

func (w *windows) currentThemePref() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.themePref
}

func (w *windows) effectiveDark() bool {
	switch w.currentThemePref() {
	case "dark":
		return true
	case "light":
		return false
	default:
		return w.app != nil && w.app.Env != nil && w.app.Env.IsDarkMode()
	}
}

func (w *windows) takeLaunchDismissed() bool {
	w.mu.Lock()
	dismissed := w.launchDismissed
	w.launchDismissed = false
	w.mu.Unlock()
	return dismissed
}

func (w *windows) activeAppOriginForWindow(win application.Window) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.card.matchesWindow(win) || w.oneTime.html != "" {
		return ""
	}
	if w.mode == modeWeb {
		return webOriginOf(w.webURL)
	}
	return webOriginOf(w.base)
}

func (w *windows) updateWindowTitle(title string) {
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
		for _, win := range w.app.Window.GetAll() {
			win.SetTitle(title)
		}
	})
}

// serving sets ModeLocal's loopback endpoint and opens the first window.
func (w *windows) serving(base string, ticket func() string, runs func(context.Context) (int, error)) {
	w.prepareLocalReady(base, ticket, runs, false)()
}

func (w *windows) firstWindow() {
	w.firstWindowWithEnsure(true)
}

func (w *windows) firstWindowWithEnsure(ensureWindow bool) {
	w.mu.Lock()
	ok := w.mode == modeLocal && !w.card.active && w.base != ""
	title := w.windowTitle
	w.mu.Unlock()
	if !ok {
		return
	}
	w.applyOnMain(windowContentSpec{
		title:        title,
		pageURL:      w.pageURL,
		ensureWindow: ensureWindow,
	})
}

func (w *windows) open(app.OpenWindow) error {
	if !w.ready() {
		return nil
	}
	w.post(w.openOnMain)
	return nil
}

func (w *windows) openOnMain() {
	if !w.ready() {
		return
	}
	for _, win := range w.app.Window.GetAll() {
		if !win.IsVisible() {
			win.Show()
			win.Focus()
			return
		}
	}
	if win := w.newWindow(); win != nil {
		win.Focus()
	}
}

func (w *windows) front() application.Window {
	if !w.ready() {
		return nil
	}
	var win application.Window
	application.InvokeSync(func() { win = w.frontOnMain() })
	return win
}

func (w *windows) frontOnMain() application.Window {
	if !w.ready() {
		return nil
	}
	all := w.app.Window.GetAll()
	if len(all) == 0 {
		win := w.newWindow()
		if win != nil {
			win.Focus()
		}
		return win
	}
	for _, win := range all {
		win.Show()
	}
	all[0].Focus()
	return all[0]
}

func (w *windows) reload() {
	if !w.ready() {
		return
	}
	w.post(w.reloadOnMain)
}

func (w *windows) reloadOnMain() {
	if !w.ready() {
		return
	}
	w.mu.Lock()
	inWeb := w.mode == modeWeb
	card := w.card
	w.mu.Unlock()
	if card.active {
		if card.mode == cardModeError && w.ctrl != nil {
			go w.ctrl.retryCurrentWebURL()
		} else if card.mode == cardModeAuth && w.ctrl != nil {
			go w.ctrl.cancelAuthAndReload()
		}
		return
	}
	had := len(w.app.Window.GetAll()) > 0
	if inWeb {
		if !had {
			w.mu.Lock()
			w.pendingHardReload = true
			w.mu.Unlock()
			w.newWindow()
			return
		}
		if win := w.frontOnMain(); win != nil {
			win.ExecJS(hardReloadScript)
		}
		return
	}
	if win := w.frontOnMain(); win != nil && had {
		if u := w.pageURL(); u != "" {
			w.navigateWindowURL(win, u)
		}
	}
}

func (w *windows) ready() bool {
	if w.quitting() {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.mode == modeWeb {
		return w.webReady
	}
	return w.base != "" || w.card.active
}

func (w *windows) localServing() bool {
	if w.quitting() {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.mode != modeWeb && w.base != ""
}

func (w *windows) pageURL() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.quitting() {
		return ""
	}
	if w.mode == modeWeb {
		if w.card.active && !w.card.single {
			return ""
		}
		return w.webURL
	}
	if w.base == "" {
		return ""
	}
	return w.base + "/api/launch?" + url.Values{local.TicketParam: {w.ticket()}}.Encode()
}

func (w *windows) newWindow() application.Window {
	w.mu.Lock()
	card := w.card
	title := w.windowTitle
	w.mu.Unlock()
	if card.active {
		if card.single && card.target != nil {
			card.target.Show()
			card.target.Focus()
			return card.target
		}
		if card.url == "" {
			return nil
		}
		win := w.createWindow(title, card.url)
		if card.single {
			w.mu.Lock()
			if w.card.active && w.card.single && w.card.target == nil {
				w.card.target = win
			}
			w.mu.Unlock()
		}
		return win
	}
	u := w.pageURL()
	if u == "" {
		return nil
	}
	return w.createWindow(title, u)
}

func (w *windows) createWindow(title, u string) application.Window {
	frameToken := newCardNonce()
	dark := w.effectiveDark()
	opts := w.buildWindowOptions(runtime.GOOS, dark, title, u)
	win := w.app.Window.NewWithOptions(opts)
	w.registerFrameToken(win, frameToken)
	if runtime.GOOS == "windows" && u != "" {
		w.setPendingInitialURL(win, u)
	}
	w.setWindowNavGuardCleanup(win, installLoginNavigationGuard(win, func(method, rawURL string, isMain bool) bool {
		return w.interceptLoginNavigation(win, method, rawURL, isMain)
	}))
	w.mu.Lock()
	first := !w.framed
	w.framed = true
	w.mu.Unlock()
	if first {
		save := rememberFrame(win)
		w.mu.Lock()
		w.saveFrame = save
		w.mu.Unlock()
	}
	w.registerNavigationHook(win)
	w.registerFrameHooks(win)
	win.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		w.handleWindowClosing(win, first, len(w.app.Window.GetAll()), e.Cancel, func() { win.Hide() })
	})
	return win
}

func (w *windows) handleWindowClosing(win application.Window, first bool, openCount int, cancelClose func(), hideWin func()) {
	var cancelAuthNonce string
	w.mu.Lock()
	inWeb := w.mode == modeWeb
	save := w.saveFrame
	if openCount <= 1 && w.card.active && w.card.mode == cardModeLaunch {
		w.launchDismissed = true
	}
	if inWeb && w.card.active && w.card.single && win != nil && w.card.target == win {
		if openCount > 1 {
			cancelAuthNonce = w.card.nonce
			w.card = cardRenderState{}
		} else {
			w.card.target = nil
		}
	}
	w.mu.Unlock()
	if cancelAuthNonce != "" && w.ctrl != nil {
		go w.ctrl.cancelAuthOnWindowClose(cancelAuthNonce)
	}
	if inWeb {
		w.deleteFrameToken(win)
		if first && save != nil {
			save()
		}
		if first || openCount <= 1 {
			w.mu.Lock()
			w.framed = false
			w.saveFrame = nil
			w.mu.Unlock()
		}
		return
	}
	if openCount == 1 {
		cancelClose()
		hideWin()
		return
	}
	w.deleteFrameToken(win)
	if first {
		w.mu.Lock()
		w.saveFrame = nil
		w.mu.Unlock()
	}
}
