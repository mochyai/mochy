// Package httpapi is memory's HTTP entry: GET/PUT /memory/settings for the
// caller's memory switch and memory model (always mounted), and GET
// /memory/readiness, GET /memory/sections plus DELETE /memory when the memory
// pipeline service is enabled.
package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	memoryapp "github.com/mochyai/mochy/internal/memory/app"
	memorydomain "github.com/mochyai/mochy/internal/memory/domain"
)

// maxSettingsBytes bounds the memory settings PUT body.
const maxSettingsBytes = 4096

// Services are the memory use cases registered by Register. Settings is always
// mounted (GET/PUT /memory/settings). Service is optional: when non-nil,
// GET /memory/readiness, GET /memory/sections and DELETE /memory are mounted
// as well.
type Services struct {
	Settings *memoryapp.SettingsService
	Service  *memoryapp.Service
	Log      *slog.Logger
}

type handler struct {
	settings *memoryapp.SettingsService
	svc      *memoryapp.Service
	log      *slog.Logger
}

// Register adds memory's HTTP routes to mux. The request ctx must carry the
// Principal identity's middleware put there.
func Register(mux *http.ServeMux, s Services) {
	log := s.Log
	if log == nil {
		log = slog.Default()
	}
	h := &handler{settings: s.Settings, svc: s.Service, log: log}
	mux.HandleFunc("GET /memory/settings", h.getSettings)
	mux.HandleFunc("PUT /memory/settings", h.putSettings)
	if h.svc != nil {
		mux.HandleFunc("GET /memory/readiness", h.readiness)
		mux.HandleFunc("GET /memory/sections", h.sections)
		mux.HandleFunc("DELETE /memory", h.reset)
	}
}

// settingsResponse is the owner's switch and model, the deployment-level
// memory default model used when none is chosen ("" when maintenance follows
// each conversation branch's last reply model), and when a backing-off
// maintenance tries again, so the client can say memory is paused.
type settingsResponse struct {
	Enabled      bool       `json:"enabled"`
	Model        string     `json:"model"`
	DefaultModel string     `json:"default_model"`
	RetryAt      *time.Time `json:"retry_at,omitempty"`
}

func (h *handler) settingsView(r *http.Request, p kernel.Principal, st memorydomain.MemorySettings) (settingsResponse, error) {
	v := settingsResponse{Enabled: st.Enabled(), Model: st.Model()}
	if h.svc == nil {
		return v, nil
	}
	var err error
	v.DefaultModel, err = h.svc.DefaultModel(r.Context(), p.Owner)
	if err != nil {
		return v, err
	}
	v.RetryAt, err = h.svc.RetryAt(r.Context(), p.Owner)
	return v, err
}

// writeSettings answers with st, or a 500 when its status cannot be read.
func (h *handler) writeSettings(w http.ResponseWriter, r *http.Request, p kernel.Principal, st memorydomain.MemorySettings) {
	v, err := h.settingsView(r, p, st)
	if err != nil {
		h.log.ErrorContext(r.Context(), "memory: read maintenance status", "owner", p.Owner, "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (h *handler) getSettings(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	st, err := h.settings.Get(r.Context(), p)
	if err != nil {
		h.log.ErrorContext(r.Context(), "memory: read settings", "owner", p.Owner, "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	h.writeSettings(w, r, p, st)
}

func (h *handler) putSettings(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	var body struct {
		Enabled *bool   `json:"enabled"`
		Model   *string `json:"model"`
	}
	if err := decodeStrict(w, r.Body, maxSettingsBytes, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid memory settings: "+err.Error())
		return
	}
	if body.Enabled == nil && body.Model == nil {
		writeError(w, http.StatusBadRequest, "invalid memory settings: enabled or model is required")
		return
	}
	set := h.settings.Set
	if h.svc != nil {
		set = h.svc.SetSettings
	}
	st, err := set(r.Context(), p, body.Enabled, body.Model)
	if errors.Is(err, memoryapp.ErrUnfitModel) {
		writeError(w, http.StatusBadRequest, "invalid memory settings: the model is not in the catalog or writes no text")
		return
	}
	if err != nil {
		h.log.ErrorContext(r.Context(), "memory: save settings", "owner", p.Owner, "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	h.writeSettings(w, r, p, st)
}

// readiness answers whether the caller's memory summary is valid and at least
// one consolidation drew from min_consolidated_threads sources (default 20,
// range 1..4096).
func (h *handler) readiness(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	minimum := memorydomain.ReadinessThreshold
	if r.URL.Query().Has("min_consolidated_threads") {
		v, err := strconv.Atoi(r.URL.Query().Get("min_consolidated_threads"))
		if err != nil || v < 1 || v > 4096 {
			writeError(w, http.StatusBadRequest, "min_consolidated_threads must be between 1 and 4096")
			return
		}
		minimum = v
	}
	st, err := h.svc.Readiness(r.Context(), p.Owner, minimum)
	if err != nil {
		h.log.ErrorContext(r.Context(), "memory: readiness failed", "owner", p.Owner, "err", err)
		writeError(w, http.StatusServiceUnavailable, "memory service unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ready":            st.Ready,
		"max_thread_count": st.MaxThreadCount,
		"valid_summary":    st.ValidSummary,
	})
}

// sectionJSON is one memory section as an agent's settings offer it:
// Description is the first line of its summary.
type sectionJSON struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// sections lists the caller's memory sections by name.
func (h *handler) sections(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	secs, err := h.svc.Sections(r.Context(), p.Owner)
	if err != nil {
		h.log.ErrorContext(r.Context(), "memory: list sections", "owner", p.Owner, "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	out := make([]sectionJSON, len(secs))
	for i, sec := range secs {
		out[i] = sectionJSON{Name: sec.Name, Description: sec.Description}
	}
	writeJSON(w, http.StatusOK, map[string]any{"sections": out})
}

// reset clears the caller's memory state and memory root while keeping their
// conversations and each session's memory mode.
func (h *handler) reset(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	err := h.svc.Reset(r.Context(), p.Owner)
	if errors.Is(err, memoryapp.ErrBusy) {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		h.log.ErrorContext(r.Context(), "memory: reset failed", "owner", p.Owner, "err", err)
		writeError(w, http.StatusServiceUnavailable, "memory service unavailable")
		return
	}
	w.WriteHeader(http.StatusNoContent)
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
	httpkit.WriteError(w, status, httpkit.StatusCode(status), msg)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	httpkit.WriteJSON(w, status, v)
}
