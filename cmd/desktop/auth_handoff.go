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
	"html/template"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/machine/transport/wsclient"
)

const (
	authStartTimeout    = 5 * time.Second
	authCallbackTimeout = 10 * time.Minute
)

const authCallbackDoneCSS = `
  .status-stage {
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    text-align: center;
    gap: 14px;
    max-width: 320px;
  }
  .status-text { display: flex; flex-direction: column; align-items: center; gap: 4px; }
  .status-title { font-size: 16px; font-weight: 500; color: var(--ink); margin: 0; line-height: 1.4; }
  .status-body { font-size: 13px; color: var(--ink-3); margin: 0; line-height: 1.45; }
`

var authCallbackDoneTmpl = template.Must(template.New("auth-callback-done").Parse(`<!doctype html>
<html lang="{{.Lang}}">
<head>
<meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Mochy</title>
<style>` + hostPageBaseCSS + authCallbackDoneCSS + `</style>
</head>
<body>
  <main class="status-stage">
    <div class="brand-tile">{{.BrandMarkSVG}}</div>
    <div class="status-text">
      <h1 class="status-title">{{.Title}}</h1>
      <p class="status-body">{{.Body}}</p>
    </div>
  </main>
  <script>try{window.close();}catch(_){}</script>
</body>
</html>`))

func authCallbackHTML(loc desktopLocale) string {
	cp := copyForLocale(loc)
	var b strings.Builder
	if err := authCallbackDoneTmpl.Execute(&b, struct {
		Lang         string
		BrandMarkSVG template.HTML
		Title        string
		Body         string
	}{
		Lang:         cp.Lang,
		BrandMarkSVG: template.HTML(mochyBrandMarkSVG),
		Title:        cp.AuthDoneTitle,
		Body:         cp.AuthDoneBody,
	}); err != nil {
		slog.Warn("desktop: render auth callback page", "err", err)
	}
	return b.String()
}

// authHandoffManager coordinates at most one active system-browser OIDC login
// attempt over an ephemeral 127.0.0.1 loopback listener with PKCE S256.
type authHandoffManager struct {
	http            *http.Client
	listen          func() (net.Listener, error)
	currentLocale   func() desktopLocale
	openBrowser     func(context.Context, string) error
	callbackTimeout time.Duration
	onComplete      func(attemptID uint64, webURL, handoff, verifier string)

	mu              sync.Mutex
	nextID          uint64
	activeID        uint64
	cancelFn        context.CancelFunc
	done            chan struct{}
	lastWebURL      string
	lastReturnTo    string
	lastFallbackURL string
}

func (m *authHandoffManager) locale() desktopLocale {
	if m.currentLocale != nil {
		return m.currentLocale()
	}
	return localeEn
}

func newAuthHandoffManager(
	currentLocale func() desktopLocale,
	openBrowser func(context.Context, string) error,
	onComplete func(attemptID uint64, webURL, handoff, verifier string),
) *authHandoffManager {
	return &authHandoffManager{
		http:            &http.Client{Timeout: authStartTimeout},
		listen:          func() (net.Listener, error) { return net.Listen("tcp", "127.0.0.1:0") },
		currentLocale:   currentLocale,
		openBrowser:     openBrowser,
		callbackTimeout: authCallbackTimeout,
		onComplete:      onComplete,
	}
}

func (m *authHandoffManager) cancel() {
	m.mu.Lock()
	m.activeID = 0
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

func (m *authHandoffManager) consumeAttempt(id uint64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if id == 0 || m.activeID != id {
		return false
	}
	m.activeID = 0
	return true
}

func (m *authHandoffManager) rememberTarget(webURL, returnTo, fallbackLoginURL string) {
	if webURL == "" {
		return
	}
	if returnTo == "" {
		returnTo = webURL
	}
	fallbackLoginURL = resolveFallbackLoginURL(webURL, returnTo, fallbackLoginURL)
	m.mu.Lock()
	m.lastWebURL = webURL
	m.lastReturnTo = returnTo
	m.lastFallbackURL = fallbackLoginURL
	m.mu.Unlock()
}

func (m *authHandoffManager) lastParams() (webURL, returnTo, fallbackURL string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lastWebURL, m.lastReturnTo, m.lastFallbackURL
}

var errAuthServerUnreachable = errors.New("server unreachable")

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

// loginNavigationGuard decides whether a WebView navigation request to
// (method, rawURL, isMainFrame) should be cancelled by the host and handed off
// to system-browser OIDC login.
type loginNavigationGuard func(method, rawURL string, isMainFrame bool) bool

// matchLoginNavigationURL reports whether rawNavURL (absolute or relative to
// webURL) targets webURL's /api/auth/login endpoint (including subpath
// deployments) without desktop_attempt, returning the extracted return_to (or
// webURL) and normalized absolute login URL.
func matchLoginNavigationURL(webURL, rawNavURL string) (returnTo, loginURL string, ok bool) {
	if webURL == "" {
		return "", "", false
	}
	raw := strings.TrimSpace(rawNavURL)
	if raw == "" {
		return "", "", false
	}
	base, err := url.Parse(webURL)
	if err != nil || base.Host == "" {
		return "", "", false
	}
	expected := wsclient.APIURL(webURL, "/auth/login")
	expU, err := url.Parse(expected)
	if err != nil || expU.Host == "" {
		return "", "", false
	}
	ref, err := url.Parse(raw)
	if err != nil {
		return "", "", false
	}
	navU := base.ResolveReference(ref)
	if (navU.Scheme != "http" && navU.Scheme != "https") || navU.Host == "" || navU.User != nil {
		return "", "", false
	}
	if !sameOrigin(navU.String(), expected) || (navU.Path != expU.Path && navU.Path != "/api/auth/login") {
		return "", "", false
	}
	q := navU.Query()
	if q.Get("desktop_attempt") != "" {
		return "", "", false
	}
	ret := q.Get("return_to")
	if ret == "" {
		ret = webURL
	}
	return ret, navU.String(), true
}

func defaultFallbackLoginURL(webURL, returnTo string) string {
	return wsclient.APIURL(webURL, "/auth/login") + "?return_to=" + url.QueryEscape(returnTo)
}

// resolveReturnToURL resolves a relative or same-origin absolute return_to URL
// against webURL, falling back to webURL on invalid or off-origin inputs.
func resolveReturnToURL(webURL, rawReturnTo string) string {
	raw := strings.TrimSpace(rawReturnTo)
	if raw == "" || webURL == "" {
		return webURL
	}
	base, err := url.Parse(webURL)
	if err != nil || base.Host == "" {
		return webURL
	}
	ref, err := url.Parse(raw)
	if err != nil {
		return webURL
	}
	u := base.ResolveReference(ref)
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || !sameOrigin(u.String(), webURL) {
		return webURL
	}
	return u.String()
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
// Any failure (including a non-200 /api/auth/desktop/start reply from an older
// server) closes the ephemeral listener and returns an error so the caller can
// fall back to in-window login.
func (m *authHandoffManager) start(parent context.Context, webURL, returnTo, fallbackLoginURL string) error {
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
		return err
	}

	attemptCtx, attemptCancel := context.WithTimeout(parent, m.callbackTimeout)
	done := make(chan struct{})
	m.mu.Lock()
	m.nextID++
	attemptID := m.nextID
	m.activeID = attemptID
	m.cancelFn = attemptCancel
	m.done = done
	m.lastWebURL = webURL
	m.lastReturnTo = returnTo
	m.lastFallbackURL = fallbackLoginURL
	m.mu.Unlock()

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
		if _, werr := io.WriteString(w, authCallbackHTML(m.locale())); werr != nil {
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
		// cannot AB-BA deadlock with onComplete. Credentials stay out of URLs.
		if completedHandoff != "" && m.onComplete != nil {
			m.onComplete(attemptID, webURL, completedHandoff, verifier)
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
		return "", fmt.Errorf("%w: %w", errAuthServerUnreachable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusBadGateway || resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusGatewayTimeout {
			return "", fmt.Errorf("%w: status %d", errAuthServerUnreachable, resp.StatusCode)
		}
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

// renderAuthCompleteFormForLocale renders a minimal one-time auto-submitting
// POST form that sends handoff and verifier strictly in the request body.
func renderAuthCompleteFormForLocale(loc desktopLocale, theme, actionURL, handoff, verifier string) (string, error) {
	cp := copyForLocale(loc)
	html, err := renderLaunchPageHTML(launchPageView{
		Lang:          cp.Lang,
		Theme:         theme,
		Subtitle:      cp.AuthCompleting,
		FormAction:    actionURL,
		FormHandoff:   handoff,
		FormVerifier:  verifier,
		ContinueLabel: cp.Continue,
		InitScript:    template.JS(`document.getElementById('auth-complete-form').submit();`),
	})
	if err != nil {
		return "", fmt.Errorf("render auth complete form: %w", err)
	}
	return html, nil
}
