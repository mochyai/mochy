package httpapi_test

import (
	"context"
	"errors"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	"sync"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	"github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// errNotFound stands in for store.ErrNotFound, which host passes as
// UseCases.NotFound.
var errNotFound = errors.New("fake: not found")

var errConflict = errors.New("fake: version conflict")

type row struct {
	s   domain.BranchEnvSnapshot
	ver int64
}

// branches is an in-memory app.BranchEnvRepo with version CAS.
type branches struct {
	mu   sync.Mutex
	rows map[kernel.BranchID]row
}

func (r *branches) Get(_ context.Context, b kernel.BranchID) (*domain.BranchEnv, int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	x, ok := r.rows[b]
	if !ok {
		return nil, 0, errNotFound
	}
	return domain.RestoreBranchEnv(x.s), x.ver, nil
}

func (r *branches) GetIn(_ store.Snapshot, b kernel.BranchID) (*domain.BranchEnv, int64, error) {
	return r.Get(context.Background(), b)
}

func (r *branches) LockShared(ctx context.Context, b kernel.BranchID) (*domain.BranchEnv, error) {
	e, _, err := r.Get(ctx, b)
	return e, err
}

func (r *branches) Save(_ context.Context, e *domain.BranchEnv, expected int64) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.rows[e.Branch()].ver != expected {
		return 0, errConflict
	}
	r.rows[e.Branch()] = row{s: e.Snapshot(), ver: expected + 1}
	return expected + 1, nil
}

func (r *branches) ApplyApproval(ctx context.Context, e *domain.BranchEnv, expected int64, _ domain.ApprovalRef) (int64, error) {
	return r.Save(ctx, e, expected)
}

type machines map[kernel.MachineID]domain.MachineInfo

func (m machines) Machine(_ context.Context, id kernel.MachineID) (*machinedomain.Machine, error) {
	i, ok := m[id]
	if !ok {
		return nil, errNotFound
	}
	return machineOf(i), nil
}

func (m machines) OwnedMachines(_ context.Context, o kernel.OwnerID) ([]*machinedomain.Machine, error) {
	var out []*machinedomain.Machine
	for _, i := range m {
		if i.Owner == o {
			out = append(out, machineOf(i))
		}
	}
	return out, nil
}

func (m machines) MachineAt(ctx context.Context, _ store.Snapshot, id kernel.MachineID) (*machinedomain.Machine, error) {
	return m.Machine(ctx, id)
}

func (m machines) OwnedMachinesAt(ctx context.Context, _ store.Snapshot, o kernel.OwnerID) ([]*machinedomain.Machine, error) {
	return m.OwnedMachines(ctx, o)
}

type defaultsRepo struct {
	mu   sync.Mutex
	rows map[kernel.OwnerID]kernel.MachineID
}

func (r *defaultsRepo) Default(_ context.Context, o kernel.OwnerID) (kernel.MachineID, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	m, ok := r.rows[o]
	return m, ok, nil
}

func (r *defaultsRepo) SetDefault(_ context.Context, o kernel.OwnerID, m kernel.MachineID, _ time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rows[o] = m
	return nil
}

// machineOf is machine's aggregate for i; a revoked one was revoked at
// some instant.
func machineOf(i domain.MachineInfo) *machinedomain.Machine {
	s := machinedomain.MachineSnapshot{ID: i.Machine, Owner: i.Owner}
	if i.Revoked {
		s.RevokedAt = time.Unix(1, 0)
	}
	return machinedomain.RestoreMachine(s)
}

var t0 = time.Date(2026, 10, 30, 9, 0, 0, 0, time.UTC)

type allowAllReadDB struct{ store.DB }

func (allowAllReadDB) Read(ctx context.Context, fn func(context.Context, store.Snapshot) error) error {
	return fn(ctx, nil)
}

func newRepos() (*branches, app.Repos) {
	b := &branches{rows: map[kernel.BranchID]row{}}
	d := &defaultsRepo{rows: map[kernel.OwnerID]kernel.MachineID{}}
	return b, app.Repos{Branches: b, Defaults: d}
}

// allowAll lists every branch for its caller.
var allowAll = actapp.NewBranchAccess(allowAllReadDB{}, actapp.NewGetSessions(func(_ store.Snapshot, q actapp.SessionPage) ([]actapp.SessionEntry, error) {
	return []actapp.SessionEntry{{Tree: q.Tree, Branch: q.Branch}}, nil
}))
