//go:build darwin || linux || windows

package main

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/mochyai/mochy/internal/host/hostui"
)

type fakeHostUI struct {
	mu      sync.Mutex
	opened  []string
	notices []hostui.Notice
	reqCh   chan struct{}
	access  hostui.Access
}

func (f *fakeHostUI) OpenURL(_ context.Context, u string) error {
	f.mu.Lock()
	f.opened = append(f.opened, u)
	f.mu.Unlock()
	return nil
}

func (f *fakeHostUI) SaveDownload(context.Context, string, io.Reader) error { return nil }

func (f *fakeHostUI) Notify(_ context.Context, n hostui.Notice) error {
	f.mu.Lock()
	f.notices = append(f.notices, n)
	f.mu.Unlock()
	return nil
}

func (f *fakeHostUI) NotificationAccess(context.Context) (hostui.Access, error) {
	return f.access, nil
}

func (f *fakeHostUI) RequestNotificationAccess(context.Context) (hostui.Access, error) {
	if f.reqCh != nil {
		close(f.reqCh)
	}
	return f.access, nil
}

func (f *fakeHostUI) Reveal(context.Context, string) error   { return nil }
func (f *fakeHostUI) OpenPath(context.Context, string) error { return nil }

func TestSameOrigin(t *testing.T) {
	t.Parallel()
	tests := []struct {
		a, b string
		want bool
	}{
		{"https://mochy.example.com", "https://mochy.example.com/chat", true},
		{"https://mochy.example.com:443", "https://MOCHY.EXAMPLE.COM", true},
		{"http://127.0.0.1:8080", "http://127.0.0.1:8080/api", true},
		{"http://localhost:80", "http://localhost", true},
		{"https://mochy.example.com", "http://mochy.example.com", false},
		{"https://mochy.example.com", "https://evil.example.com", false},
		{"https://mochy.example.com:8443", "https://mochy.example.com", false},
		{"null", "https://mochy.example.com", false},
		{"file:///tmp/x", "https://mochy.example.com", false},
	}
	for _, tt := range tests {
		if got := sameOrigin(tt.a, tt.b); got != tt.want {
			t.Errorf("sameOrigin(%q, %q) = %v, want %v", tt.a, tt.b, got, tt.want)
		}
	}
}

func TestWebBridgeScriptOriginGuarded(t *testing.T) {
	t.Parallel()
	script, err := webBridgeScript("https://mochy.example.com", hostui.AccessGranted)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`if (window.location.origin !== expectedOrigin) return;`,
		`window.__mochyDesktopBridge === expectedOrigin`,
		`"https://mochy.example.com"`,
		`"granted"`,
		`mochy:host-open`,
		`mochy:host-notify-request`,
		`mochy:host-notify`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("bridge script missing %q", want)
		}
	}
}

func TestHandleWebBridgeMessageOriginAndValidation(t *testing.T) {
	t.Parallel()
	ui := &fakeHostUI{access: hostui.AccessGranted, reqCh: make(chan struct{})}
	webURL := "https://mochy.example.com/app"
	goodOrigin := &application.OriginInfo{Origin: "https://mochy.example.com", IsMainFrame: true}

	marshal := func(m bridgeMessage) string {
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	openMsg := marshal(bridgeMessage{Type: bridgeMsgOpen, URL: "https://docs.example.com/guide"})
	// Rejected in local mode, with nil origin, subframe, or wrong origin.
	if handleWebBridgeMessage(t.Context(), modeLocal, webURL, ui, nil, openMsg, goodOrigin, nil, nil) {
		t.Fatal("must reject in local mode")
	}
	if handleWebBridgeMessage(t.Context(), modeWeb, webURL, ui, nil, openMsg, nil, nil, nil) {
		t.Fatal("must reject nil originInfo")
	}
	if handleWebBridgeMessageForOS(t.Context(), "darwin", modeWeb, webURL, ui, nil, openMsg, &application.OriginInfo{Origin: "https://mochy.example.com", IsMainFrame: false}, nil, nil) {
		t.Fatal("must reject subframe on darwin")
	}
	if handleWebBridgeMessageForOS(t.Context(), "windows", modeWeb, webURL, ui, nil, openMsg, &application.OriginInfo{Origin: "https://mochy.example.com", TopOrigin: "https://outer.example.com"}, nil, nil) {
		t.Fatal("must reject cross-origin top frame on windows")
	}
	if handleWebBridgeMessage(t.Context(), modeWeb, webURL, ui, nil, openMsg, &application.OriginInfo{Origin: "https://evil.example.com", IsMainFrame: true}, nil, nil) {
		t.Fatal("must reject cross-origin")
	}

	// Accepted for matching main-frame origin on darwin.
	if !handleWebBridgeMessageForOS(t.Context(), "darwin", modeWeb, webURL, ui, nil, openMsg, goodOrigin, nil, nil) {
		t.Fatal("expected valid open message to be handled on darwin")
	}
	// Non-http(s) URL is blocked by hostui.Screen even though message is handled.
	badScheme := marshal(bridgeMessage{Type: bridgeMsgOpen, URL: "file:///etc/passwd"})
	if !handleWebBridgeMessageForOS(t.Context(), "darwin", modeWeb, webURL, ui, nil, badScheme, goodOrigin, nil, nil) {
		t.Fatal("expected open message dispatch")
	}
	ui.mu.Lock()
	if len(ui.opened) != 1 || ui.opened[0] != "https://docs.example.com/guide" {
		t.Fatalf("opened = %v, want only https://docs.example.com/guide", ui.opened)
	}
	ui.mu.Unlock()

	// Notification dispatch delegates through hostui.Screen.
	notifyMsg := marshal(bridgeMessage{Type: bridgeMsgNotify, Title: "Done", Body: "Finished", Tag: "t1", Path: "/chat/1"})
	if !handleWebBridgeMessageForOS(t.Context(), "darwin", modeWeb, webURL, ui, nil, notifyMsg, goodOrigin, nil, nil) {
		t.Fatal("expected notify message to be handled")
	}
	// Path traversal / cross-site notification path is blocked by hostui.Screen.
	badNotify := marshal(bridgeMessage{Type: bridgeMsgNotify, Title: "Bad", Path: "//evil.example/phish"})
	handleWebBridgeMessageForOS(t.Context(), "darwin", modeWeb, webURL, ui, nil, badNotify, goodOrigin, nil, nil)
	ui.mu.Lock()
	if len(ui.notices) != 1 || ui.notices[0].Path != "/chat/1" || ui.notices[0].Title != "Done" {
		t.Fatalf("notices = %+v, want 1 valid notice", ui.notices)
	}
	ui.mu.Unlock()

	// Notification permission request runs asynchronously and invokes ui.
	reqMsg := marshal(bridgeMessage{Type: bridgeMsgNotifyRequest, ID: "1"})
	if !handleWebBridgeMessageForOS(t.Context(), "darwin", modeWeb, webURL, ui, nil, reqMsg, goodOrigin, nil, nil) {
		t.Fatal("expected notify request to be handled")
	}
	<-ui.reqCh

	// Hard-reload bridge message is accepted on matching origin.
	reloadMsg := marshal(bridgeMessage{Type: bridgeMsgHardReload})
	if !handleWebBridgeMessageForOS(t.Context(), "darwin", modeWeb, webURL, nil, nil, reloadMsg, goodOrigin, nil, nil) {
		t.Fatal("expected hard-reload message to be handled")
	}

	// parseLoginNavMessage validates main-frame and same-origin /api/auth/login URLs.
	authMsg := marshal(bridgeMessage{
		Type: bridgeMsgAuthLogin,
		URL:  "/api/auth/login?return_to=%2Fchat",
	})
	if _, ok := parseLoginNavMessage("darwin", marshal(bridgeMessage{Type: bridgeMsgAuthLogin}), goodOrigin); ok {
		t.Fatal("empty URL mochy:auth-login must be rejected")
	}
	if _, ok := parseLoginNavMessage("darwin", authMsg, &application.OriginInfo{Origin: "https://mochy.example.com", IsMainFrame: false}); ok {
		t.Fatal("subframe mochy:auth-login must be rejected on darwin")
	}
	if _, ok := parseLoginNavMessage("windows", authMsg, &application.OriginInfo{Origin: "https://mochy.example.com", TopOrigin: "https://outer.example"}); ok {
		t.Fatal("cross-origin subframe mochy:auth-login must be rejected on windows")
	}
	if _, ok := parseLoginNavMessage("darwin", marshal(bridgeMessage{Type: bridgeMsgAuthLogin, URL: "javascript:alert(1)"}), goodOrigin); ok {
		t.Fatal("javascript: mochy:auth-login must be rejected")
	}
	if _, ok := parseLoginNavMessage("darwin", marshal(bridgeMessage{Type: bridgeMsgAuthLogin, URL: "https://evil.example/api/auth/login"}), goodOrigin); ok {
		t.Fatal("off-origin mochy:auth-login URL must be rejected")
	}
	if _, ok := parseLoginNavMessage("darwin", marshal(bridgeMessage{Type: bridgeMsgAuthLogin, URL: "/other/path"}), goodOrigin); ok {
		t.Fatal("non-login path mochy:auth-login must be rejected")
	}
	gotURL, ok := parseLoginNavMessage("windows", authMsg, &application.OriginInfo{Origin: "https://mochy.example.com", TopOrigin: "https://mochy.example.com", IsMainFrame: false})
	if !ok || gotURL != "https://mochy.example.com/api/auth/login?return_to=%2Fchat" {
		t.Fatalf("windows main-frame mochy:auth-login = (%q, %v)", gotURL, ok)
	}

	// mochy:pair-confirmed validates main frame and delivers pair ID.
	var gotPairID string
	onPair := func(id string) { gotPairID = id }
	pairMsg := marshal(bridgeMessage{Type: bridgeMsgPairConfirmed, ID: "pair-77"})
	if handleWebBridgeMessageForOS(t.Context(), "darwin", modeWeb, webURL, nil, nil, pairMsg, &application.OriginInfo{Origin: "https://evil.example", IsMainFrame: true}, onPair, nil) {
		t.Fatal("cross-origin mochy:pair-confirmed must be rejected")
	}
	if handleWebBridgeMessageForOS(t.Context(), "darwin", modeWeb, webURL, nil, nil, pairMsg, &application.OriginInfo{Origin: "https://mochy.example.com", IsMainFrame: false}, onPair, nil) {
		t.Fatal("subframe mochy:pair-confirmed must be rejected on darwin")
	}
	if !handleWebBridgeMessageForOS(t.Context(), "darwin", modeWeb, webURL, nil, nil, pairMsg, goodOrigin, onPair, nil) {
		t.Fatal("main-frame mochy:pair-confirmed must be accepted")
	}
	if gotPairID != "pair-77" {
		t.Fatalf("gotPairID = %q, want pair-77", gotPairID)
	}

	// mochy:session-ready shares the same main-frame/origin validation.
	readyCh := make(chan string, 1)
	onReady := func(u string) { readyCh <- u }
	readyMsg := marshal(bridgeMessage{Type: bridgeMsgSessionReady})
	if handleWebBridgeMessageForOS(t.Context(), "darwin", modeWeb, webURL, nil, nil, readyMsg, &application.OriginInfo{Origin: "https://evil.example", IsMainFrame: true}, nil, onReady) {
		t.Fatal("cross-origin mochy:session-ready must be rejected")
	}
	if handleWebBridgeMessageForOS(t.Context(), "darwin", modeWeb, webURL, nil, nil, readyMsg, &application.OriginInfo{Origin: "https://mochy.example.com", IsMainFrame: false}, nil, onReady) {
		t.Fatal("subframe mochy:session-ready must be rejected on darwin")
	}
	if !handleWebBridgeMessageForOS(t.Context(), "darwin", modeWeb, webURL, nil, nil, readyMsg, goodOrigin, nil, onReady) {
		t.Fatal("main-frame mochy:session-ready must be accepted")
	}
	if gotReady := <-readyCh; gotReady != webURL {
		t.Fatalf("gotReady = %q, want %q", gotReady, webURL)
	}

	// sessionReadyProbeScript rejects redirects/HTML login pages and retries 5xx.
	probeJS, err := sessionReadyProbeScript("https://mochy.example.com", "https://mochy.example.com/api/capabilities", "https://mochy.example.com/api/auth/userinfo", 60000)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`redirect: 'error'`,
		`resp.redirected`,
		`application/json`,
		`typeof u.sub === 'string' && u.sub.length > 0`,
		`resp.status >= 500`,
	} {
		if !strings.Contains(probeJS, want) {
			t.Errorf("sessionReadyProbeScript missing %q", want)
		}
	}
}

func TestAutoConfirmPairScriptAndMachinesChangedScript(t *testing.T) {
	t.Parallel()
	tokenScript, err := autoConfirmPairScript("https://mochy.example.com", "pair-1", "tok-abc", "ABCD-1234", 60000)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`if (window.location.origin !== expectedOrigin) return;`,
		`window.__mochyAutoPairID`,
		`/api/machines/pair/confirm`,
		`"token":"tok-abc"`,
		`mochy:pair-confirmed`,
		`resp.status === 401`,
		`1500`,
		`Date.now() >= deadline`,
		`60000`,
	} {
		if !strings.Contains(tokenScript, want) {
			t.Errorf("autoConfirmPairScript(token) missing %q", want)
		}
	}
	if strings.Contains(tokenScript, `"code":`) {
		t.Error("autoConfirmPairScript with token should send token payload, not code")
	}

	codeScript, err := autoConfirmPairScript("https://mochy.example.com", "pair-2", "", "ABCD-1234", 0)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(codeScript, `"code":"ABCD-1234"`) {
		t.Errorf("autoConfirmPairScript(code) missing code payload: %s", codeScript)
	}

	clearScript, err := clearAutoConfirmPairScript("https://mochy.example.com")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`if (window.location.origin !== expectedOrigin) return;`,
		`window.__mochyAutoPairID = '';`,
		`clearTimeout(window.__mochyAutoPairTimer);`,
	} {
		if !strings.Contains(clearScript, want) {
			t.Errorf("clearAutoConfirmPairScript missing %q", want)
		}
	}

	changedScript, err := machinesChangedScript("https://mochy.example.com")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`if (window.location.origin !== expectedOrigin) return;`,
		`mochy:machines-changed`,
		`"https://mochy.example.com"`,
	} {
		if !strings.Contains(changedScript, want) {
			t.Errorf("machinesChangedScript missing %q", want)
		}
	}
}

func TestMainFrameMatchesOriginPerOS(t *testing.T) {
	t.Parallel()
	const expected = "https://mochy.example.com/app"
	tests := []struct {
		name string
		goos string
		info *application.OriginInfo
		want bool
	}{
		{"nil info rejected", "darwin", nil, false},
		{"darwin main frame ok", "darwin", &application.OriginInfo{Origin: "https://mochy.example.com", IsMainFrame: true}, true},
		{"darwin subframe rejected", "darwin", &application.OriginInfo{Origin: "https://mochy.example.com", IsMainFrame: false}, false},
		{"darwin wrong origin rejected", "darwin", &application.OriginInfo{Origin: "https://evil.example", IsMainFrame: true}, false},
		{"windows matching TopOrigin ok despite IsMainFrame false", "windows", &application.OriginInfo{Origin: "https://mochy.example.com", TopOrigin: "https://mochy.example.com", IsMainFrame: false}, true},
		{"windows empty TopOrigin ok", "windows", &application.OriginInfo{Origin: "https://mochy.example.com", TopOrigin: "", IsMainFrame: false}, true},
		{"windows mismatched TopOrigin rejected", "windows", &application.OriginInfo{Origin: "https://mochy.example.com", TopOrigin: "https://evil.example", IsMainFrame: false}, false},
		{"linux matching origin ok despite IsMainFrame false", "linux", &application.OriginInfo{Origin: "https://mochy.example.com", IsMainFrame: false}, true},
		{"linux mismatched origin rejected", "linux", &application.OriginInfo{Origin: "https://evil.example", IsMainFrame: false}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := mainFrameMatchesOrigin(tt.goos, tt.info, expected); got != tt.want {
				t.Fatalf("mainFrameMatchesOrigin(%q, %+v) = %v, want %v", tt.goos, tt.info, got, tt.want)
			}
		})
	}
}

func TestParseFrameActionValidationAndPerOS(t *testing.T) {
	t.Parallel()
	const tok = "0123456789abcdef0123456789abcdef"
	goodDarwin := &application.OriginInfo{Origin: "https://mochy.example.com", IsMainFrame: true}

	marshal := func(a frameAction) string {
		b, err := json.Marshal(a)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	valid := marshal(frameAction{Type: frameActionMessageType, Token: tok, Action: "win-minimise"})
	if _, ok := parseFrameActionForOS("darwin", valid, "", goodDarwin); ok {
		t.Fatal("empty expectedToken must reject")
	}
	if _, ok := parseFrameActionForOS("darwin", marshal(frameAction{Type: frameActionMessageType, Token: "wrong", Action: "win-minimise"}), tok, goodDarwin); ok {
		t.Fatal("wrong token must reject")
	}
	if _, ok := parseFrameActionForOS("darwin", valid, tok, &application.OriginInfo{Origin: "https://mochy.example.com", IsMainFrame: false}); ok {
		t.Fatal("darwin subframe must reject")
	}
	if _, ok := parseFrameActionForOS("windows", valid, tok, &application.OriginInfo{Origin: "https://inner.example", TopOrigin: "https://outer.example"}); ok {
		t.Fatal("windows cross-origin subframe must reject")
	}
	if _, ok := parseFrameActionForOS("windows", valid, tok, &application.OriginInfo{Origin: "https://mochy.example.com", TopOrigin: "https://mochy.example.com"}); !ok {
		t.Fatal("windows same-origin top frame must accept")
	}
	if _, ok := parseFrameActionForOS("windows", valid, tok, nil); !ok {
		t.Fatal("windows nil originInfo (local card) with valid token must accept")
	}
	if _, ok := parseFrameActionForOS("darwin", marshal(frameAction{Type: frameActionMessageType, Token: tok, Action: "switch-mode", Mode: "invalid"}), tok, goodDarwin); ok {
		t.Fatal("invalid switch-mode value must reject")
	}
	if _, ok := parseFrameActionForOS("darwin", marshal(frameAction{Type: frameActionMessageType, Token: tok, Action: "sync-locale", LocalePref: "bad"}), tok, goodDarwin); ok {
		t.Fatal("invalid sync-locale pref must reject")
	}
	if _, ok := parseFrameActionForOS("darwin", marshal(frameAction{Type: frameActionMessageType, Token: tok, Action: "set-chrome"}), tok, goodDarwin); ok {
		t.Fatal("removed set-chrome action must reject")
	}
	if _, ok := parseFrameActionForOS("darwin", marshal(frameAction{Type: frameActionMessageType, Token: tok, Action: "exec-arbitrary"}), tok, goodDarwin); ok {
		t.Fatal("unknown frame action must reject")
	}
	for _, a := range []frameAction{
		{Type: frameActionMessageType, Token: tok, Action: "win-minimise"},
		{Type: frameActionMessageType, Token: tok, Action: "win-toggle-maximise"},
		{Type: frameActionMessageType, Token: tok, Action: "win-close"},
		{Type: frameActionMessageType, Token: tok, Action: "titlebar-doubleclick"},
		{Type: frameActionMessageType, Token: tok, Action: "sync-bg", Dark: true},
		{Type: frameActionMessageType, Token: tok, Action: "sync-locale", LocalePref: "en"},
		{Type: frameActionMessageType, Token: tok, Action: "sync-locale", LocalePref: "system"},
		{Type: frameActionMessageType, Token: tok, Action: "switch-mode", Mode: "web"},
		{Type: frameActionMessageType, Token: tok, Action: "switch-mode", Mode: "local"},
		{Type: frameActionMessageType, Token: tok, Action: "edit-server"},
		{Type: frameActionMessageType, Token: tok, Action: "toggle-executor"},
		{Type: frameActionMessageType, Token: tok, Action: "pair-executor"},
		{Type: frameActionMessageType, Token: tok, Action: "reload"},
		{Type: frameActionMessageType, Token: tok, Action: "new-window"},
		{Type: frameActionMessageType, Token: tok, Action: "open-browser"},
		{Type: frameActionMessageType, Token: tok, Action: "show-log"},
	} {
		if _, ok := parseFrameActionForOS("darwin", marshal(a), tok, goodDarwin); !ok {
			t.Errorf("valid action %+v rejected", a)
		}
	}
}

func TestWindowFrameScriptPerOS(t *testing.T) {
	t.Parallel()
	const tok = "secret-frame-token-123"
	for _, goos := range []string{"darwin", "windows", "linux"} {
		t.Run(goos, func(t *testing.T) {
			s, err := windowFrameScript(tok, frameSnapshot{
				OS:     goos,
				Mode:   modeWeb,
				WebURL: "https://mochy.example.com",
				Host:   "mochy.example.com",
			})
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{
				`window.__mochyUpdateDesktopFrame`,
				`attachShadow({ mode: 'closed' })`,
				`mochy:frame-action`,
				`wails:drag`,
				`wails:resize:`,
				`data-mochy-desktop`,
				`first-paint-theme`,
				`#ededf1`,
				`#0d0d0e`,
				`>浏览器<`,
				`Browser`,
				`sync-locale`,
				`"os":"` + goos + `"`,
			} {
				if !strings.Contains(s, want) {
					t.Errorf("windowFrameScript(%s) missing %q", goos, want)
				}
			}
			for _, forbid := range []string{
				`window.` + tok,
				`__mochyFrameToken`,
				`getBoundingClientRect`,
				`ResizeObserver`,
				`subtree: true`,
				`setProperty('--desktop-`,
				`data-mochy-chrome-aware`,
				`data-mochy-desktop-chrome`,
				`data-mochy-rail-docked`,
				`set-chrome`,
				`isPageDraggable`,
				`.workspace-island`,
			} {
				if strings.Contains(s, forbid) {
					t.Errorf("windowFrameScript(%s) must not contain %q", goos, forbid)
				}
			}
		})
	}
}
