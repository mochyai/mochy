//go:build darwin || linux || windows

package hostexec

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// A command does not run as the Executor's child but as the child of a
// shim: this binary run again with shimEnv naming the record. The shim
// lives apart from the Executor (a session of its own; on Windows a
// console of its own), so an Executor that exits or restarts takes nothing
// with it: the shim keeps a terminal open, feeds it the input channel, and
// writes exit.json when the command exits. A restarted Executor reads the
// exit status the old one would have, and still reaches the terminal.
const shimEnv = "MOCHY_HOSTEXEC_SHIM"

// shimSpec is the command a shim runs, read from its stdin so the
// environment never lands on disk. Path is already resolved.
type shimSpec struct {
	Path  string   `json:"path"`
	Argv  []string `json:"argv"`
	Dir   string   `json:"dir"`
	Env   []string `json:"env"`
	Stdin []byte   `json:"stdin,omitempty"`
	TTY   bool     `json:"tty,omitempty"`
	Rows  uint16   `json:"rows,omitempty"`
	Cols  uint16   `json:"cols,omitempty"`
	Keep  int64    `json:"keep,omitempty"`
}

// Input frames on a terminal's input channel: a kind byte, a big-endian
// length, then the payload (the bytes to type, or rows and cols).
const (
	frameData     = 'd'
	frameResize   = 'r'
	maxFrameBytes = 1 << 20
)

// runShim starts the command of rec and reports on ready: nothing (and
// EOF) once meta.json is written, else why it could not start.
func runShim(rec string, specIn io.Reader, ready io.WriteCloser) int {
	var spec shimSpec
	err := json.NewDecoder(specIn).Decode(&spec)
	var dst, out *os.File
	if err == nil {
		dst, err = createOut(filepath.Join(rec, "out"))
	}
	var c *child
	var t *term
	var in inbox
	if err == nil {
		c, out, t, in, err = startShimmed(rec, spec)
	}
	if err == nil {
		err = writeMeta(rec, c, spec.TTY)
		if err != nil {
			c.kill()
		}
	}
	if err != nil {
		if t != nil {
			t.hangup()
		}
		if out != nil {
			out.Close()
		}
		if dst != nil {
			dst.Close()
		}
		fmt.Fprint(ready, err.Error())
		ready.Close()
		return 1
	}
	ready.Close()
	output := copyOutput(newSegWriter(rec, spec.Keep, dst), out)
	if t != nil {
		go feed(in, t)
	}
	st := c.wait() // the outcome is read from the state
	if t != nil {
		t.hangup()
	}
	x := exitRec{Exit: exitOf(st)}
	if size, err := output.finalSize(rec); err == nil {
		x.Size = size
		_ = writeJSON(filepath.Join(rec, "exit.json"), x) // fails only if released meanwhile
	}
	return 0
}

// writeMeta records the command's group, the start times that tell its
// leader and this shim from a process that later reuses their pid, and
// this boot.
func writeMeta(rec string, c *child, tty bool) error {
	m := meta{PGID: c.pid(), Start: c.start, Shim: os.Getpid(), TTY: tty, Boot: os.Getenv(shimBootEnv)}
	m.ShimStart, _ = procStart(m.Shim)
	return writeJSON(filepath.Join(rec, "meta.json"), m)
}

// shimBootEnv hands the Executor's boot id to the shim, which records it.
const shimBootEnv = "MOCHY_HOSTEXEC_BOOT"

type shimOutput struct {
	mu   sync.Mutex
	dst  *segWriter
	done chan struct{}
}

func copyOutput(dst *segWriter, src io.Reader) *shimOutput {
	o := &shimOutput{dst: dst, done: make(chan struct{})}
	go func() {
		defer close(o.done)
		defer dst.Close()
		_, _ = io.Copy(o, src) // pipe EOF/close ends capture; write errors are tracked inside segWriter
	}()
	return o
}

func (o *shimOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.dst == nil {
		return 0, os.ErrClosed
	}
	return o.dst.Write(p)
}

// A descendant can hold the pipe open past the grace period. Stop appending
// between writes so every byte a live reader could see is in the final size.
func (o *shimOutput) finalSize(rec string) (int64, error) {
	timer := time.NewTimer(sealGrace)
	select {
	case <-o.done:
	case <-timer.C:
	}
	timer.Stop()
	o.mu.Lock()
	o.dst = nil
	o.mu.Unlock()
	return outSize(rec)
}

// applyFrames applies the input frames read from r to the terminal until
// r ends; ok is false once the terminal is closed.
func applyFrames(r io.Reader, t *term) (ok bool) {
	var hdr [5]byte
	for {
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			return true
		}
		size := binary.BigEndian.Uint32(hdr[1:])
		if size > maxFrameBytes {
			return true
		}
		body := make([]byte, size)
		if _, err := io.ReadFull(r, body); err != nil {
			return true
		}
		var err error
		switch hdr[0] {
		case frameData:
			_, err = t.write(body)
		case frameResize:
			if len(body) == 4 {
				err = t.resize(binary.BigEndian.Uint16(body[:2]), binary.BigEndian.Uint16(body[2:]))
			}
		}
		if errors.Is(err, os.ErrClosed) {
			return false
		}
	}
}

// encodeFrame is one input frame of kind with body.
func encodeFrame(kind byte, body []byte) []byte {
	b := make([]byte, 5, 5+len(body))
	b[0] = kind
	binary.BigEndian.PutUint32(b[1:], uint32(len(body)))
	return append(b, body...)
}
