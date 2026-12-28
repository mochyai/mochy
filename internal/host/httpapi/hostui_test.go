package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/host/hostui"
	"github.com/mochyai/mochy/internal/host/httpapi"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
)

// fakeHostUI records what reached the host's screen; a saved body is counted,
// not kept.
type fakeHostUI struct {
	opened, revealed, launched []string
	saved                      map[string]int64
	notices                    []hostui.Notice
	access                     hostui.Access
	accessErr                  error
	openErr                    error
	requestErr                 error
}

func (s *fakeHostUI) OpenURL(_ context.Context, u string) error {
	if s.openErr != nil {
		return s.openErr
	}
	s.opened = append(s.opened, u)
	return nil
}

func (s *fakeHostUI) SaveDownload(_ context.Context, name string, r io.Reader) error {
	n, err := io.Copy(io.Discard, r)
	if err != nil {
		return err
	}
	s.saved[name] = n
	return nil
}

func (s *fakeHostUI) Notify(_ context.Context, n hostui.Notice) error {
	s.notices = append(s.notices, n)
	return nil
}

func (s *fakeHostUI) NotificationAccess(context.Context) (hostui.Access, error) {
	return s.access, s.accessErr
}

func (s *fakeHostUI) RequestNotificationAccess(context.Context) (hostui.Access, error) {
	if s.requestErr != nil {
		return "", s.requestErr
	}
	s.access = hostui.AccessGranted
	return s.access, nil
}

func (s *fakeHostUI) Reveal(_ context.Context, p string) error {
	s.revealed = append(s.revealed, p)
	return nil
}

func (s *fakeHostUI) OpenPath(_ context.Context, p string) error {
	s.launched = append(s.launched, p)
	return nil
}

func serveHostUI(sc *hostui.Screen) http.Handler {
	mux := http.NewServeMux()
	httpapi.RegisterHostUI(mux, sc, slog.New(slog.NewTextHandler(io.Discard, nil)))
	return mux
}

func withHostUIScreen() (http.Handler, *fakeHostUI) {
	f := &fakeHostUI{saved: map[string]int64{}, access: hostui.AccessDefault}
	return serveHostUI(hostui.NewScreen(f)), f
}

// callHostUI sends body (JSON unless a reader) as alice, or signed out when
// signedIn is false, and decodes the answer into out.
func callHostUI(t *testing.T, h http.Handler, method, path string, body any, out any, signedIn bool) int {
	t.Helper()
	var r io.Reader
	switch b := body.(type) {
	case nil:
	case io.Reader:
		r = b
	default:
		data, err := json.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		r = bytes.NewReader(data)
	}
	req := httptest.NewRequest(method, path, r)
	if signedIn {
		req = req.WithContext(identity.WithPrincipal(req.Context(), kernel.Principal{Owner: "alice", Subject: "alice-sub"}))
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if out != nil && w.Body.Len() > 0 {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatalf("%s %s: %v: %s", method, path, err, w.Body)
		}
	}
	return w.Code
}

var hostUIActions = []string{
	"/host-ui/open", "/host-ui/downloads", "/host-ui/notifications",
	"/host-ui/notifications/access", "/host-ui/reveal", "/host-ui/open-path",
}

// A server with a screen reports availability and notification access; one
// without says available:false and answers 404 on every action; a signed-out
// caller gets 401 on all routes.
func TestHostUIAvailability(t *testing.T) {
	h, _ := withHostUIScreen()
	var got map[string]any
	if code := callHostUI(t, h, http.MethodGet, "/host-ui", nil, &got, true); code != http.StatusOK || got["available"] != true || got["notifications"] != "default" {
		t.Fatalf("screen: %d %v", code, got)
	}
	if code := callHostUI(t, h, http.MethodGet, "/host-ui", nil, nil, false); code != http.StatusUnauthorized {
		t.Fatalf("signed out: %d; want 401", code)
	}
	for _, p := range hostUIActions {
		if code := callHostUI(t, h, http.MethodPost, p, map[string]string{}, nil, false); code != http.StatusUnauthorized {
			t.Fatalf("signed out POST %s: %d; want 401", p, code)
		}
	}

	none := http.NewServeMux()
	httpapi.RegisterHostUI(none, nil, nil)
	got = nil
	if code := callHostUI(t, none, http.MethodGet, "/host-ui", nil, &got, true); code != http.StatusOK || got["available"] != false || got["notifications"] != nil {
		t.Fatalf("no screen: %d %v", code, got)
	}
	for _, p := range hostUIActions {
		var errBody map[string]string
		if code := callHostUI(t, none, http.MethodPost, p, map[string]string{"url": "https://example.com"}, &errBody, true); code != http.StatusNotFound || errBody["error"] != "not_found" || errBody["message"] != "no host screen" {
			t.Fatalf("no screen POST %s: %d %v; want 404 no host screen", p, code, errBody)
		}
	}
}

// When the host cannot report notification access, it logs a warning and
// degrades notifications to "unsupported" while keeping the screen available.
func TestHostUIUnreadableAccessKeepsTheScreen(t *testing.T) {
	var logs bytes.Buffer
	f := &fakeHostUI{saved: map[string]int64{}, accessErr: errors.New("notification center unavailable")}
	h := http.NewServeMux()
	httpapi.RegisterHostUI(h, hostui.NewScreen(f), slog.New(slog.NewTextHandler(&logs, nil)))
	var got map[string]any
	if code := callHostUI(t, h, http.MethodGet, "/host-ui", nil, &got, true); code != http.StatusOK || got["available"] != true || got["notifications"] != "unsupported" {
		t.Fatalf("got %d %v", code, got)
	}
	if !strings.Contains(logs.String(), "level=WARN") {
		t.Fatalf("expected warn log, got %q", logs.String())
	}
	if code := callHostUI(t, h, http.MethodPost, "/host-ui/open", map[string]string{"url": "https://example.com"}, nil, true); code != http.StatusNoContent {
		t.Fatalf("open: %d", code)
	}
}

// Only web URLs open; unknown fields, trailing data, and bodies over 16 KiB
// are 400; unexpected host failures are 500.
func TestHostUIOpenAndJSONCap(t *testing.T) {
	h, f := withHostUIScreen()
	if code := callHostUI(t, h, http.MethodPost, "/host-ui/open", map[string]string{"url": "https://example.com/a"}, nil, true); code != http.StatusNoContent {
		t.Fatalf("open: %d", code)
	}
	for _, body := range []any{
		map[string]string{"url": "file:///etc/passwd"},
		map[string]string{"url": "https://example.com", "extra": "x"},
		"not an object",
		strings.NewReader(`{"url":"https://example.com"}{"url":"https://example.com"}`),
	} {
		if code := callHostUI(t, h, http.MethodPost, "/host-ui/open", body, nil, true); code != http.StatusBadRequest {
			t.Fatalf("open %v: %d; want 400", body, code)
		}
	}
	const maxBody = 16 << 10
	validJSON := `{"url":"https://example.com/cap"}`
	if code := callHostUI(t, h, http.MethodPost, "/host-ui/open", strings.NewReader(strings.Repeat(" ", maxBody-len(validJSON))+validJSON), nil, true); code != http.StatusNoContent {
		t.Fatalf("exact 16KiB body = %d; want 204", code)
	}
	if code := callHostUI(t, h, http.MethodPost, "/host-ui/open", strings.NewReader(strings.Repeat(" ", maxBody-len(validJSON)+1)+validJSON), nil, true); code != http.StatusBadRequest {
		t.Fatalf("over 16KiB body = %d; want 400", code)
	}
	if len(f.opened) != 2 || f.opened[0] != "https://example.com/a" || f.opened[1] != "https://example.com/cap" {
		t.Fatalf("opened %v", f.opened)
	}

	f.openErr = errors.New("browser crashed")
	var errBody map[string]string
	if code := callHostUI(t, h, http.MethodPost, "/host-ui/open", map[string]string{"url": "https://example.com"}, &errBody, true); code != http.StatusInternalServerError || errBody["error"] != "internal_error" || errBody["message"] != "host screen failed" {
		t.Fatalf("host failure = %d %v; want 500", code, errBody)
	}
}

// A file the page hands over is kept under the name it asks for, up to 64 MiB.
func TestHostUIDownloads(t *testing.T) {
	h, f := withHostUIScreen()
	if code := callHostUI(t, h, http.MethodPost, "/host-ui/downloads?name=chat.png", strings.NewReader("png bytes"), nil, true); code != http.StatusNoContent || f.saved["chat.png"] != 9 {
		t.Fatalf("save: %d; saved %v", code, f.saved)
	}
	big := io.LimitReader(hostUIZeros{}, 64<<20+1)
	var errBody map[string]string
	if code := callHostUI(t, h, http.MethodPost, "/host-ui/downloads?name=big.bin", big, &errBody, true); code != http.StatusRequestEntityTooLarge || errBody["error"] != "request_too_large" || errBody["message"] != "file too large" {
		t.Fatalf("too large: %d %v; want 413", code, errBody)
	}
}

type hostUIZeros struct{}

func (hostUIZeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

// A notification needs a title and a page of this server; access is asked
// for once and then reported.
func TestHostUINotifications(t *testing.T) {
	h, f := withHostUIScreen()
	n := map[string]string{"title": "Done", "body": "b", "tag": "run-1", "path": "/chat/s1"}
	if code := callHostUI(t, h, http.MethodPost, "/host-ui/notifications", n, nil, true); code != http.StatusNoContent {
		t.Fatalf("notify: %d", code)
	}
	if code := callHostUI(t, h, http.MethodPost, "/host-ui/notifications", map[string]string{"title": "x", "path": "https://evil.example"}, nil, true); code != http.StatusBadRequest {
		t.Fatalf("foreign path: %d; want 400", code)
	}
	if len(f.notices) != 1 || f.notices[0] != (hostui.Notice{Title: "Done", Body: "b", Tag: "run-1", Path: "/chat/s1"}) {
		t.Fatalf("notices %+v", f.notices)
	}
	var got map[string]string
	if code := callHostUI(t, h, http.MethodPost, "/host-ui/notifications/access", nil, &got, true); code != http.StatusOK || got["notifications"] != "granted" {
		t.Fatalf("request access: %d %v", code, got)
	}
	var state map[string]any
	if callHostUI(t, h, http.MethodGet, "/host-ui", nil, &state, true); state["notifications"] != "granted" {
		t.Fatalf("access after asking: %v", state)
	}
	f.requestErr = errors.New("prompt failed")
	if code := callHostUI(t, h, http.MethodPost, "/host-ui/notifications/access", nil, nil, true); code != http.StatusInternalServerError {
		t.Fatalf("request error: %d; want 500", code)
	}
}

// A file on the host is shown or opened by its absolute path.
func TestHostUIFiles(t *testing.T) {
	h, f := withHostUIScreen()
	notes := filepath.Join(t.TempDir(), "notes.md")
	report := filepath.Join(t.TempDir(), "report.pdf")
	if code := callHostUI(t, h, http.MethodPost, "/host-ui/reveal", map[string]string{"path": notes}, nil, true); code != http.StatusNoContent {
		t.Fatalf("reveal: %d", code)
	}
	if code := callHostUI(t, h, http.MethodPost, "/host-ui/open-path", map[string]string{"path": report}, nil, true); code != http.StatusNoContent {
		t.Fatalf("open path: %d", code)
	}
	for _, p := range []string{"/host-ui/reveal", "/host-ui/open-path"} {
		if code := callHostUI(t, h, http.MethodPost, p, map[string]string{"path": "notes.md"}, nil, true); code != http.StatusBadRequest {
			t.Fatalf("%s relative: %d; want 400", p, code)
		}
	}
	if len(f.revealed) != 1 || f.revealed[0] != notes || len(f.launched) != 1 || f.launched[0] != report {
		t.Fatalf("revealed %v, launched %v", f.revealed, f.launched)
	}
}
