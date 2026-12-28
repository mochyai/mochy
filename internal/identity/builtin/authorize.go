package builtin

import (
	"bytes"
	"errors"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/identity/pkce"
)

const (
	maxAuthorizeBodyBytes = 8 << 10
	authorizeCSP          = "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; frame-ancestors 'none'"
)

type authorizePageData struct {
	ReqState string
	Error    string
	ClientID string
}

var authorizeTmpl = template.Must(template.New("authorize").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1,viewport-fit=cover">
<title>Sign in to Mochy</title>
<style>
:root{color-scheme:light dark;--canvas:#f6f6f7;--plate:#ffffff;--ink:#18181b;--ink2:#64646d;--border:rgba(24,24,27,.12);--field:#ffffff;--accent:#6d4aff;--accent-ink:#ffffff;--err-bg:rgba(220,38,38,.10);--err-ink:#b91c1c}
@media(prefers-color-scheme:dark){:root{--canvas:#111113;--plate:#1a1a1e;--ink:#f4f4f6;--ink2:#a1a1aa;--border:rgba(244,244,246,.12);--field:#141417;--accent:#8b6dff;--accent-ink:#ffffff;--err-bg:rgba(239,68,68,.16);--err-ink:#fca5a5}}
*{box-sizing:border-box}
body{margin:0;min-height:100dvh;display:grid;place-items:center;padding:20px;background:var(--canvas);color:var(--ink);font-family:-apple-system,BlinkMacSystemFont,"SF Pro Text","Segoe UI",Roboto,sans-serif;-webkit-font-smoothing:antialiased}
main{width:100%;max-width:360px;background:var(--plate);border:1px solid var(--border);border-radius:18px;padding:28px 24px;box-shadow:0 12px 32px rgba(0,0,0,.08)}
h1{margin:0 0 6px;font-size:21px;font-weight:650;letter-spacing:-.02em}
p.sub{margin:0 0 20px;font-size:14px;color:var(--ink2);line-height:1.45}
.err{margin:0 0 16px;padding:10px 12px;border-radius:10px;background:var(--err-bg);color:var(--err-ink);font-size:13.5px;line-height:1.4}
label{display:block;margin:0 0 8px;font-size:13px;font-weight:550;color:var(--ink2)}
input[type=password]{width:100%;height:44px;padding:0 13px;border-radius:11px;border:1px solid var(--border);background:var(--field);color:var(--ink);font-size:16px;outline:none}
input[type=password]:focus{border-color:var(--accent);box-shadow:0 0 0 3px color-mix(in srgb,var(--accent) 22%,transparent)}
button{margin-top:16px;width:100%;height:44px;border:0;border-radius:11px;background:var(--accent);color:var(--accent-ink);font-size:15px;font-weight:600;cursor:pointer}
button:active{opacity:.88}
</style>
</head>
<body>
<main>
<h1>Sign in to Mochy</h1>
<p class="sub">Enter your server password to continue{{if .ClientID}} to {{.ClientID}}{{end}}.</p>
{{if .Error}}<div class="err" role="alert">{{.Error}}</div>{{end}}
<form method="post">
<input type="hidden" name="req_state" value="{{.ReqState}}">
<label for="password">Password</label>
<input id="password" name="password" type="password" autocomplete="current-password" required autofocus>
<button type="submit">Continue</button>
</form>
</main>
</body>
</html>
`))

func (p *Provider) authorizeForm(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	req, err := pkce.ParseAuthRequest(r.URL.Query())
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	reqState, err := pkce.NewRandomToken()
	if err != nil {
		p.log.WarnContext(r.Context(), "builtin: mint pkce state", "err", err)
		w.Header().Set("Retry-After", retryAfterUnavailable)
		http.Error(w, "authentication unavailable", http.StatusServiceUnavailable)
		return
	}
	now := p.clock.Now()
	st, err := pkce.EncodeReq("", pkce.ReqPayload{
		ClientID:      req.ClientID,
		RedirectURI:   req.RedirectURI,
		CodeChallenge: req.CodeChallenge,
		ClientState:   req.State,
	}, now.Add(StateTTL))
	if err != nil {
		p.log.WarnContext(r.Context(), "builtin: encode pkce state", "err", err)
		w.Header().Set("Retry-After", retryAfterUnavailable)
		http.Error(w, "authentication unavailable", http.StatusServiceUnavailable)
		return
	}
	if err := p.states.Put(r.Context(), pkce.ReqKey(reqState), st, now); err != nil {
		p.log.WarnContext(r.Context(), "builtin: store pkce state", "err", err)
		w.Header().Set("Retry-After", retryAfterUnavailable)
		http.Error(w, "authentication unavailable", http.StatusServiceUnavailable)
		return
	}
	renderAuthorizePage(w, http.StatusOK, authorizePageData{
		ReqState: reqState,
		ClientID: req.ClientID,
	})
}

func allowAuthorizePost(r *http.Request, site string) bool {
	if s := strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")); s != "" &&
		!strings.EqualFold(s, "same-origin") && !strings.EqualFold(s, "none") {
		return false
	}
	o := strings.TrimSpace(r.Header.Get("Origin"))
	if o == "" || strings.EqualFold(o, "null") {
		return true
	}
	return strings.EqualFold(o, "http://"+r.Host) ||
		strings.EqualFold(o, "https://"+r.Host) ||
		(site != "" && strings.EqualFold(o, site))
}

func (p *Provider) authorizeSubmit(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !allowAuthorizePost(r, p.site) {
		http.Error(w, "cross-origin authorization rejected", http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxAuthorizeBodyBytes)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form submission", http.StatusBadRequest)
		return
	}
	reqState := r.PostFormValue("req_state")
	if reqState == "" {
		http.Error(w, "invalid or missing authorization session", http.StatusBadRequest)
		return
	}
	if wait := p.limiter.retryAfter("", p.clock.Now()); wait > 0 {
		writeAuthorizeRateLimited(w, reqState, wait)
		return
	}
	ok, wait := p.verifyPassword("", p.clock.Now(), r.PostFormValue("password"))
	if wait > 0 {
		writeAuthorizeRateLimited(w, reqState, wait)
		return
	}
	if !ok {
		renderAuthorizePage(w, http.StatusUnauthorized, authorizePageData{
			ReqState: reqState,
			Error:    "Invalid password. Please try again.",
		})
		return
	}

	now := p.clock.Now()
	st, err := p.states.Take(r.Context(), pkce.ReqKey(reqState), now)
	switch {
	case errors.Is(err, identity.ErrRejected):
		http.Error(w, "authorization session expired; please start sign-in again", http.StatusBadRequest)
		return
	case err != nil:
		p.log.WarnContext(r.Context(), "builtin: take pkce state", "err", err)
		w.Header().Set("Retry-After", retryAfterUnavailable)
		http.Error(w, "authentication unavailable", http.StatusServiceUnavailable)
		return
	}
	pkceReq, ok := pkce.DecodeReq(st)
	if !ok {
		http.Error(w, "invalid authorization state", http.StatusBadRequest)
		return
	}

	ext := identity.External{
		Issuer:  Issuer,
		Subject: Subject,
		Profile: identity.ProfileClaims{DisplayName: DisplayName},
	}
	pkce.IssueCode(w, r, pkce.IssueConfig{
		States:   p.states,
		Clock:    p.clock,
		Log:      p.log,
		Provider: "builtin",
	}, ext, pkceReq)
}

func (p *Provider) token(w http.ResponseWriter, r *http.Request) {
	pkce.ServeToken(w, r, pkce.TokenConfig{
		States:   p.states,
		Sessions: p.sessions,
		Clock:    p.clock,
		Issuer:   Issuer,
		Log:      p.log,
	})
}

func writeAuthorizeRateLimited(w http.ResponseWriter, reqState string, wait time.Duration) {
	secs := max(1, int((wait+time.Second-1)/time.Second))
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	renderAuthorizePage(w, http.StatusTooManyRequests, authorizePageData{
		ReqState: reqState,
		Error:    "Too many failed attempts. Please wait a moment and try again.",
	})
}

func renderAuthorizePage(w http.ResponseWriter, status int, data authorizePageData) {
	var buf bytes.Buffer
	if err := authorizeTmpl.Execute(&buf, data); err != nil {
		http.Error(w, "failed to render login form", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", authorizeCSP)
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "same-origin")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes()) // response write error is unrecoverable after headers
}
