//go:build darwin || linux || windows

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/mochyai/mochy/internal/machine/transport/wsclient"
)

const (
	authStartTimeout    = 5 * time.Second
	authCallbackTimeout = 10 * time.Minute
)

const authCallbackDoneHTML = `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Mochy</title>
<style>
  :root{color-scheme:light dark;--bg:#f6f7f9;--card:#fff;--fg:#111827;--muted:#6b7280;--border:#e5e7eb}
  @media(prefers-color-scheme:dark){:root{--bg:#0f1115;--card:#171a21;--fg:#f3f4f6;--muted:#9ca3af;--border:#2a2f3a}}
  body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;background:var(--bg);color:var(--fg);font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif;padding:24px}
  .card{max-width:360px;width:100%;background:var(--card);border:1px solid var(--border);border-radius:14px;padding:24px;text-align:center}
  h1{margin:0 0 8px;font-size:18px}p{margin:0;font-size:13.5px;color:var(--muted);line-height:1.5}
</style>
</head>
<body>
  <main class="card"><h1>已登录 Mochy</h1><p>已登录 Mochy，正在返回桌面客户端，可关闭此标签页。</p></main>
  <script>try{window.close();}catch(_){}</script>
</body>
</html>`

// authHandoffManager coordinates at most one active system-browser OIDC login
// attempt over an ephemeral 127.0.0.1 loopback listener with PKCE S256.
type authHandoffManager struct {
	http            *http.Client
	listen          func() (net.Listener, error)
	openBrowser     func(context.Context, string) error
	callbackTimeout time.Duration

	onWaiting          func(webURL string)
	onComplete         func(webURL, completeURL string)
	onFallbackInWindow func(webURL, fallbackURL string)

	mu              sync.Mutex
	cancelFn        context.CancelFunc
	done            chan struct{}
	lastWebURL      string
	lastReturnTo    string
	lastFallbackURL string
}

func newAuthHandoffManager(
	openBrowser func(context.Context, string) error,
	onWaiting func(webURL string),
	onComplete func(webURL, completeURL string),
	onFallbackInWindow func(webURL, fallbackURL string),
) *authHandoffManager {
	return &authHandoffManager{
		http:               &http.Client{Timeout: authStartTimeout},
		listen:             func() (net.Listener, error) { return net.Listen("tcp", "127.0.0.1:0") },
		openBrowser:        openBrowser,
		callbackTimeout:    authCallbackTimeout,
		onWaiting:          onWaiting,
		onComplete:         onComplete,
		onFallbackInWindow: onFallbackInWindow,
	}
}

func (m *authHandoffManager) cancel() {
	m.mu.Lock()
	cancel := m.cancelFn
	done := m.done
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

func (m *authHandoffManager) lastParams() (webURL, returnTo, fallbackURL string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lastWebURL, m.lastReturnTo, m.lastFallbackURL
}

func generatePKCE() (verifier, challenge string, err error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", "", err
	}
	verifier = base64.RawURLEncoding.EncodeToString(raw[:])
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge, nil
}

func defaultFallbackLoginURL(webURL, returnTo string) string {
	return wsclient.APIURL(webURL, "/auth/login") + "?return_to=" + url.QueryEscape(returnTo)
}

// resolveFallbackLoginURL resolves a relative or absolute fallback login URL
// against webURL, rejecting off-origin, credential-bearing, or non-http(s) URLs.
func resolveFallbackLoginURL(webURL, returnTo, rawFallback string) string {
	if returnTo == "" {
		returnTo = webURL
	}
	def := defaultFallbackLoginURL(webURL, returnTo)
	raw := strings.TrimSpace(rawFallback)
	if raw == "" {
		return def
	}
	base, err := url.Parse(webURL)
	if err != nil || base.Host == "" {
		return def
	}
	ref, err := url.Parse(raw)
	if err != nil {
		return def
	}
	u := base.ResolveReference(ref)
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || !sameOrigin(u.String(), webURL) {
		return def
	}
	return u.String()
}

// start initiates a fresh system-browser OIDC login handoff against webURL.
func (m *authHandoffManager) start(parent context.Context, webURL, returnTo, fallbackLoginURL string, fromExternalOrigin bool) error {
	m.cancel()
	if webURL == "" {
		return errors.New("empty server url")
	}
	if returnTo == "" {
		returnTo = webURL
	}
	fallbackLoginURL = resolveFallbackLoginURL(webURL, returnTo, fallbackLoginURL)

	verifier, challenge, err := generatePKCE()
	if err != nil {
		return fmt.Errorf("generate pkce: %w", err)
	}
	ln, err := m.listen()
	if err != nil {
		return fmt.Errorf("listen loopback: %w", err)
	}
	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	if !ok || tcpAddr.Port <= 0 {
		ln.Close()
		return errors.New("resolve loopback port")
	}

	authorizeURL, err := m.requestAuthorizeURL(parent, webURL, tcpAddr.Port, challenge, returnTo)
	if err != nil {
		ln.Close()
		slog.Info("desktop: browser auth handoff unavailable; falling back", "server", webURL, "external", fromExternalOrigin, "err", err)
		if !fromExternalOrigin && m.onFallbackInWindow != nil {
			m.onFallbackInWindow(webURL, fallbackLoginURL)
		}
		return nil
	}

	attemptCtx, attemptCancel := context.WithTimeout(parent, m.callbackTimeout)
	done := make(chan struct{})
	m.mu.Lock()
	m.cancelFn = attemptCancel
	m.done = done
	m.lastWebURL = webURL
	m.lastReturnTo = returnTo
	m.lastFallbackURL = fallbackLoginURL
	m.mu.Unlock()

	if m.onWaiting != nil {
		m.onWaiting(webURL)
	}

	handoffCh := make(chan string, 1)
	var once sync.Once
	mux := http.NewServeMux()
	mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		handoff := r.URL.Query().Get("handoff")
		if handoff == "" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.WriteHeader(http.StatusOK)
		if _, werr := io.WriteString(w, authCallbackDoneHTML); werr != nil {
			slog.Warn("desktop: write auth callback page", "err", werr)
		}
		once.Do(func() { handoffCh <- handoff })
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})

	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		var completedHandoff string
		func() {
			defer func() {
				m.mu.Lock()
				if m.done == done {
					m.cancelFn = nil
					m.done = nil
				}
				m.mu.Unlock()
				attemptCancel()
				close(done)
			}()
			serveDone := make(chan struct{})
			go func() {
				defer close(serveDone)
				if serr := srv.Serve(ln); serr != nil && !errors.Is(serr, http.ErrServerClosed) {
					slog.Warn("desktop: auth callback server", "err", serr)
				}
			}()
			select {
			case h := <-handoffCh:
				completedHandoff = h
			case <-attemptCtx.Done():
			}
			shutCtx, shutCancel := context.WithTimeout(context.Background(), time.Second)
			if cerr := srv.Shutdown(shutCtx); cerr != nil && !errors.Is(cerr, http.ErrServerClosed) {
				_ = srv.Close()
			}
			shutCancel()
			<-serveDone
		}()
		// Deliver completion after closing done so controller.opMu -> cancel()
		// cannot AB-BA deadlock with onComplete.
		if completedHandoff != "" && m.onComplete != nil {
			completeURL := wsclient.APIURL(webURL, "/auth/desktop/complete") +
				"?handoff=" + url.QueryEscape(completedHandoff) +
				"&verifier=" + url.QueryEscape(verifier)
			m.onComplete(webURL, completeURL)
		}
	}()

	if m.openBrowser != nil {
		if oerr := m.openBrowser(attemptCtx, authorizeURL); oerr != nil {
			slog.Warn("desktop: open browser for auth", "err", oerr)
		}
	}
	return nil
}

func (m *authHandoffManager) requestAuthorizeURL(parent context.Context, webURL string, port int, challenge, returnTo string) (string, error) {
	body, err := json.Marshal(struct {
		LoopbackPort  int    `json:"loopback_port"`
		CodeChallenge string `json:"code_challenge"`
		ReturnTo      string `json:"return_to"`
	}{
		LoopbackPort:  port,
		CodeChallenge: challenge,
		ReturnTo:      returnTo,
	})
	if err != nil {
		return "", err
	}
	reqCtx, cancel := context.WithTimeout(parent, authStartTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, wsclient.APIURL(webURL, "/auth/desktop/start"), bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := m.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("status %d", resp.StatusCode)
	}
	var out struct {
		AuthorizeURL string `json:"authorize_url"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(&out); err != nil {
		return "", err
	}
	u, err := url.Parse(out.AuthorizeURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("invalid authorize_url %q", out.AuthorizeURL)
	}
	return u.String(), nil
}

// externalMainFrameMatches validates a mochy:external-auth message from an
// external (e.g. OIDC IdP) main frame without trusting any payload from it.
func externalMainFrameMatches(goos string, info *application.OriginInfo, webURL string) bool {
	if info == nil {
		return false
	}
	if _, ok := canonicalOrigin(info.Origin); !ok {
		return false
	}
	if sameOrigin(info.Origin, webURL) {
		return false
	}
	switch goos {
	case "darwin":
		return info.IsMainFrame
	case "windows":
		return info.TopOrigin == "" || sameOrigin(info.TopOrigin, info.Origin)
	case "linux":
		return true
	default:
		return info.IsMainFrame
	}
}
