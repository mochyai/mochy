//go:build darwin || linux

package app

import (
	"context"
	"fmt"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/execenv/fake"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

var t0 = time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)

type row struct {
	snap    domain.BranchEnvSnapshot
	version int64
}

// memBranches is an in-memory BranchEnvRepo. conflicts makes that many next
// writes fail with store.ErrVersionConflict, as if another writer won.
type memBranches struct {
	mu        sync.Mutex
	rows      map[kernel.BranchID]row
	applied   map[domain.ApprovalRef]bool
	conflicts int
	saves     int
	gets      int
	onSave    func(kernel.BranchID)
}

// memDefaults is DefaultsRepo in memory.
type memDefaults map[kernel.OwnerID]kernel.MachineID

func (m memDefaults) Default(_ context.Context, o kernel.OwnerID) (kernel.MachineID, bool, error) {
	d, ok := m[o]
	return d, ok, nil
}

func (m memDefaults) SetDefault(_ context.Context, o kernel.OwnerID, d kernel.MachineID, _ time.Time) error {
	m[o] = d
	return nil
}

func newMemBranches() *memBranches {
	return &memBranches{rows: map[kernel.BranchID]row{}, applied: map[domain.ApprovalRef]bool{}}
}

func (m *memBranches) Get(ctx context.Context, b kernel.BranchID) (*domain.BranchEnv, int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.gets++
	r, ok := m.rows[b]
	if !ok {
		return nil, 0, fmt.Errorf("branch %s: %w", b, store.ErrNotFound)
	}
	return domain.RestoreBranchEnv(r.snap), r.version, nil
}

func (m *memBranches) GetIn(_ store.Snapshot, b kernel.BranchID) (*domain.BranchEnv, int64, error) {
	return m.Get(context.Background(), b)
}

func (m *memBranches) LockShared(ctx context.Context, b kernel.BranchID) (*domain.BranchEnv, error) {
	e, _, err := m.Get(ctx, b)
	return e, err
}

func (m *memBranches) Save(ctx context.Context, e *domain.BranchEnv, expected int64) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.save(e, expected)
}

func (m *memBranches) save(e *domain.BranchEnv, expected int64) (int64, error) {
	if m.conflicts > 0 {
		m.conflicts--
		return 0, store.ErrVersionConflict
	}
	if m.rows[e.Branch()].version != expected {
		return 0, store.ErrVersionConflict
	}
	m.saves++
	m.rows[e.Branch()] = row{snap: e.Snapshot(), version: expected + 1}
	if m.onSave != nil {
		m.onSave(e.Branch())
	}
	return expected + 1, nil
}

func (m *memBranches) ApplyApproval(ctx context.Context, e *domain.BranchEnv, expected int64, ref domain.ApprovalRef) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.applied[ref] {
		return 0, ErrAlreadyApplied
	}
	v, err := m.save(e, expected)
	if err == nil {
		m.applied[ref] = true
	}
	return v, err
}

func (m *memBranches) snap(t *testing.T, b kernel.BranchID) domain.BranchEnvSnapshot {
	t.Helper()
	e, _, err := m.Get(context.Background(), b)
	if err != nil {
		t.Fatal(err)
	}
	return e.Snapshot()
}

// fixedClock stands still at now; the use cases only read Now, so the
// embedded nil Clock is never called.
type fixedClock struct {
	kernel.Clock
	now time.Time
}

func (c fixedClock) Now() time.Time { return c.now }

// memTx runs fn on the one in-memory state; its Binder returns r.
type memTx struct{ r Repos }

type memHandle struct{ store.TxSeal }

func (memHandle) OnCommit(func())       {}
func (memHandle) Done() <-chan struct{} { return nil }

func (a memTx) InTx(ctx context.Context, fn func(context.Context, store.Tx) error, _ ...store.TxOption) error {
	return fn(ctx, memHandle{})
}

func (a memTx) bind(store.Tx) Repos { return a.r }

type fakeMachines map[kernel.MachineID]domain.MachineInfo

// machineOf is machine's aggregate for i; a revoked one was revoked at
// some instant.
func machineOf(i domain.MachineInfo) *machinedomain.Machine {
	s := machinedomain.MachineSnapshot{ID: i.Machine, Owner: i.Owner}
	if i.Host {
		s.Origin = machinedomain.OriginLocal
	}
	if i.Revoked {
		s.RevokedAt = time.Unix(1, 0)
	}
	return machinedomain.RestoreMachine(s)
}

func (f fakeMachines) Machine(ctx context.Context, m kernel.MachineID) (*machinedomain.Machine, error) {
	i, ok := f[m]
	if !ok {
		return nil, fmt.Errorf("machine %s: %w", m, store.ErrNotFound)
	}
	return machineOf(i), nil
}

func (f fakeMachines) OwnedMachines(ctx context.Context, o kernel.OwnerID) ([]*machinedomain.Machine, error) {
	var out []*machinedomain.Machine
	for _, i := range f {
		if i.Owner == o {
			out = append(out, machineOf(i))
		}
	}
	return out, nil
}

func (f fakeMachines) MachineAt(ctx context.Context, _ store.Snapshot, m kernel.MachineID) (*machinedomain.Machine, error) {
	return f.Machine(ctx, m)
}

func (f fakeMachines) OwnedMachinesAt(ctx context.Context, _ store.Snapshot, o kernel.OwnerID) ([]*machinedomain.Machine, error) {
	return f.OwnedMachines(ctx, o)
}

// countingProvisioner counts Ensure calls; gone makes Ensure report the
// machine revoked.
type countingProvisioner struct {
	execenv.Provisioner
	mu      sync.Mutex
	ensures int
	gone    bool
}

func (p *countingProvisioner) Ensure(ctx context.Context, key execenv.WorldKey, spec execenv.Spec) (execenv.Ref, error) {
	p.mu.Lock()
	p.ensures++
	gone := p.gone
	p.mu.Unlock()
	if gone {
		return execenv.Ref{}, execenv.ErrNotFound
	}
	return p.Provisioner.Ensure(ctx, key, spec)
}

// harnessStatus is MachineStatus over the harness's machines, all online
// unless offline names them; a revoked one reads revoked.
type harnessStatus struct {
	machines fakeMachines
	offline  map[kernel.MachineID]bool
}

func (s harnessStatus) GetStatus(_ context.Context, o kernel.OwnerID, id kernel.MachineID) (machinedomain.StatusView, error) {
	i, ok := s.machines[id]
	if !ok || o == "" || i.Owner != o {
		return machinedomain.StatusView{}, machinedomain.ErrNotOwner
	}
	v := machinedomain.StatusView{ID: id, Owner: o, Name: string(id), Presence: machinedomain.PresenceOnline}
	switch {
	case i.Revoked:
		v.Presence = machinedomain.PresenceRevoked
	case s.offline[id]:
		v.Presence = machinedomain.PresenceOffline
	}
	return v, nil
}

func (s harnessStatus) ListMachines(context.Context, kernel.Principal) ([]machinedomain.StatusView, error) {
	return nil, nil
}

type harness struct {
	branches *memBranches
	defaults memDefaults
	machines fakeMachines
	status   harnessStatus
	worlds   *countingProvisioner
	clock    fixedClock
	apply    *ApplyMountApproval
	resolve  *ResolveWorld
}

const (
	owner  kernel.OwnerID   = "o1"
	tree   kernel.TreeID    = "t1"
	root   kernel.BranchID  = "b1"
	laptop kernel.MachineID = "m1"
)

var me = kernel.Principal{Owner: owner}

// newHarness has branch b1 of o1 with no focus and o1's one paired machine m1.
func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{
		branches: newMemBranches(),
		defaults: memDefaults{},
		machines: fakeMachines{laptop: {Machine: laptop, Owner: owner}},
		worlds:   &countingProvisioner{Provisioner: fake.NewBackend(t.TempDir()).New()},
		clock:    fixedClock{now: t0},
	}
	r := h.repos()
	h.status = harnessStatus{machines: h.machines, offline: map[kernel.MachineID]bool{}}
	h.apply = NewApplyMountApproval(h.status, h.machines, memTx{r}, memTx{r}.bind, h.clock)
	var err error
	h.resolve, err = NewResolveWorld(r, Worlds{MachineProvider: execenv.Driver{Provisioner: h.worlds}}, SandboxPlan{}, h.machines, h.status, h.clock)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := InheritFocus(context.Background(), h.branches, owner, tree, "", root); err != nil {
		t.Fatal(err)
	}
	return h
}

// repos are the harness's repositories.
func (h *harness) repos() Repos {
	return Repos{Branches: h.branches, Defaults: h.defaults}
}

func (h *harness) settle(b kernel.BranchID, m kernel.MachineID) MountSettle {
	ref := domain.ApprovalRef{Run: "r1", ToolCallID: "call-" + string(b) + "-" + string(m)}
	return MountSettle{Ref: ref, Owner: owner, Branch: b, Machine: m}
}

// memProviderState is an in-memory ProviderStateStore for unit tests.
type memProviderState struct {
	mu   sync.Mutex
	rows map[string]string
}

var _ ProviderStateStore = (*memProviderState)(nil)

func (m *memProviderState) BindOrCheck(_ context.Context, provider, daemonID string, _ time.Time) (string, error) {
	return m.BindOrCheckIn(nil, provider, daemonID, time.Time{})
}

func (m *memProviderState) BindOrCheckIn(_ store.Tx, provider, daemonID string, _ time.Time) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.rows == nil {
		m.rows = map[string]string{}
	}
	if cur, ok := m.rows[provider]; ok {
		if cur != daemonID {
			return cur, domain.ErrProviderDaemonMismatch
		}
		return cur, nil
	}
	m.rows[provider] = daemonID
	return daemonID, nil
}

func (m *memProviderState) Get(_ context.Context, provider string) (string, error) {
	return m.GetIn(nil, provider)
}

func (m *memProviderState) GetIn(_ store.Snapshot, provider string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if v, ok := m.rows[provider]; ok {
		return v, nil
	}
	return "", store.ErrNotFound
}

// memPreviews is an in-memory PreviewsStore for unit tests.
type memPreviews struct {
	mu      sync.Mutex
	grants  map[string]domain.PreviewGrant
	tickets map[string]domain.PreviewTicket
}

var _ PreviewsStore = (*memPreviews)(nil)

func (m *memPreviews) Open(_ context.Context, g domain.PreviewGrant) (domain.PreviewGrant, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, old := range m.grants {
		if old.Owner == g.Owner && old.TargetKind == g.TargetKind && old.WorldID == g.WorldID && old.MachineID == g.MachineID && old.Port == g.Port && old.InitialPath == g.InitialPath && old.Active(g.CreatedAt) {
			return old, nil
		}
	}
	if m.grants == nil {
		m.grants = map[string]domain.PreviewGrant{}
	}
	m.grants[g.ID] = g
	return g, nil
}
func (m *memPreviews) Create(_ context.Context, g domain.PreviewGrant) error {
	return m.CreateIn(nil, g)
}
func (m *memPreviews) CreateIn(_ store.Tx, g domain.PreviewGrant) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.grants == nil {
		m.grants = map[string]domain.PreviewGrant{}
	}
	m.grants[g.ID] = g
	return nil
}
func (m *memPreviews) Get(_ context.Context, id string) (domain.PreviewGrant, error) {
	return m.GetIn(nil, id)
}
func (m *memPreviews) GetIn(_ store.Snapshot, id string) (domain.PreviewGrant, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	g, ok := m.grants[id]
	if !ok {
		return domain.PreviewGrant{}, store.ErrNotFound
	}
	return g, nil
}
func (m *memPreviews) ListByWorld(_ context.Context, worldID string, now time.Time, includeInactive bool) ([]domain.PreviewGrant, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []domain.PreviewGrant
	for _, g := range m.grants {
		if g.WorldID == worldID && (includeInactive || g.Active(now)) {
			out = append(out, g)
		}
	}
	return out, nil
}
func (m *memPreviews) ListByMachine(_ context.Context, o kernel.OwnerID, id kernel.MachineID, now time.Time) ([]domain.PreviewGrant, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []domain.PreviewGrant
	for _, g := range m.grants {
		if g.Owner == o && g.TargetKind == domain.TargetLocalHost && g.MachineID == id && g.Active(now) {
			out = append(out, g)
		}
	}
	return out, nil
}
func (m *memPreviews) ListByOwner(_ context.Context, o kernel.OwnerID, now time.Time, includeInactive bool) ([]domain.PreviewGrant, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []domain.PreviewGrant
	for _, g := range m.grants {
		if g.Owner == o && (includeInactive || g.Active(now)) {
			out = append(out, g)
		}
	}
	return out, nil
}
func (m *memPreviews) Revoke(_ context.Context, id string, o kernel.OwnerID, now time.Time) (bool, error) {
	return m.RevokeIn(nil, id, o, now)
}
func (m *memPreviews) RevokeIn(_ store.Tx, id string, o kernel.OwnerID, now time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	g, ok := m.grants[id]
	if !ok || (o != "" && g.Owner != o) || !g.RevokedAt.IsZero() {
		return false, nil
	}
	g.RevokedAt = now
	m.grants[id] = g
	return true, nil
}
func (m *memPreviews) RevokeByWorldIn(_ store.Tx, worldID string, now time.Time) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for id, g := range m.grants {
		if g.WorldID == worldID && g.RevokedAt.IsZero() {
			g.RevokedAt = now
			m.grants[id] = g
			n++
		}
	}
	return n, nil
}
func (m *memPreviews) CreateTicket(_ context.Context, t domain.PreviewTicket) error {
	return m.CreateTicketIn(nil, t)
}
func (m *memPreviews) CreateTicketIn(_ store.Tx, t domain.PreviewTicket) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.tickets == nil {
		m.tickets = map[string]domain.PreviewTicket{}
	}
	m.tickets[t.Nonce] = t
	return nil
}
func (m *memPreviews) ConsumeTicket(_ context.Context, nonce, previewID string, now time.Time) (domain.PreviewTicket, error) {
	return m.ConsumeTicketIn(nil, nonce, previewID, now)
}
func (m *memPreviews) ConsumeTicketIn(_ store.Tx, nonce, previewID string, now time.Time) (domain.PreviewTicket, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tickets[nonce]
	if !ok || t.PreviewID != previewID || !t.Consumable(now) {
		return domain.PreviewTicket{}, domain.ErrTicketInvalid
	}
	t.UsedAt = now
	m.tickets[nonce] = t
	return t, nil
}
func (m *memPreviews) PurgeExpired(_ context.Context, before time.Time, limit int) (int64, error) {
	return m.PurgeExpiredIn(nil, before, limit)
}
func (m *memPreviews) PurgeExpiredIn(_ store.Tx, _ time.Time, _ int) (int64, error) { return 0, nil }
