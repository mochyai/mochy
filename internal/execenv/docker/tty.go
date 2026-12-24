package docker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/moby/moby/client"

	"github.com/mochyai/mochy/internal/execenv"
)

// A terminal process's output and input go through the attach of its
// exec, which only the process that started it holds. That process keeps
// the output in memory; another one sees only the seal, as the old runner
// served a terminal process only to the server that started it.

type ttyKey struct{ cid, rec string }

type ttyProc struct {
	pr  procs
	key execenv.StartKey
	att client.HijackedResponse
	max int

	mu      sync.Mutex
	out     []byte
	eof     bool
	changed chan struct{}
	exit    *execenv.Exit
	closed  bool
}

// startTTY starts the runner's exec attached and keeps its terminal.
func (p *Provider) startTTY(ctx context.Context, cid string, key execenv.StartKey, execID string) error {
	r := rec(key)
	att, err := p.cli.ExecAttach(ctx, execID, client.ExecAttachOptions{TTY: true})
	if err != nil {
		return p.failStart(ctx, cid, r, err)
	}
	t := &ttyProc{pr: procs{&world{p: p, id: cid}}, key: key, att: att.HijackedResponse, max: p.cfg.MaxOutputBytes, changed: make(chan struct{})}
	p.mu.Lock()
	p.ttys[ttyKey{cid, r}] = t
	p.mu.Unlock()
	go t.copy()
	return nil
}

func (p *Provider) tty(cid, r string) *ttyProc {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.ttys[ttyKey{cid, r}]
}

func (p *Provider) dropTTY(cid, r string) {
	p.mu.Lock()
	t := p.ttys[ttyKey{cid, r}]
	delete(p.ttys, ttyKey{cid, r})
	p.mu.Unlock()
	if t != nil {
		t.close()
	}
}

// copy keeps the terminal's output, past the cap only draining it, so the
// command never blocks on a full terminal.
func (t *ttyProc) copy() {
	buf := make([]byte, 32<<10)
	for {
		n, err := t.att.Reader.Read(buf)
		t.mu.Lock()
		if keep := min(n, t.max-len(t.out)); keep > 0 {
			t.out = append(t.out, buf[:keep]...)
		}
		if err != nil {
			t.eof = true
		}
		close(t.changed)
		t.changed = make(chan struct{})
		t.mu.Unlock()
		if err != nil {
			return
		}
	}
}

func (t *ttyProc) close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.closed {
		t.closed = true
		t.att.Close()
	}
}

// read serves off from the kept output; at its end after EOF it adds the
// seal, which the runner wrote before the terminal closed.
func (t *ttyProc) read(ctx context.Context, off int64, max int) (execenv.Chunk, error) {
	for {
		t.mu.Lock()
		size, eof, changed := int64(len(t.out)), t.eof, t.changed
		if off > size {
			t.mu.Unlock()
			return execenv.Chunk{}, fmt.Errorf("docker: read off %d past %d", off, size)
		}
		data := append([]byte(nil), t.out[off:min(size, off+int64(max))]...)
		t.mu.Unlock()
		c := execenv.Chunk{Data: data, Next: off + int64(len(data))}
		if eof && c.Next == size {
			e, err := t.wait(ctx)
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

// wait is the seal once the terminal ended.
func (t *ttyProc) wait(ctx context.Context) (execenv.Exit, error) {
	for {
		t.mu.Lock()
		eof, changed, exit := t.eof, t.changed, t.exit
		t.mu.Unlock()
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
	x, err := t.pr.waitSeal(ctx, t.key)
	if err != nil {
		return execenv.Exit{}, err
	}
	e := x.exit()
	t.mu.Lock()
	t.exit = &e
	t.mu.Unlock()
	return e, nil
}

// write types data on the terminal; input once it ended is dropped.
func (t *ttyProc) write(data []byte) error {
	t.mu.Lock()
	ended := t.eof || t.closed
	t.mu.Unlock()
	if ended {
		return nil
	}
	if _, err := t.att.Conn.Write(data); err != nil {
		t.mu.Lock()
		ended = t.eof || t.closed
		t.mu.Unlock()
		if ended || errors.Is(err, io.ErrClosedPipe) {
			return nil
		}
		return fmt.Errorf("docker: terminal input: %w", err)
	}
	return nil
}
