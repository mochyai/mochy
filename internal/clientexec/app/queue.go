package app

import (
	"errors"
	"sync"
)

// errByteQueueOverflow is recorded as the terminal error of a byteQueue when
// Push exceeds maxBytes, so draining readers never observe a truncated stream
// as a clean EOF.
var errByteQueueOverflow = errors.New("clientexec: byte queue overflow")

// byteQueue is a bounded, thread-safe FIFO byte chunk queue for local browser
// relay streaming. All queued chunks drain in FIFO order before any terminal
// completion or error is reported.
type byteQueue struct {
	mu       sync.Mutex
	maxBytes int64
	queued   int64
	chunks   [][]byte
	closed   bool
	err      error
	notify   chan struct{}
}

func newByteQueue(maxBytes int64) *byteQueue {
	return &byteQueue{
		maxBytes: max(maxBytes, 0),
		notify:   make(chan struct{}, 1),
	}
}

func (q *byteQueue) Push(data []byte) (overflow bool, accepted bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return false, false
	}
	if len(data) == 0 {
		return false, true
	}
	if int64(len(data)) > q.maxBytes-q.queued {
		q.err = errByteQueueOverflow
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

func (q *byteQueue) Fail(err error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return
	}
	q.err = err
	q.closed = true
	q.signalLocked()
}

func (q *byteQueue) Close() {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return
	}
	q.closed = true
	q.signalLocked()
}

func (q *byteQueue) Pop() (data []byte, done bool, err error, ok bool) {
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

func (q *byteQueue) Notify() <-chan struct{} {
	return q.notify
}

func (q *byteQueue) signalLocked() {
	select {
	case q.notify <- struct{}{}:
	default:
	}
}
