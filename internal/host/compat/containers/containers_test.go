package containers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	envapp "github.com/mochyai/mochy/internal/environment/app"
	envdomain "github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/host/compat/kit"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
)

const me kernel.OwnerID = "alice"

// fakeEnvs serves one running world c1 of alice's with files, one stopped
// world c2, another owner's c3 and alice's machine m1.
type fakeEnvs struct {
	mu       sync.Mutex
	files    map[string]string
	changeAt int // the open after which a.txt's content changes; 0 never
	opens    int
	term     *fakeTerm
	released chan struct{}
	uploads  map[string]string
}

func (f *fakeEnvs) List(context.Context, kernel.Principal) ([]envapp.Environment, error) {
	return []envapp.Environment{{Sandbox: &envapp.SandboxView{ID: "c1", Owner: me, Image: "img", State: "running",
		Status: "Up since x", WorkDir: "/root", Created: time.Unix(5, 0)}},
		{Machine: &machinedomain.StatusView{ID: "m1", Owner: me, Name: "", Meta: machinedomain.Metadata{Hostname: "mac"},
			Presence: machinedomain.PresenceOnline}}}, nil
}

func (f *fakeEnvs) Get(_ context.Context, _ kernel.Principal, id string) (envapp.Environment, error) {
	switch id {
	case "locked":
		return envapp.Environment{}, envapp.ErrSandboxLocked
	case "c1":
		return envapp.Environment{Sandbox: &envapp.SandboxView{ID: "c1", Owner: me, State: "running"}}, nil
	case "c3":
		return envapp.Environment{}, &envapp.ErrSandboxDenied{Reason: envdomain.ErrSandboxForeign}
	}
	return envapp.Environment{}, envapp.ErrUnknownEnvironment
}

func (f *fakeEnvs) Browser(_ context.Context, p kernel.Principal, id string) (execenv.Browser, error) {
	switch id {
	case "c2":
		return nil, envapp.ErrSandboxNotRunning
	case "m1":
		return nil, execenv.ErrUnsupported
	}
	if _, err := f.Get(context.Background(), p, id); err != nil {
		return nil, err
	}
	return fakeBrowser{f}, nil
}

func (f *fakeEnvs) OpenTerminal(_ context.Context, p kernel.Principal, id string, rows, cols uint16) (*envapp.TerminalSession, func(), error) {
	if id == "c2" {
		return nil, nil, envapp.ErrSandboxNotRunning
	}
	if _, err := f.Get(context.Background(), p, id); err != nil {
		return nil, nil, err
	}
	f.term = newFakeTerm()
	released := make(chan struct{})
	f.released = released
	var once sync.Once
	return &envapp.TerminalSession{Terminal: f.term}, func() { once.Do(func() { close(released) }) }, nil
}

func (f *fakeEnvs) Upload(_ context.Context, _ kernel.Principal, id, name string, data io.Reader) (string, string, error) {
	if id == "c2" {
		return "", "", envapp.ErrSandboxNotRunning
	}
	if id == "locked" {
		return "", "", envapp.ErrSandboxLocked
	}
	b, err := io.ReadAll(data)
	if err != nil {
		return "", "", err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.uploads[name] = string(b)
	return name, "/root/" + name, nil
}

type fakeBrowser struct{ f *fakeEnvs }

func (b fakeBrowser) ListFiles(_ context.Context, p string, _ int) ([]execenv.BrowseEntry, bool, error) {
	if p == "/proc" {
		return nil, false, execenv.ErrPathRefused
	}
	var out []execenv.BrowseEntry
	for _, n := range []string{"b.txt", "zdir", "a.txt", "adir", "pic.png"} {
		out = append(out, execenv.BrowseEntry{Name: n, Path: "/root/" + n, IsDir: strings.HasSuffix(n, "dir"),
			IsRegular: !strings.HasSuffix(n, "dir"), ModTime: time.Unix(7, 0)})
	}
	return out, true, nil
}

func (b fakeBrowser) OpenFile(_ context.Context, p string) (execenv.BrowseFile, error) {
	b.f.mu.Lock()
	defer b.f.mu.Unlock()
	data, ok := b.f.files[p]
	if !ok {
		return execenv.BrowseFile{}, fs.ErrNotExist
	}
	b.f.opens++
	if b.f.changeAt > 0 && b.f.opens > b.f.changeAt {
		data += "changed"
	}
	name := p[strings.LastIndex(p, "/")+1:]
	return execenv.BrowseFile{ReadCloser: io.NopCloser(strings.NewReader(data)),
		Entry: execenv.BrowseEntry{Name: name, Path: p, IsRegular: true, Size: int64(len(data)), ModTime: time.Unix(7, 0)}}, nil
}

// fakeTerm echoes what is typed; "exit\r" ends it with code 3.
type fakeTerm struct {
	out    chan []byte
	once   sync.Once
	closed chan struct{}
}

func newFakeTerm() *fakeTerm {
	return &fakeTerm{out: make(chan []byte, 8), closed: make(chan struct{})}
}

func (t *fakeTerm) Read(b []byte) (int, error) {
	select {
	case d, ok := <-t.out:
		if !ok {
			return 0, io.EOF
		}
		return copy(b, d), nil
	case <-t.closed:
		return 0, io.EOF
	}
}

func (t *fakeTerm) Write(b []byte) (int, error) {
	if string(b) == "exit\r" {
		t.once.Do(func() { close(t.out) })
		return len(b), nil
	}
	t.out <- append([]byte("echo:"), b...)
	return len(b), nil
}

func (t *fakeTerm) Close() error {
	select {
	case <-t.closed:
	default:
		close(t.closed)
	}
	return nil
}

func (t *fakeTerm) Resize(context.Context, uint16, uint16) error { return nil }
func (t *fakeTerm) Wait(context.Context) (int, error)            { return 3, nil }

var (
	_ environments           = (*fakeEnvs)(nil)
	_ execenv.Browser        = fakeBrowser{}
	_ execenv.TerminalWaiter = (*fakeTerm)(nil)
)

func newServer(t *testing.T) (*fakeEnvs, http.Handler) {
	f := &fakeEnvs{files: map[string]string{"/root/a.txt": "0123456789", "/root/pic.png": "not an image",
		"/root/x.svg": "<svg><script>alert(1)</script></svg>"}, uploads: map[string]string{}}
	mux := http.NewServeMux()
	d := &deps{envs: f, upload: 1024, origins: map[string]bool{"https://app.example": true}, log: slog.New(slog.DiscardHandler)}
	mux.HandleFunc("GET /v1/containers", d.list)
	mux.HandleFunc("GET /v1/containers/{id}", d.inspect)
	mux.HandleFunc("GET /v1/containers/{id}/files", d.listFiles)
	mux.HandleFunc("GET /v1/containers/{id}/files/content", d.fileContent)
	mux.HandleFunc("GET /v1/containers/{id}/terminal", d.terminal)
	mux.HandleFunc("POST /v1/files/upload", d.uploadFile)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mux.ServeHTTP(w, r.WithContext(identity.WithPrincipal(r.Context(), kernel.Principal{Owner: me})))
	})
	return f, h
}

func get(t *testing.T, h http.Handler, path string, hdr ...string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, path, nil)
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func wantStatus(t *testing.T, w *httptest.ResponseRecorder, status int, body string) {
	t.Helper()
	if w.Code != status || !strings.Contains(w.Body.String(), body) {
		t.Fatalf("status %d body %s, want %d with %q", w.Code, w.Body.String(), status, body)
	}
}

// The list and the detail are the old EnvironmentDetail; a world of
// another owner is 403, an unknown one 404 container_not_found.
func TestListAndInspect(t *testing.T) {
	_, h := newServer(t)
	w := get(t, h, "/v1/containers")
	var got []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || len(got) != 2 {
		t.Fatalf("list %s: %v", w.Body.String(), err)
	}
	if got[0]["kind"] != "container" || got[0]["work_dir"] != "/root" || got[0]["created"] != float64(5) || got[0]["owner_id"] != "alice" {
		t.Fatalf("container = %v", got[0])
	}
	if got[1]["kind"] != "user_machine" || got[1]["state"] != "running" || got[1]["name"] != "mac" {
		t.Fatalf("machine = %v", got[1])
	}
	wantStatus(t, get(t, h, "/v1/containers/c1"), http.StatusOK, `"state":"running"`)
	wantStatus(t, get(t, h, "/v1/containers/locked"), http.StatusForbidden, `"error":"sandbox_locked"`)
	wantStatus(t, get(t, h, "/v1/containers/c3"), http.StatusForbidden, `"error":"access denied"`)
	wantStatus(t, get(t, h, "/v1/containers/nope"), http.StatusNotFound, `"error":"container_not_found"`)
}

// Port of TestContainerFiles_OwnerRunningAndPagination: directories first,
// then names; pages of limit with a cursor; the old refusals.
func TestListFiles(t *testing.T) {
	_, h := newServer(t)
	w := get(t, h, "/v1/containers/c1/files?path=/root/&limit=2")
	var page fileList
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if page.CurrentPath != "/root" || page.ParentPath != "/" || !page.Truncated || len(page.Entries) != 2 ||
		page.Entries[0].Name != "adir" || page.Entries[1].Name != "zdir" || page.NextCursor == "" {
		t.Fatalf("page 1 = %+v", page)
	}
	w = get(t, h, "/v1/containers/c1/files?path=/root&limit=2&cursor="+page.NextCursor)
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Entries) != 2 || page.Entries[0].Name != "a.txt" || page.Entries[0].PreviewKind != "text" ||
		page.Entries[0].ModifiedAt != "1970-01-01T00:00:07Z" || page.Entries[1].Name != "b.txt" {
		t.Fatalf("page 2 = %+v", page)
	}
	wantStatus(t, get(t, h, "/v1/containers/c1/files?cursor=@@"), http.StatusBadRequest, `"error":"invalid_path"`)
	wantStatus(t, get(t, h, "/v1/containers/c1/files?path=/proc"), http.StatusBadRequest, `"error":"invalid_path"`)
	wantStatus(t, get(t, h, "/v1/containers/c2/files"), http.StatusConflict, `"error":"container_not_running"`)
	wantStatus(t, get(t, h, "/v1/containers/m1/files"), http.StatusNotImplemented, `"error":"file_browser_unavailable"`)
	wantStatus(t, get(t, h, "/v1/containers/locked/files"), http.StatusForbidden, `"error":"sandbox_locked"`)
	wantStatus(t, get(t, h, "/v1/containers/c3/files"), http.StatusForbidden, `"error":"forbidden"`)
	wantStatus(t, get(t, h, "/v1/containers/nope/files"), http.StatusNotFound, `"error":"container_not_found"`)
	if p := get(t, h, "/v1/containers/c1/files?path=/").Body.String(); !strings.Contains(p, `"parent_path":""`) {
		t.Fatalf("root parent = %s", p)
	}
}

// Port of TestContainerFileContent_Range and _ChangedBetweenSniffAndStream:
// one byte range, nosniff, the type sniffed from content, an SVG served as
// text.
func TestFileContent(t *testing.T) {
	f, h := newServer(t)
	w := get(t, h, "/v1/containers/c1/files/content?path=/root/a.txt", "Range", "bytes=3-6")
	if w.Code != http.StatusPartialContent || w.Body.String() != "3456" || w.Header().Get("Content-Range") != "bytes 3-6/10" ||
		w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" ||
		w.Header().Get("Content-Disposition") != "inline; filename=a.txt" {
		t.Fatalf("range: %d %q %v", w.Code, w.Body.String(), w.Header())
	}
	w = get(t, h, "/v1/containers/c1/files/content?path=/root/a.txt", "Range", "bytes=0-1,4-5")
	if w.Code != http.StatusRequestedRangeNotSatisfiable || w.Header().Get("Content-Range") != "bytes */10" {
		t.Fatalf("multi-range: %d %v", w.Code, w.Header())
	}
	w = get(t, h, "/v1/containers/c1/files/content?path=/root/x.svg")
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Fatalf("svg: %d %v", w.Code, w.Header())
	}
	wantStatus(t, get(t, h, "/v1/containers/c1/files/content?path=/root/pic.png"), http.StatusUnsupportedMediaType, `"error":"unsupported_preview_type"`)
	w = get(t, h, "/v1/containers/c1/files/content?path=/root/pic.png&download=1")
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/octet-stream" ||
		w.Header().Get("Content-Disposition") != "attachment; filename=pic.png" {
		t.Fatalf("download: %d %v", w.Code, w.Header())
	}
	wantStatus(t, get(t, h, "/v1/containers/c1/files/content?path=/root/missing"), http.StatusNotFound, `"error":"file_not_found"`)
	f.changeAt = f.opens + 1
	wantStatus(t, get(t, h, "/v1/containers/c1/files/content?path=/root/a.txt"), http.StatusConflict, `"error":"file_changed"`)
}

func upload(t *testing.T, h http.Handler, id, name, content string) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/v1/files/upload?container_id="+id, &body)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// The upload goes into the world, within the size limit, and names the
// path it was written to.
func TestUpload(t *testing.T) {
	f, h := newServer(t)
	w := upload(t, h, "c1", "a.txt", "hi")
	wantStatus(t, w, http.StatusOK, `"path":"/root/a.txt"`)
	if f.uploads["a.txt"] != "hi" || !strings.Contains(w.Body.String(), `"message":"File uploaded to /root/a.txt"`) {
		t.Fatalf("uploads %v, body %s", f.uploads, w.Body.String())
	}
	wantStatus(t, upload(t, h, "c1", "big.txt", strings.Repeat("x", 4096)), http.StatusRequestEntityTooLarge, `"code":"file_too_large"`)
	wantStatus(t, upload(t, h, "", "a.txt", "hi"), http.StatusBadRequest, `"code":"invalid_container"`)
	wantStatus(t, upload(t, h, "nope", "a.txt", "hi"), http.StatusNotFound, `"code":"invalid_container"`)
	wantStatus(t, upload(t, h, "locked", "a.txt", "hi"), http.StatusForbidden, `"code":"sandbox_locked"`)
	wantStatus(t, upload(t, h, "c3", "a.txt", "hi"), http.StatusForbidden, `"code":"forbidden"`)
}

// Port of TestContainerTerminal_InteractiveProtocol and _RequiresProtocol:
// the checks before the upgrade, then ready, echoed input and the exit.
func TestTerminal(t *testing.T) {
	_, h := newServer(t)
	srv := httptest.NewServer(h)
	defer srv.Close()
	ws := "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1/containers/"
	dial := func(path, origin string, protocols ...string) (*websocket.Conn, *http.Response, error) {
		d := websocket.Dialer{Subprotocols: protocols}
		hdr := http.Header{}
		if origin != "" {
			hdr.Set("Origin", origin)
		}
		return d.Dial(ws+path, hdr)
	}
	for _, tc := range []struct {
		path, origin string
		protocols    []string
		status       int
	}{
		{"c1/terminal?cols=80&rows=24", srv.URL, nil, http.StatusBadRequest},
		{"c1/terminal?cols=80&rows=24", "https://evil.example", []string{terminalProtocol}, http.StatusForbidden},
		{"c1/terminal?cols=1&rows=24", srv.URL, []string{terminalProtocol}, http.StatusBadRequest},
		{"locked/terminal?cols=80&rows=24", srv.URL, []string{terminalProtocol}, http.StatusForbidden},
		{"c2/terminal?cols=80&rows=24", srv.URL, []string{terminalProtocol}, http.StatusConflict},
		{"nope/terminal?cols=80&rows=24", srv.URL, []string{terminalProtocol}, http.StatusNotFound},
	} {
		if _, resp, err := dial(tc.path, tc.origin, tc.protocols...); err == nil || resp == nil || resp.StatusCode != tc.status {
			t.Fatalf("%s from %q: %v %v, want %d", tc.path, tc.origin, resp, err, tc.status)
		}
	}
	conn, _, err := dial("c1/terminal?cols=80&rows=24", "https://app.example", terminalProtocol)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	read := func() (int, string) {
		if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		k, b, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		return k, string(b)
	}
	if k, m := read(); k != websocket.TextMessage || m != `{"type":"ready"}` {
		t.Fatalf("first = %d %s", k, m)
	}
	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"resize","cols":100,"rows":30}`)); err != nil {
		t.Fatal(err)
	}
	if err := conn.WriteMessage(websocket.BinaryMessage, []byte("ls")); err != nil {
		t.Fatal(err)
	}
	if k, m := read(); k != websocket.BinaryMessage || m != "echo:ls" {
		t.Fatalf("echo = %d %s", k, m)
	}
	if err := conn.WriteMessage(websocket.BinaryMessage, []byte("exit\r")); err != nil {
		t.Fatal(err)
	}
	if k, m := read(); k != websocket.TextMessage || m != `{"type":"exit","exitCode":3}` {
		t.Fatalf("exit = %d %s", k, m)
	}
	var ce *websocket.CloseError
	if _, _, err := conn.ReadMessage(); !errors.As(err, &ce) || ce.Code != websocket.CloseNormalClosure {
		t.Fatalf("close = %v", err)
	}
}

// An invalid control message ends the session with its code.
func TestTerminalInvalidMessage(t *testing.T) {
	_, h := newServer(t)
	srv := httptest.NewServer(h)
	defer srv.Close()
	d := websocket.Dialer{Subprotocols: []string{terminalProtocol}}
	conn, _, err := d.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/v1/containers/c1/terminal?cols=80&rows=24",
		http.Header{"Origin": {srv.URL}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, _, err := conn.ReadMessage(); err != nil {
		t.Fatal(err)
	}
	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"resize","cols":9999,"rows":1}`)); err != nil {
		t.Fatal(err)
	}
	if _, m, err := conn.ReadMessage(); err != nil || !strings.Contains(string(m), `"code":"invalid_terminal_message"`) {
		t.Fatalf("message = %s %v", m, err)
	}
	var ce *websocket.CloseError
	if _, _, err := conn.ReadMessage(); !errors.As(err, &ce) || ce.Code != websocket.CloseTryAgainLater || ce.Text != "invalid_terminal_message" {
		t.Fatalf("close = %v", err)
	}
}

// Cancelling the request context (server drain or session revocation) closes
// the hijacked WebSocket, closes the underlying terminal and releases its
// active session slot immediately.
func TestTerminalClosedOnContextCancel(t *testing.T) {
	f, h := newServer(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(ctx))
	}))
	defer srv.Close()
	d := websocket.Dialer{Subprotocols: []string{terminalProtocol}}
	conn, _, err := d.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/v1/containers/c1/terminal?cols=80&rows=24",
		http.Header{"Origin": {srv.URL}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, msg, err := conn.ReadMessage(); err != nil || string(msg) != `{"type":"ready"}` {
		t.Fatalf("ready = %s, %v", msg, err)
	}
	cancel()
	select {
	case <-f.term.closed:
	case <-time.After(time.Second):
		t.Fatal("terminal remained open after request context cancellation")
	}
	select {
	case <-f.released:
	case <-time.After(time.Second):
		t.Fatal("terminal slot was not released after request context cancellation")
	}
	if err := conn.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := conn.ReadMessage(); err == nil {
		t.Fatal("client WebSocket stayed readable after server closed it")
	}
}

// Register mounts nothing without the environment use cases.
func TestRegisterWithoutEnvironments(t *testing.T) {
	mux := http.NewServeMux()
	Register(mux, kit.Services{})
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/containers", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("status %d", w.Code)
	}
}
