package ws

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/mochyai/mochy/internal/clientexec/app"
	"github.com/mochyai/mochy/internal/clientexec/domain"
	"github.com/mochyai/mochy/internal/kernel/netdeadline"
)

type readyMessage struct {
	Type                  string `json:"type"`
	ExecutorID            string `json:"executor_id"`
	ClientInstanceID      string `json:"client_instance_id"`
	LeaseExpiresInSeconds int    `json:"lease_expires_in_seconds"`
	MaxConcurrency        int    `json:"max_concurrency"`
	MaxChunkBytes         int    `json:"max_chunk_bytes"`
}

type executeHTTPMessage struct {
	Type           string              `json:"type"`
	RequestID      string              `json:"request_id"`
	Method         string              `json:"method"`
	URL            string              `json:"url"`
	AllowedBaseURL string              `json:"allowed_base_url"`
	Headers        map[string][]string `json:"headers"`
	TimeoutMs      int64               `json:"timeout_ms"`
}

type sendState struct {
	cancelWanted bool
}

type wsConn struct {
	raw       *websocket.Conn
	log       *slog.Logger
	ready     chan struct{}
	readyOnce sync.Once
	closed    chan struct{}
	closeOnce sync.Once
	writeMu   sync.Mutex
	stateMu   sync.Mutex
	inFlight  map[domain.CallID]*sendState
}

var _ app.LocalConn = (*wsConn)(nil)

func newWSConn(raw *websocket.Conn, log *slog.Logger) *wsConn {
	return &wsConn{
		raw:      raw,
		log:      log,
		ready:    make(chan struct{}),
		closed:   make(chan struct{}),
		inFlight: map[domain.CallID]*sendState{},
	}
}

func (c *wsConn) markReady() {
	c.readyOnce.Do(func() { close(c.ready) })
}

func (c *wsConn) isClosed() bool {
	select {
	case <-c.closed:
		return true
	default:
		return false
	}
}

func (c *wsConn) writeJSON(v any) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if err := netdeadline.SetWriteTimeout(c.raw, writeTimeout); err != nil {
		return err
	}
	return c.raw.WriteJSON(v)
}

func (c *wsConn) writeBinary(frame []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if err := netdeadline.SetWriteTimeout(c.raw, writeTimeout); err != nil {
		return err
	}
	return c.raw.WriteMessage(websocket.BinaryMessage, frame)
}

func (c *wsConn) writeCancel(callID domain.CallID) {
	if err := c.writeJSON(map[string]string{
		"type":       "cancel",
		"request_id": string(callID),
	}); err != nil {
		c.log.Debug("clientexec: send cancel failed", "call_id", callID, "err", err)
	}
}

func (c *wsConn) SendCall(ctx context.Context, callID domain.CallID, spec domain.CallSpec) (bool, error) {
	idBytes, ok := domain.ParseUUID(string(callID))
	if !ok {
		return false, fmt.Errorf("%w: invalid call id", domain.ErrInvalidRequest)
	}
	st := &sendState{}
	c.stateMu.Lock()
	if c.isClosed() {
		c.stateMu.Unlock()
		return false, domain.ErrExecutorClosed
	}
	c.inFlight[callID] = st
	c.stateMu.Unlock()

	removed := false
	cleanup := func() {
		if removed {
			return
		}
		c.stateMu.Lock()
		delete(c.inFlight, callID)
		c.stateMu.Unlock()
		removed = true
	}
	defer cleanup()

	select {
	case <-c.ready:
	case <-c.closed:
		return false, domain.ErrExecutorClosed
	case <-ctx.Done():
		return false, ctx.Err()
	}

	method := strings.ToUpper(spec.Method)
	headers := make(map[string][]string, len(spec.Header))
	for k, vals := range spec.Header {
		headers[k] = append([]string(nil), vals...)
	}

	c.writeMu.Lock()
	c.stateMu.Lock()
	canceledEarly := st.cancelWanted
	c.stateMu.Unlock()
	if canceledEarly {
		c.writeMu.Unlock()
		return false, context.Canceled
	}
	if c.isClosed() {
		c.writeMu.Unlock()
		return false, domain.ErrExecutorClosed
	}
	if ctx.Err() != nil {
		c.writeMu.Unlock()
		return false, ctx.Err()
	}
	if err := netdeadline.SetWriteTimeout(c.raw, writeTimeout); err != nil {
		c.writeMu.Unlock()
		return false, err
	}
	err := c.raw.WriteJSON(executeHTTPMessage{
		Type:           "execute_http",
		RequestID:      string(callID),
		Method:         method,
		URL:            spec.URL,
		AllowedBaseURL: spec.AllowedBaseURL,
		Headers:        headers,
		TimeoutMs:      spec.Timeout.Milliseconds(),
	})
	c.writeMu.Unlock()
	if err != nil {
		return true, err
	}

	sendCancelIfWanted := func() bool {
		c.stateMu.Lock()
		wanted := st.cancelWanted
		if wanted {
			st.cancelWanted = false
		}
		c.stateMu.Unlock()
		if wanted {
			c.writeCancel(callID)
			return true
		}
		return false
	}

	if sendCancelIfWanted() {
		return true, context.Canceled
	}

	if method != http.MethodGet && method != http.MethodHead {
		for off := 0; off < len(spec.Body); off += domain.MaxChunkBytes {
			if sendCancelIfWanted() {
				return true, context.Canceled
			}
			if ctx.Err() != nil {
				c.writeCancel(callID)
				return true, ctx.Err()
			}
			end := min(off+domain.MaxChunkBytes, len(spec.Body))
			frame := make([]byte, binaryPrefixLen+(end-off))
			frame[0] = requestBodyKind
			copy(frame[1:binaryPrefixLen], idBytes[:])
			copy(frame[binaryPrefixLen:], spec.Body[off:end])
			if err := c.writeBinary(frame); err != nil {
				return true, err
			}
		}
		if sendCancelIfWanted() {
			return true, context.Canceled
		}
		if err := c.writeJSON(map[string]string{
			"type":       "request_body_end",
			"request_id": string(callID),
		}); err != nil {
			return true, err
		}
	}

	c.stateMu.Lock()
	wanted := st.cancelWanted
	delete(c.inFlight, callID)
	removed = true
	c.stateMu.Unlock()
	if wanted {
		c.writeCancel(callID)
	}
	return true, nil
}

func (c *wsConn) CancelCall(callID domain.CallID) {
	c.stateMu.Lock()
	if c.isClosed() {
		c.stateMu.Unlock()
		return
	}
	if st, ok := c.inFlight[callID]; ok {
		st.cancelWanted = true
		c.stateMu.Unlock()
		return
	}
	c.stateMu.Unlock()

	select {
	case <-c.ready:
	case <-c.closed:
		return
	}
	c.writeCancel(callID)
}

func (c *wsConn) Close() {
	c.closeWithCode(websocket.CloseNormalClosure, "")
}

func (c *wsConn) closeWithCode(code int, reason string) {
	c.closeOnce.Do(func() {
		close(c.closed)
		if err := netdeadline.WriteControlTimeout(c.raw, websocket.CloseMessage,
			websocket.FormatCloseMessage(code, reason), 2*time.Second); err != nil {
			c.log.Debug("clientexec: close control frame failed", "err", err)
		}
		if err := c.raw.Close(); err != nil {
			c.log.Debug("clientexec: close socket failed", "err", err)
		}
	})
}
