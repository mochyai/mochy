package wsterm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel/netdeadline"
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

type event struct {
	kind, code, message string
	exitCode            int
	drain               bool
}

// serve pumps the terminal session until the request context is cancelled,
// the shell exits, the peer disconnects, an error ends it, or it exceeds its
// idle timeout or maximum lifetime.
func (h *handler) serve(parent context.Context, conn *websocket.Conn, term *app.TerminalSession) {
	defer conn.Close()
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	conn.SetReadLimit(maxInputBytes)
	h.deadline(netdeadline.SetReadTimeout(conn, pongTimeout))
	conn.SetPongHandler(func(string) error { return netdeadline.SetReadTimeout(conn, pongTimeout) })

	output := make(chan []byte, outputQueueFrames)
	events := make(chan event, terminalEventsQueue)
	var last atomic.Int64
	last.Store(h.clk.Now().UnixNano())
	go h.readSocket(ctx, conn, term, events, &last)
	go h.readOutput(ctx, term, output, events, &last)

	ready, err := json.Marshal(serverMessage{Type: "ready"})
	if err != nil {
		h.log.ErrorContext(ctx, "wsterm: marshal ready failed", "err", err)
		return
	}
	h.deadline(netdeadline.SetWriteTimeout(conn, writeTimeout))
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
			h.deadline(netdeadline.SetWriteTimeout(conn, writeTimeout))
			if err := conn.WriteMessage(websocket.BinaryMessage, data); err != nil {
				return
			}
		case e := <-events:
			if e.drain && !h.drainOutput(conn, output) {
				return
			}
			h.writeEvent(conn, e)
			return
		case <-ping.C:
			if err := term.CheckAccess(ctx); err != nil {
				if errors.Is(err, app.ErrSandboxLocked) {
					h.writeEvent(conn, event{kind: "error", code: "sandbox_locked", message: err.Error()})
				} else {
					h.log.WarnContext(ctx, "wsterm: recheck access", "err", err)
				}
				return
			}
			if err := netdeadline.WriteControlTimeout(conn, websocket.PingMessage, nil, pingWriteDeadline); err != nil {
				return
			}
		case <-idle.C:
			if h.clk.Now().Sub(time.Unix(0, last.Load())) >= idleTimeout {
				h.writeEvent(conn, event{kind: "error", code: "terminal_idle_timeout", message: "terminal was idle for too long"})
				return
			}
		case <-lifetime.C:
			h.writeEvent(conn, event{kind: "error", code: "terminal_lifetime_exceeded", message: "terminal maximum lifetime reached"})
			return
		}
	}
}

func (h *handler) drainOutput(conn *websocket.Conn, output <-chan []byte) bool {
	for {
		select {
		case data := <-output:
			h.deadline(netdeadline.SetWriteTimeout(conn, writeTimeout))
			if err := conn.WriteMessage(websocket.BinaryMessage, data); err != nil {
				return false
			}
		default:
			return true
		}
	}
}

func (h *handler) deadline(err error) {
	if err != nil {
		h.log.Debug("wsterm: terminal deadline", "err", err)
	}
}

func (h *handler) readSocket(ctx context.Context, conn *websocket.Conn, term execenv.Terminal, events chan<- event, last *atomic.Int64) {
	defer func() {
		if rec := recover(); rec != nil {
			h.log.ErrorContext(ctx, "wsterm: panic reading socket", "panic", rec)
			send(ctx, events, event{kind: "error", code: "terminal_write_failed", message: "terminal input could not be written"})
		}
	}()
	for {
		kind, data, err := conn.ReadMessage()
		if err != nil {
			send(ctx, events, event{kind: "disconnect"})
			return
		}
		last.Store(h.clk.Now().UnixNano())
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

func (h *handler) readOutput(ctx context.Context, term execenv.Terminal, output chan<- []byte, events chan<- event, last *atomic.Int64) {
	defer func() {
		if rec := recover(); rec != nil {
			h.log.ErrorContext(ctx, "wsterm: panic reading terminal", "panic", rec)
			send(ctx, events, event{kind: "error", code: "terminal_read_failed", message: "terminal output could not be read"})
		}
	}()
	buf := make([]byte, outputFrameBytes)
	for {
		n, err := term.Read(buf)
		if n > 0 {
			last.Store(h.clk.Now().UnixNano())
			frame := append([]byte(nil), buf[:n]...)
			select {
			case output <- frame:
			case <-ctx.Done():
				return
			default:
				wait := h.backpressureTimeout
				if wait <= 0 {
					wait = backpressureTimeout
				}
				timer := time.NewTimer(wait)
				select {
				case output <- frame:
					timer.Stop()
				case <-ctx.Done():
					timer.Stop()
					return
				case <-timer.C:
					send(ctx, events, event{kind: "error", code: "output_backpressure", message: "terminal output exceeded the browser read rate"})
					return
				}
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

func exitEvent(ctx context.Context, term execenv.Terminal) event {
	unknown := event{kind: "error", code: "terminal_exit_unknown", message: "terminal closed before its exit status was available", drain: true}
	tw := term.Waiter()
	if tw == nil {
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

func (h *handler) writeEvent(conn *websocket.Conn, e event) {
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
	data, err := json.Marshal(m)
	if err != nil {
		h.log.Error("wsterm: marshal server event failed", "err", err)
		return
	}
	h.deadline(netdeadline.SetWriteTimeout(conn, writeTimeout))
	if err := conn.WriteMessage(websocket.TextMessage, data); err != nil {
		return
	}
	if err := netdeadline.WriteControlTimeout(conn, websocket.CloseMessage, websocket.FormatCloseMessage(code, reason), closeFrameWait); err != nil {
		h.log.Debug("wsterm: terminal close frame", "err", err)
	}
}
