package httpapi_test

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
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/environment/httpapi"
	"github.com/mochyai/mochy/internal/execenv"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
)

type openRangeCall struct {
	path   string
	offset int64
	length int64
}

type fakeSandboxProvider struct {
	execenv.Provisioner
	mu        sync.Mutex
	worlds    map[string]execenv.Description
	files     map[string]fakeFile
	changeAt  int
	opens     int
	openCalls []openRangeCall
	uploads   map[string]string
	failErr   error
}

type fakeFile struct {
	data    []byte
	size    int64 // overrides len(data) when > 0 for large-size limit checks
	modTime time.Time
	openErr error
	readErr error
}

func (p *fakeSandboxProvider) Describe(_ context.Context, ref execenv.Ref) (execenv.Description, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.failErr != nil {
		return execenv.Description{}, p.failErr
	}
	if d, ok := p.worlds[ref.Handle]; ok {
		return d, nil
	}
	return execenv.Description{}, execenv.ErrNotFound
}

func (p *fakeSandboxProvider) Owned(_ context.Context, o kernel.OwnerID) ([]execenv.Description, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.failErr != nil {
		return nil, p.failErr
	}
	var out []execenv.Description
	for _, d := range p.worlds {
		if d.Owner == o {
			out = append(out, d)
		}
	}
	return out, nil
}

func (p *fakeSandboxProvider) Open(_ context.Context, ref execenv.Ref) (execenv.World, error) {
	return fakeWorld{p: p, ref: ref}, nil
}

func (p *fakeSandboxProvider) driver() execenv.Driver {
	return execenv.Driver{Provisioner: p, Inventory: p}
}

type fakeWorld struct {
	execenv.World
	p   *fakeSandboxProvider
	ref execenv.Ref
}

func (w fakeWorld) Ref() execenv.Ref                                 { return w.ref }
func (w fakeWorld) FS() execenv.FS                                   { return fakeFS{p: w.p} }
func (w fakeWorld) Browser(context.Context) (execenv.Browser, error) { return w, nil }

func (w fakeWorld) ListFiles(_ context.Context, dir string, _ int) ([]execenv.BrowseEntry, bool, error) {
	if dir == "/proc" {
		return nil, false, execenv.ErrPathRefused
	}
	var out []execenv.BrowseEntry
	for _, n := range []string{"b.txt", "zdir", "a.txt", "adir", "pic.png"} {
		out = append(out, execenv.BrowseEntry{
			Name:      n,
			Path:      "/root/" + n,
			IsDir:     strings.HasSuffix(n, "dir"),
			IsRegular: !strings.HasSuffix(n, "dir"),
			ModTime:   time.Unix(7, 0),
		})
	}
	return out, true, nil
}

func (w fakeWorld) OpenFile(ctx context.Context, p string) (execenv.BrowseFile, error) {
	return w.OpenFileRange(ctx, p, 0, -1)
}

func (w fakeWorld) OpenFileRange(_ context.Context, p string, offset, length int64) (execenv.BrowseFile, error) {
	w.p.mu.Lock()
	defer w.p.mu.Unlock()
	w.p.openCalls = append(w.p.openCalls, openRangeCall{path: p, offset: offset, length: length})
	f, ok := w.p.files[p]
	if !ok {
		return execenv.BrowseFile{}, fs.ErrNotExist
	}
	w.p.opens++
	if f.openErr != nil {
		return execenv.BrowseFile{}, f.openErr
	}
	data := f.data
	size := f.size
	if size == 0 {
		size = int64(len(data))
	}
	if w.p.changeAt > 0 && w.p.opens > w.p.changeAt {
		data = append(append([]byte(nil), data...), []byte("changed")...)
		size = int64(len(data))
	}
	var slice []byte
	if offset < int64(len(data)) {
		slice = data[offset:]
		if length >= 0 && int64(len(slice)) > length {
			slice = slice[:length]
		}
	}
	name := p[strings.LastIndex(p, "/")+1:]
	var rc io.ReadCloser = io.NopCloser(bytes.NewReader(slice))
	if f.readErr != nil {
		rc = io.NopCloser(errReader{err: f.readErr})
	}
	return execenv.BrowseFile{
		ReadCloser: rc,
		Entry: execenv.BrowseEntry{
			Name: name, Path: p, IsRegular: true, Size: size, ModTime: f.modTime,
		},
	}, nil
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

type fakeFS struct {
	execenv.FS
	p *fakeSandboxProvider
}

func (f fakeFS) Extensions(context.Context) (execenv.FSExtensions, error) {
	return execenv.FSExtensions{}, nil
}

func (f fakeFS) Resolve(_ context.Context, name string) (execenv.Target, error) {
	return execenv.Target{Path: "/root/" + name}, nil
}

func (f fakeFS) Write(_ context.Context, t execenv.Target, data []byte, _ execenv.Guard) (execenv.Version, error) {
	f.p.mu.Lock()
	defer f.p.mu.Unlock()
	name := strings.TrimPrefix(t.Path, "/root/")
	f.p.uploads[name] = string(data)
	return "", nil
}

type fakeMachineStatus struct {
	list []machinedomain.StatusView
}

func (s fakeMachineStatus) ListMachines(_ context.Context, p kernel.Principal) ([]machinedomain.StatusView, error) {
	var out []machinedomain.StatusView
	for _, m := range s.list {
		if m.Owner == p.Owner {
			out = append(out, m)
		}
	}
	return out, nil
}

func (s fakeMachineStatus) GetStatus(_ context.Context, o kernel.OwnerID, id kernel.MachineID) (machinedomain.StatusView, error) {
	for _, m := range s.list {
		if m.ID == id && m.Owner == o {
			return m, nil
		}
	}
	return machinedomain.StatusView{}, machinedomain.ErrNotOwner
}

func envFixture(t *testing.T) (*fakeSandboxProvider, http.Handler) {
	t.Helper()
	const prov = "docker"
	mod := time.Unix(7, 0)
	fp := &fakeSandboxProvider{
		worlds: map[string]execenv.Description{
			"c1": {
				Ref: execenv.Ref{Provider: prov, Handle: "c1"}, Owner: me, Label: "t-1",
				Image: "img", State: "running", Status: "Up since x", WorkDir: "/root",
				Network: "bridge", Created: time.Unix(5, 0),
			},
			"c2": {
				Ref: execenv.Ref{Provider: prov, Handle: "c2"}, Owner: me, State: "exited",
			},
			"c3": {
				Ref: execenv.Ref{Provider: prov, Handle: "c3"}, Owner: other, State: "running",
			},
		},
		files: map[string]fakeFile{
			"/root/a.txt":     {data: []byte("0123456789"), modTime: mod},
			"/root/pic.png":   {data: []byte("not an image"), modTime: mod},
			"/root/x.svg":     {data: []byte("<svg><script>alert(1)</script></svg>"), modTime: mod},
			"/root/gb.txt":    {data: []byte{0xc4, 0xe3, 0xba, 0xc3}, modTime: mod}, // GB18030 non-UTF8 text
			"/root/big.txt":   {data: []byte("hello"), size: filesdomain.MaxTextPreviewBytes + 1, modTime: mod},
			"/root/huge.pdf":  {data: []byte("%PDF-1.7\n"), size: filesdomain.MaxMediaPreviewBytes + 1, modTime: mod},
			"/root/small.pdf": {data: []byte("%PDF-1.7\n"), modTime: mod},
		},
		uploads: map[string]string{},
	}
	ms := fakeMachineStatus{list: []machinedomain.StatusView{
		{ID: "m1", Owner: me, Name: "", Meta: machinedomain.Metadata{Hostname: "mac"}, Presence: machinedomain.PresenceOnline},
		{ID: "m2", Owner: me, Name: "Desk", Meta: machinedomain.Metadata{Hostname: "desk"}, Presence: machinedomain.PresenceOffline},
		{ID: "m-rev", Owner: me, Name: "Old", Presence: machinedomain.PresenceRevoked},
	}}
	_, repos := newRepos()
	sb := app.NewSandboxes(app.SandboxPlan{Provider: prov, Auth: true}, app.Worlds{prov: fp.driver()}, repos)
	envs := app.NewUserEnvironments(sb, ms)
	h := http.NewServeMux()
	httpapi.Register(h, httpapi.UseCases{
		Environments: envs,
		UploadLimit:  1024,
		Log:          slog.New(slog.DiscardHandler),
	})
	return fp, h
}

func envReq(t *testing.T, h http.Handler, method, path string, hdr ...string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, nil)
	r = r.WithContext(identity.WithPrincipal(r.Context(), kernel.Principal{Owner: me}))
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func envGet(t *testing.T, h http.Handler, path string, hdr ...string) *httptest.ResponseRecorder {
	t.Helper()
	return envReq(t, h, http.MethodGet, path, hdr...)
}

func wantResp(t *testing.T, w *httptest.ResponseRecorder, status int, sub string) {
	t.Helper()
	if w.Code != status || !strings.Contains(w.Body.String(), sub) {
		t.Fatalf("status %d body %s, want %d containing %q", w.Code, w.Body.String(), status, sub)
	}
}

func TestEnvironmentsListAndInspect(t *testing.T) {
	_, h := envFixture(t)
	w := envGet(t, h, "/environments")
	if w.Code != http.StatusOK {
		t.Fatalf("list status %d: %s", w.Code, w.Body)
	}
	var got []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	byID := map[string]map[string]any{}
	for _, item := range got {
		byID[item["id"].(string)] = item
	}
	if len(got) != 4 || byID["c1"]["kind"] != "container" || byID["c1"]["created"] != float64(5) ||
		byID["m1"]["kind"] != "user_machine" || byID["m1"]["state"] != "running" || byID["m1"]["name"] != "mac" ||
		byID["m2"]["state"] != "offline" || byID["m-rev"] != nil {
		t.Fatalf("list = %v", got)
	}

	wantResp(t, envGet(t, h, "/environments/c1"), http.StatusOK, `"state":"running"`)
	wantResp(t, envGet(t, h, "/environments/c3"), http.StatusForbidden, `"error":"forbidden"`)
	wantResp(t, envGet(t, h, "/environments/nope"), http.StatusNotFound, `"error":"container_not_found"`)

	// Without Environments configured, /environments is unmounted.
	nilH := http.NewServeMux()
	httpapi.Register(nilH, httpapi.UseCases{})
	wantResp(t, envGet(t, nilH, "/environments"), http.StatusNotFound, "")
}

func TestEnvironmentsListFiles(t *testing.T) {
	_, h := envFixture(t)
	w := envGet(t, h, "/environments/c1/files?path=/root/&limit=2")
	var page struct {
		CurrentPath string `json:"current_path"`
		ParentPath  string `json:"parent_path"`
		NextCursor  string `json:"next_cursor"`
		Truncated   bool   `json:"truncated"`
		Entries     []struct {
			Name        string `json:"name"`
			ModifiedAt  string `json:"modified_at"`
			PreviewKind string `json:"preview_kind"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if page.CurrentPath != "/root" || page.ParentPath != "/" || !page.Truncated || len(page.Entries) != 2 ||
		page.Entries[0].Name != "adir" || page.Entries[1].Name != "zdir" || page.NextCursor == "" {
		t.Fatalf("page 1 = %+v", page)
	}
	w = envGet(t, h, "/environments/c1/files?path=/root&limit=2&cursor="+page.NextCursor)
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Entries) != 2 || page.Entries[0].Name != "a.txt" || page.Entries[0].PreviewKind != "text" ||
		page.Entries[0].ModifiedAt != "1970-01-01T00:00:07Z" || page.Entries[1].Name != "b.txt" {
		t.Fatalf("page 2 = %+v", page)
	}
	wantResp(t, envGet(t, h, "/environments/c1/files?cursor=@@"), http.StatusBadRequest, `"error":"invalid_path"`)
	wantResp(t, envGet(t, h, "/environments/c1/files?path=/proc"), http.StatusBadRequest, `"error":"invalid_path"`)
	wantResp(t, envGet(t, h, "/environments/c2/files"), http.StatusConflict, `"error":"container_not_running"`)
	wantResp(t, envGet(t, h, "/environments/m1/files"), http.StatusNotImplemented, `"error":"file_browser_unavailable"`)
	wantResp(t, envGet(t, h, "/environments/c3/files"), http.StatusForbidden, `"error":"forbidden"`)
	wantResp(t, envGet(t, h, "/environments/nope/files"), http.StatusNotFound, `"error":"container_not_found"`)
	wantResp(t, envGet(t, h, "/environments/c1/files?path=/"), http.StatusOK, `"parent_path":""`)
}

func TestEnvironmentsFileContent(t *testing.T) {
	fp, h := envFixture(t)
	w := envGet(t, h, "/environments/c1/files/content?path=/root/a.txt", "Range", "bytes=3-6")
	if w.Code != http.StatusPartialContent || w.Body.String() != "3456" || w.Header().Get("Content-Range") != "bytes 3-6/10" ||
		w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" ||
		w.Header().Get("Content-Disposition") != "inline; filename=a.txt" || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("range: %d %q %v", w.Code, w.Body.String(), w.Header())
	}
	w = envGet(t, h, "/environments/c1/files/content?path=/root/a.txt", "Range", "bytes=0-1,4-5")
	if w.Code != http.StatusRequestedRangeNotSatisfiable || w.Header().Get("Content-Range") != "bytes */10" || w.Header().Get("Accept-Ranges") != "bytes" {
		t.Fatalf("multi-range: %d %v", w.Code, w.Header())
	}
	w = envGet(t, h, "/environments/c1/files/content?path=/root/x.svg")
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Fatalf("svg: %d %v", w.Code, w.Header())
	}
	w = envGet(t, h, "/environments/c1/files/content?path=/root/gb.txt")
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "text/plain; charset=gb18030" {
		t.Fatalf("gb18030: %d %v", w.Code, w.Header())
	}
	wantResp(t, envGet(t, h, "/environments/c1/files/content?path=/root/pic.png"), http.StatusUnsupportedMediaType, `"error":"unsupported_preview_type"`)
	w = envGet(t, h, "/environments/c1/files/content?path=/root/pic.png&download=1")
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/octet-stream" ||
		w.Header().Get("Content-Disposition") != "attachment; filename=pic.png" {
		t.Fatalf("download: %d %v", w.Code, w.Header())
	}
	wantResp(t, envGet(t, h, "/environments/c1/files/content?path=/root/big.txt"), http.StatusRequestEntityTooLarge, `"error":"preview_too_large"`)
	wantResp(t, envGet(t, h, "/environments/c1/files/content?path=/root/huge.pdf"), http.StatusRequestEntityTooLarge, `"error":"preview_too_large"`)
	wantResp(t, envGet(t, h, "/environments/c1/files/content?path=/root/small.pdf"), http.StatusOK, "%PDF-1.7")
	wantResp(t, envGet(t, h, "/environments/c1/files/content?path=/root/missing"), http.StatusNotFound, `"error":"file_not_found"`)

	fp.changeAt = fp.opens + 1
	wantResp(t, envGet(t, h, "/environments/c1/files/content?path=/root/a.txt", "Range", "bytes=3-6"), http.StatusConflict, `"error":"file_changed"`)
}

func TestEnvironmentsFileContentOpenRangeCalls(t *testing.T) {
	fp, h := envFixture(t)
	largeText := bytes.Repeat([]byte("abcdefghij"), 500) // 5000 bytes
	fp.files["/root/log.txt"] = fakeFile{data: largeText, modTime: time.Unix(7, 0)}

	resetCalls := func() {
		fp.mu.Lock()
		fp.openCalls = nil
		fp.changeAt = 0
		fp.mu.Unlock()
	}
	getCalls := func() []openRangeCall {
		fp.mu.Lock()
		defer fp.mu.Unlock()
		return slices.Clone(fp.openCalls)
	}

	// 1. HEAD: single bounded sniff open, full Content-Length, empty body.
	resetCalls()
	w := envReq(t, h, http.MethodHead, "/environments/c1/files/content?path=/root/log.txt")
	if w.Code != http.StatusOK || w.Header().Get("Content-Length") != "5000" || w.Body.Len() != 0 {
		t.Fatalf("HEAD = %d len=%d hdr=%v", w.Code, w.Body.Len(), w.Header())
	}
	wantHead := []openRangeCall{{path: "/root/log.txt", offset: 0, length: filesdomain.SniffBytes}}
	if got := getCalls(); !slices.Equal(got, wantHead) {
		t.Fatalf("HEAD openCalls = %+v, want %+v", got, wantHead)
	}

	// 2. Full GET (no Range): single unbounded open (0, -1).
	resetCalls()
	w = envGet(t, h, "/environments/c1/files/content?path=/root/log.txt")
	if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), largeText) {
		t.Fatalf("full GET = %d len=%d", w.Code, w.Body.Len())
	}
	wantFull := []openRangeCall{{path: "/root/log.txt", offset: 0, length: -1}}
	if got := getCalls(); !slices.Equal(got, wantFull) {
		t.Fatalf("full GET openCalls = %+v, want %+v", got, wantFull)
	}

	// 3. Bounded bytes=0-N (N+1 < sniffBytes): single open (0, sniffBytes).
	resetCalls()
	w = envGet(t, h, "/environments/c1/files/content?path=/root/log.txt", "Range", "bytes=0-19")
	if w.Code != http.StatusPartialContent || !bytes.Equal(w.Body.Bytes(), largeText[:20]) || w.Header().Get("Content-Range") != "bytes 0-19/5000" {
		t.Fatalf("bytes=0-19 = %d len=%d hdr=%v", w.Code, w.Body.Len(), w.Header())
	}
	wantSmall0 := []openRangeCall{{path: "/root/log.txt", offset: 0, length: filesdomain.SniffBytes}}
	if got := getCalls(); !slices.Equal(got, wantSmall0) {
		t.Fatalf("bytes=0-19 openCalls = %+v, want %+v", got, wantSmall0)
	}

	// 4. Bounded bytes=0-N (N+1 > sniffBytes): single open (0, N+1).
	resetCalls()
	w = envGet(t, h, "/environments/c1/files/content?path=/root/log.txt", "Range", "bytes=0-2047")
	if w.Code != http.StatusPartialContent || !bytes.Equal(w.Body.Bytes(), largeText[:2048]) || w.Header().Get("Content-Range") != "bytes 0-2047/5000" {
		t.Fatalf("bytes=0-2047 = %d len=%d", w.Code, w.Body.Len())
	}
	wantBig0 := []openRangeCall{{path: "/root/log.txt", offset: 0, length: 2048}}
	if got := getCalls(); !slices.Equal(got, wantBig0) {
		t.Fatalf("bytes=0-2047 openCalls = %+v, want %+v", got, wantBig0)
	}

	// 5. Open-ended bytes=0-: single unbounded open (0, -1).
	resetCalls()
	w = envGet(t, h, "/environments/c1/files/content?path=/root/log.txt", "Range", "bytes=0-")
	if w.Code != http.StatusPartialContent || !bytes.Equal(w.Body.Bytes(), largeText) {
		t.Fatalf("bytes=0- = %d len=%d", w.Code, w.Body.Len())
	}
	wantOpen0 := []openRangeCall{{path: "/root/log.txt", offset: 0, length: -1}}
	if got := getCalls(); !slices.Equal(got, wantOpen0) {
		t.Fatalf("bytes=0- openCalls = %+v, want %+v", got, wantOpen0)
	}

	// 6. Non-zero offset bytes=M-N: sniff (0, sniffBytes) then direct offset open (M, N-M+1).
	resetCalls()
	w = envGet(t, h, "/environments/c1/files/content?path=/root/log.txt", "Range", "bytes=2000-2999")
	if w.Code != http.StatusPartialContent || !bytes.Equal(w.Body.Bytes(), largeText[2000:3000]) || w.Header().Get("Content-Range") != "bytes 2000-2999/5000" {
		t.Fatalf("bytes=2000-2999 = %d len=%d hdr=%v", w.Code, w.Body.Len(), w.Header())
	}
	wantNonZero := []openRangeCall{
		{path: "/root/log.txt", offset: 0, length: filesdomain.SniffBytes},
		{path: "/root/log.txt", offset: 2000, length: 1000},
	}
	if got := getCalls(); !slices.Equal(got, wantNonZero) {
		t.Fatalf("bytes=2000-2999 openCalls = %+v, want %+v", got, wantNonZero)
	}

	// 7. File changed between sniff and non-zero offset open returns 409 file_changed.
	resetCalls()
	fp.mu.Lock()
	fp.changeAt = fp.opens + 1
	fp.mu.Unlock()
	wantResp(t, envGet(t, h, "/environments/c1/files/content?path=/root/log.txt", "Range", "bytes=2000-2999"), http.StatusConflict, `"error":"file_changed"`)
}

func envUpload(t *testing.T, h http.Handler, id, name, content string) *httptest.ResponseRecorder {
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
	r := httptest.NewRequest(http.MethodPost, "/environments/"+id+"/files", &body)
	r = r.WithContext(identity.WithPrincipal(r.Context(), kernel.Principal{Owner: me}))
	r.Header.Set("Content-Type", mw.FormDataContentType())
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestEnvironmentsUpload(t *testing.T) {
	fp, h := envFixture(t)
	w := envUpload(t, h, "c1", "a.txt", "hi")
	wantResp(t, w, http.StatusOK, `"path":"/root/a.txt"`)
	if fp.uploads["a.txt"] != "hi" || !strings.Contains(w.Body.String(), `"message":"File uploaded to /root/a.txt"`) {
		t.Fatalf("uploads %v, body %s", fp.uploads, w.Body.String())
	}
	wantResp(t, envUpload(t, h, "c1", "big.txt", strings.Repeat("x", 4096)), http.StatusRequestEntityTooLarge, `"error":"file_too_large"`)
	wantResp(t, envUpload(t, h, "c2", "a.txt", "hi"), http.StatusConflict, `"error":"container_not_running"`)
	wantResp(t, envUpload(t, h, "m1", "a.txt", "hi"), http.StatusNotImplemented, `"error":"not_configured"`)
	wantResp(t, envUpload(t, h, "c3", "a.txt", "hi"), http.StatusForbidden, `"error":"forbidden"`)
	wantResp(t, envUpload(t, h, "nope", "a.txt", "hi"), http.StatusNotFound, `"error":"invalid_container"`)

	// Backend 5xx failures use the unified error envelope and never leak err.Error().
	fp.failErr = errors.New("secret daemon panic")
	for _, w := range []*httptest.ResponseRecorder{
		envGet(t, h, "/environments"),
		envGet(t, h, "/environments/c1"),
		envGet(t, h, "/environments/c1/files"),
		envUpload(t, h, "c1", "a.txt", "hi"),
	} {
		if w.Code != http.StatusInternalServerError || strings.Contains(w.Body.String(), "secret daemon panic") {
			t.Fatalf("5xx leaked detail: %d %s", w.Code, w.Body.String())
		}
		var e struct{ Error, Message string }
		if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil || e.Error == "" || e.Message == "" {
			t.Fatalf("non-uniform 5xx body: %s", w.Body.String())
		}
	}
}
