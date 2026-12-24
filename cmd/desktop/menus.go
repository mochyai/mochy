//go:build darwin || linux || windows

package main

import (
	_ "embed"
	"fmt"
	"io/fs"
	"runtime"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// trayTemplate is the menu bar icon: a black glyph whose shape the system
// draws in the menu bar's own colour.
//
//go:embed tray-template.png
var trayTemplate []byte

// menu is the application menu: the standard ones, with File opening a
// new window (Cmd+N) and closing this one (Cmd+W), which hides the last,
// and Help showing the log.
func (w *windows) menu() *application.Menu {
	m := application.NewMenu()
	m.AddRole(application.AppMenu)
	file := m.AddSubmenu("File")
	file.Add("New Window").SetAccelerator("CmdOrCtrl+N").OnClick(func(*application.Context) {
		if w.ready() {
			w.newWindow()
		}
	})
	file.AddRole(application.CloseWindow)
	if runtime.GOOS != "darwin" {
		file.Add("Open in Browser").OnClick(func(*application.Context) { w.openInBrowser() })
		file.AddSeparator()
		file.Add("Quit Mochy").SetAccelerator("CmdOrCtrl+Q").OnClick(func(*application.Context) { w.requestQuit() })
	}
	m.AddRole(application.EditMenu)
	m.AddRole(application.ViewMenu)
	m.AddRole(application.WindowMenu)
	m.AddSubmenu("Help").Add("Show Log").OnClick(func(*application.Context) { showLog(w.app, w.logFile) })
	return m
}

// tray adds the menu bar (macOS) or system tray (Linux, Windows) menu: the
// way back to a hidden window, to the page in the user's own browser, and to
// the log, where the server and this computer's executor write what they did.
func (w *windows) tray() {
	t := w.app.SystemTray.New()
	t.SetTooltip("Mochy")
	if runtime.GOOS == "darwin" {
		t.SetTemplateIcon(trayTemplate)
	} else if icon, err := fs.ReadFile(frontendFiles, "frontend/icon-192.png"); err == nil {
		t.SetIcon(icon)
	} else {
		t.SetLabel("Mochy")
	}
	if runtime.GOOS != "darwin" {
		t.OnClick(func() { w.front() })
	}
	m := application.NewMenu()
	m.Add("Open Mochy").OnClick(func(*application.Context) { w.front() })
	m.Add("Reload Mochy").OnClick(func(*application.Context) { w.reload() })
	m.Add("Open in Browser").OnClick(func(*application.Context) { w.openInBrowser() })
	m.Add("Show Log").OnClick(func(*application.Context) { showLog(w.app, w.logFile) })
	m.AddSeparator()
	m.Add("Quit Mochy").OnClick(func(*application.Context) { w.requestQuit() })
	t.SetMenu(m)
}

func (w *windows) openInBrowser() {
	u := w.pageURL()
	if u == "" {
		return
	}
	if err := w.app.Browser.OpenURL(u); err != nil {
		fmt.Fprintf(stderr, "desktop: open in browser: %v\n", err)
	}
}
