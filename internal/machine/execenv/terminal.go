package execenv

import (
	"context"
	"io"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
)

// AttachTerminal runs t.Argv on a PTY in the world as a process record of
// its own (D-machine-app-13: the terminal reuses the process primitives).
// Its bytes travel as process output, its input and size as process ops.
func (p *Provider) AttachTerminal(ctx context.Context, ref execenv.Ref, t execenv.TermSpec) (execenv.Terminal, error) {
	h, st, err := p.check(ctx, ref)
	if err != nil {
		return nil, err
	}
	caps := execenv.Capabilities{FS: st.Capabilities.FS, Process: st.Capabilities.Process}
	if !caps.Process {
		return nil, execenv.ErrUnsupported
	}
	if len(t.Argv) == 0 {
		if st.Meta.Shell == "" {
			return nil, execenv.ErrNoShell
		}
		t.Argv = []string{st.Meta.Shell}
		t.Env = append(t.Env, "TERM=xterm-256color")
	}
	w := &world{p: p, h: h, caps: caps, proto: st.ProtocolVersion}
	key := "term-" + kernel.RandomHex(8)
	req := startReq{World: h.world(), Key: key, Argv: t.Argv, Env: t.Env, TTY: true, Rows: t.Rows, Cols: t.Cols}
	if err := w.call(ctx, opProcessStart, req, nil, 0); err != nil {
		return nil, err
	}
	tctx, stop := context.WithCancel(context.Background())
	return &terminal{w: w, key: key, ctx: tctx, stop: stop}, nil
}

// terminal reads its output from offset off; Close ends reads with io.EOF.
type terminal struct {
	w    *world
	key  string
	ctx  context.Context
	stop context.CancelFunc

	mu   sync.Mutex // one Read at a time owns off
	off  int64
	once sync.Once
}

func (t *terminal) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	c, err := process{t.w}.Read(t.ctx, execenv.StartKey(t.key), t.off, len(b))
	if t.ctx.Err() != nil {
		return 0, io.EOF
	}
	if err != nil {
		return 0, err
	}
	n := copy(b, c.Data)
	t.off = c.Next
	if n == 0 && c.Exit != nil {
		return 0, io.EOF
	}
	return n, nil
}

func (t *terminal) Write(b []byte) (int, error) {
	if t.ctx.Err() != nil {
		return 0, io.ErrClosedPipe
	}
	req := inputReq{World: t.w.h.world(), Key: t.key, Data: b}
	if err := t.w.call(t.ctx, opProcessInput, req, nil, 0); err != nil {
		return 0, err
	}
	return len(b), nil
}

func (t *terminal) Resize(ctx context.Context, rows, cols uint16) error {
	return t.w.call(ctx, opProcessResize, resizeReq{World: t.w.h.world(), Key: t.key, Rows: rows, Cols: cols}, nil, 0)
}

func (t *terminal) Waiter() execenv.TerminalWaiter { return nil }

// Close kills the session and forgets its output.
func (t *terminal) Close() error {
	var err error
	t.once.Do(func() {
		t.stop()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		x := process{t.w}
		if err = x.Kill(ctx, execenv.StartKey(t.key), 200*time.Millisecond); err == nil {
			err = x.Release(ctx, execenv.StartKey(t.key))
		}
	})
	return err
}
