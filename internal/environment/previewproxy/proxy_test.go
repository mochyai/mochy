package previewproxy_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/environment/app"
	environmentdata "github.com/mochyai/mochy/internal/environment/data"
	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/environment/previewproxy"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/sqlite"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

type stubDialer struct {
	addr string
}

func (d stubDialer) DialLoopback(ctx context.Context, _ execenv.Ref, _ uint16) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "tcp", d.addr)
}

type localMachineOnly struct {
	m *machinedomain.Machine
}

func (l localMachineOnly) Machine(_ context.Context, id kernel.MachineID) (*machinedomain.Machine, error) {
	if l.m.ID() != id {
		return nil, store.ErrNotFound
	}
	return l.m, nil
}

func (l localMachineOnly) OwnedMachines(_ context.Context, o kernel.OwnerID) ([]*machinedomain.Machine, error) {
	if l.m.Owner() != o {
		return nil, nil
	}
	return []*machinedomain.Machine{l.m}, nil
}

func (l localMachineOnly) MachineAt(ctx context.Context, _ store.Snapshot, id kernel.MachineID) (*machinedomain.Machine, error) {
	return l.Machine(ctx, id)
}

func (l localMachineOnly) OwnedMachinesAt(ctx context.Context, _ store.Snapshot, o kernel.OwnerID) ([]*machinedomain.Machine, error) {
	return l.OwnedMachines(ctx, o)
}

func TestOriginResolverDomainSeparation(t *testing.T) {
	t.Parallel()
	// Distinct eTLD+1 passes.
	r, err := previewproxy.NewOriginResolver(previewproxy.OriginConfig{
		Mode:          previewproxy.OriginDomain,
		PreviewDomain: "mochy-preview.net",
		SiteURLs:      []string{"https://app.mochy.dev", "https://mochy.dev:8443"},
	})
	if err != nil || !r.Enabled() || !r.SecureCookie() {
		t.Fatalf("distinct eTLD+1 failed: %+v, %v", r, err)
	}
	origin, err := r.OriginForRequest("pv123", "")
	if err != nil || origin != "https://pv123.mochy-preview.net" {
		t.Fatalf("OriginForRequest = %q, %v", origin, err)
	}
	if id, matched := r.ParseHost("pv123.mochy-preview.net"); id != "pv123" || !matched {
		t.Fatalf("ParseHost valid = %q, %v", id, matched)
	}
	if id, matched := r.ParseHost("a.b.mochy-preview.net"); id != "" || !matched {
		t.Fatalf("ParseHost nested unknown subdomain = %q, %v; want empty id + matched=true for 404", id, matched)
	}
	if _, matched := r.ParseHost("app.mochy.dev"); matched {
		t.Fatal("main site host matched preview resolver")
	}

	// Same eTLD+1 fails closed!
	for _, bad := range []string{"preview.mochy.dev", "mochy.dev", "a.b.mochy.dev"} {
		if _, err := previewproxy.NewOriginResolver(previewproxy.OriginConfig{
			Mode:          previewproxy.OriginDomain,
			PreviewDomain: bad,
			SiteURLs:      []string{"https://app.mochy.dev"},
		}); !errors.Is(err, previewproxy.ErrSameOriginPreviewDomain) {
			t.Errorf("same eTLD+1 %q err = %v, want ErrSameOriginPreviewDomain", bad, err)
		}
	}

	// Disabled mode rejects implicit inference from PreviewDomain.
	if _, err := previewproxy.NewOriginResolver(previewproxy.OriginConfig{
		Mode:          previewproxy.OriginDisabled,
		PreviewDomain: "mochy-preview.net",
	}); !errors.Is(err, previewproxy.ErrInvalidPreviewDomain) {
		t.Fatalf("disabled mode with domain err = %v, want ErrInvalidPreviewDomain", err)
	}

	// Loopback mode uses <id>.localhost:<port> and never matches bare localhost.
	lb, err := previewproxy.NewOriginResolver(previewproxy.OriginConfig{
		Mode:       previewproxy.OriginLoopback,
		ListenPort: 8080,
	})
	if err != nil || !lb.Enabled() || lb.SecureCookie() {
		t.Fatalf("loopback resolver failed: %+v, %v", lb, err)
	}
	if o, err := lb.OriginForRequest("pv1", ""); err != nil || o != "http://pv1.localhost:8080" {
		t.Fatalf("loopback OriginForRequest = %q, %v", o, err)
	}
	if _, matched := lb.ParseHost("localhost:8080"); matched {
		t.Fatal("bare localhost must belong to main app, not previewproxy")
	}
	if id, matched := lb.ParseHost("pv1.localhost:8080"); id != "pv1" || !matched {
		t.Fatalf("loopback ParseHost = %q, %v", id, matched)
	}

	// Raw non-loopback without PreviewDomain fails closed.
	dis, err := previewproxy.NewOriginResolver(previewproxy.OriginConfig{Mode: previewproxy.OriginDisabled})
	if err != nil || dis.Enabled() || dis.Mode() != previewproxy.ModeDisabled {
		t.Fatalf("disabled mode = %+v, %v", dis, err)
	}
	if _, err := dis.AuthURL(t.Context(), "pv1", "", ""); !errors.Is(err, app.ErrPreviewsDisabled) {
		t.Fatalf("disabled AuthURL err = %v, want ErrPreviewsDisabled", err)
	}
}

func TestPreviewProxyAuthHygieneSWBlockCSWSHAndBootID(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, err := sqlite.Open(ctx, "sqlite:"+t.TempDir(), []store.Migrations{environmentdata.Migrations()})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Upstream app echoes headers & sets malicious cookies/SW headers to prove proxy strips them.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Service-Worker-Allowed", "/")
		w.Header().Set("Access-Control-Allow-Credentials", "true")
		w.Header().Set("Access-Control-Allow-Origin", "https://evil.example")
		w.Header().Add("Set-Cookie", "app_sid=ok; Domain=localhost; Path=/")
		w.Header().Add("Set-Cookie", "mochy_session=stolen; Path=/")
		w.Header().Add("Set-Cookie", "__Host-mochy_preview=forged; Path=/")
		w.Header().Set("X-Seen-Auth", r.Header.Get("Authorization"))
		w.Header().Set("X-Seen-Cookie", r.Header.Get("Cookie"))
		w.Header().Set("X-Seen-FwdUser", r.Header.Get("X-Forwarded-User"))
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "hello-preview")
	}))
	defer upstream.Close()
	upstreamAddr := strings.TrimPrefix(upstream.URL, "http://")

	clk := logicalclock.New(time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC))
	resolver, err := previewproxy.NewOriginResolver(previewproxy.OriginConfig{
		Mode:       previewproxy.OriginLoopback,
		ListenPort: 8080,
	})
	if err != nil {
		t.Fatal(err)
	}
	prevRepo := environmentdata.NewPreviewsRepo(db)
	ms := localMachineOnly{m: machinedomain.RestoreMachine(machinedomain.MachineSnapshot{
		ID: "m-local", Owner: "alice", Origin: machinedomain.OriginLocal,
	})}
	previews := app.NewPreviews(app.PreviewsConfig{
		DB:             db,
		Store:          prevRepo,
		Machines:       ms,
		SelfListenPort: 8080,
		AuthURL:        resolver.AuthURL,
		Clock:          clk,
	})

	alice := kernel.Principal{Owner: "alice"}
	grant, err := previews.Create(ctx, alice, app.CreatePreviewReq{
		TargetKind: domain.TargetLocalHost, MachineID: "m-local", Port: 5173, InitialPath: "/app",
	})
	if err != nil {
		t.Fatal(err)
	}
	openRes, err := previews.MintOpenTicket(ctx, alice, grant.ID, "", time.Time{}, "")
	if err != nil {
		t.Fatal(err)
	}
	_, nonce, _ := strings.Cut(openRes.URL, "ticket=")

	signingKey := []byte("0123456789abcdef0123456789abcdef")
	handler := previewproxy.NewHandler(previewproxy.Config{
		Resolver:    resolver,
		Previews:    previews,
		LocalDialer: stubDialer{addr: upstreamAddr},
		SigningKey:  signingKey,
		LocalBootID: "boot-process-1",
		Hints:       db.Hints(),
		Clock:       clk,
	})
	defer handler.Close()

	host := grant.ID + ".localhost:8080"
	origin := "http://" + host

	// 1. Unknown subdomain on preview namespace returns 404.
	rec404 := httptest.NewRecorder()
	req404 := httptest.NewRequest(http.MethodGet, "http://bad.sub.localhost:8080/", nil)
	req404.Host = "bad.sub.localhost:8080"
	handler.ServeHTTP(rec404, req404)
	if rec404.Code != http.StatusNotFound {
		t.Fatalf("unknown subdomain status = %d, want 404", rec404.Code)
	}

	// 2. Service-Worker: script request is hard-blocked with 403 and Vary: Service-Worker.
	recSW := httptest.NewRecorder()
	reqSW := httptest.NewRequest(http.MethodGet, origin+"/sw.js", nil)
	reqSW.Host = host
	reqSW.Header.Set("Service-Worker", "script")
	handler.ServeHTTP(recSW, reqSW)
	if recSW.Code != http.StatusForbidden || !strings.Contains(recSW.Header().Get("Vary"), "Service-Worker") {
		t.Fatalf("SW block = %d vary=%q, want 403 + Vary: Service-Worker", recSW.Code, recSW.Header().Get("Vary"))
	}

	// 3. Exchange ticket once -> 303 to /app + host-only cookie; second exchange fails 401.
	recAuth := httptest.NewRecorder()
	reqAuth := httptest.NewRequest(http.MethodGet, origin+previewproxy.AuthPath+"?ticket="+nonce, nil)
	reqAuth.Host = host
	handler.ServeHTTP(recAuth, reqAuth)
	if recAuth.Code != http.StatusSeeOther || recAuth.Header().Get("Location") != "/app" || recAuth.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("auth exchange = %d loc=%q cc=%q", recAuth.Code, recAuth.Header().Get("Location"), recAuth.Header().Get("Cache-Control"))
	}
	cookies := recAuth.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != previewproxy.CookieNameHTTP || cookies[0].Domain != "" || !cookies[0].HttpOnly {
		t.Fatalf("preview cookie = %+v", cookies)
	}
	previewCookie := cookies[0]

	recAuth2 := httptest.NewRecorder()
	reqAuth2 := httptest.NewRequest(http.MethodGet, origin+previewproxy.AuthPath+"?ticket="+nonce, nil)
	reqAuth2.Host = host
	handler.ServeHTTP(recAuth2, reqAuth2)
	if recAuth2.Code != http.StatusUnauthorized {
		t.Fatalf("replayed ticket status = %d, want 401", recAuth2.Code)
	}

	// 4. Proxied GET verifies header/cookie/CORS/SW hygiene.
	recGet := httptest.NewRecorder()
	reqGet := httptest.NewRequest(http.MethodGet, origin+"/app", nil)
	reqGet.Host = host
	reqGet.AddCookie(previewCookie)
	reqGet.AddCookie(&http.Cookie{Name: "mochy_session", Value: "secret-sess"})
	reqGet.AddCookie(&http.Cookie{Name: "mochy_launch", Value: "secret-launch"})
	reqGet.AddCookie(&http.Cookie{Name: "app_cookie", Value: "keep-me"})
	reqGet.Header.Set("Authorization", "Bearer top-secret")
	reqGet.Header.Set("X-Forwarded-User", "spoofed")
	handler.ServeHTTP(recGet, reqGet)
	if recGet.Code != http.StatusOK || recGet.Body.String() != "hello-preview" {
		t.Fatalf("proxied GET = %d %q", recGet.Code, recGet.Body.String())
	}
	h := recGet.Header()
	if h.Get("X-Seen-Auth") != "" || h.Get("X-Seen-FwdUser") != "" {
		t.Fatalf("leaked auth/fwd headers: auth=%q fwd=%q", h.Get("X-Seen-Auth"), h.Get("X-Seen-FwdUser"))
	}
	if seen := h.Get("X-Seen-Cookie"); !strings.Contains(seen, "app_cookie=keep-me") ||
		strings.Contains(seen, "mochy_session") || strings.Contains(seen, "mochy_launch") || strings.Contains(seen, "mochy_preview") {
		t.Fatalf("upstream cookies improperly filtered: %q", seen)
	}
	if h.Get("Service-Worker-Allowed") != "" || !strings.Contains(h.Get("Vary"), "Service-Worker") {
		t.Fatalf("SW response headers wrong: allowed=%q vary=%q", h.Get("Service-Worker-Allowed"), h.Get("Vary"))
	}
	if h.Get("Access-Control-Allow-Credentials") != "" || h.Get("Referrer-Policy") != "same-origin" || h.Get("X-Robots-Tag") != "noindex, nofollow" {
		t.Fatalf("security headers wrong: acac=%q rp=%q robots=%q", h.Get("Access-Control-Allow-Credentials"), h.Get("Referrer-Policy"), h.Get("X-Robots-Tag"))
	}
	respCookies := recGet.Result().Cookies()
	if len(respCookies) != 1 || respCookies[0].Name != "app_sid" || respCookies[0].Domain != "" {
		t.Fatalf("sanitized response Set-Cookie = %+v, want only host-only app_sid", respCookies)
	}

	// 5. CSWSH & CSRF: mutating POST and WS upgrade with missing/"null"/wrong Origin rejected 403; matching Origin allowed.
	for _, badOrigin := range []string{"", "null", "https://evil.example"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, origin+"/api", strings.NewReader("{}"))
		req.Host = host
		req.AddCookie(previewCookie)
		if badOrigin != "" {
			req.Header.Set("Origin", badOrigin)
		}
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("POST origin=%q status = %d, want 403", badOrigin, rec.Code)
		}

		recWS := httptest.NewRecorder()
		reqWS := httptest.NewRequest(http.MethodGet, origin+"/ws", nil)
		reqWS.Host = host
		reqWS.AddCookie(previewCookie)
		reqWS.Header.Set("Connection", "Upgrade")
		reqWS.Header.Set("Upgrade", "websocket")
		if badOrigin != "" {
			reqWS.Header.Set("Origin", badOrigin)
		}
		handler.ServeHTTP(recWS, reqWS)
		if recWS.Code != http.StatusForbidden {
			t.Errorf("WS origin=%q status = %d, want 403", badOrigin, recWS.Code)
		}
	}
	recPostOK := httptest.NewRecorder()
	reqPostOK := httptest.NewRequest(http.MethodPost, origin+"/api", strings.NewReader("{}"))
	reqPostOK.Host = host
	reqPostOK.AddCookie(previewCookie)
	reqPostOK.Header.Set("Origin", origin)
	handler.ServeHTTP(recPostOK, reqPostOK)
	if recPostOK.Code != http.StatusOK {
		t.Fatalf("POST matching origin status = %d, want 200", recPostOK.Code)
	}

	// 6. Restart with same SigningKey but new LocalBootID invalidates previous local preview cookie!
	restarted := previewproxy.NewHandler(previewproxy.Config{
		Resolver:    resolver,
		Previews:    previews,
		LocalDialer: stubDialer{addr: upstreamAddr},
		SigningKey:  signingKey,
		LocalBootID: "boot-process-2",
		Clock:       clk,
	})
	defer restarted.Close()
	recRestart := httptest.NewRecorder()
	reqRestart := httptest.NewRequest(http.MethodGet, origin+"/app", nil)
	reqRestart.Host = host
	reqRestart.AddCookie(previewCookie)
	restarted.ServeHTTP(recRestart, reqRestart)
	if recRestart.Code != http.StatusUnauthorized {
		t.Fatalf("cookie from previous bootID status = %d, want 401", recRestart.Code)
	}

	// 7. Revoke synchronously invalidates same-process previewproxy cache via OnRevoke
	// even inside the 5s cache window (without waiting for WatchHints or manual InvalidatePreview).
	previews.SetOnRevoke(handler.InvalidatePreview)
	if _, err := previews.Revoke(ctx, alice, grant.ID); err != nil {
		t.Fatal(err)
	}
	recRev := httptest.NewRecorder()
	reqRev := httptest.NewRequest(http.MethodGet, origin+"/app", nil)
	reqRev.Host = host
	reqRev.AddCookie(previewCookie)
	handler.ServeHTTP(recRev, reqRev)
	if recRev.Code != http.StatusUnauthorized {
		t.Fatalf("revoked preview status = %d, want 401", recRev.Code)
	}
}

func TestPreviewProxySessionLogoutTrailingDotKeepAliveAndConcurrentClose(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, err := sqlite.Open(ctx, "sqlite:"+t.TempDir(), []store.Migrations{environmentdata.Migrations()})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var upstreamHits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "ok")
	}))
	defer upstream.Close()
	upstreamAddr := strings.TrimPrefix(upstream.URL, "http://")

	clk := logicalclock.New(time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC))
	resolver, err := previewproxy.NewOriginResolver(previewproxy.OriginConfig{
		Mode:       previewproxy.OriginLoopback,
		ListenPort: 8080,
	})
	if err != nil {
		t.Fatal(err)
	}
	prevRepo := environmentdata.NewPreviewsRepo(db)
	ms := localMachineOnly{m: machinedomain.RestoreMachine(machinedomain.MachineSnapshot{
		ID: "m-local", Owner: "alice", Origin: machinedomain.OriginLocal,
	})}
	previews := app.NewPreviews(app.PreviewsConfig{
		DB:             db,
		Store:          prevRepo,
		Machines:       ms,
		SelfListenPort: 8080,
		AuthURL:        resolver.AuthURL,
		Clock:          clk,
	})

	alice := kernel.Principal{Owner: "alice"}
	grant, err := previews.Create(ctx, alice, app.CreatePreviewReq{
		TargetKind: domain.TargetLocalHost, MachineID: "m-local", Port: 5173, InitialPath: "/",
	})
	if err != nil {
		t.Fatal(err)
	}
	openRes, err := previews.MintOpenTicket(ctx, alice, grant.ID, "sess-live", clk.Now().Add(time.Hour), "")
	if err != nil {
		t.Fatal(err)
	}
	_, nonce, _ := strings.Cut(openRes.URL, "ticket=")

	var sessionOK atomic.Bool
	sessionOK.Store(true)
	handler := previewproxy.NewHandler(previewproxy.Config{
		Resolver:    resolver,
		Previews:    previews,
		LocalDialer: stubDialer{addr: upstreamAddr},
		SigningKey:  []byte("0123456789abcdef0123456789abcdef"),
		SessionAlive: func(_ context.Context, sid string) (bool, error) {
			return sid == "sess-live" && sessionOK.Load(), nil
		},
		Hints: db.Hints(),
		Clock: clk,
	})

	host := grant.ID + ".localhost:8080"
	origin := "http://" + host

	// 1. Trailing-dot host matches preview namespace (never falls through to main app).
	if _, matched := resolver.ParseHost("evil.localhost.:8080"); !matched {
		t.Fatal("trailing-dot preview host did not match ParseHost")
	}
	recDot := httptest.NewRecorder()
	reqDot := httptest.NewRequest(http.MethodGet, "http://bad.sub.localhost.:8080/", nil)
	reqDot.Host = "bad.sub.localhost.:8080"
	handler.ServeHTTP(recDot, reqDot)
	if recDot.Code != http.StatusNotFound {
		t.Fatalf("trailing-dot unknown subdomain status = %d, want 404", recDot.Code)
	}

	// 2. Exchange ticket and make TWO consecutive HTTP requests to verify keep-alive pool reuse (no 502).
	recAuth := httptest.NewRecorder()
	reqAuth := httptest.NewRequest(http.MethodGet, origin+previewproxy.AuthPath+"?ticket="+nonce, nil)
	reqAuth.Host = host
	handler.ServeHTTP(recAuth, reqAuth)
	if recAuth.Code != http.StatusSeeOther {
		t.Fatalf("auth exchange = %d", recAuth.Code)
	}
	cookie := recAuth.Result().Cookies()[0]

	for i := range 2 {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, origin+"/hit", nil)
		req.Host = host
		req.AddCookie(cookie)
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("keep-alive request #%d status = %d, want 200", i+1, rec.Code)
		}
	}
	if upstreamHits.Load() != 2 {
		t.Fatalf("upstreamHits = %d, want 2", upstreamHits.Load())
	}

	// 3. Logout revocation: SessionAlive turning false + InvalidateSession rejects immediately
	//    even while the grant itself is still within its 5s cache TTL!
	sessionOK.Store(false)
	handler.InvalidateSession("sess-live")
	recLoggedOut := httptest.NewRecorder()
	reqLoggedOut := httptest.NewRequest(http.MethodGet, origin+"/after-logout", nil)
	reqLoggedOut.Host = host
	reqLoggedOut.AddCookie(cookie)
	handler.ServeHTTP(recLoggedOut, reqLoggedOut)
	if recLoggedOut.Code != http.StatusUnauthorized {
		t.Fatalf("logged-out session status = %d, want 401", recLoggedOut.Code)
	}

	// 4. Even without explicit InvalidateSession, advancing past sessionCacheTTL re-checks SessionAlive.
	sessionOK.Store(true)
	recAliveAgain := httptest.NewRecorder()
	reqAliveAgain := httptest.NewRequest(http.MethodGet, origin+"/alive", nil)
	reqAliveAgain.Host = host
	reqAliveAgain.AddCookie(cookie)
	handler.ServeHTTP(recAliveAgain, reqAliveAgain)
	if recAliveAgain.Code != http.StatusOK {
		t.Fatalf("re-alive session status = %d, want 200", recAliveAgain.Code)
	}
	sessionOK.Store(false)
	clk.AdvanceTo(clk.Now().Add(6 * time.Second))
	recExpiredSess := httptest.NewRecorder()
	reqExpiredSess := httptest.NewRequest(http.MethodGet, origin+"/after-ttl", nil)
	reqExpiredSess.Host = host
	reqExpiredSess.AddCookie(cookie)
	handler.ServeHTTP(recExpiredSess, reqExpiredSess)
	if recExpiredSess.Code != http.StatusUnauthorized {
		t.Fatalf("post-TTL logged-out session status = %d, want 401", recExpiredSess.Code)
	}

	// 5. Concurrent Close while requests are running must be race-free under -race.
	sessionOK.Store(true)
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, origin+"/race", nil)
			req.Host = host
			req.AddCookie(cookie)
			handler.ServeHTTP(rec, req)
		}()
	}
	handler.Close()
	wg.Wait()
}

func TestPreviewProxyInvalidateAllCancelsActiveStreamsAndWaitsWatcher(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, err := sqlite.Open(ctx, "sqlite:"+t.TempDir(), []store.Migrations{environmentdata.Migrations()})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	streamStarted := make(chan struct{})
	streamEnded := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if f, ok := w.(http.Flusher); ok {
			_, _ = io.WriteString(w, ": ready\n\n")
			f.Flush()
		}
		close(streamStarted)
		<-r.Context().Done()
		close(streamEnded)
	}))
	defer upstream.Close()
	upstreamAddr := strings.TrimPrefix(upstream.URL, "http://")

	clk := logicalclock.New(time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC))
	resolver, err := previewproxy.NewOriginResolver(previewproxy.OriginConfig{
		Mode:       previewproxy.OriginLoopback,
		ListenPort: 8080,
	})
	if err != nil {
		t.Fatal(err)
	}
	prevRepo := environmentdata.NewPreviewsRepo(db)
	ms := localMachineOnly{m: machinedomain.RestoreMachine(machinedomain.MachineSnapshot{
		ID: "m-local", Owner: "alice", Origin: machinedomain.OriginLocal,
	})}
	previews := app.NewPreviews(app.PreviewsConfig{
		DB:             db,
		Store:          prevRepo,
		Machines:       ms,
		SelfListenPort: 8080,
		AuthURL:        resolver.AuthURL,
		Clock:          clk,
	})

	alice := kernel.Principal{Owner: "alice"}
	grant, err := previews.Create(ctx, alice, app.CreatePreviewReq{
		TargetKind: domain.TargetLocalHost, MachineID: "m-local", Port: 5173, InitialPath: "/",
	})
	if err != nil {
		t.Fatal(err)
	}
	openRes, err := previews.MintOpenTicket(ctx, alice, grant.ID, "sess-1", clk.Now().Add(time.Hour), "")
	if err != nil {
		t.Fatal(err)
	}
	_, nonce, _ := strings.Cut(openRes.URL, "ticket=")

	var timerStopped atomic.Int32
	trackedClk := &stopCountingClock{Clock: clk, stopped: &timerStopped}
	handler := previewproxy.NewHandler(previewproxy.Config{
		Resolver:     resolver,
		Previews:     previews,
		LocalDialer:  stubDialer{addr: upstreamAddr},
		SigningKey:   []byte("0123456789abcdef0123456789abcdef"),
		SessionAlive: func(_ context.Context, _ string) (bool, error) { return true, nil },
		Clock:        trackedClk,
	})
	defer handler.Close()

	host := grant.ID + ".localhost:8080"
	origin := "http://" + host

	recAuth := httptest.NewRecorder()
	reqAuth := httptest.NewRequest(http.MethodGet, origin+previewproxy.AuthPath+"?ticket="+nonce, nil)
	reqAuth.Host = host
	handler.ServeHTTP(recAuth, reqAuth)
	if recAuth.Code != http.StatusSeeOther {
		t.Fatalf("auth exchange = %d", recAuth.Code)
	}
	cookie := recAuth.Result().Cookies()[0]

	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, origin+"/events", nil)
		req.Host = host
		req.Header.Set("Accept", "text/event-stream")
		req.AddCookie(cookie)
		handler.ServeHTTP(rec, req)
	}()

	select {
	case <-streamStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for SSE stream to start")
	}

	// InvalidateAll (fired on hint resync) must cancel active streams immediately.
	handler.InvalidateAll()

	select {
	case <-serveDone:
	case <-time.After(5 * time.Second):
		t.Fatal("ServeHTTP did not return after InvalidateAll cancelled active stream")
	}
	if timerStopped.Load() == 0 {
		t.Fatal("watchLongLived did not stop its timer before ServeHTTP returned")
	}
	select {
	case <-streamEnded:
	case <-time.After(5 * time.Second):
		t.Fatal("upstream SSE connection did not close after InvalidateAll")
	}

	// After Close, new requests fail cleanly without caching stale grants.
	handler.Close()
	recClosed := httptest.NewRecorder()
	reqClosed := httptest.NewRequest(http.MethodGet, origin+"/after-close", nil)
	reqClosed.Host = host
	reqClosed.AddCookie(cookie)
	handler.ServeHTTP(recClosed, reqClosed)
	if recClosed.Code != http.StatusServiceUnavailable {
		t.Fatalf("request after Close status = %d, want 503", recClosed.Code)
	}
}

type stopCountingClock struct {
	kernel.Clock
	stopped *atomic.Int32
}

func (c *stopCountingClock) NewTimer(d time.Duration) kernel.Timer {
	return &stopCountingTimer{Timer: c.Clock.NewTimer(d), stopped: c.stopped}
}

type stopCountingTimer struct {
	kernel.Timer
	stopped *atomic.Int32
}

func (t *stopCountingTimer) Stop() bool {
	t.stopped.Add(1)
	return t.Timer.Stop()
}

type blockingPreviewStore struct {
	app.PreviewsStore
	blockID string
	entered chan struct{}
	release chan struct{}
	gets    atomic.Int32
}

func (s *blockingPreviewStore) Get(ctx context.Context, id string) (domain.PreviewGrant, error) {
	if id == s.blockID {
		if s.gets.Add(1) == 1 {
			close(s.entered)
			select {
			case <-s.release:
			case <-ctx.Done():
				return domain.PreviewGrant{}, ctx.Err()
			}
		}
	}
	return s.PreviewsStore.Get(ctx, id)
}

func TestPreviewProxyUnrelatedInvalidationDoesNotRetryInFlightLookup(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, err := sqlite.Open(ctx, "sqlite:"+t.TempDir(), []store.Migrations{environmentdata.Migrations()})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "ok-a")
	}))
	defer upstream.Close()
	upstreamAddr := strings.TrimPrefix(upstream.URL, "http://")

	clk := logicalclock.New(time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC))
	resolver, err := previewproxy.NewOriginResolver(previewproxy.OriginConfig{
		Mode:       previewproxy.OriginLoopback,
		ListenPort: 8080,
	})
	if err != nil {
		t.Fatal(err)
	}
	baseRepo := environmentdata.NewPreviewsRepo(db)
	ms := localMachineOnly{m: machinedomain.RestoreMachine(machinedomain.MachineSnapshot{
		ID: "m-local", Owner: "alice", Origin: machinedomain.OriginLocal,
	})}
	previewsSetup := app.NewPreviews(app.PreviewsConfig{
		DB:             db,
		Store:          baseRepo,
		Machines:       ms,
		SelfListenPort: 8080,
		AuthURL:        resolver.AuthURL,
		Clock:          clk,
	})
	alice := kernel.Principal{Owner: "alice"}
	grantA, err := previewsSetup.Create(ctx, alice, app.CreatePreviewReq{
		TargetKind: domain.TargetLocalHost, MachineID: "m-local", Port: 5173, InitialPath: "/",
	})
	if err != nil {
		t.Fatal(err)
	}
	grantB, err := previewsSetup.Create(ctx, alice, app.CreatePreviewReq{
		TargetKind: domain.TargetLocalHost, MachineID: "m-local", Port: 5174, InitialPath: "/",
	})
	if err != nil {
		t.Fatal(err)
	}
	openA, err := previewsSetup.MintOpenTicket(ctx, alice, grantA.ID, "", time.Time{}, "")
	if err != nil {
		t.Fatal(err)
	}
	_, nonceA, _ := strings.Cut(openA.URL, "ticket=")

	spyStore := &blockingPreviewStore{
		PreviewsStore: baseRepo,
		blockID:       grantA.ID,
		entered:       make(chan struct{}),
		release:       make(chan struct{}),
	}
	previews := app.NewPreviews(app.PreviewsConfig{
		DB:             db,
		Store:          spyStore,
		Machines:       ms,
		SelfListenPort: 8080,
		AuthURL:        resolver.AuthURL,
		Clock:          clk,
	})
	handler := previewproxy.NewHandler(previewproxy.Config{
		Resolver:    resolver,
		Previews:    previews,
		LocalDialer: stubDialer{addr: upstreamAddr},
		SigningKey:  []byte("0123456789abcdef0123456789abcdef"),
		Clock:       clk,
	})
	defer handler.Close()

	hostA := grantA.ID + ".localhost:8080"
	originA := "http://" + hostA
	recAuth := httptest.NewRecorder()
	reqAuth := httptest.NewRequest(http.MethodGet, originA+previewproxy.AuthPath+"?ticket="+nonceA, nil)
	reqAuth.Host = hostA
	handler.ServeHTTP(recAuth, reqAuth)
	if recAuth.Code != http.StatusSeeOther {
		t.Fatalf("auth exchange = %d", recAuth.Code)
	}
	cookieA := recAuth.Result().Cookies()[0]

	recA := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		reqA := httptest.NewRequest(http.MethodGet, originA+"/check", nil)
		reqA.Host = hostA
		reqA.AddCookie(cookieA)
		handler.ServeHTTP(recA, reqA)
	}()

	select {
	case <-spyStore.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for in-flight lookup of preview A")
	}

	// Invalidating unrelated preview B must not force preview A's in-flight lookup to retry.
	handler.InvalidatePreview(grantB.ID)
	close(spyStore.release)

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for preview A request to complete")
	}
	if recA.Code != http.StatusOK || recA.Body.String() != "ok-a" {
		t.Fatalf("preview A response = %d %q, want 200 ok-a", recA.Code, recA.Body.String())
	}
	if got := spyStore.gets.Load(); got != 1 {
		t.Fatalf("previews.Get(%q) calls = %d, want 1 (unrelated invalidation must not retry)", grantA.ID, got)
	}
}

func TestPreviewProxyLookupRetryExpiryReturns401WithoutDeadlock(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, err := sqlite.Open(ctx, "sqlite:"+t.TempDir(), []store.Migrations{environmentdata.Migrations()})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "ok-valid")
	}))
	defer upstream.Close()
	upstreamAddr := strings.TrimPrefix(upstream.URL, "http://")

	clk := logicalclock.New(time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC))
	resolver, err := previewproxy.NewOriginResolver(previewproxy.OriginConfig{
		Mode:       previewproxy.OriginLoopback,
		ListenPort: 8080,
	})
	if err != nil {
		t.Fatal(err)
	}
	baseRepo := environmentdata.NewPreviewsRepo(db)
	ms := localMachineOnly{m: machinedomain.RestoreMachine(machinedomain.MachineSnapshot{
		ID: "m-local", Owner: "alice", Origin: machinedomain.OriginLocal,
	})}
	previewsSetup := app.NewPreviews(app.PreviewsConfig{
		DB:             db,
		Store:          baseRepo,
		Machines:       ms,
		SelfListenPort: 8080,
		AuthURL:        resolver.AuthURL,
		Clock:          clk,
	})
	alice := kernel.Principal{Owner: "alice"}
	grantA, err := previewsSetup.Create(ctx, alice, app.CreatePreviewReq{
		TargetKind: domain.TargetLocalHost, MachineID: "m-local", Port: 5173, InitialPath: "/",
		TTL: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	grantB, err := previewsSetup.Create(ctx, alice, app.CreatePreviewReq{
		TargetKind: domain.TargetLocalHost, MachineID: "m-local", Port: 5174, InitialPath: "/",
		TTL: time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	openA, err := previewsSetup.MintOpenTicket(ctx, alice, grantA.ID, "", time.Time{}, "")
	if err != nil {
		t.Fatal(err)
	}
	_, nonceA, _ := strings.Cut(openA.URL, "ticket=")
	openB, err := previewsSetup.MintOpenTicket(ctx, alice, grantB.ID, "", time.Time{}, "")
	if err != nil {
		t.Fatal(err)
	}
	_, nonceB, _ := strings.Cut(openB.URL, "ticket=")

	spyStore := &blockingPreviewStore{
		PreviewsStore: baseRepo,
		blockID:       grantA.ID,
		entered:       make(chan struct{}),
		release:       make(chan struct{}),
	}
	previews := app.NewPreviews(app.PreviewsConfig{
		DB:             db,
		Store:          spyStore,
		Machines:       ms,
		SelfListenPort: 8080,
		AuthURL:        resolver.AuthURL,
		Clock:          clk,
	})
	handler := previewproxy.NewHandler(previewproxy.Config{
		Resolver:    resolver,
		Previews:    previews,
		LocalDialer: stubDialer{addr: upstreamAddr},
		SigningKey:  []byte("0123456789abcdef0123456789abcdef"),
		Clock:       clk,
	})
	defer handler.Close()

	exchange := func(grantID, nonce string) (*http.Cookie, string, string) {
		host := grantID + ".localhost:8080"
		origin := "http://" + host
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, origin+previewproxy.AuthPath+"?ticket="+nonce, nil)
		req.Host = host
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("auth exchange %s = %d", grantID, rec.Code)
		}
		return rec.Result().Cookies()[0], host, origin
	}
	cookieA, hostA, originA := exchange(grantA.ID, nonceA)
	cookieB, hostB, originB := exchange(grantB.ID, nonceB)

	recA := httptest.NewRecorder()
	doneA := make(chan struct{})
	go func() {
		defer close(doneA)
		reqA := httptest.NewRequest(http.MethodGet, originA+"/check", nil)
		reqA.Host = hostA
		reqA.AddCookie(cookieA)
		handler.ServeHTTP(recA, reqA)
	}()

	select {
	case <-spyStore.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for in-flight lookup of preview A")
	}

	// Invalidate preview A while its lookup is in-flight and advance the clock
	// past grantA.ExpiresAt so lookupGrant retries with a refreshed now and
	// returns (g, nil, refreshedNow, nil).
	handler.InvalidatePreview(grantA.ID)
	clk.AdvanceTo(grantA.ExpiresAt.Add(time.Second))
	close(spyStore.release)

	select {
	case <-doneA:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for expired preview A retry to return")
	}
	if recA.Code != http.StatusUnauthorized {
		t.Fatalf("expired retry status = %d, want 401", recA.Code)
	}
	if got := spyStore.gets.Load(); got != 2 {
		t.Fatalf("previews.Get(%q) calls = %d, want 2", grantA.ID, got)
	}

	// Follow-up request to still-valid preview B must succeed immediately,
	// proving h.mu was not left locked by a nil-cg panic.
	recB := httptest.NewRecorder()
	reqB := httptest.NewRequest(http.MethodGet, originB+"/valid", nil)
	reqB.Host = hostB
	reqB.AddCookie(cookieB)
	handler.ServeHTTP(recB, reqB)
	if recB.Code != http.StatusOK || recB.Body.String() != "ok-valid" {
		t.Fatalf("follow-up valid preview status = %d %q, want 200 ok-valid", recB.Code, recB.Body.String())
	}
}

type countingLocalProv struct {
	execenv.Provisioner
	ensures atomic.Int32
	revoked atomic.Bool
}

func (p *countingLocalProv) Ensure(_ context.Context, key execenv.WorldKey, _ execenv.Spec) (execenv.Ref, error) {
	p.ensures.Add(1)
	if p.revoked.Load() {
		return execenv.Ref{}, execenv.ErrNotFound
	}
	return execenv.Ref{Provider: app.MachineProvider, Handle: string(key)}, nil
}

type errAfterRevokeDialer struct {
	addr    string
	revoked *atomic.Bool
}

func (d errAfterRevokeDialer) DialLoopback(ctx context.Context, _ execenv.Ref, _ uint16) (net.Conn, error) {
	if d.revoked.Load() {
		return nil, execenv.ErrNotFound
	}
	return (&net.Dialer{}).DialContext(ctx, "tcp", d.addr)
}

func TestPreviewProxyHeadDoesNotConsumeTicketSecFetchAndLocalRefEviction(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, err := sqlite.Open(ctx, "sqlite:"+t.TempDir(), []store.Migrations{environmentdata.Migrations()})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "ok-preview")
	}))
	defer upstream.Close()

	clk := logicalclock.New(time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC))
	resolver, err := previewproxy.NewOriginResolver(previewproxy.OriginConfig{
		Mode:       previewproxy.OriginLoopback,
		ListenPort: 8080,
	})
	if err != nil {
		t.Fatal(err)
	}
	prevRepo := environmentdata.NewPreviewsRepo(db)
	ms := localMachineOnly{m: machinedomain.RestoreMachine(machinedomain.MachineSnapshot{
		ID: "m-local", Owner: "alice", Origin: machinedomain.OriginLocal,
	})}
	previews := app.NewPreviews(app.PreviewsConfig{
		DB:             db,
		Store:          prevRepo,
		Machines:       ms,
		SelfListenPort: 8080,
		AuthURL:        resolver.AuthURL,
		Clock:          clk,
	})

	alice := kernel.Principal{Owner: "alice"}
	grant, err := previews.Create(ctx, alice, app.CreatePreviewReq{
		TargetKind: domain.TargetLocalHost, MachineID: "m-local", Port: 5173, InitialPath: "/app",
	})
	if err != nil {
		t.Fatal(err)
	}
	openRes, err := previews.MintOpenTicket(ctx, alice, grant.ID, "", time.Time{}, "")
	if err != nil {
		t.Fatal(err)
	}
	_, nonce, _ := strings.Cut(openRes.URL, "ticket=")

	prov := &countingLocalProv{}
	handler := previewproxy.NewHandler(previewproxy.Config{
		Resolver:         resolver,
		Previews:         previews,
		LocalDialer:      errAfterRevokeDialer{addr: strings.TrimPrefix(upstream.URL, "http://"), revoked: &prov.revoked},
		LocalProvisioner: prov,
		SigningKey:       []byte("0123456789abcdef0123456789abcdef"),
		LocalBootID:      "boot-1",
		Hints:            db.Hints(),
		Clock:            clk,
	})
	defer handler.Close()

	host := grant.ID + ".localhost:8080"
	origin := "http://" + host

	// 1. HEAD /_mochy_preview_auth must return 405 and leave the one-time ticket unconsumed.
	recHead := httptest.NewRecorder()
	reqHead := httptest.NewRequest(http.MethodHead, origin+previewproxy.AuthPath+"?ticket="+nonce, nil)
	reqHead.Host = host
	handler.ServeHTTP(recHead, reqHead)
	if recHead.Code != http.StatusMethodNotAllowed || recHead.Header().Get("Allow") != http.MethodGet {
		t.Fatalf("HEAD auth = %d Allow=%q, want 405 Allow=GET", recHead.Code, recHead.Header().Get("Allow"))
	}

	// Subsequent GET must still succeed and issue the preview cookie.
	recAuth := httptest.NewRecorder()
	reqAuth := httptest.NewRequest(http.MethodGet, origin+previewproxy.AuthPath+"?ticket="+nonce, nil)
	reqAuth.Host = host
	handler.ServeHTTP(recAuth, reqAuth)
	if recAuth.Code != http.StatusSeeOther {
		t.Fatalf("GET auth after HEAD = %d, want 303", recAuth.Code)
	}
	cookie := recAuth.Result().Cookies()[0]

	// 2. Cross-site 303 document navigation and same-origin asset loads succeed.
	for _, tc := range []struct {
		name    string
		method  string
		headers map[string]string
		want    int
	}{
		{
			name:   "cross-site top-level GET document navigation (303 after auth)",
			method: http.MethodGet,
			headers: map[string]string{
				"Sec-Fetch-Site": "cross-site",
				"Sec-Fetch-Mode": "navigate",
				"Sec-Fetch-Dest": "document",
			},
			want: http.StatusOK,
		},
		{
			name:   "same-origin script asset load",
			method: http.MethodGet,
			headers: map[string]string{
				"Sec-Fetch-Site": "same-origin",
				"Sec-Fetch-Mode": "no-cors",
				"Sec-Fetch-Dest": "script",
			},
			want: http.StatusOK,
		},
		{
			name:   "same-site sibling iframe blocked",
			method: http.MethodGet,
			headers: map[string]string{
				"Sec-Fetch-Site": "same-site",
				"Sec-Fetch-Mode": "navigate",
				"Sec-Fetch-Dest": "iframe",
			},
			want: http.StatusForbidden,
		},
		{
			name:   "same-site sibling subresource image blocked",
			method: http.MethodGet,
			headers: map[string]string{
				"Sec-Fetch-Site": "same-site",
				"Sec-Fetch-Mode": "no-cors",
				"Sec-Fetch-Dest": "image",
			},
			want: http.StatusForbidden,
		},
		{
			name:   "cross-site fetch blocked",
			method: http.MethodGet,
			headers: map[string]string{
				"Sec-Fetch-Site": "cross-site",
				"Sec-Fetch-Mode": "cors",
				"Sec-Fetch-Dest": "empty",
			},
			want: http.StatusForbidden,
		},
		{
			name:   "GET with foreign Origin blocked",
			method: http.MethodGet,
			headers: map[string]string{
				"Origin": "http://sibling.localhost:8080",
			},
			want: http.StatusForbidden,
		},
		{
			name:   "POST with Sec-Fetch-Site none blocked",
			method: http.MethodPost,
			headers: map[string]string{
				"Origin":         origin,
				"Sec-Fetch-Site": "none",
			},
			want: http.StatusForbidden,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(tc.method, origin+"/app", nil)
			req.Host = host
			req.AddCookie(cookie)
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			handler.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("%s: status = %d, want %d", tc.name, rec.Code, tc.want)
			}
		})
	}

	// 3. Machine revocation evicts cached localRef so subsequent requests re-call Ensure and fail closed.
	before := prov.ensures.Load()
	if before == 0 {
		t.Fatal("expected initial Ensure call to populate localRef")
	}
	prov.revoked.Store(true)
	handler.InvalidateMachine("m-local")

	recRevoked := httptest.NewRecorder()
	reqRevoked := httptest.NewRequest(http.MethodGet, origin+"/app", nil)
	reqRevoked.Host = host
	reqRevoked.AddCookie(cookie)
	handler.ServeHTTP(recRevoked, reqRevoked)
	if recRevoked.Code != http.StatusBadGateway {
		t.Fatalf("post-revocation status = %d, want 502", recRevoked.Code)
	}
	if prov.ensures.Load() <= before {
		t.Fatalf("localRef was not evicted on InvalidateMachine: ensures=%d before=%d", prov.ensures.Load(), before)
	}
}

func TestPreviewProxyAccessErrorRespectsAcceptLanguage(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, err := sqlite.Open(ctx, "sqlite:"+t.TempDir(), []store.Migrations{environmentdata.Migrations()})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	clk := logicalclock.New(time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC))
	resolver, err := previewproxy.NewOriginResolver(previewproxy.OriginConfig{
		Mode:       previewproxy.OriginLoopback,
		ListenPort: 8080,
	})
	if err != nil {
		t.Fatal(err)
	}

	grant := domain.PreviewGrant{
		ID:          "pv-lang-1",
		Owner:       "alice",
		TargetKind:  domain.TargetSandbox,
		WorldID:     "w-lang-1",
		Port:        5173,
		InitialPath: "/",
		CreatedAt:   clk.Now(),
		ExpiresAt:   clk.Now().Add(time.Hour),
	}
	prevRepo := environmentdata.NewPreviewsRepo(db)
	if err := prevRepo.Create(ctx, grant); err != nil {
		t.Fatal(err)
	}

	var gateMu sync.Mutex
	gateAllow := true
	var gateErr error
	lifecycle := app.NewLifecycle(app.LifecycleConfig{
		Plan: app.SandboxPlan{
			Provider: "sandbox",
			Gate: func(_ context.Context, _ store.Snapshot, _ kernel.OwnerID) (bool, error) {
				gateMu.Lock()
				defer gateMu.Unlock()
				return gateAllow, gateErr
			},
		},
		DB:    db,
		Clock: clk,
	})
	previews := app.NewPreviews(app.PreviewsConfig{
		DB:        db,
		Store:     prevRepo,
		Lifecycle: lifecycle,
		AuthURL:   resolver.AuthURL,
		Clock:     clk,
	})

	alice := kernel.Principal{Owner: "alice"}
	openRes, err := previews.MintOpenTicket(ctx, alice, grant.ID, "", time.Time{}, "")
	if err != nil {
		t.Fatal(err)
	}
	_, nonce, _ := strings.Cut(openRes.URL, "ticket=")

	handler := previewproxy.NewHandler(previewproxy.Config{
		Resolver:   resolver,
		Previews:   previews,
		SigningKey: []byte("0123456789abcdef0123456789abcdef"),
		Clock:      clk,
	})
	defer handler.Close()

	host := grant.ID + ".localhost:8080"
	origin := "http://" + host
	recAuth := httptest.NewRecorder()
	reqAuth := httptest.NewRequest(http.MethodGet, origin+previewproxy.AuthPath+"?ticket="+nonce, nil)
	reqAuth.Host = host
	handler.ServeHTTP(recAuth, reqAuth)
	if recAuth.Code != http.StatusSeeOther {
		t.Fatalf("auth exchange = %d, want 303", recAuth.Code)
	}
	cookie := recAuth.Result().Cookies()[0]

	unauth := httptest.NewRequest(http.MethodGet, origin+"/", nil)
	unauth.Header.Add("Accept-Language", "en;q=0.2")
	unauth.Header.Add("Accept-Language", "zh-CN;q=0.8")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, unauth)
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("localized preview errors must not be cached")
	}
	if rec.Code != http.StatusUnauthorized || strings.TrimSpace(rec.Body.String()) != "请重新打开预览以验证身份" {
		t.Fatalf("missing cookie: %d %q", rec.Code, rec.Body.String())
	}

	cases := []struct {
		name           string
		allow          bool
		gateErr        error
		acceptLanguage string
		wantStatus     int
		wantBody       string
	}{
		{
			name:           "403 empty Accept-Language defaults to English",
			allow:          false,
			acceptLanguage: "",
			wantStatus:     http.StatusForbidden,
			wantBody:       "Cloud sandboxes are currently unavailable for this account",
		},
		{
			name:           "403 non-zh Accept-Language defaults to English",
			allow:          false,
			acceptLanguage: "ja-JP,ja;q=0.9",
			wantStatus:     http.StatusForbidden,
			wantBody:       "Cloud sandboxes are currently unavailable for this account",
		},
		{
			name:           "403 non-zh ranked above zh defaults to English",
			allow:          false,
			acceptLanguage: "fr-FR,zh;q=0.5",
			wantStatus:     http.StatusForbidden,
			wantBody:       "Cloud sandboxes are currently unavailable for this account",
		},
		{
			name:           "403 zh-first Accept-Language returns Chinese",
			allow:          false,
			acceptLanguage: "zh-CN,zh;q=0.9,en;q=0.8",
			wantStatus:     http.StatusForbidden,
			wantBody:       app.ErrSandboxLocked.Error(),
		},
		{
			name:           "403 zh-higher-q Accept-Language returns Chinese",
			allow:          false,
			acceptLanguage: "en;q=0.8,zh-TW;q=0.9",
			wantStatus:     http.StatusForbidden,
			wantBody:       app.ErrSandboxLocked.Error(),
		},
		{
			name:           "403 en-first Accept-Language returns English",
			allow:          false,
			acceptLanguage: "en-US,en;q=0.9",
			wantStatus:     http.StatusForbidden,
			wantBody:       "Cloud sandboxes are currently unavailable for this account",
		},
		{
			name:           "503 empty Accept-Language defaults to English",
			allow:          false,
			gateErr:        errors.New("gate unavailable"),
			acceptLanguage: "",
			wantStatus:     http.StatusServiceUnavailable,
			wantBody:       "Unable to check sandbox access right now",
		},
		{
			name:           "503 non-zh Accept-Language defaults to English",
			allow:          false,
			gateErr:        errors.New("gate unavailable"),
			acceptLanguage: "de-DE,de;q=0.9",
			wantStatus:     http.StatusServiceUnavailable,
			wantBody:       "Unable to check sandbox access right now",
		},
		{
			name:           "503 zh-first Accept-Language returns Chinese",
			allow:          false,
			gateErr:        errors.New("gate unavailable"),
			acceptLanguage: "zh-CN,zh;q=0.9,en;q=0.8",
			wantStatus:     http.StatusServiceUnavailable,
			wantBody:       "暂时无法检查沙箱访问权限",
		},
		{
			name:           "503 en-first Accept-Language returns English",
			allow:          false,
			gateErr:        errors.New("gate unavailable"),
			acceptLanguage: "en-US,en;q=0.9",
			wantStatus:     http.StatusServiceUnavailable,
			wantBody:       "Unable to check sandbox access right now",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gateMu.Lock()
			gateAllow = tc.allow
			gateErr = tc.gateErr
			gateMu.Unlock()

			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, origin+"/", nil)
			req.Host = host
			req.AddCookie(cookie)
			if tc.acceptLanguage != "" {
				req.Header.Set("Accept-Language", tc.acceptLanguage)
			}
			handler.ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body=%q)", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if got := strings.TrimSpace(rec.Body.String()); got != tc.wantBody {
				t.Fatalf("body = %q, want %q", got, tc.wantBody)
			}
		})
	}

	// Signed preview cookie carries Mochy UI lang from /_mochy_preview_auth?lang=...,
	// overriding browser Accept-Language when set.
	for _, tc := range []struct {
		name           string
		queryLang      string
		acceptLanguage string
		wantBody       string
	}{
		{
			name:           "cookie zh-CN overrides English browser Accept-Language",
			queryLang:      "zh-CN",
			acceptLanguage: "en-US,en;q=0.9",
			wantBody:       app.ErrSandboxLocked.Error(),
		},
		{
			name:           "cookie en overrides Chinese browser Accept-Language",
			queryLang:      "en",
			acceptLanguage: "zh-CN,zh;q=0.9",
			wantBody:       "Cloud sandboxes are currently unavailable for this account",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gateMu.Lock()
			gateAllow = true
			gateErr = nil
			gateMu.Unlock()
			tk, err := previews.MintOpenTicket(ctx, alice, grant.ID, "", time.Time{}, "")
			if err != nil {
				t.Fatalf("MintOpenTicket: %v", err)
			}
			_, tkNonce, _ := strings.Cut(tk.URL, "ticket=")
			authRec := httptest.NewRecorder()
			authReq := httptest.NewRequest(http.MethodGet, origin+previewproxy.AuthPath+"?ticket="+tkNonce+"&lang="+tc.queryLang, nil)
			authReq.Host = host
			handler.ServeHTTP(authRec, authReq)
			if authRec.Code != http.StatusSeeOther {
				t.Fatalf("auth status = %d", authRec.Code)
			}
			langCookie := authRec.Result().Cookies()[0]

			gateMu.Lock()
			gateAllow = false
			gateErr = nil
			gateMu.Unlock()
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, origin+"/", nil)
			req.Host = host
			req.AddCookie(langCookie)
			req.Header.Set("Accept-Language", tc.acceptLanguage)
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403", rec.Code)
			}
			if got := strings.TrimSpace(rec.Body.String()); got != tc.wantBody {
				t.Fatalf("body = %q, want %q", got, tc.wantBody)
			}
		})
	}

	// handleAuth honors ?lang= on error paths (including invalid/expired tickets),
	// overriding browser Accept-Language.
	t.Run("auth error respects query lang=zh-CN over English Accept-Language", func(t *testing.T) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, origin+previewproxy.AuthPath+"?ticket=expired-or-invalid&lang=zh-CN", nil)
		req.Host = host
		req.Header.Set("Accept-Language", "en-US,en;q=0.9")
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401 (body=%q)", rec.Code, rec.Body.String())
		}
		if got := strings.TrimSpace(rec.Body.String()); got != "预览凭证无效或已过期" {
			t.Fatalf("body = %q, want %q", got, "预览凭证无效或已过期")
		}
	})
}
