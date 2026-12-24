//go:build darwin || linux

// Package fake is an execenv provider for tests only. World state and
// process records live in a Backend in memory; files and processes are real,
// under a host directory, so the contract's process semantics (argv, process
// groups, signals, a PTY) are exercised as they are. It isolates nothing and
// must never back a production world.
package fake

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
)

// ProviderID is the Ref.Provider of every fake world.
const ProviderID = "fake"

// ErrCrashed is returned by a Crashing instance's Start after the process
// was claimed and started, as if the caller died before learning the result.
var ErrCrashed = errors.New("fake: crashed after start")

// Backend is the shared state behind any number of Provisioner instances,
// standing in for what a real provider keeps in its daemon or containers.
type Backend struct {
	base string

	mu             sync.Mutex
	readWait       chan struct{} // observer of the next blocked Process.Read
	changed        chan struct{} // closed and replaced on every state change
	seq            int
	worlds         map[string]*world // by handle, destroyed ones included
	live           map[execenv.WorldKey]*world
	keyOwner       map[execenv.WorldKey]kernel.OwnerID
	daemonStatus   execenv.DaemonStatus
	stopHook       func(ctx context.Context, ref execenv.Ref, grace time.Duration) error
	dialHook       func(ctx context.Context, ref execenv.Ref, port uint16) (net.Conn, error)
	deletedVolumes []string
}

type world struct {
	handle    string
	key       execenv.WorldKey
	label     execenv.Label
	spec      execenv.Spec
	root      string
	rootOwned bool
	stopped   bool
	destroyed bool
	down      bool
	procs     map[execenv.StartKey]*proc
	terms     map[*terminal]struct{}
}

// NewBackend returns an empty backend whose owned roots are created under
// base, a directory the caller removes.
func NewBackend(base string) *Backend {
	return &Backend{
		base:     base,
		changed:  make(chan struct{}),
		worlds:   map[string]*world{},
		live:     map[execenv.WorldKey]*world{},
		keyOwner: map[execenv.WorldKey]kernel.OwnerID{},
		daemonStatus: execenv.DaemonStatus{
			ID:                "fake-daemon",
			Runtimes:          []string{"fake"},
			ActiveRuntime:     "fake",
			IsolationVerified: true,
			UsesNamedVolumes:  true,
		},
	}
}

// Provisioner is one instance on a Backend; instances share all state.
type Provisioner struct {
	b     *Backend
	crash bool
}

var (
	_ execenv.Provisioner   = (*Provisioner)(nil)
	_ execenv.Suspender     = (*Provisioner)(nil)
	_ execenv.VolumeCleaner = (*Provisioner)(nil)
	_ execenv.Dialer        = (*Provisioner)(nil)
	_ execenv.DaemonInfo    = (*Provisioner)(nil)
)

// New returns a fresh instance on b.
func (b *Backend) New() *Provisioner { return &Provisioner{b: b} }

// Crashing returns an instance whose Process.Start returns ErrCrashed after
// it claimed the key and started the process.
func (b *Backend) Crashing() *Provisioner { return &Provisioner{b: b, crash: true} }

// broadcast wakes every long poll; b.mu must be held.
func (b *Backend) broadcast() {
	close(b.changed)
	b.changed = make(chan struct{})
}

// lookup returns the running world of ref; b.mu must be held.
func (b *Backend) lookup(ref execenv.Ref) (*world, error) {
	w, ok := b.worlds[ref.Handle]
	if ref.Provider != ProviderID || !ok || w.destroyed {
		return nil, execenv.ErrNotFound
	}
	if w.down || w.stopped {
		return nil, execenv.ErrUnavailable
	}
	return w, nil
}

// lookupExisting returns ref's world even when stopped; b.mu must be held.
func (b *Backend) lookupExisting(ref execenv.Ref) (*world, error) {
	w, ok := b.worlds[ref.Handle]
	if ref.Provider != ProviderID || !ok || w.destroyed {
		return nil, execenv.ErrNotFound
	}
	if w.down {
		return nil, execenv.ErrUnavailable
	}
	return w, nil
}

func (w *world) ref() execenv.Ref { return execenv.Ref{Provider: ProviderID, Handle: w.handle} }

// Ensure binds key to the first owner that ensures it; any other owner gets
// ErrNotFound, like a machine paired to someone else. An empty spec.Root
// gives a provider-created root; a set one is used as is (RootOwned=false).
func (p *Provisioner) Ensure(ctx context.Context, key execenv.WorldKey, spec execenv.Spec) (execenv.Ref, error) {
	switch {
	case key == "":
		return execenv.Ref{}, fmt.Errorf("fake: ensure needs a key")
	case spec.Owner == "":
		// An unauthenticated caller owns nothing: fail closed.
		return execenv.Ref{}, fmt.Errorf("%w: no owner", execenv.ErrNotFound)
	}
	b := p.b
	b.mu.Lock()
	defer b.mu.Unlock()
	if o, ok := b.keyOwner[key]; ok && o != spec.Owner {
		return execenv.Ref{}, execenv.ErrNotFound
	}
	if w, ok := b.live[key]; ok {
		if w.down {
			return execenv.Ref{}, execenv.ErrUnavailable
		}
		w.stopped = false
		return w.ref(), nil
	}
	b.seq++
	w := &world{
		handle: string(key) + "#" + strconv.Itoa(b.seq),
		key:    key, label: spec.Label, spec: spec, root: spec.Root,
		procs: map[execenv.StartKey]*proc{},
		terms: map[*terminal]struct{}{},
	}
	if w.root == "" {
		w.root = filepath.Join(b.base, "w"+strconv.Itoa(b.seq))
		w.rootOwned = true
	}
	if err := os.MkdirAll(w.root, 0o755); err != nil {
		return execenv.Ref{}, fmt.Errorf("fake: create root: %w", err)
	}
	real, err := filepath.EvalSymlinks(w.root) // resolve compares real paths
	if err != nil {
		return execenv.Ref{}, fmt.Errorf("fake: root: %w", err)
	}
	w.root = real
	b.keyOwner[key] = spec.Owner
	b.worlds[w.handle] = w
	b.live[key] = w
	return w.ref(), nil
}

func (p *Provisioner) Inspect(ctx context.Context, ref execenv.Ref) (execenv.Status, error) {
	p.b.mu.Lock()
	defer p.b.mu.Unlock()
	w, err := p.b.lookupExisting(ref)
	if err != nil {
		return execenv.Status{}, err
	}
	return execenv.Status{Alive: !w.stopped, RootOwned: w.rootOwned}, nil
}

// Stop suspends ref without destroying its root or handle; Ensure wakes it.
func (p *Provisioner) Stop(ctx context.Context, ref execenv.Ref, grace time.Duration) error {
	p.b.mu.Lock()
	hook := p.b.stopHook
	p.b.mu.Unlock()
	if hook != nil {
		if err := hook(ctx, ref, grace); err != nil {
			return err
		}
	}
	p.b.mu.Lock()
	w, err := p.b.lookupExisting(ref)
	if err != nil {
		p.b.mu.Unlock()
		return err
	}
	if w.stopped {
		p.b.mu.Unlock()
		return nil
	}
	procs, terms := p.b.running(w, false)
	w.stopped = true
	p.b.mu.Unlock()
	return endAll(ctx, procs, terms)
}

// DialLoopback dials 127.0.0.1:<port>, falling back to [::1]:<port> on
// ECONNREFUSED when the world is running.
func (p *Provisioner) DialLoopback(ctx context.Context, ref execenv.Ref, port uint16) (net.Conn, error) {
	if port == 0 {
		return nil, fmt.Errorf("fake: invalid port 0")
	}
	p.b.mu.Lock()
	_, err := p.b.lookup(ref)
	hook := p.b.dialHook
	p.b.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if hook != nil {
		return hook(ctx, ref, port)
	}
	var d net.Dialer
	pstr := strconv.Itoa(int(port))
	conn, err := d.DialContext(ctx, "tcp4", net.JoinHostPort("127.0.0.1", pstr))
	if err == nil {
		return conn, nil
	}
	if !isConnRefused(err) {
		return nil, err
	}
	return d.DialContext(ctx, "tcp6", net.JoinHostPort("::1", pstr))
}

// wsaeconnrefused is Winsock WSAECONNREFUSED (10061), returned by connectex
// on Windows instead of syscall.ECONNREFUSED.
const wsaeconnrefused = syscall.Errno(10061)

func isConnRefused(err error) bool {
	return isConnRefusedForOS(err, runtime.GOOS)
}

func isConnRefusedForOS(err error, goos string) bool {
	return errors.Is(err, syscall.ECONNREFUSED) ||
		(goos == "windows" && errors.Is(err, wsaeconnrefused))
}

// DaemonStatus reports the fake backend's configured daemon status.
func (p *Provisioner) DaemonStatus(ctx context.Context) (execenv.DaemonStatus, error) {
	if err := ctx.Err(); err != nil {
		return execenv.DaemonStatus{}, err
	}
	p.b.mu.Lock()
	defer p.b.mu.Unlock()
	st := p.b.daemonStatus
	st.Runtimes = slices.Clone(st.Runtimes)
	return st, nil
}

// SetDaemonStatus configures the DaemonStatus returned by DaemonInfo.
func (b *Backend) SetDaemonStatus(st execenv.DaemonStatus) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.daemonStatus = st
}

// SetStopHook installs an optional hook invoked before Stop suspends a world.
func (b *Backend) SetStopHook(fn func(ctx context.Context, ref execenv.Ref, grace time.Duration) error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.stopHook = fn
}

// SetDialHook installs an optional hook overriding DialLoopback.
func (b *Backend) SetDialHook(fn func(ctx context.Context, ref execenv.Ref, port uint16) (net.Conn, error)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.dialHook = fn
}

// DeleteVolume records deletion of a named persistent volume on permanent reclaim.
func (p *Provisioner) DeleteVolume(ctx context.Context, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return nil
	}
	p.b.mu.Lock()
	p.b.deletedVolumes = append(p.b.deletedVolumes, name)
	p.b.mu.Unlock()
	return nil
}

// DeletedVolumes returns a copy of all volume names deleted via DeleteVolume.
func (b *Backend) DeletedVolumes() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.deletedVolumes)
}

func (p *Provisioner) List(ctx context.Context, label execenv.Label) ([]execenv.Ref, error) {
	p.b.mu.Lock()
	defer p.b.mu.Unlock()
	var refs []execenv.Ref
	for _, w := range p.b.live {
		if label == "" || w.label == label {
			refs = append(refs, w.ref())
		}
	}
	slices.SortFunc(refs, func(a, b execenv.Ref) int { return strings.Compare(a.Handle, b.Handle) })
	return refs, nil
}

func (p *Provisioner) Open(ctx context.Context, ref execenv.Ref) (execenv.World, error) {
	p.b.mu.Lock()
	defer p.b.mu.Unlock()
	w, ok := p.b.worlds[ref.Handle]
	if ref.Provider != ProviderID || !ok || w.destroyed {
		return nil, execenv.ErrNotFound
	}
	return &view{p: p, ref: ref}, nil
}
