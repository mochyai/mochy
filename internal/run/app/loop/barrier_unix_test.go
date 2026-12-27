//go:build darwin || linux

package loop_test

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudwego/eino/schema"

	envapp "github.com/mochyai/mochy/internal/environment/app"
	envdomain "github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/execenv/fake"
	"github.com/mochyai/mochy/internal/kernel"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
)

type loopBranchesMem struct {
	mu   sync.Mutex
	snap envdomain.BranchEnvSnapshot
	ver  int64
}

func (b *loopBranchesMem) Get(_ context.Context, _ kernel.BranchID) (*envdomain.BranchEnv, int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return envdomain.RestoreBranchEnv(b.snap), b.ver, nil
}
func (b *loopBranchesMem) GetIn(_ store.Snapshot, id kernel.BranchID) (*envdomain.BranchEnv, int64, error) {
	return b.Get(context.Background(), id)
}
func (b *loopBranchesMem) LockShared(ctx context.Context, id kernel.BranchID) (*envdomain.BranchEnv, error) {
	e, _, err := b.Get(ctx, id)
	return e, err
}
func (b *loopBranchesMem) Save(_ context.Context, e *envdomain.BranchEnv, expected int64) (int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ver != expected {
		return 0, store.ErrVersionConflict
	}
	b.ver++
	b.snap = e.Snapshot()
	return b.ver, nil
}
func (b *loopBranchesMem) ApplyApproval(ctx context.Context, e *envdomain.BranchEnv, expected int64, _ envdomain.ApprovalRef) (int64, error) {
	return b.Save(ctx, e, expected)
}

type loopMachinesMem map[kernel.MachineID]kernel.OwnerID

func (m loopMachinesMem) Machine(_ context.Context, id kernel.MachineID) (*machinedomain.Machine, error) {
	o, ok := m[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	return machinedomain.RestoreMachine(machinedomain.MachineSnapshot{ID: id, Owner: o}), nil
}
func (m loopMachinesMem) OwnedMachines(_ context.Context, o kernel.OwnerID) ([]*machinedomain.Machine, error) {
	var out []*machinedomain.Machine
	for id, owner := range m {
		if owner == o {
			out = append(out, machinedomain.RestoreMachine(machinedomain.MachineSnapshot{ID: id, Owner: o}))
		}
	}
	return out, nil
}
func (m loopMachinesMem) MachineAt(ctx context.Context, _ store.Snapshot, id kernel.MachineID) (*machinedomain.Machine, error) {
	return m.Machine(ctx, id)
}
func (m loopMachinesMem) OwnedMachinesAt(ctx context.Context, _ store.Snapshot, o kernel.OwnerID) ([]*machinedomain.Machine, error) {
	return m.OwnedMachines(ctx, o)
}

type loopStatusMem struct{}

func (loopStatusMem) GetStatus(_ context.Context, o kernel.OwnerID, id kernel.MachineID) (machinedomain.StatusView, error) {
	return machinedomain.StatusView{ID: id, Owner: o, Name: string(id), Presence: machinedomain.PresenceOnline}, nil
}
func (loopStatusMem) ListMachines(context.Context, kernel.Principal) ([]machinedomain.StatusView, error) {
	return nil, nil
}

type loopDefaultsMem struct{}

func (loopDefaultsMem) Default(context.Context, kernel.OwnerID) (kernel.MachineID, bool, error) {
	return "", false, nil
}
func (loopDefaultsMem) SetDefault(context.Context, kernel.OwnerID, kernel.MachineID, time.Time) error {
	return nil
}

type loopTreesMem struct{}

func (loopTreesMem) CrossSession(context.Context, kernel.TreeID) (bool, error) { return false, nil }
func (loopTreesMem) GrantCrossSession(context.Context, kernel.TreeID) error    { return nil }

type countingResolve struct {
	*envapp.ResolveWorld
	calls atomic.Int32
}

func (c *countingResolve) Do(ctx context.Context, b kernel.BranchID) (execenv.World, error) {
	c.calls.Add(1)
	return c.ResolveWorld.Do(ctx, b)
}

// TestBarrierRealResolveWorldEnvSwitch verifies A -> Environment(B) -> Read
// opens B directly via CallWorld with only 1 ResolveWorld.Do call.
func TestBarrierRealResolveWorldEnvSwitch(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	e := envdomain.NewBranchEnv("b1", "o1", "t1")
	if err := e.ApplyApproval(envdomain.MachineInfo{Machine: "mA", Owner: "o1"}, time.Unix(1000, 0)); err != nil {
		t.Fatal(err)
	}
	branches := &loopBranchesMem{snap: e.Snapshot(), ver: 1}
	prov := fake.NewBackend(t.TempDir()).New()
	rw, err := envapp.NewResolveWorld(
		envapp.Repos{Branches: branches, Defaults: loopDefaultsMem{}},
		envapp.Worlds{envapp.MachineProvider: prov.Driver()},
		envapp.SandboxPlan{},
		loopMachinesMem{"mA": "o1", "mB": "o1"},
		loopStatusMem{},
		fakeClock{now: time.Unix(1000, 0)},
	)
	if err != nil {
		t.Fatal(err)
	}
	// Seed distinct files on mA and mB.
	for id, body := range map[kernel.MachineID]string{"mA": "from-A", "mB": "from-B"} {
		ref, err := prov.Ensure(ctx, envapp.MachineKey(id), execenv.Spec{Owner: "o1"})
		if err != nil {
			t.Fatal(err)
		}
		w, err := prov.Open(ctx, ref)
		if err != nil {
			t.Fatal(err)
		}
		tg, err := w.FS().Resolve(ctx, "hello.txt")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.FS().Write(ctx, tg, []byte(body), execenv.Any()); err != nil {
			t.Fatal(err)
		}
	}

	crw := &countingResolve{ResolveWorld: rw}
	h := newMemHarness(t,
		turn{calls: []schema.ToolCall{
			call("sw", toolsdomain.ToolEnvironment, `{"action":"switch","environment_id":"mB"}`),
			call("rd", toolsdomain.ToolRead, `{"file_path":"hello.txt"}`),
		}, stop: "tool_calls"},
		turn{text: "done", stop: "stop"})
	h.ports = func(p *app.Ports) { p.Worlds = crw }

	h.tool(toolsdomain.ToolEnvironment, serialEnv, func(_ context.Context, _ toolrt.Invocation) (toolrt.Outcome, error) {
		branches.mu.Lock()
		cur := envdomain.RestoreBranchEnv(branches.snap)
		if err := cur.ApplyApproval(envdomain.MachineInfo{Machine: "mB", Owner: "o1"}, time.Unix(1001, 0)); err != nil {
			branches.mu.Unlock()
			return toolrt.Outcome{}, err
		}
		branches.ver++
		branches.snap = cur.Snapshot()
		branches.mu.Unlock()
		return callOut(`{"environment_id":"mB"}`, false), nil
	})
	h.tool(toolsdomain.ToolRead, safeRead, func(ctx context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
		tg, err := inv.World.FS().Resolve(ctx, "hello.txt")
		if err != nil {
			return callOut(err.Error(), true), nil
		}
		b, _, err := inv.World.FS().Read(ctx, tg, 0, 100)
		if err != nil {
			return callOut(err.Error(), true), nil
		}
		return callOut(string(b), false), nil
	})

	h.mustDrive(app.Ended)
	if crw.calls.Load() != 1 {
		t.Fatalf("ResolveWorld.Do calls = %d, want 1", crw.calls.Load())
	}
	if res := h.results(); len(res) != 2 || res[1] != "from-B" {
		t.Fatalf("results = %v, want Read to open mB directly", res)
	}
}

type fakeClock struct {
	kernel.Clock
	now time.Time
}

func (c fakeClock) Now() time.Time { return c.now }

type inventoryProvisioner struct {
	execenv.Provisioner
	mu    sync.Mutex
	keys  []execenv.WorldKey
	descs map[string]execenv.Description
}

func (p *inventoryProvisioner) Ensure(ctx context.Context, key execenv.WorldKey, spec execenv.Spec) (execenv.Ref, error) {
	ref, err := p.Provisioner.Ensure(ctx, key, spec)
	if err != nil {
		return ref, err
	}
	p.mu.Lock()
	p.keys = append(p.keys, key)
	if p.descs == nil {
		p.descs = map[string]execenv.Description{}
	}
	p.descs[ref.Handle] = execenv.Description{Ref: ref, Key: key, Owner: spec.Owner, Label: spec.Label, State: "running", Image: "img"}
	p.mu.Unlock()
	return ref, nil
}
func (p *inventoryProvisioner) Owned(context.Context, kernel.OwnerID) ([]execenv.Description, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []execenv.Description
	for _, d := range p.descs {
		out = append(out, d)
	}
	return out, nil
}
func (p *inventoryProvisioner) Describe(_ context.Context, ref execenv.Ref) (execenv.Description, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	d, ok := p.descs[ref.Handle]
	if !ok {
		return execenv.Description{}, execenv.ErrNotFound
	}
	return d, nil
}

// TestBarrierSandboxCreateCrashIdempotent verifies that Environment(action=create)
// derives a deterministic WorldKey from sc.Exec so crashing after Ensure+focus
// and before RecordResults reuses the same sandbox container on replay.
func TestBarrierSandboxCreateCrashIdempotent(t *testing.T) {
	t.Parallel()
	branches := &loopBranchesMem{snap: envdomain.NewBranchEnv("b1", "o1", "t1").Snapshot(), ver: 1}
	invProv := &inventoryProvisioner{Provisioner: fake.NewBackend(t.TempDir()).New()}
	sb := envapp.NewSandboxes(
		envapp.SandboxPlan{Provider: fake.ProviderID, Auth: true},
		envapp.Worlds{fake.ProviderID: execenv.Driver{Provisioner: invProv, Inventory: invProv}},
		envapp.Repos{Branches: branches, Trees: loopTreesMem{}},
	)
	if sb == nil {
		t.Fatal("NewSandboxes returned nil")
	}

	h := newMemHarness(t,
		turn{calls: []schema.ToolCall{call("mk", toolsdomain.ToolEnvironment, `{"action":"create"}`)}, stop: "tool_calls"},
		turn{text: "done", stop: "stop"})
	var runs atomic.Int32
	h.tool(toolsdomain.ToolEnvironment, serialEnv, func(ctx context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
		v, err := sb.Create(ctx, kernel.Principal{Owner: inv.Owner}, inv.Branch, inv.Exec)
		if err != nil {
			return toolrt.Outcome{}, err
		}
		if runs.Add(1) == 1 {
			// Inject crash after Ensure+focus, before RecordResults commits.
			return toolrt.Outcome{}, app.ErrFenced
		}
		return callOut(fmt.Sprintf(`{"environment_id":%q}`, v.ID), false), nil
	})

	h.mustDrive(app.LeaseLost)
	h.mustDrive(app.Ended)

	invProv.mu.Lock()
	defer invProv.mu.Unlock()
	if len(invProv.keys) != 2 || invProv.keys[0] != invProv.keys[1] {
		t.Fatalf("Ensure keys = %v, want 2 identical deterministic keys", invProv.keys)
	}
	if len(invProv.descs) != 1 {
		t.Fatalf("total containers created = %d, want 1", len(invProv.descs))
	}
	branches.mu.Lock()
	focus := branches.snap.Focus.Sandbox
	branches.mu.Unlock()
	if focus.Key != string(invProv.keys[0]) {
		t.Fatalf("branch focus key = %q, want %q", focus.Key, invProv.keys[0])
	}
}
