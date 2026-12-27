//go:build windows

package main

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/w32"
	syswindows "golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	kernel32DLL              = syswindows.NewLazySystemDLL("kernel32.dll")
	procPowerCreateRequest   = kernel32DLL.NewProc("PowerCreateRequest")
	procPowerSetRequest      = kernel32DLL.NewProc("PowerSetRequest")
	procPowerClearRequest    = kernel32DLL.NewProc("PowerClearRequest")
	procGetUserDefaultUILang = kernel32DLL.NewProc("GetUserDefaultUILanguage")
)

const (
	powerRequestContextVersion = 0
	powerRequestContextSimple  = 0x00000001
	powerRequestSystemRequired = 1

	wmQueryEndSession = 0x0011
	wmEndSession      = 0x0016
	smShuttingDown    = 0x2000

	frameRegPath  = `Software\Mochy`
	frameRegValue = "WindowPlacement"
)

// reasonContext mirrors Win32 REASON_CONTEXT for POWER_REQUEST_CONTEXT_SIMPLE_STRING.
// The trailing padding matches the larger Detailed union arm on 64-bit Windows.
type reasonContext struct {
	Version uint32
	Flags   uint32
	Simple  *uint16
	_       [2]uintptr
}

// awake holds a Windows system-required power request while it is on, so
// idle sleep does not interrupt running tasks. The display may still sleep.
type awake struct {
	mu     sync.Mutex
	handle syswindows.Handle // zero when off
}

// hold takes the power request when on and releases it when not; repeating
// the current state does nothing.
func (a *awake) hold(on bool) {
	if err := a.set(on); err != nil {
		fmt.Fprintf(stderr, "desktop: awake: %v\n", err)
	}
}

func (a *awake) set(on bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case on && a.handle == 0:
		reason, err := syswindows.UTF16PtrFromString("Mochy is running tasks")
		if err != nil {
			return err
		}
		ctx := reasonContext{
			Version: powerRequestContextVersion,
			Flags:   powerRequestContextSimple,
			Simple:  reason,
		}
		h, _, e1 := procPowerCreateRequest.Call(uintptr(unsafe.Pointer(&ctx)))
		runtime.KeepAlive(reason)
		runtime.KeepAlive(&ctx)
		if syswindows.Handle(h) == syswindows.InvalidHandle || h == 0 {
			if e1 != nil && e1 != syswindows.ERROR_SUCCESS {
				return fmt.Errorf("PowerCreateRequest: %w", e1)
			}
			return errors.New("PowerCreateRequest failed")
		}
		r1, _, e2 := procPowerSetRequest.Call(h, powerRequestSystemRequired)
		if r1 == 0 {
			_ = syswindows.CloseHandle(syswindows.Handle(h))
			if e2 != nil && e2 != syswindows.ERROR_SUCCESS {
				return fmt.Errorf("PowerSetRequest: %w", e2)
			}
			return errors.New("PowerSetRequest failed")
		}
		a.handle = syswindows.Handle(h)
	case !on && a.handle != 0:
		h := a.handle
		a.handle = 0
		r1, _, e1 := procPowerClearRequest.Call(uintptr(h), powerRequestSystemRequired)
		cerr := syswindows.CloseHandle(h)
		if r1 == 0 {
			if e1 != nil && e1 != syswindows.ERROR_SUCCESS {
				return fmt.Errorf("PowerClearRequest: %w", e1)
			}
			return errors.New("PowerClearRequest failed")
		}
		return cerr
	}
	return nil
}

var endingSession atomic.Bool

// interceptWndProc tracks Windows session shutdown messages. When another app
// cancels logoff/shutdown (WM_ENDSESSION with wParam == 0), consume the message
// so Wails does not unconditionally call Quit().
func interceptWndProc(_ uintptr, msg uint32, wParam, _ uintptr) (uintptr, bool) {
	switch msg {
	case wmQueryEndSession:
		endingSession.Store(true)
	case wmEndSession:
		endingSession.Store(wParam != 0)
		if wParam == 0 {
			return 0, true
		}
	}
	return 0, false
}

// windowsSessionDrainGrace caps shutdown draining during WM_ENDSESSION so
// Mochy retires its store and logs its stop before Windows's 5-second
// hung-shutdown timeout terminates the process.
const windowsSessionDrainGrace = 3 * time.Second

// sessionEnding reports whether Windows is logging off, restarting or
// shutting down, returning the OS-bounded drain grace cap when so.
func sessionEnding() (time.Duration, bool) {
	if endingSession.Load() || w32.GetSystemMetrics(smShuttingDown) != 0 {
		return windowsSessionDrainGrace, true
	}
	return 0, false
}

// configureAppOptions sets Windows-specific Wails options: keep running after
// the last window closes, and for windowed launches isolate WebView2 user data
// per state directory under the local cache folder and observe session shutdown
// messages.
func configureAppOptions(opts *application.Options, stateDir string) {
	opts.Windows = application.WindowsOptions{
		DisableQuitOnLastWindowClosed: true,
	}
	if stateDir != "" {
		opts.Windows.WebviewUserDataPath = webviewUserDataPath(stateDir)
		opts.Windows.WndProcInterceptor = interceptWndProc
	}
}

func webviewUserDataPath(stateDir string) string {
	canon := stateDir
	if abs, err := filepath.Abs(canon); err == nil {
		canon = abs
	}
	if resolved, err := filepath.EvalSymlinks(canon); err == nil {
		canon = resolved
	}
	sum := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(canon))))
	sub := "webview-" + hex.EncodeToString(sum[:8])
	if cache, err := os.UserCacheDir(); err == nil && cache != "" {
		return filepath.Join(cache, "mochy", sub)
	}
	return filepath.Join(stateDir, "webview")
}

// rememberFrame restores win's last saved placement from HKCU and saves it
// when the window closes or before drain hides all windows. SetWindowPlacement
// clamps coordinates back onto a connected monitor automatically, and
// GetWindowPlacement already carries the restored normal rect while maximised.
func rememberFrame(win application.Window) func() {
	if wp, ok := loadPlacement(); ok {
		application.InvokeSync(func() {
			hwnd := w32.HWND(uintptr(win.NativeWindow()))
			if hwnd != 0 {
				w32.SetWindowPlacement(hwnd, &wp)
			}
		})
	}
	save := func() { saveFrame(win) }
	win.RegisterHook(events.Common.WindowClosing, func(*application.WindowEvent) { save() })
	return save
}

func saveFrame(win application.Window) {
	if !win.IsVisible() {
		return
	}
	hwnd := w32.HWND(uintptr(win.NativeWindow()))
	if hwnd == 0 {
		return
	}
	var wp w32.WINDOWPLACEMENT
	wp.Length = uint32(unsafe.Sizeof(wp))
	if !w32.GetWindowPlacement(hwnd, &wp) {
		return
	}
	if err := savePlacement(wp); err != nil {
		fmt.Fprintf(stderr, "desktop: save window frame: %v\n", err)
	}
}

func loadPlacement() (w32.WINDOWPLACEMENT, bool) {
	k, err := registry.OpenKey(registry.CURRENT_USER, frameRegPath, registry.QUERY_VALUE)
	if err != nil {
		return w32.WINDOWPLACEMENT{}, false
	}
	defer k.Close()
	b, _, err := k.GetBinaryValue(frameRegValue)
	if err != nil {
		return w32.WINDOWPLACEMENT{}, false
	}
	return decodePlacement(b)
}

func savePlacement(wp w32.WINDOWPLACEMENT) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, frameRegPath, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return k.SetBinaryValue(frameRegValue, encodePlacement(wp))
}

func encodePlacement(wp w32.WINDOWPLACEMENT) []byte {
	wp.Length = uint32(unsafe.Sizeof(wp))
	b, _ := binary.Append(nil, binary.LittleEndian, wp) // fixed-size struct never fails
	return b
}

func decodePlacement(b []byte) (w32.WINDOWPLACEMENT, bool) {
	var wp w32.WINDOWPLACEMENT
	n, err := binary.Decode(b, binary.LittleEndian, &wp)
	if err != nil || n != len(b) {
		return w32.WINDOWPLACEMENT{}, false
	}
	wp.Length = uint32(unsafe.Sizeof(wp))
	if wp.RcNormalPosition.Right <= wp.RcNormalPosition.Left || wp.RcNormalPosition.Bottom <= wp.RcNormalPosition.Top {
		return w32.WINDOWPLACEMENT{}, false
	}
	switch wp.ShowCmd {
	case w32.SW_HIDE, w32.SW_SHOWMINIMIZED, w32.SW_MINIMIZE, w32.SW_SHOWMINNOACTIVE, w32.SW_FORCEMINIMIZE:
		wp.ShowCmd = w32.SW_SHOWNORMAL
	}
	return wp, true
}

// installLoginNavigationGuard is a no-op on Windows, where Wails v3 does not
// expose ICoreWebView2.NavigationStarting; Windows uses AddScriptToExecuteOnDocumentCreated
// (windowsNavGuardJS) with deferred initial-URL navigation instead.
func installLoginNavigationGuard(application.Window, loginNavigationGuard) func() {
	return nil
}

// osPreferredLanguage maps the Windows user UI LANGID primary language to a
// BCP 47 tag ("zh-CN" for LANG_CHINESE 0x04, "en" otherwise).
func osPreferredLanguage() string {
	r1, _, _ := procGetUserDefaultUILang.Call()
	if r1 == 0 {
		return ""
	}
	if (uint16(r1) & 0x03ff) == 0x0004 {
		return string(localeZhCN)
	}
	return string(localeEn)
}
