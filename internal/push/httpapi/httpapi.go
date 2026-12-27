// Package httpapi is the push context's native REST entry: device token
// registration and branch live-activity token registration.
package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	pushapp "github.com/mochyai/mochy/internal/push/app"
	"github.com/mochyai/mochy/internal/push/domain"
)

const maxBodyBytes = 4096

type handler struct {
	svc *pushapp.Service
	log *slog.Logger
}

// Register adds push's native REST routes to mux when svc is non-nil.
func Register(mux *http.ServeMux, svc *pushapp.Service, log *slog.Logger) {
	if svc == nil {
		return
	}
	if log == nil {
		log = slog.Default()
	}
	h := &handler{svc: svc, log: log}
	mux.HandleFunc("PUT /push/devices/{id}", h.putDevice)
	mux.HandleFunc("DELETE /push/devices/{id}", h.deleteDevice)
	mux.HandleFunc("PUT /push/branches/{id}/live-activity", h.putBranchActivity)
}

func (h *handler) putDevice(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	var body struct {
		Platform    string `json:"platform"`
		Environment string `json:"environment"`
		DeviceToken string `json:"device_token"`
	}
	if err := decodeStrict(w, r.Body, maxBodyBytes, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid push device payload: "+err.Error())
		return
	}
	ext, _ := identity.ExternalFrom(r.Context())
	err := h.svc.RegisterDevice(r.Context(), p.Owner, ext.SessionID, r.PathValue("id"), body.Platform, body.Environment, body.DeviceToken)
	if err != nil {
		h.fail(w, r, p.Owner, "register device", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) deleteDevice(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	if err := h.svc.UnregisterDevice(r.Context(), p.Owner, r.PathValue("id")); err != nil {
		h.fail(w, r, p.Owner, "unregister device", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) putBranchActivity(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	var body struct {
		DeviceID      string `json:"device_id"`
		Environment   string `json:"environment"`
		ActivityToken string `json:"activity_token"`
	}
	if err := decodeStrict(w, r.Body, maxBodyBytes, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid live activity payload: "+err.Error())
		return
	}
	ext, _ := identity.ExternalFrom(r.Context())
	branch := kernel.BranchID(r.PathValue("id"))
	err := h.svc.RegisterBranchActivity(r.Context(), p.Owner, ext.SessionID, branch, body.DeviceID, body.Environment, body.ActivityToken)
	if err != nil {
		h.fail(w, r, p.Owner, "register live activity", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) fail(w http.ResponseWriter, r *http.Request, owner kernel.OwnerID, op string, err error) {
	switch {
	case errors.Is(err, domain.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, domain.ErrNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	default:
		h.log.ErrorContext(r.Context(), "push: "+op, "owner", owner, "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
	}
}

func principal(w http.ResponseWriter, r *http.Request) (kernel.Principal, bool) {
	p, ok := identity.PrincipalFrom(r.Context())
	if !ok || p.Owner == "" {
		writeError(w, http.StatusUnauthorized, "unauthenticated")
		return kernel.Principal{}, false
	}
	return p, true
}

func decodeStrict(w http.ResponseWriter, body io.ReadCloser, limit int64, dst any) error {
	data, err := io.ReadAll(http.MaxBytesReader(w, body, limit))
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if !errors.Is(dec.Decode(&extra), io.EOF) {
		return errors.New("trailing data")
	}
	return nil
}

func writeError(w http.ResponseWriter, status int, msg string) {
	httpkit.WriteJSON(w, status, map[string]string{"error": msg})
}
