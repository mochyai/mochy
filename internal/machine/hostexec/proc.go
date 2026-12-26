//go:build darwin || linux || windows

package hostexec

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

const (
	// sealGrace bounds how long the shim still copies output after its
	// main process exits.
	sealGrace = 2 * time.Second
	maxStdin  = 1 << 20
	// maxRead bounds the bytes of one process.read or default fs.read, so
	// its base64 reply fits one chunk; callers read on from the next offset.
	maxRead   = 128 << 10
	maxOutput = 1 << 20 // exec.run output
	pollEvery = 20 * time.Millisecond
	pollMax   = 200 * time.Millisecond
)

// start claims the key with mkdir and starts the process under the same
// claim lock, so a key is never claimed without its process or its seal.
func (e *Executor) start(r StartReq) error {
	if r.Key == "" {
		return refuse(CodeInvalid, "start needs a key")
	}
	if _, err := e.argv(r.Argv, r.Script, r.Shell); err != nil {
		return err
	}
	if len(r.Stdin) > maxStdin || r.TTY && len(r.Stdin) > 0 {
		return refuse(CodeInvalid, "stdin is %d bytes, over %d or on a terminal", len(r.Stdin), maxStdin)
	}
	if r.Keep < 0 || r.TTY && r.Keep > 0 {
		return refuse(CodeInvalid, "keep %d is negative or on a terminal", r.Keep)
	}
	e.wmu.RLock()
	defer e.wmu.RUnlock()
	w, err := e.lookup(r.World)
	if err != nil {
		return err
	}
	rec := e.recDir(w, r.Key)
	e.pmu.Lock()
	defer e.pmu.Unlock()
	if err := os.Mkdir(rec, 0o700); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return nil
		}
		return err
	}
	defer e.notify()
	l, err := e.spawn(w, rec, r)
	if err != nil {
		// Claimed but not started, like a shell that cannot exec.
		msg := []byte("hostexec: " + err.Error() + "\n")
		if werr := os.WriteFile(filepath.Join(rec, "out"), msg, 0o600); werr != nil {
			return werr
		}
		return writeJSON(filepath.Join(rec, "exit.json"), exitRec{Exit: Exit{Code: 127}, Size: int64(len(msg))})
	}
	e.live[rec] = l
	return nil
}

// supervise reaps the shim, which wrote exit.json first unless it died.
func (e *Executor) supervise(rec string, l *live, shim *exec.Cmd) {
	_ = shim.Wait() // the command's outcome is in exit.json
	e.pmu.Lock()
	if e.live[rec] == l {
		delete(e.live, rec)
	}
	e.pmu.Unlock()
	close(l.done)
	e.notify()
}

// withRecord runs fn with key's record directory and sealed state while holding
// e.wmu and e.pmu so a concurrent release cannot remove the record between
// state/meta/output reads or race open handles on Windows.
func (e *Executor) withRecord(ref World, key string, fn func(rec string, x exitRec, sealed bool) error) error {
	e.wmu.RLock()
	defer e.wmu.RUnlock()
	w, err := e.lookup(ref)
	if err != nil {
		return err
	}
	rec := e.recDir(w, key)
	e.pmu.Lock()
	defer e.pmu.Unlock()
	if _, err := os.Stat(rec); errors.Is(err, fs.ErrNotExist) {
		return refuse(CodeNoKey, "key %q", key)
	} else if err != nil {
		return err
	}
	x, sealed, err := e.state(rec)
	if err != nil {
		return err
	}
	return fn(rec, x, sealed)
}

// poll calls try until it reports ready, wait passes or ctx ends; timedOut
// is true when wait passed first. Idle polls back off from pollEvery up to
// pollMax to avoid 50Hz exclusive lock contention, while e.notify() wakes
// waiters immediately on process state transitions.
func (e *Executor) poll(ctx context.Context, wait time.Duration, try func() (bool, error)) (timedOut bool, err error) {
	if wait <= 0 {
		ready, err := try()
		return !ready && err == nil, err
	}
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	delay := pollEvery
	step := time.NewTimer(delay)
	defer step.Stop()
	for {
		changed := e.changes()
		if ready, err := try(); err != nil || ready {
			return false, err
		}
		select {
		case <-changed:
			delay = pollEvery
			if !step.Stop() {
				select {
				case <-step.C:
				default:
				}
			}
			step.Reset(delay)
		case <-step.C:
			delay = min(delay*2, pollMax)
			step.Reset(delay)
		case <-deadline.C:
			return true, nil
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
}

func (e *Executor) read(ctx context.Context, r ProcReadReq) (ProcReadRes, error) {
	if r.Off < 0 || r.Max <= 0 {
		return ProcReadRes{}, refuse(CodeInvalid, "read off %d max %d", r.Off, r.Max)
	}
	res := ProcReadRes{Next: r.Off}
	_, err := e.poll(ctx, time.Duration(r.WaitMS)*time.Millisecond, func() (bool, error) {
		got, ready, err := e.readOnce(r)
		if err != nil || !ready {
			return false, err
		}
		res = got
		return true, nil
	})
	return res, err
}

// readOnce inspects and reads key's output under withRecord so a concurrent
// release cannot remove the record between state and output reads.
func (e *Executor) readOnce(r ProcReadReq) (ProcReadRes, bool, error) {
	var (
		res   ProcReadRes
		ready bool
	)
	err := e.withRecord(r.World, r.Key, func(rec string, x exitRec, sealed bool) error {
		starts, size, err := outState(rec)
		if err != nil {
			return err
		}
		if sealed {
			size = x.Size
		}
		if r.Off > size {
			return refuse(CodeInvalid, "read off %d past %d", r.Off, size)
		}
		if r.Off == size && !sealed {
			return nil
		}
		data, from, err := readOut(rec, starts, r.Off, int64(min(r.Max, maxRead)), size)
		if err != nil {
			return err
		}
		if len(data) == 0 && !sealed {
			return nil
		}
		res = ProcReadRes{Data: data, Next: from + int64(len(data))}
		if sealed && res.Next == size {
			ex := x.Exit
			res.Exit = &ex
		}
		ready = true
		return nil
	})
	return res, ready, err
}

func (e *Executor) wait(ctx context.Context, r ProcWaitReq) (ProcWaitRes, error) {
	var res ProcWaitRes
	_, err := e.poll(ctx, time.Duration(r.WaitMS)*time.Millisecond, func() (bool, error) {
		var sealed bool
		err := e.withRecord(r.World, r.Key, func(_ string, x exitRec, s bool) error {
			sealed = s
			if s {
				ex := x.Exit
				res.Exit = &ex
			}
			return nil
		})
		return sealed, err
	})
	return res, err
}

func readAt(path string, off, n int64) ([]byte, error) {
	if n == 0 {
		return nil, nil
	}
	f, err := openShared(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b := make([]byte, n)
	m, err := f.ReadAt(b, off)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return b[:m], nil
}
