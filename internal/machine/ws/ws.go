// Package ws is the WebSocket a daemon connects to. Each connection gets a
// fresh nonce, the daemon signs it with its machine key in its hello, and
// the machine and its owner come from the stored row, never from the
// hello. Before the signature is verified a message may be 64 KiB; after,
// the configured limit. The old client's protocol is not spoken: its path
// answers only that the client must be upgraded, so it keeps its key.
package ws

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/ratelimit"
	"github.com/mochyai/mochy/internal/machine/app"
	"github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/machine/proto"
)

// Config wires the handler. Zero durations and limits default.
type Config struct {
	Service *app.Service
	Clock   kernel.Clock
	// MaxMessageBytes is the largest message read once the daemon is
	// verified; it is at least proto.MinMessageBytes.
	MaxMessageBytes int64
	// PingInterval keeps the connection alive within ReadTimeout.
	PingInterval time.Duration
	// ConnectsPerMinute bounds new connections per address.
	ConnectsPerMinute int64
	Peers             httpkit.TrustedProxies
	Log               *slog.Logger
}

const (
	// ReadTimeout is how long either side waits for any message, a pong
	// included, before it takes the connection for dead.
	ReadTimeout       = 45 * time.Second
	handshakeTimeout  = 10 * time.Second
	writeTimeout      = 30 * time.Second
	defaultPing       = 20 * time.Second
	defaultConnects   = 60
	defaultMaxMessage = 32 << 20
)

// MessageLimit is the largest message a connection reads once its daemon
// is verified, given the configured max (zero or too small takes the
// default). A daemon reads no larger either, so it bounds a call frame.
func MessageLimit(max int64) int64 {
	if max < proto.MinMessageBytes {
		return defaultMaxMessage
	}
	return max
}

// Handler serves the daemon WebSocket and the old client's refusal.
func Handler(c Config) http.Handler {
	c.MaxMessageBytes = MessageLimit(c.MaxMessageBytes)
	if c.PingInterval <= 0 {
		c.PingInterval = defaultPing
	}
	if c.ConnectsPerMinute == 0 {
		c.ConnectsPerMinute = defaultConnects
	}
	h := &handler{c: c, connects: ratelimit.New(c.Clock, c.ConnectsPerMinute, time.Minute)}
	h.up = websocket.Upgrader{
		HandshakeTimeout: handshakeTimeout,
		// Browsers always send Origin, and the handler refuses it before the
		// upgrade: any request reaching here is a native client.
		CheckOrigin: func(r *http.Request) bool { return r.Header.Get("Origin") == "" },
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+proto.PathConnect, h.serve)
	mux.HandleFunc("GET "+legacyPath, h.legacy)
	return mux
}

type handler struct {
	c        Config
	up       websocket.Upgrader
	connects *ratelimit.Limiter
}

// upgrade refuses browsers and floods, then upgrades with the handshake's
// message limit.
func (h *handler) upgrade(w http.ResponseWriter, r *http.Request) (*websocket.Conn, bool) {
	if r.Header.Get("Origin") != "" {
		httpkit.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "browser origins are not allowed"})
		return nil, false
	}
	if !h.connects.Allow(h.c.Peers.ClientIP(r)) {
		httpkit.WriteJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many connection attempts"})
		return nil, false
	}
	ws, err := h.up.Upgrade(w, r, nil)
	if err != nil {
		return nil, false
	}
	ws.SetReadLimit(proto.HandshakeBytes)
	return ws, true
}

func (h *handler) serve(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.upgrade(w, r)
	if !ok {
		return
	}
	c := newConn(ws)
	// The goroutines a connection starts end with its handler: Disconnect
	// lets KeepHolding return and Close fails what Reconcile and
	// DispatchQueued still send, so the wait is short.
	var workers sync.WaitGroup
	defer workers.Wait()
	defer c.Close(app.CloseReconnect)
	ctx := r.Context()
	hello, epoch, err := h.handshake(ctx, c)
	if err != nil {
		h.c.Log.WarnContext(ctx, "machine: connect refused", "remote", h.c.Peers.ClientIP(r), "err", err)
		return
	}
	id := hello.Machine
	svc := h.c.Service
	defer func() {
		if err := svc.Disconnect(context.WithoutCancel(ctx), id, epoch); err != nil {
			h.c.Log.WarnContext(ctx, "machine: disconnect", "machine_id", id, "err", err)
		}
	}()
	c.ws.SetReadLimit(h.c.MaxMessageBytes)
	if err := c.welcome(proto.Welcome{Version: proto.Version(hello.Version), Epoch: int64(epoch), MaxMessageBytes: h.c.MaxMessageBytes}); err != nil {
		h.c.Log.WarnContext(ctx, "machine: welcome failed", "remote", h.c.Peers.ClientIP(r), "machine_id", id, "epoch", epoch, "err", err)
		return
	}
	h.c.Log.InfoContext(ctx, "machine: connected", "machine_id", id, "epoch", epoch)
	workers.Go(func() {
		// The holder key is gone (superseded, or this process stopped
		// itself): KeepHolding closed the connection, which ends the loop.
		_ = svc.KeepHolding(context.WithoutCancel(ctx), id, epoch) // only ErrLeaseLost ends it here; hint failures are logged inside
	})
	workers.Go(func() {
		bg := context.WithoutCancel(ctx)
		if err := svc.Reconcile(bg, id, epoch, hello.Open); err != nil {
			h.c.Log.WarnContext(ctx, "machine: reconcile", "machine_id", id, "err", err)
		}
		if err := svc.DispatchQueued(bg, id); err != nil {
			h.c.Log.WarnContext(ctx, "machine: dispatch queued", "machine_id", id, "err", err)
		}
	})
	stopPing := c.ping(h.c.PingInterval)
	defer stopPing()
	h.read(ctx, c, id, epoch)
	h.c.Log.InfoContext(ctx, "machine: disconnected", "machine_id", id, "epoch", epoch)
}

// handshake sends the challenge and admits the signed hello; a refusal is
// closed with its code here.
func (h *handler) handshake(ctx context.Context, c *conn) (domain.HelloFrame, domain.Epoch, error) {
	nonce, sup, err := h.c.Service.Challenge()
	if err != nil {
		c.Close(app.CloseUnavailable)
		return domain.HelloFrame{}, 0, err
	}
	err = c.write(proto.Message{Type: proto.TypeChallenge, Challenge: &proto.Challenge{Nonce: nonce.Value,
		Min: proto.Version(sup.Min), Max: proto.Version(sup.Max)}})
	if err != nil {
		return domain.HelloFrame{}, 0, err
	}
	m, err := c.read(handshakeTimeout)
	if err != nil {
		if errors.Is(err, proto.ErrMalformed) || errors.Is(err, proto.ErrVersion) {
			c.Close(app.CloseProtocol)
		}
		return domain.HelloFrame{}, 0, err
	}
	if m.Type != proto.TypeHello {
		c.Close(app.CloseProtocol)
		return domain.HelloFrame{}, 0, errors.New("machine: first message is not a hello")
	}
	hello, err := helloIn(m.Hello)
	if err != nil {
		c.Close(app.CloseProtocol)
		return domain.HelloFrame{}, 0, err
	}
	epoch, err := h.c.Service.Connect(ctx, c, domain.TransportWS, nonce, hello, m.Hello.Sig)
	if err != nil {
		c.Close(refusal(err))
		return domain.HelloFrame{}, 0, err
	}
	return hello, epoch, nil
}

// refusal is the close code of a refused hello. Only what the stored row
// or the signature says is revoked; anything else, a failing database
// above all, is unavailable, so the daemon never drops its key over it.
func refusal(err error) app.CloseReason {
	switch {
	case errors.Is(err, domain.ErrProtocolUnsupported):
		return app.CloseProtocol
	case errors.Is(err, domain.ErrBadSignature), errors.Is(err, domain.ErrMachineRevoked),
		errors.Is(err, domain.ErrWrongMachine), errors.Is(err, domain.ErrTransportMismatch):
		return app.CloseRevoked
	}
	return app.CloseUnavailable
}

// read hands body frames to the Service in order until the connection
// ends. A frame the Service could not store is not acked: the connection
// is closed unavailable and the daemon resends it after reconnecting.
func (h *handler) read(ctx context.Context, c *conn, id kernel.MachineID, epoch domain.Epoch) {
	for {
		m, err := c.read(ReadTimeout)
		switch {
		case errors.Is(err, proto.ErrMalformed), errors.Is(err, proto.ErrVersion):
			c.Close(app.CloseProtocol)
			return
		case err != nil:
			return
		}
		switch m.Type {
		case proto.TypeChunk:
			f := frameOf(id, epoch, m.Chunk)
			if err := h.c.Service.ReceiveFrame(ctx, c, f); err != nil && !errors.Is(err, domain.ErrBodyGap) {
				h.c.Log.WarnContext(ctx, "machine: frame not stored", "machine_id", id, "call", f.CallID, "err", err)
				c.Close(app.CloseUnavailable)
				return
			}
		case proto.TypeClose:
			return
		default:
			c.Close(app.CloseProtocol)
			return
		}
	}
}
