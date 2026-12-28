//go:build windows

package hostexec

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"
)

// Every binary that links an Executor is a shim when started as one, test
// binaries included, before any main or TestMain runs. Windows hands a
// child no extra descriptors, so the shim reports on its stdout.
func init() {
	if rec := os.Getenv(shimEnv); rec != "" {
		os.Exit(runShim(rec, os.Stdin, os.Stdout))
	}
}

// startShim starts shim with ready as its stdout; reading ready ends once
// the shim has reported. Only the standard handles are inherited, so the
// command the shim starts does not hold ready open.
func startShim(shim *exec.Cmd) (io.ReadCloser, error) {
	ready, readyW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	shim.Stdout = readyW
	err = shim.Start()
	readyW.Close()
	if err != nil {
		ready.Close()
		return nil, err
	}
	return ready, nil
}

// child is the command a shim started and the job holding its tree. The
// job handle stays open until the shim exits: closing it then kills what
// the command left running.
type child struct {
	proc  *os.Process
	job   windows.Handle
	start string
}

func (c *child) pid() int { return c.proc.Pid }
func (c *child) kill()    { _ = windows.TerminateJobObject(c.job, killCode) } // best-effort kill; job may have exited already

// wait waits for the command alone, not for os/exec's copy of its stdin,
// which a descendant may hold open.
func (c *child) wait() *os.ProcessState {
	st, _ := c.proc.Wait() // nil ProcessState on wait failure is handled by callers as lost exit
	return st
}

// startShimmed starts spec in a job of its own: on a fresh pseudoconsole
// when TTY is set, else with spec.Stdin (or nothing) as stdin and merged
// output piped to the returned reader.
func startShimmed(rec string, spec shimSpec) (*child, *os.File, *term, inbox, error) {
	cmd := &exec.Cmd{Path: spec.Path, Args: spec.Argv, Dir: spec.Dir, Env: spec.Env}
	if !spec.TTY {
		if len(spec.Stdin) > 0 {
			cmd.Stdin = bytes.NewReader(spec.Stdin)
		}
		outR, outW, err := os.Pipe()
		if err != nil {
			return nil, nil, nil, 0, err
		}
		defer outW.Close()
		cmd.Stdout, cmd.Stderr = outW, outW
		detach(cmd)
		job, start, err := startInJob(cmd, true)
		if err != nil {
			outR.Close()
			return nil, nil, nil, 0, err
		}
		return &child{proc: cmd.Process, job: job, start: start}, outR, nil, 0, nil
	}
	in, err := listen(rec)
	if err != nil {
		return nil, nil, nil, 0, err
	}
	c, t, err := startOnConsole(cmd, spec.Rows, spec.Cols)
	if err != nil {
		_ = windows.CloseHandle(windows.Handle(in))
		return nil, nil, nil, 0, err
	}
	return c, t.out, t, in, nil
}

// createOut creates a record's out for the command's tree to write. Not
// for append: Windows grants that handle append access only, and Git for
// Windows' POSIX tools cannot write to it; out is new, and the tree shares
// this one handle and its offset. Shared for delete, unlike os.OpenFile:
// every process of the tree holds the handle until the kernel closes its
// handles, which comes after the job counts it gone, and a release must
// be able to remove the record meanwhile, as on Unix.
func createOut(path string) (*os.File, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(h), path), nil
}

// inFile names a terminal record's input pipe. The pipe is the shim's
// while it lives, so a pipe that cannot be found means the session ended.
const inFile = "in"

// inbox is the server end of a terminal's input pipe.
type inbox windows.Handle

// listen creates rec's input pipe, inbound only, refusing remote clients
// and any other server of the name, and records its name in the record.
func listen(rec string) (inbox, error) {
	name := `\\.\pipe\mochy-hostexec-` + hashName(rec+newInc())
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0, err
	}
	h, err := windows.CreateNamedPipe(p, windows.PIPE_ACCESS_INBOUND|windows.FILE_FLAG_FIRST_PIPE_INSTANCE,
		windows.PIPE_TYPE_BYTE|windows.PIPE_READMODE_BYTE|windows.PIPE_WAIT|windows.PIPE_REJECT_REMOTE_CLIENTS,
		1, 0, 64<<10, 0, nil)
	if err != nil {
		return 0, err
	}
	if err := writeAtomic(filepath.Join(rec, inFile), []byte(name)); err != nil {
		_ = windows.CloseHandle(h)
		return 0, err
	}
	return inbox(h), nil
}

// feed applies each client's frames to the terminal until the shim exits;
// a client sends one frame and disconnects, perhaps before the shim takes
// it (connected, or already closing: its frame is still in the pipe).
func feed(in inbox, t *term) {
	h := windows.Handle(in)
	for {
		err := windows.ConnectNamedPipe(h, nil)
		if err != nil && !errors.Is(err, windows.ERROR_PIPE_CONNECTED) && !errors.Is(err, windows.ERROR_NO_DATA) {
			return
		}
		ok := applyFrames(pipeReader(h), t)
		_ = windows.DisconnectNamedPipe(h)
		if !ok {
			return
		}
	}
}

// pipeReader reads a connected pipe until its client disconnects.
type pipeReader windows.Handle

func (r pipeReader) Read(b []byte) (int, error) {
	var n uint32
	err := windows.ReadFile(windows.Handle(r), b, &n, nil)
	if errors.Is(err, windows.ERROR_BROKEN_PIPE) {
		return int(n), io.EOF
	}
	return int(n), err
}

// pipeBusy bounds waiting for the shim to take the next client.
const pipeBusy = 2 * time.Second

// frame writes one input frame to rec's pipe. It reports false when no
// shim serves it any more: the session has ended.
func frame(rec string, kind byte, body []byte) (bool, error) {
	name, err := readRecord(filepath.Join(rec, inFile))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var f *os.File
	for deadline := time.Now().Add(pipeBusy); ; time.Sleep(5 * time.Millisecond) {
		f, err = os.OpenFile(string(name), os.O_WRONLY, 0)
		if !errors.Is(err, windows.ERROR_PIPE_BUSY) || time.Now().After(deadline) {
			break
		}
	}
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	_, err = f.Write(encodeFrame(kind, body))
	if errors.Is(err, windows.ERROR_NO_DATA) || errors.Is(err, windows.ERROR_BROKEN_PIPE) {
		return false, nil
	}
	return true, err
}
