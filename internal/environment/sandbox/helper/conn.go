package helper

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
)

// Transport supplies the provider-specific stdio transport underneath
// FramedConn (Docker hijacked exec or E2B envd process stream).
type Transport struct {
	// ReadOut delivers the helper's demuxed stdout stream.
	ReadOut io.Reader
	// WriteFrame sends one encoded frame to the helper's stdin.
	WriteFrame func(ctx context.Context, frame []byte) error
	// CloseWrite half-closes the helper's stdin after FrameEOF (optional).
	CloseWrite func(ctx context.Context) error
	// Close tears down the underlying stream/exec immediately without waiting on
	// in-flight writes so Close() can never deadlock against a stalled Write().
	Close func()
	// Done is closed once the provider's stdout pump/demux goroutine has exited.
	Done       <-chan struct{}
	LocalAddr  net.Addr
	RemoteAddr net.Addr
	Clock      kernel.Clock
}

// Handshake waits for the helper's initial FrameOK or FrameErr frame while
// watching both ctx cancellation and early transport termination (done).
// On error it invokes closeTransport, drains outR/done, and returns a
// formatted error including any captured stderr.
func Handshake(
	ctx context.Context,
	outR io.ReadCloser,
	closeTransport func(),
	done <-chan struct{},
	stderr func() string,
	label string,
) (string, error) {
	type result struct {
		typ     byte
		payload []byte
		err     error
	}
	hsCh := make(chan result, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				hsCh <- result{err: fmt.Errorf("%s: handshake panic: %v", label, r)}
			}
		}()
		typ, payload, err := ReadFrame(outR)
		hsCh <- result{typ: typ, payload: payload, err: err}
	}()

	var hs result
	select {
	case hs = <-hsCh:
	case <-done:
		// Pump finished before handshake frame arrived; drain hsCh (outR is closing).
		_ = outR.Close()
		hs = <-hsCh
	case <-ctx.Done():
		closeTransport()
		_ = outR.Close()
		<-hsCh
		<-done
		return "", ctx.Err()
	}

	if hs.err != nil {
		closeTransport()
		_ = outR.Close()
		<-done
		if msg := strings.TrimSpace(stderr()); msg != "" {
			return "", fmt.Errorf("%s: %s (%w)", label, msg, hs.err)
		}
		return "", fmt.Errorf("%s: %w", label, hs.err)
	}
	if hs.typ == FrameErr {
		closeTransport()
		_ = outR.Close()
		<-done
		msg := strings.TrimSpace(string(hs.payload))
		if msg == "" {
			msg = strings.TrimSpace(stderr())
		}
		return "", fmt.Errorf("%s: %s", label, msg)
	}
	if hs.typ != FrameOK {
		closeTransport()
		_ = outR.Close()
		<-done
		return "", fmt.Errorf("%s: unexpected handshake frame 0x%02x", label, hs.typ)
	}
	return string(hs.payload), nil
}

type readEvent struct {
	data []byte
	err  error
}

// FramedConn adapts a sandbox-helper framed stdio tunnel into a net.Conn with
// independent bidirectional half-close (CloseWrite) and kernel.Clock deadlines.
type FramedConn struct {
	tr    Transport
	clock kernel.Clock

	readMu   sync.Mutex
	readCh   chan readEvent
	readDone chan struct{}
	buf      []byte
	readEOF  bool

	dlMu      sync.Mutex
	readDL    time.Time
	writeDL   time.Time
	readWake  chan struct{}
	writeWake chan struct{}

	writeMu     sync.Mutex
	writeClosed bool

	closeOnce sync.Once
	closedCh  chan struct{}
}

// NewFramedConn constructs a FramedConn over tr and starts its frame reader.
func NewFramedConn(tr Transport) *FramedConn {
	clk := tr.Clock
	if clk == nil {
		clk = wallclock.Clock{}
	}
	c := &FramedConn{
		tr:        tr,
		clock:     clk,
		readCh:    make(chan readEvent, 16),
		readDone:  make(chan struct{}),
		readWake:  make(chan struct{}),
		writeWake: make(chan struct{}),
		closedCh:  make(chan struct{}),
	}
	go c.readLoop()
	return c
}

func (c *FramedConn) readLoop() {
	defer close(c.readDone)
	defer func() {
		if r := recover(); r != nil {
			c.deliverRead(readEvent{err: fmt.Errorf("sandboxhelper: frame reader panic: %v", r)})
		}
	}()
	for {
		typ, payload, err := ReadFrame(c.tr.ReadOut)
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrClosedPipe) {
				c.deliverRead(readEvent{err: io.EOF})
				return
			}
			c.deliverRead(readEvent{err: err})
			return
		}
		switch typ {
		case FrameData:
			if len(payload) > 0 {
				if !c.deliverRead(readEvent{data: payload}) {
					return
				}
			}
		case FrameEOF:
			c.deliverRead(readEvent{err: io.EOF})
			return
		case FrameErr:
			c.deliverRead(readEvent{err: errors.New(string(payload))})
			return
		default:
			c.deliverRead(readEvent{err: fmt.Errorf("sandboxhelper: unexpected frame 0x%02x", typ)})
			return
		}
	}
}

func (c *FramedConn) deliverRead(ev readEvent) bool {
	select {
	case c.readCh <- ev:
		return true
	case <-c.closedCh:
		return false
	}
}

func (c *FramedConn) isClosed() bool {
	select {
	case <-c.closedCh:
		return true
	default:
		return false
	}
}

func (c *FramedConn) Read(p []byte) (int, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()
	if len(c.buf) > 0 {
		n := copy(p, c.buf)
		c.buf = c.buf[n:]
		return n, nil
	}
	if c.readEOF {
		return 0, io.EOF
	}
	for {
		if c.isClosed() {
			return 0, net.ErrClosed
		}
		dl, wake := c.getReadDeadline()
		var timerC <-chan time.Time
		var timer kernel.Timer
		if !dl.IsZero() {
			rem := dl.Sub(c.clock.Now())
			if rem <= 0 {
				return 0, os.ErrDeadlineExceeded
			}
			timer = c.clock.NewTimer(rem)
			timerC = timer.C()
		}
		select {
		case ev := <-c.readCh:
			if timer != nil {
				timer.Stop()
			}
			if len(ev.data) > 0 {
				n := copy(p, ev.data)
				if n < len(ev.data) {
					c.buf = ev.data[n:]
				}
				return n, nil
			}
			if errors.Is(ev.err, io.EOF) {
				c.readEOF = true
			}
			return 0, ev.err
		case <-c.closedCh:
			if timer != nil {
				timer.Stop()
			}
			return 0, net.ErrClosed
		case <-wake:
			if timer != nil {
				timer.Stop()
			}
		case <-timerC:
			return 0, os.ErrDeadlineExceeded
		}
	}
}

func (c *FramedConn) Write(p []byte) (int, error) {
	if c.isClosed() {
		return 0, net.ErrClosed
	}
	dl, wake := c.getWriteDeadline()
	if !dl.IsZero() && dl.Sub(c.clock.Now()) <= 0 {
		return 0, os.ErrDeadlineExceeded
	}
	ctx, cancelCause := context.WithCancelCause(context.Background())
	defer cancelCause(context.Canceled)

	// Watch Close(), SetWriteDeadline wakeups, and clock deadline timers so an
	// updated or expired write deadline unblocks an in-flight Write immediately.
	stopWatch := make(chan struct{})
	defer close(stopWatch)
	go func() {
		var timer kernel.Timer
		var timerC <-chan time.Time
		defer func() {
			if timer != nil {
				timer.Stop()
			}
		}()
		curDL, curWake := dl, wake
		for {
			if timer != nil {
				timer.Stop()
				timer = nil
				timerC = nil
			}
			if !curDL.IsZero() {
				rem := curDL.Sub(c.clock.Now())
				if rem <= 0 {
					cancelCause(os.ErrDeadlineExceeded)
					return
				}
				timer = c.clock.NewTimer(rem)
				timerC = timer.C()
			}
			select {
			case <-c.closedCh:
				cancelCause(net.ErrClosed)
				return
			case <-stopWatch:
				return
			case <-timerC:
				cancelCause(os.ErrDeadlineExceeded)
				return
			case <-curWake:
				curDL, curWake = c.getWriteDeadline()
			}
		}
	}()

	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.isClosed() || c.writeClosed {
		return 0, net.ErrClosed
	}
	written := 0
	for len(p) > 0 {
		chunk := p
		if len(chunk) > DialWriteChunk {
			chunk = chunk[:DialWriteChunk]
		}
		if err := c.tr.WriteFrame(ctx, EncodeFrame(FrameData, chunk)); err != nil {
			if c.isClosed() {
				return written, net.ErrClosed
			}
			if errors.Is(context.Cause(ctx), os.ErrDeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return written, os.ErrDeadlineExceeded
			}
			return written, err
		}
		written += len(chunk)
		p = p[len(chunk):]
	}
	return written, nil
}

// CloseWrite sends a protocol EOF frame and closes the helper's stdin while
// keeping the read direction open so TCP half-close works cleanly.
func (c *FramedConn) CloseWrite() error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.isClosed() || c.writeClosed {
		return nil
	}
	c.writeClosed = true
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := c.tr.WriteFrame(ctx, EncodeFrame(FrameEOF, nil))
	if c.tr.CloseWrite != nil {
		if cerr := c.tr.CloseWrite(ctx); err == nil {
			err = cerr
		}
	}
	return err
}

// Close tears down the underlying transport immediately without acquiring
// writeMu (preventing deadlocks against a stalled Write), then waits for the
// frame reader and transport pump to exit.
func (c *FramedConn) Close() error {
	c.closeOnce.Do(func() {
		close(c.closedCh)
		if c.tr.Close != nil {
			c.tr.Close()
		}
		<-c.readDone
		if c.tr.Done != nil {
			<-c.tr.Done
		}
	})
	return nil
}

func (c *FramedConn) LocalAddr() net.Addr  { return c.tr.LocalAddr }
func (c *FramedConn) RemoteAddr() net.Addr { return c.tr.RemoteAddr }

func (c *FramedConn) SetDeadline(t time.Time) error {
	_ = c.SetReadDeadline(t)
	_ = c.SetWriteDeadline(t)
	return nil
}

func (c *FramedConn) SetReadDeadline(t time.Time) error {
	c.dlMu.Lock()
	c.readDL = t
	close(c.readWake)
	c.readWake = make(chan struct{})
	c.dlMu.Unlock()
	return nil
}

func (c *FramedConn) SetWriteDeadline(t time.Time) error {
	c.dlMu.Lock()
	c.writeDL = t
	close(c.writeWake)
	c.writeWake = make(chan struct{})
	c.dlMu.Unlock()
	return nil
}

func (c *FramedConn) getReadDeadline() (time.Time, <-chan struct{}) {
	c.dlMu.Lock()
	defer c.dlMu.Unlock()
	return c.readDL, c.readWake
}

func (c *FramedConn) getWriteDeadline() (time.Time, <-chan struct{}) {
	c.dlMu.Lock()
	defer c.dlMu.Unlock()
	return c.writeDL, c.writeWake
}
