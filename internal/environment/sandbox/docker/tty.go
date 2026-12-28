package docker

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/moby/moby/client"

	"github.com/mochyai/mochy/internal/environment/sandbox/posix"
	"github.com/mochyai/mochy/internal/execenv"
)

// A terminal process's output and input go through the attach of its
// exec, which only the process that started it holds. That process keeps
// the output in memory; another one sees only the seal.

type ttyKey struct{ cid, rec string }

type ttyProc struct {
	pr  procs
	key execenv.StartKey
	att client.HijackedResponse
	buf *posix.TTYBuffer
}

// startTTY starts the runner's exec attached and keeps its terminal.
func (p *Provider) startTTY(ctx context.Context, cid string, key execenv.StartKey, execID string) error {
	r := posix.RecDir(key)
	att, err := p.cli.ExecAttach(ctx, execID, client.ExecAttachOptions{TTY: true})
	if err != nil {
		return p.failStart(ctx, cid, r, err)
	}
	t := &ttyProc{
		pr:  procs{&world{p: p, id: cid}},
		key: key,
		att: att.HijackedResponse,
		buf: posix.NewTTYBuffer(p.cfg.MaxOutputBytes),
	}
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
		if n > 0 {
			t.buf.Append(buf[:n])
		}
		if err != nil {
			t.buf.MarkEOF()
			return
		}
	}
}

func (t *ttyProc) close() {
	if t.buf.Close() {
		t.att.Close()
	}
}

func (t *ttyProc) waitSeal(ctx context.Context) (execenv.Exit, error) {
	x, err := t.pr.waitSeal(ctx, t.key)
	if err != nil {
		return execenv.Exit{}, err
	}
	return x.Exit(), nil
}

// read serves off from the kept output; at its end after EOF it adds the
// seal, which the runner wrote before the terminal closed.
func (t *ttyProc) read(ctx context.Context, off int64, maxBytes int) (execenv.Chunk, error) {
	return t.buf.Read(ctx, "docker", off, maxBytes, t.waitSeal)
}

// wait is the seal once the terminal ended.
func (t *ttyProc) wait(ctx context.Context) (execenv.Exit, error) {
	return t.buf.Wait(ctx, t.waitSeal)
}

// write types data on the terminal; input once it ended is dropped.
func (t *ttyProc) write(data []byte) error {
	if t.buf.Ended() {
		return nil
	}
	if _, err := t.att.Conn.Write(data); err != nil {
		if t.buf.Ended() || errors.Is(err, io.ErrClosedPipe) {
			return nil
		}
		return fmt.Errorf("docker: terminal input: %w", err)
	}
	return nil
}
