//go:build darwin || linux

package fake

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
)

// AttachTerminal starts t.Argv in a new session on a fresh PTY, in the
// world's root. Destroy and RestartWorld close it.
func (p *Provisioner) AttachTerminal(ctx context.Context, ref execenv.Ref, t execenv.TermSpec) (execenv.Terminal, error) {
	if len(t.Argv) == 0 {
		return nil, fmt.Errorf("fake: terminal needs argv")
	}
	b := p.b
	b.mu.Lock()
	w, err := b.lookup(ref)
	b.mu.Unlock()
	if err != nil {
		return nil, err
	}
	term, err := startTerminal(b, w, t)
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	gone := w.destroyed
	if !gone {
		w.terms[term] = struct{}{}
	}
	b.mu.Unlock()
	if gone {
		term.Close()
		return nil, execenv.ErrNotFound
	}
	return term, nil
}

func startTerminal(b *Backend, w *world, t execenv.TermSpec) (*terminal, error) {
	env := commandEnv(t.Env)
	path, err := lookPath(t.Argv[0], env, w.root)
	if err != nil {
		return nil, err
	}
	master, slavePath, err := openPTY()
	if err != nil {
		return nil, err
	}
	slave, err := os.OpenFile(slavePath, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		master.Close()
		return nil, err
	}
	defer slave.Close()
	if t.Rows > 0 && t.Cols > 0 {
		if err := setSize(master, t.Rows, t.Cols); err != nil {
			master.Close()
			return nil, err
		}
	}
	cmd := &exec.Cmd{
		Path: path, Args: t.Argv, Dir: w.root, Env: env,
		Stdin: slave, Stdout: slave, Stderr: slave,
		SysProcAttr: &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0},
	}
	if err := cmd.Start(); err != nil {
		master.Close()
		return nil, err
	}
	term := &terminal{b: b, w: w, master: master, pid: cmd.Process.Pid, exited: make(chan struct{})}
	go func() {
		_ = cmd.Wait() // a terminal reports no exit status
		close(term.exited)
	}()
	return term, nil
}

type terminal struct {
	b      *Backend
	w      *world
	master *os.File
	pid    int // session and process group leader
	exited chan struct{}
	once   sync.Once
}

// Read maps the end of the session (EIO from a master whose slave closed,
// or a closed master) to io.EOF.
func (t *terminal) Read(p []byte) (int, error) {
	n, err := t.master.Read(p)
	if err != nil && (errors.Is(err, syscall.EIO) || errors.Is(err, os.ErrClosed)) {
		err = io.EOF
	}
	return n, err
}

func (t *terminal) Write(p []byte) (int, error) { return t.master.Write(p) }

func (t *terminal) Resize(ctx context.Context, rows, cols uint16) error {
	return setSize(t.master, rows, cols)
}

func (t *terminal) Waiter() execenv.TerminalWaiter { return nil }

// Close kills the session's process group, then closes the master.
func (t *terminal) Close() error {
	var err error
	t.once.Do(func() {
		signalGroup(t.pid, syscall.SIGKILL)
		timer := time.NewTimer(5 * time.Second)
		select {
		case <-t.exited:
		case <-timer.C:
		}
		timer.Stop()
		err = t.master.Close()
		t.b.mu.Lock()
		delete(t.w.terms, t)
		t.b.mu.Unlock()
	})
	return err
}
