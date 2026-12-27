// Package ws serves the browser client-executor WebSocket and lease REST
// endpoints (/v1/client-executors/ws, /v1/client-executors/{id}/lease,
// DELETE /v1/client-executors/{id}).
package ws

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/mochyai/mochy/internal/clientexec/app"
	"github.com/mochyai/mochy/internal/clientexec/domain"
	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/netdeadline"
)

const (
	requestBodyKind  byte = 1
	responseBodyKind byte = 2
	uuidBytes             = 16
	binaryPrefixLen       = 1 + uuidBytes

	defaultPingInterval = 25 * time.Second
	readTimeout         = 90 * time.Second
	writeTimeout        = 10 * time.Second
	maxControlBody      = 4096
)

// Config configures the browser executor HTTP and WebSocket endpoints.
type Config struct {
	Service        *app.Service
	AllowedOrigins []string
	Clock          kernel.Clock
	PingInterval   time.Duration
	Log            *slog.Logger
}

// RegisterRest registers the lease renewal and revocation REST endpoints on
// the authenticated /api REST mux.
func RegisterRest(mux *http.ServeMux, cfg Config) {
	if cfg.Service == nil {
		return
	}
	h := newHandler(cfg)
	mux.HandleFunc("POST /v1/client-executors/{id}/lease", h.renewLease)
	mux.HandleFunc("DELETE /v1/client-executors/{id}", h.revokeLease)
}

// RegisterStream registers the browser executor WebSocket endpoint on the
// authenticated /api stream mux.
func RegisterStream(mux *http.ServeMux, cfg Config) {
	if cfg.Service == nil {
		return
	}
	h := newHandler(cfg)
	mux.HandleFunc("GET /v1/client-executors/ws", h.serveWS)
}

type handler struct {
	svc          *app.Service
	allowed      []string
	clock        kernel.Clock
	pingInterval time.Duration
	log          *slog.Logger
	upgrader     websocket.Upgrader
}

func newHandler(cfg Config) *handler {
	log := cfg.Log
	if log == nil {
		log = slog.Default()
	}
	ping := cfg.PingInterval
	if ping <= 0 {
		ping = defaultPingInterval
	}
	allowed := append([]string(nil), cfg.AllowedOrigins...)
	h := &handler{
		svc:          cfg.Service,
		allowed:      allowed,
		clock:        cfg.Clock,
		pingInterval: ping,
		log:          log,
	}
	h.upgrader = websocket.Upgrader{
		ReadBufferSize:  domain.MaxChunkBytes + binaryPrefixLen,
		WriteBufferSize: domain.MaxChunkBytes + binaryPrefixLen,
		CheckOrigin: func(r *http.Request) bool {
			return checkOrigin(r, h.allowed)
		},
	}
	return h
}

// checkOrigin verifies the browser's Sec-Fetch-Site and Origin headers against
// the configured AllowedOrigins allowlist.
func checkOrigin(r *http.Request, allowed []string) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	fetchSite := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")))
	if origin != "" {
		return domain.ValidateOrigin(origin, allowed)
	}
	switch fetchSite {
	case "same-origin":
		return true
	case "cross-site", "same-site":
		return false
	default:
		// Non-browser clients without Origin/Sec-Fetch-Site headers are permitted
		// only when no explicit browser origin restriction is violated.
		return len(allowed) == 0
	}
}

type leaseBody struct {
	ClientInstanceID string `json:"client_instance_id"`
}

func decodeInstanceBody(r *http.Request) (domain.InstanceID, error) {
	var in leaseBody
	dec := json.NewDecoder(io.LimitReader(r.Body, maxControlBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return "", domain.ErrInvalidRequest
	}
	id := strings.TrimSpace(in.ClientInstanceID)
	if id == "" || len(id) > 128 {
		return "", domain.ErrInvalidRequest
	}
	return domain.InstanceID(id), nil
}

func (h *handler) renewLease(w http.ResponseWriter, r *http.Request) {
	p, ok := identity.PrincipalFrom(r.Context())
	if !ok || p.Owner == "" {
		httpkit.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthenticated"})
		return
	}
	execID := domain.ExecutorID(strings.TrimSpace(r.PathValue("id")))
	instanceID, err := decodeInstanceBody(r)
	if execID == "" || err != nil {
		httpkit.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	if err := h.svc.RenewLease(r.Context(), p.Owner, execID, instanceID); err != nil {
		if errors.Is(err, domain.ErrExecutorNotFound) {
			httpkit.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "executor_not_found"})
			return
		}
		h.log.WarnContext(r.Context(), "clientexec: renew lease", "executor_id", execID, "err", err)
		httpkit.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal_error"})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) revokeLease(w http.ResponseWriter, r *http.Request) {
	p, ok := identity.PrincipalFrom(r.Context())
	if !ok || p.Owner == "" {
		httpkit.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthenticated"})
		return
	}
	execID := domain.ExecutorID(strings.TrimSpace(r.PathValue("id")))
	instanceID, err := decodeInstanceBody(r)
	if execID == "" || err != nil {
		httpkit.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	if err := h.svc.Revoke(r.Context(), p.Owner, execID, instanceID); err != nil {
		h.log.WarnContext(r.Context(), "clientexec: revoke lease", "executor_id", execID, "err", err)
		httpkit.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal_error"})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) serveWS(w http.ResponseWriter, r *http.Request) {
	p, ok := identity.PrincipalFrom(r.Context())
	if !ok || p.Owner == "" {
		httpkit.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthenticated"})
		return
	}
	instanceID := domain.InstanceID(strings.TrimSpace(r.URL.Query().Get("client_instance_id")))
	if instanceID == "" || len(instanceID) > 128 {
		httpkit.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "client_instance_id is required"})
		return
	}
	if !checkOrigin(r, h.allowed) {
		httpkit.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "origin_not_allowed"})
		return
	}
	rawConn, err := h.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	conn := &wsConn{raw: rawConn, log: h.log}
	wsCtx, cancel := context.WithCancel(r.Context())
	defer cancel()

	lease, err := h.svc.Attach(wsCtx, p.Owner, instanceID, conn)
	if err != nil {
		_ = rawConn.Close() // closing rejected upgrade socket
		return
	}
	defer func() {
		cancel()
		cleanCtx, cleanCancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
		defer cleanCancel()
		h.svc.Detach(cleanCtx, p.Owner, lease.ExecutorID)
		conn.Close()
	}()

	rawConn.SetReadLimit(domain.MaxChunkBytes + binaryPrefixLen + 4096)
	if err := netdeadline.SetReadTimeout(rawConn, readTimeout); err != nil {
		return
	}
	rawConn.SetPongHandler(func(string) error {
		return netdeadline.SetReadTimeout(rawConn, readTimeout)
	})

	if err := conn.writeJSON(readyMessage{
		Type:                  "ready",
		ExecutorID:            string(lease.ExecutorID),
		ClientInstanceID:      string(lease.InstanceID),
		LeaseExpiresInSeconds: int(domain.LeaseTTL / time.Second),
		MaxConcurrency:        h.svc.MaxConcurrency(),
		MaxChunkBytes:         domain.MaxChunkBytes,
	}); err != nil {
		return
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		defer h.recoverPanic(wsCtx, "pump-remote")
		h.svc.PumpRemote(wsCtx, p.Owner, lease.ExecutorID)
	}()
	go func() {
		defer wg.Done()
		defer h.recoverPanic(wsCtx, "ping-loop")
		h.pingLoop(wsCtx, conn)
	}()

	h.readLoop(wsCtx, rawConn, lease.ExecutorID)
	cancel()
	conn.Close()
	wg.Wait()
}

func (h *handler) recoverPanic(ctx context.Context, where string) {
	if r := recover(); r != nil {
		h.log.ErrorContext(ctx, "clientexec: panic in ws goroutine", "where", where, "panic", r)
	}
}

func (h *handler) pingLoop(ctx context.Context, conn *wsConn) {
	for {
		timer := h.clock.NewTimer(h.pingInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C():
		}
		if err := conn.writeJSON(map[string]string{"type": "ping"}); err != nil {
			conn.Close()
			return
		}
	}
}

func (h *handler) readLoop(ctx context.Context, raw *websocket.Conn, execID domain.ExecutorID) {
	for {
		msgType, data, err := raw.ReadMessage()
		if err != nil {
			return
		}
		if err := netdeadline.SetReadTimeout(raw, readTimeout); err != nil {
			return
		}
		switch msgType {
		case websocket.TextMessage:
			h.handleText(execID, data)
		case websocket.BinaryMessage:
			h.handleBinary(execID, data)
		}
		if ctx.Err() != nil {
			return
		}
	}
}

type incomingMessage struct {
	Type      string              `json:"type"`
	RequestID string              `json:"request_id"`
	Status    int                 `json:"status"`
	Headers   map[string][]string `json:"headers"`
	Code      string              `json:"code"`
	Message   string              `json:"message"`
}

func (h *handler) handleText(execID domain.ExecutorID, data []byte) {
	var msg incomingMessage
	if err := json.Unmarshal(data, &msg); err != nil {
		return
	}
	callID := domain.CallID(msg.RequestID)
	switch msg.Type {
	case "http_response_start":
		hdr := make(http.Header, len(msg.Headers))
		for k, vals := range msg.Headers {
			for _, v := range vals {
				hdr.Add(k, v)
			}
		}
		h.svc.OnResponseHead(execID, callID, domain.ResponseHead{Status: msg.Status, Header: hdr})
	case "http_response_end":
		h.svc.OnResponseEnd(execID, callID)
	case "error":
		h.svc.OnCallError(execID, callID, msg.Code, msg.Message)
	case "pong":
	}
}

func (h *handler) handleBinary(execID domain.ExecutorID, data []byte) {
	if len(data) < binaryPrefixLen || data[0] != responseBodyKind {
		return
	}
	var idBytes [uuidBytes]byte
	copy(idBytes[:], data[1:binaryPrefixLen])
	callID := domain.CallID(domain.FormatUUID(idBytes))
	h.svc.OnResponseChunk(execID, callID, data[binaryPrefixLen:])
}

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

type wsConn struct {
	raw       *websocket.Conn
	log       *slog.Logger
	writeMu   sync.Mutex
	closeOnce sync.Once
}

var _ app.LocalConn = (*wsConn)(nil)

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

func (c *wsConn) SendCall(ctx context.Context, callID domain.CallID, spec domain.CallSpec) error {
	idBytes, ok := domain.ParseUUID(string(callID))
	if !ok {
		return fmt.Errorf("%w: invalid call id", domain.ErrInvalidRequest)
	}
	method := strings.ToUpper(spec.Method)
	headers := make(map[string][]string, len(spec.Header))
	for k, vals := range spec.Header {
		headers[k] = append([]string(nil), vals...)
	}
	if err := c.writeJSON(executeHTTPMessage{
		Type:           "execute_http",
		RequestID:      string(callID),
		Method:         method,
		URL:            spec.URL,
		AllowedBaseURL: spec.AllowedBaseURL,
		Headers:        headers,
		TimeoutMs:      spec.Timeout.Milliseconds(),
	}); err != nil {
		return err
	}
	if method == http.MethodGet || method == http.MethodHead {
		return nil
	}
	for off := 0; off < len(spec.Body); off += domain.MaxChunkBytes {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		end := min(off+domain.MaxChunkBytes, len(spec.Body))
		frame := make([]byte, binaryPrefixLen+(end-off))
		frame[0] = requestBodyKind
		copy(frame[1:binaryPrefixLen], idBytes[:])
		copy(frame[binaryPrefixLen:], spec.Body[off:end])
		if err := c.writeBinary(frame); err != nil {
			return err
		}
	}
	return c.writeJSON(map[string]string{
		"type":       "request_body_end",
		"request_id": string(callID),
	})
}

func (c *wsConn) CancelCall(callID domain.CallID) {
	if err := c.writeJSON(map[string]string{
		"type":       "cancel",
		"request_id": string(callID),
	}); err != nil {
		c.log.Debug("clientexec: send cancel failed", "call_id", callID, "err", err)
	}
}

func (c *wsConn) Close() {
	c.closeOnce.Do(func() {
		if err := netdeadline.WriteControlTimeout(c.raw, websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), 2*time.Second); err != nil {
			c.log.Debug("clientexec: close control frame failed", "err", err)
		}
		if err := c.raw.Close(); err != nil {
			c.log.Debug("clientexec: close socket failed", "err", err)
		}
	})
}
