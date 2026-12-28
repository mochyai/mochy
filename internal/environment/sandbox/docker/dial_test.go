package docker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/client"

	sandboxhelper "github.com/mochyai/mochy/internal/environment/sandbox/helper"
	"github.com/mochyai/mochy/internal/kernel"
)

type manualClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *manualClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *manualClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func (c *manualClock) NewTimer(d time.Duration) kernel.Timer {
	return stdTimer{t: time.NewTimer(d)}
}

type stdTimer struct{ t *time.Timer }

func (s stdTimer) C() <-chan time.Time { return s.t.C }
func (s stdTimer) Stop() bool          { return s.t.Stop() }

type stdWriter struct {
	w      io.Writer
	stream stdcopy.StdType
}

func (s stdWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	var hdr [8]byte
	hdr[0] = byte(s.stream)
	binary.BigEndian.PutUint32(hdr[4:], uint32(len(p)))
	if _, err := s.w.Write(hdr[:]); err != nil {
		return 0, err
	}
	return s.w.Write(p)
}

// pipeHijack builds a client.HijackedResponse backed by an in-process net.Pipe
// where the peer side writes stdcopy-multiplexed stdout/stderr frames and reads
// framed dial requests.
func pipeHijack() (client.HijackedResponse, net.Conn) {
	clientConn, serverConn := net.Pipe()
	return client.HijackedResponse{
		Conn:   clientConn,
		Reader: bufio.NewReader(clientConn),
	}, serverConn
}

func TestFramedDial_HandshakeAndBidirectionalHalfClose(t *testing.T) {
	clk := &manualClock{now: time.Unix(1_700_000_000, 0)}
	p := newProvider(nil, Config{Clock: clk}, slog.New(slog.DiscardHandler))
	att, peer := pipeHijack()

	peerErr := make(chan error, 1)
	go func() {
		defer peer.Close()
		outW := stdWriter{w: peer, stream: stdcopy.Stdout}
		if err := sandboxhelper.WriteFrame(outW, nil, sandboxhelper.FrameOK, []byte("[::1]:5173")); err != nil {
			peerErr <- err
			return
		}
		// Send data and immediately signal remote write-EOF while continuing to read from host!
		if err := sandboxhelper.WriteFrame(outW, nil, sandboxhelper.FrameData, []byte("from-container")); err != nil {
			peerErr <- err
			return
		}
		if err := sandboxhelper.WriteFrame(outW, nil, sandboxhelper.FrameEOF, nil); err != nil {
			peerErr <- err
			return
		}
		// Now host writes AFTER reading container EOF.
		typ, payload, err := sandboxhelper.ReadFrame(peer)
		if err != nil || typ != sandboxhelper.FrameData || string(payload) != "from-host-after-eof" {
			peerErr <- errors.New("unexpected frame from host")
			return
		}
		typ, _, err = sandboxhelper.ReadFrame(peer)
		if err != nil || typ != sandboxhelper.FrameEOF {
			peerErr <- errors.New("expected EOF frame from host")
			return
		}
		peerErr <- nil
	}()

	conn, err := p.attachFramedDial(t.Context(), att, "1234567890abcdef", 5173)
	if err != nil {
		t.Fatalf("attachFramedDial: %v", err)
	}
	defer conn.Close()
	if conn.RemoteAddr().String() != "[::1]:5173" {
		t.Fatalf("RemoteAddr = %q, want [::1]:5173", conn.RemoteAddr())
	}

	got, err := io.ReadAll(conn)
	if err != nil || string(got) != "from-container" {
		t.Fatalf("ReadAll = %q, %v", got, err)
	}
	// Write side must remain open after Read observed EOF.
	if _, err := conn.Write([]byte("from-host-after-eof")); err != nil {
		t.Fatalf("Write after read EOF: %v", err)
	}
	if err := conn.(interface{ CloseWrite() error }).CloseWrite(); err != nil {
		t.Fatalf("CloseWrite: %v", err)
	}
	if err := conn.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := <-peerErr; err != nil {
		t.Fatalf("peer: %v", err)
	}
}

func TestFramedDial_ErrorFrameAndCancelTeardown(t *testing.T) {
	clk := &manualClock{now: time.Unix(1_700_000_000, 0)}
	p := newProvider(nil, Config{Clock: clk}, slog.New(slog.DiscardHandler))

	t.Run("frameErr surfaces message", func(t *testing.T) {
		att, peer := pipeHijack()
		go func() {
			defer peer.Close()
			outW := stdWriter{w: peer, stream: stdcopy.Stdout}
			_ = sandboxhelper.WriteFrame(outW, nil, sandboxhelper.FrameErr, []byte("connection refused")) // test fixture
		}()
		if _, err := p.attachFramedDial(t.Context(), att, "1234567890abcdef", 9999); err == nil || !bytes.Contains([]byte(err.Error()), []byte("connection refused")) {
			t.Fatalf("err = %v, want connection refused", err)
		}
	})

	t.Run("read deadline expires cleanly", func(t *testing.T) {
		att, peer := pipeHijack()
		defer peer.Close()
		go func() {
			outW := stdWriter{w: peer, stream: stdcopy.Stdout}
			_ = sandboxhelper.WriteFrame(outW, nil, sandboxhelper.FrameOK, []byte("127.0.0.1:8080")) // test fixture
			// Stay silent until closed.
			_, _ = io.Copy(io.Discard, peer)
		}()
		conn, err := p.attachFramedDial(t.Context(), att, "1234567890abcdef", 8080)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if err := conn.SetReadDeadline(clk.Now().Add(20 * time.Millisecond)); err != nil {
			t.Fatal(err)
		}
		var b [16]byte
		if _, err := conn.Read(b[:]); !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("Read err = %v, want ErrDeadlineExceeded", err)
		}
	})

	t.Run("cancel during silent handshake closes before wait", func(t *testing.T) {
		att, peer := pipeHijack()
		defer peer.Close()
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := p.attachFramedDial(ctx, att, "1234567890abcdef", 8080); !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	})
}
