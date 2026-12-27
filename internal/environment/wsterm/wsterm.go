// Package wsterm serves interactive container terminals over WebSocket
// (GET /environments/{id}/terminal using the terminal.v1 subprotocol).
// host mounts it behind stream authentication and drain so server shutdown
// and session revocation tear down open shells and release terminal slots.
package wsterm

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
)

const (
	terminalProtocol    = "terminal.v1"
	minCols, maxCols    = 2, 500
	minRows, maxRows    = 1, 300
	maxInputBytes       = 64 << 10
	outputFrameBytes    = 32 << 10
	outputQueueFrames   = 32
	backpressureTimeout = 30 * time.Second
	pingInterval        = 25 * time.Second
	pongTimeout         = 60 * time.Second
	writeTimeout        = 10 * time.Second
	idleTimeout         = 30 * time.Minute
	idleCheck           = time.Minute
	maxLifetime         = 4 * time.Hour
	exitStatusWait      = 2 * time.Second
	closeFrameWait      = 2 * time.Second
	pingWriteDeadline   = 5 * time.Second
	upgradeBufferBytes  = 32 << 10
	terminalEventsQueue = 3
)

// Config wires the terminal WebSocket handler.
type Config struct {
	Environments    *app.UserEnvironments
	TerminalOrigins []string
	Clock           kernel.Clock
	Log             *slog.Logger
}

// Register adds GET /environments/{id}/terminal to mux. Without Environments
// it registers nothing.
func Register(mux *http.ServeMux, c Config) {
	if c.Environments == nil {
		return
	}
	clk := c.Clock
	if clk == nil {
		clk = wallclock.Clock{}
	}
	log := c.Log
	if log == nil {
		log = slog.Default()
	}
	origins := make(map[string]bool, len(c.TerminalOrigins))
	for _, o := range c.TerminalOrigins {
		if trimmed := strings.TrimRight(strings.TrimSpace(o), "/"); trimmed != "" {
			origins[strings.ToLower(trimmed)] = true
		}
	}
	h := &handler{
		envs:                c.Environments,
		origins:             origins,
		clk:                 clk,
		log:                 log,
		backpressureTimeout: backpressureTimeout,
	}
	mux.HandleFunc("GET /environments/{id}/terminal", h.terminal)
}

type handler struct {
	envs                *app.UserEnvironments
	origins             map[string]bool
	clk                 kernel.Clock
	log                 *slog.Logger
	backpressureTimeout time.Duration
}

func (h *handler) terminal(w http.ResponseWriter, r *http.Request) {
	if !websocket.IsWebSocketUpgrade(r) {
		apiError(w, http.StatusBadRequest, "websocket_required", "terminal requires a WebSocket connection")
		return
	}
	if !hasProtocol(r.Header.Get("Sec-WebSocket-Protocol"), terminalProtocol) {
		apiError(w, http.StatusBadRequest, "unsupported_terminal_protocol", "terminal.v1 subprotocol is required")
		return
	}
	if !h.originAllowed(r) {
		apiError(w, http.StatusForbidden, "forbidden_origin", "terminal origin is not allowed")
		return
	}
	cols, rows, err := parseSize(r)
	if err != nil {
		apiError(w, http.StatusBadRequest, "invalid_terminal_size", err.Error())
		return
	}
	p, ok := identity.PrincipalFrom(r.Context())
	if !ok {
		apiError(w, http.StatusUnauthorized, "unauthorized", "unauthenticated")
		return
	}
	term, release, err := h.envs.OpenTerminal(r.Context(), p, r.PathValue("id"), uint16(rows), uint16(cols))
	if err != nil {
		h.terminalError(w, r, err)
		return
	}
	defer release()
	defer func() {
		if err := term.Close(); err != nil {
			h.log.WarnContext(r.Context(), "wsterm: terminal cleanup failed", "environment_id", r.PathValue("id"), "err", err)
		}
	}()
	up := websocket.Upgrader{
		ReadBufferSize:  upgradeBufferBytes,
		WriteBufferSize: upgradeBufferBytes,
		Subprotocols:    []string{terminalProtocol},
		CheckOrigin:     h.originAllowed,
	}
	conn, err := up.Upgrade(w, r, nil)
	if err != nil {
		return // upgrader already wrote the HTTP response
	}
	h.serve(r.Context(), conn, term)
}

func parseSize(r *http.Request) (cols, rows uint, err error) {
	c, err := strconv.ParseUint(r.URL.Query().Get("cols"), 10, 16)
	if err != nil {
		return 0, 0, fmt.Errorf("cols must be an integer between %d and %d", minCols, maxCols)
	}
	rw, err := strconv.ParseUint(r.URL.Query().Get("rows"), 10, 16)
	if err != nil {
		return 0, 0, fmt.Errorf("rows must be an integer between %d and %d", minRows, maxRows)
	}
	if !validSize(uint(c), uint(rw)) {
		return 0, 0, errors.New("terminal size is outside the allowed range")
	}
	return uint(c), uint(rw), nil
}

func validSize(cols, rows uint) bool {
	return cols >= minCols && cols <= maxCols && rows >= minRows && rows <= maxRows
}

func hasProtocol(header, protocol string) bool {
	for _, p := range strings.Split(header, ",") {
		if strings.TrimSpace(p) == protocol {
			return true
		}
	}
	return false
}

// originAllowed validates the WebSocket Origin header: Fetch Metadata
// (Sec-Fetch-Site) is checked first when present; without it (e.g. older
// browsers), it falls back to matching the request's own scheme+host or one of
// the configured public deployment origins.
func (h *handler) originAllowed(r *http.Request) bool {
	origin := strings.TrimRight(strings.TrimSpace(r.Header.Get("Origin")), "/")
	if origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil ||
		u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	canonical := strings.ToLower(u.Scheme + "://" + u.Host)
	reqScheme := "http"
	if r.TLS != nil {
		reqScheme = "https"
	}
	if s, hasSecFetch := r.Header["Sec-Fetch-Site"]; hasSecFetch {
		if len(s) == 1 && s[0] == "same-origin" &&
			(h.origins[canonical] || (strings.EqualFold(u.Host, r.Host) && (u.Scheme == reqScheme || (r.TLS == nil && u.Scheme == "https")))) {
			return true
		}
		return h.origins[canonical]
	}
	return (u.Scheme == reqScheme && strings.EqualFold(u.Host, r.Host)) || h.origins[canonical]
}

func (h *handler) terminalError(w http.ResponseWriter, r *http.Request, err error) {
	var denied *app.ErrSandboxDenied
	switch {
	case errors.Is(err, app.ErrUnknownEnvironment), errors.Is(err, execenv.ErrNotFound):
		apiError(w, http.StatusNotFound, "container_not_found", "container not found")
	case errors.Is(err, app.ErrSandboxLocked):
		apiError(w, http.StatusForbidden, "sandbox_locked", err.Error())
	case errors.As(err, &denied):
		apiError(w, http.StatusForbidden, "forbidden", "access denied")
	case errors.Is(err, app.ErrSandboxNotRunning):
		apiError(w, http.StatusConflict, "container_not_running", "container is not running")
	case errors.Is(err, domain.ErrWorldBusy):
		apiError(w, http.StatusConflict, "world_busy", "environment is busy")
	case errors.Is(err, app.ErrTerminalLimit):
		apiError(w, http.StatusTooManyRequests, "terminal_limit_reached", "too many active terminal sessions")
	case errors.Is(err, execenv.ErrNoShell):
		apiError(w, http.StatusUnprocessableEntity, "shell_not_found", "container has no supported interactive shell")
	case errors.Is(err, execenv.ErrOffline):
		apiError(w, http.StatusConflict, "machine_offline", "machine is offline")
	case errors.Is(err, execenv.ErrUnsupported):
		apiError(w, http.StatusNotImplemented, "terminal_unavailable", "interactive terminal is unavailable")
	default:
		h.log.ErrorContext(r.Context(), "wsterm: open terminal", "err", err)
		apiError(w, http.StatusInternalServerError, "terminal_error", "terminal could not be opened")
	}
}

func apiError(w http.ResponseWriter, status int, code, message string) {
	httpkit.WriteError(w, status, code, message)
}
