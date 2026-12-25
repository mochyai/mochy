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

	"github.com/mochyai/mochy/internal/hostui"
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
	script, err := webBridgeScript("https://mochy.example.com", hostui.AccessGranted, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`if (window.location.origin !== expectedOrigin)`,
		`mochy:external-auth`,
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
	skipScript, err := webBridgeScript("https://mochy.example.com", hostui.AccessDefault, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(skipScript, `window.__mochySkipDesktopAuthHandoff = true`) || !strings.Contains(skipScript, `, true);`) {
		t.Fatalf("skipDesktopAuth script missing bypass flag: %s", skipScript)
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
	var noAuth bridgeAuthCallbacks
	// Rejected in local mode, on card, with nil origin, subframe, or wrong origin.
	if handleWebBridgeMessage(t.Context(), modeLocal, false, webURL, ui, nil, openMsg, goodOrigin, noAuth) {
		t.Fatal("must reject in local mode")
	}
	if handleWebBridgeMessage(t.Context(), modeWeb, true, webURL, ui, nil, openMsg, goodOrigin, noAuth) {
		t.Fatal("must reject while on connection card")
	}
	if handleWebBridgeMessage(t.Context(), modeWeb, false, webURL, ui, nil, openMsg, nil, noAuth) {
		t.Fatal("must reject nil originInfo")
	}
	if handleWebBridgeMessage(t.Context(), modeWeb, false, webURL, ui, nil, openMsg, &application.OriginInfo{Origin: "https://mochy.example.com", IsMainFrame: false}, noAuth) {
		t.Fatal("must reject subframe")
	}
	if handleWebBridgeMessage(t.Context(), modeWeb, false, webURL, ui, nil, openMsg, &application.OriginInfo{Origin: "https://evil.example.com", IsMainFrame: true}, noAuth) {
		t.Fatal("must reject cross-origin")
	}

	// Accepted for matching main-frame origin on darwin.
	if !handleWebBridgeMessageForOS(t.Context(), "darwin", modeWeb, false, webURL, ui, nil, openMsg, goodOrigin, noAuth) {
		t.Fatal("expected valid open message to be handled on darwin")
	}
	// Non-http(s) URL is blocked by hostui.Screen even though message is handled.
	badScheme := marshal(bridgeMessage{Type: bridgeMsgOpen, URL: "file:///etc/passwd"})
	if !handleWebBridgeMessageForOS(t.Context(), "darwin", modeWeb, false, webURL, ui, nil, badScheme, goodOrigin, noAuth) {
		t.Fatal("expected open message dispatch")
	}
	ui.mu.Lock()
	if len(ui.opened) != 1 || ui.opened[0] != "https://docs.example.com/guide" {
		t.Fatalf("opened = %v, want only https://docs.example.com/guide", ui.opened)
	}
	ui.mu.Unlock()

	// Notification dispatch delegates through hostui.Screen.
	notifyMsg := marshal(bridgeMessage{Type: bridgeMsgNotify, Title: "Done", Body: "Finished", Tag: "t1", Path: "/chat/1"})
	if !handleWebBridgeMessageForOS(t.Context(), "darwin", modeWeb, false, webURL, ui, nil, notifyMsg, goodOrigin, noAuth) {
		t.Fatal("expected notify message to be handled")
	}
	// Path traversal / cross-site notification path is blocked by hostui.Screen.
	badNotify := marshal(bridgeMessage{Type: bridgeMsgNotify, Title: "Bad", Path: "//evil.example/phish"})
	handleWebBridgeMessageForOS(t.Context(), "darwin", modeWeb, false, webURL, ui, nil, badNotify, goodOrigin, noAuth)
	ui.mu.Lock()
	if len(ui.notices) != 1 || ui.notices[0].Path != "/chat/1" || ui.notices[0].Title != "Done" {
		t.Fatalf("notices = %+v, want 1 valid notice", ui.notices)
	}
	ui.mu.Unlock()

	// Notification permission request runs asynchronously and invokes ui.
	reqMsg := marshal(bridgeMessage{Type: bridgeMsgNotifyRequest, ID: "1"})
	if !handleWebBridgeMessageForOS(t.Context(), "darwin", modeWeb, false, webURL, ui, nil, reqMsg, goodOrigin, noAuth) {
		t.Fatal("expected notify request to be handled")
	}
	<-ui.reqCh

	// Hard-reload bridge message is accepted on matching origin.
	reloadMsg := marshal(bridgeMessage{Type: bridgeMsgHardReload})
	if !handleWebBridgeMessageForOS(t.Context(), "darwin", modeWeb, false, webURL, nil, nil, reloadMsg, goodOrigin, noAuth) {
		t.Fatal("expected hard-reload message to be handled")
	}

	// mochy:auth-login validates main frame and passes returnTo + loginUrl.
	var gotRT, gotLogin string
	authCB := bridgeAuthCallbacks{
		onAuthLogin: func(rt, login string) { gotRT, gotLogin = rt, login },
	}
	authMsg := marshal(bridgeMessage{
		Type:     bridgeMsgAuthLogin,
		LoginURL: "https://mochy.example.com/api/auth/login?return_to=%2Fchat",
		ReturnTo: "https://mochy.example.com/chat",
	})
	if handleWebBridgeMessageForOS(t.Context(), "darwin", modeWeb, false, webURL, nil, nil, authMsg, &application.OriginInfo{Origin: "https://evil.example", IsMainFrame: true}, authCB) {
		t.Fatal("cross-origin mochy:auth-login must be rejected")
	}
	if !handleWebBridgeMessageForOS(t.Context(), "windows", modeWeb, false, webURL, nil, nil, authMsg, &application.OriginInfo{Origin: "https://mochy.example.com", TopOrigin: "https://mochy.example.com", IsMainFrame: false}, authCB) {
		t.Fatal("windows main-frame mochy:auth-login must be accepted")
	}
	if gotRT != "https://mochy.example.com/chat" || gotLogin != "https://mochy.example.com/api/auth/login?return_to=%2Fchat" {
		t.Fatalf("auth-login parsed (%q, %q)", gotRT, gotLogin)
	}

	// mochy:external-auth accepts external main frame and rejects same-origin / subframe.
	extCalls := 0
	extCB := bridgeAuthCallbacks{onExternalAuth: func() { extCalls++ }}
	extMsg := marshal(bridgeMessage{Type: bridgeMsgExternalAuth, URL: "https://idp.example.com/login"})
	if handleWebBridgeMessageForOS(t.Context(), "darwin", modeWeb, false, webURL, nil, nil, extMsg, goodOrigin, extCB) {
		t.Fatal("same-origin mochy:external-auth must be rejected")
	}
	if handleWebBridgeMessageForOS(t.Context(), "darwin", modeWeb, false, webURL, nil, nil, extMsg, &application.OriginInfo{Origin: "https://idp.example.com", IsMainFrame: false}, extCB) {
		t.Fatal("darwin subframe mochy:external-auth must be rejected")
	}
	if !handleWebBridgeMessageForOS(t.Context(), "darwin", modeWeb, false, webURL, nil, nil, extMsg, &application.OriginInfo{Origin: "https://idp.example.com", IsMainFrame: true}, extCB) || extCalls != 1 {
		t.Fatalf("darwin external main-frame mochy:external-auth failed: extCalls=%d", extCalls)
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
