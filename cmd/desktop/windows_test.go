//go:build darwin || linux || windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/mochyai/mochy/internal/host/app"
	"github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/host/hostui"
	"github.com/mochyai/mochy/internal/host/signal"
)

// quitting is the windows of a served page once a quit has started: the
// server listens, and its drain has begun.
func quitting(t *testing.T) *windows {
	t.Helper()
	ctx, stop := context.WithCancel(t.Context())
	w := &windows{ctx: ctx, stop: stop, base: "http://127.0.0.1:1",
		started: make(chan struct{}), ended: make(chan struct{}),
		ticket: func() string { t.Error("minted a page ticket"); return "" }}
	if !w.ready() {
		t.Fatal("ready() = false while the server listens")
	}
	stop()
	return w
}

// Once a quit has started the ways back to a window, a reopen, a second
// launch, the tray, New Window, Reload, Open in Browser and a notification,
// show and open nothing and mint no ticket: the draining process does not
// bring back windows or browser tabs it is about to end.
func TestWindowsStayHiddenOnceQuitStarted(t *testing.T) {
	w := quitting(t)
	if w.ready() {
		t.Fatal("ready() = true after the quit started")
	}
	if u := w.pageURL(); u != "" {
		t.Fatalf("pageURL() = %q after the quit started, want empty", u)
	}
	w.firstWindow() // with no application, opening anything would panic
	w.reload()
	if win := w.front(); win != nil {
		t.Fatalf("front() = %v, want nil", win)
	}
	if err := w.open(app.OpenWindow{}); err != nil {
		t.Fatalf("open: %v", err)
	}
}

// A signal-initiated drain marks the window layer quitting synchronously via
// drain, turning ready and pageURL false, scheduling window hiding on the
// main thread once, and suppressing the modal failure dialog even if drain overruns.
func TestSignalDrainMarksWindowsQuitting(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	var posted []func()
	w := &windows{
		ctx:      ctx,
		stop:     stop,
		base:     "http://127.0.0.1:1",
		started:  make(chan struct{}),
		ended:    make(chan struct{}),
		postMain: func(fn func()) { posted = append(posted, fn) },
		ticket:   func() string { t.Error("minted a page ticket during signal drain"); return "" },
	}
	w.drain()
	w.drain()
	if w.ready() {
		t.Fatal("ready() = true during signal drain")
	}
	if u := w.pageURL(); u != "" {
		t.Fatalf("pageURL() = %q during signal drain, want empty", u)
	}
	if len(posted) != 1 {
		t.Fatalf("posted %d main-thread callbacks, want 1 hideAll", len(posted))
	}
	posted[0]()
	showDialog, exitErr := w.stopOutcome(domain.StopDeadline, fmt.Errorf("host: release past the drain deadline: %w", context.DeadlineExceeded))
	if showDialog || exitErr != nil {
		t.Fatalf("stopOutcome(StopDeadline) = (%v, %v), want (false, nil)", showDialog, exitErr)
	}
}

// A second-launch open or tray reload that passed ready() off the main thread
// before drain() ran cannot show, reload, or create a window after drain()
// stopped and hid windows, because both dispatch onto the main thread and
// re-check ready.
func TestDrainSerializesHideOpenAndReload(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	var queued []func()
	w := &windows{
		ctx:      ctx,
		stop:     stop,
		base:     "http://127.0.0.1:1",
		started:  make(chan struct{}),
		ended:    make(chan struct{}),
		postMain: func(fn func()) { queued = append(queued, fn) },
		ticket:   func() string { t.Error("minted a page ticket after drain"); return "" },
	}
	// Simulate control.sock / tray menu goroutines passing ready() right before drain().
	if err := w.open(app.OpenWindow{}); err != nil {
		t.Fatalf("open: %v", err)
	}
	w.reload()
	if len(queued) != 2 {
		t.Fatalf("queued = %d, want 2 (open and reload)", len(queued))
	}
	// Drain before the queued callbacks execute on the main thread.
	w.drain()
	if w.ready() {
		t.Fatal("ready() = true after drain()")
	}
	if len(queued) != 3 {
		t.Fatalf("queued = %d after drain, want 3 (open, reload, hideAll)", len(queued))
	}
	// Running the queued main-thread callbacks must observe !ready() and do
	// nothing (with w.app == nil, touching any window would panic).
	for _, fn := range queued {
		fn()
	}
}

// Serving returns without waiting for the main thread: a quit for the end
// of the session holds the main thread until the server has stopped, and
// the server stops only once serving returned.
func TestServingDoesNotWaitForMainThread(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	// A main thread that never drains its posted work (for example, one
	// blocked in shouldQuit waiting for the server to stop).
	var posted []func()
	w := &windows{
		ctx:      ctx,
		stop:     stop,
		postMain: func(fn func()) { posted = append(posted, fn) },
	}
	done := make(chan struct{})
	go func() {
		w.serving("http://127.0.0.1:1", func() string { return "" },
			func(context.Context) (int, error) { return 0, nil })
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("serving waited for the main thread")
	}
	if len(posted) != 1 {
		t.Fatalf("posted %d main-thread callbacks, want 1 firstWindow", len(posted))
	}
	// If a quit starts before the main thread runs firstWindow, running it
	// later must observe !ready() and touch no windows (w.app == nil would panic).
	stop()
	posted[0]()
}

// Unexpected server stops show the failure dialog and exit non-zero. Requested
// stops (quit, session end, signal, or windows ending) never block on a modal
// dialog: clean drains, overrun drain deadlines, and cleanly interrupted boots
// exit 0, while real teardown/storage errors preserve a non-zero exit status.
func TestStopOutcomeDistinguishesDeadlineAndTeardownErrors(t *testing.T) {
	retireErr := errors.New("retire failed")
	deadlineErr := fmt.Errorf("host: release past the drain deadline: %w", context.DeadlineExceeded)
	serving := func() *windows {
		return &windows{ctx: t.Context(), ended: make(chan struct{})}
	}
	over := func() *windows {
		w := serving()
		close(w.ended)
		return w
	}

	for _, tc := range []struct {
		name       string
		w          *windows
		stopReason domain.StopReason
		err        error
		wantDialog bool
		wantExit   bool
	}{
		{"unexpected stop past deadline", serving(), domain.StopDeadline, signal.ErrPastDeadline, true, true},
		{"unexpected boot failure", serving(), "", errors.New("listen failed"), true, true},
		{"clean stop", serving(), domain.StopDrained, nil, false, false},
		{"quit clean drain", quitting(t), domain.StopDrained, nil, false, false},
		{"quit overrun ErrPastDeadline", quitting(t), domain.StopDeadline, signal.ErrPastDeadline, false, false},
		{"quit overrun context deadline", quitting(t), domain.StopDeadline, deadlineErr, false, false},
		{"quit overrun multiple deadline errors", quitting(t), domain.StopDeadline, errors.Join(signal.ErrPastDeadline, deadlineErr), false, false},
		{"quit overrun deadline joined with teardown error", quitting(t), domain.StopDeadline, errors.Join(signal.ErrPastDeadline, retireErr), false, true},
		{"quit overrun wrapped deadline joined with teardown error", quitting(t), domain.StopDeadline, errors.Join(deadlineErr, retireErr), false, true},
		{"quit overrun deadline with teardown error only", quitting(t), domain.StopDeadline, retireErr, false, true},
		{"quit clean boot interrupt", quitting(t), "", app.ErrBootInterrupted, false, false},
		{"quit boot interrupt with context canceled", quitting(t), "", fmt.Errorf("%w: %w", app.ErrBootInterrupted, context.Canceled), false, false},
		{"quit boot interrupt with close error", quitting(t), "", errors.Join(app.ErrBootInterrupted, retireErr), false, true},
		{"quit boot interrupt with canceled and close error", quitting(t), "", errors.Join(fmt.Errorf("%w: %w", app.ErrBootInterrupted, context.Canceled), retireErr), false, true},
		{"quit real teardown error", quitting(t), domain.StopDrained, retireErr, false, true},
		{"windows ended overrun deadline", over(), domain.StopDeadline, signal.ErrPastDeadline, false, false},
		{"windows ended real teardown error", over(), domain.StopDrained, retireErr, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dialog, exitErr := tc.w.stopOutcome(tc.stopReason, tc.err)
			if dialog != tc.wantDialog || (exitErr != nil) != tc.wantExit {
				t.Fatalf("stopOutcome(%q, %v) = (dialog=%v, exitErr=%v), want (dialog=%v, exit=%v)",
					tc.stopReason, tc.err, dialog, exitErr, tc.wantDialog, tc.wantExit)
			}
		})
	}

	var buf bytes.Buffer
	prev := stderr
	stderr = &buf
	t.Cleanup(func() { stderr = prev })
	if got := exitCode(nil); got != 0 {
		t.Fatalf("exitCode(nil) = %d, want 0", got)
	}
	if got := exitCode(app.ErrHandedOff); got != 0 {
		t.Fatalf("exitCode(ErrHandedOff) = %d, want 0", got)
	}
	if got := exitCode(retireErr); got != 1 || buf.Len() != 0 {
		t.Fatalf("exitCode(retireErr) = %d output=%q, want 1 and no stderr output", got, buf.String())
	}
}

func TestDrainGraceExposedThroughShell(t *testing.T) {
	w := &windows{}
	sh := w.shell()
	if got := sh.drainGrace(); got != 0 {
		t.Fatalf("initial drainGrace() = %v, want 0", got)
	}
	w.sessionGrace.Store(int64(3 * time.Second))
	if got := sh.drainGrace(); got != 3*time.Second {
		t.Fatalf("drainGrace() = %v, want 3s", got)
	}
}

func TestWindowClosingDestroysInWebModeAndHidesInLocalMode(t *testing.T) {
	t.Parallel()

	t.Run("web mode closes last window, saves frame, and resets framed state", func(t *testing.T) {
		saved := 0
		cancelled := false
		hidden := false
		w := &windows{
			ctx:       t.Context(),
			mode:      modeWeb,
			webReady:  true,
			webURL:    "https://mochy.example.com",
			framed:    true,
			saveFrame: func() { saved++ },
		}
		w.handleWindowClosing(nil, true, 1, func() { cancelled = true }, func() { hidden = true })
		if cancelled || hidden {
			t.Fatalf("ModeWeb must not cancel close or hide window (cancelled=%v hidden=%v)", cancelled, hidden)
		}
		if saved != 1 {
			t.Fatalf("saveFrame called %d times, want 1", saved)
		}
		if w.framed || w.saveFrame != nil {
			t.Fatalf("expected framed=false and saveFrame=nil after ModeWeb close, got framed=%v saveFrame!=nil=%v", w.framed, w.saveFrame != nil)
		}
	})

	t.Run("local mode hides last window and preserves framed state", func(t *testing.T) {
		saved := 0
		cancelled := false
		hidden := false
		w := &windows{
			ctx:       t.Context(),
			mode:      modeLocal,
			base:      "http://127.0.0.1:1",
			framed:    true,
			saveFrame: func() { saved++ },
		}
		w.handleWindowClosing(nil, true, 1, func() { cancelled = true }, func() { hidden = true })
		if !cancelled || !hidden {
			t.Fatalf("ModeLocal last window must cancel close and hide (cancelled=%v hidden=%v)", cancelled, hidden)
		}
		if saved != 0 {
			t.Fatalf("saveFrame called %d times, want 0", saved)
		}
		if !w.framed || w.saveFrame == nil {
			t.Fatal("ModeLocal hide-on-last-close must keep framed and saveFrame intact")
		}
	})

	t.Run("web mode resets framed when closing last non-first window after mode switch", func(t *testing.T) {
		w := &windows{
			ctx:       t.Context(),
			mode:      modeLocal,
			base:      "http://127.0.0.1:1",
			framed:    true,
			saveFrame: func() {},
		}
		// Win1 (first=true) closes while Win2 is still open in ModeLocal.
		w.handleWindowClosing(nil, true, 2, func() { t.Error("unexpected cancel") }, func() { t.Error("unexpected hide") })
		if !w.framed || w.saveFrame != nil {
			t.Fatalf("after closing first of two local windows: framed=%v saveFrame!=nil=%v", w.framed, w.saveFrame != nil)
		}
		// Switch to ModeWeb and close Win2 (first=false, openCount=1): framed must reset.
		w.mode = modeWeb
		w.handleWindowClosing(nil, false, 1, func() { t.Error("unexpected cancel") }, func() { t.Error("unexpected hide") })
		if w.framed || w.saveFrame != nil {
			t.Fatalf("after closing last web window: framed=%v saveFrame!=nil=%v, want false/nil", w.framed, w.saveFrame != nil)
		}
	})
}

func TestWebModeReadyAndBrowserURL(t *testing.T) {
	t.Parallel()
	ctx, stop := context.WithCancel(t.Context())
	w := &windows{
		ctx:      ctx,
		stop:     stop,
		mode:     modeWeb,
		webReady: true,
		webURL:   "https://mochy.example.com",
		postMain: func(func()) {},
	}
	if !w.ready() {
		t.Fatal("ready() = false in ModeWeb")
	}
	if got := w.pageURL(); got != "https://mochy.example.com" {
		t.Fatalf("pageURL() = %q, want server URL", got)
	}
	if got := w.browserURL(); got != "https://mochy.example.com" {
		t.Fatalf("browserURL() = %q, want server URL", got)
	}
	// ensureWebWindow and execOnWebWindows leave w.webURL / pageURL() unchanged.
	w.ensureWebWindow("Mochy")
	w.execOnWebWindows("void 0;")
	if got := w.pageURL(); got != "https://mochy.example.com" {
		t.Fatalf("pageURL() mutated: got %q", got)
	}
	// Reload on edit or setup card is a no-op (never panics or clobbers card).
	w.card = cardRenderState{active: true, mode: cardModeEdit, url: hostPageURL("edit")}
	w.reloadOnMain()
	w.card = cardRenderState{active: true, mode: cardModeSetup, url: hostPageURL("setup")}
	w.reloadOnMain()

	stop()
	if w.ready() || w.pageURL() != "" || w.browserURL() != "" {
		t.Fatal("after stop(), ModeWeb ready/pageURL/browserURL must all be inactive")
	}
}

func TestPendingHardReloadFromZeroWindows(t *testing.T) {
	t.Parallel()
	w := &windows{
		ctx:               t.Context(),
		mode:              modeWeb,
		webReady:          true,
		webURL:            "https://mochy.example.com",
		pendingHardReload: true,
	}
	first := w.navigationScripts(nil)
	if len(first) != 2 || first[1] != hardReloadScript {
		t.Fatalf("first navigationScripts len=%d, want [bridge, hardReloadScript]", len(first))
	}
	if w.pendingHardReload {
		t.Fatal("pendingHardReload must be consumed after first navigation finish")
	}
	second := w.navigationScripts(nil)
	if len(second) != 1 {
		t.Fatalf("second navigationScripts len=%d, want [bridge] only", len(second))
	}
}

func TestPageURLMintsDistinctTicketsPerCall(t *testing.T) {
	t.Parallel()
	var n int
	w := &windows{
		ctx:  t.Context(),
		mode: modeLocal,
		base: "http://127.0.0.1:24567",
		ticket: func() string {
			n++
			return fmt.Sprintf("tk-%d", n)
		},
	}
	seen := map[string]bool{}
	for range 3 {
		u := w.pageURL()
		if seen[u] {
			t.Fatalf("duplicate launch ticket URL %q", u)
		}
		seen[u] = true
	}
	if n != 3 {
		t.Fatalf("minted %d tickets, want 3", n)
	}
}

type fakeAppWindow struct {
	application.Window
	id         uint
	title      string
	url        string
	html       string
	scripts    []string
	shown      int
	focused    int
	minimised  int
	toggledMax int
	closed     int
	maximised  bool
	fullscreen bool
	messages   []string
	bg         application.RGBA
}

func (f *fakeAppWindow) ID() uint                                 { return f.id }
func (f *fakeAppWindow) IsMaximised() bool                        { return f.maximised }
func (f *fakeAppWindow) IsFullscreen() bool                       { return f.fullscreen }
func (f *fakeAppWindow) SetTitle(title string) application.Window { f.title = title; return f }
func (f *fakeAppWindow) SetURL(u string) application.Window       { f.url = u; return f }
func (f *fakeAppWindow) SetHTML(html string) application.Window   { f.html = html; return f }
func (f *fakeAppWindow) ExecJS(js string)                         { f.scripts = append(f.scripts, js) }
func (f *fakeAppWindow) Show() application.Window                 { f.shown++; return f }
func (f *fakeAppWindow) Focus()                                   { f.focused++ }
func (f *fakeAppWindow) Minimise() application.Window             { f.minimised++; return f }
func (f *fakeAppWindow) ToggleMaximise()                          { f.toggledMax++ }
func (f *fakeAppWindow) Close()                                   { f.closed++ }
func (f *fakeAppWindow) HandleMessage(msg string)                 { f.messages = append(f.messages, msg) }
func (f *fakeAppWindow) SetBackgroundColour(c application.RGBA) application.Window {
	f.bg = c
	return f
}

func TestEnterLocalPendingResetsWebAndAllowsEditCardDuringBoot(t *testing.T) {
	t.Parallel()
	w := &windows{
		ctx:      t.Context(),
		mode:     modeWeb,
		webReady: true,
		webURL:   "https://mochy.example.com",
		postMain: func(func()) {},
	}

	w.enterLocalPending("Mochy · 本地独立")
	if w.mode != modeLocal || w.webURL != "" || w.browserURL() != "" || w.localServing() || w.ready() {
		t.Fatalf("enterLocalPending state = (mode=%q webURL=%q browserURL=%q localServing=%v ready=%v)",
			w.mode, w.webURL, w.browserURL(), w.localServing(), w.ready())
	}

	// Opening edit card before local server finishes booting makes ready()==true
	// and renders the edit card via its host-page URL instead of SetHTML.
	w.showCardOverlay(cardModeEdit, "<form>edit</form>", "nonce-1", "Mochy · 本地独立", false, nil)
	if !w.ready() || w.localServing() {
		t.Fatalf("during local boot edit card: ready=%v localServing=%v, want true/false", w.ready(), w.localServing())
	}
	cardURL := w.card.url
	if !strings.Contains(cardURL, hostPagePathPrefix) {
		t.Fatalf("edit card URL = %q, want host page URL", cardURL)
	}
	var created *fakeAppWindow
	w.applyWindowSpecTo(nil, func(title, u string) application.Window {
		created = &fakeAppWindow{title: title, url: u}
		return created
	}, windowContentSpec{
		title:        "Mochy · 本地独立",
		pageURL:      func() string { return cardURL },
		ensureWindow: true,
	})
	if created == nil || created.url != cardURL || created.focused != 1 {
		t.Fatalf("edit card during local boot not rendered: %+v", created)
	}
}

func TestMultiWindowSingleTargetAuthCardScoping(t *testing.T) {
	t.Parallel()
	const webURL = "https://mochy.example.com"
	ui := &fakeHostUI{access: hostui.AccessGranted}
	w := &windows{
		ctx:      t.Context(),
		mode:     modeWeb,
		webReady: true,
		webURL:   webURL,
		ui:       ui,
		postMain: func(func()) {},
	}
	win0 := &fakeAppWindow{}
	win1 := &fakeAppWindow{}
	all := []application.Window{win0, win1}

	// Showing a single-target auth card on win1 navigates ONLY win1 to its host page URL.
	w.showCardOverlay(cardModeAuth, "<main>auth</main>", "nonce-auth", "Mochy", true, win1)
	authCardURL := w.card.url
	w.applyWindowSpecTo(all, nil, windowContentSpec{
		title:        "Mochy",
		pageURL:      func() string { return authCardURL },
		singleTarget: true,
		target:       win1,
		ensureWindow: true,
		bindCardWin:  true,
	})
	if win0.url != "" || win0.shown != 0 || win0.focused != 0 {
		t.Fatalf("win0 must remain untouched by single-target auth card: %+v", win0)
	}
	if win1.url != authCardURL || win1.shown != 1 || win1.focused != 1 {
		t.Fatalf("win1 did not render auth card URL: %+v", win1)
	}
	if got := w.pageURL(); got != webURL {
		t.Fatalf("pageURL() during single-target auth card = %q, want %q", got, webURL)
	}

	// navigationScripts(win0) still injects [bridge], while navigationScripts(win1) is nil.
	if scripts := w.navigationScripts(win0); len(scripts) != 1 || !strings.Contains(scripts[0], "mochy:host-open") {
		t.Fatalf("navigationScripts(win0) = %v, want [bridge]", scripts)
	}
	if scripts := w.navigationScripts(win1); len(scripts) != 0 {
		t.Fatalf("navigationScripts(win1) = %v, want nil while showing auth card", scripts)
	}

	// win1 (showing auth card) blocks web bridge messages while win0 stays unblocked.
	openMsg, err := json.Marshal(bridgeMessage{Type: bridgeMsgOpen, URL: "https://docs.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	w.handleRawMessage(win1, string(openMsg), &application.OriginInfo{Origin: webURL, IsMainFrame: true})
	w.handleRawMessage(win0, string(openMsg), &application.OriginInfo{Origin: webURL, IsMainFrame: true})
	ui.mu.Lock()
	opened := append([]string(nil), ui.opened...)
	ui.mu.Unlock()
	if len(opened) != 1 || opened[0] != "https://docs.example.com" {
		t.Fatalf("expected only win0 raw bridge message handled during win1 auth card: opened=%v", opened)
	}

	// Completing auth (one-time POST form URL and fallback URL) targets ONLY win1,
	// and beforeNavigate runs immediately before SetURL on the concrete window.
	completeURL := w.registerOneTimePage("<form id='auth-complete-form'></form>")
	w.applyWindowSpecTo(all, nil, windowContentSpec{
		title:        "Mochy",
		pageURL:      func() string { return completeURL },
		singleTarget: true,
		target:       win1,
		ensureWindow: true,
	})
	if win0.url != "" || win1.url != completeURL {
		t.Fatalf("openAuthCompletePost disturbed win0 or missed win1: win0=%q win1=%q", win0.url, win1.url)
	}
	var beforeNavWin application.Window
	var urlAtBeforeNav string
	w.applyWindowSpecTo(all, nil, windowContentSpec{
		title:        "Mochy",
		pageURL:      func() string { return webURL + "/api/auth/login" },
		singleTarget: true,
		target:       win1,
		ensureWindow: true,
		beforeNavigate: func(target application.Window) {
			beforeNavWin = target
			urlAtBeforeNav = target.(*fakeAppWindow).url
		},
	})
	if win0.url != "" || win1.url != webURL+"/api/auth/login" {
		t.Fatalf("openAuthResultURL disturbed win0 or missed win1: win0=%q win1=%q", win0.url, win1.url)
	}
	if beforeNavWin != win1 || urlAtBeforeNav != completeURL {
		t.Fatalf("beforeNavigate ran on %v with url %q, want win1 before SetURL (%q)", beforeNavWin, urlAtBeforeNav, completeURL)
	}

	// Closing win1 while win0 is still open (openCount==2) clears w.card.
	w.showCardOverlay(cardModeAuth, "<main>auth</main>", "nonce-close", "Mochy", true, win1)
	w.handleWindowClosing(win1, false, 2, func() {}, func() {})
	w.mu.Lock()
	cardAfterClose := w.card
	w.mu.Unlock()
	if cardAfterClose.active {
		t.Fatalf("closing auth target window with openCount==2 left w.card active: %+v", cardAfterClose)
	}
}

func TestBuildWindowOptionsPerOS(t *testing.T) {
	t.Parallel()
	w := &windows{ctx: t.Context()}

	macLight := w.buildWindowOptions("darwin", false, "Mochy", "https://mochy.example.com")
	if !macLight.UseApplicationMenu || macLight.Frameless {
		t.Fatalf("darwin opts: UseApplicationMenu=%v Frameless=%v, want true/false", macLight.UseApplicationMenu, macLight.Frameless)
	}
	if macLight.JS != "" {
		t.Fatalf("darwin opts.JS = %q, want empty (frame script must be injected live on navigation)", macLight.JS)
	}
	if macLight.MinWidth != 420 || macLight.MinHeight != 520 {
		t.Fatalf("darwin min size = %dx%d, want 420x520", macLight.MinWidth, macLight.MinHeight)
	}
	if macLight.Mac.TitleBar != application.MacTitleBarHidden {
		t.Fatalf("darwin TitleBar = %+v, want MacTitleBarHidden", macLight.Mac.TitleBar)
	}
	if macLight.BackgroundColour != application.NewRGB(237, 237, 241) {
		t.Fatalf("darwin light bg = %+v, want (237,237,241)", macLight.BackgroundColour)
	}
	if len(macLight.KeyBindings) != 0 {
		t.Fatalf("darwin should not install non-darwin KeyBindings, got %d", len(macLight.KeyBindings))
	}

	for _, goos := range []string{"windows", "linux"} {
		opts := w.buildWindowOptions(goos, true, "", "https://mochy.example.com")
		if opts.UseApplicationMenu || !opts.Frameless {
			t.Fatalf("%s opts: UseApplicationMenu=%v Frameless=%v, want false/true", goos, opts.UseApplicationMenu, opts.Frameless)
		}
		if goos == "linux" && opts.JS != "" {
			t.Fatalf("linux opts.JS = %q, want empty", opts.JS)
		}
		if goos == "windows" {
			if !strings.Contains(opts.JS, "window.navigation") || !strings.Contains(opts.JS, "__mochyAllowLoginNav") || strings.Contains(opts.JS, "setTimeout") {
				t.Fatalf("windows opts.JS must be timer-free doc-start nav guard: %q", opts.JS)
			}
			if !strings.Contains(opts.JS, "__mochyDesktopLocale") || !strings.Contains(opts.JS, "https://mochy.example.com") {
				t.Fatalf("windows opts.JS must seed __mochyDesktopLocale for app origin before first paint: %q", opts.JS)
			}
			if !strings.Contains(opts.JS, "sessionStorage.getItem('mochy:desktop-locale')") {
				t.Fatalf("windows opts.JS must prefer sessionStorage locale across reloads: %q", opts.JS)
			}
			if !strings.Contains(windowFrameScriptFn, "sessionStorage.setItem('mochy:desktop-locale'") {
				t.Fatalf("window_chrome.js must mirror desktop locale into sessionStorage")
			}
			if opts.URL != "" || !strings.Contains(opts.HTML, "#0d0d0e") || !strings.HasSuffix(opts.JS, windowsNavGuardJS) {
				t.Fatalf("windows URL bootstrap opts = (URL=%q HTML=%q JS=%v)", opts.URL, opts.HTML, opts.JS != "")
			}
		}
		if opts.BackgroundColour != application.NewRGB(13, 13, 14) {
			t.Fatalf("%s dark bg = %+v, want (13,13,14)", goos, opts.BackgroundColour)
		}
		if !opts.Windows.DisableMenu || opts.Windows.DisableFramelessWindowDecorations {
			t.Fatalf("%s Windows opts = %+v, want DisableMenu=true DisableFramelessWindowDecorations=false", goos, opts.Windows)
		}
		for _, k := range []string{"cmdorctrl+n", "cmdorctrl+r", "f5", "cmdorctrl+q", "cmdorctrl+w"} {
			if opts.KeyBindings[k] == nil {
				t.Errorf("%s missing KeyBindings[%q]", goos, k)
			}
		}
	}
}

func TestHandleFrameActionAndNavigationInjection(t *testing.T) {
	t.Parallel()
	w := &windows{
		ctx:      t.Context(),
		mode:     modeWeb,
		webReady: true,
		webURL:   "https://mochy.example.com",
		postMain: func(fn func()) { fn() },
	}
	win := &fakeAppWindow{id: 42}
	const tok = "frame-token-42"
	w.registerFrameToken(win, tok)

	// Window control & background sync frame actions work even while on a card.
	w.card = cardRenderState{active: true, mode: cardModeEdit, nonce: "card-nonce"}
	send := func(a frameAction) {
		a.Type = frameActionMessageType
		a.Token = tok
		b, err := json.Marshal(a)
		if err != nil {
			t.Fatal(err)
		}
		w.handleRawMessage(win, string(b), &application.OriginInfo{Origin: "https://mochy.example.com", IsMainFrame: true})
	}
	send(frameAction{Action: "win-minimise"})
	send(frameAction{Action: "win-toggle-maximise"})
	send(frameAction{Action: "win-close"})
	send(frameAction{Action: "sync-bg", Dark: true})
	if win.minimised != 1 || win.toggledMax != 1 || win.closed != 1 || win.bg != application.NewRGB(13, 13, 14) {
		t.Fatalf("window control dispatch = (min=%d max=%d close=%d bg=%+v)", win.minimised, win.toggledMax, win.closed, win.bg)
	}

	// Navigation finish injects the live frame snapshot from lastMenu.
	w.syncMenus(menuSnapshot{
		Mode:            modeWeb,
		WebURL:          "https://mochy.example.com",
		ExecutorEnabled: true,
		Paired:          true,
		ExecState:       execStateConnected,
		CanOpenBrowser:  true,
	})
	win.scripts = nil
	w.card = cardRenderState{}
	w.onNavigationFinished(win)
	if len(win.scripts) == 0 || !strings.Contains(win.scripts[0], `"execState":"connected"`) {
		t.Fatalf("onNavigationFinished did not inject live snapshot: %v", win.scripts)
	}

	// Closing last window in ModeLocal hides without deleting frameToken or
	// invoking nav-guard cleanup; closing in ModeWeb deletes frameToken and runs cleanup.
	cleanupCalled := 0
	w.setWindowNavGuardCleanup(win, func() { cleanupCalled++ })
	w.mode = modeLocal
	w.handleWindowClosing(win, false, 1, func() {}, func() {})
	if w.windowFrameToken(win) != tok || cleanupCalled != 0 {
		t.Fatalf("local-mode hide-on-last-close must preserve frameToken and nav guard (tok=%q cleanup=%d)", w.windowFrameToken(win), cleanupCalled)
	}
	w.mode = modeWeb
	w.handleWindowClosing(win, false, 1, func() {}, func() {})
	if w.windowFrameToken(win) != "" || cleanupCalled != 1 {
		t.Fatalf("web-mode destroy must remove frameToken and invoke cleanup once (tok=%q cleanup=%d)", w.windowFrameToken(win), cleanupCalled)
	}
}

func TestWindowRuntimeReadySignaledOnceAcrossRawMessageAndNavigation(t *testing.T) {
	t.Parallel()
	w := &windows{
		ctx:      t.Context(),
		mode:     modeWeb,
		webReady: true,
		webURL:   "https://mochy.example.com",
		postMain: func(fn func()) { fn() },
	}

	// Case 1: A raw message arriving before onNavigationFinished (e.g. cold-start
	// mochy:auth-login while subresources are still loading) unlocks runtimeReady
	// immediately and subsequent navigation finish does not signal a second time.
	win1 := &fakeAppWindow{id: 7}
	w.registerFrameToken(win1, "frame-token-7")
	w.handleRawMessage(win1, `{"type":"mochy:auth-login"}`, &application.OriginInfo{Origin: "https://mochy.example.com", IsMainFrame: true})
	if len(win1.messages) != 1 || win1.messages[0] != "wails:runtime:ready" {
		t.Fatalf("raw message before navigation did not signal runtime ready: %v", win1.messages)
	}
	w.onNavigationFinished(win1)
	w.onNavigationFinished(win1)
	if len(win1.messages) != 1 {
		t.Fatalf("runtime ready signaled more than once across raw message + navigations: %v", win1.messages)
	}

	// Case 2: Without a prior raw message, onNavigationFinished signals runtime
	// ready once before injecting frame and bridge scripts.
	win2 := &fakeAppWindow{id: 8}
	w.registerFrameToken(win2, "frame-token-8")
	w.onNavigationFinished(win2)
	w.onNavigationFinished(win2)
	if len(win2.messages) != 1 || win2.messages[0] != "wails:runtime:ready" {
		t.Fatalf("onNavigationFinished runtime ready messages = %v, want single [wails:runtime:ready]", win2.messages)
	}
	if len(win2.scripts) < 2 {
		t.Fatalf("expected frame + bridge scripts injected after runtime ready, got %d", len(win2.scripts))
	}
}

func TestWindowsDeferredInitialURLBootstrap(t *testing.T) {
	t.Parallel()
	w := &windows{
		ctx:               t.Context(),
		mode:              modeWeb,
		webReady:          true,
		webURL:            "https://mochy.example.com",
		pendingHardReload: true,
		postMain:          func(fn func()) { fn() },
	}
	win := &fakeAppWindow{id: 51}
	w.registerFrameToken(win, "tok-51")
	w.setPendingInitialURL(win, "https://mochy.example.com")

	// Updating URL before bootstrap finishes updates pendingInitialURL without
	// calling win.SetURL prematurely (so WebView2 runs chromium.Init first).
	w.navigateWindowURL(win, "https://mochy.example.com/updated")
	if win.url != "" {
		t.Fatalf("navigateWindowURL called SetURL prematurely during bootstrap: %q", win.url)
	}

	// First onNavigationFinished consumes pendingInitialURL, navigates once,
	// and does NOT consume pendingHardReload or inject scripts into the blank bootstrap page.
	w.onNavigationFinished(win)
	if win.url != "https://mochy.example.com/updated" {
		t.Fatalf("bootstrap onNavigationFinished url = %q, want updated URL", win.url)
	}
	if len(win.scripts) != 0 {
		t.Fatalf("bootstrap onNavigationFinished must not inject scripts, got %d", len(win.scripts))
	}
	w.mu.Lock()
	stillPendingReload := w.pendingHardReload
	w.mu.Unlock()
	if !stillPendingReload {
		t.Fatal("bootstrap onNavigationFinished prematurely consumed pendingHardReload")
	}

	// Second onNavigationFinished (real page) injects scripts and consumes pendingHardReload.
	w.onNavigationFinished(win)
	if len(win.scripts) < 2 {
		t.Fatalf("real page onNavigationFinished injected %d scripts, want >= 2", len(win.scripts))
	}
	w.mu.Lock()
	stillPendingReload = w.pendingHardReload
	w.mu.Unlock()
	if stillPendingReload {
		t.Fatal("real page onNavigationFinished did not consume pendingHardReload")
	}
}

func TestOnNavigationCommittedInjectsChromeWithoutConsumingHardReload(t *testing.T) {
	t.Parallel()
	w := &windows{
		ctx:               t.Context(),
		mode:              modeWeb,
		webReady:          true,
		webURL:            "https://mochy.example.com",
		pendingHardReload: true,
		postMain:          func(fn func()) { fn() },
	}
	win := &fakeAppWindow{id: 61}
	w.registerFrameToken(win, "tok-61")

	w.onNavigationCommitted(win)
	if len(win.messages) != 1 || win.messages[0] != "wails:runtime:ready" {
		t.Fatalf("commit runtime ready messages = %v, want [wails:runtime:ready]", win.messages)
	}
	if len(win.scripts) != 1 || !strings.Contains(win.scripts[0], "__mochyUpdateDesktopFrame") {
		t.Fatalf("commit injected scripts = %v, want [windowFrameScript]", win.scripts)
	}
	w.mu.Lock()
	stillPending := w.pendingHardReload
	w.mu.Unlock()
	if !stillPending {
		t.Fatal("onNavigationCommitted must not consume pendingHardReload")
	}

	w.onNavigationFinished(win)
	if len(win.messages) != 1 {
		t.Fatalf("runtime ready signaled again on finish: %v", win.messages)
	}
	w.mu.Lock()
	stillPending = w.pendingHardReload
	w.mu.Unlock()
	if stillPending {
		t.Fatal("onNavigationFinished did not consume pendingHardReload")
	}
}
