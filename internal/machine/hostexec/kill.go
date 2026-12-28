//go:build darwin || linux || windows

package hostexec

import (
	"context"
	"encoding/binary"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// kill sends TERM to the record's process group, waits grace, then KILL
// (on Windows the first stop already ends the job),
// and waits for the shim to seal it. An unclaimed key is fenced: claimed
// and sealed Aborted, so a later start runs nothing.
func (e *Executor) kill(ctx context.Context, r KillReq) error {
	e.wmu.RLock()
	w, err := e.lookup(r.World)
	if err != nil {
		e.wmu.RUnlock()
		return err
	}
	rec := e.recDir(w, r.Key)
	e.pmu.Lock()
	if err := os.Mkdir(rec, 0o700); err == nil {
		err = writeJSON(filepath.Join(rec, "exit.json"), exitRec{Exit: Exit{Aborted: true}})
		e.pmu.Unlock()
		e.wmu.RUnlock()
		e.notify()
		return err
	} else if !errors.Is(err, fs.ErrExist) {
		e.pmu.Unlock()
		e.wmu.RUnlock()
		return err
	}
	l := e.live[rec]
	m, ok := readMeta(rec)
	e.pmu.Unlock()
	e.wmu.RUnlock()
	if !ok || m.Boot != e.boot || !m.owns() {
		return nil // never started, gone with an earlier boot, or its pid reused
	}
	if !e.ended(rec, l) {
		m.signal(stopTerm)
		if err := e.waitEnd(ctx, rec, l, time.Duration(r.GraceMS)*time.Millisecond); err != nil {
			return err
		}
	}
	// The main process may be gone while descendants of its group remain.
	if m.owns() {
		m.signal(stopKill)
	}
	return e.waitEnd(ctx, rec, l, 10*time.Second)
}

// ended reports whether the command's end is sealed, or its shim is gone
// without sealing it. File reads run under e.pmu so a concurrent release
// cannot race open record handles on Windows.
func (e *Executor) ended(rec string, l *live) bool {
	e.pmu.Lock()
	_, ok, _ := readExit(rec) // unreadable exit record is treated as still running
	if ok {
		e.pmu.Unlock()
		return true
	}
	if l != nil {
		e.pmu.Unlock()
		select {
		case <-l.done:
			return true
		default:
			return false
		}
	}
	m, ok := readMeta(rec)
	e.pmu.Unlock()
	return !ok || !m.shimAlive()
}

// waitEnd waits up to d for ended; running out of d is not an error.
func (e *Executor) waitEnd(ctx context.Context, rec string, l *live, d time.Duration) error {
	_, err := e.poll(ctx, d, func() (bool, error) { return e.ended(rec, l), nil })
	return err
}

// release kills what still runs under the key, its shim included, and
// deletes its record once the shim can write no more into it.
func (e *Executor) release(r KeyReq) error {
	e.wmu.RLock()
	defer e.wmu.RUnlock()
	w, err := e.lookup(r.World)
	if err != nil {
		return err
	}
	rec := e.recDir(w, r.Key)
	e.pmu.Lock()
	l := e.live[rec]
	delete(e.live, rec)
	m, hasMeta := readMeta(rec)
	e.pmu.Unlock()
	if hasMeta && m.Boot == e.boot && m.owns() && !e.ended(rec, l) {
		// A release of a running command: the server stopped waiting for it
		// (a stop while this host was offline).
		e.log.Warn("stopped a command the server gave up on", "process", r.Key)
	}
	e.stopRecord(rec, l)
	e.pmu.Lock()
	err = removeRec(rec)
	e.pmu.Unlock()
	e.notify()
	return err
}

// shimGone bounds waiting for a killed shim to exit.
const shimGone = 5 * time.Second

// stopRecord kills rec's command group and its shim, which then writes
// nothing more, and waits for the shim to be gone: reaped when this
// Executor started it (l), else no longer running.
func (e *Executor) stopRecord(rec string, l *live) {
	e.pmu.Lock()
	m, ok := readMeta(rec)
	e.pmu.Unlock()
	if !ok || m.Boot != e.boot {
		return
	}
	if m.owns() {
		m.signal(stopKill)
	}
	if m.shimAlive() {
		m.killShim()
	}
	if l != nil {
		select {
		case <-l.done:
		case <-time.After(shimGone):
		}
		return
	}
	_, _ = e.poll(context.Background(), shimGone, func() (bool, error) { return !m.shimAlive(), nil }) // best-effort wait for shim exit
}

// started returns the record of key and its meta; ok is false when the
// process never started (it was fenced, or could not exec).
func (e *Executor) started(ref World, key string) (rec string, m meta, ok bool, err error) {
	err = e.withRecord(ref, key, func(r string, _ exitRec, _ bool) error {
		rec = r
		m, ok = readMeta(r)
		return nil
	})
	if err != nil {
		return "", meta{}, false, err
	}
	return rec, m, ok, nil
}

// input types r.Data on the terminal of key; a terminal whose session has
// ended drops it.
func (e *Executor) input(r InputReq) error {
	rec, m, ok, err := e.started(r.World, r.Key)
	if err != nil || !ok {
		return err
	}
	if !m.TTY {
		return refuse(CodeNoStdin, "key %q has no terminal", r.Key)
	}
	e.imu.Lock()
	defer e.imu.Unlock()
	_, err = frame(rec, frameData, r.Data)
	return err
}

func (e *Executor) resize(r ResizeReq) error {
	rec, m, ok, err := e.started(r.World, r.Key)
	if err != nil || !ok {
		return err
	}
	if !m.TTY {
		return refuse(CodeNoStdin, "key %q has no terminal", r.Key)
	}
	body := binary.BigEndian.AppendUint16(binary.BigEndian.AppendUint16(nil, r.Rows), r.Cols)
	e.imu.Lock()
	defer e.imu.Unlock()
	_, err = frame(rec, frameResize, body)
	return err
}

// interrupt sends SIGINT to the group of key while it is the command's;
// on Windows, which has no Ctrl-C for a command without a console, it ends
// the job, as the old client did.
func (e *Executor) interrupt(r KeyReq) error {
	_, m, ok, err := e.started(r.World, r.Key)
	if err != nil || !ok {
		return err
	}
	if m.Boot == e.boot && m.owns() {
		m.signal(stopInt)
	}
	return nil
}
