package app

import (
	"errors"
	"sync"
)

// ErrByteQueueOverflow is recorded as the terminal error of a ByteQueue when
// Push exceeds maxBytes, so draining readers never observe a truncated stream
// as a clean EOF.
var ErrByteQueueOverflow = errors.New("relay: byte queue overflow")

// ByteQueue is a bounded, thread-safe FIFO byte chunk queue for in-process
// relay streaming. All queued chunks drain in FIFO order before any terminal
// completion or error is reported.
type ByteQueue struct {
	mu       sync.Mutex
	maxBytes int64
	queued   int64
	chunks   [][]byte
	closed   bool
	err      error
	notify   chan struct{}
}

// NewByteQueue creates a ByteQueue capped at maxBytes total queued bytes.
func NewByteQueue(maxBytes int64) *ByteQueue {
	return &ByteQueue{
		maxBytes: max(maxBytes, 0),
		notify:   make(chan struct{}, 1),
	}
}

// Push copies data into the queue. If the queue is already closed, Push
// returns (false, false). If appending data would exceed maxBytes, Push
// records ErrByteQueueOverflow, closes the queue, wakes the reader, and
// returns (true, false).
func (q *ByteQueue) Push(data []byte) (overflow bool, accepted bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return false, false
	}
	if len(data) == 0 {
		return false, true
	}
	if int64(len(data)) > q.maxBytes-q.queued {
		q.err = ErrByteQueueOverflow
		q.closed = true
		q.signalLocked()
		return true, false
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	q.chunks = append(q.chunks, cp)
	q.queued += int64(len(cp))
	q.signalLocked()
	return false, true
}

// Finish marks normal end-of-stream and wakes the reader.
func (q *ByteQueue) Finish() {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return
	}
	q.closed = true
	q.signalLocked()
}

// Fail records err as the terminal failure, closes the queue, and wakes the
// reader. If the queue was already closed, Fail is a no-op.
func (q *ByteQueue) Fail(err error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return
	}
	q.err = err
	q.closed = true
	q.signalLocked()
}

// Close closes the queue without overwriting an existing terminal error and
// wakes the reader.
func (q *ByteQueue) Close() {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return
	}
	q.closed = true
	q.signalLocked()
}

// Pop returns the next queued chunk, or once all queued chunks have drained,
// the terminal state (done=true with any recorded err). When no chunk is ready
// and the queue is still open, ok is false.
func (q *ByteQueue) Pop() (data []byte, done bool, err error, ok bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.chunks) > 0 {
		data = q.chunks[0]
		q.chunks[0] = nil
		q.chunks = q.chunks[1:]
		if len(q.chunks) == 0 {
			q.chunks = nil
		}
		q.queued -= int64(len(data))
		return data, false, nil, true
	}
	if q.closed {
		return nil, true, q.err, true
	}
	return nil, false, nil, false
}

// Notify returns a channel signaled whenever data is pushed or the queue closes.
func (q *ByteQueue) Notify() <-chan struct{} {
	return q.notify
}

func (q *ByteQueue) signalLocked() {
	select {
	case q.notify <- struct{}{}:
	default:
	}
}
