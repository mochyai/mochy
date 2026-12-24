//go:build linux

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ebitengine/purego"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

const (
	linuxDesktopAppID = "io.github.mochyai.mochy"

	// GTK_APPLICATION_INHIBIT_SUSPEND prevents system suspend while tasks run
	// without blocking display sleep or screen lock.
	gtkInhibitSuspend = 4
)

var (
	gtkInhibitOnce   sync.Once
	gtkAppGetDefault func() uintptr
	gtkAppInhibit    func(app, window uintptr, flags uint32, reason string) uint32
	gtkAppUninhibit  func(app uintptr, cookie uint32)
)

func loadGTKInhibit() {
	gtkInhibitOnce.Do(func() {
		gio, err := purego.Dlopen("libgio-2.0.so.0", purego.RTLD_LAZY)
		if err != nil {
			return
		}
		gtk, err := purego.Dlopen("libgtk-4.so.1", purego.RTLD_LAZY)
		if err != nil {
			return
		}
		symDefault, err := purego.Dlsym(gio, "g_application_get_default")
		if err != nil || symDefault == 0 {
			return
		}
		symInhibit, err := purego.Dlsym(gtk, "gtk_application_inhibit")
		if err != nil || symInhibit == 0 {
			return
		}
		symUninhibit, err := purego.Dlsym(gtk, "gtk_application_uninhibit")
		if err != nil || symUninhibit == 0 {
			return
		}
		purego.RegisterFunc(&gtkAppGetDefault, symDefault)
		purego.RegisterFunc(&gtkAppInhibit, symInhibit)
		purego.RegisterFunc(&gtkAppUninhibit, symUninhibit)
	})
}

// awake holds a GTK suspend-inhibit cookie while tasks are running, releasing
// it once idle. It is a no-op when no GTK application is active.
type awake struct {
	want   atomic.Bool
	cookie uint32 // accessed only on the GTK main thread
}

func (a *awake) hold(on bool) {
	if a.want.Swap(on) == on {
		return
	}
	loadGTKInhibit()
	if gtkAppGetDefault == nil || application.Get() == nil {
		return
	}
	application.InvokeAsync(a.syncOnMain)
}

func (a *awake) syncOnMain() {
	app := gtkAppGetDefault()
	if app == 0 {
		return
	}
	want := a.want.Load()
	switch {
	case want && a.cookie == 0:
		a.cookie = gtkAppInhibit(app, 0, gtkInhibitSuspend, "Mochy is running tasks")
		if !a.want.Load() && a.cookie != 0 {
			gtkAppUninhibit(app, a.cookie)
			a.cookie = 0
		}
	case !want && a.cookie != 0:
		gtkAppUninhibit(app, a.cookie)
		a.cookie = 0
	}
}

// configureAppOptions sets Linux-specific Wails options: keep running after the
// last window closes and bind the application ID to match the installed
// .desktop entry for Wayland app_id and X11 WM_CLASS icon matching. Failure
// dialogs (stateDir == "") use a per-process ID so GTK single-instance
// registration never forwards them to an existing or hung instance.
func configureAppOptions(opts *application.Options, stateDir string) {
	appID := linuxDesktopAppID
	if stateDir == "" {
		appID = fmt.Sprintf("%s.err-%d", linuxDesktopAppID, os.Getpid())
	}
	opts.Linux = application.LinuxOptions{
		DisableQuitOnLastWindowClosed: true,
		ApplicationID:                 appID,
	}
}

// sessionEnding is false: Linux logout and shutdown deliver SIGTERM to the
// process, which signal.Serve already drains without showing a quit prompt.
func sessionEnding() (time.Duration, bool) { return 0, false }

type linuxFrame struct {
	X         int  `json:"x,omitempty"`
	Y         int  `json:"y,omitempty"`
	HasPos    bool `json:"has_pos,omitempty"`
	Width     int  `json:"width"`
	Height    int  `json:"height"`
	Maximised bool `json:"maximised,omitempty"`
}

func linuxFramePath() string {
	cache, err := os.UserCacheDir()
	if err != nil || cache == "" {
		return ""
	}
	return filepath.Join(cache, "mochy", "window.json")
}

func isWaylandSession() bool {
	if b := strings.ToLower(strings.TrimSpace(os.Getenv("GDK_BACKEND"))); b != "" {
		for _, part := range strings.Split(b, ",") {
			switch strings.TrimSpace(part) {
			case "x11":
				return false
			case "wayland":
				return true
			}
		}
	}
	return os.Getenv("WAYLAND_DISPLAY") != "" || os.Getenv("XDG_SESSION_TYPE") == "wayland"
}

// rememberFrame restores win's last saved size (and X11 position, clamped to
// connected monitors) from ~/.cache/mochy/window.json, tracks unmaximised
// geometry in memory on resize, and persists on close and before drain hides
// the window.
func rememberFrame(win application.Window) func() {
	path := linuxFramePath()
	var current linuxFrame // accessed only on the GTK main thread
	if path != "" {
		if f, ok := loadLinuxFrame(path); ok {
			current = f
			applyLinuxFrame(win, f)
		}
	}
	captureOnMain := func() bool {
		if !win.IsVisible() {
			return false
		}
		maxed := win.IsMaximised()
		if !maxed || current.Width <= 0 || current.Height <= 0 {
			w, h := win.Size()
			if w > 0 && h > 0 {
				current.Width, current.Height = w, h
			}
			if !isWaylandSession() {
				x, y := win.Position()
				current.X, current.Y, current.HasPos = x, y, true
			} else {
				current.HasPos = false
			}
		}
		current.Maximised = maxed
		return current.Width > 0 && current.Height > 0
	}
	saveOnMain := func() {
		if path == "" || !captureOnMain() {
			return
		}
		if err := saveLinuxFrame(path, current); err != nil {
			fmt.Fprintf(stderr, "desktop: save window frame: %v\n", err)
		}
	}
	// RegisterHook runs synchronously on the GTK main thread, as does hideAll;
	// OnWindowEvent runs on a listener goroutine and posts back to the main thread.
	win.RegisterHook(events.Common.WindowClosing, func(*application.WindowEvent) { saveOnMain() })
	win.OnWindowEvent(events.Common.WindowDidResize, func(*application.WindowEvent) {
		if application.Get() != nil {
			application.InvokeAsync(func() { captureOnMain() })
		}
	})
	return saveOnMain
}

func applyLinuxFrame(win application.Window, f linuxFrame) {
	win.SetSize(f.Width, f.Height)
	if f.HasPos && !isWaylandSession() {
		screens := application.Get().Screen.GetAll()
		if len(screens) == 0 || frameVisibleOnScreens(f, screens) {
			win.SetPosition(f.X, f.Y)
		}
	}
	if f.Maximised {
		win.Maximise()
	}
}

func frameVisibleOnScreens(f linuxFrame, screens []*application.Screen) bool {
	for _, s := range screens {
		r := s.WorkArea
		if r.Width <= 0 || r.Height <= 0 {
			r = s.Bounds
		}
		if f.X < r.X+r.Width && f.X+f.Width > r.X && f.Y < r.Y+r.Height && f.Y+f.Height > r.Y {
			return true
		}
	}
	return false
}

func loadLinuxFrame(path string) (linuxFrame, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return linuxFrame{}, false
	}
	var f linuxFrame
	if err := json.Unmarshal(b, &f); err != nil || f.Width <= 0 || f.Height <= 0 {
		return linuxFrame{}, false
	}
	return f, true
}

func saveLinuxFrame(path string, f linuxFrame) error {
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o600)
}
