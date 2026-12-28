package httpapi

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/machine/app"
	"github.com/mochyai/mochy/internal/machine/domain"
)

// UserConfig wires the authenticated user-facing machine routes.
type UserConfig struct {
	Service     *app.Service
	DownloadURL string
	HostOnly    bool
	Log         *slog.Logger
}

// RegisterUser adds the authenticated user machine routes under /machines to
// mux. Without a service it registers nothing. In HostOnly mode (desktop) only
// the machine list and host endpoints are registered; pairing, rename and
// revoke are omitted.
func RegisterUser(mux *http.ServeMux, c UserConfig) {
	if c.Service == nil {
		return
	}
	log := c.Log
	if log == nil {
		log = slog.Default()
	}
	h := &userHandler{c: c, log: log}
	mux.HandleFunc("GET /machines", h.list)
	mux.HandleFunc("GET /machines/host", h.host)
	if c.HostOnly {
		return
	}
	mux.HandleFunc("GET /machines/install", h.install)
	mux.HandleFunc("POST /machines/pair/confirm", h.confirm)
	mux.HandleFunc("GET /machines/pair", h.preview)
	mux.HandleFunc("GET /machines/pair/{code}", h.preview)
	mux.HandleFunc("PATCH /machines/{id}", h.rename)
	mux.HandleFunc("DELETE /machines/{id}", h.revoke)
}

type userHandler struct {
	c   UserConfig
	log *slog.Logger
}

type machineView struct {
	ID                    string     `json:"id"`
	Name                  string     `json:"name"`
	OS                    string     `json:"os"`
	Arch                  string     `json:"arch"`
	Hostname              string     `json:"hostname"`
	Fingerprint           string     `json:"fingerprint"`
	ClientVersion         string     `json:"client_version"`
	Online                bool       `json:"online"`
	SupportsModelRequests bool       `json:"supports_model_requests"`
	CreatedAt             time.Time  `json:"created_at"`
	LastSeenAt            *time.Time `json:"last_seen_at"`
}

func viewOf(m domain.StatusView) machineView {
	online := m.Presence == domain.PresenceOnline
	v := machineView{
		ID:                    string(m.ID),
		Name:                  m.Name,
		OS:                    m.Meta.OS,
		Arch:                  m.Meta.Arch,
		Hostname:              m.Meta.Hostname,
		Fingerprint:           string(m.Fingerprint),
		ClientVersion:         m.Meta.DaemonVersion,
		Online:                online,
		SupportsModelRequests: online && m.Capabilities.HTTPRelay,
		CreatedAt:             m.CreatedAt,
	}
	if v.Name == "" {
		v.Name = v.Hostname
	}
	if !m.LastSeen.IsZero() {
		seen := m.LastSeen
		v.LastSeenAt = &seen
	}
	return v
}

func (h *userHandler) list(w http.ResponseWriter, r *http.Request) {
	p, ok := userPrincipal(w, r)
	if !ok {
		return
	}
	ms, err := h.c.Service.ListMachines(r.Context(), p)
	if err != nil {
		h.fail(w, r, err, "list machines failed")
		return
	}
	out := make([]machineView, 0, len(ms))
	for _, m := range ms {
		if m.Origin == domain.OriginPaired && m.Presence != domain.PresenceRevoked {
			out = append(out, viewOf(m))
		}
	}
	slices.SortStableFunc(out, func(a, b machineView) int { return a.CreatedAt.Compare(b.CreatedAt) })
	writeJSON(w, http.StatusOK, map[string]any{"machines": out})
}

func (h *userHandler) host(w http.ResponseWriter, r *http.Request) {
	p, ok := userPrincipal(w, r)
	if !ok {
		return
	}
	ms, err := h.c.Service.ListMachines(r.Context(), p)
	if err != nil {
		h.fail(w, r, err, "list machines failed")
		return
	}
	var host *machineView
	for _, m := range ms {
		if m.Origin == domain.OriginLocal && m.Presence != domain.PresenceRevoked {
			v := viewOf(m)
			host = &v
			break
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"pairing": !h.c.HostOnly, "host": host})
}

func (h *userHandler) install(w http.ResponseWriter, r *http.Request) {
	if _, ok := userPrincipal(w, r); !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"download_url": h.c.DownloadURL})
}

type pairPreview struct {
	Code          string    `json:"code"`
	Hostname      string    `json:"hostname"`
	OS            string    `json:"os"`
	Arch          string    `json:"arch"`
	Fingerprint   string    `json:"fingerprint"`
	ClientVersion string    `json:"client_version"`
	ExpiresAt     time.Time `json:"expires_at"`
}

func (h *userHandler) preview(w http.ResponseWriter, r *http.Request) {
	p, ok := userPrincipal(w, r)
	if !ok {
		return
	}
	ref := app.PairRef{Code: r.PathValue("code"), Token: r.URL.Query().Get("token")}
	pv, err := h.c.Service.PreviewPairing(r.Context(), p, ref)
	if err != nil {
		h.pairFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, pairPreview{
		Code:          pv.Code.Display(),
		Hostname:      pv.Meta.Hostname,
		OS:            pv.Meta.OS,
		Arch:          pv.Meta.Arch,
		Fingerprint:   string(pv.Fingerprint),
		ClientVersion: pv.Meta.DaemonVersion,
		ExpiresAt:     pv.ExpiresAt,
	})
}

func (h *userHandler) confirm(w http.ResponseWriter, r *http.Request) {
	p, ok := userPrincipal(w, r)
	if !ok {
		return
	}
	var req struct {
		Code  string `json:"code"`
		Token string `json:"token"`
		Name  string `json:"name"`
	}
	if !decode(w, r, &req) {
		return
	}
	ref := app.PairRef{Code: req.Code, Token: req.Token}
	if err := h.c.Service.ApprovePairing(r.Context(), p, accountLabel(r.Context(), p), ref, req.Name); err != nil {
		h.pairFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "confirmed"})
}

func (h *userHandler) rename(w http.ResponseWriter, r *http.Request) {
	p, ok := userPrincipal(w, r)
	if !ok {
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if !decode(w, r, &req) {
		return
	}
	name := domain.CleanLabel(req.Name, domain.MaxNameLen)
	if name == "" {
		writeUserError(w, http.StatusBadRequest, "name is required")
		return
	}
	id, ok := h.paired(w, r, p)
	if !ok {
		return
	}
	if err := h.c.Service.RenameMachine(r.Context(), p, id, name); err != nil {
		h.fail(w, r, err, "machine operation failed")
		return
	}
	m, err := h.c.Service.GetStatus(r.Context(), p.Owner, id)
	if err != nil {
		h.fail(w, r, err, "machine operation failed")
		return
	}
	writeJSON(w, http.StatusOK, viewOf(m))
}

func (h *userHandler) revoke(w http.ResponseWriter, r *http.Request) {
	p, ok := userPrincipal(w, r)
	if !ok {
		return
	}
	id, ok := h.paired(w, r, p)
	if !ok {
		return
	}
	if err := h.c.Service.RevokeMachine(r.Context(), p, id); err != nil {
		h.fail(w, r, err, "machine operation failed")
		return
	}
	h.log.InfoContext(r.Context(), "machine: revoked", "machine_id", id)
	w.WriteHeader(http.StatusNoContent)
}

// paired resolves the path id only when p owns it, it was paired, and it has
// not been revoked; every other case answers 404 so ids cannot be probed and
// the local host machine stays read-only.
func (h *userHandler) paired(w http.ResponseWriter, r *http.Request, p kernel.Principal) (kernel.MachineID, bool) {
	id, err := kernel.ParseID[kernel.MachineID](r.PathValue("id"))
	if err == nil {
		var m domain.StatusView
		if m, err = h.c.Service.GetStatus(r.Context(), p.Owner, id); err == nil &&
			(m.Origin != domain.OriginPaired || m.Presence == domain.PresenceRevoked) {
			err = domain.ErrNotOwner
		}
	}
	if err != nil {
		h.fail(w, r, err, "machine operation failed")
		return "", false
	}
	return id, true
}

func (h *userHandler) fail(w http.ResponseWriter, r *http.Request, err error, msg string) {
	if errors.Is(err, domain.ErrNotOwner) || errors.Is(err, domain.ErrMachineRevoked) ||
		errors.Is(err, app.ErrNotFound) || errors.Is(err, kernel.ErrInvalidID) {
		writeUserError(w, http.StatusNotFound, "machine not found")
		return
	}
	h.log.ErrorContext(r.Context(), "machine: user request failed", "err", err)
	writeUserError(w, http.StatusInternalServerError, msg)
}

func (h *userHandler) pairFail(w http.ResponseWriter, r *http.Request, err error) {
	status, msg := Status(err)
	if status == http.StatusBadRequest && errors.Is(err, domain.ErrInvalid) {
		msg = "invalid pairing request: give either a code or a token"
	}
	if status == http.StatusInternalServerError {
		h.log.ErrorContext(r.Context(), "machine: pairing", "err", err)
	}
	writeUserError(w, status, msg)
}

// accountLabel picks what the daemon shows before confirmation: login email,
// else display name, else subject.
func accountLabel(ctx context.Context, p kernel.Principal) string {
	ext, _ := identity.ExternalFrom(ctx)
	return cmp.Or(ext.Profile.Email, p.DisplayName, p.Subject)
}

func userPrincipal(w http.ResponseWriter, r *http.Request) (kernel.Principal, bool) {
	p, ok := identity.PrincipalFrom(r.Context())
	if !ok || p.Owner == "" {
		writeUserError(w, http.StatusUnauthorized, "authentication required")
		return kernel.Principal{}, false
	}
	return p, true
}

func writeUserError(w http.ResponseWriter, status int, msg string) {
	httpkit.WriteError(w, status, httpkit.StatusCode(status), msg)
}
