//go:build darwin || linux

package hostexec

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

// Every binary that links an Executor is a shim when started as one, test
// binaries included, before any main or TestMain runs.
func init() {
	if rec := os.Getenv(shimEnv); rec != "" {
		syscall.CloseOnExec(3) // the command must not hold ready open
		os.Exit(runShim(rec, os.Stdin, os.NewFile(3, "ready")))
	}
}

// inFifo is a terminal record's input; the shim holds it open from before
// it reports ready until it exits, so opening it without a reader (ENXIO)
// means the session ended.
const inFifo = "in"

// inbox is a terminal's input fifo, open for reading and writing: input
// sent right after the start must find a reader, or frame takes the
// session for ended and drops it, and the shim's own write end keeps the
// last writer closing from being an end.
type inbox = *os.File

// term is a terminal's master.
type term struct{ out *os.File }

func (t *term) write(b []byte) (int, error)    { return t.out.Write(b) }
func (t *term) resize(rows, cols uint16) error { return setSize(t.out, rows, cols) }

// hangup is a no-op: the master reads EIO once no slave is open.
func (t *term) hangup() {}

// child is the command a shim started; its group is its pid.
type child struct {
	cmd   *exec.Cmd
	start string
}

func (c *child) pid() int { return c.cmd.Process.Pid }
func (c *child) kill()    { signalGroup(c.pid(), syscall.SIGKILL) }

func (c *child) wait() *os.ProcessState {
	_ = c.cmd.Wait() // the outcome is read from ProcessState
	return c.cmd.ProcessState
}

func createOut(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
}

// startShimmed starts spec in its own process group: on a fresh terminal
// as a session leader when TTY is set, else with stdin closed (or
// spec.Stdin) and merged output piped to the returned reader.
func startShimmed(rec string, spec shimSpec) (*child, *os.File, *term, inbox, error) {
	cmd := &exec.Cmd{Path: spec.Path, Args: spec.Argv, Dir: spec.Dir, Env: spec.Env}
	if !spec.TTY {
		stdin, err := stdinFile(spec.Stdin)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		defer closeFile(stdin)
		outR, outW, err := os.Pipe()
		if err != nil {
			return nil, nil, nil, nil, err
		}
		defer outW.Close()
		if stdin != nil { // a typed nil would reach exec as a nil *os.File
			cmd.Stdin = stdin
		}
		cmd.Stdout, cmd.Stderr = outW, outW
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if err := cmd.Start(); err != nil {
			outR.Close()
			return nil, nil, nil, nil, err
		}
		return started(cmd), outR, nil, nil, nil
	}
	in, err := openInput(rec)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	master, slave, err := openTTY(spec.Rows, spec.Cols)
	if err != nil {
		in.Close()
		return nil, nil, nil, nil, err
	}
	defer slave.Close()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := cmd.Start(); err != nil {
		master.Close()
		in.Close()
		return nil, nil, nil, nil, err
	}
	return started(cmd), master, &term{out: master}, in, nil
}

// openInput makes rec's input fifo and opens it.
func openInput(rec string) (inbox, error) {
	p := filepath.Join(rec, inFifo)
	if err := syscall.Mkfifo(p, 0o600); err != nil {
		return nil, err
	}
	return os.OpenFile(p, os.O_RDWR, 0)
}

func started(cmd *exec.Cmd) *child {
	c := &child{cmd: cmd}
	c.start, _ = procStart(cmd.Process.Pid)
	return c
}

// feed applies the input fifo's frames to the terminal until the shim
// exits.
func feed(in inbox, t *term) { applyFrames(in, t) }

// frame writes one input frame to rec's fifo. It reports false when no
// shim reads it any more: the session has ended.
func frame(rec string, kind byte, body []byte) (bool, error) {
	if len(body) > maxFrameBytes {
		return false, refuse(CodeInvalid, "input frame is %d bytes, over %d", len(body), maxFrameBytes)
	}
	f, err := os.OpenFile(filepath.Join(rec, inFifo), os.O_WRONLY|syscall.O_NONBLOCK, 0)
	if errors.Is(err, syscall.ENXIO) || errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	return writeAllFrame(f, encodeFrame(kind, body))
}

// writeAllFrame writes the entire encoded frame, looping over short writes,
// EINTR, and bounded EAGAIN backpressure so a non-blocking FIFO never leaves a
// torn frame on the wire.
func writeAllFrame(w io.Writer, buf []byte) (bool, error) {
	const (
		maxEagainRetries = 200
		eagainBackoff    = 5 * time.Millisecond
	)
	retries := 0
	for len(buf) > 0 {
		n, err := w.Write(buf)
		buf = buf[n:]
		if err == nil {
			if n == 0 {
				return true, io.ErrShortWrite
			}
			retries = 0
			continue
		}
		if errors.Is(err, syscall.EPIPE) {
			return false, nil
		}
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EWOULDBLOCK) {
			retries++
			if retries > maxEagainRetries {
				return true, err
			}
			time.Sleep(eagainBackoff)
			continue
		}
		return true, err
	}
	return true, nil
}
