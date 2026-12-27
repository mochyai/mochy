//go:build darwin || linux || windows

package hostexec

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"runtime"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/mochyai/mochy/internal/kernel/netdeadline"
	"github.com/mochyai/mochy/internal/machine/proto"
)

type previewSocket struct {
	net.Conn
	cancel  context.CancelFunc
	expires time.Time
}
type previewSockets struct {
	mu     sync.Mutex
	live   map[string]*previewSocket
	closed bool
}

func (s *previewSockets) drop(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.remove(id)
}
func (s *previewSockets) remove(id string) {
	if c := s.live[id]; c != nil {
		delete(s.live, id)
		c.cancel()
		if err := c.Close(); err != nil {
			slog.Debug("close local preview", "error", err)
		}
	}
}
func (s *previewSockets) closeAll(shutdown bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = s.closed || shutdown
	for id := range s.live {
		s.remove(id)
	}
}

const maxPreviewSockets = 128
const previewLease = time.Minute
const minPreviewPort uint16 = 1024

// wsaeconnrefused is Winsock WSAECONNREFUSED (10061), returned by connectex
// on Windows instead of syscall.ECONNREFUSED.
const wsaeconnrefused = syscall.Errno(10061)

func isConnRefused(err error) bool {
	return errors.Is(err, syscall.ECONNREFUSED) ||
		(runtime.GOOS == "windows" && errors.Is(err, wsaeconnrefused))
}

func (e *Executor) openPreview(ctx context.Context, id string, port uint16) error {
	s := &e.previews
	if port == 0 {
		return errors.New("preview: missing port")
	}
	if port < minPreviewPort {
		return fmt.Errorf("preview: privileged port %d denied", port)
	}
	d := net.Dialer{Timeout: 5 * time.Second}
	num := strconv.Itoa(int(port))
	c, err := d.DialContext(ctx, "tcp4", net.JoinHostPort("127.0.0.1", num))
	if isConnRefused(err) {
		c, err = d.DialContext(ctx, "tcp6", net.JoinHostPort("::1", num))
	}
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || len(s.live) >= maxPreviewSockets || s.live[id] != nil || ctx.Err() != nil {
		if err := c.Close(); err != nil {
			return err
		}
		return errors.New("preview: connection unavailable")
	}
	if s.live == nil {
		s.live = make(map[string]*previewSocket)
	}
	socket := &previewSocket{Conn: c, expires: e.clock.Now().Add(previewLease)}
	lease, cancel := context.WithCancel(e.ctx)
	socket.cancel = cancel
	go e.expirePreview(lease, id, socket)
	s.live[id] = socket
	return nil
}

// An abandoned open must not leave a local service connected indefinitely.
func (e *Executor) expirePreview(ctx context.Context, id string, socket *previewSocket) {
	s := &e.previews
	for left := previewLease; left > 0; {
		timer := e.clock.NewTimer(left)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C():
		}
		s.mu.Lock()
		if s.live[id] != socket {
			s.mu.Unlock()
			return
		}
		left = socket.expires.Sub(e.clock.Now())
		if left <= 0 {
			s.remove(id)
		}
		s.mu.Unlock()
	}
}

func (e *Executor) preview(ctx context.Context, r proto.PreviewRequest) (any, error) {
	if r.ID == "" {
		return nil, errors.New("preview: missing id")
	}
	s := &e.previews
	switch r.Action {
	case "open":
		return nil, e.openPreview(ctx, r.ID, r.Port)
	case "close":
		s.drop(r.ID)
		return nil, nil
	}
	s.mu.Lock()
	c := s.live[r.ID]
	if c != nil {
		c.expires = e.clock.Now().Add(previewLease)
	}
	s.mu.Unlock()
	if c == nil {
		return nil, net.ErrClosed
	}
	switch r.Action {
	case "read":
		if r.Size <= 0 {
			return nil, errors.New("preview: invalid read size")
		}
		if err := netdeadline.SetReadTimeout(c, 12*time.Second); err != nil {
			return nil, err
		}
		data := make([]byte, min(64<<10, r.Size))
		n, err := c.Read(data)
		var timeout net.Error
		if err != nil && !errors.Is(err, io.EOF) && !(errors.As(err, &timeout) && timeout.Timeout()) {
			return nil, err
		}
		return proto.PreviewReadResult{Data: data[:n], EOF: errors.Is(err, io.EOF)}, nil
	case "write":
		if err := netdeadline.SetWriteTimeout(c, 12*time.Second); err != nil {
			return nil, err
		}
		n, err := c.Write(r.Data)
		if err == nil && n != len(r.Data) {
			err = io.ErrShortWrite
		}
		return nil, err
	default:
		return nil, errors.New("preview: unknown action")
	}
}
