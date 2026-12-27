//go:build darwin || linux || windows

package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/mochyai/mochy/internal/machine/proto"
	"github.com/mochyai/mochy/internal/machine/transport/wsclient"
)

func TestAuthHandoffFullRoundTrip(t *testing.T) {
	t.Parallel()
	type completedPayload struct {
		webURL, handoff, verifier string
	}
	var (
		mu            sync.Mutex
		gotPort       int
		gotChallenge  string
		gotReturnTo   string
		openedBrowser string
		completedCh   = make(chan completedPayload, 1)
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/auth/desktop/start" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		var req struct {
			LoopbackPort  int    `json:"loopback_port"`
			CodeChallenge string `json:"code_challenge"`
			ReturnTo      string `json:"return_to"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		mu.Lock()
		gotPort, gotChallenge, gotReturnTo = req.LoopbackPort, req.CodeChallenge, req.ReturnTo
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]string{
			"authorize_url": fmt.Sprintf("http://%s/api/auth/login?desktop_attempt=att-1", r.Host),
		})
	}))
	defer srv.Close()

	mgr := newAuthHandoffManager(
		func() desktopLocale { return localeZhCN },
		func(_ context.Context, rawURL string) error {
			mu.Lock()
			openedBrowser = rawURL
			mu.Unlock()
			return nil
		},
		func(webURL, handoff, verifier string) {
			completedCh <- completedPayload{webURL: webURL, handoff: handoff, verifier: verifier}
		},
	)
	defer mgr.cancel()

	returnTo := srv.URL + "/chat/42#login-ok"
	if err := mgr.start(t.Context(), srv.URL, returnTo, "/api/auth/login?return_to=%2Fchat"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	port, challenge, rt, opened := gotPort, gotChallenge, gotReturnTo, openedBrowser
	mu.Unlock()
	if port <= 0 || len(challenge) < 43 || rt != returnTo {
		t.Fatalf("start captured port=%d challengeLen=%d returnTo=%q", port, len(challenge), rt)
	}
	if !strings.Contains(opened, "desktop_attempt=att-1") {
		t.Fatalf("openedBrowser = %q", opened)
	}
	_, _, savedFB := mgr.lastParams()
	if savedFB != srv.URL+"/api/auth/login?return_to=%2Fchat" {
		t.Fatalf("saved relative fallback = %q, want absolute origin URL", savedFB)
	}

	// Non-callback / missing handoff requests return 204 and keep listening.
	favResp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/favicon.ico", port))
	if err != nil {
		t.Fatal(err)
	}
	favResp.Body.Close()
	if favResp.StatusCode != http.StatusNoContent {
		t.Fatalf("favicon status = %d, want 204", favResp.StatusCode)
	}
	emptyResp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/callback", port))
	if err != nil {
		t.Fatal(err)
	}
	emptyResp.Body.Close()
	if emptyResp.StatusCode != http.StatusNoContent {
		t.Fatalf("empty callback status = %d, want 204", emptyResp.StatusCode)
	}

	// Valid callback returns 200 no-store HTML and delivers (webURL, handoff, verifier)
	// directly without placing credentials in any URL.
	cbResp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/callback?handoff=hf-xyz", port))
	if err != nil {
		t.Fatal(err)
	}
	cbBody, _ := io.ReadAll(cbResp.Body)
	cbResp.Body.Close()
	if cbResp.StatusCode != http.StatusOK || cbResp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("callback status=%d cc=%q", cbResp.StatusCode, cbResp.Header.Get("Cache-Control"))
	}
	if !strings.Contains(string(cbBody), "已登录 Mochy") {
		t.Fatalf("callback body missing confirmation message: %s", cbBody)
	}

	var completed completedPayload
	select {
	case completed = <-completedCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for onComplete")
	}
	if completed.webURL != srv.URL || completed.handoff != "hf-xyz" {
		t.Fatalf("completed = %+v, want webURL=%q handoff=hf-xyz", completed, srv.URL)
	}
	sum := sha256.Sum256([]byte(completed.verifier))
	if got := base64.RawURLEncoding.EncodeToString(sum[:]); got != challenge {
		t.Fatalf("PKCE challenge mismatch: got %q, want %q", got, challenge)
	}
}

func TestRenderAuthCompleteForm(t *testing.T) {
	t.Parallel()
	const action = "https://mochy.example.com/api/auth/desktop/complete"
	html, err := renderAuthCompleteFormForLocale(localeZhCN, action, `hf"<&1`, `ver"<&2`)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`method="POST"`,
		`action="` + action + `"`,
		`id="auth-complete-form"`,
		`name="handoff" value="hf&#34;&lt;&amp;1"`,
		`name="verifier" value="ver&#34;&lt;&amp;2"`,
		`<noscript><button type="submit">`,
		`document.getElementById('auth-complete-form').submit();`,
		`正在完成登录…`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("auth complete form HTML missing %q", want)
		}
	}
	if strings.Contains(html, action+"?") {
		t.Fatal("action URL must not carry query parameters")
	}
}

func TestAuthHandoffOldServerReturnsErrorAndClosesListener(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()

	mgr := newAuthHandoffManager(
		func() desktopLocale { return localeZhCN },
		func(context.Context, string) error { t.Error("must not open browser on 404"); return nil },
		func(string, string, string) { t.Error("must not complete on 404") },
	)
	if err := mgr.start(t.Context(), srv.URL, srv.URL+"/chat", "/api/auth/login?return_to=%2Fchat"); err == nil {
		t.Fatal("expected error on 404 from /api/auth/desktop/start")
	}
}

func TestControllerAuthFlowReopenInWindowDeferredAckAndPairingReturnTo(t *testing.T) {
	t.Parallel()
	var (
		mu         sync.Mutex
		starts     int
		challenges []string
		returnTos  []string
		opened     []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/capabilities" {
			w.WriteHeader(http.StatusOK)
			return
		}
		if r.URL.Path == "/api/auth/desktop/start" {
			var req struct {
				LoopbackPort  int    `json:"loopback_port"`
				CodeChallenge string `json:"code_challenge"`
				ReturnTo      string `json:"return_to"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			starts++
			n := starts
			challenges = append(challenges, req.CodeChallenge)
			returnTos = append(returnTos, req.ReturnTo)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]string{
				"authorize_url": fmt.Sprintf("http://%s/api/auth/login?desktop_attempt=att-%d", r.Host, n),
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	st := &shellState{Mode: modeWeb, WebURL: srv.URL, ExecutorEnabled: true, AutoPairPrompted: map[string]bool{srv.URL: true}}
	c, w := newTestController(t, st, srv.URL)
	c.auth.openBrowser = func(_ context.Context, raw string) error {
		mu.Lock()
		opened = append(opened, raw)
		mu.Unlock()
		return nil
	}

	// Before entering ModeWeb, interceptLoginNavigation must NOT intercept.
	if c.interceptLoginNavigation(nil, srv.URL+"/api/auth/login?return_to=%2Fchat") {
		t.Fatal("interceptLoginNavigation intercepted when not in ModeWeb")
	}

	c.enterMode(modeWeb, srv.URL, true)

	// 1. Start browser auth shows cardModeAuth via host page URL; reopen-auth mints fresh attempt.
	c.startBrowserAuth(nil, srv.URL+"/chat", "/api/auth/login?return_to=%2Fchat", false)
	w.mu.Lock()
	if !w.card.active || w.card.mode != cardModeAuth || !strings.Contains(w.card.url, hostPagePathPrefix) {
		w.mu.Unlock()
		t.Fatalf("expected cardModeAuth with host page URL, got %+v", w.card)
	}
	w.mu.Unlock()

	c.handleCardAction(cardAction{Type: cardActionMessageType, Action: "reopen-auth"})
	mu.Lock()
	if starts != 2 || challenges[0] == challenges[1] || opened[0] == opened[1] {
		mu.Unlock()
		t.Fatalf("reopen-auth must mint fresh attempt: starts=%d challenges=%v opened=%v", starts, challenges, opened)
	}
	mu.Unlock()

	// 2. Reload on cardModeAuth cancels listener and clears waiting card cleanly.
	c.cancelAuthAndReload()
	w.mu.Lock()
	if w.card.active {
		w.mu.Unlock()
		t.Fatal("cancelAuthAndReload left card active")
	}
	w.mu.Unlock()

	// 3. Per-window one-shot permit is granted on macOS/Linux (not Windows,
	// where win.SetURL natively bypasses JS NavigateEvent) and is NOT cleared
	// by an earlier page's async onNavigationFinished firing beforehand.
	win := &fakeAppWindow{id: 11}
	c.startBrowserAuth(win, srv.URL+"/chat", "/api/auth/login?return_to=%2Fchat", false)
	c.handleCardAction(cardAction{Type: cardActionMessageType, Action: "in-window-auth"})
	c.permitInWindowNavForOS("windows", win, srv.URL)
	c.mu.Lock()
	winPermits := len(c.inWindowNavPermits)
	c.mu.Unlock()
	if winPermits != 0 {
		t.Fatalf("windows permitInWindowNavForOS stored %d permits, want 0", winPermits)
	}
	c.permitInWindowNavForOS("darwin", win, srv.URL)
	// Stale navigation finish from a previous page/card must not wipe the permit.
	w.onNavigationFinished(win)
	if c.interceptLoginNavigation(win, srv.URL+"/api/auth/login?return_to=%2Fchat") {
		t.Fatal("permitted in-window login navigation must not be intercepted")
	}
	mu.Lock()
	afterBypass := starts
	mu.Unlock()
	if afterBypass != 3 {
		t.Fatalf("in-window permit should skip /api/auth/desktop/start; starts=%d, want 3", afterBypass)
	}

	// 4. Closing a window drops any unconsumed permit for that window ID.
	c.permitInWindowNavForOS("darwin", win, srv.URL)
	w.deleteFrameToken(win)
	c.mu.Lock()
	leakedPermits := len(c.inWindowNavPermits)
	c.mu.Unlock()
	if leakedPermits != 0 {
		t.Fatalf("deleteFrameToken left %d unconsumed in-window permits", leakedPermits)
	}

	// 5. Active pending pairing keeps return_to on the normal chat route
	// (silent auto-confirm completes inside the same-origin window after login).
	pairGate := make(chan struct{})
	defer close(pairGate)
	verifyURL := srv.URL + "/chat/environments?pair=secret-tok"
	c.remote.startPair = func(context.Context, *http.Client, string, string) (*wsclient.StartedPair, error) {
		return &wsclient.StartedPair{Server: srv.URL, Resp: proto.PairStartResponse{PairID: "p", VerifyURL: verifyURL}, TTL: time.Minute}, nil
	}
	c.remote.waitPair = func(ctx context.Context, _ *http.Client, _ *wsclient.StartedPair, _ <-chan struct{}) (proto.PairPollResponse, error) {
		select {
		case <-pairGate:
			return proto.PairPollResponse{}, context.Canceled
		case <-ctx.Done():
			return proto.PairPollResponse{}, ctx.Err()
		}
	}
	c.remote.beginPairing(t.Context(), srv.URL, nil, nil)
	c.startBrowserAuth(nil, srv.URL+"/chat", "/api/auth/login?return_to=%2Fchat", false)
	mu.Lock()
	lastRT := returnTos[len(returnTos)-1]
	mu.Unlock()
	if lastRT != srv.URL+"/chat" {
		t.Fatalf("startBrowserAuth return_to = %q, want %q", lastRT, srv.URL+"/chat")
	}

	c.shutdown()
}

func TestResolveFallbackLoginURL(t *testing.T) {
	t.Parallel()
	const webURL = "https://mochy.example.com"
	const ret = "https://mochy.example.com/chat"
	def := defaultFallbackLoginURL(webURL, ret)
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{"relative path resolved", "/api/auth/login?return_to=%2Fchat", "https://mochy.example.com/api/auth/login?return_to=%2Fchat"},
		{"same-origin absolute kept", "https://mochy.example.com/api/auth/login?x=1", "https://mochy.example.com/api/auth/login?x=1"},
		{"empty uses default", "", def},
		{"off-origin absolute rejected", "https://evil.example/login", def},
		{"protocol-relative off-origin rejected", "//evil.example/login", def},
		{"non-http scheme rejected", "javascript:alert(1)", def},
		{"userinfo rejected", "https://user:pass@mochy.example.com/api/auth/login", def},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := resolveFallbackLoginURL(webURL, ret, tt.raw); got != tt.want {
				t.Fatalf("resolveFallbackLoginURL(%q) = %q, want %q", tt.raw, got, tt.want)
			}
		})
	}
}

func TestControllerBeginBrowserAuthStartErrorFallsBackInWindow(t *testing.T) {
	t.Parallel()
	const srvURL = "https://mochy.example.com"
	st := &shellState{Mode: modeWeb, WebURL: srvURL, ExecutorEnabled: true, AutoPairPrompted: map[string]bool{srvURL: true}}
	c, w := newTestController(t, st, srvURL)
	c.enterMode(modeWeb, srvURL, true)

	c.auth.listen = func() (net.Listener, error) { return nil, errors.New("listen failed") }
	c.startBrowserAuth(nil, srvURL+"/chat", "/api/auth/login?return_to=%2Fchat", false)
	w.mu.Lock()
	cardActive := w.card.active
	w.mu.Unlock()
	if cardActive {
		t.Fatal("card must not remain active after start error fallback")
	}
	c.shutdown()
}

func TestControllerRawLoginNavHandlingPerOS(t *testing.T) {
	t.Parallel()
	openedCh := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/auth/desktop/start" {
			if err := json.NewEncoder(w).Encode(map[string]string{"authorize_url": "https://idp.example.com/auth"}); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
			}
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	st := &shellState{Mode: modeWeb, WebURL: srv.URL, ExecutorEnabled: true, AutoPairPrompted: map[string]bool{srv.URL: true}}
	c, w := newTestController(t, st, srv.URL)
	c.auth.openBrowser = func(_ context.Context, raw string) error {
		openedCh <- raw
		return nil
	}
	c.enterMode(modeWeb, srv.URL, true)

	win := &fakeAppWindow{id: 19}
	w.registerFrameToken(win, "tok-19")
	msg, err := json.Marshal(bridgeMessage{
		Type: bridgeMsgAuthLogin,
		URL:  srv.URL + "/api/auth/login?return_to=%2Fchat",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Hold opMu to simulate an in-flight transition; handleRawMessage must still
	// unlock runtimeReady without blocking on opMu and never emit legacy ack JS.
	c.opMu.Lock()
	w.handleRawMessage(win, string(msg), &application.OriginInfo{Origin: srv.URL, IsMainFrame: true})
	if len(win.messages) != 1 || win.messages[0] != "wails:runtime:ready" {
		c.opMu.Unlock()
		t.Fatalf("runtime ready messages = %v, want [wails:runtime:ready]", win.messages)
	}
	if len(win.scripts) != 0 {
		c.opMu.Unlock()
		t.Fatalf("intercepted login nav must not emit legacy ack JS, got %v", win.scripts)
	}
	c.opMu.Unlock()

	select {
	case <-openedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("raw mochy:auth-login did not trigger browser auth after opMu released")
	}

	// Non-matching subpath/origin raw mochy:auth-login receives
	// __mochyAllowLoginNav ONLY on Windows (where windowsNavGuardJS runs).
	otherWin := &fakeAppWindow{id: 20}
	otherMsg, err := json.Marshal(bridgeMessage{
		Type: bridgeMsgAuthLogin,
		URL:  "https://other.example/api/auth/login",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !w.handleLoginNavMessageForOS("darwin", otherWin, string(otherMsg), &application.OriginInfo{Origin: "https://other.example", IsMainFrame: true}) {
		t.Fatal("expected darwin parseLoginNavMessage to handle message")
	}
	if len(otherWin.scripts) != 0 {
		t.Fatalf("darwin must not emit Windows-only __mochyAllowLoginNav, got %v", otherWin.scripts)
	}
	if !w.handleLoginNavMessageForOS("windows", otherWin, string(otherMsg), &application.OriginInfo{Origin: "https://other.example", TopOrigin: "https://other.example"}) {
		t.Fatal("expected windows parseLoginNavMessage to handle message")
	}
	if len(otherWin.scripts) != 1 || !strings.Contains(otherWin.scripts[0], "__mochyAllowLoginNav") || !strings.Contains(otherWin.scripts[0], "https://other.example/api/auth/login") {
		t.Fatalf("expected immediate __mochyAllowLoginNav on windows for non-matching origin, got %v", otherWin.scripts)
	}
	c.shutdown()
}

func TestMatchLoginNavigationURL(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		webURL   string
		rawURL   string
		wantOK   bool
		wantRet  string
		wantFull string
	}{
		{
			name:     "root login with return_to",
			webURL:   "https://mochy.example.com",
			rawURL:   "https://mochy.example.com/api/auth/login?return_to=%2Fchat",
			wantOK:   true,
			wantRet:  "/chat",
			wantFull: "https://mochy.example.com/api/auth/login?return_to=%2Fchat",
		},
		{
			name:     "relative login path without return_to defaults to webURL",
			webURL:   "https://mochy.example.com",
			rawURL:   "/api/auth/login",
			wantOK:   true,
			wantRet:  "https://mochy.example.com",
			wantFull: "https://mochy.example.com/api/auth/login",
		},
		{
			name:     "subpath deployment login matched",
			webURL:   "https://mochy.example.com/app",
			rawURL:   "https://mochy.example.com/app/api/auth/login?return_to=%2Fapp%2Fchat",
			wantOK:   true,
			wantRet:  "/app/chat",
			wantFull: "https://mochy.example.com/app/api/auth/login?return_to=%2Fapp%2Fchat",
		},
		{
			name:   "subpath mismatch rejected",
			webURL: "https://mochy.example.com/app",
			rawURL: "https://mochy.example.com/other/api/auth/login?return_to=%2Fchat",
			wantOK: false,
		},
		{
			name:   "desktop_attempt excluded",
			webURL: "https://mochy.example.com",
			rawURL: "https://mochy.example.com/api/auth/login?desktop_attempt=att-1",
			wantOK: false,
		},
		{
			name:   "off-origin rejected",
			webURL: "https://mochy.example.com",
			rawURL: "https://evil.example/api/auth/login",
			wantOK: false,
		},
		{
			name:   "userinfo rejected",
			webURL: "https://mochy.example.com",
			rawURL: "https://user:pass@mochy.example.com/api/auth/login",
			wantOK: false,
		},
		{
			name:   "non-login path ignored",
			webURL: "https://mochy.example.com",
			rawURL: "https://mochy.example.com/api/auth/desktop/complete",
			wantOK: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ret, full, ok := matchLoginNavigationURL(tt.webURL, tt.rawURL)
			if ok != tt.wantOK {
				t.Fatalf("matchLoginNavigationURL(%q, %q) ok=%v, want %v", tt.webURL, tt.rawURL, ok, tt.wantOK)
			}
			if !ok {
				return
			}
			if ret != tt.wantRet || full != tt.wantFull {
				t.Fatalf("matchLoginNavigationURL = (%q, %q), want (%q, %q)", ret, full, tt.wantRet, tt.wantFull)
			}
		})
	}
}

func TestInterceptLoginNavigationAndDuplicateSuppression(t *testing.T) {
	t.Parallel()
	var (
		mu     sync.Mutex
		starts int
	)
	openedCh := make(chan string, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/capabilities":
			w.WriteHeader(http.StatusOK)
		case "/api/auth/desktop/start":
			mu.Lock()
			starts++
			n := starts
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]string{
				"authorize_url": fmt.Sprintf("http://%s/api/auth/login?desktop_attempt=att-%d", r.Host, n),
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	st := &shellState{Mode: modeWeb, WebURL: srv.URL, ExecutorEnabled: true, AutoPairPrompted: map[string]bool{srv.URL: true}}
	c, w := newTestController(t, st, srv.URL)
	c.auth.openBrowser = func(_ context.Context, raw string) error {
		openedCh <- raw
		return nil
	}
	c.enterMode(modeWeb, srv.URL, true)

	winA := &fakeAppWindow{id: 31}
	winB := &fakeAppWindow{id: 32}
	loginURL := srv.URL + "/api/auth/login?return_to=%2Fchat"

	// Non-main-frame and POST requests must never be intercepted.
	if w.interceptLoginNavigation(winA, http.MethodGet, loginURL, false) {
		t.Fatal("subframe navigation must not be intercepted")
	}
	if w.interceptLoginNavigation(winA, http.MethodPost, loginURL, true) {
		t.Fatal("POST navigation must not be intercepted")
	}

	// Main-frame GET to /api/auth/login is cancelled and starts browser auth on winA.
	if !w.interceptLoginNavigation(winA, http.MethodGet, loginURL, true) {
		t.Fatal("expected main-frame GET /api/auth/login to be intercepted")
	}
	select {
	case <-openedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("intercepted login navigation did not start browser auth")
	}

	// Duplicate automatic startBrowserAuth from winB while cardModeAuth is active
	// must NOT cancel the active loopback listener, open a second browser tab, or
	// overwrite c.authWin (winA must stay the auth target).
	c.startBrowserAuth(winB, srv.URL+"/chat", loginURL, false)
	mu.Lock()
	afterDup := starts
	mu.Unlock()
	if afterDup != 1 {
		t.Fatalf("duplicate automatic trigger started %d attempts, want 1", afterDup)
	}
	c.mu.Lock()
	keptAuthWin := c.authWin
	c.mu.Unlock()
	if keptAuthWin != winA {
		t.Fatalf("duplicate trigger from winB overwrote c.authWin: got %v, want winA", keptAuthWin)
	}

	// Explicit reopen-auth forces a fresh attempt.
	c.handleCardAction(cardAction{Type: cardActionMessageType, Action: "reopen-auth"})
	select {
	case <-openedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("reopen-auth did not open browser")
	}
	mu.Lock()
	afterReopen := starts
	mu.Unlock()
	if afterReopen != 2 {
		t.Fatalf("reopen-auth starts = %d, want 2", afterReopen)
	}

	// Switching to in-window auth scopes the one-shot permit to winA on
	// macOS/Linux: winB cannot steal winA's permit, and winA matches even with
	// uppercase host/scheme.
	c.handleCardAction(cardAction{Type: cardActionMessageType, Action: "in-window-auth"})
	c.permitInWindowNavForOS("darwin", winA, srv.URL)
	if !w.interceptLoginNavigation(winB, http.MethodGet, loginURL, true) {
		t.Fatal("winB must not steal winA's one-shot in-window fallback permit")
	}
	select {
	case <-openedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("winB navigation did not start browser auth")
	}
	// Restore clean in-window permit for winA and verify case-insensitive URL match
	// consumes the one-shot permit cleanly.
	c.cancelAuthAndReload()
	if !w.interceptLoginNavigation(winA, http.MethodGet, loginURL, true) {
		t.Fatal("expected winA login interception")
	}
	select {
	case <-openedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("winA login did not start browser auth")
	}
	c.handleCardAction(cardAction{Type: cardActionMessageType, Action: "in-window-auth"})
	c.permitInWindowNavForOS("darwin", winA, srv.URL)
	upperLoginURL := strings.Replace(loginURL, "http://", "HTTP://", 1)
	if w.interceptLoginNavigation(winA, http.MethodGet, upperLoginURL, true) {
		t.Fatal("permitted one-shot fallback URL on winA must be allowed through regardless of URL case")
	}

	// Subsequent login navigation on winA after consumed permit triggers browser auth again.
	if !w.interceptLoginNavigation(winA, http.MethodGet, loginURL, true) {
		t.Fatal("subsequent login navigation after consumed permit must be intercepted again")
	}
	select {
	case <-openedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("re-armed login interception did not trigger browser auth")
	}

	// ModeLocal never intercepts.
	c.mu.Lock()
	c.activeMode = modeLocal
	c.mu.Unlock()
	if w.interceptLoginNavigation(winA, http.MethodGet, loginURL, true) {
		t.Fatal("ModeLocal must not intercept login navigation")
	}
	c.shutdown()
}
