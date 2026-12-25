package httpapi

import (
	"net/http"
	"strings"
	"testing"
)

// Whatever spelling a request gives its path, it gets only what the clean
// spelling would get: without a credential the API is never reached, nothing
// answers with a server error, a redirect stays on this host, and the API's
// own answer comes only from the clean spelling of its route.
func TestHostilePathsNeverSkipTheGate(t *testing.T) {
	paths := []string{
		"/api/../x",
		"/api/%2e%2e/x",
		"/api//x",
		"//api/x",
		"/api/%2fx",
		"/api/%2Fx",
		"/api/x%00",
		"/api/x/../x",
		"/api/x;a=b",
		"/api/x%2f",
		"/API/x",
		"/api",
		"/api/",
		"/api/" + strings.Repeat("a", 64<<10),
	}
	methods := []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodDelete, "PROPFIND"}
	for _, method := range methods {
		for _, p := range paths {
			name := method + " " + p[:min(len(p), 40)]
			var hits int
			h := apiEnv{frontend: site}.handler(&hits)
			anon := serve(h, method, p, false)
			if hits != 0 {
				t.Errorf("%s without a credential reached the API %d times", name, hits)
			}
			if anon.Code >= 500 {
				t.Errorf("%s without a credential = %d", name, anon.Code)
			}
			authed := serve(h, method, p, true)
			if authed.Code >= 500 {
				t.Errorf("%s with a credential = %d", name, authed.Code)
			}
			for _, rec := range []string{anon.Header().Get("Location"), authed.Header().Get("Location")} {
				if rec != "" && (!strings.HasPrefix(rec, "/") || strings.HasPrefix(rec, "//")) {
					t.Errorf("%s redirects to %q, off this host's paths", name, rec)
				}
			}
			if strings.Contains(authed.Body.String(), "path=") {
				t.Errorf("%s was answered by the API route: %q", name, authed.Body.String())
			}
		}
	}

	// The control: the clean spelling is answered by the API, so the check
	// above can fail.
	var hits int
	h := apiEnv{frontend: site}.handler(&hits)
	if rec := serve(h, http.MethodGet, "/api/x", true); rec.Body.String() != "path=/x" {
		t.Fatalf("GET /api/x = %d %q, want the API's answer", rec.Code, rec.Body.String())
	}

	// Same invariant for nested native paths under /api/.
	nativePaths := []string{
		"/api/../native/x",
		"/api/%2e%2e/native/x",
		"/api//native/x",
		"//api/native/x",
		"/api/native%2fx",
		"/api/native/x%00",
		"/api/native/x/../x",
		"/api/native/x;a=b",
		"/api/unknown",
		"/api/",
	}
	for _, method := range methods {
		for _, p := range nativePaths {
			var nativeHits int
			nmux := http.NewServeMux()
			nmux.HandleFunc("GET /native/x", func(w http.ResponseWriter, r *http.Request) {
				nativeHits++
				_, _ = w.Write([]byte("native=" + r.URL.Path))
			})
			nh := New(Config{
				Identity: provider{}, Rest: denyRest, Stream: denyRest, Frontend: site,
				NativeRest: nmux,
			})
			anon := serve(nh, method, p, false)
			if nativeHits != 0 {
				t.Errorf("native %s %s without credential reached handler %d times", method, p, nativeHits)
			}
			if anon.Code >= 500 {
				t.Errorf("native %s %s without credential = %d", method, p, anon.Code)
			}
			authed := serve(nh, method, p, true)
			if authed.Code >= 500 {
				t.Errorf("native %s %s with credential = %d", method, p, authed.Code)
			}
			if strings.Contains(authed.Body.String(), "native=") {
				t.Errorf("native %s %s reached native handler: %q", method, p, authed.Body.String())
			}
		}
	}
	var nativeHits int
	nmux := http.NewServeMux()
	nmux.HandleFunc("GET /native/x", func(w http.ResponseWriter, r *http.Request) {
		nativeHits++
		_, _ = w.Write([]byte("native=" + r.URL.Path))
	})
	nh := New(Config{
		Identity: provider{}, Rest: denyRest, Stream: denyRest, Frontend: site,
		NativeRest: nmux,
	})
	if rec := serve(nh, http.MethodGet, "/api/unknown", false); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /api/unknown = %d, want 401", rec.Code)
	}
	if rec := serve(nh, http.MethodGet, "/api/unknown", true); rec.Code != http.StatusNotFound || rec.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("authenticated GET /api/unknown = %d cors=%q, want 404 with CORS", rec.Code, rec.Header().Get("Access-Control-Allow-Origin"))
	}
	if rec := serve(nh, http.MethodGet, "/api/native/x", true); rec.Code != http.StatusOK || rec.Body.String() != "native=/native/x" || nativeHits != 1 {
		t.Fatalf("GET /api/native/x = %d %q (hits %d), want 200 native=/native/x", rec.Code, rec.Body.String(), nativeHits)
	}
}
