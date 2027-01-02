package httpapi_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/blob/localfs"
	"github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/environment/httpapi"
	"github.com/mochyai/mochy/internal/execenv"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdata "github.com/mochyai/mochy/internal/files/data"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/sqlite"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

type noopReclaims struct{}

func (noopReclaims) EnqueueTx(context.Context, store.Tx, workapp.EnqueueReq) (workdomain.ItemID, bool, error) {
	return "", true, nil
}

func saveSpaceFixture(t *testing.T, uploadLimit int64) (*fakeSandboxProvider, *filesapp.Space, http.Handler) {
	t.Helper()
	ctx := t.Context()
	db, err := sqlite.Open(ctx, "sqlite:"+t.TempDir(), []store.Migrations{filesdata.Migrations()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	lfs, err := localfs.New(localfs.Config{Root: t.TempDir(), BaseURL: "/api/blob"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lfs.Close() })

	clk := logicalclock.New(time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC))
	maxSize := max(uploadLimit, 4096)
	lim, err := filesdomain.NewLimits(map[filesdomain.Use]int64{
		filesdomain.UseAttachment: maxSize,
		filesdomain.UseEntry:      maxSize,
	}, 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	grants, err := filesdomain.NewGrantTable(filesdomain.Grant{
		Prefix:     ".memory/",
		Consumer:   filesdomain.ConsumerMemory,
		UserAccess: filesdomain.ReadOnly,
	})
	if err != nil {
		t.Fatal(err)
	}
	fcfg, err := filesapp.NewConfig(lim, grants, filesapp.ReclaimPolicy{
		SignTTL:      10 * time.Minute,
		SignGetTTL:   15 * time.Minute,
		ReadDeadline: 10 * time.Minute,
		UploadGrace:  time.Minute,
		ReadGrace:    15 * time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	fbind := filesapp.Binder{Rows: filesdata.Bind, Work: noopReclaims{}}
	space := filesapp.NewSpace(db, fbind, lfs, clk, fcfg, []byte("test-key-32-bytes-0123456789abcd"), 10*time.Minute)

	const prov = "docker"
	mod := time.Unix(7, 0).UTC()
	fp := &fakeSandboxProvider{
		worlds: map[string]execenv.Description{
			"c1": {Ref: execenv.Ref{Provider: prov, Handle: "c1"}, Owner: me, Label: "t-1", State: "running", WorkDir: "/workspace"},
			"c2": {Ref: execenv.Ref{Provider: prov, Handle: "c2"}, Owner: me, State: "exited"},
			"c3": {Ref: execenv.Ref{Provider: prov, Handle: "c3"}, Owner: other, State: "running"},
		},
		files: map[string]fakeFile{
			"/workspace/report.md": {data: []byte("# Report\nhello world"), modTime: mod},
			"/workspace/empty.txt": {data: nil, modTime: mod},
			"/workspace/huge.bin":  {data: []byte("head"), size: uploadLimit + 1, modTime: mod},
		},
		uploads: map[string]string{},
	}
	_, repos := newRepos()
	sb := app.NewSandboxes(app.SandboxPlan{Provider: prov, Auth: true}, app.Worlds{prov: fp.driver()}, repos)
	envs := app.NewUserEnvironments(sb, fakeMachineStatus{})

	mux := http.NewServeMux()
	httpapi.Register(mux, httpapi.UseCases{
		Environments: envs,
		Space:        space,
		UploadLimit:  uploadLimit,
		Log:          slog.New(slog.DiscardHandler),
	})
	return fp, space, mux
}

func envPostJSON(t *testing.T, h http.Handler, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r = r.WithContext(identity.WithPrincipal(r.Context(), kernel.Principal{Owner: me}))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestEnvironmentsSaveFileToSpace(t *testing.T) {
	_, space, h := saveSpaceFixture(t, 1024)

	// 1. Save with conflict=rename creates Downloads/report.md with full fileOut shape.
	w := envPostJSON(t, h, "/environments/c1/files/save-to-space",
		`{"path":"/workspace/report.md","dest_dir":"Downloads","filename":"report.md","conflict":"rename"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("save-to-space = %d %s", w.Code, w.Body.String())
	}
	var out1 struct {
		ID          string `json:"id"`
		FileID      string `json:"file_id"`
		EntryToken  string `json:"entry_token"`
		Version     int64  `json:"version"`
		Name        string `json:"name"`
		Path        string `json:"path"`
		IsDir       bool   `json:"is_dir"`
		Size        int64  `json:"size"`
		ContentType string `json:"content_type"`
		CreatedAt   string `json:"created_at"`
		PreviewKind string `json:"preview_kind"`
		Previewable bool   `json:"previewable"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out1); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	wantID := base64.RawURLEncoding.EncodeToString([]byte(filesdomain.OwnerPrefix(me) + "Downloads/report.md"))
	if out1.ID != wantID || out1.FileID == "" || out1.EntryToken == "" || out1.Version != 1 ||
		out1.Name != "report.md" || out1.Path != "Downloads/report.md" || out1.IsDir ||
		out1.Size != int64(len("# Report\nhello world")) || out1.PreviewKind != "markdown" ||
		!out1.Previewable || out1.CreatedAt == "" || !strings.HasPrefix(out1.ContentType, "text/markdown") {
		t.Fatalf("unexpected saved output: %+v", out1)
	}

	// Verify exact bytes in Cloud Space.
	p1, err := filesdomain.ParsePath(out1.Path)
	if err != nil {
		t.Fatal(err)
	}
	_, rc, err := space.Read(t.Context(), me, p1, 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	gotBytes, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil || string(gotBytes) != "# Report\nhello world" {
		t.Fatalf("stored bytes = %q, err=%v", gotBytes, err)
	}

	// 2. Second save with conflict=rename picks Downloads/report (1).md.
	w2 := envPostJSON(t, h, "/environments/c1/files/save-to-space",
		`{"path":"/workspace/report.md","dest_dir":"Downloads","conflict":"rename"}`)
	if w2.Code != http.StatusCreated || !strings.Contains(w2.Body.String(), `"path":"Downloads/report (1).md"`) {
		t.Fatalf("rename collision = %d %s", w2.Code, w2.Body.String())
	}

	// 3. Overwrite (no conflict) preserves FileID and bumps Version.
	w3 := envPostJSON(t, h, "/environments/c1/files/save-to-space",
		`{"path":"/workspace/report.md","dest_dir":"Downloads"}`)
	if w3.Code != http.StatusCreated {
		t.Fatalf("overwrite = %d %s", w3.Code, w3.Body.String())
	}
	var out3 struct {
		FileID  string `json:"file_id"`
		Version int64  `json:"version"`
	}
	if err := json.Unmarshal(w3.Body.Bytes(), &out3); err != nil {
		t.Fatal(err)
	}
	if out3.FileID != out1.FileID || out3.Version != out1.Version+1 {
		t.Fatalf("overwrite = %+v, want file_id=%s version=%d", out3, out1.FileID, out1.Version+1)
	}

	// 4. Empty 0-byte file succeeds cleanly.
	wEmpty := envPostJSON(t, h, "/environments/c1/files/save-to-space",
		`{"path":"/workspace/empty.txt","dest_dir":"Downloads","conflict":"rename"}`)
	if wEmpty.Code != http.StatusCreated || !strings.Contains(wEmpty.Body.String(), `"size":0`) {
		t.Fatalf("empty save = %d %s", wEmpty.Code, wEmpty.Body.String())
	}

	// 5. Upfront size limit rejection returns 413 file_too_large.
	wantResp(t, envPostJSON(t, h, "/environments/c1/files/save-to-space",
		`{"path":"/workspace/huge.bin","dest_dir":"Downloads","conflict":"rename"}`),
		http.StatusRequestEntityTooLarge, `"error":"file_too_large"`)

	// 6. Protected prefix returns 403 protected_prefix.
	wantResp(t, envPostJSON(t, h, "/environments/c1/files/save-to-space",
		`{"path":"/workspace/report.md","dest_dir":".memory","conflict":"rename"}`),
		http.StatusForbidden, `"error":"protected_prefix"`)

	// 7. Validation, auth, and env state errors.
	wantResp(t, envPostJSON(t, h, "/environments/c1/files/save-to-space", `{}`), http.StatusBadRequest, `"error":"invalid_path"`)
	wantResp(t, envPostJSON(t, h, "/environments/c1/files/save-to-space", `{"path":"/workspace/report.md","conflict":"invalid"}`), http.StatusBadRequest, `"error":"invalid_input"`)
	wantResp(t, envPostJSON(t, h, "/environments/c1/files/save-to-space", `{"path":"/workspace/report.md","filename":"a/b.md"}`), http.StatusBadRequest, `"error":"invalid_path"`)
	wantResp(t, envPostJSON(t, h, "/environments/c1/files/save-to-space", `{"path":"/workspace/missing.txt"}`), http.StatusNotFound, `"error":"file_not_found"`)
	wantResp(t, envPostJSON(t, h, "/environments/c2/files/save-to-space", `{"path":"/workspace/report.md"}`), http.StatusConflict, `"error":"container_not_running"`)
	wantResp(t, envPostJSON(t, h, "/environments/c3/files/save-to-space", `{"path":"/workspace/report.md"}`), http.StatusForbidden, `"error":"forbidden"`)
	wantResp(t, envPostJSON(t, h, "/environments/nope/files/save-to-space", `{"path":"/workspace/report.md"}`), http.StatusNotFound, `"error":"container_not_found"`)

	// 8. Without Space wired, route is not mounted.
	_, noSpaceH := envFixture(t)
	wUnmounted := envPostJSON(t, noSpaceH, "/environments/c1/files/save-to-space", `{"path":"/root/a.txt"}`)
	if wUnmounted.Code != http.StatusNotFound {
		t.Fatalf("without Space status = %d, want 404", wUnmounted.Code)
	}
}

func TestEnvironmentsSaveFileToSpaceEdgeCases(t *testing.T) {
	fp, space, h := saveSpaceFixture(t, 1024)
	fp.files["/workspace/truncated.txt"] = fakeFile{data: []byte("abc"), size: 10, modTime: time.Unix(7, 0).UTC()}
	fp.files["/workspace/conflict.txt"] = fakeFile{data: []byte("abc"), size: 3, readErr: execenv.ErrVersionConflict, modTime: time.Unix(7, 0).UTC()}
	fp.files["/workspace/trailing.txt "] = fakeFile{data: []byte("spaced"), modTime: time.Unix(7, 0).UTC()}
	fp.files["/workspace/open-conflict.txt"] = fakeFile{data: []byte("x"), openErr: execenv.ErrVersionConflict, modTime: time.Unix(7, 0).UTC()}

	// Truncated stream (size != bf.Entry.Size) returns 409 file_changed without publishing.
	wantResp(t, envPostJSON(t, h, "/environments/c1/files/save-to-space",
		`{"path":"/workspace/truncated.txt","dest_dir":"Downloads"}`),
		http.StatusConflict, `"error":"file_changed"`)
	if p, err := filesdomain.ParsePath("Downloads/truncated.txt"); err == nil {
		if _, serr := space.Stat(t.Context(), me, p); serr == nil {
			t.Fatal("truncated file unexpectedly published")
		}
	}

	// Open-time and mid-stream execenv.ErrVersionConflict both return 409 file_changed.
	wantResp(t, envPostJSON(t, h, "/environments/c1/files/save-to-space",
		`{"path":"/workspace/open-conflict.txt","dest_dir":"Downloads"}`),
		http.StatusConflict, `"error":"file_changed"`)
	wantResp(t, envPostJSON(t, h, "/environments/c1/files/save-to-space",
		`{"path":"/workspace/conflict.txt","dest_dir":"Downloads"}`),
		http.StatusConflict, `"error":"file_changed"`)

	// Invalid explicit content_type returns 400 invalid_input.
	wantResp(t, envPostJSON(t, h, "/environments/c1/files/save-to-space",
		`{"path":"/workspace/report.md","dest_dir":"Downloads","content_type":"not valid;;;"}`),
		http.StatusBadRequest, `"error":"invalid_input"`)

	// Trailing-space path is preserved verbatim when opening from the environment.
	wSpace := envPostJSON(t, h, "/environments/c1/files/save-to-space",
		`{"path":"/workspace/trailing.txt ","dest_dir":"Downloads","filename":"trailing.txt"}`)
	if wSpace.Code != http.StatusCreated || !strings.Contains(wSpace.Body.String(), `"size":6`) {
		t.Fatalf("trailing-space path = %d %s", wSpace.Code, wSpace.Body.String())
	}

	// fileContent also maps execenv.ErrVersionConflict to 409 file_changed.
	wantResp(t, envGet(t, h, "/environments/c1/files/content?path=/workspace/open-conflict.txt"),
		http.StatusConflict, `"error":"file_changed"`)
}
