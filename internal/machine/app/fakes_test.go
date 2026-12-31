package app_test

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/machine/app"
	"github.com/mochyai/mochy/internal/machine/domain"
)

// bus is an in-process Wakeups: signals merge, never carry facts.
type bus struct {
	mu   sync.Mutex
	subs map[string]map[chan struct{}]bool
}

func newBus() *bus { return &bus{subs: map[string]map[chan struct{}]bool{}} }

func (b *bus) Subscribe(_ context.Context, topic string) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.subs[topic] == nil {
		b.subs[topic] = map[chan struct{}]bool{}
	}
	b.subs[topic][ch] = true
	return ch, func() { b.mu.Lock(); delete(b.subs[topic], ch); b.mu.Unlock() }
}

func (b *bus) publish(topic string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch := range b.subs[topic] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// clock is a settable application clock; a timer fires when Set passes it.
type clock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*timer
}

type timer struct {
	c    *clock
	at   time.Time
	ch   chan time.Time
	done bool
}

func (t *timer) C() <-chan time.Time { return t.ch }

func (t *timer) Stop() bool {
	t.c.mu.Lock()
	defer t.c.mu.Unlock()
	was := !t.done
	t.done = true
	return was
}

func (c *clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }

func (c *clock) NewTimer(d time.Duration) kernel.Timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &timer{c: c, at: c.now.Add(d), ch: make(chan time.Time, 1)}
	c.timers = append(c.timers, t)
	c.fire()
	return t
}

func (c *clock) Set(now time.Time) { c.mu.Lock(); defer c.mu.Unlock(); c.now = now; c.fire() }

func (c *clock) fire() {
	for _, t := range c.timers {
		if !t.done && !c.now.Before(t.at) {
			t.done = true
			t.ch <- c.now
		}
	}
}

// conn is a fake daemon connection; onCall plays the daemon.
type conn struct {
	mu      sync.Mutex
	calls   []sentCall
	cancels []domain.CallID
	acks    []ack
	closed  app.CloseReason
	onCall  func(sentCall)
	// sendGate, when set, holds every SendCall until it is closed; sent is told
	// of each call first.
	sendGate chan struct{}
	sent     chan domain.CallID
	// cancelGate, when set, holds every SendCancel until it is closed, as
	// a silent connection would; cancelled is told of each one first.
	cancelGate chan struct{}
	cancelled  chan domain.CallID
	// cancelErr is what SendCancel returns once the gate, if any, opens.
	cancelErr error
	// sendErr, when set, is what SendCall returns without taking the call.
	sendErr error
}

type sentCall struct {
	ID      domain.CallID
	Op      domain.Op
	Headers http.Header
	Epoch   domain.Epoch
	Timeout time.Duration
}

type ack struct {
	ID   domain.CallID
	Seq  kernel.Seq
	Drop bool
}

func (c *conn) SendCall(_ context.Context, id domain.CallID, op domain.Op, h http.Header, e domain.Epoch, timeout time.Duration) error {
	c.mu.Lock()
	if c.closed != 0 {
		c.mu.Unlock()
		return app.ErrConnClosed
	}
	if c.sendErr != nil {
		c.mu.Unlock()
		return c.sendErr
	}
	sc := sentCall{ID: id, Op: op, Headers: h, Epoch: e, Timeout: timeout}
	c.calls = append(c.calls, sc)
	on, gate, told := c.onCall, c.sendGate, c.sent
	c.mu.Unlock()
	if told != nil {
		told <- id
	}
	if gate != nil {
		<-gate
	}
	if on != nil {
		go on(sc)
	}
	return nil
}

func (c *conn) SendCancel(_ context.Context, id domain.CallID) error {
	c.mu.Lock()
	c.cancels = append(c.cancels, id)
	gate, told := c.cancelGate, c.cancelled
	c.mu.Unlock()
	if told != nil {
		told <- id
	}
	if gate != nil {
		<-gate
	}
	return c.cancelErr
}

func (c *conn) Ack(_ context.Context, id domain.CallID, seq kernel.Seq, drop bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.acks = append(c.acks, ack{id, seq, drop})
	return nil
}

func (c *conn) Close(r app.CloseReason) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = r
	return nil
}

func (c *conn) snapshot() (calls []sentCall, cancels []domain.CallID, acks []ack, closed app.CloseReason) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]sentCall(nil), c.calls...), append([]domain.CallID(nil), c.cancels...), append([]ack(nil), c.acks...), c.closed
}
