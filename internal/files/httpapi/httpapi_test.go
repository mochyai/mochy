package httpapi_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/blob/localfs"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdata "github.com/mochyai/mochy/internal/files/data"
	fileshttp "github.com/mochyai/mochy/internal/files/httpapi"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	storepkg "github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

type discardReclaims struct{}

func (discardReclaims) EnqueueTx(context.Context, storepkg.Tx, workapp.EnqueueReq) (workdomain.ItemID, bool, error) {
	return "", true, nil
}

// hookBlobs wraps a localfs store so a test can inject a deterministic
// callback on Open or Put, count Get/Stat operations, or simulate direct
// object-store presigned URLs.
type hookBlobs struct {
	*localfs.Store
	mu           sync.Mutex
	onOpen       func()
	onPut        func()
	getCount     int
	statCount    int
	getOpts      []blob.GetOpts
	publicDirect bool
	directOrigin string
	lastSignOpts []blob.SignOpts
}

func (h *hookBlobs) Capabilities() blob.Caps {
	if h.publicDirect {
		return blob.Caps{PublicURLReachable: true}
	}
	return h.Store.Capabilities()
}

func (h *hookBlobs) SignedURL(ctx context.Context, key string, opts blob.SignOpts) (blob.Signed, error) {
	sg, err := h.Store.SignedURL(ctx, key, opts)
	if err != nil {
		return blob.Signed{}, err
	}
	h.mu.Lock()
	h.lastSignOpts = append(h.lastSignOpts, opts)
	origin := h.directOrigin
	h.mu.Unlock()
	if origin != "" {
		sg.URL = origin + sg.URL
	}
	return sg, nil
}

func (h *hookBlobs) Stat(ctx context.Context, key string) (blob.Info, error) {
	h.mu.Lock()
	h.statCount++
	h.mu.Unlock()
	return h.Store.Stat(ctx, key)
}

func (h *hookBlobs) Get(ctx context.Context, key string, opts blob.GetOpts) (io.ReadCloser, blob.Info, error) {
	h.mu.Lock()
	h.getCount++
	h.getOpts = append(h.getOpts, opts)
	fn := h.onOpen
	h.onOpen = nil
	h.mu.Unlock()
	if fn != nil {
		fn()
	}
	return h.Store.Get(ctx, key, opts)
}

func (h *hookBlobs) resetCounts() {
	h.mu.Lock()
	h.getCount = 0
	h.statCount = 0
	h.getOpts = nil
	h.mu.Unlock()
}

func (h *hookBlobs) recordedGets() []blob.GetOpts {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.getOpts)
}

func (h *hookBlobs) counts() (gets, stats int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.getCount, h.statCount
}

func (h *hookBlobs) Put(ctx context.Context, key string, r io.Reader, opts blob.PutOpts) (blob.Info, error) {
	h.mu.Lock()
	fn := h.onPut
	h.onPut = nil
	h.mu.Unlock()
	if fn != nil {
		fn()
	}
	return h.Store.Put(ctx, key, r, opts)
}

type fixture struct {
	t      *testing.T
	db     storepkg.DB
	blobs  *hookBlobs
	clock  *logicalclock.Clock
	keys   *filesapp.Keys
	space  *filesapp.Space
	cfg    filesapp.Config
	bind   filesapp.Binder
	secret []byte
	h      http.Handler
	signed http.Handler
	blobH  http.Handler
}

func newFixture(t *testing.T, db storepkg.DB, httpLimit, storageLimit int64) *fixture {
	t.Helper()
	lfs, err := localfs.New(localfs.Config{Root: t.TempDir(), BaseURL: "/api/blob"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lfs.Close() })
	hb := &hookBlobs{Store: lfs}
	clk := logicalclock.New(time.Now().UTC().Truncate(time.Second))
	cfg, err := filesapp.DeploymentConfig(storageLimit, 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	bind := filesapp.Binder{Rows: filesdata.Bind, Work: discardReclaims{}}
	secret := []byte("test-files-put-grant-key")
	keys := filesapp.NewKeys(db, bind, hb, false, clk, cfg)
	space := filesapp.NewSpace(db, bind, hb, clk, cfg, secret, 10*time.Minute)
	hcfg := fileshttp.Config{
		Keys:        keys,
		Space:       space,
		UploadLimit: httpLimit,
		Clock:       clk,
		Log:         slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	mux := http.NewServeMux()
	fileshttp.Register(mux, hcfg)
	return &fixture{
		t:      t,
		db:     db,
		blobs:  hb,
		clock:  clk,
		keys:   keys,
		space:  space,
		cfg:    cfg,
		bind:   bind,
		secret: secret,
		h:      mux,
		signed: fileshttp.SignedHandler(hcfg),
		blobH:  lfs.Handler(),
	}
}

func (f *fixture) do(owner kernel.OwnerID, method, target string, body io.Reader, contentType string) *httptest.ResponseRecorder {
	f.t.Helper()
	req := httptest.NewRequest(method, target, body)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if owner != "" {
		req = req.WithContext(identity.WithPrincipal(req.Context(), kernel.Principal{Owner: owner}))
	}
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, req)
	return rec
}

func (f *fixture) doJSON(owner kernel.OwnerID, method, target string, payload any) *httptest.ResponseRecorder {
	f.t.Helper()
	var buf bytes.Buffer
	if payload != nil {
		if err := json.NewEncoder(&buf).Encode(payload); err != nil {
			f.t.Fatal(err)
		}
	}
	return f.do(owner, method, target, &buf, "application/json")
}

func (f *fixture) doMultipart(owner kernel.OwnerID, target, dir, filename, partType string, data []byte) *httptest.ResponseRecorder {
	f.t.Helper()
	var fields map[string]string
	if dir != "" {
		fields = map[string]string{"path": dir}
	}
	return f.doMultipartFields(owner, target, fields, filename, partType, data)
}

func (f *fixture) doMultipartFields(owner kernel.OwnerID, target string, fields map[string]string, filename, partType string, data []byte) *httptest.ResponseRecorder {
	f.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			f.t.Fatal(err)
		}
	}
	hdr := make(textproto.MIMEHeader)
	hdr.Set("Content-Disposition", `form-data; name="file"; filename="`+filename+`"`)
	if partType != "" {
		hdr.Set("Content-Type", partType)
	}
	fw, err := mw.CreatePart(hdr)
	if err != nil {
		f.t.Fatal(err)
	}
	if _, err := fw.Write(data); err != nil {
		f.t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		f.t.Fatal(err)
	}
	return f.do(owner, http.MethodPost, target, &buf, mw.FormDataContentType())
}

func decodeJSON[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("status=%d body=%q: %v", rec.Code, rec.Body.String(), err)
	}
	return out
}

func encodeKeyID(key string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(key))
}

func TestUnauthenticatedRequestsRejected(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []storepkg.Migrations{filesdata.Migrations()}, func(t *testing.T, db storepkg.DB) {
		f := newFixture(t, db, 1<<20, 1<<20)
		id := encodeKeyID("u/u1/a.txt")
		routes := []struct{ method, path string }{
			{http.MethodPost, "/files/presign-upload"},
			{http.MethodPost, "/files/upload"},
			{http.MethodGet, "/files/download-url?s3_key=u/u1/a.txt"},
			{http.MethodGet, "/cloud-space/files"},
			{http.MethodPost, "/cloud-space/files"},
			{http.MethodGet, "/cloud-space/files/" + id},
			{http.MethodDelete, "/cloud-space/files/" + id},
			{http.MethodGet, "/cloud-space/files/" + id + "/download-url"},
			{http.MethodGet, "/cloud-space/files/" + id + "/download"},
			{http.MethodGet, "/cloud-space/files/" + id + "/content"},
			{http.MethodPost, "/cloud-space/upload-plan"},
			{http.MethodPost, "/cloud-space/folders"},
			{http.MethodDelete, "/cloud-space/folders/" + id},
		}
		for _, tc := range routes {
			rec := f.do("", tc.method, tc.path, nil, "")
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("%s %s without principal = %d, want 401", tc.method, tc.path, rec.Code)
			}
		}
	})
}

func TestSelectiveMountingWhenServicesNil(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []storepkg.Migrations{filesdata.Migrations()}, func(t *testing.T, db storepkg.DB) {
		f := newFixture(t, db, 1<<20, 1<<20)

		// Keys-only handler serves attachment routes and leaves cloud-space 404.
		keysOnly := http.NewServeMux()
		fileshttp.Register(keysOnly, fileshttp.Config{Keys: f.keys, Clock: f.clock})
		req := httptest.NewRequest(http.MethodGet, "/cloud-space/files", nil)
		req = req.WithContext(identity.WithPrincipal(req.Context(), kernel.Principal{Owner: "u1"}))
		rec := httptest.NewRecorder()
		keysOnly.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("keys-only cloud-space GET = %d, want 404", rec.Code)
		}

		// SignedHandler with nil Space returns nil so /api/signed/ is not mounted.
		if got := fileshttp.SignedHandler(fileshttp.Config{}); got != nil {
			t.Fatalf("nil-space SignedHandler = %T, want nil", got)
		}
	})
}

func TestInternalErrorsDoNotLeakDetails(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []storepkg.Migrations{filesdata.Migrations()}, func(t *testing.T, db storepkg.DB) {
		f := newFixture(t, db, 1<<20, 1<<20)
		// Close the store so subsequent operations fail with an internal DB error.
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		id := encodeKeyID("u/u1/a.txt")
		cases := []struct {
			name string
			rec  *httptest.ResponseRecorder
		}{
			{"list", f.do("u1", http.MethodGet, "/cloud-space/files", nil, "")},
			{"get file", f.do("u1", http.MethodGet, "/cloud-space/files/"+id, nil, "")},
			{"upload space", f.doMultipart("u1", "/cloud-space/files", "", "a.txt", "text/plain", []byte("hi"))},
			{"delete file", f.do("u1", http.MethodDelete, "/cloud-space/files/"+id, nil, "")},
			{"space download url", f.do("u1", http.MethodGet, "/cloud-space/files/"+id+"/download-url", nil, "")},
			{"space download", f.do("u1", http.MethodGet, "/cloud-space/files/"+id+"/download", nil, "")},
			{"content", f.do("u1", http.MethodGet, "/cloud-space/files/"+id+"/content", nil, "")},
			{"upload plan", f.doJSON("u1", http.MethodPost, "/cloud-space/upload-plan", map[string]any{"files": []map[string]any{{"rel": "a.txt", "size": 1}}})},
			{"presign", f.doJSON("u1", http.MethodPost, "/files/presign-upload", map[string]any{"filename": "a.txt"})},
			{"upload attachment", f.doMultipart("u1", "/files/upload", "", "a.txt", "text/plain", []byte("hi"))},
			{"download url", f.do("u1", http.MethodGet, "/files/download-url?s3_key=u/u1/a.txt", nil, "")},
		}
		for _, tc := range cases {
			if tc.rec.Code != http.StatusInternalServerError {
				t.Errorf("%s: status = %d %s, want 500", tc.name, tc.rec.Code, tc.rec.Body.String())
				continue
			}
			body := decodeJSON[map[string]string](t, tc.rec)
			if body["error"] == "" || body["message"] == "" {
				t.Errorf("%s: non-uniform error envelope %v", tc.name, body)
			}
			if strings.Contains(strings.ToLower(body["message"]), "closed") || strings.Contains(strings.ToLower(body["message"]), "sql") {
				t.Errorf("%s: 500 leaked internal error: %q", tc.name, body["message"])
			}
		}
	})
}
