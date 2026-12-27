//go:build darwin || linux || windows

package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func TestHostPageURLAndOriginValidationPerOS(t *testing.T) {
	t.Parallel()
	if got := hostPageURLForOS("darwin", "abc"); got != "wails://localhost/_host/abc" {
		t.Fatalf("darwin hostPageURL = %q", got)
	}
	if got := hostPageURLForOS("linux", "abc"); got != "wails://localhost/_host/abc" {
		t.Fatalf("linux hostPageURL = %q", got)
	}
	if got := hostPageURLForOS("windows", "abc"); got != "http://wails.localhost/_host/abc" {
		t.Fatalf("windows hostPageURL = %q", got)
	}

	tests := []struct {
		name string
		goos string
		info *application.OriginInfo
		want bool
	}{
		{"nil info fail-closed", "darwin", nil, false},
		{"windows nil info fail-closed", "windows", nil, false},
		{"linux nil info fail-closed", "linux", nil, false},
		{"darwin host main frame ok", "darwin", &application.OriginInfo{Origin: "wails://localhost/_host/1", IsMainFrame: true}, true},
		{"darwin host subframe rejected", "darwin", &application.OriginInfo{Origin: "wails://localhost/_host/1", IsMainFrame: false}, false},
		{"darwin remote https rejected", "darwin", &application.OriginInfo{Origin: "https://evil.example/_host/1", IsMainFrame: true}, false},
		{"windows host matching top ok", "windows", &application.OriginInfo{Origin: "http://wails.localhost/_host/1", TopOrigin: "http://wails.localhost/_host/1"}, true},
		{"windows host mismatched top rejected", "windows", &application.OriginInfo{Origin: "http://wails.localhost/_host/1", TopOrigin: "https://evil.example"}, false},
		{"windows remote https rejected", "windows", &application.OriginInfo{Origin: "https://evil.example", TopOrigin: "https://evil.example"}, false},
		{"linux host ok", "linux", &application.OriginInfo{Origin: "wails://localhost/_host/1"}, true},
		{"linux remote https rejected", "linux", &application.OriginInfo{Origin: "https://evil.example"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isHostPageOrigin(tt.goos, tt.info); got != tt.want {
				t.Fatalf("isHostPageOrigin(%q, %+v) = %v, want %v", tt.goos, tt.info, got, tt.want)
			}
		})
	}
}

func TestHostPageRegistryCardOneTimeAndCrashRecoveryRedirect(t *testing.T) {
	t.Parallel()
	w := &windows{ctx: t.Context(), mode: modeWeb, webURL: "https://mochy.example.com"}

	// Active card page is readable repeatedly until card state is cleared.
	w.mu.Lock()
	w.card = newCardRenderState(cardModeEdit, "<html>card-body</html>", "n1", false, nil)
	cardURL := w.card.url
	w.mu.Unlock()
	cardPath := hostPagePathPrefix + strings.TrimPrefix(cardURL, hostPageBaseForOS(hostPageOSFromURL(cardURL)))
	for range 2 {
		rec := httptest.NewRecorder()
		w.serveHostPage(rec, httptest.NewRequest(http.MethodGet, cardPath, nil))
		if rec.Code != http.StatusOK || rec.Body.String() != "<html>card-body</html>" {
			t.Fatalf("card GET = %d %q", rec.Code, rec.Body.String())
		}
		if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("Referrer-Policy") != "no-referrer" {
			t.Fatalf("unexpected headers: %v", rec.Header())
		}
	}
	w.mu.Lock()
	w.card = cardRenderState{}
	w.mu.Unlock()
	rec := httptest.NewRecorder()
	w.serveHostPage(rec, httptest.NewRequest(http.MethodGet, cardPath, nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cleared card GET = %d, want 404", rec.Code)
	}

	// One-time page (POST auth completion form) succeeds once on GET and wipes
	// its credential HTML immediately; HEAD does not consume it.
	oneURL := w.registerOneTimePage("<form id='auth-complete-form'></form>")
	onePath := hostPagePathPrefix + strings.TrimPrefix(oneURL, hostPageBaseForOS(hostPageOSFromURL(oneURL)))
	headRec := httptest.NewRecorder()
	w.serveHostPage(headRec, httptest.NewRequest(http.MethodHead, onePath, nil))
	if headRec.Code != http.StatusOK || headRec.Body.Len() != 0 {
		t.Fatalf("one-time HEAD = %d len=%d, want 200 len=0", headRec.Code, headRec.Body.Len())
	}
	first := httptest.NewRecorder()
	w.serveHostPage(first, httptest.NewRequest(http.MethodGet, onePath, nil))
	if first.Code != http.StatusOK || !strings.Contains(first.Body.String(), "auth-complete-form") {
		t.Fatalf("first one-time GET = %d %q", first.Code, first.Body.String())
	}

	// Repeat GET to the consumed one-time ID while still in active ModeWeb
	// (e.g. Windows WebView2 crash recovery restoring lastNavigatedURL)
	// redirects cleanly to w.webURL without re-exposing credentials.
	recovery := httptest.NewRecorder()
	w.serveHostPage(recovery, httptest.NewRequest(http.MethodGet, onePath, nil))
	if recovery.Code != http.StatusSeeOther || recovery.Header().Get("Location") != "https://mochy.example.com" {
		t.Fatalf("consumed one-time recovery GET = %d loc=%q, want 303 https://mochy.example.com", recovery.Code, recovery.Header().Get("Location"))
	}
	if strings.Contains(recovery.Body.String(), "auth-complete-form") {
		t.Fatal("consumed one-time page leaked form HTML on repeat GET")
	}

	// Mode switch clears both card and one-time host page ID, returning 404.
	w.enterLocalPending("Mochy")
	afterSwitch := httptest.NewRecorder()
	w.serveHostPage(afterSwitch, httptest.NewRequest(http.MethodGet, onePath, nil))
	if afterSwitch.Code != http.StatusNotFound {
		t.Fatalf("after mode switch GET = %d, want 404", afterSwitch.Code)
	}

	// Registering a new one-time page replaces the single slot immediately.
	firstSlot := w.registerOneTimePage("<html>old</html>")
	secondSlot := w.registerOneTimePage("<html>new</html>")
	oldPath := hostPagePathPrefix + strings.TrimPrefix(firstSlot, hostPageBaseForOS(hostPageOSFromURL(firstSlot)))
	newPath := hostPagePathPrefix + strings.TrimPrefix(secondSlot, hostPageBaseForOS(hostPageOSFromURL(secondSlot)))
	oldRec := httptest.NewRecorder()
	w.serveHostPage(oldRec, httptest.NewRequest(http.MethodGet, oldPath, nil))
	if oldRec.Code != http.StatusNotFound {
		t.Fatalf("superseded one-time page GET = %d, want 404", oldRec.Code)
	}
	newRec := httptest.NewRecorder()
	w.serveHostPage(newRec, httptest.NewRequest(http.MethodGet, newPath, nil))
	if newRec.Code != http.StatusOK || newRec.Body.String() != "<html>new</html>" {
		t.Fatalf("active one-time page GET = %d %q", newRec.Code, newRec.Body.String())
	}

	// Non-GET/HEAD methods and traversal/unknown paths are rejected.
	postRec := httptest.NewRecorder()
	w.serveHostPage(postRec, httptest.NewRequest(http.MethodPost, newPath, nil))
	if postRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST host page = %d, want 405", postRec.Code)
	}
	slashRec := httptest.NewRecorder()
	w.serveHostPage(slashRec, httptest.NewRequest(http.MethodGet, hostPagePathPrefix+"a/b", nil))
	if slashRec.Code != http.StatusNotFound {
		t.Fatalf("nested path GET = %d, want 404", slashRec.Code)
	}
}

func hostPageOSFromURL(u string) string {
	if strings.HasPrefix(u, "http://wails.localhost") {
		return "windows"
	}
	return "darwin"
}
