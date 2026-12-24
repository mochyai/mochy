package containers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	envapp "github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/execenv"
)

// The old terminal protocol and limits.
const (
	terminalProtocol    = "terminal.v1"
	minCols, maxCols    = 2, 500
	minRows, maxRows    = 1, 300
	maxInputBytes       = 64 << 10
	outputFrameBytes    = 32 << 10
	outputQueueFrames   = 32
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

type clientMessage struct {
	Type string `json:"type"`
	Cols uint   `json:"cols"`
	Rows uint   `json:"rows"`
}

type serverMessage struct {
	Type     string `json:"type"`
	Code     string `json:"code,omitempty"`
	Message  string `json:"message,omitempty"`
	ExitCode *int   `json:"exitCode,omitempty"`
}

// event ends a session: the shell's exit, an error to report, or the
// browser gone (disconnect, nothing to write). drain marks terminal-side ends
// whose queued output frames must be flushed before the closing text event.
type event struct {
	kind, code, message string
	exitCode            int
	drain               bool
}

func (d *deps) terminal(w http.ResponseWriter, r *http.Request) {
	if !websocket.IsWebSocketUpgrade(r) {
		apiError(w, http.StatusBadRequest, "websocket_required", "terminal requires a WebSocket connection")
		return
	}
	if !hasProtocol(r.Header.Get("Sec-WebSocket-Protocol"), terminalProtocol) {
		apiError(w, http.StatusBadRequest, "unsupported_terminal_protocol", "terminal.v1 subprotocol is required")
		return
	}
	if !d.originAllowed(r) {
		apiError(w, http.StatusForbidden, "forbidden_origin", "terminal origin is not allowed")
		return
	}
	cols, rows, err := parseSize(r)
	if err != nil {
		apiError(w, http.StatusBadRequest, "invalid_terminal_size", err.Error())
		return
	}
	p, ok := principal(w, r)
	if !ok {
		return
	}
	term, release, err := d.envs.OpenTerminal(r.Context(), p, r.PathValue("id"), uint16(rows), uint16(cols))
	if err != nil {
		d.terminalError(w, err)
		return
	}
	defer release()
	defer func() {
		if err := term.Close(); err != nil {
			d.log.Warn("compat: terminal cleanup failed", "container_id", r.PathValue("id"), "err", err)
		}
	}()
	up := websocket.Upgrader{ReadBufferSize: upgradeBufferBytes, WriteBufferSize: upgradeBufferBytes,
		Subprotocols: []string{terminalProtocol}, CheckOrigin: d.originAllowed}
	conn, err := up.Upgrade(w, r, nil)
	if err != nil {
		return // the upgrader answered the client
	}
	d.serve(r.Context(), conn, term)
}

// serve pumps the session until the request context is cancelled, the shell
// exits, the browser leaves, an error ends it, it sits idle, or it outlives
// its lifetime.
func (d *deps) serve(parent context.Context, conn *websocket.Conn, term *envapp.TerminalSession) {
	defer conn.Close()
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	conn.SetReadLimit(maxInputBytes)
	d.deadline(conn.SetReadDeadline(time.Now().Add(pongTimeout)))
	conn.SetPongHandler(func(string) error { return conn.SetReadDeadline(time.Now().Add(pongTimeout)) })

	output := make(chan []byte, outputQueueFrames)
	events := make(chan event, terminalEventsQueue)
	var last atomic.Int64
	last.Store(time.Now().UnixNano())
	go readSocket(ctx, conn, term, events, &last)
	go readOutput(ctx, term.Terminal, output, events, &last)

	ready, _ := json.Marshal(serverMessage{Type: "ready"}) // a fixed struct, always marshals
	d.deadline(conn.SetWriteDeadline(time.Now().Add(writeTimeout)))
	if err := conn.WriteMessage(websocket.TextMessage, ready); err != nil {
		return
	}
	ping, idle, lifetime := time.NewTicker(pingInterval), time.NewTicker(idleCheck), time.NewTimer(maxLifetime)
	defer ping.Stop()
	defer idle.Stop()
	defer lifetime.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case data := <-output:
			d.deadline(conn.SetWriteDeadline(time.Now().Add(writeTimeout)))
			if err := conn.WriteMessage(websocket.BinaryMessage, data); err != nil {
				return
			}
		case e := <-events:
			if e.drain && !d.drainOutput(conn, output) {
				return
			}
			d.writeEvent(conn, e)
			return
		case <-ping.C:
			if err := term.CheckAccess(ctx); err != nil {
				if errors.Is(err, envapp.ErrSandboxLocked) {
					d.writeEvent(conn, event{kind: "error", code: "sandbox_locked", message: err.Error()})
				} else {
					d.log.WarnContext(ctx, "compat: terminal recheck access", "err", err)
				}
				return
			}
			if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(pingWriteDeadline)); err != nil {
				return
			}
		case <-idle.C:
			if time.Since(time.Unix(0, last.Load())) >= idleTimeout {
				d.writeEvent(conn, event{kind: "error", code: "terminal_idle_timeout", message: "terminal was idle for too long"})
				return
			}
		case <-lifetime.C:
			d.writeEvent(conn, event{kind: "error", code: "terminal_lifetime_exceeded", message: "terminal maximum lifetime reached"})
			return
		}
	}
}

// drainOutput flushes buffered terminal output before a terminal-side closing event.
func (d *deps) drainOutput(conn *websocket.Conn, output <-chan []byte) bool {
	for {
		select {
		case data := <-output:
			d.deadline(conn.SetWriteDeadline(time.Now().Add(writeTimeout)))
			if err := conn.WriteMessage(websocket.BinaryMessage, data); err != nil {
				return false
			}
		default:
			return true
		}
	}
}

// deadline logs a failed deadline set; the write or read after it fails
// on its own and ends the session.
func (d *deps) deadline(err error) {
	if err != nil {
		d.log.Debug("compat: terminal deadline", "err", err)
	}
}

func readSocket(ctx context.Context, conn *websocket.Conn, term execenv.Terminal, events chan<- event, last *atomic.Int64) {
	for {
		kind, data, err := conn.ReadMessage()
		if err != nil {
			send(ctx, events, event{kind: "disconnect"})
			return
		}
		last.Store(time.Now().UnixNano())
		switch kind {
		case websocket.BinaryMessage:
			if _, err := term.Write(data); err != nil {
				send(ctx, events, event{kind: "error", code: "terminal_write_failed", message: "terminal input could not be written"})
				return
			}
		case websocket.TextMessage:
			var m clientMessage
			if err := json.Unmarshal(data, &m); err != nil || m.Type != "resize" || !validSize(m.Cols, m.Rows) {
				send(ctx, events, event{kind: "error", code: "invalid_terminal_message", message: "invalid terminal control message"})
				return
			}
			if err := term.Resize(ctx, uint16(m.Rows), uint16(m.Cols)); err != nil {
				send(ctx, events, event{kind: "error", code: "terminal_resize_failed", message: "terminal could not be resized"})
				return
			}
		default:
			send(ctx, events, event{kind: "error", code: "invalid_terminal_message", message: "unsupported terminal message type"})
			return
		}
	}
}

// readOutput forwards the terminal's output; a browser that reads slower
// than the queue holds ends the session rather than blocking the shell.
func readOutput(ctx context.Context, term execenv.Terminal, output chan<- []byte, events chan<- event, last *atomic.Int64) {
	buf := make([]byte, outputFrameBytes)
	for {
		n, err := term.Read(buf)
		if n > 0 {
			last.Store(time.Now().UnixNano())
			select {
			case output <- append([]byte(nil), buf[:n]...):
			case <-ctx.Done():
				return
			default:
				send(ctx, events, event{kind: "error", code: "output_backpressure", message: "terminal output exceeded the browser read rate"})
				return
			}
		}
		if err == nil {
			continue
		}
		if !errors.Is(err, io.EOF) {
			send(ctx, events, event{kind: "error", code: "terminal_read_failed", message: "terminal output could not be read", drain: true})
			return
		}
		if ctx.Err() != nil {
			return
		}
		send(ctx, events, exitEvent(ctx, term))
		return
	}
}

// exitEvent is the shell's exit once the terminal ended.
func exitEvent(ctx context.Context, term execenv.Terminal) event {
	unknown := event{kind: "error", code: "terminal_exit_unknown", message: "terminal closed before its exit status was available", drain: true}
	tw, ok := term.(execenv.TerminalWaiter)
	if !ok {
		return unknown
	}
	ctx, cancel := context.WithTimeout(ctx, exitStatusWait)
	defer cancel()
	code, err := tw.Wait(ctx)
	if err != nil {
		return unknown
	}
	return event{kind: "exit", exitCode: code, drain: true}
}

func send(ctx context.Context, events chan<- event, e event) {
	select {
	case events <- e:
	case <-ctx.Done():
	}
}

// writeEvent sends the last message and the close: 1000 "exit" after an
// exit, 1013 with the code after an error.
func (d *deps) writeEvent(conn *websocket.Conn, e event) {
	if e.kind == "disconnect" {
		return
	}
	m := serverMessage{Type: e.kind, Code: e.code, Message: e.message}
	code, reason := websocket.CloseNormalClosure, e.kind
	if e.kind == "exit" {
		m.ExitCode = &e.exitCode
	} else {
		code, reason = websocket.CloseTryAgainLater, e.code
	}
	data, _ := json.Marshal(m) // a fixed struct, always marshals
	d.deadline(conn.SetWriteDeadline(time.Now().Add(writeTimeout)))
	if err := conn.WriteMessage(websocket.TextMessage, data); err != nil {
		return
	}
	if err := conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, reason), time.Now().Add(closeFrameWait)); err != nil {
		d.log.Debug("compat: terminal close frame", "err", err)
	}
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

// originAllowed: an Origin is required, and its host is the request's own
// or the origin is one the deployment names (the old frontend and base
// URLs).
func (d *deps) originAllowed(r *http.Request) bool {
	origin := strings.TrimRight(strings.TrimSpace(r.Header.Get("Origin")), "/")
	if origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil || u.Scheme == "" || u.Host == "" || u.User != nil {
		return false
	}
	return strings.EqualFold(u.Host, r.Host) || d.origins[origin]
}

// terminalError is the old writeTerminalError.
func (d *deps) terminalError(w http.ResponseWriter, err error) {
	var denied *envapp.ErrSandboxDenied
	switch {
	case errors.Is(err, envapp.ErrSandboxLocked):
		apiError(w, http.StatusForbidden, "sandbox_locked", err.Error())
	case errors.Is(err, envapp.ErrUnknownEnvironment), errors.Is(err, execenv.ErrNotFound):
		apiError(w, http.StatusNotFound, "container_not_found", "container not found")
	case errors.As(err, &denied):
		apiError(w, http.StatusForbidden, "forbidden", "access denied")
	case errors.Is(err, envapp.ErrSandboxNotRunning):
		apiError(w, http.StatusConflict, "container_not_running", "container is not running")
	case errors.Is(err, envapp.ErrTerminalLimit):
		apiError(w, http.StatusTooManyRequests, "terminal_limit_reached", "too many active terminal sessions")
	case errors.Is(err, execenv.ErrNoShell):
		apiError(w, http.StatusUnprocessableEntity, "shell_not_found", "container has no supported interactive shell")
	case errors.Is(err, execenv.ErrUnsupported):
		apiError(w, http.StatusNotImplemented, "terminal_unavailable", "interactive terminal is unavailable")
	default:
		d.log.Error("compat: open terminal", "err", err)
		apiError(w, http.StatusInternalServerError, "terminal_error", "terminal could not be opened")
	}
}
