// Package httpapi is the environment REST entry for a branch: its focus and
// mounts, the focus change, and mounting or unmounting a machine. A branch
// or machine that does not exist or belongs to someone else is 404 either
// way, so ids are not probed. host mounts the handler behind authentication.
package httpapi

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/environment/domain"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
)

// UseCases are the use cases the routes call.
type UseCases struct {
	GetBranchEnv  *app.GetBranchEnv
	SetFocus      *app.SetFocus
	MountMachine  *app.MountMachine
	MountWorld    *app.MountWorld
	DetachMount   *app.DetachMount
	DetachWorld   *app.DetachWorld
	SetBranchLock *app.SetBranchLock
	Default       *app.OwnerDefault
	// NotFound is the storage seam's not-found error (store.ErrNotFound),
	// which the use cases return for a missing branch or machine. This
	// entry may not import store, so host passes it in.
	NotFound error
	// Environments enables the user environment listing, lifecycle, file browser,
	// preview and upload routes when non-nil.
	Environments *app.UserEnvironments
	// Space enables server-side direct save from an environment into the
	// caller's Cloud Space when non-nil alongside Environments.
	Space *filesapp.Space
	// Previews enables the web preview grant and open-ticket routes when non-nil.
	Previews    *app.Previews
	UploadLimit int64
	Log         *slog.Logger
}

// Register adds the environment routes to mux. The request ctx must carry the
// Principal identity's middleware put there.
func Register(mux *http.ServeMux, u UseCases) {
	h := handler{u}
	mux.HandleFunc("GET /branches/{branch}/environment", h.getBranchEnv)
	mux.HandleFunc("PUT /branches/{branch}/environment/focus", h.setFocus)
	mux.HandleFunc("PUT /branches/{branch}/environment/lock", h.setLock)
	mux.HandleFunc("POST /branches/{branch}/environment/mounts", h.mount)
	mux.HandleFunc("DELETE /branches/{branch}/environment/mounts", h.detachAll)
	mux.HandleFunc("DELETE /branches/{branch}/environment/mounts/{machine}", h.detach)
	mux.HandleFunc("DELETE /branches/{branch}/environment/world-mounts/{world}", h.detachWorld)
	mux.HandleFunc("GET /environment/default", h.getDefault)
	mux.HandleFunc("PUT /environment/default", h.setDefault)
	if u.Environments != nil {
		mux.HandleFunc("GET /environments", h.listEnvironments)
		mux.HandleFunc("POST /environments", h.createEnvironment)
		mux.HandleFunc("GET /environments/{id}", h.inspectEnvironment)
		mux.HandleFunc("PATCH /environments/{id}", h.renameEnvironment)
		mux.HandleFunc("PATCH /environments/{id}/spec", h.upgradeEnvironmentSpec)
		mux.HandleFunc("POST /environments/{id}/wake", h.wakeEnvironment)
		mux.HandleFunc("POST /environments/{id}/sleep", h.sleepEnvironment)
		mux.HandleFunc("DELETE /environments/{id}", h.deleteEnvironment)
		mux.HandleFunc("GET /environments/{id}/files", h.listFiles)
		mux.HandleFunc("GET /environments/{id}/files/content", h.fileContent)
		mux.HandleFunc("POST /environments/{id}/files", h.uploadFile)
		if u.Space != nil {
			mux.HandleFunc("POST /environments/{id}/files/save-to-space", h.saveFileToSpace)
		}
	}
	if u.Previews != nil {
		mux.HandleFunc("GET /environments/previews", h.listPreviews)
		mux.HandleFunc("POST /environments/previews", h.createPreview)
		mux.HandleFunc("DELETE /environments/previews/{id}", h.revokePreview)
		mux.HandleFunc("POST /environments/previews/{id}/open-ticket", h.mintPreviewOpenTicket)
		mux.HandleFunc("GET /environments/{id}/previews", h.listWorldPreviews)
		mux.HandleFunc("POST /environments/{id}/previews", h.createWorldPreview)
	}
}

type handler struct{ u UseCases }

func (h handler) logger() *slog.Logger {
	if h.u.Log != nil {
		return h.u.Log
	}
	return slog.Default()
}

// maxBody bounds a request body; the bodies here are a few ids.
const maxBody = 64 << 10

// errBadRequest is a malformed path or body.
var errBadRequest = errors.New("environment: bad request")

func principal(w http.ResponseWriter, r *http.Request) (kernel.Principal, bool) {
	p, ok := identity.PrincipalFrom(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "no authenticated caller")
	}
	return p, ok
}

func (h handler) decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(v); err != nil {
		h.writeErr(w, r, errors.Join(errBadRequest, err), nil)
		return false
	}
	return true
}

func (h handler) decodeStrict(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		h.writeErr(w, r, errors.Join(errBadRequest, err), nil)
		return false
	}
	return true
}

// parseID parses an id from the path or a body, as a bad request.
func parseID[T kernel.IDType](s string) (T, error) {
	id, err := kernel.ParseID[T](s)
	if err != nil {
		return "", errors.Join(errBadRequest, err)
	}
	return id, nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	httpkit.WriteJSON(w, status, v)
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	httpkit.WriteError(w, status, code, msg)
}

// errorCodes maps the environment errors onto a status and a stable code.
var errorCodes = []struct {
	err    error
	status int
	code   string
}{
	{errBadRequest, http.StatusBadRequest, "bad_request"},
	{domain.ErrForeignOwner, http.StatusNotFound, "not_found"},
	{app.ErrUnknownEnvironment, http.StatusNotFound, "not_found"},
	{domain.ErrIsolatedBoundaryRefused, http.StatusForbidden, "isolated_boundary_refused"},
	{domain.ErrIsolationRequiresSandbox, http.StatusServiceUnavailable, "isolation_requires_sandbox"},
	{app.ErrSandboxLocked, http.StatusForbidden, "sandbox_locked"},
	{app.ErrNoSandbox, http.StatusServiceUnavailable, "sandbox_unavailable"},
	{domain.ErrMountNotActive, http.StatusConflict, "mount_not_active"},
	{domain.ErrMachineRevoked, http.StatusConflict, "machine_revoked"},
	{domain.ErrWorldBusy, http.StatusConflict, "world_busy"},
	{domain.ErrLegacyNoVolumeUpgrade, http.StatusConflict, "legacy_no_volume_upgrade"},
}

// writeErr answers err; notFound is UseCases.NotFound. The 404 message is
// fixed so a foreign id reads like a missing one. Any other error, such as
// a store failure or a conflict left after the use case's retries, is a 500.
func (h handler) writeErr(w http.ResponseWriter, r *http.Request, err, notFound error) {
	if notFound != nil && errors.Is(err, notFound) {
		err = domain.ErrForeignOwner
	}
	var denied *app.ErrSandboxDenied
	if errors.As(err, &denied) {
		writeError(w, http.StatusForbidden, "forbidden", "access denied")
		return
	}
	for _, c := range errorCodes {
		if !errors.Is(err, c.err) {
			continue
		}
		msg := err.Error()
		if c.status == http.StatusNotFound {
			msg = "branch or machine not found"
		}
		writeError(w, c.status, c.code, msg)
		return
	}
	h.logger().ErrorContext(r.Context(), "environment: request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	writeError(w, http.StatusInternalServerError, "internal", "internal error")
}
