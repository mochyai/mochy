//go:build darwin || linux

package fake

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
)

// processEnv and defaultShell mirror the machine provider: the host's own
// environment plus non-interactive defaults, and Script in a non-login shell.
var processEnv = []string{"TERM=dumb", "NO_COLOR=1", "PAGER=cat", "GIT_PAGER=cat", "GH_PAGER=cat"}

const defaultShell = "/bin/sh"

func commandEnv(env []string) []string {
	return append(append(os.Environ(), processEnv...), env...)
}

// argv is c's command: Argv, or Script in c.Shell (defaultShell when empty),
// worded for its dialect as the machine provider does.
func argv(c execenv.Cmd) []string {
	if c.Script == "" {
		return c.Argv
	}
	sh := c.Shell
	if sh == "" {
		sh = defaultShell
	}
	if name := strings.TrimSuffix(strings.ToLower(filepath.Base(sh)), ".exe"); name == "pwsh" || name == "powershell" {
		return []string{sh, "-Command", c.Script}
	}
	return []string{sh, "-c", c.Script}
}

func (x process) Kill(ctx context.Context, key execenv.StartKey, grace time.Duration) error {
	b := x.v.p.b
	b.mu.Lock()
	w, err := x.world()
	if err != nil {
		b.mu.Unlock()
		return err
	}
	pr, ok := w.procs[key]
	if !ok {
		w.procs[key] = sealed(execenv.Exit{Aborted: true}, nil)
		b.broadcast()
		b.mu.Unlock()
		return nil
	}
	pgid, done, exited := pr.pgid, pr.done, pr.exit != nil
	b.mu.Unlock()
	if pgid == 0 {
		return nil
	}
	if !exited {
		signalGroup(pgid, syscall.SIGTERM)
		t := time.NewTimer(grace)
		select {
		case <-done:
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		}
		t.Stop()
	}
	// The main process may be gone while descendants of its group remain.
	signalGroup(pgid, syscall.SIGKILL)
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Write types data on the process's terminal.
func (x process) Write(ctx context.Context, key execenv.StartKey, data []byte) error {
	pr, err := x.proc(key)
	if err != nil {
		return err
	}
	if pr.pty == nil {
		return execenv.ErrStdinClosed
	}
	select {
	case <-pr.done:
		return nil
	default:
	}
	if _, err := pr.pty.Write(data); err != nil && !errors.Is(err, os.ErrClosed) {
		return err
	}
	return nil
}

// Interrupt sends SIGINT to the process group while it runs.
func (x process) Interrupt(ctx context.Context, key execenv.StartKey) error {
	pr, err := x.proc(key)
	if err != nil || pr.pgid == 0 {
		return err
	}
	select {
	case <-pr.done:
	default:
		signalGroup(pr.pgid, syscall.SIGINT)
	}
	return nil
}

// proc is the record of key.
func (x process) proc(key execenv.StartKey) (*proc, error) {
	b := x.v.p.b
	b.mu.Lock()
	defer b.mu.Unlock()
	w, err := x.world()
	if err != nil {
		return nil, err
	}
	pr, ok := w.procs[key]
	if !ok {
		return nil, execenv.ErrNotFound
	}
	return pr, nil
}

func (x process) Release(ctx context.Context, key execenv.StartKey) error {
	b := x.v.p.b
	b.mu.Lock()
	defer b.mu.Unlock()
	w, err := x.world()
	if err != nil {
		return err
	}
	if pr, ok := w.procs[key]; ok && pr.pgid != 0 && pr.exit == nil {
		signalGroup(pr.pgid, syscall.SIGKILL)
	}
	delete(w.procs, key)
	b.broadcast()
	return nil
}

// signalGroup ignores ESRCH (the group is gone) and EPERM (macOS answers it
// for a group of zombies only).
func signalGroup(pgid int, sig syscall.Signal) { _ = syscall.Kill(-pgid, sig) } // ESRCH/EPERM mean group is already gone

// spawn starts c in its own process group with merged output; b.mu must be
// held. An error means nothing was started.
func (b *Backend) spawn(w *world, c execenv.Cmd) (*proc, error) {
	dir, err := resolve(w.root, c.Dir)
	if err != nil {
		return nil, err
	}
	args := argv(c)
	env := commandEnv(c.Env)
	path, err := lookPath(args[0], env, dir.Path)
	if err != nil {
		return nil, err
	}
	cmd := &exec.Cmd{Path: path, Args: args, Dir: dir.Path, Env: env}
	pr := &proc{keep: c.Keep, done: make(chan struct{})}
	var r *os.File
	if c.TTY {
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
		cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
		if err := cmd.Start(); err != nil {
			master.Close()
			return nil, err
		}
		r, pr.pty = master, master
	} else {
		stdin, err := stdinFile(c.Stdin)
		if err != nil {
			return nil, err
		}
		var wr *os.File
		if r, wr, err = os.Pipe(); err != nil {
			closeFile(stdin)
			return nil, err
		}
		cmd.Stdout, cmd.Stderr = wr, wr
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if stdin != nil { // a typed nil would reach exec as a nil *os.File
			cmd.Stdin = stdin
		}
		err = cmd.Start()
		wr.Close()
		closeFile(stdin)
		if err != nil {
			r.Close()
			return nil, err
		}
	}
	pr.pgid = cmd.Process.Pid
	drained := make(chan struct{})
	go b.collect(pr, r, drained)
	go b.sealAfter(pr, cmd, r, drained)
	return pr, nil
}

func (b *Backend) collect(pr *proc, r *os.File, drained chan<- struct{}) {
	defer close(drained)
	buf := make([]byte, 32<<10)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			b.mu.Lock()
			pr.out = append(pr.out, buf[:n]...)
			pr.rotate()
			b.broadcast()
			b.mu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

// sealAfter waits for the main process, collects output for at most
// SealGrace more, then seals: descendants holding the pipe cannot delay Exit.
func (b *Backend) sealAfter(pr *proc, cmd *exec.Cmd, r *os.File, drained <-chan struct{}) {
	_ = cmd.Wait() // the outcome is read from ProcessState
	t := time.NewTimer(execenv.SealGrace)
	select {
	case <-drained:
	case <-t.C:
	}
	t.Stop()
	r.Close()
	<-drained
	e := exitOf(cmd.ProcessState)
	b.mu.Lock()
	defer b.mu.Unlock()
	if pr.lost {
		e = execenv.Exit{Lost: true}
	}
	pr.exit = &e
	close(pr.done)
	b.broadcast()
}
