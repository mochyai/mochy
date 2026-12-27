//go:build darwin

package main

import (
	"runtime"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// activityUserInitiated is NSActivityUserInitiated: the process is doing
// work the person asked for, so App Nap leaves it alone and the system
// does not sleep while idle. The display may still sleep.
const activityUserInitiated = 0x00FFFFFF | 1<<20

// awake holds the system's activity assertion while it is on.
type awake struct {
	mu    sync.Mutex
	token objc.ID // the retained activity, zero when off
}

// withAutoreleasePool runs fn on a locked OS thread inside a fresh
// NSAutoreleasePool so Objective-C calls from background Go goroutines do not
// leak autoreleased objects or drain a pool across migrated pthreads.
func withAutoreleasePool(fn func()) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := objc.ID(objc.GetClass("NSAutoreleasePool")).
		Send(objc.RegisterName("alloc")).
		Send(objc.RegisterName("init"))
	defer pool.Send(objc.RegisterName("drain"))
	fn()
}

// hold takes the assertion when on and releases it when not; repeating
// the current state does nothing.
func (a *awake) hold(on bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if (on && a.token != 0) || (!on && a.token == 0) {
		return
	}
	withAutoreleasePool(func() {
		info := objc.ID(objc.GetClass("NSProcessInfo")).Send(objc.RegisterName("processInfo"))
		switch {
		case on && a.token == 0:
			reason := nsString("Mochy is running tasks")
			// The activity lasts while the object lives; it is autoreleased,
			// so it is retained until it ends.
			a.token = info.Send(objc.RegisterName("beginActivityWithOptions:reason:"), uint64(activityUserInitiated), reason).
				Send(objc.RegisterName("retain"))
		case !on && a.token != 0:
			info.Send(objc.RegisterName("endActivity:"), a.token)
			a.token.Send(objc.RegisterName("release"))
			a.token = 0
		}
	})
}

// rememberFrame has the system keep win's size and position and restore
// them the next time; it brings a frame saved on a screen that is gone
// back onto one that is there. Only one window carries the name.
func rememberFrame(win application.Window) func() {
	application.InvokeSync(func() {
		ns := win.NativeWindow()
		if ns == nil {
			return
		}
		name := nsString("Mochy")
		objc.ID(ns).Send(objc.RegisterName("setFrameUsingName:"), name)
		objc.ID(ns).Send(objc.RegisterName("setFrameAutosaveName:"), name)
	})
	return nil
}

// Apple event codes (AppleEvents.h, AERegistry.h): the quit event, its
// reason, and the reasons it carries when the session ends.
const (
	aeCoreEventClass     = 'a'<<24 | 'e'<<16 | 'v'<<8 | 't'
	aeQuitApplication    = 'q'<<24 | 'u'<<16 | 'i'<<8 | 't'
	aeQuitReason         = 'w'<<24 | 'h'<<16 | 'y'<<8 | '?'
	aeLogOut             = 'l'<<24 | 'o'<<16 | 'g'<<8 | 'o'
	aeReallyLogOut       = 'r'<<24 | 'l'<<16 | 'g'<<8 | 'o'
	aeShowRestartDialog  = 'r'<<24 | 'r'<<16 | 's'<<8 | 't'
	aeRestart            = 'r'<<24 | 'e'<<16 | 's'<<8 | 't'
	aeShowShutdownDialog = 'r'<<24 | 's'<<16 | 'd'<<8 | 'n'
	aeShutDown           = 's'<<24 | 'h'<<16 | 'u'<<8 | 't'
)

// sessionEnding reports whether the quit being answered on this, the main,
// thread is the system's for a logout, restart or shutdown, along with any
// OS-specific cap on drain grace (0 uses the configured grace). A quit from
// the menu, the keyboard, the tray or the Dock is not.
func sessionEnding() (time.Duration, bool) {
	return 0, endsSession(objc.ID(objc.GetClass("NSAppleEventManager")).
		Send(objc.RegisterName("sharedAppleEventManager")).Send(objc.RegisterName("currentAppleEvent")))
}

// endsSession reports whether ev, an Apple event or nil, is a quit whose
// reason is the session ending. The reason is read as an attribute and as
// a parameter: the headers call it a parameter, Apple's samples read it as
// an attribute.
func endsSession(ev objc.ID) bool {
	if objc.Send[uint32](ev, objc.RegisterName("eventClass")) != aeCoreEventClass ||
		objc.Send[uint32](ev, objc.RegisterName("eventID")) != aeQuitApplication {
		return false
	}
	for _, get := range []string{"attributeDescriptorForKeyword:", "paramDescriptorForKeyword:"} {
		why := ev.Send(objc.RegisterName(get), uint32(aeQuitReason))
		switch objc.Send[uint32](why, objc.RegisterName("typeCodeValue")) {
		case aeLogOut, aeReallyLogOut, aeShowRestartDialog, aeRestart, aeShowShutdownDialog, aeShutDown:
			return true
		}
	}
	return false
}

func configureAppOptions(opts *application.Options, stateDir string) {
	if stateDir != "" {
		opts.Mac = application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: false}
	}
}

// osPreferredLanguage returns macOS's top preferred UI language tag (for
// example "zh-Hans-CN" or "en-US"), which remains populated even when the app
// is launched from Finder, Dock, or Spotlight without POSIX locale variables.
func osPreferredLanguage() string {
	var tag string
	withAutoreleasePool(func() {
		cls := objc.ID(objc.GetClass("NSLocale"))
		if cls == 0 {
			return
		}
		langs := cls.Send(objc.RegisterName("preferredLanguages"))
		if langs == 0 || objc.Send[uint](langs, selCount) == 0 {
			return
		}
		tag = objcString(langs.Send(selObjectAtIndex, uint(0)))
	})
	return tag
}

func nsString(s string) objc.ID {
	return objc.ID(objc.GetClass("NSString")).Send(objc.RegisterName("stringWithUTF8String:"), s)
}

const (
	wkNavigationActionPolicyCancel uintptr = 0
	wkNavigationActionPolicyAllow  uintptr = 1
)

type objcBlockLiteral struct {
	isa      uintptr
	flags    int32
	reserved int32
	invoke   uintptr
}

var (
	darwinNavGuards     sync.Map // uintptr(WKWebView) -> loginNavigationGuard
	darwinNavPolicyOnce sync.Once
	darwinNavPolicyIMP  objc.IMP

	selContentView           = objc.RegisterName("contentView")
	selSubviews              = objc.RegisterName("subviews")
	selCount                 = objc.RegisterName("count")
	selObjectAtIndex         = objc.RegisterName("objectAtIndex:")
	selIsKindOfClass         = objc.RegisterName("isKindOfClass:")
	selNavigationDelegate    = objc.RegisterName("navigationDelegate")
	selSetNavigationDelegate = objc.RegisterName("setNavigationDelegate:")
	selRespondsToSelector    = objc.RegisterName("respondsToSelector:")
	selDecidePolicy          = objc.RegisterName("webView:decidePolicyForNavigationAction:decisionHandler:")
	selTargetFrame           = objc.RegisterName("targetFrame")
	selIsMainFrame           = objc.RegisterName("isMainFrame")
	selRequest               = objc.RegisterName("request")
	selHTTPMethod            = objc.RegisterName("HTTPMethod")
	selURL                   = objc.RegisterName("URL")
	selAbsoluteString        = objc.RegisterName("absoluteString")
	selUTF8String            = objc.RegisterName("UTF8String")
)

// installLoginNavigationGuard attaches a native WKNavigationDelegate policy
// hook on win's WKWebView so main-frame GET navigations to /api/auth/login are
// cancelled before leaving WebKit (independent of JS timing or OS version).
// The returned cleanup callback removes the webview entry on actual close.
func installLoginNavigationGuard(win application.Window, guard loginNavigationGuard) func() {
	if win == nil || guard == nil {
		return nil
	}
	var cleanup func()
	application.InvokeSync(func() {
		ns := win.NativeWindow()
		if ns == nil {
			return
		}
		wv := findWKWebView(objc.ID(ns).Send(selContentView))
		if wv == 0 {
			return
		}
		del := wv.Send(selNavigationDelegate)
		if del == 0 {
			return
		}
		darwinNavPolicyOnce.Do(func() {
			darwinNavPolicyIMP = objc.NewIMP(handleDarwinDecidePolicy)
		})
		if !objc.Send[bool](del, selRespondsToSelector, selDecidePolicy) {
			del.Class().AddMethod(selDecidePolicy, darwinNavPolicyIMP, "v@:@@@")
		}
		key := uintptr(wv)
		darwinNavGuards.Store(key, guard)
		cleanup = func() { darwinNavGuards.Delete(key) }
		// Re-assign navigationDelegate so WKWebView refreshes its cached
		// respondsToSelector bitmask for decidePolicyForNavigationAction.
		wv.Send(selSetNavigationDelegate, objc.ID(0))
		wv.Send(selSetNavigationDelegate, del)
	})
	return cleanup
}

func handleDarwinDecidePolicy(_ objc.ID, _ objc.SEL, wv objc.ID, action objc.ID, decisionHandler objc.ID) {
	policy := wkNavigationActionPolicyAllow
	if v, ok := darwinNavGuards.Load(uintptr(wv)); ok && action != 0 {
		guard := v.(loginNavigationGuard)
		targetFrame := action.Send(selTargetFrame)
		isMain := targetFrame != 0 && objc.Send[bool](targetFrame, selIsMainFrame)
		req := action.Send(selRequest)
		var method, rawURL string
		if req != 0 {
			method = objcString(req.Send(selHTTPMethod))
			if u := req.Send(selURL); u != 0 {
				rawURL = objcString(u.Send(selAbsoluteString))
			}
		}
		if guard(method, rawURL, isMain) {
			policy = wkNavigationActionPolicyCancel
		}
	}
	invokeDecisionBlock(decisionHandler, policy)
}

func findWKWebView(view objc.ID) objc.ID {
	if view == 0 {
		return 0
	}
	wkCls := objc.ID(objc.GetClass("WKWebView"))
	if wkCls == 0 {
		return 0
	}
	if objc.Send[bool](view, selIsKindOfClass, wkCls) {
		return view
	}
	subs := view.Send(selSubviews)
	if subs == 0 {
		return 0
	}
	count := objc.Send[uint](subs, selCount)
	for i := uint(0); i < count; i++ {
		if found := findWKWebView(subs.Send(selObjectAtIndex, i)); found != 0 {
			return found
		}
	}
	return 0
}

func objcString(s objc.ID) string {
	if s == 0 {
		return ""
	}
	return objc.Send[string](s, selUTF8String)
}

func invokeDecisionBlock(block objc.ID, policy uintptr) {
	if block == 0 {
		return
	}
	b := uintptr(block)
	lit := (*objcBlockLiteral)(*(*unsafe.Pointer)(unsafe.Pointer(&b)))
	if lit == nil || lit.invoke == 0 {
		return
	}
	purego.SyscallN(lit.invoke, b, policy)
}
