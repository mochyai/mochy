package e2b

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
)

type terminal struct {
	p      *Provider
	conn   sandboxConn
	pid    uint32
	stream *envdStream
	cancel context.CancelFunc

	outR      *io.PipeReader
	closeOnce sync.Once
	done      chan struct{}
	exitMu    sync.Mutex
	exitCode  int
	exitErr   error
}

var (
	_ execenv.Terminal       = (*terminal)(nil)
	_ execenv.TerminalWaiter = (*terminal)(nil)
)

func (t *terminal) Waiter() execenv.TerminalWaiter { return t }

func (p *Provider) attachTerminal(ctx context.Context, conn sandboxConn, t execenv.TermSpec) (execenv.Terminal, error) {
	workDir, shell, err := p.probe(ctx, conn)
	if err != nil {
		return nil, err
	}
	argv := t.Argv
	if len(argv) == 0 {
		if shell == "" {
			return nil, execenv.ErrNoShell
		}
		argv = []string{shell}
	}
	cols, rows := t.Cols, t.Rows
	if cols == 0 {
		cols = 80
	}
	if rows == 0 {
		rows = 24
	}
	streamCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stream, err := p.envdOpenStream(streamCtx, conn, "/process.Process/Start", envdStartReq{
		Process: envdProcessConfig{
			Cmd:  argv[0],
			Args: argv[1:],
			Envs: mergeEnvMap([]string{"TERM=xterm-256color", "LANG=C.UTF-8"}, t.Env),
			Cwd:  workDir,
		},
		PTY: &envdPTY{Size: envdPTYSize{Cols: uint32(cols), Rows: uint32(rows)}},
	})
	if err != nil {
		cancel()
		return nil, err
	}

	var pid uint32
	for {
		ev, err := stream.Next()
		if err != nil {
			stream.Close()
			cancel()
			return nil, err
		}
		if ev.Start != nil {
			pid = ev.Start.PID
			break
		}
	}

	outR, outW := io.Pipe()
	term := &terminal{
		p:      p,
		conn:   conn,
		pid:    pid,
		stream: stream,
		cancel: cancel,
		outR:   outR,
		done:   make(chan struct{}),
	}
	go func() {
		defer close(term.done)
		defer cancel()
		defer stream.Close()
		defer func() {
			if r := recover(); r != nil {
				term.setExit(-1, fmt.Errorf("e2b: terminal panic: %v", r))
				outW.CloseWithError(fmt.Errorf("e2b: terminal panic: %v", r))
			}
		}()
		for {
			ev, err := stream.Next()
			if errors.Is(err, io.EOF) {
				outW.Close()
				return
			}
			if err != nil {
				term.setExit(-1, err)
				outW.CloseWithError(err)
				return
			}
			if ev.Data != nil {
				var raw []byte
				var derr error
				if ev.Data.PTY != "" {
					raw, derr = base64.StdEncoding.DecodeString(ev.Data.PTY)
				} else if ev.Data.Stdout != "" {
					raw, derr = base64.StdEncoding.DecodeString(ev.Data.Stdout)
				}
				if derr != nil {
					p.log.WarnContext(streamCtx, "e2b: terminal chunk base64 decode failed", "sandbox", conn.sandboxID, "err", derr)
				}
				if len(raw) > 0 {
					if _, werr := outW.Write(raw); werr != nil {
						return
					}
				}
			}
			if ev.End != nil {
				term.setExit(ev.End.ExitCode, nil)
				outW.Close()
				return
			}
		}
	}()
	p.startStreamKeepAlive(streamCtx, conn.sandboxID)
	return term, nil
}

func (t *terminal) setExit(code int, err error) {
	t.exitMu.Lock()
	t.exitCode = code
	t.exitErr = err
	t.exitMu.Unlock()
}

func (t *terminal) Read(p []byte) (int, error) {
	n, err := t.outR.Read(p)
	if errors.Is(err, io.ErrClosedPipe) {
		return n, io.EOF
	}
	return n, err
}

func (t *terminal) Write(p []byte) (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	t.p.touchTTL(ctx, t.conn.sandboxID)
	if err := t.p.envdSendInput(ctx, t.conn, t.pid, nil, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (t *terminal) Resize(ctx context.Context, rows, cols uint16) error {
	return t.p.envdUpdatePTY(ctx, t.conn, t.pid, cols, rows)
}

func (t *terminal) Wait(ctx context.Context) (int, error) {
	select {
	case <-t.done:
		t.exitMu.Lock()
		defer t.exitMu.Unlock()
		return t.exitCode, t.exitErr
	case <-ctx.Done():
		return -1, ctx.Err()
	}
}

func (t *terminal) Close() error {
	t.closeOnce.Do(func() {
		sigCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if err := t.p.envdSendSignal(sigCtx, t.conn, t.pid, "SIGNAL_SIGTERM"); err != nil {
			t.p.log.Warn("e2b: terminal SIGTERM failed", "pid", t.pid, "err", err)
		}
		cancel()
		// Interactive POSIX shells ignore SIGTERM; escalate to SIGKILL with its
		// own dedicated timeout so a slow/timed-out SIGTERM never starves SIGKILL.
		grace := t.p.clock.NewTimer(150 * time.Millisecond)
		select {
		case <-t.done:
		case <-grace.C():
			killCtx, killCancel := context.WithTimeout(context.Background(), 2*time.Second)
			if err := t.p.envdSendSignal(killCtx, t.conn, t.pid, "SIGNAL_SIGKILL"); err != nil {
				t.p.log.Warn("e2b: terminal SIGKILL failed", "pid", t.pid, "err", err)
			}
			killCancel()
		}
		grace.Stop()
		t.cancel()
		t.outR.Close()
		t.stream.Close()
		<-t.done
	})
	return nil
}
