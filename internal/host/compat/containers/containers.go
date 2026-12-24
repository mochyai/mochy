// Package containers is the old frontend's environment routes over
// environment's user use cases: GET /v1/containers lists the caller's
// sandbox worlds and machines, GET /v1/containers/{id} describes one, its
// /files and /files/content browse and preview a running world's files,
// its /terminal is the interactive terminal WebSocket, and POST
// /v1/files/upload?container_id= copies a file into a world's work dir.
// Bodies, codes and limits are old internal/api/container_handler.go's,
// container_terminal_handler.go's and file_handler.go's.
package containers

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"time"

	envapp "github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/host/compat/kit"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
)

// environments is the use cases the routes call.
type environments interface {
	List(ctx context.Context, p kernel.Principal) ([]envapp.Environment, error)
	Get(ctx context.Context, p kernel.Principal, id string) (envapp.Environment, error)
	Browser(ctx context.Context, p kernel.Principal, id string) (execenv.Browser, error)
	OpenTerminal(ctx context.Context, p kernel.Principal, id string, rows, cols uint16) (*envapp.TerminalSession, func(), error)
	Upload(ctx context.Context, p kernel.Principal, id, name string, data io.Reader) (string, string, error)
}

var _ environments = (*envapp.UserEnvironments)(nil)

type deps struct {
	envs    environments
	upload  int64
	origins map[string]bool
	log     *slog.Logger
}

// Register mounts the routes on mux over s.
func Register(mux *http.ServeMux, s kit.Services) {
	if s.Environments == nil {
		return
	}
	d := &deps{envs: s.Environments, upload: s.UploadLimit, origins: map[string]bool{}, log: s.Log()}
	for _, o := range s.TerminalOrigins {
		d.origins[o] = true
	}
	mux.HandleFunc("GET /v1/containers", d.list)
	mux.HandleFunc("GET /v1/containers/{id}", d.inspect)
	mux.HandleFunc("GET /v1/containers/{id}/files", d.listFiles)
	mux.HandleFunc("GET /v1/containers/{id}/files/content", d.fileContent)
	mux.HandleFunc("GET /v1/containers/{id}/terminal", d.terminal)
	mux.HandleFunc("POST /v1/files/upload", d.uploadFile)
}

// detail is the old EnvironmentDetail.
type detail struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Image       string `json:"image"`
	State       string `json:"state"`
	Status      string `json:"status"`
	WorkDir     string `json:"work_dir"`
	NetworkMode string `json:"network_mode"`
	OwnerID     string `json:"owner_id,omitempty"`
	TreeID      string `json:"tree_id,omitempty"`
	Created     int64  `json:"created,omitempty"`
	Name        string `json:"name,omitempty"`
	OS          string `json:"os,omitempty"`
	Arch        string `json:"arch,omitempty"`
	Hostname    string `json:"hostname,omitempty"`
}

func detailOf(e envapp.Environment) detail {
	if v := e.Sandbox; v != nil {
		var created int64
		if !v.Created.IsZero() {
			created = v.Created.Unix()
		}
		return detail{ID: v.ID, Kind: "container", Image: v.Image, State: v.State, Status: v.Status, WorkDir: v.WorkDir,
			NetworkMode: v.Network, OwnerID: string(v.Owner), TreeID: string(v.Tree), Created: created}
	}
	m := e.Machine
	d := detail{ID: string(m.ID), Kind: "user_machine", State: "offline", Status: "offline", OwnerID: string(m.Owner),
		Name: m.Name, OS: m.Capabilities.OS, Arch: m.Capabilities.Arch, Hostname: m.Meta.Hostname}
	if m.Presence == machinedomain.PresenceOnline {
		d.State, d.Status = "running", "online"
	}
	if d.Name == "" {
		d.Name = d.Hostname
	}
	return d
}

func (d *deps) list(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	envs, err := d.envs.List(r.Context(), p)
	if err != nil {
		d.log.Error("compat: list environments", "err", err)
		kit.JSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	out := make([]detail, 0, len(envs))
	for _, e := range envs {
		out = append(out, detailOf(e))
	}
	kit.JSON(w, http.StatusOK, out)
}

func (d *deps) inspect(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	e, err := d.envs.Get(r.Context(), p, r.PathValue("id"))
	var denied *envapp.ErrSandboxDenied
	switch {
	case errors.Is(err, envapp.ErrSandboxLocked):
		apiError(w, http.StatusForbidden, "sandbox_locked", err.Error())
	case errors.Is(err, envapp.ErrUnknownEnvironment):
		apiError(w, http.StatusNotFound, "container_not_found", "container not found")
	case errors.As(err, &denied):
		kit.JSON(w, http.StatusForbidden, map[string]string{"error": "access denied"})
	case err != nil:
		d.log.Error("compat: inspect environment", "err", err)
		kit.JSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
	default:
		kit.JSON(w, http.StatusOK, detailOf(e))
	}
}

// apiError writes the old {error: code, message} body.
func apiError(w http.ResponseWriter, status int, code, message string) {
	kit.JSON(w, status, map[string]string{"error": code, "message": message})
}

// fileError is the old writeContainerFileError.
func (d *deps) fileError(w http.ResponseWriter, err error) {
	var denied *envapp.ErrSandboxDenied
	switch {
	case errors.Is(err, envapp.ErrSandboxLocked):
		apiError(w, http.StatusForbidden, "sandbox_locked", err.Error())
	case errors.Is(err, envapp.ErrUnknownEnvironment), errors.Is(err, execenv.ErrNotFound):
		apiError(w, http.StatusNotFound, "container_not_found", "container not found")
	case errors.As(err, &denied):
		apiError(w, http.StatusForbidden, "forbidden", "access denied")
	case errors.Is(err, execenv.ErrPathRefused):
		apiError(w, http.StatusBadRequest, "invalid_path", err.Error())
	case errors.Is(err, fs.ErrNotExist):
		apiError(w, http.StatusNotFound, "file_not_found", "file not found")
	case errors.Is(err, execenv.ErrNotRegular):
		apiError(w, http.StatusUnsupportedMediaType, "unsupported_file_node", err.Error())
	case errors.Is(err, envapp.ErrSandboxNotRunning):
		apiError(w, http.StatusConflict, "container_not_running", "container is not running")
	case errors.Is(err, execenv.ErrUnsupported):
		apiError(w, http.StatusNotImplemented, "file_browser_unavailable", "file browsing is unavailable")
	default:
		d.log.Error("compat: file browser", "err", err)
		apiError(w, http.StatusInternalServerError, "file_browser_error", err.Error())
	}
}

// principal is the caller; host/httpapi authenticates every /api request.
func principal(w http.ResponseWriter, r *http.Request) (kernel.Principal, bool) {
	p, ok := identity.PrincipalFrom(r.Context())
	if !ok {
		kit.JSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthenticated"})
	}
	return p, ok
}

// rfc3339 is the old modified_at: UTC, whole seconds.
func rfc3339(t time.Time) string { return t.UTC().Format(time.RFC3339) }
