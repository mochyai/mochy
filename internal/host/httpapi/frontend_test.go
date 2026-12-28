package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/identity/local"
)

// granting is a provider implementing identity.BrowserGrant; it grants a
// cookie unless refuse is set.
type granting struct {
	provider
	refuse error
}

func (g granting) Grant(w http.ResponseWriter, _ *http.Request) error {
	if g.refuse != nil {
		return g.refuse
	}
	http.SetCookie(w, &http.Cookie{Name: "launch", Value: "launch-cookie-secret", HttpOnly: true})
	return nil
}

var site = fstest.MapFS{
	"index.html":    {Data: []byte("<html>app</html>")},
	"assets/app.js": {Data: []byte("js")},
}

func TestHealth(t *testing.T) {
	var hits int
	before := time.Now().Unix()
	rec := serve(apiEnv{}.handler(&hits), "GET", "/api/health", false)
	var got health
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != 200 {
		t.Fatalf("GET /api/health = %d %q (%v)", rec.Code, rec.Body.String(), err)
	}
	if got.Status != "healthy" || got.Version != "abc123" || got.Timestamp < before || got.Timestamp > time.Now().Unix() {
		t.Fatalf("health %+v, want healthy, abc123 and the current unix second", got)
	}
	if hits != 0 {
		t.Fatal("health reached the API")
	}
}

func TestAPIUnknownPathIsTheAPIsAnswer(t *testing.T) {
	rec := serve(apiEnv{frontend: site}.handler(nil), "GET", "/api/nope", true)
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != 404 || body["error"] != "NOT_FOUND" || body["message"] != "not found" {
		t.Fatalf("GET /api/nope = %d %q, want the JSON 404, never index.html", rec.Code, rec.Body.String())
	}
}

func TestFrontend(t *testing.T) {
	cases := []struct {
		name, method, path string
		idp                identity.Provider
		code               int
		body, cookie       string
	}{
		{"spa route", "GET", "/chat/abc", granting{}, 200, "<html>app</html>", "launch"},
		{"root", "GET", "/", granting{}, 200, "<html>app</html>", "launch"},
		{"index by name", "GET", "/index.html", granting{}, 200, "<html>app</html>", "launch"},
		{"asset", "GET", "/assets/app.js", granting{}, 200, "js", ""},
		{"no grant provider", "GET", "/chat/abc", provider{}, 200, "<html>app</html>", ""},
		{"grant refused", "GET", "/chat/abc", granting{refuse: identity.ErrRejected}, 403, "", ""},
		{"grant undetermined", "GET", "/chat/abc", granting{refuse: errors.New("x")}, 503, "", ""},
		{"post outside api", "POST", "/chat/abc", granting{}, 404, "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var hits int
			rec := serve(apiEnv{idp: c.idp, frontend: site}.handler(&hits), c.method, c.path, false)
			if rec.Code != c.code || (c.body != "" && rec.Body.String() != c.body) {
				t.Fatalf("%s %s = %d %q, want %d %q", c.method, c.path, rec.Code, rec.Body.String(), c.code, c.body)
			}
			var names []string
			for _, ck := range rec.Result().Cookies() {
				names = append(names, ck.Name)
			}
			if (c.cookie == "" && len(names) != 0) || (c.cookie != "" && (len(names) != 1 || names[0] != c.cookie)) {
				t.Fatalf("cookies %v, want %q", names, c.cookie)
			}
			if hits != 0 {
				t.Fatal("frontend path reached the API")
			}
		})
	}
}

func TestLaunchRouteGrantsAndRedirects(t *testing.T) {
	t.Run("grants cookie and returns same-origin redirect document with no-store", func(t *testing.T) {
		rec := serve(apiEnv{idp: granting{}, frontend: site}.handler(nil), "GET", "/api/launch?ticket=t1", false)
		if rec.Code != http.StatusOK ||
			rec.Header().Get("Cache-Control") != "no-store" ||
			rec.Header().Get("Referrer-Policy") != "no-referrer" ||
			rec.Header().Get("Content-Type") != "text/html; charset=utf-8" {
			t.Fatalf("GET /api/launch = %d ct=%q cc=%q rp=%q",
				rec.Code, rec.Header().Get("Content-Type"), rec.Header().Get("Cache-Control"), rec.Header().Get("Referrer-Policy"))
		}
		body := rec.Body.String()
		if !strings.Contains(body, `window.location.replace("/")`) {
			t.Fatalf("GET /api/launch body = %q, want window.location.replace(\"/\")", body)
		}
		cookies := rec.Result().Cookies()
		if len(cookies) != 1 || cookies[0].Name != "launch" {
			t.Fatalf("cookies = %v, want launch", cookies)
		}
		if strings.Contains(body, cookies[0].Value) || strings.Contains(body, "t1") {
			t.Fatalf("GET /api/launch body leaked cookie or ticket: %q", body)
		}
	})
	t.Run("refused grant returns 403 without cookie", func(t *testing.T) {
		rec := serve(apiEnv{idp: granting{refuse: identity.ErrRejected}, frontend: site}.handler(nil), "GET", "/api/launch", false)
		if rec.Code != http.StatusForbidden || len(rec.Result().Cookies()) != 0 {
			t.Fatalf("GET /api/launch refused = %d cookies=%v", rec.Code, rec.Result().Cookies())
		}
	})
	t.Run("non-grant provider leaves /api/launch behind auth", func(t *testing.T) {
		h := New(Config{Identity: provider{}, Rest: denyRest, Stream: denyRest, Frontend: site})
		if rec := serve(h, "GET", "/api/launch", false); rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauth GET /api/launch without BrowserGrant = %d, want 401", rec.Code)
		}
		if rec := serve(h, "GET", "/api/launch", true); rec.Code != http.StatusNotFound {
			t.Fatalf("auth GET /api/launch without BrowserGrant = %d, want 404", rec.Code)
		}
	})
}

// A window's page load hits /api/launch with a one-time ticket to commit a
// same-origin document that sets the SameSite=Strict launch cookie and then
// navigates to / via window.location.replace("/"). Both the immediate
// same-origin navigation and a subsequent reload (Sec-Fetch-Site: none) are
// served the app page, while missing/wrong cookies and spent tickets are
// refused.
func TestLaunchRedirectServesPageToAppNavigation(t *testing.T) {
	p := local.New()
	p.RequireTickets()
	srv := httptest.NewServer(apiEnv{idp: p, frontend: site}.handler(nil))
	defer srv.Close()
	navigate := func(t *testing.T, c *http.Client, path, fetchSite string, cookie *http.Cookie) (*http.Response, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Sec-Fetch-Site", fetchSite)
		req.Header.Set("Sec-Fetch-Mode", "navigate")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		resp, err := c.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp, string(body)
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar}
	ticket := p.Ticket()
	launch := "/api/launch?" + local.TicketParam + "=" + ticket

	// Step 1: GET /api/launch?ticket=<tk> returns 200 HTML and stores mochy_launch.
	resp, body := navigate(t, client, launch, "none", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `window.location.replace("/")`) {
		t.Fatalf("GET %s = %d %q, want 200 with window.location.replace(\"/\")", launch, resp.StatusCode, body)
	}
	if strings.Contains(body, ticket) || strings.Contains(body, p.LaunchToken().Reveal()) {
		t.Fatalf("GET %s body leaked ticket or launch token: %q", launch, body)
	}
	var gotCookie bool
	for _, c := range resp.Cookies() {
		if c.Name == local.CookieName {
			gotCookie = true
		}
	}
	if !gotCookie {
		t.Fatalf("GET %s did not set %s cookie: %v", launch, local.CookieName, resp.Cookies())
	}

	// Step 2: Same-origin navigation to / and subsequent reload both serve index.html.
	for _, siteHeader := range []string{"same-origin", "none"} {
		resp, body := navigate(t, client, "/", siteHeader, nil)
		if resp.StatusCode != http.StatusOK || body != "<html>app</html>" {
			t.Fatalf("GET / (Sec-Fetch-Site: %s) = %d %q, want 200 index.html", siteHeader, resp.StatusCode, body)
		}
	}

	wrong := &http.Cookie{Name: local.CookieName, Value: local.New().LaunchToken().Reveal()}
	for _, tc := range []struct {
		name, path string
		cookie     *http.Cookie
	}{
		{"no cookie", "/", nil},
		{"wrong cookie", "/", wrong},
		{"spent ticket", launch, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if resp, _ := navigate(t, srv.Client(), tc.path, "none", tc.cookie); resp.StatusCode != http.StatusForbidden || len(resp.Cookies()) != 0 {
				t.Fatalf("GET %s = %d cookies %v, want 403 and none", tc.path, resp.StatusCode, resp.Cookies())
			}
		})
	}
}

// An open /api stream request sees its ctx cancelled with cause
// http.ErrServerClosed when Drain closes.
func TestDrainCancelsAPIStreams(t *testing.T) {
	drain := make(chan struct{})
	entered, cause := make(chan struct{}), make(chan error, 1)
	stream := http.NewServeMux()
	stream.HandleFunc("GET /branches/{id}/events", func(_ http.ResponseWriter, r *http.Request) {
		close(entered)
		<-r.Context().Done()
		cause <- context.Cause(r.Context())
	})
	h := apiEnv{stream: stream, drain: drain}.handler(nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		serve(h, "GET", "/api/branches/b1/events", true)
	}()
	<-entered
	close(drain)
	<-done
	if err := <-cause; !errors.Is(err, http.ErrServerClosed) {
		t.Fatalf("cause %v, want http.ErrServerClosed", err)
	}
}

// A request to /api routes that arrives after Drain closes has its
// connection dropped: never a 5xx, and never an answer that reads as a success.
func TestDrainAbortsAPIRequestsAfterClose(t *testing.T) {
	drain := make(chan struct{})
	close(drain)
	rest := http.NewServeMux()
	rest.HandleFunc("GET /x", func(http.ResponseWriter, *http.Request) {
		t.Error("a request arriving during the drain reached the handler")
	})
	h := apiEnv{rest: rest, drain: drain}.handler(nil)
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		serve(h, "GET", "/api/x", true)
	}()
	if recovered != http.ErrAbortHandler {
		t.Fatalf("late request recovered %v, want http.ErrAbortHandler (its connection dropped)", recovered)
	}
}

// An ordinary /api request already in flight when Drain closes completes
// normally: only streams follow the drain.
func TestDrainLetsInFlightAPIRequestFinish(t *testing.T) {
	drain := make(chan struct{})
	inCtx, release, entered := make(chan context.Context, 1), make(chan struct{}), make(chan struct{})
	rest := http.NewServeMux()
	rest.HandleFunc("GET /x", func(w http.ResponseWriter, r *http.Request) {
		inCtx <- r.Context()
		close(entered)
		<-release
		writeJSON(w, http.StatusOK, map[string]string{"ok": "yes"})
	})
	h := apiEnv{rest: rest, drain: drain}.handler(nil)
	rec := make(chan *httptest.ResponseRecorder, 1)
	go func() { rec <- serve(h, "GET", "/api/x", true) }()
	ctx := <-inCtx
	<-entered
	close(drain)
	// The drain's cancel runs on its own goroutine, so give it a bounded
	// chance to reach an ordinary request it must leave alone.
	select {
	case <-ctx.Done():
		t.Fatal("the drain cancelled an ordinary in-flight request")
	case <-time.After(time.Second):
	}
	close(release)
	r := <-rec
	if r.Code != http.StatusOK || r.Body.String() != "{\"ok\":\"yes\"}\n" {
		t.Fatalf("in-flight request = %d %q, want the handler's answer", r.Code, r.Body.String())
	}
}

// An open native stream mount is released by the drain too, and late arrivals
// after drain closes have their connection dropped like every /api/ request.
func TestDrainCancelsStreamMounts(t *testing.T) {
	drain := make(chan struct{})
	entered, cause := make(chan struct{}), make(chan error, 1)
	stream := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(entered)
		<-r.Context().Done()
		cause <- context.Cause(r.Context())
	})
	streamMux := http.NewServeMux()
	streamMux.Handle("GET /branches/{id}/events", stream)
	h := New(Config{Identity: provider{}, Rest: tag("rest"), Stream: tag("stream"),
		Drain: drain, NativeStream: streamMux})
	done := make(chan struct{})
	go func() {
		defer close(done)
		serve(h, "GET", "/api/branches/b1/events", true)
	}()
	<-entered
	close(drain)
	<-done
	if err := <-cause; !errors.Is(err, http.ErrServerClosed) {
		t.Fatalf("cause %v, want http.ErrServerClosed", err)
	}
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		serve(h, "GET", "/api/branches/b1/events", true)
	}()
	if recovered != http.ErrAbortHandler {
		t.Fatalf("late native stream recovered %v, want http.ErrAbortHandler", recovered)
	}
}

// A path a native route serves with another method keeps 405 behind auth; an
// unknown /api/ path is JSON 404 (never index.html); an unrouted non-/api/ path
// reaches the frontend.
func TestFrontendLeavesMethodMismatch(t *testing.T) {
	restMux := http.NewServeMux()
	restMux.Handle("POST /branches/{id}/messages", text("m"))
	streamMux := http.NewServeMux()
	streamMux.Handle("GET /branches/{id}/events", text("sse"))
	h := New(Config{Identity: granting{}, Rest: denyRest, Stream: denyRest,
		Frontend: site, NativeRest: restMux, NativeStream: streamMux})
	if rec := serve(h, "GET", "/api/branches/b1/messages", false); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET on a POST route = %d %q, want 401", rec.Code, rec.Body.String())
	}
	if rec := serve(h, "GET", "/api/branches/b1/messages", true); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET on a POST route = %d %q, want 405", rec.Code, rec.Body.String())
	}
	if rec := serve(h, "POST", "/api/branches/b1/events", false); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated POST on a stream GET route = %d %q, want 401", rec.Code, rec.Body.String())
	}
	if rec := serve(h, "POST", "/api/branches/b1/events", true); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST on a stream GET route = %d %q, want 405", rec.Code, rec.Body.String())
	}
	if rec := serve(h, "GET", "/api/branches/b1/other", true); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown /api/ path = %d %q, want 404", rec.Code, rec.Body.String())
	}
	if rec := serve(h, "GET", "/branches/b1/other", true); rec.Code != 200 || rec.Body.String() != "<html>app</html>" {
		t.Fatalf("unrouted path = %d %q, want index.html", rec.Code, rec.Body.String())
	}
}
