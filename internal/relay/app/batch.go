package app

import (
	"errors"
	"math"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
)

const (
	defaultCoalesceWindow   = 15 * time.Millisecond
	defaultCoalesceMaxItems = 64
	defaultCoalesceMaxBytes = int64(64 << 10)
)

// ErrCoalescerClosed is returned by Submit after Close has been called cleanly.
var ErrCoalescerClosed = errors.New("relay: coalescer closed")

type coalescerItem[T any] struct {
	item      T
	size      int64
	immediate bool
}

// Coalescer batches per-call writes on a single ordered writer goroutine.
// The first submitted item and any item marked immediate flush without waiting
// for the coalescing window; subsequent items coalesce up to window, maxItems,
// or maxBytes. Any flush error latches and fails closed for all future calls.
type Coalescer[T any] struct {
	clk           kernel.Clock
	window        time.Duration
	maxItems      int
	maxBytes      int64
	queueMaxItems int
	queueMaxBytes int64
	sizeOf        func(T) int64
	flush         func([]T) error

	mu             sync.Mutex
	cond           *sync.Cond
	pending        []coalescerItem[T]
	pendingBytes   int64
	immediateCount int
	firstDone      bool
	windowExpired  bool
	closed         bool
	err            error

	wake chan struct{}
	done chan struct{}
}

// NewCoalescer starts a Coalescer backed by clk and one ordered writer
// goroutine. Zero or negative window/maxItems/maxBytes fall back to 15ms, 64
// items, and 64 KiB respectively.
func NewCoalescer[T any](clk kernel.Clock, window time.Duration, maxItems int, maxBytes int64, sizeOf func(T) int64, flush func([]T) error) *Coalescer[T] {
	if window <= 0 {
		window = defaultCoalesceWindow
	}
	if maxItems <= 0 {
		maxItems = defaultCoalesceMaxItems
	}
	if maxBytes <= 0 {
		maxBytes = defaultCoalesceMaxBytes
	}
	if sizeOf == nil {
		sizeOf = func(T) int64 { return 0 }
	}
	if flush == nil {
		flush = func([]T) error { return nil }
	}
	queueMaxItems := maxItems
	if maxItems <= math.MaxInt/2 {
		queueMaxItems = maxItems * 2
	}
	queueMaxBytes := maxBytes
	if maxBytes <= math.MaxInt64/2 {
		queueMaxBytes = maxBytes * 2
	}
	c := &Coalescer[T]{
		clk:           clk,
		window:        window,
		maxItems:      maxItems,
		maxBytes:      maxBytes,
		queueMaxItems: queueMaxItems,
		queueMaxBytes: queueMaxBytes,
		sizeOf:        sizeOf,
		flush:         flush,
		wake:          make(chan struct{}, 1),
		done:          make(chan struct{}),
	}
	c.cond = sync.NewCond(&c.mu)
	go c.run()
	return c
}

// Submit enqueues item for ordered flushing. When immediate is true (or for the
// first batch), the writer flushes without waiting for the coalescing window.
// Submit blocks if the bounded queue is full and fails closed once a flush
// error has latched or the coalescer is closed.
func (c *Coalescer[T]) Submit(item T, immediate bool) error {
	sz := max(c.sizeOf(item), 0)
	c.mu.Lock()
	for {
		if c.err != nil {
			err := c.err
			c.mu.Unlock()
			return err
		}
		if c.closed {
			c.mu.Unlock()
			return ErrCoalescerClosed
		}
		if len(c.pending) == 0 || (len(c.pending) < c.queueMaxItems && sz <= c.queueMaxBytes-c.pendingBytes) {
			break
		}
		c.cond.Wait()
	}
	c.pending = append(c.pending, coalescerItem[T]{item: item, size: sz, immediate: immediate})
	c.pendingBytes += sz
	if immediate {
		c.immediateCount++
	}
	c.mu.Unlock()
	c.signalWake()
	return nil
}

// Close flushes all remaining queued items (unless an error has latched),
// stops the writer goroutine, and returns any latched flush error.
func (c *Coalescer[T]) Close() error {
	c.mu.Lock()
	if !c.closed {
		c.closed = true
		c.cond.Broadcast()
	}
	c.mu.Unlock()
	c.signalWake()
	<-c.done
	return c.Err()
}

// Err returns the latched flush error, or nil if no flush has failed.
func (c *Coalescer[T]) Err() error {
	c.mu.Lock()
	err := c.err
	c.mu.Unlock()
	return err
}

func (c *Coalescer[T]) signalWake() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *Coalescer[T]) run() {
	defer close(c.done)
	for {
		batch, ok := c.nextBatch()
		if !ok {
			return
		}
		if err := c.flush(batch); err != nil {
			c.mu.Lock()
			if c.err == nil {
				c.err = err
			}
			c.pending = nil
			c.pendingBytes = 0
			c.immediateCount = 0
			c.cond.Broadcast()
			c.mu.Unlock()
			return
		}
	}
}

func (c *Coalescer[T]) shouldFlushLocked() bool {
	if len(c.pending) == 0 {
		return false
	}
	return !c.firstDone || c.immediateCount > 0 || c.closed || c.windowExpired ||
		len(c.pending) >= c.maxItems || c.pendingBytes >= c.maxBytes
}

func (c *Coalescer[T]) nextBatch() ([]T, bool) {
	c.mu.Lock()
	for {
		if c.err != nil {
			c.pending = nil
			c.pendingBytes = 0
			c.immediateCount = 0
			c.cond.Broadcast()
			c.mu.Unlock()
			return nil, false
		}
		if len(c.pending) == 0 {
			if c.closed {
				c.mu.Unlock()
				return nil, false
			}
			c.mu.Unlock()
			<-c.wake
			c.mu.Lock()
			continue
		}
		if !c.shouldFlushLocked() {
			c.mu.Unlock()
			c.waitWindow()
			c.mu.Lock()
			continue
		}
		batch := c.takeBatchLocked()
		c.mu.Unlock()
		return batch, true
	}
}

func (c *Coalescer[T]) waitWindow() {
	timer := c.clk.NewTimer(c.window)
	defer timer.Stop()
	for {
		select {
		case <-timer.C():
			c.mu.Lock()
			c.windowExpired = true
			c.mu.Unlock()
			return
		case <-c.wake:
			c.mu.Lock()
			ready := c.err != nil || c.shouldFlushLocked()
			c.mu.Unlock()
			if ready {
				return
			}
		}
	}
}

func (c *Coalescer[T]) takeBatchLocked() []T {
	var (
		count int
		bytes int64
	)
	for count < len(c.pending) && count < c.maxItems {
		sz := c.pending[count].size
		if count > 0 && sz > c.maxBytes-bytes {
			break
		}
		bytes += sz
		count++
	}
	batch := make([]T, count)
	for i := range count {
		batch[i] = c.pending[i].item
		if c.pending[i].immediate {
			c.immediateCount--
		}
	}
	rem := len(c.pending) - count
	if rem == 0 {
		c.pending = nil
	} else {
		copy(c.pending, c.pending[count:])
		clear(c.pending[rem:])
		c.pending = c.pending[:rem]
	}
	c.pendingBytes -= bytes
	c.firstDone = true
	c.windowExpired = false
	c.cond.Broadcast()
	return batch
}
