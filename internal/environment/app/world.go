package app

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// opener opens the world an operation runs in; opened is the last world it
// opened, nil before the first.
type opener interface {
	open(ctx context.Context) (execenv.World, error)
	opened() execenv.World
}

// branchOpener resolves the branch's focus on every opening. It keeps the
// last opened machine world and reuses it while the focus still names that
// machine. A sandbox world is ensured on every opening, so a world that
// broke since is replaced by the next call.
type branchOpener struct {
	u      *ResolveWorld
	branch kernel.BranchID

	mu      sync.Mutex // serializes Ensure and guards the fields below
	machine kernel.MachineID
	world   execenv.World
}

func (b *branchOpener) open(ctx context.Context) (execenv.World, error) {
	o, err := b.openCreated(ctx)
	return o.world, err
}

// opening is what one opening of a branch's target produced: the world,
// the machine it is ("" for a sandbox world), the WorldKey a sandbox world
// was ensured by ("" for a machine, or a sandbox world not made by key),
// and the sandbox world it made, if any.
type opening struct {
	world   execenv.World
	machine kernel.MachineID
	key     execenv.WorldKey
	worldID string
	created *Created
}

// openCreated is open, with all the opening produced.
func (b *branchOpener) openCreated(ctx context.Context) (opening, error) {
	e, m, err := b.u.target(ctx, b.branch)
	if err != nil {
		return opening{}, err
	}
	return b.openTarget(ctx, e, nextOp{machine: m}, true)
}

// openTarget opens target (e, n). When cache is true (normal foreground open),
// it updates b's cached machine/world and allows sandbox default fallback;
// when cache is false (pinned call), it reuses b.world if b already caches
// n.machine without mutating b's cache, and refuses to silently fall back if
// a pinned sandbox has disappeared. Any deferred auto-mount (n.pin != nil) is
// applied under CAS only if the branch still has no focus.
func (b *branchOpener) openTarget(ctx context.Context, e *domain.BranchEnv, n nextOp, cache bool) (opening, error) {
	if n.pin != nil {
		if err := retryCAS(func() error {
			cur, v, err := b.u.branches.Get(ctx, b.branch)
			if err != nil {
				return err
			}
			if !cur.Mounted(n.pin.Machine) {
				if cur.EnvLocked() {
					return domain.ErrIsolatedBoundaryRefused
				}
				if !cur.AllowsAutoDefault(n.pin.Machine) {
					return &domain.ErrMachineUnmounted{Machine: n.pin.Machine}
				}
			}
			if !cur.Focus().None() {
				if !cur.Mounted(n.pin.Machine) {
					return &domain.ErrMachineUnmounted{Machine: n.pin.Machine}
				}
				return nil
			}
			if err := requireOnline(ctx, b.u.status, cur.Owner(), n.pin.Machine); err != nil {
				return err
			}
			if err := cur.ApplyApproval(*n.pin, b.u.clock.Now()); err != nil {
				return err
			}
			if _, err := b.u.branches.Save(ctx, cur, v); err != nil {
				return err
			}
			return nil
		}); err != nil {
			return opening{}, err
		}
	} else if !cache {
		cur, _, err := b.u.branches.Get(ctx, b.branch)
		if err != nil {
			return opening{}, err
		}
		if n.machine != "" {
			if !cur.Mounted(n.machine) {
				b.clearMachine(n.machine)
				return opening{}, &domain.ErrMachineUnmounted{Machine: n.machine}
			}
		} else if e.FocusWorldID() != "" && cur.EnvLocked() && !cur.WorldMounted(e.FocusWorldID()) && cur.FocusWorldID() != e.FocusWorldID() {
			if b.u.lifecycle != nil {
				row, rerr := b.u.lifecycle.worlds.Get(ctx, e.FocusWorldID())
				if rerr != nil || !row.Boundary().Equal(cur.Boundary()) {
					return opening{}, domain.ErrIsolatedBoundaryRefused
				}
			}
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if n.machine == "" {
		o, err := b.u.openSandbox(ctx, e, cache)
		if err != nil {
			return opening{}, err
		}
		if cache {
			b.machine, b.world = "", o.world
		}
		return o, nil
	}
	if b.world != nil && b.machine == n.machine {
		return opening{world: b.world, machine: n.machine}, nil
	}
	opened, err := b.u.openMachine(ctx, b.branch, e.Owner(), n.machine)
	if err != nil {
		return opening{}, err
	}
	if cache {
		b.machine, b.world = n.machine, opened
	}
	return opening{world: opened, machine: n.machine}, nil
}

func (b *branchOpener) clearMachine(m kernel.MachineID) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.machine == m {
		b.machine, b.world = "", nil
	}
}

func (b *branchOpener) opened() execenv.World {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.world
}

// callOpener opens through its branch once and keeps what that opening
// produced; a failed opening is tried again by the next operation.
type callOpener struct {
	b *branchOpener

	mu        sync.Mutex
	op        opening // zero until an opening succeeded
	opGen     uint64  // ResolveWorld branchInvalidationGen observed before op was established/revalidated
	revoked   error   // latched once an established target loses mount/boundary authorization
	pinned    bool
	pinnedEnv *domain.BranchEnv
	pinnedOp  nextOp
}

func (c *callOpener) pin(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.op.world != nil || c.pinned {
		return nil
	}
	e, n, err := c.b.u.pinTarget(ctx, c.b.branch)
	if err != nil {
		return err
	}
	c.pinned, c.pinnedEnv, c.pinnedOp = true, e, n
	return nil
}

func (c *callOpener) open(ctx context.Context) (execenv.World, error) {
	o, err := c.opening(ctx)
	return o.world, err
}

// opening is the call's one opening, made by its first operation. When the
// ResolveWorld hint subscription is active and no branch mutation or resync
// has been observed since the opening was established, cached handles are
// returned with zero extra database reads; otherwise the call's target is
// revalidated immediately so detached machines/worlds or newly locked branches
// mutated on any instance fail closed on the very next op.
func (c *callOpener) opening(ctx context.Context) (opening, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.revoked != nil {
		return opening{}, c.revoked
	}
	if c.op.world != nil {
		gen, active := c.b.u.branchInvalidationGen(c.b.branch)
		if active && gen == c.opGen {
			return c.op, nil
		}
		if err := c.revalidate(ctx, gen); err != nil {
			return opening{}, err
		}
		return c.op, nil
	}
	gen, _ := c.b.u.branchInvalidationGen(c.b.branch)
	var (
		o   opening
		err error
	)
	if c.pinned {
		o, err = c.b.openTarget(ctx, c.pinnedEnv, c.pinnedOp, false)
	} else {
		o, err = c.b.openCreated(ctx)
	}
	if err != nil {
		return opening{}, err
	}
	c.op = o
	c.opGen = gen
	if curGen, active := c.b.u.branchInvalidationGen(c.b.branch); active && curGen != gen {
		if err := c.revalidate(ctx, curGen); err != nil {
			return opening{}, err
		}
	}
	return c.op, nil
}

// revalidate checks that c.op still holds mount/boundary authorization on the
// branch; c.mu is held. Confirmed detach/boundary refusal latches c.revoked
// permanently, while transient store errors are returned without latching.
func (c *callOpener) revalidate(ctx context.Context, gen uint64) error {
	cur, _, err := c.b.u.branches.Get(ctx, c.b.branch)
	if err != nil {
		return err
	}
	if m := c.op.machine; m != "" && !cur.Mounted(m) {
		c.revoked = &domain.ErrMachineUnmounted{Machine: m}
		c.b.clearMachine(m)
		return c.revoked
	}
	if wid := c.op.worldID; wid != "" && cur.EnvLocked() && !cur.WorldMounted(wid) && cur.FocusWorldID() != wid {
		if c.b.u.lifecycle != nil {
			row, rerr := c.b.u.lifecycle.worlds.Get(ctx, wid)
			if errors.Is(rerr, store.ErrNotFound) || (rerr == nil && !row.Boundary().Equal(cur.Boundary())) {
				c.revoked = domain.ErrIsolatedBoundaryRefused
				return c.revoked
			}
			if rerr != nil {
				return rerr
			}
		}
	}
	c.opGen = gen
	return nil
}

func (c *callOpener) opened() execenv.World {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.revoked != nil {
		return nil
	}
	return c.op.world
}

// CallWorld is w for one tool call: its first operation resolves the focus
// and every later one stays in that world, as a call's environment was fixed
// when the call began. A world that is not ResolveWorld's is returned as it
// is.
func CallWorld(w execenv.World) execenv.World {
	l, ok := w.(*lazyWorld)
	if !ok {
		return w
	}
	b, ok := l.o.(*branchOpener)
	if !ok {
		return w
	}
	return &lazyWorld{o: &callOpener{b: b}}
}

// PinWorld fixes the target environment of a per-call World before the call
// moves to the background, so a subsequent environment switch in the same
// round cannot redirect the background work. Worlds not created by CallWorld
// pass through with nil.
func PinWorld(ctx context.Context, w execenv.World) error {
	l, ok := w.(*lazyWorld)
	if !ok {
		return nil
	}
	c, ok := l.o.(*callOpener)
	if !ok {
		return nil
	}
	return c.pin(ctx)
}

// lazyWorld is a World whose operations run in the world o opens.
type lazyWorld struct{ o opener }

// Capabilities is the opened world's; before the first operation both
// halves are assumed, and a missing half fails with ErrUnsupported later.
func (w *lazyWorld) Capabilities() execenv.Capabilities {
	if x := w.o.opened(); x != nil {
		return x.Capabilities()
	}
	return execenv.Capabilities{FS: true, Process: true}
}

// Ref is zero until the first operation opened a world.
func (w *lazyWorld) Ref() execenv.Ref {
	if x := w.o.opened(); x != nil {
		return x.Ref()
	}
	return execenv.Ref{}
}

func (w *lazyWorld) FS() execenv.FS           { return lazyFS{w.o} }
func (w *lazyWorld) Process() execenv.Process { return lazyProcess{w.o} }

func (w *lazyWorld) Browser(ctx context.Context) (execenv.Browser, error) {
	opened, err := w.o.open(ctx)
	if err != nil {
		return nil, err
	}
	br, err := opened.Browser(ctx)
	if err != nil || br == nil {
		return nil, err
	}
	return lazyBrowser{o: w.o}, nil
}

type lazyBrowser struct{ o opener }

func (l lazyBrowser) ListFiles(ctx context.Context, path string, scanLimit int) ([]execenv.BrowseEntry, bool, error) {
	w, err := l.o.open(ctx)
	if err != nil {
		return nil, false, err
	}
	br, err := w.Browser(ctx)
	if err != nil {
		return nil, false, err
	}
	if br == nil {
		return nil, false, execenv.ErrUnsupported
	}
	return br.ListFiles(ctx, path, scanLimit)
}

func (l lazyBrowser) OpenFile(ctx context.Context, path string) (execenv.BrowseFile, error) {
	w, err := l.o.open(ctx)
	if err != nil {
		return execenv.BrowseFile{}, err
	}
	br, err := w.Browser(ctx)
	if err != nil {
		return execenv.BrowseFile{}, err
	}
	if br == nil {
		return execenv.BrowseFile{}, execenv.ErrUnsupported
	}
	return br.OpenFile(ctx, path)
}

func (l lazyBrowser) OpenFileRange(ctx context.Context, path string, offset, length int64) (execenv.BrowseFile, error) {
	w, err := l.o.open(ctx)
	if err != nil {
		return execenv.BrowseFile{}, err
	}
	br, err := w.Browser(ctx)
	if err != nil {
		return execenv.BrowseFile{}, err
	}
	if br == nil {
		return execenv.BrowseFile{}, execenv.ErrUnsupported
	}
	return br.OpenFileRange(ctx, path, offset, length)
}

type lazyFS struct{ o opener }

func (f lazyFS) fs(ctx context.Context) (execenv.FS, error) {
	x, err := f.o.open(ctx)
	if err != nil {
		return nil, err
	}
	return x.FS(), nil
}

func (f lazyFS) Resolve(ctx context.Context, path string) (execenv.Target, error) {
	x, err := f.fs(ctx)
	if err != nil {
		return execenv.Target{}, err
	}
	return x.Resolve(ctx, path)
}

func (f lazyFS) Stat(ctx context.Context, t execenv.Target) (execenv.Info, error) {
	x, err := f.fs(ctx)
	if err != nil {
		return execenv.Info{}, err
	}
	return x.Stat(ctx, t)
}

func (f lazyFS) Read(ctx context.Context, t execenv.Target, off, max int64) ([]byte, execenv.Version, error) {
	x, err := f.fs(ctx)
	if err != nil {
		return nil, "", err
	}
	return x.Read(ctx, t, off, max)
}

func (f lazyFS) Write(ctx context.Context, t execenv.Target, data []byte, g execenv.Guard) (execenv.Version, error) {
	x, err := f.fs(ctx)
	if err != nil {
		return "", err
	}
	return x.Write(ctx, t, data, g)
}

func (f lazyFS) Remove(ctx context.Context, t execenv.Target, g execenv.Guard) error {
	x, err := f.fs(ctx)
	if err != nil {
		return err
	}
	return x.Remove(ctx, t, g)
}

func (f lazyFS) ReadDir(ctx context.Context, t execenv.Target) ([]execenv.Info, error) {
	x, err := f.fs(ctx)
	if err != nil {
		return nil, err
	}
	return x.ReadDir(ctx, t)
}

func (f lazyFS) Walk(ctx context.Context, t execenv.Target, spec execenv.WalkSpec) (execenv.WalkResult, error) {
	x, err := f.fs(ctx)
	if err != nil {
		return execenv.WalkResult{}, err
	}
	return x.Walk(ctx, t, spec)
}

func (f lazyFS) Extensions(ctx context.Context) (execenv.FSExtensions, error) {
	w, err := f.o.open(ctx)
	if err != nil {
		return execenv.FSExtensions{}, err
	}
	raw, err := w.FS().Extensions(ctx)
	if err != nil {
		return execenv.FSExtensions{}, err
	}
	wrap := lazyFSExt(f)
	var out execenv.FSExtensions
	if raw.Searcher != nil {
		out.Searcher = wrap
	}
	if raw.Renamer != nil {
		out.Renamer = wrap
	}
	if raw.Archiver != nil {
		out.Archiver = wrap
	}
	if raw.Extractor != nil {
		out.Extractor = wrap
	}
	if raw.BatchReader != nil {
		out.BatchReader = wrap
	}
	return out, nil
}

type lazyFSExt struct{ o opener }

func (e lazyFSExt) ext(ctx context.Context) (execenv.FSExtensions, error) {
	w, err := e.o.open(ctx)
	if err != nil {
		return execenv.FSExtensions{}, err
	}
	return w.FS().Extensions(ctx)
}

func (e lazyFSExt) Grep(ctx context.Context, q execenv.GrepQuery) (execenv.GrepResult, error) {
	ext, err := e.ext(ctx)
	if err != nil {
		return execenv.GrepResult{}, err
	}
	if ext.Searcher == nil {
		return execenv.GrepResult{}, execenv.ErrUnsupported
	}
	return ext.Searcher.Grep(ctx, q)
}

func (e lazyFSExt) Rename(ctx context.Context, src, dst execenv.Target, srcGuard, dstGuard execenv.Guard) error {
	ext, err := e.ext(ctx)
	if err != nil {
		return err
	}
	if ext.Renamer == nil {
		return execenv.ErrUnsupported
	}
	return ext.Renamer.Rename(ctx, src, dst, srcGuard, dstGuard)
}

func (e lazyFSExt) Archive(ctx context.Context, t execenv.Target) (io.ReadCloser, error) {
	ext, err := e.ext(ctx)
	if err != nil {
		return nil, err
	}
	if ext.Archiver == nil {
		return nil, execenv.ErrUnsupported
	}
	return ext.Archiver.Archive(ctx, t)
}

func (e lazyFSExt) Extract(ctx context.Context, t execenv.Target, r io.Reader) error {
	ext, err := e.ext(ctx)
	if err != nil {
		return err
	}
	if ext.Extractor == nil {
		return execenv.ErrUnsupported
	}
	return ext.Extractor.Extract(ctx, t, r)
}

func (e lazyFSExt) ReadFiles(ctx context.Context, ts []execenv.Target) ([][]byte, error) {
	ext, err := e.ext(ctx)
	if err != nil {
		return nil, err
	}
	if ext.BatchReader == nil {
		return nil, execenv.ErrUnsupported
	}
	return ext.BatchReader.ReadFiles(ctx, ts)
}

type lazyProcess struct{ o opener }

func (p lazyProcess) proc(ctx context.Context) (execenv.Process, error) {
	x, err := p.o.open(ctx)
	if err != nil {
		return nil, err
	}
	return x.Process(), nil
}

func (p lazyProcess) Start(ctx context.Context, key execenv.StartKey, c execenv.Cmd) error {
	x, err := p.proc(ctx)
	if err != nil {
		return err
	}
	return x.Start(ctx, key, c)
}

func (p lazyProcess) Read(ctx context.Context, key execenv.StartKey, off int64, max int) (execenv.Chunk, error) {
	x, err := p.proc(ctx)
	if err != nil {
		return execenv.Chunk{}, err
	}
	return x.Read(ctx, key, off, max)
}

func (p lazyProcess) Wait(ctx context.Context, key execenv.StartKey) (execenv.Exit, error) {
	x, err := p.proc(ctx)
	if err != nil {
		return execenv.Exit{}, err
	}
	return x.Wait(ctx, key)
}

func (p lazyProcess) Kill(ctx context.Context, key execenv.StartKey, grace time.Duration) error {
	x, err := p.proc(ctx)
	if err != nil {
		return err
	}
	return x.Kill(ctx, key, grace)
}

func (p lazyProcess) Release(ctx context.Context, key execenv.StartKey) error {
	x, err := p.proc(ctx)
	if err != nil {
		return err
	}
	return x.Release(ctx, key)
}

func (p lazyProcess) Write(ctx context.Context, key execenv.StartKey, data []byte) error {
	x, err := p.proc(ctx)
	if err != nil {
		return err
	}
	return x.Write(ctx, key, data)
}

func (p lazyProcess) Interrupt(ctx context.Context, key execenv.StartKey) error {
	x, err := p.proc(ctx)
	if err != nil {
		return err
	}
	return x.Interrupt(ctx, key)
}
