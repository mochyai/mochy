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

type portRoutedDialer struct {
	targets map[uint16]string
}

func (d portRoutedDialer) DialLoopback(ctx context.Context, _ execenv.Ref, port uint16) (net.Conn, error) {
	addr, ok := d.targets[port]
	if !ok {
		return nil, execenv.ErrNotFound
	}
	var nd net.Dialer
	return nd.DialContext(ctx, "tcp", addr)
}

func TestOriginResolverSameRegistrableSubdomainInSingleMode(t *testing.T) {
	t.Parallel()

	// Tier 2 (single): non-overlapping sibling or child wildcard subdomain sharing
	// eTLD+1 with SiteURL is permitted when AllowSameRegistrableDomain is true.
	for _, tc := range []struct {
		name    string
		preview string
		site    string
		wantErr error
	}{
		{"sibling subdomain allowed", "preview.example.com", "https://mochy.example.com", nil},
		{"child subdomain of apex site allowed", "preview.example.com", "https://example.com", nil},
		{"distinct eTLD+1 allowed", "mochyai.app", "https://app.mochyai.com", nil},
		{"exact match rejected", "mochy.example.com", "https://mochy.example.com", previewproxy.ErrSameOriginPreviewDomain},
		{"parent domain covering site rejected", "example.com", "https://mochy.example.com", previewproxy.ErrSameOriginPreviewDomain},
		{"IP literal still rejected", "192.168.1.50", "https://mochy.example.com", previewproxy.ErrInvalidPreviewDomain},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := previewproxy.NewOriginResolver(previewproxy.OriginConfig{
				Mode:                       previewproxy.OriginDomain,
				PreviewDomain:              tc.preview,
				AllowSameRegistrableDomain: true,
				SiteURLs:                   []string{tc.site},
			})
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("NewOriginResolver err = %v, want %v", err, tc.wantErr)
			}
			if tc.wantErr == nil {
				got, err := res.OriginForRequest("pv12345", "")
				if err != nil {
					t.Fatalf("OriginForRequest: %v", err)
				}
				if got != "https://pv12345."+tc.preview {
					t.Fatalf("OriginForRequest = %q", got)
				}
			}
		})
	}

	// Tier 1 (cloud): same-eTLD+1 sibling subdomain remains strictly rejected.
	if _, err := previewproxy.NewOriginResolver(previewproxy.OriginConfig{
		Mode:                       previewproxy.OriginDomain,
		PreviewDomain:              "preview.example.com",
		AllowSameRegistrableDomain: false,
		SiteURLs:                   []string{"https://mochy.example.com"},
	}); !errors.Is(err, previewproxy.ErrSameOriginPreviewDomain) {
		t.Fatalf("cloud same-eTLD+1 err = %v, want ErrSameOriginPreviewDomain", err)
	}
}

func TestDedicatedPortConcurrentPreviewsAndPoolLifecycle(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, err := sqlite.Open(ctx, "sqlite:"+t.TempDir(), []store.Migrations{environmentdata.Migrations()})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var (
		cookieMu    sync.Mutex
		seenCookieA string
	)
	upstreamA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookieMu.Lock()
		seenCookieA = r.Header.Get("Cookie")
		cookieMu.Unlock()
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "posted-A")
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "service-A")
	}))
	defer upstreamA.Close()

	upstreamB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "service-B")
	}))
	defer upstreamB.Close()

	upstreamC := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "service-C")
	}))
	defer upstreamC.Close()

	clk := logicalclock.New(time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC))
	var previews *app.Previews
	resolver, err := previewproxy.NewOriginResolver(previewproxy.OriginConfig{
		Mode:     previewproxy.OriginDedicatedPort,
		SiteURLs: []string{"http://localhost:52538"},
		GrantActive: func(ctx context.Context, id string) bool {
			return previews != nil && previews.IsActive(ctx, id)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resolver.Enabled() {
		t.Fatal("dedicated-port resolver should stay disabled until ports are bound")
	}
	if _, err := resolver.AuthURL(ctx, "pv123", "", ""); !errors.Is(err, app.ErrPreviewsDisabled) {
		t.Fatalf("pre-bind AuthURL err = %v, want ErrPreviewsDisabled", err)
	}
	resolver.SetPreviewPorts([]uint16{52540, 52541})
	if !resolver.Enabled() || !resolver.IsDedicatedPort() {
		t.Fatalf("resolver state after SetPreviewPorts: enabled=%v dedicated=%v",
			resolver.Enabled(), resolver.IsDedicatedPort())
	}
	if _, matched := resolver.ParseHost("192.168.1.50:52540"); matched {
		t.Fatal("main listener ParseHost must not match in dedicated-port mode")
	}

	// Dynamic request Host derivation uses plain HTTP for the dedicated listener.
	if got, err := resolver.OriginForRequest("pv123", "192.168.1.50:52538"); err != nil || got != "http://192.168.1.50:52540" {
		t.Fatalf("OriginForRequest LAN IP = %q, %v", got, err)
	}
	if got, err := resolver.OriginForRequest("pv123", "nas.local:8443"); err != nil || got != "http://nas.local:52540" {
		t.Fatalf("OriginForRequest host = %q, %v", got, err)
	}

	// Fixed non-loopback SiteURL overrides requestHost while keeping plain HTTP for the dedicated port.
	fixedRes, err := previewproxy.NewOriginResolver(previewproxy.OriginConfig{
		Mode:         previewproxy.OriginDedicatedPort,
		PreviewPorts: []uint16{52540},
		SiteURLs:     []string{"https://home.example.com:8443"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := fixedRes.OriginForRequest("pv123", "127.0.0.1:52538"); err != nil || got != "http://home.example.com:52540" {
		t.Fatalf("fixed OriginForRequest = %q, %v", got, err)
	}

	prevRepo := environmentdata.NewPreviewsRepo(db)
	ms := localMachineOnly{m: machinedomain.RestoreMachine(machinedomain.MachineSnapshot{
		ID: "m-local", Owner: "alice", Origin: machinedomain.OriginLocal,
	})}
	previews = app.NewPreviews(app.PreviewsConfig{
		DB:               db,
		Store:            prevRepo,
		Machines:         ms,
		SelfListenPort:   52538,
		SelfPreviewPorts: []uint16{52540, 52541},
		AuthURL:          resolver.AuthURL,
		Clock:            clk,
	})

	alice := kernel.Principal{Owner: "alice"}
	// Local preview targeting any of Mochy's own dedicated preview ports must be forbidden.
	for _, selfPort := range []uint16{52538, 52540, 52541} {
		if _, err := previews.Create(ctx, alice, app.CreatePreviewReq{
			TargetKind: domain.TargetLocalHost, MachineID: "m-local", Port: selfPort, InitialPath: "/",
		}); !errors.Is(err, app.ErrPreviewPortForbidden) {
			t.Fatalf("self port %d err = %v, want ErrPreviewPortForbidden", selfPort, err)
		}
	}

	grantA, err := previews.Create(ctx, alice, app.CreatePreviewReq{
		TargetKind: domain.TargetLocalHost, MachineID: "m-local", Port: 8091, InitialPath: "/a",
	})
	if err != nil {
		t.Fatal(err)
	}
	grantB, err := previews.Create(ctx, alice, app.CreatePreviewReq{
		TargetKind: domain.TargetLocalHost, MachineID: "m-local", Port: 8092, InitialPath: "/b",
	})
	if err != nil {
		t.Fatal(err)
	}

	openA, err := previews.MintOpenTicket(ctx, alice, grantA.ID, "", time.Time{}, "192.168.1.50:52538")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(openA.URL, "http://192.168.1.50:52540/_mochy_preview_auth?ticket=") {
		t.Fatalf("openA URL = %q", openA.URL)
	}
	// Re-minting for existing Preview A reuses :52540 without consuming :52541.
	openA2, err := previews.MintOpenTicket(ctx, alice, grantA.ID, "", time.Time{}, "192.168.1.50:52538")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(openA2.URL, "http://192.168.1.50:52540/_mochy_preview_auth?ticket=") {
		t.Fatalf("openA2 URL = %q, want reused port 52540", openA2.URL)
	}

	openB, err := previews.MintOpenTicket(ctx, alice, grantB.ID, "", time.Time{}, "192.168.1.50:52538")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(openB.URL, "http://192.168.1.50:52541/_mochy_preview_auth?ticket=") {
		t.Fatalf("openB URL = %q, want port 52541", openB.URL)
	}

	handler := previewproxy.NewHandler(previewproxy.Config{
		Resolver: resolver,
		Previews: previews,
		LocalDialer: portRoutedDialer{targets: map[uint16]string{
			8091: strings.TrimPrefix(upstreamA.URL, "http://"),
			8092: strings.TrimPrefix(upstreamB.URL, "http://"),
			8093: strings.TrimPrefix(upstreamC.URL, "http://"),
		}},
		SigningKey:  []byte("0123456789abcdef0123456789abcdef"),
		LocalBootID: "boot-dedicated",
		Hints:       db.Hints(),
		Clock:       clk,
	})
	defer handler.Close()
	previews.SetOnRevoke(handler.InvalidatePreview)

	port52540 := handler.DedicatedPortHandler(52540)
	port52541 := handler.DedicatedPortHandler(52541)

	// Wrong Host port on :52540 returns 404.
	recWrongPort := httptest.NewRecorder()
	reqWrongPort := httptest.NewRequest(http.MethodGet, "http://192.168.1.50:52538/", nil)
	reqWrongPort.Host = "192.168.1.50:52538"
	port52540.ServeHTTP(recWrongPort, reqWrongPort)
	if recWrongPort.Code != http.StatusNotFound {
		t.Fatalf("wrong port status = %d, want 404", recWrongPort.Code)
	}

	// Ticket exchange for A on :52540 sets mochy_preview_52540.
	recAuthA := httptest.NewRecorder()
	reqAuthA := httptest.NewRequest(http.MethodGet, openA.URL, nil)
	reqAuthA.Host = "192.168.1.50:52540"
	port52540.ServeHTTP(recAuthA, reqAuthA)
	if recAuthA.Code != http.StatusSeeOther || recAuthA.Header().Get("Location") != "/a" {
		t.Fatalf("authA = %d loc=%q, want 303 /a", recAuthA.Code, recAuthA.Header().Get("Location"))
	}
	cookiesA := recAuthA.Result().Cookies()
	if len(cookiesA) != 1 || cookiesA[0].Name != previewproxy.CookieNameForPort(52540) {
		t.Fatalf("cookiesA = %+v", cookiesA)
	}
	cookieA := cookiesA[0]

	// Ticket exchange for B on :52541 sets mochy_preview_52541 without disturbing A.
	recAuthB := httptest.NewRecorder()
	reqAuthB := httptest.NewRequest(http.MethodGet, openB.URL, nil)
	reqAuthB.Host = "192.168.1.50:52541"
	port52541.ServeHTTP(recAuthB, reqAuthB)
	if recAuthB.Code != http.StatusSeeOther || recAuthB.Header().Get("Location") != "/b" {
		t.Fatalf("authB = %d loc=%q, want 303 /b", recAuthB.Code, recAuthB.Header().Get("Location"))
	}
	cookiesB := recAuthB.Result().Cookies()
	if len(cookiesB) != 1 || cookiesB[0].Name != previewproxy.CookieNameForPort(52541) {
		t.Fatalf("cookiesB = %+v", cookiesB)
	}
	cookieB := cookiesB[0]

	// Simulate real browser behavior (RFC 6265: cookies on same host are sent to all ports):
	// both Tab A (:52540) and Tab B (:52541) send mochy_session + mochy_preview_52540 + mochy_preview_52541.
	addBrowserCookies := func(r *http.Request) {
		r.AddCookie(&http.Cookie{Name: "mochy_session", Value: "secret-main-session"})
		r.AddCookie(cookieA)
		r.AddCookie(cookieB)
		r.AddCookie(&http.Cookie{Name: "app_pref", Value: "dark"})
	}

	// Tab A still reaches upstream A and strips all platform cookies.
	recGetA := httptest.NewRecorder()
	reqGetA := httptest.NewRequest(http.MethodGet, "http://192.168.1.50:52540/a", nil)
	reqGetA.Host = "192.168.1.50:52540"
	addBrowserCookies(reqGetA)
	port52540.ServeHTTP(recGetA, reqGetA)
	if recGetA.Code != http.StatusOK || recGetA.Body.String() != "service-A" {
		t.Fatalf("Tab A GET = %d %q, want 200 service-A", recGetA.Code, recGetA.Body.String())
	}
	cookieMu.Lock()
	gotUpstreamCookie := seenCookieA
	cookieMu.Unlock()
	if strings.Contains(gotUpstreamCookie, "mochy_session") ||
		strings.Contains(gotUpstreamCookie, "mochy_preview") ||
		!strings.Contains(gotUpstreamCookie, "app_pref=dark") {
		t.Fatalf("upstream Cookie = %q, want app_pref only", gotUpstreamCookie)
	}

	// Tab B reaches upstream B concurrently.
	recGetB := httptest.NewRecorder()
	reqGetB := httptest.NewRequest(http.MethodGet, "http://192.168.1.50:52541/b", nil)
	reqGetB.Host = "192.168.1.50:52541"
	addBrowserCookies(reqGetB)
	port52541.ServeHTTP(recGetB, reqGetB)
	if recGetB.Code != http.StatusOK || recGetB.Body.String() != "service-B" {
		t.Fatalf("Tab B GET = %d %q, want 200 service-B", recGetB.Code, recGetB.Body.String())
	}

	// Service-Worker script fetches are unconditionally blocked.
	recSW := httptest.NewRecorder()
	reqSW := httptest.NewRequest(http.MethodGet, "http://192.168.1.50:52540/sw.js", nil)
	reqSW.Host = "192.168.1.50:52540"
	addBrowserCookies(reqSW)
	reqSW.Header.Set("Service-Worker", "script")
	port52540.ServeHTTP(recSW, reqSW)
	if recSW.Code != http.StatusForbidden {
		t.Fatalf("SW status = %d, want 403", recSW.Code)
	}

	// Cross-port POST from Preview B (:52541) to Preview A (:52540) is rejected with 403;
	// same-origin POST on :52540 succeeds.
	recCross := httptest.NewRecorder()
	reqCross := httptest.NewRequest(http.MethodPost, "http://192.168.1.50:52540/api", nil)
	reqCross.Host = "192.168.1.50:52540"
	addBrowserCookies(reqCross)
	reqCross.Header.Set("Origin", "http://192.168.1.50:52541")
	reqCross.Header.Set("Sec-Fetch-Site", "same-site")
	port52540.ServeHTTP(recCross, reqCross)
	if recCross.Code != http.StatusForbidden {
		t.Fatalf("cross-port POST status = %d, want 403", recCross.Code)
	}

	recPostA := httptest.NewRecorder()
	reqPostA := httptest.NewRequest(http.MethodPost, "http://192.168.1.50:52540/api", nil)
	reqPostA.Host = "192.168.1.50:52540"
	addBrowserCookies(reqPostA)
	reqPostA.Header.Set("Origin", "http://192.168.1.50:52540")
	reqPostA.Header.Set("Sec-Fetch-Site", "same-origin")
	port52540.ServeHTTP(recPostA, reqPostA)
	if recPostA.Code != http.StatusOK || recPostA.Body.String() != "posted-A" {
		t.Fatalf("same-origin POST = %d %q", recPostA.Code, recPostA.Body.String())
	}

	// Pool exhaustion: opening a 3rd preview C while A & B are both active fails closed
	// with ErrPreviewPortsExhausted and never overwrites A or B.
	grantC, err := previews.Create(ctx, alice, app.CreatePreviewReq{
		TargetKind: domain.TargetLocalHost, MachineID: "m-local", Port: 8093, InitialPath: "/c",
		TTL: 30 * time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := previews.MintOpenTicket(ctx, alice, grantC.ID, "", time.Time{}, "192.168.1.50:52538"); !errors.Is(err, app.ErrPreviewPortsExhausted) {
		t.Fatalf("3rd preview when pool full err = %v, want ErrPreviewPortsExhausted", err)
	}

	// Revoking Preview A cuts off :52540 immediately and frees :52540 for C while B stays intact.
	if ok, err := previews.Revoke(ctx, alice, grantA.ID); err != nil || !ok {
		t.Fatalf("Revoke A = %v, %v", ok, err)
	}
	recRevoked := httptest.NewRecorder()
	reqRevoked := httptest.NewRequest(http.MethodGet, "http://192.168.1.50:52540/a", nil)
	reqRevoked.Host = "192.168.1.50:52540"
	addBrowserCookies(reqRevoked)
	port52540.ServeHTTP(recRevoked, reqRevoked)
	if recRevoked.Code != http.StatusUnauthorized {
		t.Fatalf("post-revoke A status = %d, want 401", recRevoked.Code)
	}

	openC, err := previews.MintOpenTicket(ctx, alice, grantC.ID, "", time.Time{}, "192.168.1.50:52538")
	if err != nil {
		t.Fatalf("MintOpenTicket C after revoking A: %v", err)
	}
	if !strings.HasPrefix(openC.URL, "http://192.168.1.50:52540/_mochy_preview_auth?ticket=") {
		t.Fatalf("openC URL = %q, want freed port 52540", openC.URL)
	}
	recAuthC := httptest.NewRecorder()
	reqAuthC := httptest.NewRequest(http.MethodGet, openC.URL, nil)
	reqAuthC.Host = "192.168.1.50:52540"
	port52540.ServeHTTP(recAuthC, reqAuthC)
	if recAuthC.Code != http.StatusSeeOther {
		t.Fatalf("authC status = %d, want 303", recAuthC.Code)
	}
	cookieC := recAuthC.Result().Cookies()[0]

	recGetC := httptest.NewRecorder()
	reqGetC := httptest.NewRequest(http.MethodGet, "http://192.168.1.50:52540/c", nil)
	reqGetC.Host = "192.168.1.50:52540"
	reqGetC.AddCookie(cookieC)
	port52540.ServeHTTP(recGetC, reqGetC)
	if recGetC.Code != http.StatusOK || recGetC.Body.String() != "service-C" {
		t.Fatalf("GET C = %d %q, want 200 service-C", recGetC.Code, recGetC.Body.String())
	}

	// Tab B on :52541 remains unaffected after A was revoked and C claimed :52540.
	recStillB := httptest.NewRecorder()
	reqStillB := httptest.NewRequest(http.MethodGet, "http://192.168.1.50:52541/b", nil)
	reqStillB.Host = "192.168.1.50:52541"
	reqStillB.AddCookie(cookieB)
	reqStillB.AddCookie(cookieC)
	port52541.ServeHTTP(recStillB, reqStillB)
	if recStillB.Code != http.StatusOK || recStillB.Body.String() != "service-B" {
		t.Fatalf("Tab B after C claimed 52540 = %d %q, want 200 service-B", recStillB.Code, recStillB.Body.String())
	}

	// TTL expiry eviction: advance clock past C's 30m TTL (B still has 2h TTL).
	// Opening D evicts expired C via GrantActive without needing an explicit Revoke.
	clk.AdvanceTo(clk.Now().Add(31 * time.Minute))
	grantD, err := previews.Create(ctx, alice, app.CreatePreviewReq{
		TargetKind: domain.TargetLocalHost, MachineID: "m-local", Port: 8091, InitialPath: "/d",
	})
	if err != nil {
		t.Fatal(err)
	}
	openD, err := previews.MintOpenTicket(ctx, alice, grantD.ID, "", time.Time{}, "192.168.1.50:52538")
	if err != nil {
		t.Fatalf("MintOpenTicket D after C expired: %v", err)
	}
	if !strings.HasPrefix(openD.URL, "http://192.168.1.50:52540/_mochy_preview_auth?ticket=") {
		t.Fatalf("openD URL = %q, want expired C's port 52540", openD.URL)
	}
}

func TestDedicatedPortDefaultHTTP80(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, err := sqlite.Open(ctx, "sqlite:"+t.TempDir(), []store.Migrations{environmentdata.Migrations()})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "posted-80")
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "ok-80")
	}))
	defer upstream.Close()

	clk := logicalclock.New(time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC))
	resolver, err := previewproxy.NewOriginResolver(previewproxy.OriginConfig{
		Mode:         previewproxy.OriginDedicatedPort,
		PreviewPorts: []uint16{80},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := resolver.OriginForRequest("pv80", "192.168.1.50:52538"); err != nil || got != "http://192.168.1.50" {
		t.Fatalf("port 80 OriginForRequest = %q, %v; want http://192.168.1.50", got, err)
	}

	prevRepo := environmentdata.NewPreviewsRepo(db)
	ms := localMachineOnly{m: machinedomain.RestoreMachine(machinedomain.MachineSnapshot{
		ID: "m-local", Owner: "alice", Origin: machinedomain.OriginLocal,
	})}
	previews := app.NewPreviews(app.PreviewsConfig{
		DB:               db,
		Store:            prevRepo,
		Machines:         ms,
		SelfListenPort:   52538,
		SelfPreviewPorts: []uint16{80},
		AuthURL:          resolver.AuthURL,
		Clock:            clk,
	})
	alice := kernel.Principal{Owner: "alice"}
	grant, err := previews.Create(ctx, alice, app.CreatePreviewReq{
		TargetKind: domain.TargetLocalHost, MachineID: "m-local", Port: 8091, InitialPath: "/app",
	})
	if err != nil {
		t.Fatal(err)
	}
	openRes, err := previews.MintOpenTicket(ctx, alice, grant.ID, "", time.Time{}, "192.168.1.50:52538")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(openRes.URL, "http://192.168.1.50/_mochy_preview_auth?ticket=") {
		t.Fatalf("port 80 ticket URL = %q", openRes.URL)
	}

	handler := previewproxy.NewHandler(previewproxy.Config{
		Resolver:    resolver,
		Previews:    previews,
		LocalDialer: stubDialer{addr: strings.TrimPrefix(upstream.URL, "http://")},
		SigningKey:  []byte("0123456789abcdef0123456789abcdef"),
		LocalBootID: "boot-80",
		Hints:       db.Hints(),
		Clock:       clk,
	})
	defer handler.Close()
	port80 := handler.DedicatedPortHandler(80)

	// Browser omits :80 in Host on default HTTP port.
	recAuth := httptest.NewRecorder()
	reqAuth := httptest.NewRequest(http.MethodGet, openRes.URL, nil)
	reqAuth.Host = "192.168.1.50"
	port80.ServeHTTP(recAuth, reqAuth)
	if recAuth.Code != http.StatusSeeOther || recAuth.Header().Get("Location") != "/app" {
		t.Fatalf("port 80 auth = %d loc=%q", recAuth.Code, recAuth.Header().Get("Location"))
	}
	cookie80 := recAuth.Result().Cookies()[0]
	if cookie80.Name != previewproxy.CookieNameForPort(80) {
		t.Fatalf("cookie name = %q, want %q", cookie80.Name, previewproxy.CookieNameForPort(80))
	}

	// Both Host without :80 and Host with explicit :80 succeed with canonical Origin http://192.168.1.50.
	for _, hostHdr := range []string{"192.168.1.50", "192.168.1.50:80"} {
		recGet := httptest.NewRecorder()
		reqGet := httptest.NewRequest(http.MethodGet, "http://"+hostHdr+"/app", nil)
		reqGet.Host = hostHdr
		reqGet.AddCookie(cookie80)
		port80.ServeHTTP(recGet, reqGet)
		if recGet.Code != http.StatusOK || recGet.Body.String() != "ok-80" {
			t.Fatalf("Host %q GET = %d %q", hostHdr, recGet.Code, recGet.Body.String())
		}

		recPost := httptest.NewRecorder()
		reqPost := httptest.NewRequest(http.MethodPost, "http://"+hostHdr+"/api", nil)
		reqPost.Host = hostHdr
		reqPost.AddCookie(cookie80)
		reqPost.Header.Set("Origin", "http://192.168.1.50")
		reqPost.Header.Set("Sec-Fetch-Site", "same-origin")
		port80.ServeHTTP(recPost, reqPost)
		if recPost.Code != http.StatusOK || recPost.Body.String() != "posted-80" {
			t.Fatalf("Host %q POST = %d %q", hostHdr, recPost.Code, recPost.Body.String())
		}
	}
}

func TestDedicatedPortAccessErrorLocalization(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, err := sqlite.Open(ctx, "sqlite:"+t.TempDir(), []store.Migrations{environmentdata.Migrations()})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	clk := logicalclock.New(time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC))
	resolver, err := previewproxy.NewOriginResolver(previewproxy.OriginConfig{
		Mode:         previewproxy.OriginDedicatedPort,
		PreviewPorts: []uint16{52540},
	})
	if err != nil {
		t.Fatal(err)
	}

	grant := domain.PreviewGrant{
		ID:          "pv-ded-lang",
		Owner:       "alice",
		TargetKind:  domain.TargetSandbox,
		WorldID:     "w-ded-lang",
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
		DB:               db,
		Store:            prevRepo,
		Lifecycle:        lifecycle,
		SelfPreviewPorts: []uint16{52540},
		AuthURL:          resolver.AuthURL,
		Clock:            clk,
	})

	handler := previewproxy.NewHandler(previewproxy.Config{
		Resolver:   resolver,
		Previews:   previews,
		SigningKey: []byte("0123456789abcdef0123456789abcdef"),
		Clock:      clk,
	})
	defer handler.Close()
	port52540 := handler.DedicatedPortHandler(52540)

	alice := kernel.Principal{Owner: "alice"}
	issuePortCookie := func(t *testing.T, queryLang string) *http.Cookie {
		t.Helper()
		gateMu.Lock()
		gateAllow = true
		gateErr = nil
		gateMu.Unlock()
		tk, err := previews.MintOpenTicket(ctx, alice, grant.ID, "", time.Time{}, "192.168.1.50:52538")
		if err != nil {
			t.Fatalf("MintOpenTicket: %v", err)
		}
		authURL := tk.URL
		if queryLang != "" {
			authURL += "&lang=" + queryLang
		}
		recAuth := httptest.NewRecorder()
		reqAuth := httptest.NewRequest(http.MethodGet, authURL, nil)
		reqAuth.Host = "192.168.1.50:52540"
		port52540.ServeHTTP(recAuth, reqAuth)
		if recAuth.Code != http.StatusSeeOther {
			t.Fatalf("auth status = %d, want 303", recAuth.Code)
		}
		cookies := recAuth.Result().Cookies()
		if len(cookies) != 1 || cookies[0].Name != previewproxy.CookieNameForPort(52540) {
			t.Fatalf("cookies = %+v, want %s", cookies, previewproxy.CookieNameForPort(52540))
		}
		return cookies[0]
	}

	// Without a signed lang claim, Accept-Language controls dedicated-port error pages.
	plainCookie := issuePortCookie(t, "")
	for _, tc := range []struct {
		name           string
		allow          bool
		gateErr        error
		acceptLanguage string
		wantStatus     int
		wantBody       string
	}{
		{
			name:           "403 zh-CN Accept-Language",
			allow:          false,
			acceptLanguage: "zh-CN,zh;q=0.9",
			wantStatus:     http.StatusForbidden,
			wantBody:       app.ErrSandboxLocked.Error(),
		},
		{
			name:           "403 en-US Accept-Language",
			allow:          false,
			acceptLanguage: "en-US,en;q=0.9",
			wantStatus:     http.StatusForbidden,
			wantBody:       "Cloud sandboxes are currently unavailable for this account",
		},
		{
			name:           "503 zh-CN Accept-Language",
			allow:          false,
			gateErr:        errors.New("gate down"),
			acceptLanguage: "zh-CN",
			wantStatus:     http.StatusServiceUnavailable,
			wantBody:       "暂时无法检查沙箱访问权限",
		},
		{
			name:           "503 empty Accept-Language defaults to English",
			allow:          false,
			gateErr:        errors.New("gate down"),
			acceptLanguage: "",
			wantStatus:     http.StatusServiceUnavailable,
			wantBody:       "Unable to check sandbox access right now",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gateMu.Lock()
			gateAllow = tc.allow
			gateErr = tc.gateErr
			gateMu.Unlock()

			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "http://192.168.1.50:52540/", nil)
			req.Host = "192.168.1.50:52540"
			req.AddCookie(plainCookie)
			if tc.acceptLanguage != "" {
				req.Header.Set("Accept-Language", tc.acceptLanguage)
			}
			port52540.ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body=%q)", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if got := strings.TrimSpace(rec.Body.String()); got != tc.wantBody {
				t.Fatalf("body = %q, want %q", got, tc.wantBody)
			}
		})
	}

	// Signed port-scoped cookie lang claim overrides browser Accept-Language.
	for _, tc := range []struct {
		name           string
		queryLang      string
		acceptLanguage string
		wantBody       string
	}{
		{
			name:           "port cookie zh-CN overrides en Accept-Language",
			queryLang:      "zh-CN",
			acceptLanguage: "en-US,en;q=0.9",
			wantBody:       app.ErrSandboxLocked.Error(),
		},
		{
			name:           "port cookie en overrides zh-CN Accept-Language",
			queryLang:      "en",
			acceptLanguage: "zh-CN,zh;q=0.9",
			wantBody:       "Cloud sandboxes are currently unavailable for this account",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			langCookie := issuePortCookie(t, tc.queryLang)
			gateMu.Lock()
			gateAllow = false
			gateErr = nil
			gateMu.Unlock()

			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "http://192.168.1.50:52540/", nil)
			req.Host = "192.168.1.50:52540"
			req.AddCookie(langCookie)
			req.Header.Set("Accept-Language", tc.acceptLanguage)
			port52540.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403", rec.Code)
			}
			if got := strings.TrimSpace(rec.Body.String()); got != tc.wantBody {
				t.Fatalf("body = %q, want %q", got, tc.wantBody)
			}
		})
	}
}
