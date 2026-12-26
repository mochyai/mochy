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
	html, script, err := renderAuthCompleteForm(action, `hf"<&1`, `ver"<&2`)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`method="POST"`,
		`action="` + action + `"`,
		`id="auth-complete-form"`,
		`data-submit-id="`,
		`name="handoff" value="hf&#34;&lt;&amp;1"`,
		`name="verifier" value="ver&#34;&lt;&amp;2"`,
		`<noscript><button type="submit">`,
		`正在完成登录…`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("auth complete form HTML missing %q", want)
		}
	}
	if strings.Contains(html, action+"?") {
		t.Fatal("action URL must not carry query parameters")
	}
	for _, want := range []string{
		`if (window.__mochyAuthSubmit === ID) return;`,
		`var f = document.getElementById('auth-complete-form');`,
		`if (!f || f.getAttribute('data-submit-id') !== ID) return;`,
		`window.__mochyAuthSubmit = ID;`,
		`f.submit();`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("auth complete submit script missing %q", want)
		}
	}
}

func TestAuthHandoffOldServerReturnsErrorAndClosesListener(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()

	mgr := newAuthHandoffManager(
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

	// Before entering ModeWeb, beginBrowserAuth must NOT invoke ack().
	acked := false
	c.beginBrowserAuth(nil, srv.URL+"/chat", "/api/auth/login?return_to=%2Fchat", func() { acked = true })
	if acked {
		t.Fatal("beginBrowserAuth invoked ack when not in ModeWeb")
	}

	c.enterMode(modeWeb, srv.URL, true)

	// 1. Start browser auth invokes ack, shows cardModeAuth; reopen-auth mints fresh attempt.
	c.beginBrowserAuth(nil, srv.URL+"/chat", "/api/auth/login?return_to=%2Fchat", func() { acked = true })
	if !acked {
		t.Fatal("beginBrowserAuth did not invoke ack on valid ModeWeb takeover")
	}
	w.mu.Lock()
	if !w.card.active || w.card.mode != cardModeAuth {
		w.mu.Unlock()
		t.Fatalf("expected cardModeAuth, got %+v", w.card)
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

	// 3. Switching to in-window auth sets controller.allowInWindowAuth; next beginBrowserAuth
	// consumes it without calling /api/auth/desktop/start.
	c.beginBrowserAuth(nil, srv.URL+"/chat", "/api/auth/login?return_to=%2Fchat", nil)
	c.handleCardAction(cardAction{Type: cardActionMessageType, Action: "in-window-auth"})
	c.mu.Lock()
	allowInWin := c.allowInWindowAuth
	c.mu.Unlock()
	if !allowInWin {
		t.Fatal("in-window-auth must set controller.allowInWindowAuth")
	}
	ackInWin := false
	c.beginBrowserAuth(nil, srv.URL+"/chat", "/api/auth/login?return_to=%2Fchat", func() { ackInWin = true })
	if !ackInWin {
		t.Fatal("beginBrowserAuth must ack when handling in-window fallback")
	}
	c.mu.Lock()
	allowAfter := c.allowInWindowAuth
	c.mu.Unlock()
	if allowAfter {
		t.Fatal("allowInWindowAuth must be cleared after single use")
	}
	mu.Lock()
	afterBypass := starts
	mu.Unlock()
	if afterBypass != 3 {
		t.Fatalf("allowInWindowAuth bypass should skip /api/auth/desktop/start; starts=%d, want 3", afterBypass)
	}

	// 4. Active pending pairing keeps return_to on the normal chat route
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
	c.beginBrowserAuth(nil, srv.URL+"/chat", "/api/auth/login?return_to=%2Fchat", nil)
	mu.Lock()
	lastRT := returnTos[len(returnTos)-1]
	mu.Unlock()
	if lastRT != srv.URL+"/chat" {
		t.Fatalf("beginBrowserAuth return_to = %q, want %q", lastRT, srv.URL+"/chat")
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
	acked := false
	c.beginBrowserAuth(nil, srvURL+"/chat", "/api/auth/login?return_to=%2Fchat", func() { acked = true })
	if !acked {
		t.Fatal("expected ack before fallback")
	}
	w.mu.Lock()
	cardActive := w.card.active
	w.mu.Unlock()
	if cardActive {
		t.Fatal("card must not remain active after start error fallback")
	}
	c.shutdown()
}

func TestControllerBeginBrowserAuthAcksWhileOpMuHeld(t *testing.T) {
	t.Parallel()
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
	c.auth.openBrowser = func(context.Context, string) error { return nil }
	c.enterMode(modeWeb, srv.URL, true)

	// Hold opMu to simulate an in-flight transition; ack must still fire immediately.
	c.opMu.Lock()
	acked := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.beginBrowserAuth(nil, srv.URL+"/chat", "/api/auth/login", func() { close(acked) })
	}()
	select {
	case <-acked:
	case <-time.After(500 * time.Millisecond):
		c.opMu.Unlock()
		t.Fatal("beginBrowserAuth did not invoke ack while opMu was held")
	}
	c.opMu.Unlock()
	<-done

	w.mu.Lock()
	gotCard := w.card.active && w.card.mode == cardModeAuth
	w.mu.Unlock()
	if !gotCard {
		t.Fatal("expected cardModeAuth after opMu released")
	}
	c.shutdown()
}

func TestRawAuthLoginBeforeNavigationSignalsRuntimeReadyBeforeAck(t *testing.T) {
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
		Type:     bridgeMsgAuthLogin,
		URL:      srv.URL + "/api/auth/login?return_to=%2Fchat",
		ReturnTo: srv.URL + "/chat",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Deliver mochy:auth-login before onNavigationFinished has fired.
	w.handleRawMessage(win, string(msg), &application.OriginInfo{Origin: srv.URL, IsMainFrame: true})

	select {
	case <-openedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("raw mochy:auth-login did not trigger browser auth")
	}
	if len(win.messages) != 1 || win.messages[0] != "wails:runtime:ready" {
		t.Fatalf("runtime ready messages = %v, want [wails:runtime:ready]", win.messages)
	}
	if len(win.scripts) == 0 || !strings.Contains(win.scripts[0], "__mochyDesktopAuthAck") {
		t.Fatalf("expected __mochyDesktopAuthAck ExecJS, got %v", win.scripts)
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

	// Duplicate automatic beginBrowserAuth from winB while cardModeAuth is active
	// must NOT cancel the active loopback listener, open a second browser tab, or
	// overwrite c.authWin (winA must stay the auth target).
	ackedDup := false
	c.beginBrowserAuth(winB, srv.URL+"/chat", loginURL, func() { ackedDup = true })
	if !ackedDup {
		t.Fatal("duplicate beginBrowserAuth should still ack immediately")
	}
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

	// Switching to in-window auth scopes the one-shot permit to winA:
	// winB cannot steal winA's permit, winA matches even with uppercase host/scheme,
	// and consuming winA's permit also clears c.allowInWindowAuth (no leak to next login).
	c.handleCardAction(cardAction{Type: cardActionMessageType, Action: "in-window-auth"})
	if !w.interceptLoginNavigation(winB, http.MethodGet, loginURL, true) {
		t.Fatal("winB must not steal winA's one-shot in-window fallback permit")
	}
	select {
	case <-openedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("winB navigation did not start browser auth")
	}
	// Restore clean in-window permit for winA and verify case-insensitive URL match
	// consumes both the nav permit and allowInWindowAuth.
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
	upperLoginURL := strings.Replace(loginURL, "http://", "HTTP://", 1)
	if w.interceptLoginNavigation(winA, http.MethodGet, upperLoginURL, true) {
		t.Fatal("permitted one-shot fallback URL on winA must be allowed through regardless of URL case")
	}
	c.mu.Lock()
	leakedAllow := c.allowInWindowAuth
	c.mu.Unlock()
	if leakedAllow {
		t.Fatal("consuming native in-window permit must also clear controller.allowInWindowAuth")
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
