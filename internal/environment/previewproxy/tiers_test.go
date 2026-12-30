package previewproxy_test

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/environment/app"
	environmentdata "github.com/mochyai/mochy/internal/environment/data"
	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/environment/previewproxy"
	"github.com/mochyai/mochy/internal/kernel"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/sqlite"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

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
		PreviewDomain:              "preview.example.com",
		AllowSameRegistrableDomain: false,
		SiteURLs:                   []string{"https://mochy.example.com"},
	}); !errors.Is(err, previewproxy.ErrSameOriginPreviewDomain) {
		t.Fatalf("cloud same-eTLD+1 err = %v, want ErrSameOriginPreviewDomain", err)
	}
}

func TestDedicatedPortPreviewEndToEnd(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, err := sqlite.Open(ctx, "sqlite:"+t.TempDir(), []store.Migrations{environmentdata.Migrations()})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var seenCookie string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenCookie = r.Header.Get("Cookie")
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "posted")
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "dedicated-ok")
	}))
	defer upstream.Close()

	clk := logicalclock.New(time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC))
	resolver, err := previewproxy.NewOriginResolver(previewproxy.OriginConfig{
		Mode:     previewproxy.OriginDedicatedPort,
		SiteURLs: []string{"http://localhost:52538"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resolver.Enabled() {
		t.Fatal("dedicated-port resolver should stay disabled until port is bound")
	}
	if _, err := resolver.AuthURL("pv123", "", ""); !errors.Is(err, app.ErrPreviewsDisabled) {
		t.Fatalf("pre-bind AuthURL err = %v, want ErrPreviewsDisabled", err)
	}
	resolver.SetPreviewPort(52539)
	if !resolver.Enabled() || !resolver.IsDedicatedPort() {
		t.Fatalf("resolver state after SetPreviewPort: enabled=%v dedicated=%v",
			resolver.Enabled(), resolver.IsDedicatedPort())
	}
	if _, matched := resolver.ParseHost("192.168.1.50:52539"); matched {
		t.Fatal("main listener ParseHost must not match in dedicated-port mode")
	}

	// Dynamic request Host derivation uses plain HTTP for the dedicated listener.
	if got, err := resolver.OriginForRequest("pv123", "192.168.1.50:52538"); err != nil || got != "http://192.168.1.50:52539" {
		t.Fatalf("OriginForRequest LAN IP = %q, %v", got, err)
	}
	if got, err := resolver.OriginForRequest("pv123", "nas.local:8443"); err != nil || got != "http://nas.local:52539" {
		t.Fatalf("OriginForRequest host = %q, %v", got, err)
	}

	// Fixed non-loopback SiteURL overrides requestHost while keeping plain HTTP for the dedicated port.
	fixedRes, err := previewproxy.NewOriginResolver(previewproxy.OriginConfig{
		Mode:        previewproxy.OriginDedicatedPort,
		PreviewPort: 52539,
		SiteURLs:    []string{"https://home.example.com:8443"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := fixedRes.OriginForRequest("pv123", "127.0.0.1:52538"); err != nil || got != "http://home.example.com:52539" {
		t.Fatalf("fixed OriginForRequest = %q, %v", got, err)
	}

	prevRepo := environmentdata.NewPreviewsRepo(db)
	ms := localMachineOnly{m: machinedomain.RestoreMachine(machinedomain.MachineSnapshot{
		ID: "m-local", Owner: "alice", Origin: machinedomain.OriginLocal,
	})}
	previews := app.NewPreviews(app.PreviewsConfig{
		DB:              db,
		Store:           prevRepo,
		Machines:        ms,
		SelfListenPort:  52538,
		SelfPreviewPort: 52539,
		AuthURL:         resolver.AuthURL,
		Clock:           clk,
	})

	alice := kernel.Principal{Owner: "alice"}
	// Local preview targeting Mochy's own dedicated preview port must be forbidden.
	if _, err := previews.Create(ctx, alice, app.CreatePreviewReq{
		TargetKind: domain.TargetLocalHost, MachineID: "m-local", Port: 52539, InitialPath: "/",
	}); !errors.Is(err, app.ErrPreviewPortForbidden) {
		t.Fatalf("self preview port err = %v, want ErrPreviewPortForbidden", err)
	}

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
	wantPrefix := "http://192.168.1.50:52539/_mochy_preview_auth?preview=" + grant.ID + "&ticket="
	if !strings.HasPrefix(openRes.URL, wantPrefix) {
		t.Fatalf("ticket URL = %q, want prefix %q", openRes.URL, wantPrefix)
	}

	handler := previewproxy.NewHandler(previewproxy.Config{
		Resolver:    resolver,
		Previews:    previews,
		LocalDialer: stubDialer{addr: strings.TrimPrefix(upstream.URL, "http://")},
		SigningKey:  []byte("0123456789abcdef0123456789abcdef"),
		LocalBootID: "boot-dedicated",
		Hints:       db.Hints(),
		Clock:       clk,
	})
	defer handler.Close()
	previews.SetOnRevoke(handler.InvalidatePreview)
	dedicated := handler.DedicatedHandler()

	// Wrong Host port must return 404.
	recWrongPort := httptest.NewRecorder()
	reqWrongPort := httptest.NewRequest(http.MethodGet, "http://192.168.1.50:52538/", nil)
	reqWrongPort.Host = "192.168.1.50:52538"
	dedicated.ServeHTTP(recWrongPort, reqWrongPort)
	if recWrongPort.Code != http.StatusNotFound {
		t.Fatalf("wrong port status = %d, want 404", recWrongPort.Code)
	}

	// Ticket exchange sets host-only mochy_preview cookie and redirects 303 to InitialPath.
	recAuth := httptest.NewRecorder()
	reqAuth := httptest.NewRequest(http.MethodGet, openRes.URL, nil)
	reqAuth.Host = "192.168.1.50:52539"
	dedicated.ServeHTTP(recAuth, reqAuth)
	if recAuth.Code != http.StatusSeeOther || recAuth.Header().Get("Location") != "/app" {
		t.Fatalf("auth = %d loc=%q, want 303 /app", recAuth.Code, recAuth.Header().Get("Location"))
	}
	cookies := recAuth.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != previewproxy.CookieNameHTTP {
		t.Fatalf("cookies = %+v", cookies)
	}
	pvCookie := cookies[0]

	// Authenticated GET strips mochy_session while preserving app cookies.
	recGet := httptest.NewRecorder()
	reqGet := httptest.NewRequest(http.MethodGet, "http://192.168.1.50:52539/app", nil)
	reqGet.Host = "192.168.1.50:52539"
	reqGet.AddCookie(pvCookie)
	reqGet.AddCookie(&http.Cookie{Name: "mochy_session", Value: "secret-main-session"})
	reqGet.AddCookie(&http.Cookie{Name: "app_pref", Value: "dark"})
	dedicated.ServeHTTP(recGet, reqGet)
	if recGet.Code != http.StatusOK || recGet.Body.String() != "dedicated-ok" {
		t.Fatalf("GET = %d %q", recGet.Code, recGet.Body.String())
	}
	if strings.Contains(seenCookie, "mochy_session") || strings.Contains(seenCookie, "mochy_preview") || !strings.Contains(seenCookie, "app_pref=dark") {
		t.Fatalf("upstream Cookie = %q, want app_pref only", seenCookie)
	}

	// Service-Worker script fetches are unconditionally blocked.
	recSW := httptest.NewRecorder()
	reqSW := httptest.NewRequest(http.MethodGet, "http://192.168.1.50:52539/sw.js", nil)
	reqSW.Host = "192.168.1.50:52539"
	reqSW.AddCookie(pvCookie)
	reqSW.Header.Set("Service-Worker", "script")
	dedicated.ServeHTTP(recSW, reqSW)
	if recSW.Code != http.StatusForbidden {
		t.Fatalf("SW status = %d, want 403", recSW.Code)
	}

	// Cross-port POST from main app port (:52538) is blocked with 403; same-origin POST succeeds.
	recCross := httptest.NewRecorder()
	reqCross := httptest.NewRequest(http.MethodPost, "http://192.168.1.50:52539/api", nil)
	reqCross.Host = "192.168.1.50:52539"
	reqCross.AddCookie(pvCookie)
	reqCross.Header.Set("Origin", "http://192.168.1.50:52538")
	reqCross.Header.Set("Sec-Fetch-Site", "same-site")
	dedicated.ServeHTTP(recCross, reqCross)
	if recCross.Code != http.StatusForbidden {
		t.Fatalf("cross-port POST status = %d, want 403", recCross.Code)
	}

	recPost := httptest.NewRecorder()
	reqPost := httptest.NewRequest(http.MethodPost, "http://192.168.1.50:52539/api", nil)
	reqPost.Host = "192.168.1.50:52539"
	reqPost.AddCookie(pvCookie)
	reqPost.Header.Set("Origin", "http://192.168.1.50:52539")
	reqPost.Header.Set("Sec-Fetch-Site", "same-origin")
	dedicated.ServeHTTP(recPost, reqPost)
	if recPost.Code != http.StatusOK || recPost.Body.String() != "posted" {
		t.Fatalf("same-origin POST = %d %q", recPost.Code, recPost.Body.String())
	}

	// Revocation cuts off access immediately.
	if ok, err := previews.Revoke(ctx, alice, grant.ID); err != nil || !ok {
		t.Fatalf("Revoke = %v, %v", ok, err)
	}
	recRevoked := httptest.NewRecorder()
	reqRevoked := httptest.NewRequest(http.MethodGet, "http://192.168.1.50:52539/app", nil)
	reqRevoked.Host = "192.168.1.50:52539"
	reqRevoked.AddCookie(pvCookie)
	dedicated.ServeHTTP(recRevoked, reqRevoked)
	if recRevoked.Code != http.StatusUnauthorized {
		t.Fatalf("post-revoke status = %d, want 401", recRevoked.Code)
	}
}
