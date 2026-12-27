package llm

import (
	"io"
	"sync"
)

// streamSource is the internal pull interface backing StreamReader.
type streamSource[T any] interface {
	recv() (T, error)
	close()
}

// StreamReader is a single-consumer stream of values of type T.
// Callers must call Close when done, even after receiving io.EOF.
type StreamReader[T any] struct {
	src streamSource[T]
}

// Recv returns the next element, or io.EOF unwrapped once the stream is drained.
func (sr *StreamReader[T]) Recv() (T, error) {
	if sr == nil || sr.src == nil {
		var zero T
		return zero, io.EOF
	}
	return sr.src.recv()
}

// Close notifies the producer to stop sending. Repeated calls are safe.
func (sr *StreamReader[T]) Close() {
	if sr == nil || sr.src == nil {
		return
	}
	sr.src.close()
}

// StreamWriter is the producer end of a stream created by Pipe.
type StreamWriter[T any] struct {
	stm *chanStream[T]
}

// Send delivers chunk and err to the consumer. It returns closed=true without
// panicking or blocking once the reader has closed.
func (sw *StreamWriter[T]) Send(chunk T, err error) (closed bool) {
	if sw == nil || sw.stm == nil {
		return true
	}
	return sw.stm.send(chunk, err)
}

// Close ends the stream so Recv returns io.EOF after draining buffered items.
// Repeated calls are safe.
func (sw *StreamWriter[T]) Close() {
	if sw == nil || sw.stm == nil {
		return
	}
	sw.stm.closeSend()
}

// Pipe creates a bounded single-producer, single-consumer stream.
func Pipe[T any](cap int) (*StreamReader[T], *StreamWriter[T]) {
	stm := &chanStream[T]{
		items:  make(chan streamItem[T], cap),
		closed: make(chan struct{}),
	}
	return &StreamReader[T]{src: stm}, &StreamWriter[T]{stm: stm}
}

type streamItem[T any] struct {
	chunk T
	err   error
}

type chanStream[T any] struct {
	items     chan streamItem[T]
	closed    chan struct{}
	closeRecv sync.Once
	closeOut  sync.Once
}

func (s *chanStream[T]) recv() (T, error) {
	item, ok := <-s.items
	if !ok {
		var zero T
		return zero, io.EOF
	}
	return item.chunk, item.err
}

func (s *chanStream[T]) send(chunk T, err error) bool {
	// Prefer closed when both closed and items are ready so a producer stops
	// promptly once the consumer closes.
	select {
	case <-s.closed:
		return true
	default:
	}

	select {
	case <-s.closed:
		return true
	case s.items <- streamItem[T]{chunk: chunk, err: err}:
		return false
	}
}

func (s *chanStream[T]) closeSend() {
	s.closeOut.Do(func() {
		close(s.items)
	})
}

func (s *chanStream[T]) close() {
	s.closeRecv.Do(func() {
		close(s.closed)
	})
}

// StreamReaderFromArray yields elements of arr sequentially and then io.EOF.
func StreamReaderFromArray[T any](arr []T) *StreamReader[T] {
	return &StreamReader[T]{src: &arraySource[T]{arr: arr}}
}

type arraySource[T any] struct {
	arr   []T
	index int
}

func (a *arraySource[T]) recv() (T, error) {
	if a.index < len(a.arr) {
		v := a.arr[a.index]
		a.index++
		return v, nil
	}
	var zero T
	return zero, io.EOF
}

func (a *arraySource[T]) close() {}

// StreamReaderWithConvert wraps sr and applies convert to each received value.
// The caller must not use sr directly after calling this function.
func StreamReaderWithConvert[T, U any](sr *StreamReader[T], convert func(T) (U, error)) *StreamReader[U] {
	return &StreamReader[U]{src: &convertSource[T, U]{sr: sr, convert: convert}}
}

type convertSource[T, U any] struct {
	sr      *StreamReader[T]
	convert func(T) (U, error)
}

func (c *convertSource[T, U]) recv() (U, error) {
	v, err := c.sr.Recv()
	if err != nil {
		var zero U
		if err == io.EOF {
			return zero, io.EOF
		}
		return zero, err
	}
	return c.convert(v)
}

func (c *convertSource[T, U]) close() {
	c.sr.Close()
}
