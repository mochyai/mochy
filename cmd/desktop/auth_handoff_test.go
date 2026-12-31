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
	"github.com/mochyai/mochy/internal/testkit"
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
		func(_ uint64, webURL, handoff, verifier string) {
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
	html, err := renderAuthCompleteFormForLocale(localeZhCN, "", action, `hf"<&1`, `ver"<&2`)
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
		func(uint64, string, string, string) { t.Error("must not complete on 404") },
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
	c.presentLoginCard(nil, srv.URL+"/chat", "/api/auth/login?return_to=%2Fchat")
	c.handleCardAction(cardAction{Type: cardActionMessageType, Action: "start-auth"})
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
	c.presentLoginCard(win, srv.URL+"/chat", "/api/auth/login?return_to=%2Fchat")
	c.handleCardAction(cardAction{Type: cardActionMessageType, Action: "start-auth"})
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
	c.presentLoginCard(nil, srv.URL+"/chat", "/api/auth/login?return_to=%2Fchat")
	c.handleCardAction(cardAction{Type: cardActionMessageType, Action: "start-auth"})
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
	c.presentLoginCard(nil, srvURL+"/chat", "/api/auth/login?return_to=%2Fchat")
	c.handleCardAction(cardAction{Type: cardActionMessageType, Action: "start-auth"})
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

	testkit.Eventually(t, "raw mochy:auth-login presents sign-in card without opening browser", testkit.Patience, func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.card.active && w.card.mode == cardModeSignIn
	})
	select {
	case raw := <-openedCh:
		t.Fatalf("intercepted login nav must not auto-open browser before user click: %q", raw)
	default:
	}

	c.handleCardAction(cardAction{Type: cardActionMessageType, Action: "start-auth"})
	select {
	case <-openedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("start-auth did not trigger browser auth")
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

	// Main-frame GET to /api/auth/login is cancelled and lands calmly on
	// cardModeSignIn on winA without opening the system browser.
	if !w.interceptLoginNavigation(winA, http.MethodGet, loginURL, true) {
		t.Fatal("expected main-frame GET /api/auth/login to be intercepted")
	}
	testkit.Eventually(t, "winA shows cardModeSignIn", testkit.Patience, func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.card.active && w.card.mode == cardModeSignIn && w.card.target == winA
	})
	mu.Lock()
	beforeClickStarts := starts
	mu.Unlock()
	if beforeClickStarts != 0 || len(openedCh) != 0 {
		t.Fatalf("intercept must not auto-launch browser before user click: starts=%d opened=%d", beforeClickStarts, len(openedCh))
	}

	// Duplicate automatic intercept from winB while cardModeSignIn is active
	// must NOT overwrite c.authWin or launch the browser.
	c.presentLoginCard(winB, srv.URL+"/chat", loginURL)
	c.mu.Lock()
	keptAuthWin := c.authWin
	c.mu.Unlock()
	if keptAuthWin != winA {
		t.Fatalf("duplicate sign-in trigger from winB overwrote c.authWin: got %v, want winA", keptAuthWin)
	}

	// Explicit user click ("start-auth") initiates browser handoff.
	c.handleCardAction(cardAction{Type: cardActionMessageType, Action: "start-auth"})
	select {
	case <-openedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("start-auth did not open browser")
	}

	// Duplicate automatic login intercept from winB while cardModeAuth is active
	// must NOT cancel the active loopback listener, open a second browser tab, or
	// overwrite c.authWin (winA must stay the auth target).
	c.presentLoginCard(winB, srv.URL+"/chat", loginURL)
	mu.Lock()
	afterDup := starts
	mu.Unlock()
	if afterDup != 1 {
		t.Fatalf("duplicate automatic trigger started %d attempts, want 1", afterDup)
	}
	c.mu.Lock()
	keptAuthWin = c.authWin
	c.mu.Unlock()
	if keptAuthWin != winA {
		t.Fatalf("duplicate trigger from winB overwrote c.authWin: got %v, want winA", keptAuthWin)
	}

	// Explicit cancel-auth returns calmly to cardModeSignIn without opening browser.
	c.handleCardAction(cardAction{Type: cardActionMessageType, Action: "cancel-auth"})
	w.mu.Lock()
	afterCancelMode := w.card.mode
	afterCancelActive := w.card.active
	w.mu.Unlock()
	if !afterCancelActive || afterCancelMode != cardModeSignIn {
		t.Fatalf("after cancel-auth: active=%v mode=%q, want cardModeSignIn", afterCancelActive, afterCancelMode)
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
	testkit.Eventually(t, "winB intercept lands on cardModeSignIn", testkit.Patience, func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.card.active && w.card.mode == cardModeSignIn && w.card.target == winB
	})
	// Closing winB while another window remains open must clear controller's
	// sign-in card state so subsequent intercepts on winA are not dropped.
	w.handleWindowClosing(winB, false, 2, func() {}, func() {})
	testkit.Eventually(t, "closing winB clears sign-in card state", testkit.Patience, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return !c.curCard.active && c.authWin == nil
	})
	if !w.interceptLoginNavigation(winA, http.MethodGet, loginURL, true) {
		t.Fatal("expected winA login interception after winB closed")
	}
	testkit.Eventually(t, "winA re-intercept lands on cardModeSignIn", testkit.Patience, func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.card.active && w.card.mode == cardModeSignIn && w.card.target == winA
	})
	c.handleCardAction(cardAction{Type: cardActionMessageType, Action: "in-window-auth"})
	c.permitInWindowNavForOS("darwin", winA, srv.URL)
	upperLoginURL := strings.Replace(loginURL, "http://", "HTTP://", 1)
	if w.interceptLoginNavigation(winA, http.MethodGet, upperLoginURL, true) {
		t.Fatal("permitted one-shot fallback URL on winA must be allowed through regardless of URL case")
	}

	// Subsequent login navigation on winA after consumed permit lands on cardModeSignIn again.
	if !w.interceptLoginNavigation(winA, http.MethodGet, loginURL, true) {
		t.Fatal("subsequent login navigation after consumed permit must be intercepted again")
	}
	testkit.Eventually(t, "re-armed login interception lands on cardModeSignIn", testkit.Patience, func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.card.active && w.card.mode == cardModeSignIn
	})

	// ModeLocal never intercepts.
	c.mu.Lock()
	c.activeMode = modeLocal
	c.mu.Unlock()
	if w.interceptLoginNavigation(winA, http.MethodGet, loginURL, true) {
		t.Fatal("ModeLocal must not intercept login navigation")
	}
	c.shutdown()
}

func TestControllerFirstOpenWelcomeLaunchProbeCancelAndCardLocale(t *testing.T) {
	t.Parallel()

	t.Run("intercepted sign-in defers auto-pairing until auth completes, supports live locale and edit save-and-connect", func(t *testing.T) {
		t.Parallel()
		pairStarted := make(chan struct{}, 1)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/auth/desktop/start" {
				_ = json.NewEncoder(w).Encode(map[string]string{"authorize_url": "https://idp.example.com/auth"})
				return
			}
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		st := &shellState{Mode: modeWeb, WebURL: srv.URL, ExecutorEnabled: true}
		c, w := newTestController(t, st, srv.URL)
		var probedURLs []string
		var probeMu sync.Mutex
		c.probeFn = func(_ context.Context, u string) error {
			probeMu.Lock()
			probedURLs = append(probedURLs, u)
			probeMu.Unlock()
			return nil
		}
		c.remote.startPair = func(ctx context.Context, _ *http.Client, _ string, _ string) (*wsclient.StartedPair, error) {
			select {
			case pairStarted <- struct{}{}:
			default:
			}
			<-ctx.Done()
			return nil, ctx.Err()
		}
		openedCh := make(chan string, 1)
		c.auth.openBrowser = func(_ context.Context, raw string) error {
			openedCh <- raw
			return nil
		}

		// Unified enterMode probes and opens webURL without starting auto-pair before session confirmation.
		c.enterMode(modeWeb, srv.URL, true)
		select {
		case <-pairStarted:
			t.Fatal("auto-pairing must not start before authenticated session or auth completion")
		default:
		}

		// Intercepted login navigation lands on sign-in card with official wordmark heading.
		c.presentLoginCard(nil, srv.URL+"/chat", "/api/auth/login?return_to=%2Fchat")
		w.mu.Lock()
		cardModeGot := w.card.mode
		cardActive := w.card.active
		cardHTML := w.card.html
		w.mu.Unlock()
		if !cardActive || cardModeGot != cardModeSignIn || !strings.Contains(cardHTML, "brand-wordmark") || !strings.Contains(cardHTML, ">Mochy</span></h1>") {
			t.Fatalf("sign-in card = (active=%v mode=%q), want sign-in card with Mochy wordmark heading", cardActive, cardModeGot)
		}

		// Live language switch reuses syncWebLocale, updates HTML, and persists shell.json.
		c.handleCardAction(cardAction{Type: cardActionMessageType, Action: "set-locale", Locale: "en"})
		w.mu.Lock()
		enHTML := w.card.html
		w.mu.Unlock()
		if !strings.Contains(enHTML, "Continue in Browser") || !strings.Contains(enHTML, "Change server URL…") {
			t.Fatalf("set-locale en did not re-render sign-in card in English")
		}
		reloaded, err := loadOrInitShellState(c.stateDir, srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		if reloaded.Locale != "en" {
			t.Fatalf("shell.json locale after set-locale = %q, want en", reloaded.Locale)
		}

		// Editing server URL from sign-in card saves and connects immediately (unified Save & Connect).
		c.handleCardAction(cardAction{Type: cardActionMessageType, Action: "edit-server"})
		c.handleCardAction(cardAction{Type: cardActionMessageType, Action: "connect", URL: "https://selfhost.example.org"})
		probeMu.Lock()
		gotProbed := append([]string(nil), probedURLs...)
		probeMu.Unlock()
		if len(gotProbed) < 2 || gotProbed[len(gotProbed)-1] != "https://selfhost.example.org" {
			t.Fatalf("editing URL from sign-in must probe and connect immediately; probed=%v", gotProbed)
		}
		reloaded, err = loadOrInitShellState(c.stateDir, srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		if reloaded.WebURL != "https://selfhost.example.org" {
			t.Fatalf("shell.json WebURL after edit = %q, want https://selfhost.example.org", reloaded.WebURL)
		}

		// Restore default server and return to sign-in via login interception.
		c.handleCardAction(cardAction{Type: cardActionMessageType, Action: "edit-server"})
		c.handleCardAction(cardAction{Type: cardActionMessageType, Action: "restore_default"})
		c.presentLoginCard(nil, srv.URL+"/chat", "/api/auth/login?return_to=%2Fchat")

		// Clicking start-auth opens browser; cancel-auth returns cleanly to cardModeSignIn.
		c.handleCardAction(cardAction{Type: cardActionMessageType, Action: "start-auth"})
		select {
		case <-openedCh:
		case <-time.After(2 * time.Second):
			t.Fatal("start-auth did not open browser")
		}
		c.handleCardAction(cardAction{Type: cardActionMessageType, Action: "cancel-auth"})
		w.mu.Lock()
		backMode := w.card.mode
		backHTML := w.card.html
		w.mu.Unlock()
		if backMode != cardModeSignIn || !strings.Contains(backHTML, "Continue in Browser") {
			t.Fatalf("cancel-auth returned mode=%q, want cardModeSignIn in English", backMode)
		}
		select {
		case <-pairStarted:
			t.Fatal("auto-pairing must not start before auth completion")
		default:
		}

		// Clicking start-auth, cancelling via cancel-auth, and then receiving a
		// stale callback for the cancelled attempt must leave the user on sign-in.
		c.handleCardAction(cardAction{Type: cardActionMessageType, Action: "start-auth"})
		select {
		case <-openedCh:
		case <-time.After(2 * time.Second):
			t.Fatal("second start-auth did not open browser")
		}
		c.auth.mu.Lock()
		cancelledAttemptID := c.auth.activeID
		c.auth.mu.Unlock()
		c.handleCardAction(cardAction{Type: cardActionMessageType, Action: "cancel-auth"})
		c.handleAuthComplete(cancelledAttemptID, srv.URL, "hf-stale", "ver-stale")
		w.mu.Lock()
		stillSignIn := w.card.active && w.card.mode == cardModeSignIn
		w.mu.Unlock()
		if !stillSignIn {
			t.Fatal("stale callback after cancel-auth must not complete login")
		}

		// Completing auth submits the completion form WITHOUT starting auto-pairing
		// early; auto-pairing starts only after mochy:session-ready confirms login.
		c.handleCardAction(cardAction{Type: cardActionMessageType, Action: "start-auth"})
		select {
		case <-openedCh:
		case <-time.After(2 * time.Second):
			t.Fatal("third start-auth did not open browser")
		}
		c.auth.mu.Lock()
		liveAttemptID := c.auth.activeID
		c.auth.mu.Unlock()
		c.handleAuthComplete(liveAttemptID, srv.URL, "hf-1", "ver-1")
		select {
		case <-pairStarted:
			t.Fatal("auto-pairing must not start before mochy:session-ready confirms session")
		default:
		}
		c.handleSessionReady(srv.URL)
		select {
		case <-pairStarted:
		case <-time.After(2 * time.Second):
			t.Fatal("auto-pairing did not start after mochy:session-ready")
		}
		c.shutdown()
	})

	t.Run("single-window sign-in edit, cancel, newWindow focus, sibling recovery, and close cleanup", func(t *testing.T) {
		t.Parallel()
		const srvURL = "https://mochy.example.com"
		st := &shellState{Mode: modeWeb, WebURL: srvURL, ExecutorEnabled: true, AutoPairPrompted: map[string]bool{srvURL: true}}
		c, w := newTestController(t, st, srvURL)
		c.enterMode(modeWeb, srvURL, true)

		winA := &fakeAppWindow{id: 88}
		winB := &fakeAppWindow{id: 89}
		c.presentLoginCard(winA, srvURL+"/chat", srvURL+"/api/auth/login?return_to=%2Fchat")
		if got := w.newWindow(); got != winA || winA.shown != 1 || winA.focused != 1 {
			t.Fatalf("newWindow during single-window sign-in = (win=%v shown=%d focused=%d), want winA focused once", got, winA.shown, winA.focused)
		}

		c.handleCardAction(cardAction{Type: cardActionMessageType, Action: "edit-server"})
		w.mu.Lock()
		editSingle, editTarget, editNonce := w.card.single, w.card.target, w.card.nonce
		w.mu.Unlock()
		if !editSingle || editTarget != winA {
			t.Fatalf("edit-server from single-window sign-in = (single=%v target=%v), want (true, winA)", editSingle, editTarget)
		}

		// Sibling window B hitting /api/auth/login while winA is editing must NOT
		// clobber winA's edit card, and must be queued for recovery on session-ready.
		c.presentLoginCard(winB, "/chat/42", srvURL+"/api/auth/login?return_to=%2Fchat%2F42")
		w.mu.Lock()
		afterSiblingMode, afterSiblingNonce, afterSiblingTarget := w.card.mode, w.card.nonce, w.card.target
		w.mu.Unlock()
		if afterSiblingMode != cardModeEdit || afterSiblingNonce != editNonce || afterSiblingTarget != winA {
			t.Fatalf("sibling login clobbered winA edit card: mode=%q nonce=%q target=%v", afterSiblingMode, afterSiblingNonce, afterSiblingTarget)
		}
		if !c.needsSessionReady(srvURL) {
			t.Fatal("needsSessionReady must be true while sibling windows await auth recovery")
		}
		c.handleSessionReady(srvURL)
		if c.needsSessionReady(srvURL) {
			t.Fatal("handleSessionReady must drain waiting sibling windows")
		}

		c.handleCardAction(cardAction{Type: cardActionMessageType, Action: "cancel"})
		w.mu.Lock()
		backMode, backSingle, backTarget := w.card.mode, w.card.single, w.card.target
		w.mu.Unlock()
		if backMode != cardModeSignIn || !backSingle || backTarget != winA {
			t.Fatalf("cancel edit back to sign-in = (mode=%q single=%v target=%v), want (signin, true, winA)", backMode, backSingle, backTarget)
		}

		// Closing a single-window edit card while another window remains open must
		// clear both windows.card and controller.curCard/authWin.
		c.handleCardAction(cardAction{Type: cardActionMessageType, Action: "edit-server"})
		w.handleWindowClosing(winA, false, 2, func() {}, func() {})
		testkit.Eventually(t, "closing single-window edit card clears controller card state", testkit.Patience, func() bool {
			c.mu.Lock()
			defer c.mu.Unlock()
			return !c.curCard.active && c.authWin == nil
		})
		c.shutdown()
	})

	t.Run("unreachable server on start-auth shows single-window error card", func(t *testing.T) {
		t.Parallel()
		closedSrv := httptest.NewServer(http.NotFoundHandler())
		deadURL := closedSrv.URL
		closedSrv.Close()

		st := &shellState{Mode: modeWeb, WebURL: deadURL, ExecutorEnabled: true}
		c, w := newTestController(t, st, deadURL)
		c.probeFn = func(context.Context, string) error { return nil }
		c.enterMode(modeWeb, deadURL, true)
		winA := &fakeAppWindow{id: 91}
		c.presentLoginCard(winA, deadURL+"/chat", "/api/auth/login?return_to=%2Fchat")
		c.handleCardAction(cardAction{Type: cardActionMessageType, Action: "start-auth"})

		w.mu.Lock()
		gotActive := w.card.active
		gotMode := w.card.mode
		gotSingle := w.card.single
		gotTarget := w.card.target
		w.mu.Unlock()
		if !gotActive || gotMode != cardModeError || !gotSingle || gotTarget != winA {
			t.Fatalf("unreachable start-auth card = (active=%v mode=%q single=%v target=%v), want single-window cardModeError on winA", gotActive, gotMode, gotSingle, gotTarget)
		}
		// Retrying the same server URL from single-window error card recovers that window cleanly.
		c.handleCardAction(cardAction{Type: cardActionMessageType, Action: "connect", URL: deadURL})
		w.mu.Lock()
		afterRetryActive := w.card.active
		w.mu.Unlock()
		if afterRetryActive {
			t.Fatal("retrying single-window error card when probe succeeds must clear the card")
		}
		c.shutdown()
	})

	t.Run("daily launch shows launch screen immediately and cancels in-flight probe on edit-server", func(t *testing.T) {
		t.Parallel()
		const srvURL = "https://mochy.example.com"
		st := &shellState{Mode: modeWeb, WebURL: srvURL, ExecutorEnabled: true, AutoPairPrompted: map[string]bool{srvURL: true}}
		c, w := newTestController(t, st, srvURL)

		probeStarted := make(chan struct{})
		probeCanceled := make(chan struct{})
		c.probeFn = func(ctx context.Context, _ string) error {
			close(probeStarted)
			<-ctx.Done()
			close(probeCanceled)
			return ctx.Err()
		}

		enterDone := make(chan struct{})
		go func() {
			defer close(enterDone)
			c.enterMode(modeWeb, srvURL, true)
		}()

		<-probeStarted
		w.mu.Lock()
		launchActive := w.card.active
		launchMode := w.card.mode
		w.mu.Unlock()
		if !launchActive || launchMode != cardModeLaunch {
			t.Fatalf("during daily launch probe: active=%v mode=%q, want cardModeLaunch", launchActive, launchMode)
		}

		// Clicking "Online Mode" while already probing modeWeb must NOT cancel the in-flight probe.
		c.requestSwitchMode(modeWeb)
		select {
		case <-probeCanceled:
			t.Fatal("requestSwitchMode(modeWeb) while already in modeWeb must not cancel in-flight probe")
		default:
		}

		// User clicks edit-server while probe is still in flight: probe must cancel immediately.
		c.openEditServerCard()
		select {
		case <-probeCanceled:
		case <-time.After(2 * time.Second):
			t.Fatal("openEditServerCard did not cancel in-flight probe")
		}
		<-enterDone
		w.mu.Lock()
		editMode := w.card.mode
		w.mu.Unlock()
		if editMode != cardModeEdit {
			t.Fatalf("card mode after openEditServerCard = %q, want cardModeEdit", editMode)
		}

		// Cancelling the edit card opened from cardModeLaunch must re-run enterWebLocked (probe + connect).
		reprobed := false
		c.probeFn = func(context.Context, string) error {
			reprobed = true
			return nil
		}
		c.handleCardAction(cardAction{Type: cardActionMessageType, Action: "cancel"})
		if !reprobed {
			t.Fatal("cancelling edit card opened from launch screen did not re-probe server")
		}
		w.mu.Lock()
		afterCancelActive := w.card.active
		afterCancelURL := w.webURL
		w.mu.Unlock()
		if afterCancelActive || afterCancelURL != srvURL {
			t.Fatalf("after cancelling edit from launch: cardActive=%v webURL=%q, want (false, %q)", afterCancelActive, afterCancelURL, srvURL)
		}
		c.shutdown()
	})
}
