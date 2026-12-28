package wiretest

import (
	"bufio"
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/blob/localfs"
	"github.com/mochyai/mochy/internal/host/app"
	"github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/host/wire"
	"github.com/mochyai/mochy/internal/identity"
	identitydomain "github.com/mochyai/mochy/internal/identity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	memorydomain "github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/push/relay"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

var pathParameter = regexp.MustCompile(`\{[^}]+\}`)

func samplePath(pattern string) (method, path string) {
	method, path, ok := strings.Cut(pattern, " ")
	if !ok {
		method, path = http.MethodGet, pattern
	}
	path = strings.ReplaceAll(path, "{$}", "")
	return method, pathParameter.ReplaceAllString(path, "unknown")
}

// Once a streaming handler has flushed a frame, the caller disconnects.
type disconnectWriter struct {
	*httptest.ResponseRecorder
	cancel context.CancelFunc
}

func (w disconnectWriter) Flush() { w.ResponseRecorder.Flush(); w.cancel() }

func TestNativeRoutesAllServed(t *testing.T) {
	t.Parallel()
	rt := assembleInteractiveAdmin(t, sqliteDB(t))
	for _, pattern := range nativeRoutes(t) {
		t.Run(pattern, func(t *testing.T) {
			method, path := samplePath(pattern)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			req := httptest.NewRequestWithContext(ctx, method, "/api"+path, strings.NewReader("{}"))
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			rt.Handler().ServeHTTP(disconnectWriter{rec, cancel}, req)
			fallback := rec.Code == http.StatusNotFound && strings.TrimSpace(rec.Body.String()) == `{"code":"NOT_FOUND","error":"not found"}`
			if fallback {
				t.Fatalf("%s reached JSON 404 route fallback", pattern)
			}
		})
	}
}

func nativeRouteBases(relPath string) []string {
	switch filepath.ToSlash(relPath) {
	case "model/httpapi/channels.go":
		return []string{"/channels", "/admin/channels"}
	case "model/httpapi/catalog.go":
		return []string{"/catalog", "/admin/catalog"}
	}
	return nil
}

func evalRouteExpr(expr ast.Expr, bases []string) (patterns []string, skip bool, err error) {
	switch e := expr.(type) {
	case *ast.BasicLit:
		if e.Kind != gotoken.STRING {
			return nil, false, nil
		}
		s, err := strconv.Unquote(e.Value)
		if err != nil {
			return nil, false, err
		}
		return []string{s}, false, nil
	case *ast.Ident:
		switch e.Name {
		case "PutPath":
			return nil, true, nil
		case "base":
			if len(bases) > 0 {
				return bases, false, nil
			}
		}
		return nil, false, os.ErrInvalid
	case *ast.SelectorExpr:
		if id, ok := e.X.(*ast.Ident); ok && id.Name == "proto" {
			return nil, true, nil
		}
		return nil, false, os.ErrInvalid
	case *ast.BinaryExpr:
		if e.Op != gotoken.ADD {
			return nil, false, os.ErrInvalid
		}
		xs, skipX, err := evalRouteExpr(e.X, bases)
		if err != nil || skipX {
			return nil, skipX, err
		}
		ys, skipY, err := evalRouteExpr(e.Y, bases)
		if err != nil || skipY {
			return nil, skipY, err
		}
		out := make([]string, 0, len(xs)*len(ys))
		for _, x := range xs {
			for _, y := range ys {
				out = append(out, x+y)
			}
		}
		return out, false, nil
	default:
		return nil, false, os.ErrInvalid
	}
}

// wiredRouteDirs returns the internal/<ctx>/{httpapi,sse,wsterm} directories
// imported by internal/host/wire (excluding internal/host itself), so wiretest
// verifies the exact HTTP surface assembled by host/wire.
func wiredRouteDirs(t *testing.T) []string {
	t.Helper()
	const modInternal = "github.com/mochyai/mochy/internal/"
	entries, err := os.ReadDir(filepath.Join("..", "wire"))
	if err != nil {
		t.Fatal(err)
	}
	fset := gotoken.NewFileSet()
	var dirs []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join("..", "wire", e.Name()), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			pkg, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			rel, ok := strings.CutPrefix(pkg, modInternal)
			if !ok {
				continue
			}
			parts := strings.Split(rel, "/")
			if len(parts) != 2 || parts[0] == "host" {
				continue
			}
			if parts[1] == "httpapi" || parts[1] == "sse" || parts[1] == "wsterm" {
				dirs = append(dirs, rel)
			}
		}
	}
	slices.Sort(dirs)
	dirs = slices.Compact(dirs)
	if len(dirs) == 0 {
		t.Fatal("discovered no wired route packages in internal/host/wire")
	}
	return dirs
}

// nativeRoutes discovers every authenticated native HTTP/SSE/WebSocket route
// registered across the internal/*/{httpapi,sse,wsterm} packages wired by
// internal/host/wire (excluding internal/host, daemon pairing routes, and
// unauthenticated HMAC signed upload routes).
func nativeRoutes(t *testing.T) []string {
	t.Helper()
	fset := gotoken.NewFileSet()
	var got []string
	for _, dir := range wiredRouteDirs(t) {
		entries, err := os.ReadDir(filepath.Join("..", "..", filepath.FromSlash(dir)))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
				continue
			}
			rel := dir + "/" + e.Name()
			path := filepath.Join("..", "..", filepath.FromSlash(rel))
			f, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			bases := nativeRouteBases(rel)
			ast.Inspect(f, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok || len(call.Args) == 0 {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "HandleFunc" && sel.Sel.Name != "Handle" {
					return true
				}
				pats, skip, err := evalRouteExpr(call.Args[0], bases)
				if err != nil {
					t.Fatalf("%s: unrecognized route pattern expression %T", rel, call.Args[0])
				}
				if skip {
					return true
				}
				for _, pat := range pats {
					if strings.Contains(pat, " /api/signed/") {
						continue
					}
					switch pat {
					case "GET /admin/channels/presets",
						"PUT /admin/channels/{id}/binding",
						"GET /admin/channels/official",
						"POST /admin/channels/reorder",
						"POST /admin/channels/reset",
						"POST /admin/catalog/reorder",
						"POST /admin/catalog/reset":
						continue
					}
					got = append(got, pat)
				}
				return true
			})
		}
	}
	slices.Sort(got)
	got = slices.Compact(got)
	if len(got) < 100 {
		t.Fatalf("discovered only %d native routes, expected >= 100", len(got))
	}
	return got
}

func TestEveryRouteNeedsAuth(t *testing.T) {
	t.Parallel()
	rt := assemble(t, sqliteDB(t))
	var patterns []string
	for _, p := range nativeRoutes(t) {
		m, path := samplePath(p)
		patterns = append(patterns, m+" /api"+path)
	}
	slices.Sort(patterns)
	patterns = slices.Compact(patterns)
	for _, pattern := range patterns {
		t.Run(pattern, func(t *testing.T) {
			method, path := samplePath(pattern)
			for _, credential := range []string{"absent", "wrong bearer", "query token"} {
				t.Run(credential, func(t *testing.T) {
					target := path
					if credential == "query token" {
						target += "?launch_token=" + token + "&token=" + token
					}
					// A stream that wrongly opens ends at its first frame, so a
					// route that lets this request in fails the status check
					// instead of holding the test.
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					req := httptest.NewRequestWithContext(ctx, method, target, strings.NewReader("{}"))
					if credential == "wrong bearer" {
						req.Header.Set("Authorization", "Bearer wrong")
					}
					rec := httptest.NewRecorder()
					rt.Handler().ServeHTTP(disconnectWriter{rec, cancel}, req)
					if rec.Code != http.StatusUnauthorized {
						t.Fatalf("%s = %d %s", pattern, rec.Code, rec.Body.String())
					}
				})
			}
		})
	}
}

type interactiveIdentity struct{ bearerIdentity }

func (interactiveIdentity) Routes() http.Handler { return http.NewServeMux() }

func assembleInteractiveAdmin(t *testing.T, db store.DB) app.Runtime {
	t.Helper()
	blobs, err := localfs.New(localfs.Config{Root: t.TempDir(), BaseURL: app.BlobPath})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := blobs.Close(); err != nil {
			t.Error(err)
		}
	})
	raw := domain.RawConfig{Form: domain.FormSingle, DSN: "sqlite:unused", BlobDir: t.TempDir(),
		Listen: "127.0.0.1:0", RootKey: kernel.NewSecret("test-root"), Timings: domain.DefaultTimings()}
	cat := app.ProviderCatalog{
		Blob: map[domain.BlobKind]func(domain.RawConfig) (app.BlobProvider, error){
			domain.BlobLocalFS: func(domain.RawConfig) (app.BlobProvider, error) {
				return app.BlobProvider{Store: blobs, Handler: blobs.Handler()}, nil
			},
		},
		Identity: map[domain.IdentityKind]func(domain.RawConfig, identity.BuiltinDeps) (app.IdentityProvider, error){
			domain.IdentityLocal: func(domain.RawConfig, identity.BuiltinDeps) (app.IdentityProvider, error) {
				return app.IdentityProvider{
					Provider: interactiveIdentity{},
					Admins:   []identitydomain.SubjectRef{{Issuer: "test", Subject: "owner"}},
				}, nil
			},
		},
	}
	plan, err := domain.Plan(domain.BinaryServer, raw)
	if err != nil {
		t.Fatal(err)
	}
	mem := memorydomain.DefaultConfig()
	mem.Enabled = true
	rt, err := wire.New(cat, nil, nil, wire.Options{
		Memory:   mem,
		Machines: &wire.Machines{},
		Push:     &wire.PushConfig{Relay: &relay.ClientConfig{EndpointURL: "https://relay.example.com"}},
	}).
		Assemble(t.Context(), plan, db, func() app.Readiness { return app.Readiness{Ready: true, State: string(domain.StateServing)} })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := rt.Drain(ctx); err != nil {
			t.Error(err)
		}
		if err := rt.Close(); err != nil {
			t.Error(err)
		}
	})
	return rt
}

func doAPI(h http.Handler, method, path, tok, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestNativeRoutesBatch1To4(t *testing.T) {
	t.Parallel()
	rt := assembleInteractiveAdmin(t, sqliteDB(t))
	h := rt.Handler()

	// Core native GET/PUT/DELETE routes across Batches 1-4.
	for _, c := range []struct {
		method, path, tok, body string
		want                    int
		substr                  string
	}{
		{"GET", "/api/host-ui", token, "", http.StatusOK, `"available":false`},
		{"GET", "/api/experience/consent", token, "", http.StatusOK, `"enabled":`},
		{"PUT", "/api/experience/consent", token, `{"enabled":true}`, http.StatusOK, `"enabled":true`},
		{"GET", "/api/memory/settings", token, "", http.StatusOK, `"enabled":`},
		{"PUT", "/api/memory/settings", token, `{"enabled":true}`, http.StatusOK, `"enabled":true`},
		{"GET", "/api/memory/readiness", token, "", http.StatusOK, `"ready":false`},
		{"DELETE", "/api/memory", token, "", http.StatusNoContent, ""},
		{"GET", "/api/model/settings", token, "", http.StatusOK, `"manual_channel_switch":`},
		{"PUT", "/api/model/settings", token, `{"manual_channel_switch":true}`, http.StatusOK, `"manual_channel_switch":true`},
		{"GET", "/api/machines", token, "", http.StatusOK, `"machines":[]`},
		{"GET", "/api/machines/host", token, "", http.StatusOK, `"pairing":true`},
		{"GET", "/api/machines/install", token, "", http.StatusOK, `"download_url":`},
		{"GET", "/api/environments", token, "", http.StatusOK, `[]`},
		{"GET", "/api/environments/unknown/terminal", token, "", http.StatusBadRequest, `"websocket_required"`},
		{"POST", "/api/files/presign-upload", token, `{}`, http.StatusBadRequest, `"invalid_input"`},
		{"GET", "/api/files/download-url", token, "", http.StatusBadRequest, `"s3_key query parameter is required"`},
		{"GET", "/api/cloud-space/files", token, "", http.StatusOK, `"files":`},
		{"GET", "/api/tools", token, "", http.StatusOK, `"groups":`},
		{"GET", "/api/agents", token, "", http.StatusOK, `"default_config":`},
		{"GET", "/api/skills/nonexistent", token, "", http.StatusNotFound, `"error":`},
		{"GET", "/api/models/presets", token, "", http.StatusOK, `[`},
		{"GET", "/api/channels/presets", token, "", http.StatusOK, `[`},
		{"GET", "/api/channels/official", token, "", http.StatusOK, `"channels":`},
		{"GET", "/api/request-formats", token, "", http.StatusOK, `"formats":`},
		{"GET", "/api/admin/usage/summary", otherToken, "", http.StatusForbidden, ""},
		{"GET", "/api/admin/usage/summary", token, "", http.StatusOK, `[]`},
		{"GET", "/api/user/owner/avatar", "", "", http.StatusUnauthorized, ""},
		{"GET", "/api/user/owner/avatar", token, "", http.StatusNotFound, ""},
	} {
		rec := doAPI(h, c.method, c.path, c.tok, c.body)
		if rec.Code != c.want {
			t.Errorf("%s %s = %d %s, want %d", c.method, c.path, rec.Code, rec.Body.String(), c.want)
		}
		if c.substr != "" && !strings.Contains(rec.Body.String(), c.substr) {
			t.Errorf("%s %s body %q missing %q", c.method, c.path, rec.Body.String(), c.substr)
		}
	}

	// Native upload plan settles through fileshttp.SignedHandler unauthenticated.
	for _, planPath := range []string{"/api/cloud-space/upload-plan"} {
		payload := []byte("hello from " + planPath)
		sum := md5.Sum(payload)
		body := `{"path":"","files":[{"rel":"doc.txt","size":` + strconv.Itoa(len(payload)) +
			`,"md5":"` + hex.EncodeToString(sum[:]) + `","content_type":"text/plain"}]}`
		rec := doAPI(h, http.MethodPost, planPath, token, body)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST %s = %d %s", planPath, rec.Code, rec.Body.String())
		}
		var plan struct {
			Files []struct {
				Status    string `json:"status"`
				UploadURL string `json:"upload_url"`
			} `json:"files"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &plan); err != nil {
			t.Fatalf("decode %s: %v", planPath, err)
		}
		if len(plan.Files) != 1 || plan.Files[0].Status != "upload" || !strings.HasPrefix(plan.Files[0].UploadURL, "/api/signed/cloud-space/") {
			t.Fatalf("unexpected plan from %s: %+v", planPath, plan)
		}
		putReq := httptest.NewRequest(http.MethodPut, plan.Files[0].UploadURL, bytes.NewReader(payload))
		putReq.Header.Set("Content-Type", "text/plain")
		putRec := httptest.NewRecorder()
		h.ServeHTTP(putRec, putReq)
		if putRec.Code != http.StatusOK {
			t.Fatalf("PUT %s (from %s) = %d %s", plan.Files[0].UploadURL, planPath, putRec.Code, putRec.Body.String())
		}
	}

	// Native /api/user/avatar upload + /api/user/{id}/avatar fetch.
	var pngBuf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatal(err)
	}
	var mp bytes.Buffer
	mw := multipart.NewWriter(&mp)
	fw, err := mw.CreateFormFile("file", "a.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(pngBuf.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	upReq := httptest.NewRequest(http.MethodPost, "/api/user/avatar", &mp)
	upReq.Header.Set("Authorization", "Bearer "+token)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upRec := httptest.NewRecorder()
	h.ServeHTTP(upRec, upReq)
	if upRec.Code != http.StatusOK {
		t.Fatalf("POST /api/user/avatar = %d %s", upRec.Code, upRec.Body.String())
	}
	avRec := doAPI(h, http.MethodGet, "/api/user/owner/avatar", token, "")
	if avRec.Code != http.StatusOK || avRec.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("GET /api/user/owner/avatar = %d ct=%q", avRec.Code, avRec.Header().Get("Content-Type"))
	}

	// Memory disabled: settings stay up while readiness falls through to JSON 404.
	rtNoMem := assembleWith(t, sqliteDB(t), wire.Options{})
	if rec := doAPI(rtNoMem.Handler(), http.MethodGet, "/api/memory/settings", token, ""); rec.Code != http.StatusOK {
		t.Fatalf("memory off GET /api/memory/settings = %d %s", rec.Code, rec.Body.String())
	}
	if rec := doAPI(rtNoMem.Handler(), http.MethodGet, "/api/memory/readiness", token, ""); rec.Code != http.StatusNotFound ||
		strings.TrimSpace(rec.Body.String()) != `{"error":"NOT_FOUND","message":"not found"}` {
		t.Fatalf("memory off GET /api/memory/readiness = %d %s, want JSON 404", rec.Code, rec.Body.String())
	}
}

func TestNativeRoutesBatch5To6(t *testing.T) {
	t.Parallel()
	up := fakeoai.New(t)
	rt := assemble(t, sqliteDB(t))
	if err := rt.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	h := rt.Handler()
	c := clientAs(t, h, up, token)

	// CORS preflight and unauthenticated 401 checks on new Batch 5-6 routes.
	pre := doAPI(h, http.MethodOptions, "/api/branches/b1/events", "", "")
	if pre.Code != http.StatusNoContent || pre.Header().Get("Access-Control-Allow-Origin") != "*" ||
		!strings.Contains(pre.Header().Get("Access-Control-Allow-Methods"), http.MethodPatch) {
		t.Fatalf("OPTIONS /api/branches/b1/events = %d headers=%v", pre.Code, pre.Header())
	}
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/branches/b1/events"},
		{http.MethodGet, "/api/branches/b1/messages"},
		{http.MethodGet, "/api/branches/b1/leaf"},
		{http.MethodGet, "/api/branches/b1/questions"},
		{http.MethodPost, "/api/branches/b1/cancel"},
		{http.MethodPost, "/api/branches/b1/switch-channel"},
		{http.MethodPatch, "/api/inbox/i1/delivery"},
		{http.MethodGet, "/api/trees/t1/messages"},
		{http.MethodGet, "/api/trees/t1/tasks"},
		{http.MethodPost, "/api/trees/t1/tasks/k1/cancel"},
		{http.MethodPost, "/api/conversation-imports"},
	} {
		if rec := doAPI(h, tc.method, tc.path, "", "{}"); rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauth %s %s = %d %s, want 401", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// Start a tree whose reply is held at a gate so active-run native routes are deterministic.
	gate := fakeoai.NewGate()
	t.Cleanup(gate.Release)
	up.Enqueue(fakeoai.Reply{Content: []string{"hello ", "native"}, Hold: gate})

	var adm struct {
		Tree   string `json:"tree"`
		Branch string `json:"branch"`
		Run    string `json:"run"`
		Exec   string `json:"exec"`
	}
	c.call(http.MethodPost, "/api/trees", map[string]any{
		"key":     "k-tree-1",
		"message": map[string]any{"content": "hi native"},
		"agent":   map[string]any{"preset_id": c.agent},
	}, http.StatusAccepted, &adm)
	select {
	case <-gate.Reached():
	case <-t.Context().Done():
		t.Fatal("model never reached")
	}

	// reject_busy while active -> 409 RUN_ACTIVE.
	busyRec := doAPI(h, http.MethodPost, "/api/branches/"+adm.Branch+"/messages", token,
		`{"key":"k-busy","reject_busy":true,"message":{"content":"nope"},"agent":{"preset_id":"`+c.agent+`"}}`)
	if busyRec.Code != http.StatusConflict || !strings.Contains(busyRec.Body.String(), `"error":"RUN_ACTIVE"`) {
		t.Fatalf("reject_busy = %d %s, want 409 RUN_ACTIVE", busyRec.Code, busyRec.Body.String())
	}

	// Queue an inbox turn while active, update delivery via PATCH /api/inbox/{item}/delivery,
	// verify GET /api/branches/{id}/inbox, then withdraw it so the first run finishes alone.
	var queued struct {
		Queued bool   `json:"queued"`
		Item   string `json:"item"`
	}
	c.call(http.MethodPost, "/api/branches/"+adm.Branch+"/messages", map[string]any{
		"key":     "k-q-1",
		"queue":   true,
		"deliver": "run_end",
		"message": map[string]any{"content": "queued turn"},
		"agent":   map[string]any{"preset_id": c.agent},
	}, http.StatusAccepted, &queued)
	if !queued.Queued || queued.Item == "" {
		t.Fatalf("queued admission = %+v", queued)
	}
	patchRec := doAPI(h, http.MethodPatch, "/api/inbox/"+queued.Item+"/delivery", token, `{"deliver":"next_call"}`)
	if patchRec.Code != http.StatusOK || !strings.Contains(patchRec.Body.String(), `"deliver":"next_call"`) {
		t.Fatalf("PATCH /api/inbox/%s/delivery = %d %s", queued.Item, patchRec.Code, patchRec.Body.String())
	}
	inboxRec := doAPI(h, http.MethodGet, "/api/branches/"+adm.Branch+"/inbox", token, "")
	if inboxRec.Code != http.StatusOK || !strings.Contains(inboxRec.Body.String(), `"status":"queued"`) {
		t.Fatalf("GET /api/branches/%s/inbox = %d %s", adm.Branch, inboxRec.Code, inboxRec.Body.String())
	}
	c.call(http.MethodDelete, "/api/inbox/"+queued.Item, nil, http.StatusNoContent, nil)
	afterWithdraw := doAPI(h, http.MethodGet, "/api/branches/"+adm.Branch+"/inbox", token, "")
	if afterWithdraw.Code != http.StatusOK || !strings.Contains(afterWithdraw.Body.String(), `"status":"withdrawn"`) {
		t.Fatalf("GET inbox after withdraw = %d %s, want settled withdrawn turn", afterWithdraw.Code, afterWithdraw.Body.String())
	}

	// Enriched run queries, branch questions, tree tasks, switch-channel.
	if rec := doAPI(h, http.MethodGet, "/api/runs/"+adm.Run, token, ""); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), `"admit_key":"k-tree-1"`) || !strings.Contains(rec.Body.String(), `"started_at":`) {
		t.Fatalf("GET /api/runs/%s = %d %s", adm.Run, rec.Code, rec.Body.String())
	}
	if rec := doAPI(h, http.MethodGet, "/api/runs/active", token, ""); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), `"admit_key":"k-tree-1"`) {
		t.Fatalf("GET /api/runs/active = %d %s", rec.Code, rec.Body.String())
	}
	if rec := doAPI(h, http.MethodGet, "/api/branches/"+adm.Branch+"/questions", token, ""); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), `"questions":[]`) {
		t.Fatalf("GET /api/branches/%s/questions = %d %s", adm.Branch, rec.Code, rec.Body.String())
	}
	if rec := doAPI(h, http.MethodGet, "/api/branches/"+adm.Branch+"/questions", otherToken, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("foreign GET questions = %d %s, want 404", rec.Code, rec.Body.String())
	}
	if rec := doAPI(h, http.MethodGet, "/api/trees/"+adm.Tree+"/tasks", token, ""); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), `"tasks":[]`) {
		t.Fatalf("GET /api/trees/%s/tasks = %d %s", adm.Tree, rec.Code, rec.Body.String())
	}
	if rec := doAPI(h, http.MethodPost, "/api/trees/"+adm.Tree+"/tasks/missing-task-id/cancel", token, "{}"); rec.Code != http.StatusNotFound ||
		strings.Contains(rec.Body.String(), `"error":"NOT_FOUND"`) {
		t.Fatalf("POST cancel missing task = %d %s, want handler 404", rec.Code, rec.Body.String())
	}
	if rec := doAPI(h, http.MethodPost, "/api/branches/"+adm.Branch+"/switch-channel", token, `{"to":"nonexistent"}`); rec.Code != http.StatusBadRequest ||
		!strings.Contains(rec.Body.String(), `"error":"unknown_channel"`) {
		t.Fatalf("POST switch-channel = %d %s, want 400 unknown_channel", rec.Code, rec.Body.String())
	}

	// Open live native SSE stream GET /api/branches/{id}/events over real HTTP listener,
	// release gate, and verify RUN_STARTED (protocolVersion 2.0) + RUN_FINISHED + CORS.
	sseReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+rt.Addr()+"/api/branches/"+adm.Branch+"/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	sseReq.Header.Set("Authorization", "Bearer "+token)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatal(err)
	}
	defer sseResp.Body.Close()
	if sseResp.StatusCode != http.StatusOK || sseResp.Header.Get("Content-Type") != "text/event-stream" ||
		sseResp.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("GET /api/branches/%s/events status=%d headers=%v", adm.Branch, sseResp.StatusCode, sseResp.Header)
	}
	gate.Release()
	rawSSE, err := io.ReadAll(sseResp.Body)
	if err != nil {
		t.Fatal(err)
	}
	fs := frames(t, string(rawSSE))
	if len(fs) < 2 || fs[0]["type"] != "RUN_STARTED" || fs[0]["protocolVersion"] != "2.0" || fs[0]["runId"] != "k-tree-1" ||
		fs[len(fs)-1]["type"] != "RUN_FINISHED" {
		t.Fatalf("native run/sse frames = %+v (raw=%s)", fs, rawSSE)
	}

	// Conversation Batch 6 native endpoints: leaf, branch messages (owner 200 / foreign 403 / missing 404),
	// tree messages, and conversation imports.
	if rec := doAPI(h, http.MethodGet, "/api/branches/"+adm.Branch+"/leaf", token, ""); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), `"branch_id":"`+adm.Branch+`"`) {
		t.Fatalf("GET /api/branches/%s/leaf = %d %s", adm.Branch, rec.Code, rec.Body.String())
	}
	if rec := doAPI(h, http.MethodGet, "/api/branches/"+adm.Branch+"/messages", token, ""); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), `"hi native"`) || !strings.Contains(rec.Body.String(), `"hello native"`) {
		t.Fatalf("GET /api/branches/%s/messages = %d %s", adm.Branch, rec.Code, rec.Body.String())
	}
	if rec := doAPI(h, http.MethodGet, "/api/branches/"+adm.Branch+"/messages", otherToken, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("foreign GET /api/branches/%s/messages = %d %s, want 403", adm.Branch, rec.Code, rec.Body.String())
	}
	if rec := doAPI(h, http.MethodGet, "/api/branches/missing-branch-id/messages", token, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("missing GET /api/branches/missing-branch-id/messages = %d %s, want 404", rec.Code, rec.Body.String())
	}
	if rec := doAPI(h, http.MethodGet, "/api/trees/"+adm.Tree+"/messages", token, ""); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), `"tree_id":"`+adm.Tree+`"`) {
		t.Fatalf("GET /api/trees/%s/messages = %d %s", adm.Tree, rec.Code, rec.Body.String())
	}
	if rec := doAPI(h, http.MethodGet, "/api/trees/"+adm.Tree+"/messages", otherToken, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("foreign GET /api/trees/%s/messages = %d %s, want 403", adm.Tree, rec.Code, rec.Body.String())
	}
	var impResp struct {
		Results []struct {
			Status    string `json:"status"`
			TreeID    string `json:"tree_id"`
			SessionID string `json:"session_id"`
		} `json:"results"`
	}
	c.call(http.MethodPost, "/api/conversation-imports", map[string]any{
		"source": "native-test",
		"conversations": []any{map[string]any{
			"idempotency_key": "imp-1",
			"title":           "Imported Chat",
			"messages": []any{
				map[string]any{"role": "user", "content": "imported question"},
				map[string]any{"role": "assistant", "content": "imported answer"},
			},
		}},
	}, http.StatusOK, &impResp)
	if len(impResp.Results) != 1 || impResp.Results[0].Status != "imported" || impResp.Results[0].SessionID == "" {
		t.Fatalf("POST /api/conversation-imports = %+v", impResp)
	}
	if rec := doAPI(h, http.MethodGet, "/api/branches/"+impResp.Results[0].SessionID+"/messages", token, ""); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), `"imported answer"`) {
		t.Fatalf("GET imported branch messages = %d %s", rec.Code, rec.Body.String())
	}

	// Activity Batch 5 enrichment: created_at and latest_run.final_message_id (no exec_id).
	if rec := doAPI(h, http.MethodGet, "/api/activity/list", token, ""); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), `"created_at":`) || !strings.Contains(rec.Body.String(), `"final_message_id":`) ||
		strings.Contains(rec.Body.String(), `"exec_id":`) {
		t.Fatalf("GET /api/activity/list = %d %s", rec.Code, rec.Body.String())
	}

	// Cancel a live run via POST /api/branches/{id}/cancel and confirm native SSE ends with RUN_ERROR cancelled.
	cancelGate := fakeoai.NewGate()
	t.Cleanup(cancelGate.Release)
	up.Enqueue(fakeoai.Reply{Content: []string{"part1", "part2"}, Hold: cancelGate, HoldBefore: 1})
	c.call(http.MethodPost, "/api/branches/"+adm.Branch+"/messages", map[string]any{
		"key":     "k-cancel-1",
		"message": map[string]any{"content": "cancel me"},
		"agent":   map[string]any{"preset_id": c.agent},
	}, http.StatusAccepted, nil)
	select {
	case <-cancelGate.Reached():
	case <-t.Context().Done():
		t.Fatal("cancel model never reached")
	}
	cancelSSE, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+rt.Addr()+"/api/branches/"+adm.Branch+"/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	cancelSSE.Header.Set("Authorization", "Bearer "+token)
	cancelResp, err := http.DefaultClient.Do(cancelSSE)
	if err != nil {
		t.Fatal(err)
	}
	defer cancelResp.Body.Close()
	c.call(http.MethodPost, "/api/branches/"+adm.Branch+"/cancel", nil, http.StatusNoContent, nil)
	cancelGate.Release()
	cancelRaw, err := io.ReadAll(cancelResp.Body)
	if err != nil {
		t.Fatal(err)
	}
	cfs := frames(t, string(cancelRaw))
	if len(cfs) < 2 || cfs[len(cfs)-1]["type"] != "RUN_ERROR" || cfs[len(cfs)-1]["code"] != "cancelled" {
		t.Fatalf("cancelled run/sse frames = %+v (raw=%s)", cfs, cancelRaw)
	}

	// Verify Stream: true on run/sse: rt.Drain immediately aborts an open stream even while the run is still held.
	drainGate := fakeoai.NewGate()
	t.Cleanup(drainGate.Release)
	up.Enqueue(fakeoai.Reply{Content: []string{"draining"}, Hold: drainGate})
	c.call(http.MethodPost, "/api/branches/"+adm.Branch+"/messages", map[string]any{
		"key":     "k-drain-1",
		"message": map[string]any{"content": "hold for drain"},
		"agent":   map[string]any{"preset_id": c.agent},
	}, http.StatusAccepted, nil)
	select {
	case <-drainGate.Reached():
	case <-t.Context().Done():
		t.Fatal("drain model never reached")
	}
	drainSSE, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+rt.Addr()+"/api/branches/"+adm.Branch+"/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	drainSSE.Header.Set("Authorization", "Bearer "+token)
	drainResp, err := http.DefaultClient.Do(drainSSE)
	if err != nil {
		t.Fatal(err)
	}
	defer drainResp.Body.Close()
	sc := bufio.NewScanner(drainResp.Body)
	if !sc.Scan() || !strings.Contains(sc.Text(), `"type":"RUN_STARTED"`) {
		t.Fatalf("drain stream first line = %q (err=%v), want RUN_STARTED", sc.Text(), sc.Err())
	}
	drainDone := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		drainDone <- rt.Drain(ctx)
	}()
	// Stream must close via http.ErrAbortHandler while drainGate is still held.
	for sc.Scan() {
		if strings.Contains(sc.Text(), `"type":"RUN_FINISHED"`) {
			t.Fatalf("drain stream saw RUN_FINISHED while gate still held: %s", sc.Text())
		}
	}
	drainGate.Release()
	if err := <-drainDone; err != nil {
		t.Fatalf("rt.Drain: %v", err)
	}
}
