//go:build linux

package main

import (
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/ebitengine/purego"
	"github.com/wailsapp/wails/v3/pkg/application"
)

const webkitPolicyDecisionTypeNavigationAction int32 = 0

var (
	linuxNavGuards     sync.Map // uintptr(WebKitWebView) -> loginNavigationGuard
	linuxNavPolicyOnce sync.Once
	linuxNavPolicyOK   bool

	linuxSignalConnectData       func(instance uintptr, signal string, handler uintptr, data uintptr, destroy uintptr, flags int32) uint64
	linuxTypeCheckIsA            func(instance uintptr, ifaceType uint64) int32
	linuxWindowGetChild          func(window uintptr) uintptr
	linuxWidgetGetFirstChild     func(widget uintptr) uintptr
	linuxWidgetGetNextSibling    func(widget uintptr) uintptr
	linuxWebKitWebViewGetType    func() uint64
	linuxWebKitDecisionGetAction func(decision uintptr) uintptr
	linuxWebKitActionGetRequest  func(action uintptr) uintptr
	linuxWebKitActionGetFrame    func(action uintptr) string
	linuxWebKitRequestGetURI     func(req uintptr) string
	linuxWebKitRequestGetMethod  func(req uintptr) string
	linuxWebKitRequestGetHeaders func(req uintptr) uintptr
	linuxSoupHeadersGetOne       func(headers uintptr, name string) string
	linuxWebKitDecisionIgnore    func(decision uintptr)
	linuxDecidePolicyCallbackPtr uintptr
)

func dlopenAny(names ...string) (uintptr, error) {
	var lastErr error
	for _, name := range names {
		h, err := purego.Dlopen(name, purego.RTLD_LAZY)
		if err == nil && h != 0 {
			return h, nil
		}
		lastErr = err
	}
	return 0, lastErr
}

func bindLinuxSym(lib uintptr, name string, fptr any) error {
	if lib == 0 {
		return fmt.Errorf("library not loaded for %s", name)
	}
	sym, err := purego.Dlsym(lib, name)
	if err != nil || sym == 0 {
		return fmt.Errorf("symbol %s: %w", name, err)
	}
	purego.RegisterFunc(fptr, sym)
	return nil
}

func loadLinuxWebKitPolicy() bool {
	linuxNavPolicyOnce.Do(func() {
		gobj, errG := dlopenAny("libgobject-2.0.so.0", "libgobject-2.0.so")
		gtk, errK := dlopenAny("libgtk-4.so.1", "libgtk-4.so")
		wk, errW := dlopenAny("libwebkitgtk-6.0.so.4", "libwebkitgtk-6.0.so")
		if gobj == 0 || gtk == 0 || wk == 0 {
			slog.Warn("desktop: linux webkit navigation policy unavailable", "gobject", errG, "gtk", errK, "webkit", errW)
			return
		}
		required := []struct {
			lib  uintptr
			name string
			dst  any
		}{
			{gobj, "g_signal_connect_data", &linuxSignalConnectData},
			{gobj, "g_type_check_instance_is_a", &linuxTypeCheckIsA},
			{gtk, "gtk_window_get_child", &linuxWindowGetChild},
			{gtk, "gtk_widget_get_first_child", &linuxWidgetGetFirstChild},
			{gtk, "gtk_widget_get_next_sibling", &linuxWidgetGetNextSibling},
			{wk, "webkit_web_view_get_type", &linuxWebKitWebViewGetType},
			{wk, "webkit_navigation_policy_decision_get_navigation_action", &linuxWebKitDecisionGetAction},
			{wk, "webkit_navigation_action_get_request", &linuxWebKitActionGetRequest},
			{wk, "webkit_navigation_action_get_frame_name", &linuxWebKitActionGetFrame},
			{wk, "webkit_uri_request_get_uri", &linuxWebKitRequestGetURI},
			{wk, "webkit_uri_request_get_http_method", &linuxWebKitRequestGetMethod},
			{wk, "webkit_policy_decision_ignore", &linuxWebKitDecisionIgnore},
		}
		for _, sym := range required {
			if err := bindLinuxSym(sym.lib, sym.name, sym.dst); err != nil {
				slog.Warn("desktop: linux webkit navigation policy unavailable", "err", err)
				return
			}
		}
		if soup, err := dlopenAny("libsoup-3.0.so.0", "libsoup-3.0.so"); err == nil {
			if bindLinuxSym(wk, "webkit_uri_request_get_http_headers", &linuxWebKitRequestGetHeaders) != nil ||
				bindLinuxSym(soup, "soup_message_headers_get_one", &linuxSoupHeadersGetOne) != nil {
				linuxWebKitRequestGetHeaders = nil
				linuxSoupHeadersGetOne = nil
			}
		}
		linuxDecidePolicyCallbackPtr = purego.NewCallback(handleLinuxDecidePolicy)
		linuxNavPolicyOK = true
	})
	return linuxNavPolicyOK
}

// installLoginNavigationGuard connects WebKitGTK's decide-policy signal on
// win's WebKitWebView so main-frame GET navigations to /api/auth/login are
// cancelled before leaving WebKit. The returned cleanup removes the mapping on
// actual window close.
func installLoginNavigationGuard(win application.Window, guard loginNavigationGuard) func() {
	if win == nil || guard == nil || !loadLinuxWebKitPolicy() {
		return nil
	}
	var cleanup func()
	application.InvokeSync(func() {
		gtkWin := uintptr(win.NativeWindow())
		if gtkWin == 0 {
			return
		}
		wv := findLinuxWebKitWebView(linuxWindowGetChild(gtkWin), linuxWebKitWebViewGetType())
		if wv == 0 {
			return
		}
		linuxNavGuards.Store(wv, guard)
		cleanup = func() { linuxNavGuards.Delete(wv) }
		linuxSignalConnectData(wv, "decide-policy", linuxDecidePolicyCallbackPtr, 0, 0, 0)
	})
	return cleanup
}

func findLinuxWebKitWebView(widget uintptr, wvType uint64) uintptr {
	if widget == 0 {
		return 0
	}
	if linuxTypeCheckIsA(widget, wvType) != 0 {
		return widget
	}
	for child := linuxWidgetGetFirstChild(widget); child != 0; child = linuxWidgetGetNextSibling(child) {
		if found := findLinuxWebKitWebView(child, wvType); found != 0 {
			return found
		}
	}
	return 0
}

func handleLinuxDecidePolicy(wv, decision uintptr, decisionType int32, _ uintptr) uintptr {
	if decisionType != webkitPolicyDecisionTypeNavigationAction || decision == 0 {
		return 0
	}
	v, ok := linuxNavGuards.Load(wv)
	if !ok {
		return 0
	}
	action := linuxWebKitDecisionGetAction(decision)
	if action == 0 {
		return 0
	}
	req := linuxWebKitActionGetRequest(action)
	if req == 0 {
		return 0
	}
	uri := linuxWebKitRequestGetURI(req)
	method := linuxWebKitRequestGetMethod(req)
	isMain := linuxNavigationIsMainFrame(action, req)
	if v.(loginNavigationGuard)(method, uri, isMain) {
		linuxWebKitDecisionIgnore(decision)
		return 1
	}
	return 0
}

func linuxNavigationIsMainFrame(action, req uintptr) bool {
	frameName := linuxWebKitActionGetFrame(action)
	var secFetchDest string
	if linuxWebKitRequestGetHeaders != nil && linuxSoupHeadersGetOne != nil {
		if hdrs := linuxWebKitRequestGetHeaders(req); hdrs != 0 {
			secFetchDest = linuxSoupHeadersGetOne(hdrs, "Sec-Fetch-Dest")
		}
	}
	return linuxIsMainFrameDecision(frameName, secFetchDest)
}

func linuxIsMainFrameDecision(frameName, secFetchDest string) bool {
	if frameName != "" && frameName != "_self" && frameName != "_top" {
		return false
	}
	if dest := strings.ToLower(strings.TrimSpace(secFetchDest)); dest != "" {
		return dest == "document"
	}
	return true
}
