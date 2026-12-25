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
	"net/url"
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
	var (
		mu             sync.Mutex
		gotPort        int
		gotChallenge   string
		gotReturnTo    string
		openedBrowser  string
		waitingShown   bool
		completedURLCh = make(chan string, 1)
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
		func(string) {
			mu.Lock()
			waitingShown = true
			mu.Unlock()
		},
		func(_, completeURL string) {
			completedURLCh <- completeURL
		},
		func(string, string) { t.Error("unexpected fallback to in-window") },
	)
	defer mgr.cancel()

	returnTo := srv.URL + "/chat/42#login-ok"
	if err := mgr.start(t.Context(), srv.URL, returnTo, "", false); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	port, challenge, rt, opened, waiting := gotPort, gotChallenge, gotReturnTo, openedBrowser, waitingShown
	mu.Unlock()
	if port <= 0 || len(challenge) < 43 || rt != returnTo || !waiting {
		t.Fatalf("start captured port=%d challengeLen=%d returnTo=%q waiting=%v", port, len(challenge), rt, waiting)
	}
	if !strings.Contains(opened, "desktop_attempt=att-1") {
		t.Fatalf("openedBrowser = %q", opened)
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

	// Valid callback returns 200 no-store HTML and delivers completeURL with matching PKCE verifier.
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

	var completeURL string
	select {
	case completeURL = <-completedURLCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for onComplete")
	}
	u, err := url.Parse(completeURL)
	if err != nil {
		t.Fatal(err)
	}
	if u.Path != "/api/auth/desktop/complete" || u.Query().Get("handoff") != "hf-xyz" {
		t.Fatalf("completeURL = %q", completeURL)
	}
	verifier := u.Query().Get("verifier")
	sum := sha256.Sum256([]byte(verifier))
	if got := base64.RawURLEncoding.EncodeToString(sum[:]); got != challenge {
		t.Fatalf("PKCE challenge mismatch: got %q, want %q", got, challenge)
	}
}

func TestAuthHandoffOldServerFallback(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()

	t.Run("mochy:auth-login falls back to in-window login", func(t *testing.T) {
		var gotFallback string
		mgr := newAuthHandoffManager(
			func(context.Context, string) error { t.Error("must not open browser on 404"); return nil },
			func(string) { t.Error("must not show waiting card on 404") },
			func(string, string) { t.Error("must not complete on 404") },
			func(_, fb string) { gotFallback = fb },
		)
		fb := srv.URL + "/api/auth/login?return_to=%2Fchat"
		if err := mgr.start(t.Context(), srv.URL, srv.URL+"/chat", fb, false); err != nil {
			t.Fatal(err)
		}
		if gotFallback != fb {
			t.Fatalf("fallback = %q, want %q", gotFallback, fb)
		}
	})

	t.Run("mochy:auth-login resolves relative fallback URL to absolute origin", func(t *testing.T) {
		var gotFallback string
		mgr := newAuthHandoffManager(
			func(context.Context, string) error { t.Error("must not open browser on 404"); return nil },
			func(string) { t.Error("must not show waiting card on 404") },
			func(string, string) { t.Error("must not complete on 404") },
			func(_, fb string) { gotFallback = fb },
		)
		if err := mgr.start(t.Context(), srv.URL, srv.URL+"/chat", "/api/auth/login?return_to=%2Fchat", false); err != nil {
			t.Fatal(err)
		}
		want := srv.URL + "/api/auth/login?return_to=%2Fchat"
		if gotFallback != want {
			t.Fatalf("relative fallback resolved to %q, want %q", gotFallback, want)
		}
	})

	t.Run("mochy:external-auth leaves IdP page untouched on 404", func(t *testing.T) {
		mgr := newAuthHandoffManager(
			func(context.Context, string) error { t.Error("must not open browser on 404"); return nil },
			func(string) { t.Error("must not show waiting card on 404") },
			func(string, string) { t.Error("must not complete on 404") },
			func(string, string) { t.Error("must not navigate away on external-auth 404") },
		)
		if err := mgr.start(t.Context(), srv.URL, srv.URL, "", true); err != nil {
			t.Fatal(err)
		}
	})
}

func TestControllerAuthReopenInWindowCancelAndExternalPairReturnTo(t *testing.T) {
	t.Parallel()
	var (
		mu         sync.Mutex
		starts     int
		challenges []string
		returnTos  []string
		ports      []int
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
			ports = append(ports, req.LoopbackPort)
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
	c.enterMode(modeWeb, srv.URL, true)

	// 1. Start browser auth shows cardModeAuth; reopen-auth mints a brand-new attempt.
	c.beginBrowserAuth(srv.URL+"/chat", srv.URL+"/api/auth/login?return_to=%2Fchat", false)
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

	// 3. Switching to in-window auth sets allowInWindowAuth and suppresses subsequent external-auth.
	c.beginBrowserAuth(srv.URL+"/chat", "", false)
	c.handleCardAction(cardAction{Type: cardActionMessageType, Action: "in-window-auth"})
	if !w.inWindowAuthAllowed() {
		t.Fatal("in-window-auth must set allowInWindowAuth")
	}
	c.beginBrowserAuth("", "", true)
	mu.Lock()
	afterSuppressed := starts
	mu.Unlock()
	if afterSuppressed != 3 {
		t.Fatalf("external-auth while allowInWindowAuth=true should be suppressed; starts=%d, want 3", afterSuppressed)
	}

	// 4. External-auth uses active pairing VerifyURL as return_to when pairing is in progress.
	w.setAllowInWindowAuth(false)
	pairGate := make(chan struct{})
	defer close(pairGate)
	verifyURL := srv.URL + "/devices/pair?secret=1"
	c.remote.startPair = func(context.Context, *http.Client, string, string) (*wsclient.StartedPair, error) {
		return &wsclient.StartedPair{Server: srv.URL, Resp: proto.PairStartResponse{PairID: "p", VerifyURL: verifyURL}, TTL: time.Minute}, nil
	}
	c.remote.waitPair = func(ctx context.Context, _ *http.Client, _ *wsclient.StartedPair) (proto.PairPollResponse, error) {
		select {
		case <-pairGate:
			return proto.PairPollResponse{}, context.Canceled
		case <-ctx.Done():
			return proto.PairPollResponse{}, ctx.Err()
		}
	}
	if _, err := c.remote.beginPairing(t.Context(), srv.URL, nil); err != nil {
		t.Fatal(err)
	}
	c.beginBrowserAuth("", "", true)
	mu.Lock()
	lastRT := returnTos[len(returnTos)-1]
	mu.Unlock()
	if lastRT != verifyURL {
		t.Fatalf("external-auth return_to = %q, want active pairing VerifyURL %q", lastRT, verifyURL)
	}

	c.shutdown()
}

func TestExternalMainFrameMatchesPerOS(t *testing.T) {
	t.Parallel()
	const webURL = "https://mochy.example.com"
	tests := []struct {
		name string
		goos string
		info *application.OriginInfo
		want bool
	}{
		{"nil rejected", "darwin", nil, false},
		{"same origin rejected", "darwin", &application.OriginInfo{Origin: "https://mochy.example.com", IsMainFrame: true}, false},
		{"non-http origin rejected", "linux", &application.OriginInfo{Origin: "null"}, false},
		{"darwin external main frame ok", "darwin", &application.OriginInfo{Origin: "https://accounts.google.com", IsMainFrame: true}, true},
		{"darwin external subframe rejected", "darwin", &application.OriginInfo{Origin: "https://accounts.google.com", IsMainFrame: false}, false},
		{"windows external main frame ok", "windows", &application.OriginInfo{Origin: "https://accounts.google.com", TopOrigin: "https://accounts.google.com", IsMainFrame: false}, true},
		{"windows external empty TopOrigin ok", "windows", &application.OriginInfo{Origin: "https://accounts.google.com", TopOrigin: "", IsMainFrame: false}, true},
		{"windows external mismatched TopOrigin rejected", "windows", &application.OriginInfo{Origin: "https://accounts.google.com", TopOrigin: "https://evil.example", IsMainFrame: false}, false},
		{"linux external ok despite IsMainFrame false", "linux", &application.OriginInfo{Origin: "https://accounts.google.com", IsMainFrame: false}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := externalMainFrameMatches(tt.goos, tt.info, webURL); got != tt.want {
				t.Fatalf("externalMainFrameMatches(%q, %+v) = %v, want %v", tt.goos, tt.info, got, tt.want)
			}
		})
	}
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
	c.beginBrowserAuth(srvURL+"/chat", "/api/auth/login?return_to=%2Fchat", false)
	if !w.inWindowAuthAllowed() {
		t.Fatal("start error after mochy:auth-login must fall back to in-window auth")
	}
	c.shutdown()
}
