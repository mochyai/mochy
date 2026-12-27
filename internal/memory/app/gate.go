package app

import (
	"context"
	"fmt"

	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/machine/app/localroot"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
)

// NamespaceGate implements files/app.NamespaceGate for space:/.agents/memories.
// All *InTx methods run BEFORE files acquires LockOwnerNamespace, preserving
// the strict global DAG:
//
//	work_items[run.attempt] -> memory_state (LockScope) -> LockOwnerNamespace -> work_items[memory.*, files.reclaim].
type NamespaceGate struct {
	prefix filesdomain.Path
	bind   Binder
	readB  ReadBinder
	work   *workapp.Queue
	clock  kernel.Clock
}

var _ filesapp.NamespaceGate = (*NamespaceGate)(nil)

// NewNamespaceGate builds the cloud-space NamespaceGate guarding domain.CloudRoot.
func NewNamespaceGate(bind Binder, readB ReadBinder, work *workapp.Queue, clock kernel.Clock) *NamespaceGate {
	p, err := filesdomain.ParseDir(domain.CloudRoot)
	if err != nil {
		panic(err)
	}
	return &NamespaceGate{
		prefix: p,
		bind:   bind,
		readB:  readB,
		work:   work,
		clock:  clock,
	}
}

func (g *NamespaceGate) Prefix() filesdomain.Path { return g.prefix }

func (g *NamespaceGate) SnapshotEpoch(_ context.Context, sn store.Snapshot, owner kernel.OwnerID) (int64, bool, error) {
	v2 := g.readB(sn)
	sw, err := v2.GetResetSweep(owner, domain.DefaultScopeID, "")
	if err != nil {
		return 0, false, err
	}
	ep, err := v2.GetResetEpoch(owner, domain.DefaultScopeID)
	if err != nil {
		return 0, false, err
	}
	return ep, sw.Active, nil
}

func (g *NamespaceGate) BindCurrentEpochInTx(_ context.Context, tx store.Tx, owner kernel.OwnerID) (int64, error) {
	v2 := g.bind(tx).V2
	if err := v2.LockScope(owner, domain.DefaultScopeID); err != nil {
		return 0, err
	}
	sw, err := v2.GetResetSweep(owner, domain.DefaultScopeID, "")
	if err != nil {
		return 0, err
	}
	if sw.Active {
		return 0, fmt.Errorf("%w: %s", filesdomain.ErrVersionConflict, ErrBusy)
	}
	return v2.GetResetEpoch(owner, domain.DefaultScopeID)
}

func (g *NamespaceGate) VerifyEpochInTx(_ context.Context, tx store.Tx, owner kernel.OwnerID, boundEpoch int64, opts filesapp.GateVerifyOptions) error {
	v2 := g.bind(tx).V2
	if err := v2.LockScope(owner, domain.DefaultScopeID); err != nil {
		return err
	}
	sw, err := v2.GetResetSweep(owner, domain.DefaultScopeID, "")
	if err != nil {
		return err
	}
	ep, err := v2.GetResetEpoch(owner, domain.DefaultScopeID)
	if err != nil {
		return err
	}
	if opts.SweepEpoch != nil {
		if !sw.Active || sw.ResetEpoch != *opts.SweepEpoch {
			return fmt.Errorf("%w: reset sweep no longer active for epoch %d", filesdomain.ErrVersionConflict, *opts.SweepEpoch)
		}
		return nil
	}
	if sw.Active {
		return fmt.Errorf("%w: %s", filesdomain.ErrVersionConflict, ErrBusy)
	}
	if ep != boundEpoch {
		return fmt.Errorf("%w: reset epoch changed (%d != %d)", filesdomain.ErrVersionConflict, ep, boundEpoch)
	}
	if opts.SlotHolder != "" {
		st, _, err := v2.GetState(owner, domain.DefaultScopeID)
		if err != nil {
			return err
		}
		gs, err := v2.GetGardenState(owner, domain.DefaultScopeID, ep)
		if err != nil {
			return err
		}
		rid := kernel.RunID(opts.SlotHolder)
		if st.ActiveRunID != rid && gs.ActiveRunID != rid {
			return fmt.Errorf("%w: maintenance slot lost for run %s", filesdomain.ErrVersionConflict, rid)
		}
	}
	return nil
}

func (g *NamespaceGate) AfterMutateInTx(ctx context.Context, tx store.Tx, owner kernel.OwnerID, notify bool) error {
	if !notify || g.work == nil {
		return nil
	}
	v2 := g.bind(tx).V2
	on, err := v2.SettingsEnabled(ctx, owner)
	if err != nil || !on {
		return err
	}
	ep, err := v2.GetResetEpoch(owner, domain.DefaultScopeID)
	if err != nil {
		return err
	}
	now := g.clock.Now().UTC()
	return scheduleWorkKeyTx(ctx, tx, g.work, KindRefresh, refreshKey(owner, domain.DefaultScopeID, ep), Task{
		Owner:   owner,
		ScopeID: domain.DefaultScopeID,
		Epoch:   ep,
	}, now)
}

// LocalFenceGate implements machine/app/localroot.FenceGate via read-only
// SQLite DB.Read queries under Root.mu, maintaining strict Root.mu -> SQLite
// lock order with zero in-memory state lag.
type LocalFenceGate struct {
	db    store.DB
	readB ReadBinder
}

var _ localroot.FenceGate = (*LocalFenceGate)(nil)

// NewLocalFenceGate builds the desktop read-only FenceGate backed by db.
func NewLocalFenceGate(db store.DB, readB ReadBinder) *LocalFenceGate {
	return &LocalFenceGate{db: db, readB: readB}
}

func (g *LocalFenceGate) Check(ctx context.Context, req localroot.FenceCheck) error {
	scopeID := domain.NormalizeScopeID(req.ScopeID)
	return g.db.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
		v2 := g.readB(sn)
		sw, err := v2.GetResetSweep(req.Owner, scopeID, req.RootDir)
		if err != nil {
			return err
		}
		ep, err := v2.GetResetEpoch(req.Owner, scopeID)
		if err != nil {
			return err
		}
		if req.AllowActiveSweep {
			if !sw.Active || sw.ResetEpoch != req.ExpectedEpoch {
				return fmt.Errorf("%w: reset sweep inactive or epoch changed", localroot.ErrConflict)
			}
			return nil
		}
		if sw.Active {
			return localroot.ErrResetBusy
		}
		if ep != req.ExpectedEpoch {
			return fmt.Errorf("%w: reset epoch changed (%d != %d)", localroot.ErrConflict, ep, req.ExpectedEpoch)
		}
		if req.RunID != "" {
			if req.Gardener {
				gs, err := v2.GetGardenState(req.Owner, scopeID, ep)
				if err != nil {
					return err
				}
				if gs.ActiveRunID != req.RunID {
					return fmt.Errorf("%w: gardener slot lost", localroot.ErrConflict)
				}
			} else {
				st, _, err := v2.GetState(req.Owner, scopeID)
				if err != nil {
					return err
				}
				if st.ActiveRunID != req.RunID {
					return fmt.Errorf("%w: librarian slot lost", localroot.ErrConflict)
				}
			}
		}
		return nil
	})
}
