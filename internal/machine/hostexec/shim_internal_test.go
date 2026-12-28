//go:build darwin || linux

package hostexec

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/mochyai/mochy/internal/testkit"
)

func TestProcStart(t *testing.T) {
	a, ok := procStart(os.Getpid())
	if !ok || a == "" {
		t.Fatalf("own start = %q %v", a, ok)
	}
	if b, _ := procStart(os.Getpid()); b != a {
		t.Fatalf("start changed: %q then %q", a, b)
	}
	if _, ok := procStart(1 << 30); ok {
		t.Fatal("a pid that cannot exist has a start time")
	}
}

// A record whose group id now belongs to another process (its start time
// differs) is not the command's: Kill and Interrupt leave that process
// alone (code:platform#69).
func TestReusedPGIDIsNotSignalled(t *testing.T) {
	x, err := New(Config{Dir: t.TempDir(), BootID: "boot", Shell: "/bin/sh"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(x.Close)
	root := t.TempDir()
	res, err := x.ensure(EnsureReq{Key: "w", Root: root})
	if err != nil {
		t.Fatal(err)
	}
	world := World{Key: "w", Inc: res.Inc}
	other := exec.Command("sleep", "30")
	other.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Process.Kill(); _ = other.Wait() })
	w, err := x.lookup(world)
	if err != nil {
		t.Fatal(err)
	}
	rec := x.recDir(w, "k")
	if err := os.MkdirAll(rec, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(filepath.Join(rec, "meta.json"), meta{PGID: other.Process.Pid, Start: "not-its-start", Boot: "boot"}); err != nil {
		t.Fatal(err)
	}
	if err := x.interrupt(KeyReq{World: world, Key: "k"}); err != nil {
		t.Fatal(err)
	}
	if err := x.kill(context.Background(), KillReq{World: world, Key: "k", GraceMS: 100}); err != nil {
		t.Fatal(err)
	}
	if err := x.release(KeyReq{World: world, Key: "k"}); err != nil {
		t.Fatal(err)
	}
	if !groupAlive(other.Process.Pid) {
		t.Fatal("the process that reused the group id was signalled")
	}
}

// Release stops the shim as well as the command, and only then deletes
// the record: a shim still sealing would write into a deleted record.
func TestReleaseStopsTheShim(t *testing.T) {
	x, err := New(Config{Dir: t.TempDir(), BootID: "boot", Shell: "/bin/sh"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(x.Close)
	res, err := x.ensure(EnsureReq{Key: "w", Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	world := World{Key: "w", Inc: res.Inc}
	if err := x.start(StartReq{World: world, Key: "k", Argv: []string{"sleep", "30"}}); err != nil {
		t.Fatal(err)
	}
	w, err := x.lookup(world)
	if err != nil {
		t.Fatal(err)
	}
	rec := x.recDir(w, "k")
	m, ok := readMeta(rec)
	if !ok || !m.shimAlive() {
		t.Fatalf("meta %+v, %v; want a running shim", m, ok)
	}
	if err := x.release(KeyReq{World: world, Key: "k"}); err != nil {
		t.Fatal(err)
	}
	if m.shimAlive() {
		t.Fatal("release left the shim running")
	}
	// The killed command was the shim's child; with the shim gone it is a
	// zombie of init until init reaps it, and a zombie still answers kill 0.
	testkit.Eventually(t, "the released command's group to die", shimGone, func() bool { return !groupAlive(m.PGID) })
	if _, err := os.Stat(rec); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("record after release: %v", err)
	}
}

type flakyFrameWriter struct {
	buf   bytes.Buffer
	steps []error
	step  int
}

func (w *flakyFrameWriter) Write(p []byte) (int, error) {
	if w.step < len(w.steps) {
		err := w.steps[w.step]
		w.step++
		if err != nil {
			return 0, err
		}
	}
	n := min(len(p), 3) // force partial short writes
	w.buf.Write(p[:n])
	return n, nil
}

func TestWriteAllFrameHandlesShortWritesAndCap(t *testing.T) {
	payload := []byte("hello-terminal-frame-payload")
	enc := encodeFrame(frameData, payload)
	fw := &flakyFrameWriter{steps: []error{syscall.EINTR, syscall.EAGAIN, nil, syscall.EAGAIN}}
	alive, err := writeAllFrame(fw, enc)
	if !alive || err != nil {
		t.Fatalf("writeAllFrame = alive=%v err=%v", alive, err)
	}
	if !bytes.Equal(fw.buf.Bytes(), enc) {
		t.Fatalf("written bytes mismatch: got %q, want %q", fw.buf.Bytes(), enc)
	}

	// EPIPE reports session ended (alive=false, err=nil).
	epipe := &flakyFrameWriter{steps: []error{syscall.EPIPE}}
	alive, err = writeAllFrame(epipe, enc)
	if alive || err != nil {
		t.Fatalf("EPIPE writeAllFrame = alive=%v err=%v, want false, nil", alive, err)
	}

	// Oversized input frame is refused before opening FIFO.
	oversized := make([]byte, maxFrameBytes+1)
	if _, err := frame(t.TempDir(), frameData, oversized); err == nil {
		t.Fatal("oversized frame succeeded, want refusal")
	}

	// Oversized header in applyFrames stops cleanly without OOM allocation.
	var hdr [5]byte
	hdr[0] = frameData
	binary.BigEndian.PutUint32(hdr[1:], maxFrameBytes+1)
	if ok := applyFrames(bytes.NewReader(hdr[:]), &term{}); !ok {
		t.Fatal("applyFrames returned false on oversized header")
	}
}
