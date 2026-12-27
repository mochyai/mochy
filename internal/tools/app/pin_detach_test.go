//go:build darwin || linux

package app_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	envapp "github.com/mochyai/mochy/internal/environment/app"
	envdomain "github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/execenv"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app"
	"github.com/mochyai/mochy/internal/tools/domain"
)

func TestCatalogTraitsIgnoresAllowTool(t *testing.T) {
	t.Parallel()
	cat, err := app.RegisterTools(t.Context(), app.Deps{
		Clock: wallClock{},
		AllowTool: func(_ kernel.OwnerID, name tool.ToolName) bool {
			return name != domain.ToolRead
		},
	}, generalTools(app.GeneralDeps{}))
	if err != nil {
		t.Fatal(err)
	}
	_, selected := cat.Select("o1", tool.Selection{Groups: []string{app.GroupFS}})
	if _, ok := selected[domain.ToolRead]; ok {
		t.Fatal("disabled Read should be excluded from Select")
	}
	tr, ok := cat.Traits(domain.ToolRead)
	if !ok || tr.Idempotent != tool.Yes || tr.ConcurrentSafe != tool.Yes {
		t.Fatalf("Traits(Read) = %+v, %v; want registered Idempotent=Yes, ConcurrentSafe=Yes", tr, ok)
	}
	if _, ok := cat.Traits("NoSuchTool"); ok {
		t.Fatal("Traits(NoSuchTool) unexpectedly succeeded")
	}
}

type pinTestBranches struct {
	mu    sync.Mutex
	snap  envdomain.BranchEnvSnapshot
	ver   int64
	saves atomic.Int32
	onGet func(context.Context) error
}

func (b *pinTestBranches) Get(ctx context.Context, _ kernel.BranchID) (*envdomain.BranchEnv, int64, error) {
	b.mu.Lock()
	hook := b.onGet
	b.mu.Unlock()
	if hook != nil {
		if err := hook(ctx); err != nil {
			return nil, 0, err
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return envdomain.RestoreBranchEnv(b.snap), b.ver, nil
}

func (b *pinTestBranches) GetIn(_ store.Snapshot, id kernel.BranchID) (*envdomain.BranchEnv, int64, error) {
	return b.Get(context.Background(), id)
}

func (b *pinTestBranches) LockShared(ctx context.Context, id kernel.BranchID) (*envdomain.BranchEnv, error) {
	e, _, err := b.Get(ctx, id)
	return e, err
}

func (b *pinTestBranches) Save(_ context.Context, e *envdomain.BranchEnv, expected int64) (int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ver != expected {
		return 0, store.ErrVersionConflict
	}
	b.saves.Add(1)
	b.ver++
	b.snap = e.Snapshot()
	return b.ver, nil
}

func (b *pinTestBranches) ApplyApproval(ctx context.Context, e *envdomain.BranchEnv, expected int64, _ envdomain.ApprovalRef) (int64, error) {
	return b.Save(ctx, e, expected)
}

func (b *pinTestBranches) setFocus(m kernel.MachineID) {
	b.mu.Lock()
	defer b.mu.Unlock()
	e := envdomain.RestoreBranchEnv(b.snap)
	if err := e.ApplyApproval(envdomain.MachineInfo{Machine: m, Owner: "o1"}, time.Unix(1001, 0)); err != nil {
		panic(err)
	}
	b.ver++
	b.snap = e.Snapshot()
}

func (b *pinTestBranches) unmount(m kernel.MachineID) {
	b.mu.Lock()
	defer b.mu.Unlock()
	e := envdomain.RestoreBranchEnv(b.snap)
	if err := e.Detach(m); err != nil {
		panic(err)
	}
	b.ver++
	b.snap = e.Snapshot()
}

type pinTestMachines map[kernel.MachineID]kernel.OwnerID

func (m pinTestMachines) Machine(_ context.Context, id kernel.MachineID) (*machinedomain.Machine, error) {
	o, ok := m[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	return machinedomain.RestoreMachine(machinedomain.MachineSnapshot{ID: id, Owner: o}), nil
}

func (m pinTestMachines) OwnedMachines(_ context.Context, o kernel.OwnerID) ([]*machinedomain.Machine, error) {
	var out []*machinedomain.Machine
	for id, owner := range m {
		if owner == o {
			out = append(out, machinedomain.RestoreMachine(machinedomain.MachineSnapshot{ID: id, Owner: o}))
		}
	}
	return out, nil
}

func (m pinTestMachines) MachineAt(ctx context.Context, _ store.Snapshot, id kernel.MachineID) (*machinedomain.Machine, error) {
	return m.Machine(ctx, id)
}

func (m pinTestMachines) OwnedMachinesAt(ctx context.Context, _ store.Snapshot, o kernel.OwnerID) ([]*machinedomain.Machine, error) {
	return m.OwnedMachines(ctx, o)
}

type pinTestStatus struct{}

func (pinTestStatus) GetStatus(_ context.Context, o kernel.OwnerID, id kernel.MachineID) (machinedomain.StatusView, error) {
	return machinedomain.StatusView{ID: id, Owner: o, Name: string(id), Presence: machinedomain.PresenceOnline}, nil
}

func (pinTestStatus) ListMachines(context.Context, kernel.Principal) ([]machinedomain.StatusView, error) {
	return nil, nil
}

type pinTestDefaults struct {
	def kernel.MachineID
}

func (d pinTestDefaults) Default(context.Context, kernel.OwnerID) (kernel.MachineID, bool, error) {
	return d.def, d.def != "", nil
}

func (pinTestDefaults) SetDefault(context.Context, kernel.OwnerID, kernel.MachineID, time.Time) error {
	return nil
}

type pinTestProvisioner struct {
	execenv.Provisioner
	mu     sync.Mutex
	worlds map[execenv.WorldKey]execenv.World
}

func (p *pinTestProvisioner) Ensure(_ context.Context, key execenv.WorldKey, _ execenv.Spec) (execenv.Ref, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := p.worlds[key]; !ok {
		return execenv.Ref{}, execenv.ErrNotFound
	}
	return execenv.Ref{Provider: envapp.MachineProvider, Handle: string(key)}, nil
}

func (p *pinTestProvisioner) Open(_ context.Context, ref execenv.Ref) (execenv.World, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	w, ok := p.worlds[execenv.WorldKey(ref.Handle)]
	if !ok {
		return nil, execenv.ErrNotFound
	}
	return w, nil
}

func (p *pinTestProvisioner) Destroy(context.Context, execenv.Ref) error { return nil }

type gatingSpace struct {
	*memSpace
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (g *gatingSpace) Walk(ctx context.Context, owner kernel.OwnerID, p filesdomain.Path, fn func(filesdomain.EntryView) error) error {
	g.once.Do(func() { close(g.entered) })
	select {
	case <-g.release:
	case <-ctx.Done():
		return ctx.Err()
	}
	return g.memSpace.Walk(ctx, owner, p, fn)
}

func newPinEnv(t *testing.T) (*pinTestBranches, *envapp.ResolveWorld, *memFS, *memFS) {
	t.Helper()
	fsA := newMemFS(false, nil)
	fsB := newMemFS(false, nil)
	e := envdomain.NewBranchEnv("b1", "o1", "t1")
	now := time.Unix(1000, 0)
	if err := e.ApplyApproval(envdomain.MachineInfo{Machine: "mA", Owner: "o1"}, now); err != nil {
		t.Fatal(err)
	}
	branches := &pinTestBranches{snap: e.Snapshot(), ver: 1}
	prov := &pinTestProvisioner{worlds: map[execenv.WorldKey]execenv.World{
		envapp.MachineKey("mA"): memWorld{fsA},
		envapp.MachineKey("mB"): memWorld{fsB},
	}}
	rw, err := envapp.NewResolveWorld(
		envapp.Repos{Branches: branches, Defaults: pinTestDefaults{}},
		envapp.Worlds{envapp.MachineProvider: execenv.Driver{Provisioner: prov}},
		envapp.SandboxPlan{},
		pinTestMachines{"mA": "o1", "mB": "o1"},
		pinTestStatus{},
		wallClock{},
	)
	if err != nil {
		t.Fatal(err)
	}
	return branches, rw, fsA, fsB
}

func registerGatingCloud(t *testing.T, space app.CloudSpace) *app.Catalog {
	t.Helper()
	cat, err := app.RegisterTools(t.Context(), app.Deps{Clock: wallClock{}},
		app.GeneralTools(app.GeneralDeps{CloudSpace: space, Clock: wallClock{}, MaxFileSize: 1 << 20}))
	if err != nil {
		t.Fatal(err)
	}
	return cat
}

// TestCloudPullPinWorldAndSwitch verifies that cloud_pull pins its target
// environment (A) before detaching to background (both via run_in_background
// and via YieldNow / send-now), so a subsequent switch to B neither redirects
// the background transfer to B nor clobbers the shared branchOpener cache.
func TestCloudPullPinWorldAndSwitch(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"run_in_background", "yield_now"} {
		t.Run(mode, func(t *testing.T) {
			branches, rw, fsA, fsB := newPinEnv(t)
			base := newMemSpace()
			base.data["report.txt"] = []byte("from-cloud")
			space := &gatingSpace{memSpace: base, entered: make(chan struct{}), release: make(chan struct{})}
			cat := registerGatingCloud(t, space)

			roundW, err := rw.Do(t.Context(), "b1")
			if err != nil {
				t.Fatal(err)
			}
			callW := envapp.CallWorld(roundW)
			yieldNow := make(chan struct{})
			args := `{"source":"space:/","dest":"/cloud"}`
			if mode == "run_in_background" {
				args = `{"source":"space:/","dest":"/cloud","run_in_background":true}`
			}
			inv := cloudCall(domain.ToolCopy, args, callW, nil, yieldNow)

			type execRes struct {
				o   toolrt.Outcome
				err error
			}
			resCh := make(chan execRes, 1)
			go func() {
				o, err := cat.Execute(t.Context(), inv)
				resCh <- execRes{o, err}
			}()
			if mode == "yield_now" {
				<-space.entered
				close(yieldNow)
			}
			res := <-resCh
			if res.err != nil || res.o.IsError || res.o.Deferred == nil || res.o.Deferred.Kind != tool.DeferBackground {
				t.Fatalf("Execute = %+v, %v; want background deferred", res.o, res.err)
			}

			// Switch focus to B and touch B so branchOpener caches B.
			branches.setFocus("mB")
			callB := envapp.CallWorld(roundW)
			tgB, err := callB.FS().Resolve(t.Context(), "/cloud/probe.txt")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := callB.FS().Write(t.Context(), tgB, []byte("on-B"), execenv.Any()); err != nil {
				t.Fatal(err)
			}

			// Now let the background cloud_pull proceed and await its completion.
			close(space.release)
			aw, err := cat.AwaitCall(t.Context(), toolrt.AwaitScope{Exec: inv.Exec}, *res.o.Deferred, nil)
			if err != nil || aw.IsError {
				t.Fatalf("AwaitCall = %+v, %v", aw, err)
			}

			if got, ok := fsA.file("/cloud/report.txt"); !ok || got != "from-cloud" {
				t.Fatalf("fsA /cloud/report.txt = %q, %v; want from-cloud", got, ok)
			}
			if _, ok := fsB.file("/cloud/report.txt"); ok {
				t.Fatal("cloud_pull unexpectedly wrote into switched environment B")
			}

			// Next call on roundW must still resolve to B.
			nextW := envapp.CallWorld(roundW)
			if _, ok := fsB.file("/cloud/probe.txt"); !ok {
				t.Fatal("probe missing on B")
			}
			gotB, _, err := nextW.FS().Read(t.Context(), tgB, 0, 10)
			if err != nil || string(gotB) != "on-B" {
				t.Fatalf("subsequent call after background pull did not stay on B: %q, %v", gotB, err)
			}
		})
	}
}

// TestCloudPullPinWorldFailureAbortsForeground verifies that PinWorld failure
// (both ctx cancellation and domain environment errors) aborts in foreground
// without spawning a background goroutine, returning a receipt, or touching B.
func TestCloudPullPinWorldFailureAbortsForeground(t *testing.T) {
	t.Parallel()
	t.Run("domain error unmounted", func(t *testing.T) {
		branches, rw, _, fsB := newPinEnv(t)
		base := newMemSpace()
		base.data["a.txt"] = []byte("data")
		space := &gatingSpace{memSpace: base, entered: make(chan struct{}), release: make(chan struct{})}
		close(space.release)
		cat := registerGatingCloud(t, space)

		roundW, err := rw.Do(t.Context(), "b1")
		if err != nil {
			t.Fatal(err)
		}
		branches.unmount("mA")

		inv := cloudCall(domain.ToolCopy, `{"source":"space:/","dest":"/cloud","run_in_background":true}`, envapp.CallWorld(roundW), nil, make(chan struct{}))
		o, err := cat.Execute(t.Context(), inv)
		if err != nil {
			t.Fatalf("expected error outcome, got err=%v", err)
		}
		if !o.IsError || o.Deferred != nil || !strings.Contains(text(o), "unmounted") {
			t.Fatalf("outcome = %+v (text=%q); want foreground unmounted error with no receipt", o, text(o))
		}
		select {
		case <-space.entered:
			t.Fatal("background goroutine ran despite PinWorld failure")
		default:
		}
		if fsB.reads.Load() != 0 || fsB.writes.Load() != 0 {
			t.Fatalf("B was touched: reads=%d writes=%d", fsB.reads.Load(), fsB.writes.Load())
		}
	})

	t.Run("PinWorld returns ErrUnavailable", func(t *testing.T) {
		branches, rw, _, fsB := newPinEnv(t)
		base := newMemSpace()
		base.data["a.txt"] = []byte("data")
		space := &gatingSpace{memSpace: base, entered: make(chan struct{}), release: make(chan struct{})}
		close(space.release)
		cat := registerGatingCloud(t, space)

		roundW, err := rw.Do(t.Context(), "b1")
		if err != nil {
			t.Fatal(err)
		}
		branches.onGet = func(context.Context) error { return execenv.ErrUnavailable }

		inv := cloudCall(domain.ToolCopy, `{"source":"space:/","dest":"/cloud","run_in_background":true}`, envapp.CallWorld(roundW), nil, make(chan struct{}))
		o, err := cat.Execute(t.Context(), inv)
		if err != nil {
			t.Fatalf("expected error outcome, got err=%v", err)
		}
		if !o.IsError || o.Deferred != nil || !strings.Contains(text(o), "temporarily unreachable") {
			t.Fatalf("outcome = %+v (text=%q); want foreground unreachable error with no receipt", o, text(o))
		}
		select {
		case <-space.entered:
			t.Fatal("background goroutine ran despite PinWorld ErrUnavailable")
		default:
		}
		if fsB.reads.Load() != 0 || fsB.writes.Load() != 0 {
			t.Fatalf("B was touched: reads=%d writes=%d", fsB.reads.Load(), fsB.writes.Load())
		}
	})

	t.Run("cancelled context inside PinWorld", func(t *testing.T) {
		branches, rw, _, fsB := newPinEnv(t)
		base := newMemSpace()
		base.data["a.txt"] = []byte("data")
		space := &gatingSpace{memSpace: base, entered: make(chan struct{}), release: make(chan struct{})}
		close(space.release)
		cat := registerGatingCloud(t, space)

		roundW, err := rw.Do(t.Context(), "b1")
		if err != nil {
			t.Fatal(err)
		}
		inPin := make(chan struct{})
		branches.onGet = func(ctx context.Context) error {
			close(inPin)
			<-ctx.Done()
			return ctx.Err()
		}
		ctx, cancel := context.WithCancelCause(t.Context())
		defer cancel(nil)

		type execRes struct {
			o   toolrt.Outcome
			err error
		}
		resCh := make(chan execRes, 1)
		inv := cloudCall(domain.ToolCopy, `{"source":"space:/","dest":"/cloud","run_in_background":true}`, envapp.CallWorld(roundW), nil, make(chan struct{}))
		go func() {
			o, err := cat.Execute(ctx, inv)
			resCh <- execRes{o, err}
		}()

		<-inPin
		cancel(execdomain.ErrStopped)
		res := <-resCh
		if !errors.Is(res.err, execdomain.ErrStopped) || res.o.Deferred != nil {
			t.Fatalf("Execute = %+v, %v; want cause %v with no receipt", res.o, res.err, execdomain.ErrStopped)
		}
		select {
		case <-space.entered:
			t.Fatal("background goroutine ran despite cancelled ctx inside PinWorld")
		default:
		}
		if fsB.reads.Load() != 0 || fsB.writes.Load() != 0 {
			t.Fatalf("B was touched: reads=%d writes=%d", fsB.reads.Load(), fsB.writes.Load())
		}
	})

	t.Run("empty cloud_pull on unfocused branch with default machine leaves focus untouched", func(t *testing.T) {
		fsA := newMemFS(false, nil)
		e := envdomain.NewBranchEnv("b1", "o1", "t1")
		branches := &pinTestBranches{snap: e.Snapshot(), ver: 1}
		prov := &pinTestProvisioner{worlds: map[execenv.WorldKey]execenv.World{
			envapp.MachineKey("mA"): memWorld{fsA},
		}}
		rw, err := envapp.NewResolveWorld(
			envapp.Repos{Branches: branches, Defaults: pinTestDefaults{def: "mA"}},
			envapp.Worlds{envapp.MachineProvider: execenv.Driver{Provisioner: prov}},
			envapp.SandboxPlan{},
			pinTestMachines{"mA": "o1"},
			pinTestStatus{},
			wallClock{},
		)
		if err != nil {
			t.Fatal(err)
		}
		empty := newMemSpace()
		cat := registerGatingCloud(t, empty)

		roundW, err := rw.Do(t.Context(), "b1")
		if err != nil {
			t.Fatal(err)
		}
		inv := cloudCall(domain.ToolCopy, `{"source":"space:/","dest":"/cloud","run_in_background":true}`, envapp.CallWorld(roundW), nil, make(chan struct{}))
		o, err := cat.Execute(t.Context(), inv)
		if err != nil || o.IsError || o.Deferred == nil || o.Deferred.Kind != tool.DeferBackground {
			t.Fatalf("Execute = %+v, %v; want background deferred", o, err)
		}
		aw, err := cat.AwaitCall(t.Context(), toolrt.AwaitScope{Exec: inv.Exec}, *o.Deferred, nil)
		if err != nil || aw.IsError {
			t.Fatalf("AwaitCall = %+v, %v", aw, err)
		}
		if branches.saves.Load() != 0 {
			t.Fatalf("empty cloud_pull mutated unfocused branch: saves=%d", branches.saves.Load())
		}
		if branches.snap.Focus != (envdomain.Focus{}) {
			t.Fatalf("focus = %+v, want unfocused", branches.snap.Focus)
		}
	})
}
