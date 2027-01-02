// Package httpapi serves the files and cloud-space HTTP routes over
// files/app's concrete Keys and Space use cases: attachment presign, proxy
// upload (dual-written to cloud space when configured), download URL signing,
// cloud-space browse/upload/delete/content/folders/upload-plan, and the
// signed upload and model attachment routes.
package httpapi

import (
	"encoding/base64"

	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	activityapp "github.com/mochyai/mochy/internal/activity/app"
	"github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
)

// DefaultUploadLimit bounds one user upload when Config.UploadLimit is unset.
const DefaultUploadLimit int64 = 100 << 20

// PutPath is the unauthenticated signed upload route below /api/signed/, with
// the put grant as its last path segment.
const PutPath = "/api/signed/cloud-space/"

const (
	// multipartHeadroom bounds multipart framing and form fields above the
	// configured file-size limit so an exact-limit file upload succeeds.
	multipartHeadroom = 64 << 10
	// maxJSONBody bounds small JSON metadata bodies (presign and folder requests).
	maxJSONBody = 64 << 10

	defaultPageSize = 20
	maxPageSize     = 100
)

// Config wires concrete files use cases and deployment bounds into Register and
// SignedHandler.
type Config struct {
	Activity    *activityapp.GetList
	Keys        *app.Keys
	Space       *app.Space
	UploadLimit int64
	Clock       kernel.Clock
	Log         *slog.Logger
}

type deps struct {
	activity *activityapp.GetList
	keys     *app.Keys
	space    *app.Space
	maxSize  int64
	clock    kernel.Clock
	log      *slog.Logger
}

func newDeps(cfg Config) *deps {
	log := cfg.Log
	if log == nil {
		log = slog.Default()
	}
	limit := cfg.UploadLimit
	if limit <= 0 {
		limit = DefaultUploadLimit
	}
	return &deps{
		activity: cfg.Activity,
		keys:     cfg.Keys,
		space:    cfg.Space,
		maxSize:  limit,
		clock:    cfg.Clock,
		log:      log,
	}
}

// Register adds the authenticated attachment and cloud-space routes to mux.
// Attachment routes register when cfg.Keys is non-nil; cloud-space routes
// register when cfg.Space is non-nil.
func Register(mux *http.ServeMux, cfg Config) {
	d := newDeps(cfg)
	if d.keys != nil {
		mux.HandleFunc("POST /files/presign-upload", d.presign)
		mux.HandleFunc("POST /files/commit", d.commit)
		mux.HandleFunc("POST /files/upload", d.upload)
		mux.HandleFunc("GET /files/download-url", d.downloadURL)
	}
	if d.space != nil {
		mux.HandleFunc("GET /cloud-space/files", d.listFiles)
		mux.HandleFunc("POST /cloud-space/files", d.uploadFile)
		mux.HandleFunc("GET /cloud-space/files/{id}", d.getFile)
		mux.HandleFunc("POST /cloud-space/resolve-paths", d.resolvePaths)
		mux.HandleFunc("DELETE /cloud-space/files/{id}", d.deleteFile)
		mux.HandleFunc("DELETE /cloud-space/entries/{id}", d.deleteFile)
		mux.HandleFunc("POST /cloud-space/entries/{id}/move", d.moveEntry)
		mux.HandleFunc("PUT /cloud-space/entries/{id}/content", d.updateEntryContent)
		mux.HandleFunc("GET /cloud-space/entries/{id}/delete-impact", d.entryDeleteImpact)
		mux.HandleFunc("GET /cloud-space/files/{id}/download-url", d.spaceDownloadURL)
		mux.HandleFunc("GET /cloud-space/files/{id}/download", d.spaceDownload)
		mux.HandleFunc("GET /cloud-space/files/{id}/content", d.fileContent)
		mux.HandleFunc("POST /cloud-space/commit", d.spaceCommitUpload)
		mux.HandleFunc("POST /cloud-space/upload-plan", d.uploadPlan)
		mux.HandleFunc("POST /cloud-space/folders", d.createFolder)
		mux.HandleFunc("POST /cloud-space/folders/{id}/move", d.moveFolder)
		mux.HandleFunc("GET /cloud-space/folders/{id}/delete-impact", d.folderDeleteImpact)
		mux.HandleFunc("DELETE /cloud-space/folders/{id}", d.deleteFolder)
	}
}

// SignedHandler mounts independent read and upload grants at /api/signed/.
// Each route authenticates its own grant without a browser session.
func SignedHandler(cfg Config) http.Handler {
	modelReads := cfg.Keys != nil && cfg.Keys.AppModelURLsEnabled()
	if cfg.Space == nil && !modelReads {
		return nil
	}
	mux := http.NewServeMux()
	d := newDeps(cfg)
	if cfg.Space != nil {
		mux.HandleFunc("PUT "+PutPath+"{grant}", d.putGranted)
	}
	if modelReads {
		mux.HandleFunc("GET /api/signed/model-attachment", d.modelAttachment)
	}
	return mux
}

func principal(w http.ResponseWriter, r *http.Request) (kernel.Principal, bool) {
	p, ok := identity.PrincipalFrom(r.Context())
	if !ok || p.Owner == "" {
		writeError(w, http.StatusUnauthorized, "unauthorized", "unauthenticated")
		return kernel.Principal{}, false
	}
	return p, true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	httpkit.WriteJSON(w, status, v)
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	httpkit.WriteError(w, status, code, msg)
}

func (d *deps) expiresIn(s app.Signed) int {
	return int(s.ExpiresAt.Sub(d.clock.Now()) / time.Second)
}

var (
	errBadID  = errors.New("invalid file id")
	errDenied = errors.New("access denied")
)

func keyOf(owner kernel.OwnerID, p string) string {
	return domain.OwnerPrefix(owner) + p
}

// decodeKey reverses domain.EncodeEntryID and enforces that the encoded File Space path
// belongs to owner and parses as a valid space path or directory (keeping a
// folder's trailing '/').
func decodeKey(owner kernel.OwnerID, id string) (string, error) {
	b, err := base64.RawURLEncoding.DecodeString(id)
	if err != nil {
		return "", errBadID
	}
	rel, ok := strings.CutPrefix(string(b), domain.OwnerPrefix(owner))
	if !ok {
		return "", errDenied
	}
	if _, err := domain.ParseDir(rel); err != nil {
		return "", errBadID
	}
	return rel, nil
}

func rfc3339(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339)
}

// browsePath keeps a valid directory path verbatim so folders named with spaces
// or Unicode stay navigable, falling back to CleanDir for malformed input.
func browsePath(p string) string {
	p = strings.Trim(p, "/")
	if _, err := domain.ParsePath(p); err == nil {
		return p
	}
	return domain.CleanDir(p)
}

func intParam(r *http.Request, key string, def int) int {
	v, err := strconv.Atoi(r.URL.Query().Get(key))
	if err != nil || v < 0 {
		return def
	}
	return v
}
