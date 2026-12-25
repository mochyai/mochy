package wsclient

import (
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/machine/proto"
)

// outbox writes the session's messages in order on one goroutine: the
// Executor hands chunks over with its lock held, so they must not wait on
// the network.
type outbox struct {
	ws           *websocket.Conn
	clock        kernel.Clock
	writeTimeout time.Duration
	mu           sync.Mutex
	queue        []proto.Message
	sending      bool
	more         chan struct{}
	idle         chan struct{} // closed and replaced whenever the queue empties
	done         chan struct{}
	loopDone     chan struct{}
	once         sync.Once
}

func newOutbox(ws *websocket.Conn, clk kernel.Clock, writeTimeout time.Duration) *outbox {
	o := &outbox{
		ws: ws, clock: clk, writeTimeout: writeTimeout,
		more: make(chan struct{}, 1), idle: make(chan struct{}),
		done: make(chan struct{}), loopDone: make(chan struct{}),
	}
	go o.loop()
	return o
}

func (o *outbox) chunk(ch proto.Chunk) { o.push(proto.Message{Type: proto.TypeChunk, Chunk: &ch}) }

func (o *outbox) push(m proto.Message) {
	o.mu.Lock()
	o.queue = append(o.queue, m)
	o.mu.Unlock()
	select {
	case o.more <- struct{}{}:
	default:
	}
}

func (o *outbox) loop() {
	defer close(o.loopDone)
	for {
		o.mu.Lock()
		o.sending = false
		if len(o.queue) == 0 {
			close(o.idle)
			o.idle = make(chan struct{})
			o.mu.Unlock()
			select {
			case <-o.more:
				continue
			case <-o.done:
				return
			}
		}
		m := o.queue[0]
		o.queue = o.queue[1:]
		o.sending = true
		o.mu.Unlock()
		if writeMessage(o.ws, o.clock, o.writeTimeout, m) != nil {
			_ = o.ws.Close() // the read loop ends the session; the Executor resends
			return
		}
	}
}

// flush waits up to d for the queue to empty and any in-flight write to finish.
func (o *outbox) flush(d time.Duration) {
	o.mu.Lock()
	empty, idle := len(o.queue) == 0 && !o.sending, o.idle
	o.mu.Unlock()
	if empty {
		return
	}
	t := o.clock.NewTimer(d)
	defer t.Stop()
	select {
	case <-idle:
	case <-o.loopDone:
	case <-t.C():
	}
}

func (o *outbox) close() { o.once.Do(func() { close(o.done) }) }
