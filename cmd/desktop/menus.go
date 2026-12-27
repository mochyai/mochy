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

// menuSnapshot is the pure view-model applied identically to both the
// application menu bar and the system tray menu.
type menuSnapshot struct {
	Mode            shellMode
	WebURL          string
	ExecutorEnabled bool
	Paired          bool
	ExecState       remoteExecState
	CanOpenBrowser  bool
	OnCard          bool
}

type menuHandles struct {
	menu        *application.Menu
	openBrowser *application.MenuItem
	modeWeb     *application.MenuItem
	editServer  *application.MenuItem
	modeLocal   *application.MenuItem
	execSep     *application.MenuItem
	execToggle  *application.MenuItem
	execAction  *application.MenuItem
}

func (s menuSnapshot) webModeLabel() string {
	if h := hostOf(s.WebURL); h != "" {
		return fmt.Sprintf("在线模式 (%s)", h)
	}
	return "在线模式"
}

func (s menuSnapshot) execToggleLabel() string {
	if !s.ExecutorEnabled {
		return "本机执行器（已暂停）"
	}
	switch s.ExecState {
	case execStateConnected:
		return "本机执行器（已连接）"
	case execStateCLIActive:
		return "本机执行器（终端运行中）"
	case execStateReconnecting:
		return "本机执行器（重连中…）"
	case execStateConnecting:
		return "本机执行器（连接中…）"
	default:
		return "本机执行器（已断开）"
	}
}

func (s menuSnapshot) execActionLabel() string {
	if s.Paired {
		return "重新配对本机…"
	}
	return "连接本机执行器…"
}

func (s menuSnapshot) showExecToggle() bool {
	return s.Mode == modeWeb && s.Paired
}

func (s menuSnapshot) execActionEnabled() bool {
	return s.Mode == modeWeb && s.WebURL != "" && !s.OnCard && s.ExecState != execStateCLIActive
}

func (h *menuHandles) apply(s menuSnapshot) {
	if h == nil || h.menu == nil {
		return
	}
	h.openBrowser.SetEnabled(s.CanOpenBrowser)
	h.modeWeb.SetLabel(s.webModeLabel())
	h.modeWeb.SetChecked(s.Mode == modeWeb)
	h.modeLocal.SetChecked(s.Mode == modeLocal)

	inWeb := s.Mode == modeWeb
	h.execSep.SetHidden(!inWeb)
	h.execToggle.SetHidden(!s.showExecToggle())
	h.execAction.SetHidden(!inWeb)
	if inWeb {
		if s.Paired {
			h.execToggle.SetLabel(s.execToggleLabel())
			h.execToggle.SetChecked(s.ExecutorEnabled)
		}
		h.execAction.SetLabel(s.execActionLabel())
		h.execAction.SetEnabled(s.execActionEnabled())
	}
	h.menu.Update()
}

func (w *windows) addModeAndExecItems(m *application.Menu, openBrowser *application.MenuItem) *menuHandles {
	m.AddSeparator()
	modeWebItem := m.AddRadio("在线模式", true).OnClick(func(*application.Context) {
		w.onMenuSwitchMode(modeWeb)
	})
	editServerItem := m.Add("修改服务端地址…").OnClick(func(*application.Context) {
		w.onMenuEditServer()
	})
	modeLocalItem := m.AddRadio("本地独立模式", false).OnClick(func(*application.Context) {
		w.onMenuSwitchMode(modeLocal)
	})
	execSep := application.NewMenuItemSeparator()
	m.Append(application.NewMenuFromItems(execSep))
	execToggle := m.AddCheckbox("启用本机执行器", true).OnClick(func(*application.Context) {
		w.onMenuToggleExecutor()
	})
	execAction := m.Add("连接本机执行器…").OnClick(func(*application.Context) {
		w.onMenuPairExecutor()
	})
	return &menuHandles{
		menu:        m,
		openBrowser: openBrowser,
		modeWeb:     modeWebItem,
		editServer:  editServerItem,
		modeLocal:   modeLocalItem,
		execSep:     execSep,
		execToggle:  execToggle,
		execAction:  execAction,
	}
}

// menu builds the application menu bar with File, Edit, View, Window, Help,
// plus synchronized mode and remote-executor controls.
func (w *windows) menu() *application.Menu {
	m := application.NewMenu()
	m.AddRole(application.AppMenu)
	file := m.AddSubmenu("File")
	file.Add("New Window").SetAccelerator("CmdOrCtrl+N").OnClick(func(*application.Context) {
		if w.ready() {
			w.newWindow()
		}
	})
	file.Add("Reload Mochy").SetAccelerator("CmdOrCtrl+R").OnClick(func(*application.Context) {
		w.reload()
	})
	openBrowser := file.Add("Open in Browser").OnClick(func(*application.Context) {
		w.openInBrowser()
	})
	file.AddRole(application.CloseWindow)
	handles := w.addModeAndExecItems(file, openBrowser)
	handles.menu = m
	if runtime.GOOS != "darwin" {
		file.AddSeparator()
		file.Add("Quit Mochy").SetAccelerator("CmdOrCtrl+Q").OnClick(func(*application.Context) {
			w.requestQuit()
		})
	}
	m.AddRole(application.EditMenu)
	m.AddRole(application.ViewMenu)
	m.AddRole(application.WindowMenu)
	m.AddSubmenu("Help").Add("Show Log").OnClick(func(*application.Context) {
		showLog(w.app, w.logFile)
	})
	w.mu.Lock()
	w.appMenu = handles
	w.mu.Unlock()
	return m
}

// tray adds the menu bar (macOS) or system tray (Linux, Windows) menu,
// synchronized with the application menu bar via syncMenus.
func (w *windows) tray() {
	w.trayOnce.Do(func() {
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
		openBrowser := m.Add("Open in Browser").OnClick(func(*application.Context) { w.openInBrowser() })
		handles := w.addModeAndExecItems(m, openBrowser)
		m.AddSeparator()
		m.Add("Show Log").OnClick(func(*application.Context) { showLog(w.app, w.logFile) })
		m.Add("Quit Mochy").OnClick(func(*application.Context) { w.requestQuit() })
		t.SetMenu(m)
		w.mu.Lock()
		w.trayMenu = handles
		snap := w.lastMenu
		hasSnap := w.hasMenu
		w.mu.Unlock()
		if hasSnap {
			handles.apply(snap)
		}
	})
}

func (w *windows) syncMenus(snap menuSnapshot) {
	w.mu.Lock()
	w.lastMenu = snap
	w.hasMenu = true
	w.mu.Unlock()
	if w.app == nil {
		return
	}
	w.post(func() {
		w.mu.Lock()
		am, tm := w.appMenu, w.trayMenu
		s := w.lastMenu
		w.mu.Unlock()
		am.apply(s)
		tm.apply(s)
		w.pushFrameSnapshotAllOnMain()
	})
}

func (w *windows) openInBrowser() {
	u := w.browserURL()
	if u == "" {
		return
	}
	if err := w.app.Browser.OpenURL(u); err != nil {
		fmt.Fprintf(stderr, "desktop: open in browser: %v\n", err)
	}
}

func (w *windows) onMenuSwitchMode(target shellMode) {
	if w.ctrl != nil {
		go w.ctrl.requestSwitchMode(target)
	}
}

func (w *windows) onMenuEditServer() {
	if w.ctrl != nil {
		go w.ctrl.openEditServerCard()
	}
}

func (w *windows) onMenuToggleExecutor() {
	if w.ctrl != nil {
		go w.ctrl.requestToggleExecutor()
	}
}

func (w *windows) onMenuPairExecutor() {
	if w.ctrl != nil {
		go w.ctrl.requestPairExecutor()
	}
}
