package data_test

import (
	"context"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	"reflect"
	"testing"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	"github.com/mochyai/mochy/internal/environment/app"
	environmentdata "github.com/mochyai/mochy/internal/environment/data"
	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

type machines map[kernel.MachineID]domain.MachineInfo

func (m machines) Machine(_ context.Context, id kernel.MachineID) (*machinedomain.Machine, error) {
	i, ok := m[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	return machineOf(i), nil
}

// online is app.MachineStatus over m, every machine connected.
type online struct{ m machines }

func (s online) ListMachines(context.Context, kernel.Principal) ([]machinedomain.StatusView, error) {
	return nil, nil
}

func (s online) GetStatus(_ context.Context, o kernel.OwnerID, id kernel.MachineID) (machinedomain.StatusView, error) {
	i, ok := s.m[id]
	if !ok || i.Owner != o {
		return machinedomain.StatusView{}, machinedomain.ErrNotOwner
	}
	return machinedomain.StatusView{ID: id, Owner: o, Presence: machinedomain.PresenceOnline}, nil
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

// machineOf is machine's aggregate for i; a revoked one was revoked at
// some instant.
func machineOf(i domain.MachineInfo) *machinedomain.Machine {
	s := machinedomain.MachineSnapshot{ID: i.Machine, Owner: i.Owner}
	if i.Revoked {
		s.RevokedAt = time.Unix(1, 0)
	}
	return machinedomain.RestoreMachine(s)
}

// testApprovalMountsOnce applies one approved mount twice on the store, as
// the resumed call and the read repair may: the branch is mounted and
// focused, once only.
func testApprovalMountsOnce(t *testing.T, db store.DB) {
	ctx := context.Background()
	must(t, "admit", db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		return environmentdata.InheritFocus(ctx, tx, owner, "t-flow", "", "b-flow")
	}))
	s := app.MountSettle{
		Ref:   domain.ApprovalRef{Run: "run-flow", ToolCallID: "call-1"},
		Owner: owner, Branch: "b-flow", Machine: "m-flow",
	}
	ms := machines{"m-flow": {Machine: "m-flow", Owner: owner}}
	apply := app.NewApplyMountApproval(online{ms}, ms, db, environmentdata.Binder(db), logicalclock.New(t0))
	must(t, "apply", apply.Do(ctx, s))
	must(t, "apply again", apply.Do(ctx, s))

	repos := environmentdata.New(db)
	access := actapp.NewBranchAccess(db, actapp.NewGetSessions(func(_ store.Snapshot, q actapp.SessionPage) ([]actapp.SessionEntry, error) {
		return []actapp.SessionEntry{{Tree: q.Tree, Branch: q.Branch}}, nil
	}))
	env, err := app.NewGetBranchEnv(repos, access).Do(ctx, kernel.Principal{Owner: owner}, "b-flow")
	must(t, "get", err)
	want := domain.BranchEnvSnapshot{Branch: "b-flow", Owner: owner, Tree: "t-flow",
		Focus: domain.Focus{Machine: "m-flow"}, Mounts: []domain.Mount{{Machine: "m-flow", AttachedAt: t0}}}
	if !reflect.DeepEqual(env, want) {
		t.Fatalf("branch env = %+v, want %+v", env, want)
	}
	_, v, err := environmentdata.New(db).Branches.Get(ctx, "b-flow")
	must(t, "version", err)
	if v != 2 {
		t.Fatalf("version = %d, want 2 (applied once)", v)
	}
}
