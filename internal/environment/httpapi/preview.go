package httpapi

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
)

type previewJSON struct {
	ID          string    `json:"id"`
	TargetKind  string    `json:"target_kind"`
	WorldID     string    `json:"world_id,omitempty"`
	MachineID   string    `json:"machine_id,omitempty"`
	Port        uint16    `json:"port"`
	InitialPath string    `json:"initial_path"`
	Title       string    `json:"title,omitempty"`
	ExpiresAt   time.Time `json:"expires_at"`
	CreatedAt   time.Time `json:"created_at"`
}

func previewOut(g domain.PreviewGrant) previewJSON {
	return previewJSON{
		ID:          g.ID,
		TargetKind:  string(g.TargetKind),
		WorldID:     g.WorldID,
		MachineID:   string(g.MachineID),
		Port:        g.Port,
		InitialPath: g.InitialPath,
		Title:       g.Title,
		ExpiresAt:   g.ExpiresAt.UTC(),
		CreatedAt:   g.CreatedAt.UTC(),
	}
}

type createPreviewBody struct {
	TargetKind  string `json:"target_kind"`
	WorldID     string `json:"world_id"`
	MachineID   string `json:"machine_id"`
	Port        uint16 `json:"port"`
	InitialPath string `json:"initial_path"`
	Title       string `json:"title"`
	TTLSeconds  int64  `json:"ttl_seconds"`
}

func (h handler) listPreviews(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	grants, err := h.u.Previews.ListByOwner(r.Context(), p)
	if err != nil {
		h.previewError(w, r, err)
		return
	}
	out := make([]previewJSON, 0, len(grants))
	for _, g := range grants {
		out = append(out, previewOut(g))
	}
	writeJSON(w, http.StatusOK, out)
}

func (h handler) listWorldPreviews(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	var grants []domain.PreviewGrant
	var err error
	if r.URL.Query().Get("target_kind") == "local_host" {
		grants, err = h.u.Previews.ListByMachine(r.Context(), p, kernel.MachineID(id))
	} else {
		grants, err = h.u.Previews.ListByWorld(r.Context(), p, id)
	}
	if err != nil {
		h.previewError(w, r, err)
		return
	}
	out := make([]previewJSON, 0, len(grants))
	for _, g := range grants {
		out = append(out, previewOut(g))
	}
	writeJSON(w, http.StatusOK, out)
}

func (h handler) createPreview(w http.ResponseWriter, r *http.Request) {
	h.createPreviewFor(w, r, "")
}

func (h handler) createWorldPreview(w http.ResponseWriter, r *http.Request) {
	h.createPreviewFor(w, r, r.PathValue("id"))
}

func (h handler) createPreviewFor(w http.ResponseWriter, r *http.Request, pathWorldID string) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	var body createPreviewBody
	if !h.decodeStrict(w, r, &body) {
		return
	}
	worldID := body.WorldID
	if pathWorldID != "" && body.TargetKind == string(domain.TargetLocalHost) {
		body.MachineID = pathWorldID
		worldID = ""
	} else if pathWorldID != "" {
		worldID = pathWorldID
	}
	var ttl time.Duration
	if body.TTLSeconds > 0 {
		ttl = time.Duration(body.TTLSeconds) * time.Second
	}
	g, err := h.u.Previews.Create(r.Context(), p, app.CreatePreviewReq{
		TargetKind:  domain.TargetKind(body.TargetKind),
		WorldID:     worldID,
		MachineID:   kernel.MachineID(body.MachineID),
		Port:        body.Port,
		InitialPath: body.InitialPath,
		Title:       body.Title,
		TTL:         ttl,
	})
	if err != nil {
		h.previewError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, previewOut(g))
}

func (h handler) revokePreview(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	revoked, err := h.u.Previews.Revoke(r.Context(), p, r.PathValue("id"))
	if err != nil {
		h.previewError(w, r, err)
		return
	}
	if !revoked {
		writeError(w, http.StatusNotFound, "preview_not_found", "preview not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h handler) mintPreviewOpenTicket(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	var (
		sessionID string
		sessionEx time.Time
	)
	if ext, hasExt := identity.ExternalFrom(r.Context()); hasExt {
		sessionID = ext.SessionID
		sessionEx = ext.Expires
	}
	res, err := h.u.Previews.MintOpenTicket(r.Context(), p, r.PathValue("id"), sessionID, sessionEx, r.Host)
	if err != nil {
		h.previewError(w, r, err)
		return
	}
	if lang := previewTicketLang(r.Header.Get("Accept-Language")); lang != "" && strings.Contains(res.URL, "?") {
		res.URL += "&lang=" + lang
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, res)
}

func previewTicketLang(header string) string {
	raw := strings.TrimSpace(header)
	if raw == "" {
		return ""
	}
	first, _, _ := strings.Cut(raw, ",")
	tag, _, _ := strings.Cut(first, ";")
	primary, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(tag)), "-")
	if primary == "" {
		return ""
	}
	if primary == "zh" {
		return "zh-CN"
	}
	return "en"
}

func (h handler) previewError(w http.ResponseWriter, r *http.Request, err error) {
	if h.u.NotFound != nil && errors.Is(err, h.u.NotFound) {
		writeError(w, http.StatusNotFound, "preview_not_found", "preview not found")
		return
	}
	var denied *app.ErrSandboxDenied
	switch {
	case errors.Is(err, domain.ErrForeignOwner), errors.Is(err, app.ErrUnknownEnvironment):
		writeError(w, http.StatusNotFound, "preview_not_found", "preview not found")
	case errors.Is(err, app.ErrSandboxLocked):
		writeError(w, http.StatusForbidden, "sandbox_locked", err.Error())
	case errors.As(err, &denied), errors.Is(err, domain.ErrIsolatedBoundaryRefused):
		writeError(w, http.StatusForbidden, "forbidden", "access denied")
	case errors.Is(err, domain.ErrInvalidPreviewPath), errors.Is(err, domain.ErrInvalidPreviewPort),
		errors.Is(err, domain.ErrInvalidPreview), errors.Is(err, app.ErrPreviewPortForbidden):
		writeError(w, http.StatusBadRequest, "invalid_preview", err.Error())
	case errors.Is(err, domain.ErrPreviewRevoked), errors.Is(err, domain.ErrPreviewExpired):
		writeError(w, http.StatusGone, "preview_inactive", err.Error())
	case errors.Is(err, app.ErrPreviewPortsExhausted):
		writeError(w, http.StatusConflict, "preview_ports_exhausted", err.Error())
	case errors.Is(err, app.ErrPreviewsDisabled), errors.Is(err, app.ErrPreviewTargetUnsupported), errors.Is(err, app.ErrNoSandbox):
		writeError(w, http.StatusNotImplemented, "previews_unavailable", err.Error())
	default:
		h.logger().ErrorContext(r.Context(), "environment: preview operation failed", "method", r.Method, "path", r.URL.Path, "err", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
	}
}
