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
	Locale          desktopLocale
	Mode            shellMode
	WebURL          string
	ExecutorEnabled bool
	Paired          bool
	ExecState       remoteExecState
	CanOpenBrowser  bool
	OnCard          bool
}

type roleLabelBinding struct {
	item  *application.MenuItem
	label func(desktopCopy) string
}

type menuHandles struct {
	menu        *application.Menu
	fileItem    *application.MenuItem
	helpItem    *application.MenuItem
	roleLabels  []roleLabelBinding
	openMochy   *application.MenuItem
	newWindow   *application.MenuItem
	reloadMochy *application.MenuItem
	openBrowser *application.MenuItem
	modeWeb     *application.MenuItem
	editServer  *application.MenuItem
	modeLocal   *application.MenuItem
	execSep     *application.MenuItem
	execToggle  *application.MenuItem
	execAction  *application.MenuItem
	showLog     *application.MenuItem
	quitMochy   *application.MenuItem
}

func (s menuSnapshot) copy() desktopCopy {
	return copyForLocale(s.Locale)
}

func (s menuSnapshot) webModeLabel() string {
	cp := s.copy()
	if h := hostOf(s.WebURL); h != "" {
		return fmt.Sprintf(cp.ModeOnlineHost, h)
	}
	return cp.ModeOnline
}

func (s menuSnapshot) execToggleLabel() string {
	cp := s.copy()
	if !s.ExecutorEnabled {
		return cp.ExecPaused
	}
	switch s.ExecState {
	case execStateConnected:
		return cp.ExecConnected
	case execStateCLIActive:
		return cp.ExecCLIActive
	case execStateReconnecting:
		return cp.ExecReconnecting
	case execStateConnecting:
		return cp.ExecConnecting
	default:
		return cp.ExecDisconnected
	}
}

func (s menuSnapshot) execActionLabel() string {
	cp := s.copy()
	if s.Paired {
		return cp.ExecRePair
	}
	return cp.ExecConnect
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
	cp := s.copy()
	if h.fileItem != nil {
		h.fileItem.SetLabel(cp.MenuFile)
	}
	if h.helpItem != nil {
		h.helpItem.SetLabel(cp.MenuHelp)
	}
	for _, rl := range h.roleLabels {
		if rl.item != nil {
			rl.item.SetLabel(rl.label(cp))
		}
	}
	if h.openMochy != nil {
		h.openMochy.SetLabel(cp.OpenMochy)
	}
	if h.newWindow != nil {
		h.newWindow.SetLabel(cp.NewWindow)
	}
	if h.reloadMochy != nil {
		h.reloadMochy.SetLabel(cp.ReloadMochy)
	}
	h.openBrowser.SetLabel(cp.OpenInBrowser)
	h.openBrowser.SetEnabled(s.CanOpenBrowser)
	h.modeWeb.SetLabel(s.webModeLabel())
	h.modeWeb.SetChecked(s.Mode == modeWeb)
	h.editServer.SetLabel(cp.EditServerMenu)
	h.modeLocal.SetLabel(cp.ModeStandalone)
	h.modeLocal.SetChecked(s.Mode == modeLocal)
	if h.showLog != nil {
		h.showLog.SetLabel(cp.ShowLog)
	}
	if h.quitMochy != nil {
		h.quitMochy.SetLabel(cp.QuitMochy)
	}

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

func (w *windows) addModeAndExecItems(m *application.Menu, cp desktopCopy, openBrowser *application.MenuItem) *menuHandles {
	m.AddSeparator()
	modeWebItem := m.AddRadio(cp.ModeOnline, true).OnClick(func(*application.Context) {
		w.onMenuSwitchMode(modeWeb)
	})
	editServerItem := m.Add(cp.EditServerMenu).OnClick(func(*application.Context) {
		w.onMenuEditServer()
	})
	modeLocalItem := m.AddRadio(cp.ModeStandalone, false).OnClick(func(*application.Context) {
		w.onMenuSwitchMode(modeLocal)
	})
	execSep := application.NewMenuItemSeparator()
	m.Append(application.NewMenuFromItems(execSep))
	execToggle := m.AddCheckbox(cp.EnableExecutor, true).OnClick(func(*application.Context) {
		w.onMenuToggleExecutor()
	})
	execAction := m.Add(cp.ExecConnect).OnClick(func(*application.Context) {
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
	cp := copyForLocale(w.currentLocale())
	m := application.NewMenu()
	var roleLabels []roleLabelBinding
	bindRole := func(scope *application.Menu, role application.Role, fn func(desktopCopy) string) {
		if scope == nil {
			return
		}
		if item := scope.FindByRole(role); item != nil {
			item.SetLabel(fn(cp))
			roleLabels = append(roleLabels, roleLabelBinding{item: item, label: fn})
		}
	}

	if appItem := application.NewRole(application.AppMenu); appItem != nil {
		appScope := application.NewMenuFromItems(appItem)
		m.Append(appScope)
		bindRole(appScope, application.About, func(c desktopCopy) string { return c.AboutMochy })
		bindRole(appScope, application.ServicesMenu, func(c desktopCopy) string { return c.Services })
		bindRole(appScope, application.Hide, func(c desktopCopy) string { return c.HideMochy })
		bindRole(appScope, application.HideOthers, func(c desktopCopy) string { return c.HideOthers })
		bindRole(appScope, application.UnHide, func(c desktopCopy) string { return c.ShowAll })
		bindRole(appScope, application.Quit, func(c desktopCopy) string { return c.QuitMochy })
	}

	file := application.NewMenu()
	fileItem := application.NewSubmenu(cp.MenuFile, file)
	m.Append(application.NewMenuFromItems(fileItem))
	newWin := file.Add(cp.NewWindow).SetAccelerator("CmdOrCtrl+N").OnClick(func(*application.Context) {
		if w.ready() {
			w.newWindow()
		}
	})
	reloadItem := file.Add(cp.ReloadMochy).SetAccelerator("CmdOrCtrl+R").OnClick(func(*application.Context) {
		w.reload()
	})
	openBrowser := file.Add(cp.OpenInBrowser).OnClick(func(*application.Context) {
		w.openInBrowser()
	})
	if closeItem := application.NewRole(application.CloseWindow); closeItem != nil {
		closeItem.SetLabel(cp.CloseWindow)
		file.Append(application.NewMenuFromItems(closeItem))
		roleLabels = append(roleLabels, roleLabelBinding{
			item:  closeItem,
			label: func(c desktopCopy) string { return c.CloseWindow },
		})
	}
	handles := w.addModeAndExecItems(file, cp, openBrowser)
	handles.menu = m
	handles.fileItem = fileItem
	handles.newWindow = newWin
	handles.reloadMochy = reloadItem
	if runtime.GOOS != "darwin" {
		file.AddSeparator()
		handles.quitMochy = file.Add(cp.QuitMochy).SetAccelerator("CmdOrCtrl+Q").OnClick(func(*application.Context) {
			w.requestQuit()
		})
	}

	if editItem := application.NewRole(application.EditMenu); editItem != nil {
		editItem.SetLabel(cp.MenuEdit)
		roleLabels = append(roleLabels, roleLabelBinding{item: editItem, label: func(c desktopCopy) string { return c.MenuEdit }})
		editScope := application.NewMenuFromItems(editItem)
		m.Append(editScope)
		bindRole(editScope, application.Undo, func(c desktopCopy) string { return c.Undo })
		bindRole(editScope, application.Redo, func(c desktopCopy) string { return c.Redo })
		bindRole(editScope, application.Cut, func(c desktopCopy) string { return c.Cut })
		bindRole(editScope, application.Copy, func(c desktopCopy) string { return c.Copy })
		bindRole(editScope, application.Paste, func(c desktopCopy) string { return c.Paste })
		bindRole(editScope, application.PasteAndMatchStyle, func(c desktopCopy) string { return c.PasteMatchStyle })
		bindRole(editScope, application.Delete, func(c desktopCopy) string { return c.Delete })
		bindRole(editScope, application.SelectAll, func(c desktopCopy) string { return c.SelectAll })
		bindRole(editScope, application.SpeechMenu, func(c desktopCopy) string { return c.Speech })
		bindRole(editScope, application.StartSpeaking, func(c desktopCopy) string { return c.StartSpeaking })
		bindRole(editScope, application.StopSpeaking, func(c desktopCopy) string { return c.StopSpeaking })
	}

	if viewItem := application.NewRole(application.ViewMenu); viewItem != nil {
		viewItem.SetLabel(cp.MenuView)
		roleLabels = append(roleLabels, roleLabelBinding{item: viewItem, label: func(c desktopCopy) string { return c.MenuView }})
		viewScope := application.NewMenuFromItems(viewItem)
		m.Append(viewScope)
		bindRole(viewScope, application.Reload, func(c desktopCopy) string { return c.ReloadPage })
		bindRole(viewScope, application.ForceReload, func(c desktopCopy) string { return c.ForceReloadPage })
		bindRole(viewScope, application.OpenDevTools, func(c desktopCopy) string { return c.ToggleDevTools })
		bindRole(viewScope, application.ResetZoom, func(c desktopCopy) string { return c.ActualSize })
		bindRole(viewScope, application.ZoomIn, func(c desktopCopy) string { return c.ZoomIn })
		bindRole(viewScope, application.ZoomOut, func(c desktopCopy) string { return c.ZoomOut })
		bindRole(viewScope, application.ToggleFullscreen, func(c desktopCopy) string { return c.ToggleFullScreen })
	}

	if windowItem := application.NewRole(application.WindowMenu); windowItem != nil {
		windowItem.SetLabel(cp.MenuWindow)
		roleLabels = append(roleLabels, roleLabelBinding{item: windowItem, label: func(c desktopCopy) string { return c.MenuWindow }})
		winScope := application.NewMenuFromItems(windowItem)
		m.Append(winScope)
		bindRole(winScope, application.Minimise, func(c desktopCopy) string { return c.Minimize })
		bindRole(winScope, application.Zoom, func(c desktopCopy) string { return c.Zoom })
		bindRole(winScope, application.Front, func(c desktopCopy) string { return c.BringAllToFront })
		bindRole(winScope, application.CloseWindow, func(c desktopCopy) string { return c.CloseWindow })
	}

	help := application.NewMenu()
	helpItem := application.NewSubmenu(cp.MenuHelp, help)
	m.Append(application.NewMenuFromItems(helpItem))
	handles.helpItem = helpItem
	handles.roleLabels = roleLabels
	handles.showLog = help.Add(cp.ShowLog).OnClick(func(*application.Context) {
		showLog(w.app, w.logFile)
	})
	w.mu.Lock()
	w.appMenu = handles
	w.mu.Unlock()
	return m
}

// tray sets up the menu bar or notification area item once.
func (w *windows) tray() {
	w.trayOnce.Do(func() {
		cp := copyForLocale(w.currentLocale())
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
		openItem := m.Add(cp.OpenMochy).OnClick(func(*application.Context) { w.front() })
		reloadItem := m.Add(cp.ReloadMochy).OnClick(func(*application.Context) { w.reload() })
		openBrowser := m.Add(cp.OpenInBrowser).OnClick(func(*application.Context) { w.openInBrowser() })
		handles := w.addModeAndExecItems(m, cp, openBrowser)
		handles.openMochy = openItem
		handles.reloadMochy = reloadItem
		m.AddSeparator()
		handles.showLog = m.Add(cp.ShowLog).OnClick(func(*application.Context) { showLog(w.app, w.logFile) })
		handles.quitMochy = m.Add(cp.QuitMochy).OnClick(func(*application.Context) { w.requestQuit() })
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
	if snap.Locale == "" {
		snap.Locale = w.locale
	}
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
