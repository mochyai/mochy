package posix

import (
	"context"
	"fmt"
	"sync"

	"github.com/mochyai/mochy/internal/execenv"
)

// TTYBuffer is a bounded append-only output buffer for an attached terminal
// process. It retains the first max bytes in memory so offsets remain stable,
// drains anything past max, and notifies blocked Read/Wait callers on append,
// EOF, or Lost completion.
type TTYBuffer struct {
	max int

	mu      sync.Mutex
	out     []byte
	eof     bool
	exit    *execenv.Exit
	changed chan struct{}
	closed  bool
}

// NewTTYBuffer returns a TTYBuffer retaining up to max bytes.
func NewTTYBuffer(max int) *TTYBuffer {
	return &TTYBuffer{max: max, changed: make(chan struct{})}
}

// Append stores up to the remaining capacity of chunk and wakes readers.
func (b *TTYBuffer) Append(chunk []byte) {
	b.mu.Lock()
	if keep := min(len(chunk), b.max-len(b.out)); keep > 0 {
		b.out = append(b.out, chunk[:keep]...)
	}
	b.notifyLocked()
	b.mu.Unlock()
}

// MarkEOF marks the stream ended cleanly and wakes blocked readers/waiters.
func (b *TTYBuffer) MarkEOF() {
	b.mu.Lock()
	b.eof = true
	b.notifyLocked()
	b.mu.Unlock()
}

// FinishLost marks the stream ended with Exit{Lost: true} if no exit is cached.
func (b *TTYBuffer) FinishLost() {
	b.mu.Lock()
	b.eof = true
	if b.exit == nil {
		ex := execenv.Exit{Lost: true}
		b.exit = &ex
	}
	b.notifyLocked()
	b.mu.Unlock()
}

// Close marks the buffer closed idempotently, returning true only on the first
// call so the owner tears down the underlying transport once.
func (b *TTYBuffer) Close() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return false
	}
	b.closed = true
	return true
}

// Closed reports whether Close has been called.
func (b *TTYBuffer) Closed() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.closed
}

// Ended reports whether EOF, a cached exit, or Close has occurred.
func (b *TTYBuffer) Ended() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.eof || b.exit != nil || b.closed
}

func (b *TTYBuffer) notifyLocked() {
	close(b.changed)
	b.changed = make(chan struct{})
}

// Read serves bytes starting at off (up to maxBytes) from retained output.
// Once EOF is reached at the end of retained output, waitSeal is consulted to
// attach the terminal Exit.
func (b *TTYBuffer) Read(ctx context.Context, provider string, off int64, maxBytes int, waitSeal func(context.Context) (execenv.Exit, error)) (execenv.Chunk, error) {
	if off < 0 || maxBytes <= 0 {
		return execenv.Chunk{}, fmt.Errorf("%s: read off %d max %d", provider, off, maxBytes)
	}
	for {
		b.mu.Lock()
		size, eof, changed := int64(len(b.out)), b.eof, b.changed
		if off > size {
			b.mu.Unlock()
			return execenv.Chunk{}, fmt.Errorf("%s: read off %d past %d", provider, off, size)
		}
		var data []byte
		if off < size {
			end := off + min(int64(maxBytes), size-off)
			data = append([]byte(nil), b.out[off:end]...)
		}
		b.mu.Unlock()
		c := execenv.Chunk{Data: data, Next: off + int64(len(data))}
		if eof && c.Next == size {
			e, err := b.Wait(ctx, waitSeal)
			if err != nil {
				return execenv.Chunk{}, err
			}
			c.Exit = &e
		}
		if len(c.Data) > 0 || c.Exit != nil {
			return c, nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return execenv.Chunk{}, ctx.Err()
		}
	}
}

// Wait blocks until EOF (or a cached exit such as Lost), then resolves and
// caches the exit via waitSeal.
func (b *TTYBuffer) Wait(ctx context.Context, waitSeal func(context.Context) (execenv.Exit, error)) (execenv.Exit, error) {
	for {
		b.mu.Lock()
		eof, changed, exit := b.eof, b.changed, b.exit
		b.mu.Unlock()
		if exit != nil {
			return *exit, nil
		}
		if eof {
			break
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return execenv.Exit{}, ctx.Err()
		}
	}
	e, err := waitSeal(ctx)
	if err != nil {
		return execenv.Exit{}, err
	}
	b.mu.Lock()
	if b.exit == nil {
		b.exit = &e
	}
	res := *b.exit
	b.mu.Unlock()
	return res, nil
}
