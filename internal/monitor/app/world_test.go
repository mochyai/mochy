package app_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	envapp "github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	runapp "github.com/mochyai/mochy/internal/run/app"
	"github.com/mochyai/mochy/internal/store"
)

// run is how a scripted command behaves: what it prints, then its exit
// code, or with hang it keeps running until it is killed or finished.
type run struct {
	out  string
	code int
	hang bool
}

type rec struct {
	data []byte
	exit *execenv.Exit
	// gone is how many bytes of data were rotated away: a read from before
	// it starts there.
	gone int64
}

// memWorld is a world whose processes live in memory and behave as their
// script says (cmds; an unknown script prints nothing and exits 0). It
// keeps execenv.Process's contract: Start is idempotent per key, Read
// long-polls and carries the exit at the end of sealed output, Wait
// blocks until the seal, Kill seals a running process as killed by TERM
// and fences an unstarted key, and Release deletes the record. The hooks
// wrap each call to inject faults.
type memWorld struct {
	ref     execenv.Ref
	mu      sync.Mutex
	cmds    map[string]run
	recs    map[execenv.StartKey]*rec
	runs    map[execenv.StartKey]int
	log     []string
	changed chan struct{}
	blocked chan readWait
	// seg, when set, ends a read at each multiple of it, as a read stops
	// at the end of a rotated segment.
	seg int64

	startHook   func(key execenv.StartKey, start func() error) error
	readHook    func(key execenv.StartKey, off int64) error
	killHook    func(key execenv.StartKey) error
	releaseHook func(key execenv.StartKey) error
}

func newWorld(handle string) *memWorld {
	return &memWorld{ref: execenv.Ref{Provider: "mem", Handle: handle}, cmds: map[string]run{},
		recs: map[execenv.StartKey]*rec{}, runs: map[execenv.StartKey]int{},
		changed: make(chan struct{}), blocked: make(chan readWait, 256)}
}

func (w *memWorld) Capabilities() execenv.Capabilities               { return execenv.Capabilities{Process: true} }
func (w *memWorld) FS() execenv.FS                                   { return nil }
func (w *memWorld) Process() execenv.Process                         { return w }
func (w *memWorld) Browser(context.Context) (execenv.Browser, error) { return nil, nil }
func (w *memWorld) Ref() execenv.Ref                                 { return w.ref }

// notify wakes the reads waiting for a change; w.mu is held.
func (w *memWorld) notify() {
	close(w.changed)
	w.changed = make(chan struct{})
}

func (w *memWorld) script(cmd string, r run) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.cmds[cmd] = r
}

func (w *memWorld) Start(_ context.Context, key execenv.StartKey, c execenv.Cmd) error {
	start := func() error {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.log = append(w.log, "start "+string(key))
		if _, ok := w.recs[key]; ok {
			return nil
		}
		r := w.cmds[c.Script]
		p := &rec{data: []byte(r.out)}
		if !r.hang {
			p.exit = &execenv.Exit{Code: r.code}
		}
		w.recs[key] = p
		w.runs[key]++
		w.notify()
		return nil
	}
	if w.startHook != nil {
		return w.startHook(key, start)
	}
	return start()
}

func (w *memWorld) Read(ctx context.Context, key execenv.StartKey, off int64, max int) (execenv.Chunk, error) {
	for {
		if w.readHook != nil {
			if err := w.readHook(key, off); err != nil {
				return execenv.Chunk{}, err
			}
		}
		w.mu.Lock()
		p, ok := w.recs[key]
		if !ok {
			w.mu.Unlock()
			return execenv.Chunk{}, fmt.Errorf("%w: key %s", execenv.ErrNotFound, key)
		}
		if off < p.gone {
			off = p.gone
		}
		if n := int64(len(p.data)); off < n {
			end := min(n, off+int64(max))
			if w.seg > 0 {
				end = min(end, (off/w.seg+1)*w.seg)
			}
			c := execenv.Chunk{Data: append([]byte(nil), p.data[off:end]...), Next: end}
			if end == n {
				c.Exit = p.exit
			}
			w.mu.Unlock()
			return c, nil
		}
		if p.exit != nil {
			w.mu.Unlock()
			return execenv.Chunk{Next: off, Exit: p.exit}, nil
		}
		changed := w.changed
		w.mu.Unlock()
		select {
		case w.blocked <- readWait{key, off}:
		default:
		}
		select {
		case <-ctx.Done():
			return execenv.Chunk{Next: off}, ctx.Err()
		case <-changed:
		}
	}
}

func (w *memWorld) Wait(ctx context.Context, key execenv.StartKey) (execenv.Exit, error) {
	for {
		w.mu.Lock()
		p, ok := w.recs[key]
		changed := w.changed
		w.mu.Unlock()
		switch {
		case !ok:
			return execenv.Exit{}, fmt.Errorf("%w: key %s", execenv.ErrNotFound, key)
		case p.exit != nil:
			return *p.exit, nil
		}
		select {
		case <-ctx.Done():
			return execenv.Exit{}, ctx.Err()
		case <-changed:
		}
	}
}

func (w *memWorld) Kill(_ context.Context, key execenv.StartKey, _ time.Duration) error {
	if w.killHook != nil {
		if err := w.killHook(key); err != nil {
			return err
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.log = append(w.log, "kill "+string(key))
	p, ok := w.recs[key]
	switch {
	case !ok:
		w.recs[key] = &rec{exit: &execenv.Exit{Aborted: true}}
	case p.exit == nil:
		p.exit = &execenv.Exit{Code: -1, Signal: "TERM"}
	}
	w.notify()
	return nil
}

func (w *memWorld) Release(_ context.Context, key execenv.StartKey) error {
	if w.releaseHook != nil {
		if err := w.releaseHook(key); err != nil {
			return err
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.log = append(w.log, "release "+string(key))
	delete(w.recs, key)
	w.notify()
	return nil
}

func (w *memWorld) Write(context.Context, execenv.StartKey, []byte) error {
	return execenv.ErrUnsupported
}
func (w *memWorld) Interrupt(context.Context, execenv.StartKey) error { return execenv.ErrUnsupported }

// finish prints out on key's running process and ends it with code.
func (w *memWorld) finish(t *testing.T, key execenv.StartKey, out string, code int) {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	p, ok := w.recs[key]
	if !ok || p.exit != nil {
		t.Fatalf("finish %s: no running process", key)
	}
	p.data = append(p.data, out...)
	p.exit = &execenv.Exit{Code: code}
	w.notify()
}

// lose ends key's running process as lost: no exit status was kept.
func (w *memWorld) lose(t *testing.T, key execenv.StartKey) {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	p, ok := w.recs[key]
	if !ok || p.exit != nil {
		t.Fatalf("lose %s: no running process", key)
	}
	p.exit = &execenv.Exit{Lost: true}
	w.notify()
}

// emit prints out on key's running process; end is where its output
// ends now.
func (w *memWorld) emit(t *testing.T, key execenv.StartKey, out string) (end int64) {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	p, ok := w.recs[key]
	if !ok || p.exit != nil {
		t.Fatalf("emit %s: no running process", key)
	}
	p.data = append(p.data, out...)
	w.notify()
	return int64(len(p.data))
}

// emitRead prints out on key's process and waits until a read has taken
// it and waits for more.
func (w *memWorld) emitRead(t *testing.T, key execenv.StartKey, out string) {
	t.Helper()
	w.waitReadAt(t, key, w.emit(t, key, out))
}

// rotate drops the first n bytes of key's output.
func (w *memWorld) rotate(key execenv.StartKey, n int64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.recs[key].gone = n
}

// alive reports a process under key that has not exited.
func (w *memWorld) alive(key execenv.StartKey) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	p, ok := w.recs[key]
	return ok && p.exit == nil
}

// has reports a record under key.
func (w *memWorld) has(key execenv.StartKey) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, ok := w.recs[key]
	return ok
}

// records is how many process records the world keeps.
func (w *memWorld) records() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.recs)
}

// started is how many processes ran under key.
func (w *memWorld) started(key execenv.StartKey) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.runs[key]
}

// calls is the world's call log ("start k", "kill k", "release k").
func (w *memWorld) calls() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.log...)
}

// readWait is a read of key waiting for output past off.
type readWait struct {
	key execenv.StartKey
	off int64
}

// waitRead waits until a read of key waits for output.
func (w *memWorld) waitRead(t *testing.T, key execenv.StartKey) {
	t.Helper()
	w.waitReadAt(t, key, 0)
}

// waitReadAt waits until a read of key waits for output at off or past
// it. A read that began waiting before the output reached off has not
// taken it, however late its wait is reported.
func (w *memWorld) waitReadAt(t *testing.T, key execenv.StartKey, off int64) {
	t.Helper()
	deadline := time.After(20 * time.Second)
	for {
		select {
		case r := <-w.blocked:
			if r.key == key && r.off >= off {
				return
			}
		case <-deadline:
			t.Fatalf("no read of %s waited", key)
		}
	}
}

// targets opens the stored targets by Ref among its worlds; err, when
// set, is every opening's answer. A Ref it does not hold is gone. opened,
// when set, runs at each opening before it answers. With db set an
// opening first reads the store on its ctx, as the real one reads the
// branch, so a ctx inside a Tx fails it.
type targets struct {
	mu     sync.Mutex
	worlds map[execenv.Ref]*memWorld
	err    error
	opens  int
	opened func()
	db     store.DB
}

func (t *targets) OpenTarget(ctx context.Context, _ kernel.BranchID, ct envapp.CallTarget) (execenv.World, error) {
	t.mu.Lock()
	opened, db := t.opened, t.db
	t.mu.Unlock()
	if opened != nil {
		opened()
	}
	if db != nil {
		if err := db.Read(ctx, func(context.Context, store.Snapshot) error { return nil }); err != nil {
			return nil, err
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.opens++
	if t.err != nil {
		return nil, t.err
	}
	w, ok := t.worlds[ct.Ref]
	if !ok {
		return nil, envapp.ErrTargetGone
	}
	return w, nil
}

func (t *targets) fail(err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.err = err
}

func (t *targets) onOpen(fn func()) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.opened = fn
}

// roots maps a sub-agent's branch to its user conversation; any other
// branch is its own.
type roots struct {
	mu  sync.Mutex
	top map[kernel.BranchID]struct {
		b    kernel.BranchID
		tree kernel.TreeID
	}
	err error
}

func (r *roots) Root(_ context.Context, b kernel.BranchID, tree kernel.TreeID) (kernel.BranchID, kernel.TreeID, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return "", "", r.err
	}
	if top, ok := r.top[b]; ok {
		return top.b, top.tree, nil
	}
	return b, tree, nil
}

func (r *roots) under(b, root kernel.BranchID, rootTree kernel.TreeID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.top[b] = struct {
		b    kernel.BranchID
		tree kernel.TreeID
	}{root, rootTree}
}

// notifier is run's NotifyIn with a hook run after it in the same Tx: an
// error there rolls the Tx back, a block holds its locks.
type notifier struct {
	real runapp.Stores
	mu   sync.Mutex
	hook func(ctx context.Context) error
}

func (n *notifier) NotifyIn(ctx context.Context, l *actapp.Listing, b runapp.BranchNotice) error {
	err := n.real.NotifyIn(ctx, l, b)
	n.mu.Lock()
	hook := n.hook
	n.mu.Unlock()
	if err == nil && hook != nil {
		err = hook(ctx)
	}
	return err
}

func (n *notifier) set(hook func(ctx context.Context) error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.hook = hook
}

// deferrer records the releases kept for an offline machine.
type deferrer struct {
	mu   sync.Mutex
	kept []execenv.StartKey
}

func (d *deferrer) DeferRelease(_ context.Context, _ execenv.Ref, key execenv.StartKey) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.kept = append(d.kept, key)
	return nil
}

func (d *deferrer) keys() []execenv.StartKey {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]execenv.StartKey(nil), d.kept...)
}

var (
	errOffline   = fmt.Errorf("%w: %w: host offline", execenv.ErrOffline, execenv.ErrUnavailable)
	errReachless = fmt.Errorf("%w: no answer", execenv.ErrUnavailable)
	errDeferred  = fmt.Errorf("%w: %w: %w", execenv.ErrDeferred, execenv.ErrUnavailable, errOffline)
)
