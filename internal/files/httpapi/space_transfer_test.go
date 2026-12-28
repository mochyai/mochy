package httpapi_test

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/blob/localfs"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdata "github.com/mochyai/mochy/internal/files/data"
	"github.com/mochyai/mochy/internal/files/domain"
	fileshttp "github.com/mochyai/mochy/internal/files/httpapi"
	storepkg "github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

type customCapHTTPBlobs struct {
	*localfs.Store
	directBase string
	reachable  bool
}

func (d *customCapHTTPBlobs) Capabilities() blob.Caps {
	return blob.Caps{PublicURLReachable: d.reachable}
}

func (d *customCapHTTPBlobs) SignedURL(ctx context.Context, key string, o blob.SignOpts) (blob.Signed, error) {
	sg, err := d.Store.SignedURL(ctx, key, o)
	if err != nil {
		return blob.Signed{}, err
	}
	sg.URL = d.directBase + sg.URL
	return sg, nil
}

func newDirectFixture(t *testing.T, db storepkg.DB, httpLimit, storageLimit int64, reachable bool) (*fixture, *httptest.Server) {
	t.Helper()
	lfs, err := localfs.New(localfs.Config{Root: t.TempDir(), BaseURL: "/api/blob"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lfs.Close() })
	srv := httptest.NewServer(lfs.Handler())
	t.Cleanup(srv.Close)
	dbBlobs := &customCapHTTPBlobs{Store: lfs, directBase: srv.URL, reachable: reachable}
	clk := logicalclock.New(time.Now().UTC().Truncate(time.Second))
	lim, err := domain.NewLimits(map[domain.Use]int64{domain.UseAttachment: storageLimit, domain.UseEntry: storageLimit}, 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	grants, err := domain.NewGrantTable(domain.Grant{Prefix: ".memory/", Consumer: domain.ConsumerMemory, UserAccess: domain.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := filesapp.NewConfig(lim, grants, filesapp.ReclaimPolicy{
		SignTTL:      15 * time.Minute,
		SignGetTTL:   15 * time.Minute,
		ReadDeadline: 10 * time.Minute,
		UploadGrace:  time.Minute,
		ReadGrace:    15 * time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	bind := filesapp.Binder{Rows: filesdata.Bind, Work: discardReclaims{}}
	secret := []byte("test-files-direct-grant-key")
	keys := filesapp.NewKeys(db, bind, dbBlobs, true, clk, cfg)
	space := filesapp.NewSpace(db, bind, dbBlobs, clk, cfg, secret, 10*time.Minute)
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
		blobs:  &hookBlobs{Store: lfs},
		clock:  clk,
		keys:   keys,
		space:  space,
		cfg:    cfg,
		bind:   bind,
		secret: secret,
		h:      mux,
		signed: fileshttp.SignedHandler(hcfg),
		blobH:  lfs.Handler(),
	}, srv
}

func TestCloudSpaceDownloadURLModesAndAttachment(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []storepkg.Migrations{filesdata.Migrations()}, func(t *testing.T, db storepkg.DB) {
		// Localfs (non-public) returns mode=proxy and forces attachment even on text/plain.
		f := newFixture(t, db, 1<<20, 1<<20)
		upRec := f.doMultipart("u1", "/cloud-space/files", "docs", "hello.txt", "text/plain", []byte("hello world"))
		if upRec.Code != http.StatusCreated {
			t.Fatalf("upload = %d %s", upRec.Code, upRec.Body.String())
		}
		created := decodeJSON[struct {
			FileID string `json:"file_id"`
		}](t, upRec)

		dlRec := f.do("u1", http.MethodGet, "/cloud-space/files/"+created.FileID+"/download-url", nil, "")
		if dlRec.Code != http.StatusOK {
			t.Fatalf("download-url = %d %s", dlRec.Code, dlRec.Body.String())
		}
		dl := decodeJSON[struct {
			URL         string `json:"url"`
			ExpiresIn   int    `json:"expires_in"`
			Mode        string `json:"mode"`
			Size        int64  `json:"size"`
			ContentType string `json:"content_type"`
		}](t, dlRec)
		if dl.Mode != "proxy" || dl.Size != 11 || dl.ContentType != "text/plain" || dl.ExpiresIn <= 0 {
			t.Fatalf("proxy download-url = %+v", dl)
		}
		blobRec := httptest.NewRecorder()
		f.blobH.ServeHTTP(blobRec, httptest.NewRequest(http.MethodGet, dl.URL, nil))
		if blobRec.Code != http.StatusOK {
			t.Fatalf("signed blob GET = %d", blobRec.Code)
		}
		if cd := blobRec.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment") || !strings.Contains(cd, "hello.txt") {
			t.Fatalf("download Content-Disposition = %q, want attachment naming hello.txt", cd)
		}

		// Reachable external storage returns mode=direct with attachment header.
		df, _ := newDirectFixture(t, db, 1<<20, 1<<20, true)
		up2 := df.doMultipart("u2", "/cloud-space/files", "", "direct.txt", "text/plain", []byte("direct body"))
		if up2.Code != http.StatusCreated {
			t.Fatalf("direct fixture upload = %d", up2.Code)
		}
		c2 := decodeJSON[struct {
			FileID string `json:"file_id"`
		}](t, up2)
		dlDirectRec := df.do("u2", http.MethodGet, "/cloud-space/files/"+c2.FileID+"/download-url", nil, "")
		dlDirect := decodeJSON[struct {
			URL  string `json:"url"`
			Mode string `json:"mode"`
		}](t, dlDirectRec)
		if dlDirect.Mode != "direct" || !strings.HasPrefix(dlDirect.URL, "http://") {
			t.Fatalf("direct download-url = %+v", dlDirect)
		}
		resp, err := http.Get(dlDirect.URL)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if cd := resp.Header.Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment") || !strings.Contains(cd, "direct.txt") {
			t.Fatalf("direct download Content-Disposition = %q, want attachment naming direct.txt", cd)
		}

		// Internal-only S3 endpoint (non-/api/blob URL but PublicURLReachable == false) returns mode=proxy.
		priv, _ := newDirectFixture(t, db, 1<<20, 1<<20, false)
		up3 := priv.doMultipart("u3", "/cloud-space/files", "", "internal.txt", "text/plain", []byte("private"))
		if up3.Code != http.StatusCreated {
			t.Fatalf("private fixture upload = %d", up3.Code)
		}
		c3 := decodeJSON[struct {
			FileID string `json:"file_id"`
		}](t, up3)
		dlPrivRec := priv.do("u3", http.MethodGet, "/cloud-space/files/"+c3.FileID+"/download-url", nil, "")
		dlPriv := decodeJSON[struct {
			URL  string `json:"url"`
			Mode string `json:"mode"`
		}](t, dlPrivRec)
		if dlPriv.Mode != "proxy" {
			t.Fatalf("private S3 download-url = %+v, want mode=proxy", dlPriv)
		}
	})
}

func TestCloudSpaceDirectUploadPlanAndCommitHTTP(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []storepkg.Migrations{filesdata.Migrations()}, func(t *testing.T, db storepkg.DB) {
		df, _ := newDirectFixture(t, db, 1<<20, 1<<20, true)

		putDirect := func(u string, headers map[string]string, body []byte) {
			t.Helper()
			req, err := http.NewRequest(http.MethodPut, u, bytes.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			for k, val := range headers {
				req.Header.Set(k, val)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				t.Fatalf("direct PUT %s = %d", u, resp.StatusCode)
			}
		}

		// Single-file upload via upload-plan + PUT + commit, then overwrite preserving file_id.
		v1 := []byte("first draft")
		singlePlanRec := df.doJSON("u1", http.MethodPost, "/cloud-space/upload-plan", map[string]any{
			"path": "docs",
			"files": []map[string]any{
				{"rel": "spec.md", "size": len(v1), "sha256": sha256Hex(v1), "content_type": "text/markdown"},
			},
		})
		if singlePlanRec.Code != http.StatusOK {
			t.Fatalf("single upload-plan = %d %s", singlePlanRec.Code, singlePlanRec.Body.String())
		}
		singlePlan := decodeJSON[struct {
			Files []struct {
				Status    string            `json:"status"`
				Mode      string            `json:"mode"`
				ObjectID  string            `json:"object_id"`
				UploadURL string            `json:"upload_url"`
				Headers   map[string]string `json:"headers"`
			} `json:"files"`
			ExpiresIn int `json:"expires_in"`
		}](t, singlePlanRec)
		if len(singlePlan.Files) != 1 || singlePlan.Files[0].Mode != "direct" || singlePlan.Files[0].ObjectID == "" || singlePlan.ExpiresIn <= 0 {
			t.Fatalf("single plan = %+v", singlePlan)
		}

		// Commit before PUT fails with 400 (blob not written).
		earlyCommit := df.doJSON("u1", http.MethodPost, "/cloud-space/commit", map[string]any{"object_ids": []string{singlePlan.Files[0].ObjectID}})
		if earlyCommit.Code != http.StatusBadRequest {
			t.Fatalf("commit before PUT = %d, want 400", earlyCommit.Code)
		}

		putDirect(singlePlan.Files[0].UploadURL, singlePlan.Files[0].Headers, v1)
		commitRec := df.doJSON("u1", http.MethodPost, "/cloud-space/commit", map[string]any{"object_ids": []string{singlePlan.Files[0].ObjectID}})
		if commitRec.Code != http.StatusOK {
			t.Fatalf("commit = %d %s", commitRec.Code, commitRec.Body.String())
		}
		committed1 := decodeJSON[struct {
			Files []struct {
				FileID string `json:"file_id"`
				Path   string `json:"path"`
			} `json:"files"`
		}](t, commitRec)
		if len(committed1.Files) != 1 || committed1.Files[0].FileID == "" || committed1.Files[0].Path != "docs/spec.md" {
			t.Fatalf("committed1 = %+v", committed1)
		}

		v2 := []byte("second draft")
		overwritePlanRec := df.doJSON("u1", http.MethodPost, "/cloud-space/upload-plan", map[string]any{
			"path": "docs",
			"files": []map[string]any{
				{"rel": "spec.md", "size": len(v2), "sha256": sha256Hex(v2), "content_type": "text/markdown"},
			},
		})
		overwritePlan := decodeJSON[struct {
			Files []struct {
				ObjectID  string            `json:"object_id"`
				UploadURL string            `json:"upload_url"`
				Headers   map[string]string `json:"headers"`
			} `json:"files"`
		}](t, overwritePlanRec)
		putDirect(overwritePlan.Files[0].UploadURL, overwritePlan.Files[0].Headers, v2)
		commit2Rec := df.doJSON("u1", http.MethodPost, "/cloud-space/commit", map[string]any{"object_ids": []string{overwritePlan.Files[0].ObjectID}})
		if commit2Rec.Code != http.StatusOK {
			t.Fatalf("commit2 = %d %s", commit2Rec.Code, commit2Rec.Body.String())
		}
		committed2 := decodeJSON[struct {
			Files []struct {
				FileID string `json:"file_id"`
			} `json:"files"`
		}](t, commit2Rec)
		if len(committed2.Files) != 1 || committed2.Files[0].FileID != committed1.Files[0].FileID {
			t.Fatalf("committed2 = %+v, want file_id=%q", committed2, committed1.Files[0].FileID)
		}

		// Batch upload-plan with SHA-256, legacy MD5, bad SHA-256, protected prefix, and oversized item.
		fA := []byte("alpha")
		fB := []byte("beta")
		planRec := df.doJSON("u1", http.MethodPost, "/cloud-space/upload-plan", map[string]any{
			"path": "batch",
			"files": []map[string]any{
				{"rel": "a.txt", "size": len(fA), "sha256": sha256Hex(fA), "content_type": "text/plain"},
				{"rel": "b.txt", "size": len(fB), "sha256": sha256Hex(fB), "content_type": "text/plain"},
				{"rel": "legacy.txt", "size": 3, "md5": md5Hex("leg"), "content_type": "text/plain"},
				{"rel": "badsha.txt", "size": 3, "sha256": "not-hex"},
				{"rel": "huge.bin", "size": (1 << 20) + 1, "sha256": sha256Hex(fA)},
			},
		})
		if planRec.Code != http.StatusOK {
			t.Fatalf("direct upload-plan = %d %s", planRec.Code, planRec.Body.String())
		}
		plan := decodeJSON[struct {
			Files []struct {
				Rel       string            `json:"rel"`
				Status    string            `json:"status"`
				Mode      string            `json:"mode"`
				ObjectID  string            `json:"object_id"`
				UploadURL string            `json:"upload_url"`
				Headers   map[string]string `json:"headers"`
				Error     string            `json:"error"`
			} `json:"files"`
		}](t, planRec)
		if len(plan.Files) != 5 {
			t.Fatalf("plan len = %d", len(plan.Files))
		}
		if plan.Files[0].Mode != "direct" || plan.Files[0].ObjectID == "" || plan.Files[1].Mode != "direct" {
			t.Fatalf("plan direct items = %+v", plan.Files[:2])
		}
		if plan.Files[2].Mode != "proxy" || plan.Files[2].ObjectID != "" || !strings.HasPrefix(plan.Files[2].UploadURL, fileshttp.PutPath) {
			t.Fatalf("plan legacy item = %+v", plan.Files[2])
		}
		if plan.Files[3].Status != "rejected" || plan.Files[4].Status != "rejected" {
			t.Fatalf("rejected items = %+v", plan.Files[3:])
		}

		// Protected prefix is rejected in upload-plan.
		protRec := df.doJSON("u1", http.MethodPost, "/cloud-space/upload-plan", map[string]any{
			"path": ".memory",
			"files": []map[string]any{
				{"rel": "bad.md", "size": len(fA), "sha256": sha256Hex(fA)},
			},
		})
		protPlan := decodeJSON[struct {
			Files []struct {
				Status string `json:"status"`
				Error  string `json:"error"`
			} `json:"files"`
		}](t, protRec)
		if len(protPlan.Files) != 1 || protPlan.Files[0].Status != "rejected" || protPlan.Files[0].Error != "access denied" {
			t.Fatalf("protected plan = %+v", protPlan)
		}

		putDirect(plan.Files[0].UploadURL, plan.Files[0].Headers, fA)
		putDirect(plan.Files[1].UploadURL, plan.Files[1].Headers, fB)
		batchCommit := df.doJSON("u1", http.MethodPost, "/cloud-space/commit", map[string]any{
			"object_ids": []string{plan.Files[0].ObjectID, plan.Files[1].ObjectID},
		})
		if batchCommit.Code != http.StatusOK {
			t.Fatalf("batch commit = %d %s", batchCommit.Code, batchCommit.Body.String())
		}
		replanRec := df.doJSON("u1", http.MethodPost, "/cloud-space/upload-plan", map[string]any{
			"path": "batch",
			"files": []map[string]any{
				{"rel": "a.txt", "size": len(fA), "sha256": sha256Hex(fA)},
			},
		})
		replan := decodeJSON[struct {
			Files []struct {
				Status string `json:"status"`
			} `json:"files"`
		}](t, replanRec)
		if len(replan.Files) != 1 || replan.Files[0].Status != "unchanged" {
			t.Fatalf("replan = %+v, want unchanged", replan)
		}
	})
}
