package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/mochyai/mochy/internal/host/hostui"
	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/identity"
)

const (
	// hostUIMaxDownload bounds a file the page hands over to keep, such as an
	// exported conversation image or a previewed file.
	hostUIMaxDownload = 64 << 20
	// hostUIMaxBody bounds the JSON action requests.
	hostUIMaxBody = 16 << 10
)

type hostUIHandler struct {
	screen *hostui.Screen // nil serves none
	log    *slog.Logger
}

// RegisterHostUI adds the host-screen routes over screen to mux (nil serves
// none: GET answers {"available":false} and every action answers 404). log
// defaults to slog.Default() when nil.
func RegisterHostUI(mux *http.ServeMux, screen *hostui.Screen, log *slog.Logger) {
	if log == nil {
		log = slog.Default()
	}
	h := &hostUIHandler{screen: screen, log: log}
	mux.HandleFunc("GET /host-ui", h.get)
	mux.HandleFunc("POST /host-ui/open", h.open)
	mux.HandleFunc("POST /host-ui/downloads", h.save)
	mux.HandleFunc("POST /host-ui/notifications", h.notify)
	mux.HandleFunc("POST /host-ui/notifications/access", h.request)
	mux.HandleFunc("POST /host-ui/reveal", h.reveal)
	mux.HandleFunc("POST /host-ui/open-path", h.openPath)
}

// get answers {"available", "notifications"}; notifications, present only
// when available, is the host's access: "default", "granted", "denied" or
// "unsupported". A failed read of it degrades to unsupported so links,
// downloads and file actions stay available.
func (h *hostUIHandler) get(w http.ResponseWriter, r *http.Request) {
	if !hostUISignedIn(w, r) {
		return
	}
	if h.screen == nil {
		writeJSON(w, http.StatusOK, map[string]any{"available": false})
		return
	}
	a, err := h.screen.NotificationAccess(r.Context())
	if err != nil {
		h.log.WarnContext(r.Context(), "hostui: notification access", "err", err)
		a = hostui.AccessUnsupported
	}
	writeJSON(w, http.StatusOK, map[string]any{"available": true, "notifications": a})
}

// open answers POST {"url"} with 204 once the host's browser was asked to
// open it.
func (h *hostUIHandler) open(w http.ResponseWriter, r *http.Request) {
	var body struct {
		URL string `json:"url"`
	}
	if !h.ready(w, r, &body) {
		return
	}
	h.done(w, r, h.screen.OpenURL(r.Context(), body.URL))
}

// save keeps the request body in the host's downloads folder as a file
// named like ?name=.
func (h *hostUIHandler) save(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r, nil) {
		return
	}
	err := h.screen.SaveDownload(r.Context(), r.URL.Query().Get("name"), http.MaxBytesReader(w, r.Body, hostUIMaxDownload))
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		hostUIWriteError(w, http.StatusRequestEntityTooLarge, "file too large")
		return
	}
	h.done(w, r, err)
}

// notify answers POST {"title", "body", "tag", "path"} with 204 once the
// notification is posted.
func (h *hostUIHandler) notify(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Title string `json:"title"`
		Body  string `json:"body"`
		Tag   string `json:"tag"`
		Path  string `json:"path"`
	}
	if !h.ready(w, r, &body) {
		return
	}
	h.done(w, r, h.screen.Notify(r.Context(), hostui.Notice{Title: body.Title, Body: body.Body, Tag: body.Tag, Path: body.Path}))
}

// request asks the person at the host to let notifications through and
// answers {"notifications"} with their choice.
func (h *hostUIHandler) request(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r, nil) {
		return
	}
	a, err := h.screen.RequestNotificationAccess(r.Context())
	if err != nil {
		h.done(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]hostui.Access{"notifications": a})
}

// reveal answers POST {"path"} with 204 once the file manager shows it.
func (h *hostUIHandler) reveal(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Path string `json:"path"`
	}
	if !h.ready(w, r, &body) {
		return
	}
	h.done(w, r, h.screen.Reveal(r.Context(), body.Path))
}

// openPath answers POST {"path"} with 204 once its default application
// was asked to open it.
func (h *hostUIHandler) openPath(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Path string `json:"path"`
	}
	if !h.ready(w, r, &body) {
		return
	}
	h.done(w, r, h.screen.OpenPath(r.Context(), body.Path))
}

// ready is true for a signed-in caller of a server with a screen whose
// JSON body, when v is set, decodes strictly into v; otherwise the answer
// is written.
func (h *hostUIHandler) ready(w http.ResponseWriter, r *http.Request, v any) bool {
	if !hostUISignedIn(w, r) {
		return false
	}
	if h.screen == nil {
		hostUIWriteError(w, http.StatusNotFound, "no host screen")
		return false
	}
	if v == nil {
		return true
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, hostUIMaxBody))
	if err == nil {
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if err = dec.Decode(v); err == nil {
			var extra any
			if !errors.Is(dec.Decode(&extra), io.EOF) {
				err = errors.New("trailing data")
			}
		}
	}
	if err != nil {
		hostUIWriteError(w, http.StatusBadRequest, "invalid request body")
		return false
	}
	return true
}

// done answers 204, or the error's status.
func (h *hostUIHandler) done(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, hostui.ErrRequest):
		hostUIWriteError(w, http.StatusBadRequest, err.Error())
	default:
		h.log.ErrorContext(r.Context(), "hostui: request failed", "method", r.Method, "path", r.URL.Path, "err", err)
		hostUIWriteError(w, http.StatusInternalServerError, "host screen failed")
	}
}

func hostUISignedIn(w http.ResponseWriter, r *http.Request) bool {
	if p, ok := identity.PrincipalFrom(r.Context()); !ok || p.Owner == "" {
		hostUIWriteError(w, http.StatusUnauthorized, "authentication required")
		return false
	}
	return true
}

func hostUIWriteError(w http.ResponseWriter, status int, msg string) {
	httpkit.WriteError(w, status, httpkit.StatusCode(status), msg)
}
