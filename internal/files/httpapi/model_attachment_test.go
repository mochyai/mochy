package httpapi_test

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/blob/blobtest/s3server"
	"github.com/mochyai/mochy/internal/blob/s3"
	"github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/files/data"
	"github.com/mochyai/mochy/internal/files/domain"
	fileshttp "github.com/mochyai/mochy/internal/files/httpapi"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

const modelBase = "https://chat.example"

func (f *fixture) modelKeys(b app.Blobs, public bool, secret string) *app.Keys {
	f.t.Helper()
	cfg, err := f.cfg.WithModelURLs(modelBase+"/", kernel.NewSecret(secret))
	if err != nil {
		f.t.Fatal(err)
	}
	return app.NewKeys(f.db, f.bind, b, public, f.clock, cfg)
}

func modelRequest(h http.Handler, method, target, span string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, nil)
	if span != "" {
		r.Header.Set("Range", span)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestModelAttachmentReplay(t *testing.T) {
	t.Parallel()
	matrix.One(t, []store.Migrations{data.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		f := newFixture(t, db, 1<<20, 1<<20)
		secret := strings.Repeat("a", 32)
		keys := f.modelKeys(f.blobs, false, secret)
		raw := strings.Repeat("0123456789", 10000)
		key, err := keys.PutImage(ctx, "owner", "image/png", strings.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		if m, err := keys.Stat(ctx, "owner", key); err != nil || m.ModelInlineOnly {
			t.Fatalf("stable attachment not marked linkable: %v", err)
		}
		if m, err := f.keys.Stat(ctx, "owner", key); err != nil || !m.ModelInlineOnly {
			t.Fatalf("private attachment without a public route: %v", err)
		}
		if link, err := f.keys.ModelURL(ctx, "owner", key); err == nil || link != "" {
			t.Fatal("private browser link exposed as a public model URL")
		}
		link, err := keys.ModelURL(ctx, "owner", key)
		if err != nil || !strings.HasPrefix(link, modelBase+"/api/signed/model-attachment?token=") || !keys.ModelURLReachable() {
			t.Fatalf("model link = %q, %v", link, err)
		}
		if _, err := keys.ModelURL(ctx, "other", key); !errors.Is(err, domain.ErrForbiddenKey) {
			t.Fatalf("foreign key: %v", err)
		}
		if b, err := keys.HistoryBytesBounded(ctx, "owner", key, 1<<20); err != nil || string(b) != raw {
			t.Fatalf("private browser history: %d bytes, %v", len(b), err)
		}
		if s, err := keys.Sign(ctx, "owner", key); err != nil || !strings.HasPrefix(s.URL, "/api/blob/") || s.ExpiresAt.IsZero() {
			t.Fatalf("browser download = %+v, %v", s, err)
		}

		f.clock.AdvanceTo(f.clock.Now().Add(365 * 24 * time.Hour))
		restarted := f.modelKeys(f.blobs, false, secret)
		if next, err := restarted.ModelURL(ctx, "owner", key); err != nil || next != link {
			t.Fatalf("replayed link changed: %q, %v", next, err)
		}
		h := fileshttp.SignedHandler(fileshttp.Config{Keys: restarted})
		if h == nil {
			t.Fatal("read grants require no cloud-space upload route")
		}
		f.blobs.onOpen = func() { t.Error("HEAD opened a body") }
		w := modelRequest(h, http.MethodHead, link, "")
		f.blobs.onOpen = nil
		if w.Code != http.StatusOK || w.Body.Len() != 0 || w.Header().Get("Content-Length") != strconv.Itoa(len(raw)) {
			t.Fatalf("HEAD = %d, %v, %d bytes", w.Code, w.Header(), w.Body.Len())
		}
		w = modelRequest(h, http.MethodGet, link, "")
		if w.Code != http.StatusOK || w.Body.String() != raw || w.Header().Get("Content-Type") != "image/png" {
			t.Fatalf("GET = %d, %v, %d bytes", w.Code, w.Header(), w.Body.Len())
		}
		w = modelRequest(h, http.MethodGet, link, "bytes=3-6")
		if w.Code != http.StatusPartialContent || w.Body.String() != "3456" || w.Header().Get("Content-Range") != "bytes 3-6/100000" {
			t.Fatalf("partial GET = %d, %v, %q", w.Code, w.Header(), w.Body.String())
		}
		w = modelRequest(h, http.MethodGet, link, "bytes=100000-")
		if w.Code != http.StatusRequestedRangeNotSatisfiable || w.Header().Get("Content-Range") != "bytes */100000" {
			t.Fatalf("invalid range = %d, %v", w.Code, w.Header())
		}
		if w := modelRequest(h, http.MethodPut, link, ""); w.Code != http.StatusMethodNotAllowed {
			t.Fatalf("PUT = %d", w.Code)
		}
		rotated := f.modelKeys(f.blobs, false, strings.Repeat("b", 32))
		if w := modelRequest(fileshttp.SignedHandler(fileshttp.Config{Keys: rotated}), http.MethodGet, link, ""); w.Code != http.StatusNotFound {
			t.Fatalf("old grant after rotation = %d", w.Code)
		}
		if w := modelRequest(f.signed, http.MethodGet, link, ""); w.Code != http.StatusNotFound || f.keys.ModelURLReachable() {
			t.Fatalf("stable route disabled = %d", w.Code)
		}
		if fileshttp.SignedHandler(fileshttp.Config{Keys: f.keys}) != nil {
			t.Fatal("mounted disabled route without cloud space")
		}
		fallback := f.modelKeys(f.blobs, true, "")
		signed, err := fallback.ModelURL(ctx, "owner", key)
		if err != nil || !strings.HasPrefix(signed, "/api/blob/") || !strings.Contains(signed, "exp=") {
			t.Fatalf("default presign = %q, %v", signed, err)
		}
		if w := modelRequest(f.blobH, http.MethodGet, signed, ""); w.Code != http.StatusOK || w.Body.String() != raw {
			t.Fatalf("default download = %d, %d bytes", w.Code, w.Body.Len())
		}

		// The grant and committed metadata remain valid after the blob is lost.
		if err := f.blobs.Delete(ctx, key); err != nil {
			t.Fatal(err)
		}
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			if w := modelRequest(h, method, link, ""); w.Code != http.StatusNotFound {
				t.Errorf("%s after blob deletion = %d, want 404", method, w.Code)
			}
		}
	})
}

func TestModelAttachmentScope(t *testing.T) {
	t.Parallel()
	matrix.One(t, []store.Migrations{data.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		f := newFixture(t, db, 1024, 1024)
		keys := f.modelKeys(f.blobs, false, strings.Repeat("a", 32))
		h := fileshttp.SignedHandler(fileshttp.Config{Keys: keys, Space: f.space})
		var links []string
		for _, name := range []string{"first.html", "second.html"} {
			m, err := keys.Upload(ctx, app.UploadRequest{Actor: domain.Actor{Owner: "owner"}, Kind: app.UploadFile,
				Filename: name, MediaType: "text/html", Data: []byte(name)})
			if err != nil {
				t.Fatal(err)
			}
			link, err := keys.ModelURL(ctx, "owner", m.Key)
			if err != nil {
				t.Fatal(err)
			}
			links = append(links, link)
			w := modelRequest(h, http.MethodGet, link, "")
			if w.Code != http.StatusOK || w.Body.String() != name || w.Header().Get("Content-Type") != "application/octet-stream" ||
				!strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment") || w.Header().Get("X-Content-Type-Options") != "nosniff" {
				t.Fatalf("active content response = %d, %v, %q", w.Code, w.Header(), w.Body.String())
			}
		}
		forged := links[0][:strings.LastIndex(links[0], ".")] + links[1][strings.LastIndex(links[1], "."):]
		for _, invalid := range []string{forged, links[0] + "x", app.ModelAttachmentPath} {
			if w := modelRequest(h, http.MethodGet, invalid, ""); w.Code != http.StatusNotFound {
				t.Fatalf("invalid grant = %d", w.Code)
			}
		}
		pending, err := keys.PresignNamed(ctx, "owner", "", "pending.png", "image/png")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := keys.ModelURL(ctx, "owner", pending.Key); !errors.Is(err, domain.ErrForbiddenKey) {
			t.Fatalf("uncommitted attachment = %v", err)
		}
		legacy := "u/owner/old.png"
		const raw = "legacy bytes"
		if _, err := f.blobs.Put(ctx, legacy, strings.NewReader(raw), blob.PutOpts{
			ContentType: "image/png", Size: int64(len(raw)), SHA256: blob.SHA256(domain.HashOf([]byte(raw))),
		}); err != nil {
			t.Fatal(err)
		}
		if m, err := keys.Stat(ctx, "owner", legacy); err != nil || !m.ModelInlineOnly {
			t.Fatalf("private legacy metadata = %+v, %v", m, err)
		}
		if link, err := keys.ModelURL(ctx, "owner", legacy); link != "" || err == nil {
			t.Fatalf("private legacy key = %q, %v", link, err)
		}
		for _, secret := range []string{"", strings.Repeat("a", 32)} {
			public := f.modelKeys(f.blobs, true, secret)
			if m, err := public.Stat(ctx, "owner", legacy); err != nil || m.ModelInlineOnly {
				t.Fatalf("public legacy metadata = %+v, %v", m, err)
			}
			link, err := public.ModelURL(ctx, "owner", legacy)
			if err != nil || !strings.HasPrefix(link, "/api/blob/") || !public.ModelURLReachable() {
				t.Fatalf("legacy presign = %q, %v", link, err)
			}
		}
	})
}

// The same committed object is served through the private object-store
// adapter with a synthetic loopback origin. Whole GET needs no prior HEAD.
func TestModelAttachmentPrivateObjectStore(t *testing.T) {
	s3server.Isolate(t)
	matrix.One(t, []store.Migrations{data.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		f := newFixture(t, db, 1024, 1024)
		const raw = "synthetic image"
		key, err := f.keys.PutImage(ctx, "owner", "image/png", strings.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/fixture/"+key || r.Header.Get("Range") != "" {
				t.Errorf("unexpected blob request %s %s", r.Method, r.URL.Path)
			}
			w.Header().Set("X-Amz-Meta-Sha256", sha256Hex([]byte(raw)))
			w.Header().Set("Content-Type", "image/png")
			if _, err := io.WriteString(w, raw); err != nil {
				t.Error(err)
			}
		}))
		defer origin.Close()
		b, err := s3.New(ctx, s3.Config{URL: "s3://fixture?use_path_style=true&endpoint=" + url.QueryEscape(origin.URL)})
		if err != nil {
			t.Fatal(err)
		}
		keys := f.modelKeys(b, b.Capabilities().PublicURLReachable, strings.Repeat("a", 32))
		link, err := keys.ModelURL(ctx, "owner", key)
		if err != nil {
			t.Fatal(err)
		}
		h := fileshttp.SignedHandler(fileshttp.Config{Keys: keys})
		if w := modelRequest(h, http.MethodGet, link, ""); w.Code != http.StatusOK || w.Body.String() != raw {
			t.Fatalf("object-store response = %d, %q", w.Code, w.Body.String())
		}
	})
}

func TestModelImageURLServesFittedWithin2000px(t *testing.T) {
	t.Parallel()
	matrix.One(t, []store.Migrations{data.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		f := newFixture(t, db, 10<<20, 10<<20)
		secret := strings.Repeat("c", 32)
		keys := f.modelKeys(f.blobs, false, secret)
		var buf bytes.Buffer
		if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 3000, 2400))); err != nil {
			t.Fatal(err)
		}
		raw := buf.Bytes()
		key, err := keys.PutImage(ctx, "owner", "image/png", bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		rawLink, err := keys.ModelURL(ctx, "owner", key)
		if err != nil {
			t.Fatal(err)
		}
		fitLink, err := keys.ModelImageURL(ctx, "owner", key)
		if err != nil || fitLink == rawLink {
			t.Fatalf("ModelImageURL = %q (raw=%q), err=%v", fitLink, rawLink, err)
		}
		f.clock.AdvanceTo(f.clock.Now().Add(30 * 24 * time.Hour))
		restarted := f.modelKeys(f.blobs, false, secret)
		if next, err := restarted.ModelImageURL(ctx, "owner", key); err != nil || next != fitLink {
			t.Fatalf("replayed ModelImageURL changed: %q vs %q, err=%v", next, fitLink, err)
		}
		h := fileshttp.SignedHandler(fileshttp.Config{Keys: restarted})
		// Raw ModelURL still delivers the full 3000x2400 bytes.
		wRaw := modelRequest(h, http.MethodGet, rawLink, "")
		if wRaw.Code != http.StatusOK || !bytes.Equal(wRaw.Body.Bytes(), raw) {
			t.Fatalf("raw GET = %d, %d bytes (want %d)", wRaw.Code, wRaw.Body.Len(), len(raw))
		}
		// Fitted ModelImageURL delivers <= 2000px image with matching Content-Type, HEAD, and Range support.
		wFit := modelRequest(h, http.MethodGet, fitLink, "")
		if wFit.Code != http.StatusOK {
			t.Fatalf("fitted GET = %d, %v", wFit.Code, wFit.Header())
		}
		cfg, _, err := image.DecodeConfig(bytes.NewReader(wFit.Body.Bytes()))
		if err != nil {
			t.Fatalf("decode fitted response: %v", err)
		}
		if cfg.Width > domain.MaxInlineSide || cfg.Height > domain.MaxInlineSide {
			t.Fatalf("fitted URL image = %dx%d, want <= %d", cfg.Width, cfg.Height, domain.MaxInlineSide)
		}
		wHead := modelRequest(h, http.MethodHead, fitLink, "")
		if wHead.Code != http.StatusOK || wHead.Body.Len() != 0 || wHead.Header().Get("Content-Length") != strconv.Itoa(wFit.Body.Len()) {
			t.Fatalf("fitted HEAD = %d, len=%d, cl=%s", wHead.Code, wHead.Body.Len(), wHead.Header().Get("Content-Length"))
		}
		wRange := modelRequest(h, http.MethodGet, fitLink, "bytes=0-15")
		if wRange.Code != http.StatusPartialContent || !bytes.Equal(wRange.Body.Bytes(), wFit.Body.Bytes()[:16]) {
			t.Fatalf("fitted Range = %d, %d bytes", wRange.Code, wRange.Body.Len())
		}
		// Without stable model URLs, ModelImageURL refuses to bypass 2000px via raw presign
		// while ModelURL keeps serving raw presigns.
		publicNoStable := f.modelKeys(f.blobs, true, "")
		if link, err := publicNoStable.ModelImageURL(ctx, "owner", key); err == nil || link != "" {
			t.Fatalf("public ModelImageURL without stable URLs = %q, %v; want error", link, err)
		}
		if link, err := publicNoStable.ModelURL(ctx, "owner", key); err != nil || !strings.HasPrefix(link, "/api/blob/") {
			t.Fatalf("public ModelURL = %q, %v", link, err)
		}
		// Corrupt image on a fitted grant fails with 422 instead of streaming raw bytes.
		badKey, err := keys.PutImage(ctx, "owner", "image/png", strings.NewReader("\x89PNG\r\n\x1a\n"))
		if err != nil {
			t.Fatal(err)
		}
		badLink, err := restarted.ModelImageURL(ctx, "owner", badKey)
		if err != nil {
			t.Fatal(err)
		}
		if wBad := modelRequest(h, http.MethodGet, badLink, ""); wBad.Code != http.StatusUnprocessableEntity {
			t.Fatalf("fitted GET on corrupt image = %d, want 422", wBad.Code)
		}
		// Deleted blob returns 404.
		if err := f.blobs.Delete(ctx, key); err != nil {
			t.Fatal(err)
		}
		fresh := f.modelKeys(f.blobs, false, secret)
		if wGone := modelRequest(fileshttp.SignedHandler(fileshttp.Config{Keys: fresh}), http.MethodGet, fitLink, ""); wGone.Code != http.StatusNotFound {
			t.Fatalf("fitted GET after blob delete = %d, want 404", wGone.Code)
		}
	})
}

func TestSignedHandlerMountsAppProxyOnlyWhenConfigured(t *testing.T) {
	t.Parallel()
	matrix.One(t, []store.Migrations{data.Migrations()}, func(t *testing.T, db store.DB) {
		f := newFixture(t, db, 1024, 1024)
		edgeCfg, err := f.cfg.WithModelEdge(app.ModelEdgeConfig{
			Mode:   app.ModelEdgeHMAC,
			Origin: "https://oss.example.com",
			Bucket: "mochy-bucket",
			KeyID:  "k1",
			Secret: kernel.NewSecret(strings.Repeat("e", 32)),
		})
		if err != nil {
			t.Fatal(err)
		}
		edgeOnlyKeys := app.NewKeys(f.db, f.bind, f.blobs, false, f.clock, edgeCfg)
		if h := fileshttp.SignedHandler(fileshttp.Config{Keys: edgeOnlyKeys}); h != nil {
			t.Fatal("edge-only config should not mount /api/signed/model-attachment without WithModelURLs")
		}
		bothCfg, err := edgeCfg.WithModelURLs(modelBase, kernel.NewSecret(strings.Repeat("a", 32)))
		if err != nil {
			t.Fatal(err)
		}
		bothKeys := app.NewKeys(f.db, f.bind, f.blobs, false, f.clock, bothCfg)
		if h := fileshttp.SignedHandler(fileshttp.Config{Keys: bothKeys}); h == nil {
			t.Fatal("config with both edge and app-proxy must mount /api/signed/model-attachment")
		}
	})
}

func TestModelAttachmentConditionalETagAndFittedHash(t *testing.T) {
	t.Parallel()
	matrix.One(t, []store.Migrations{data.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		f := newFixture(t, db, 10<<20, 10<<20)
		keys := f.modelKeys(f.blobs, false, strings.Repeat("d", 32))
		h := fileshttp.SignedHandler(fileshttp.Config{Keys: keys})

		var buf bytes.Buffer
		if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 2600, 2200))); err != nil {
			t.Fatal(err)
		}
		raw := buf.Bytes()
		key, err := keys.PutImage(ctx, "owner", "image/png", bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		rawLink, err := keys.ModelURL(ctx, "owner", key)
		if err != nil {
			t.Fatal(err)
		}
		fitLink, err := keys.ModelImageURL(ctx, "owner", key)
		if err != nil {
			t.Fatal(err)
		}

		// 1. Unfitted GET with matching If-None-Match returns 304 with 0 blob reads (0 Get, 0 Stat).
		rawETag := `"` + sha256Hex(raw) + `"`
		f.blobs.resetCounts()
		req := httptest.NewRequest(http.MethodGet, rawLink, nil)
		req.Header.Set("If-None-Match", rawETag)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		gets, stats := f.blobs.counts()
		if rec.Code != http.StatusNotModified || rec.Header().Get("ETag") != rawETag || rec.Body.Len() != 0 {
			t.Fatalf("unfitted 304 = %d etag=%q body=%d", rec.Code, rec.Header().Get("ETag"), rec.Body.Len())
		}
		if gets != 0 || stats != 0 {
			t.Fatalf("unfitted 304 performed gets=%d stats=%d, want 0 and 0", gets, stats)
		}

		// 2. Fitted GET returns a deterministic ETag distinct from the raw ETag.
		wFit := modelRequest(h, http.MethodGet, fitLink, "")
		if wFit.Code != http.StatusOK {
			t.Fatalf("fitted GET = %d", wFit.Code)
		}
		fitETag := wFit.Header().Get("ETag")
		if fitETag == "" || fitETag == rawETag {
			t.Fatalf("fitted ETag = %q, want non-empty and distinct from raw %q", fitETag, rawETag)
		}

		// 3. Fitted GET with original raw ETag does NOT 304; fitted ETag DOES 304 with 0 blob reads
		// even on a cold Keys instance (no in-memory fit cache).
		reqRaw := httptest.NewRequest(http.MethodGet, fitLink, nil)
		reqRaw.Header.Set("If-None-Match", rawETag)
		recRaw := httptest.NewRecorder()
		h.ServeHTTP(recRaw, reqRaw)
		if recRaw.Code != http.StatusOK || recRaw.Header().Get("ETag") != fitETag {
			t.Fatalf("fitted GET with unfitted ETag = %d etag=%q, want 200 %q", recRaw.Code, recRaw.Header().Get("ETag"), fitETag)
		}

		coldKeys := f.modelKeys(f.blobs, false, strings.Repeat("d", 32))
		coldH := fileshttp.SignedHandler(fileshttp.Config{Keys: coldKeys})
		f.blobs.resetCounts()
		reqFit := httptest.NewRequest(http.MethodGet, fitLink, nil)
		reqFit.Header.Set("If-None-Match", fitETag)
		recFit := httptest.NewRecorder()
		coldH.ServeHTTP(recFit, reqFit)
		gets, stats = f.blobs.counts()
		if recFit.Code != http.StatusNotModified || recFit.Header().Get("ETag") != fitETag || recFit.Body.Len() != 0 {
			t.Fatalf("fitted GET with fitted ETag = %d etag=%q body=%d, want 304", recFit.Code, recFit.Header().Get("ETag"), recFit.Body.Len())
		}
		if gets != 0 || stats != 0 {
			t.Fatalf("fitted 304 performed gets=%d stats=%d, want 0 and 0", gets, stats)
		}
	})
}
