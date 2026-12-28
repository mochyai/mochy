// Package httpapi is capture's HTTP entry: GET/PUT /experience/consent for the
// caller's recording switch, and (when capture storage is wired) the per-turn
// client upload plus the admin's recording list, raw gzip bundle download and
// annotation routes.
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
	"unicode"

	captureapp "github.com/mochyai/mochy/internal/capture/app"
	"github.com/mochyai/mochy/internal/capture/domain"
	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
)

const (
	// maxConsentBytes bounds the consent switch PUT body.
	maxConsentBytes = 4096
	// maxTurnBytes bounds one client turn upload.
	maxTurnBytes = 20 << 20
	// maxAnnotationBytes bounds an annotation body.
	maxAnnotationBytes = 64 << 10
)

var (
	errAdmin           = errors.New("admin access required")
	errUnauthenticated = errors.New("unauthenticated")
)

// Services are the capture use cases registered by Register. Consent is always
// mounted (GET/PUT /experience/consent). Upload and Recordings are mounted
// when Upload is non-nil; Clock is used for annotation timestamps.
type Services struct {
	Consent    *captureapp.Consent
	Upload     *captureapp.UploadTurn
	Recordings captureapp.Recordings
	Clock      kernel.Clock
	Log        *slog.Logger
}

type handler struct {
	consent    *captureapp.Consent
	upload     *captureapp.UploadTurn
	recordings captureapp.Recordings
	clock      kernel.Clock
	log        *slog.Logger
}

// Register adds capture's HTTP routes to mux. The request ctx must carry the
// Principal identity's middleware put there.
func Register(mux *http.ServeMux, s Services) {
	log := s.Log
	if log == nil {
		log = slog.Default()
	}
	clock := s.Clock
	if clock == nil && s.Upload != nil {
		clock = s.Upload.Clock
	}
	if clock == nil {
		clock = wallclock.Clock{}
	}
	h := &handler{
		consent:    s.Consent,
		upload:     s.Upload,
		recordings: s.Recordings,
		clock:      clock,
		log:        log,
	}
	mux.HandleFunc("GET /experience/consent", h.getConsent)
	mux.HandleFunc("PUT /experience/consent", h.putConsent)
	if h.upload != nil {
		mux.HandleFunc("PUT /experience/turns/{turn_id}", h.uploadTurn)
		mux.HandleFunc("GET /experience/recordings", h.admin(h.list))
		mux.HandleFunc("GET /experience/recordings/{id}/bundle", h.admin(h.bundle))
		mux.HandleFunc("PATCH /experience/recordings/{id}", h.admin(h.annotate))
	}
}

type consentResponse struct {
	Enabled bool `json:"enabled"`
}

func (h *handler) getConsent(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	v, err := h.consent.Get(r.Context(), p)
	if err != nil {
		h.log.ErrorContext(r.Context(), "capture: read consent", "owner", p.Owner, "err", err)
		jsonError(w, http.StatusInternalServerError, errors.New("internal error"))
		return
	}
	writeJSON(w, http.StatusOK, consentResponse{Enabled: v.On})
}

func (h *handler) putConsent(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if err := decodeStrict(w, r.Body, maxConsentBytes, &body); err != nil {
		jsonError(w, http.StatusBadRequest, errors.New("invalid consent: "+err.Error()))
		return
	}
	if body.Enabled == nil {
		jsonError(w, http.StatusBadRequest, errors.New("invalid consent: enabled is required"))
		return
	}
	v, err := h.consent.Set(r.Context(), p, *body.Enabled)
	if err != nil {
		h.log.ErrorContext(r.Context(), "capture: save consent", "owner", p.Owner, "err", err)
		jsonError(w, http.StatusInternalServerError, errors.New("internal error"))
		return
	}
	writeJSON(w, http.StatusOK, consentResponse{Enabled: v.On})
}

// admin answers 403 before the route reads query params, body or store;
// the use cases check RequireAdmin again.
func (h *handler) admin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if identity.RequireAdmin(r.Context()) != nil {
			jsonError(w, http.StatusForbidden, errAdmin)
			return
		}
		next(w, r)
	}
}

// uploadTurn: 400 means the turn is permanently unreadable, 503 means
// retry the same turn, 200 settles it.
func (h *handler) uploadTurn(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	turnID, err := domain.ParseTurnID(r.PathValue("turn_id"))
	if err != nil {
		jsonError(w, http.StatusBadRequest, errors.New("turn id must be a UUID"))
		return
	}
	var t captureapp.Turn
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxTurnBytes)).Decode(&t); err != nil {
		jsonError(w, http.StatusBadRequest, captureapp.ErrInvalidTurn)
		return
	}
	res, err := h.upload.Do(r.Context(), p, turnID, t)
	switch {
	case errors.Is(err, captureapp.ErrInvalidTurn):
		jsonError(w, http.StatusBadRequest, captureapp.ErrInvalidTurn)
		return
	case err != nil:
		h.log.ErrorContext(r.Context(), "capture: turn not stored", "owner", p.Owner, "turn", turnID, "err", err)
		for _, e := range []error{captureapp.ErrConsentUnavailable, captureapp.ErrOwnershipUnavailable, captureapp.ErrStoreUnavailable} {
			if errors.Is(err, e) {
				jsonError(w, http.StatusServiceUnavailable, e)
				return
			}
		}
		jsonError(w, http.StatusInternalServerError, errors.New("internal error"))
		return
	}
	if len(res.Rejected) > 0 {
		h.log.WarnContext(r.Context(), "capture: upload rejected events", "owner", p.Owner, "turn", turnID, "rejected", res.Rejected)
	}
	writeJSON(w, http.StatusOK, res)
}

type recordingPage struct {
	Items      []domain.Capture `json:"items"`
	NextCursor string           `json:"next_cursor,omitempty"`
}

func (h *handler) list(w http.ResponseWriter, r *http.Request) {
	q, err := captureQuery(r)
	if err != nil {
		jsonError(w, http.StatusBadRequest, err)
		return
	}
	rows, next, err := h.recordings.List(r.Context(), q)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	page := recordingPage{Items: rows}
	if next != nil {
		cursor, err := kernel.EncodePageCursor(next)
		if err != nil {
			h.fail(w, r, err)
			return
		}
		page.NextCursor = cursor
	}
	writeJSON(w, http.StatusOK, page)
}

func (h *handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, identity.ErrNotAdmin):
		jsonError(w, http.StatusForbidden, errAdmin)
	case errors.Is(err, domain.ErrCaptureNotFound):
		jsonError(w, http.StatusNotFound, domain.ErrCaptureNotFound)
	default:
		h.log.ErrorContext(r.Context(), "capture: recordings request failed", "path", r.URL.Path, "err", err)
		jsonError(w, http.StatusInternalServerError, errors.New("internal error"))
	}
}

func captureQuery(r *http.Request) (domain.CaptureQuery, error) {
	v := r.URL.Query()
	q := domain.CaptureQuery{
		ID: v.Get("id"), Source: v.Get("source"), RunID: v.Get("run"),
		ThreadID: v.Get("thread"), UserID: v.Get("user"), Model: v.Get("model"),
	}
	if raw := v.Get("regression"); raw != "" {
		regression, err := strconv.ParseBool(raw)
		if err != nil {
			return q, errors.New("regression must be true or false")
		}
		q.Regression = &regression
	}
	if raw := v.Get("errors_only"); raw != "" {
		errorsOnly, err := strconv.ParseBool(raw)
		if err != nil {
			return q, errors.New("errors_only must be true or false")
		}
		q.ErrorsOnly = errorsOnly
	}
	for _, t := range []struct {
		name string
		dst  *time.Time
	}{{"from", &q.From}, {"to", &q.To}} {
		if raw := v.Get(t.name); raw != "" {
			at, err := time.Parse(time.RFC3339Nano, raw)
			if err != nil {
				return q, errors.New(t.name + " must be an RFC 3339 time")
			}
			*t.dst = at
		}
	}
	if raw := v.Get("limit"); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil || limit <= 0 {
			return q, errors.New("limit must be a positive number")
		}
		q.Limit = limit
	}
	if raw := v.Get("cursor"); raw != "" {
		var cursor domain.CaptureCursor
		if kernel.DecodePageCursor(raw, &cursor) != nil {
			return q, errors.New("invalid cursor")
		}
		q.After = &cursor
	}
	return q, nil
}

// bundle streams the stored gzip bytes verbatim; the client decodes them.
func (h *handler) bundle(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	body, err := h.recordings.Bundle(r.Context(), id)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	defer body.Close()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Encoding", "gzip")
	if r.URL.Query().Get("download") == "1" {
		w.Header().Set("Content-Disposition", `attachment; filename="`+downloadName(id)+`.json"`)
	}
	if _, err := io.Copy(w, body); err != nil {
		// Headers are out: abort so the client sees a failed transfer, not a
		// truncated bundle.
		h.log.WarnContext(r.Context(), "capture: bundle aborted", "recording", id, "err", err)
		panic(http.ErrAbortHandler)
	}
}

func downloadName(id string) string {
	out := []rune(id)
	for i, r := range out {
		if !(r == '-' || r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r))) {
			out[i] = '-'
		}
	}
	return "experience-" + string(out)
}

func (h *handler) annotate(w http.ResponseWriter, r *http.Request) {
	var p struct {
		Name       string `json:"name"`
		Notes      string `json:"notes"`
		Regression bool   `json:"regression"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxAnnotationBytes)).Decode(&p); err != nil {
		jsonError(w, http.StatusBadRequest, errors.New("invalid annotation"))
		return
	}
	if err := h.recordings.Annotate(r.Context(), r.PathValue("id"), p.Name, p.Notes, p.Regression); err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"updated_at": h.clock.Now().UTC()})
}

func principal(w http.ResponseWriter, r *http.Request) (kernel.Principal, bool) {
	p, ok := identity.PrincipalFrom(r.Context())
	if !ok || p.Owner == "" {
		jsonError(w, http.StatusUnauthorized, errUnauthenticated)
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

func jsonError(w http.ResponseWriter, status int, err error) {
	httpkit.WriteError(w, status, httpkit.StatusCode(status), err.Error())
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	httpkit.WriteJSON(w, status, v)
}
