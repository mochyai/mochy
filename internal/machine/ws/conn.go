package ws

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/netdeadline"
	"github.com/mochyai/mochy/internal/machine/app"
	"github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/machine/proto"
)

// conn is one daemon connection: the app.Conn the Service holds.
type conn struct {
	ws *websocket.Conn
	mu sync.Mutex // one writer at a time
	// ready closes once the welcome is out: no call may reach the daemon
	// before it knows its epoch.
	ready  chan struct{}
	closed chan struct{}
	once   sync.Once
}

var _ app.Conn = (*conn)(nil)

func newConn(ws *websocket.Conn) *conn {
	c := &conn{ws: ws, ready: make(chan struct{}), closed: make(chan struct{})}
	ws.SetPongHandler(func(string) error { return netdeadline.SetReadTimeout(ws, ReadTimeout) })
	return c
}

func (c *conn) write(m proto.Message) error {
	b, err := proto.Marshal(m)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	select {
	case <-c.closed:
		return app.ErrConnClosed
	default:
	}
	if err := netdeadline.SetWriteTimeout(c.ws, writeTimeout); err != nil {
		return err
	}
	return c.ws.WriteMessage(websocket.TextMessage, b)
}

func (c *conn) welcome(w proto.Welcome) error {
	if err := c.write(proto.Message{Type: proto.TypeWelcome, Welcome: &w}); err != nil {
		return err
	}
	close(c.ready)
	return nil
}

func (c *conn) send(ctx context.Context, m proto.Message) error {
	select {
	case <-c.ready:
	case <-c.closed:
		return app.ErrConnClosed
	case <-ctx.Done():
		return ctx.Err()
	}
	return c.write(m)
}

func (c *conn) SendCall(ctx context.Context, id domain.CallID, op domain.Op, headers http.Header, epoch domain.Epoch, timeout time.Duration) error {
	return c.send(ctx, proto.Message{Type: proto.TypeCall, Call: &proto.Call{ID: string(id), Kind: string(op.Kind),
		Payload: op.Payload, Headers: headers, Epoch: int64(epoch), TimeoutMS: max(timeout.Milliseconds(), 1)}})
}

func (c *conn) SendCancel(ctx context.Context, id domain.CallID) error {
	return c.send(ctx, proto.Message{Type: proto.TypeCancel, Cancel: &proto.Cancel{ID: string(id)}})
}

func (c *conn) Ack(ctx context.Context, id domain.CallID, seq kernel.Seq, drop bool) error {
	return c.send(ctx, proto.Message{Type: proto.TypeAck, Ack: &proto.Ack{ID: string(id), Seq: int64(seq), Drop: drop}})
}

// closeCodes are the wire codes of the Service's close reasons.
var closeCodes = map[app.CloseReason]proto.CloseCode{
	app.CloseReconnect: proto.CloseReconnect, app.CloseSuperseded: proto.CloseReplaced,
	app.CloseRevoked: proto.CloseRevoked, app.CloseProtocol: proto.CloseProtocol,
	app.CloseUnavailable: proto.CloseUnavailable,
}

// Close tells the daemon why, then closes. It never waits long: a writer
// stuck on a slow peer is cut off first. Later writes are ErrConnClosed.
func (c *conn) Close(r app.CloseReason) error {
	c.once.Do(func() {
		close(c.closed)
		if !c.mu.TryLock() {
			_ = netdeadline.SetWriteTimeout(c.ws.NetConn(), 0) // best-effort immediate wakeup of a stuck writer
			c.mu.Lock()
		}
		if b, err := proto.Marshal(proto.Message{Type: proto.TypeClose, Close: &proto.Close{Code: closeCodes[r]}}); err == nil {
			_ = netdeadline.SetWriteTimeout(c.ws, time.Second) // best-effort close frame deadline
			_ = c.ws.WriteMessage(websocket.TextMessage, b)    // best-effort close frame
		}
		c.mu.Unlock()
		_ = c.ws.Close()
	})
	return nil
}

// read waits up to timeout for one message.
func (c *conn) read(timeout time.Duration) (proto.Message, error) {
	if err := netdeadline.SetReadTimeout(c.ws, timeout); err != nil {
		return proto.Message{}, err
	}
	typ, data, err := c.ws.ReadMessage()
	if err != nil {
		return proto.Message{}, err
	}
	if typ != websocket.TextMessage {
		return proto.Message{}, fmt.Errorf("%w: binary message", proto.ErrMalformed)
	}
	return proto.Unmarshal(data)
}

// ping keeps the connection alive until stop or Close.
func (c *conn) ping(every time.Duration) (stop func()) {
	done := make(chan struct{})
	go func() {
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-c.closed:
				return
			case <-t.C:
				if netdeadline.WriteControlTimeout(c.ws, websocket.PingMessage, nil, writeTimeout) != nil {
					return
				}
			}
		}
	}()
	return sync.OnceFunc(func() { close(done) })
}

// helloIn is a hello as the Service reads it; ids are checked here.
func helloIn(h *proto.Hello) (domain.HelloFrame, error) {
	id, err := kernel.ParseID[kernel.MachineID](h.MachineID)
	if err != nil {
		return domain.HelloFrame{}, fmt.Errorf("%w: machine id", proto.ErrMalformed)
	}
	open := make([]domain.CallID, 0, len(h.Open))
	for _, s := range h.Open {
		cid, err := kernel.ParseID[domain.CallID](s)
		if err != nil {
			return domain.HelloFrame{}, fmt.Errorf("%w: open call id", proto.ErrMalformed)
		}
		open = append(open, cid)
	}
	return domain.HelloFrame{Machine: id, Version: domain.ProtocolVersion(h.Version),
		Capabilities: domain.Capabilities(h.Capabilities), Meta: domain.Metadata(h.Meta), Open: open}, nil
}

// frameOf is a daemon chunk as the Service receives it from machine id at
// epoch: the connection's own, never what the chunk says.
func frameOf(id kernel.MachineID, epoch domain.Epoch, ch *proto.Chunk) domain.Frame {
	return domain.Frame{From: id, Epoch: epoch, CallID: domain.CallID(ch.ID), Seq: kernel.Seq(ch.Seq),
		Data: ch.Data, End: outcomeOf(ch.End)}
}

// outcomeOf maps the daemon's End; the server decides every other outcome.
func outcomeOf(e *proto.End) *domain.Outcome {
	if e == nil {
		return nil
	}
	var o domain.Outcome
	switch e.Outcome {
	case proto.OutcomeCompleted:
		o = domain.Completed()
	case proto.OutcomeCancelled:
		o = domain.Cancelled(domain.CancelRequested)
	case proto.OutcomeTimedOut:
		o = domain.TimedOut()
	default:
		o = domain.OpFailed(e.Detail)
	}
	return &o
}

// legacyPath is the old client's WebSocket.
const legacyPath = "/machine/v1/connect"

// legacy answers the old client in its own words that this server does not
// speak its protocol: its challenge, then, whatever it answers, a close
// with reason "protocol". The old client then stops, keeps its key and
// tells its user to reinstall from Settings → Devices.
func (h *handler) legacy(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.upgrade(w, r)
	if !ok {
		return
	}
	defer ws.Close()
	nonce := make([]byte, 32)
	if _, err := rand.Read(nonce); err != nil {
		return
	}
	_ = netdeadline.SetWriteTimeout(ws, handshakeTimeout) // best-effort legacy handshake write deadline
	if err := ws.WriteJSON(map[string]any{"type": "challenge", "nonce": nonce}); err != nil {
		return
	}
	_ = netdeadline.SetReadTimeout(ws, handshakeTimeout) // best-effort legacy handshake read deadline
	var ce *websocket.CloseError
	if _, _, err := ws.ReadMessage(); errors.As(err, &ce) {
		return // it went away
	}
	_ = ws.WriteJSON(map[string]string{"type": "close", "reason": "protocol"})
	h.c.Log.WarnContext(r.Context(), "machine: an old client connected; it must be upgraded",
		"remote", h.c.Peers.ClientIP(r))
}
