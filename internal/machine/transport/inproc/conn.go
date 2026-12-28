// Package inproc is the desktop's in-process daemon transport: an app.Conn
// that calls a machine/hostexec Executor directly, so the desktop's own host
// goes through the same holding, fencing and call path as any machine.
package inproc

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/machine/app"
	"github.com/mochyai/mochy/internal/machine/app/localroot"
	"github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/machine/hostexec"
	"github.com/mochyai/mochy/internal/machine/proto"
)

// conn is one in-process connection of epoch. Chunks the Executor sends
// are queued and handed to ReceiveFrame in order by one pump goroutine.
type conn struct {
	svc   *app.Service
	x     *hostexec.Executor
	id    kernel.MachineID
	ctx   context.Context
	stop  context.CancelFunc
	ready chan struct{} // closed once the Executor is attached under epoch

	mu     sync.Mutex
	epoch  domain.Epoch
	queue  []proto.Chunk
	more   chan struct{}
	closed bool
}

var _ app.Conn = (*conn)(nil)

func newConn(svc *app.Service, x *hostexec.Executor, id kernel.MachineID) *conn {
	ctx, stop := context.WithCancel(context.Background())
	return &conn{svc: svc, x: x, id: id, ctx: ctx, stop: stop, ready: make(chan struct{}), more: make(chan struct{}, 1)}
}

// attach binds the Executor to this connection once Connect gave epoch.
func (c *conn) attach(epoch domain.Epoch) {
	c.mu.Lock()
	c.epoch = epoch
	c.mu.Unlock()
	c.x.Attach(int64(epoch), proto.Current, c.enqueue)
	close(c.ready)
	go c.pump()
}

// enqueue is the Executor's Sender: it never blocks.
func (c *conn) enqueue(ch proto.Chunk) {
	c.mu.Lock()
	if !c.closed {
		c.queue = append(c.queue, ch)
	}
	c.mu.Unlock()
	select {
	case c.more <- struct{}{}:
	default:
	}
}

// pump delivers queued chunks in order. A chunk that cannot be stored is
// retried for up to deliverFor, then left unacked so the Executor resends it
// on the next attach; the connection's close ends the pump.
func (c *conn) pump() {
	for {
		c.mu.Lock()
		var ch *proto.Chunk
		if len(c.queue) > 0 {
			head := c.queue[0]
			ch = &head
		}
		c.mu.Unlock()
		if ch == nil {
			select {
			case <-c.more:
				continue
			case <-c.ctx.Done():
				return
			}
		}
		if !c.deliver(*ch) {
			return
		}
		c.mu.Lock()
		if len(c.queue) > 0 { // Close may have emptied it
			c.queue = c.queue[1:]
		}
		c.mu.Unlock()
	}
}

// deliverFor bounds the retries of one chunk, so a frame the server keeps
// refusing cannot block every other call on the connection.
const deliverFor = 5 * time.Second

func (c *conn) deliver(ch proto.Chunk) bool {
	f := domain.Frame{From: c.id, Epoch: domain.Epoch(ch.Epoch), CallID: domain.CallID(ch.ID), Seq: kernel.Seq(ch.Seq), Data: ch.Data, End: outcomeOf(ch.End)}
	backoff := 20 * time.Millisecond
	until := time.Now().Add(deliverFor)
	for c.svc.ReceiveFrame(c.ctx, c, f) != nil && time.Now().Before(until) {
		select {
		case <-time.After(backoff):
			backoff = min(2*backoff, time.Second)
		case <-c.ctx.Done():
			return false
		}
	}
	return true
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

// SendCall waits until the Executor is attached under this epoch, so no
// chunk of the call can leave on a superseded connection.
func (c *conn) SendCall(ctx context.Context, id domain.CallID, op domain.Op, h http.Header, epoch domain.Epoch, timeout time.Duration) error {
	select {
	case <-c.ready:
	case <-c.ctx.Done():
		return app.ErrConnClosed
	case <-ctx.Done():
		return ctx.Err()
	}
	if c.isClosed() {
		return app.ErrConnClosed
	}
	if pid, ok := localroot.PermitFromContext(ctx); ok {
		c.x.BindCall(string(id), pid)
	}
	c.x.Call(proto.Call{ID: string(id), Kind: string(op.Kind), Payload: op.Payload, Headers: h, Epoch: int64(epoch),
		TimeoutMS: max(timeout.Milliseconds(), 1)})
	return nil
}

func (c *conn) SendCancel(ctx context.Context, id domain.CallID) error {
	if c.isClosed() {
		return app.ErrConnClosed
	}
	c.x.Cancel(string(id))
	return nil
}

func (c *conn) Ack(ctx context.Context, id domain.CallID, seq kernel.Seq, drop bool) error {
	if c.isClosed() {
		return app.ErrConnClosed
	}
	c.x.Ack(int64(c.epoch), proto.Ack{ID: string(id), Seq: int64(seq), Drop: drop})
	return nil
}

// Close detaches the Executor from this epoch. The in-process daemon never
// reconnects by itself; a new Dial does.
func (c *conn) Close(app.CloseReason) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed, c.queue = true, nil
	epoch := c.epoch
	c.mu.Unlock()
	c.stop()
	if epoch != 0 {
		c.x.Detach(int64(epoch))
	}
	return nil
}

func (c *conn) isClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}
