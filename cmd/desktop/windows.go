//go:build darwin || linux || windows

package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/mochyai/mochy/internal/host/app"
	"github.com/mochyai/mochy/internal/hostui"
	hostuiwails "github.com/mochyai/mochy/internal/hostui/wails"
	"github.com/mochyai/mochy/internal/identity/local"
)

// windows is the window layer of a windowed launch: the page in webview
// windows on the server's own loopback origin, the menus, and quitting
// through a drain. Closing the last window hides it; the process and its
// runs go on until the user quits, and while runs go on the system is kept
// from napping and sleeping.
type windows struct {
	app *application.App
	// ctx ends when the server drains; stop starts that drain, and quit
	// ends the windows once it is done.
	ctx     context.Context
	stop    context.CancelFunc
	drained atomic.Bool
	// asking is set while the person is asked whether to quit.
	asking atomic.Bool
	// sessionGrace holds any OS-bounded drain grace recorded on session end.
	sessionGrace atomic.Int64
	// ui is what the server does on this screen for the page: links,
	// downloads, notifications and files the web view cannot handle
	// itself.
	ui hostui.UI
	// logFile is where a failed launch points the person.
	logFile string
	awake   awake
	// started closes once the application runs, when dialogs can show;
	// ended closes once it stopped; stopped closes once the server did.
	started, ended, stopped chan struct{}
	// postMain runs work on the main thread; when nil it defaults to
	// application.InvokeAsync.
	postMain func(func())
	hideOnce sync.Once

	mu     sync.Mutex
	base   string        // the page's origin, empty until the server listens
	ticket func() string // a fresh single-use page ticket
	// runs counts the person's runs that have not ended.
	runs func(context.Context) (int, error)
	// framed is set once a window carries the remembered frame; saveFrame
	// flushes its geometry before drain hides all windows.
	framed    bool
	saveFrame func()
}

func newWindows(ctx context.Context, stop context.CancelFunc, stateDir, logFile string) *windows {
	w := &windows{ctx: ctx, stop: stop, logFile: logFile,
		started: make(chan struct{}), ended: make(chan struct{}), stopped: make(chan struct{})}
	opts := application.Options{
		Name: "Mochy",
		// The server drains on its own signal handler first.
		DisableDefaultSignalHandler: true,
		ShouldQuit:                  w.shouldQuit,
	}
	configureAppOptions(&opts, stateDir)
	w.app = application.New(opts)
	w.ui = hostuiwails.New(w.app, downloadsDir(), w.front, slog.Default())
	w.app.Menu.Set(w.menu())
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

// downloadsDir is the user's Downloads folder resolved via Wails (honouring
// Windows FOLDERID_Downloads and Linux XDG_DOWNLOAD_DIR / user-dirs.dirs),
// falling back to ~/Downloads when the configured directory is absent.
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

// run runs the windows on the calling goroutine, which must be the main
// one, until quit.
func (w *windows) run() error {
	defer close(w.ended)
	return w.app.Run()
}

// over is whether the windows stopped.
func (w *windows) over() bool {
	select {
	case <-w.ended:
		return true
	default:
		return false
	}
}

// serving has the main thread add the tray and open the first window once
// the page is served, and starts keeping the system awake while runs go
// on. It does not wait for the main thread: a quit for the end of the
// session holds it until the server stopped, which is after serving
// returned.
func (w *windows) serving(base string, ticket func() string, runs func(context.Context) (int, error)) {
	w.mu.Lock()
	w.base, w.ticket, w.runs = base, ticket, runs
	w.mu.Unlock()
	w.post(w.firstWindow)
	go w.keepAwake()
}

// firstWindow adds the tray and opens the first window, unless a quit
// started while it waited for the main thread.
func (w *windows) firstWindow() {
	if !w.ready() {
		return
	}
	w.tray()
	w.newWindow()
}

// open serves a second launch: it asks the main thread to show a hidden
// window or open another, serialized with drain so a hide-vs-open race
// cannot bring a window back after quitting started. Before the server
// listens, or once a quit has started, it acknowledges without opening.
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
	w.newWindow()
}

// front shows the windows and focuses the first, opening one when there
// is none, and returns it; nil before the server listens or once a quit
// has started.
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
		return w.newWindow()
	}
	for _, win := range all {
		win.Show()
	}
	all[0].Focus()
	return all[0]
}

// reload brings a window back to the page with a fresh ticket: the way
// back when a navigation the page did not catch took it elsewhere.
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
	had := len(w.app.Window.GetAll()) > 0
	if win := w.frontOnMain(); win != nil && had {
		if u := w.pageURL(); u != "" {
			win.SetURL(u)
		}
	}
}

// ready reports, without minting a ticket, whether a window may show the
// page: the server listens and no quit has started, so a draining process
// does not bring its windows back.
func (w *windows) ready() bool {
	if w.quitting() {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.base != ""
}

// pageURL is the launch route with a fresh ticket, empty before the server
// listens or once a quit has started. Routing through /api/launch bypasses
// any installed service worker's SPA fallback so Grant always refreshes the
// launch cookie across restarts.
func (w *windows) pageURL() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.base == "" || w.quitting() {
		return ""
	}
	return w.base + "/api/launch?" + url.Values{local.TicketParam: {w.ticket()}}.Encode()
}

// newWindow opens a window on the page. Closing it hides it while it is the
// last one, so the page keeps its state for the next show. The first one
// comes back where it was last left.
func (w *windows) newWindow() application.Window {
	u := w.pageURL()
	if u == "" {
		return nil
	}
	win := w.app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title: "Mochy", Width: 1200, Height: 800, URL: u,
		UseApplicationMenu: true,
	})
	w.mu.Lock()
	first := !w.framed
	w.framed = true
	w.mu.Unlock()
	if first {
		// Register frame saving before the hide-on-last-close hook, which
		// cancels WindowClosing and stops subsequent hooks from running.
		save := rememberFrame(win)
		w.mu.Lock()
		w.saveFrame = save
		w.mu.Unlock()
	}
	win.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		if len(w.app.Window.GetAll()) == 1 {
			e.Cancel()
			win.Hide()
			return
		}
		if first {
			w.mu.Lock()
			w.saveFrame = nil
			w.mu.Unlock()
		}
	})
	return win
}
