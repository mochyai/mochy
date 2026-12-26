package app

import (
	"context"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
)

type gardenPlan struct {
	due      bool
	cardsRev int64
	obs      []domain.GardenCardObservation
}

// reconcileGardenIn reads all cards for (o, scopeID) inside the caller's
// LockScope transaction, computes the deterministic card digest and health
// observations from that single consistent snapshot, updates memory_garden_state
// via PlanGardenDue, and optionally enqueues KindMaintain without pushing any
// earlier cursor later.
func reconcileGardenIn(
	ctx context.Context,
	tx store.Tx,
	v2 V2Repo,
	q *workapp.Queue,
	o kernel.OwnerID,
	scopeID string,
	expectedEpoch int64,
	now time.Time,
	enqueue bool,
) (domain.GardenState, []domain.GardenCardObservation, error) {
	st, _, err := v2.GetState(o, scopeID)
	if err != nil {
		return domain.GardenState{}, nil, err
	}
	if st.ResetEpoch != expectedEpoch {
		return domain.GardenState{}, nil, domain.ErrEpochMismatch
	}
	gs, err := v2.GetGardenState(o, scopeID)
	if err != nil {
		return domain.GardenState{}, nil, err
	}
	cards, err := v2.ListCards(o, scopeID, "")
	if err != nil {
		return domain.GardenState{}, nil, err
	}
	_, _, obs, digest := deriveFromCards(cards, now)
	allowStamp := st.ActiveRunID == "" && gs.ActiveRunID == ""
	nextGS, changed := domain.PlanGardenDue(gs, digest, obs, allowStamp, now)
	if changed {
		if err := v2.SaveGardenState(o, scopeID, nextGS); err != nil {
			return domain.GardenState{}, nil, err
		}
	}
	if enqueue && nextGS.NextDueAt != nil && q != nil {
		due := *nextGS.NextDueAt
		if st.BackoffUntil != nil && st.BackoffUntil.After(now) {
			due = later(due, *st.BackoffUntil)
		}
		sc := domain.NormalizeScopeID(scopeID)
		if err := enqueueWorkTx(ctx, tx, q, KindMaintain, maintainKey(o, sc), Task{Owner: o, ScopeID: sc, Epoch: expectedEpoch}, due); err != nil {
			return domain.GardenState{}, nil, err
		}
	}
	return nextGS, obs, nil
}

// planGardenPass reconciles GardenState inline inside LockScope against the
// current database cards and reports whether a background gardener pass is due
// now, capturing st.CardsRev so dispatchGarden refuses stale observations.
func (s *Service) planGardenPass(ctx context.Context, o kernel.OwnerID, scopeID string, expectedEpoch int64, now time.Time) (gardenPlan, error) {
	var plan gardenPlan
	err := s.inEpoch(ctx, o, scopeID, expectedEpoch, func(txCtx context.Context, tx store.Tx, r Repos, st domain.MemoryState) error {
		plan = gardenPlan{}
		on, err := r.V2.SettingsEnabled(txCtx, o)
		if err != nil || !on {
			return err
		}
		nextGS, obs, err := reconcileGardenIn(txCtx, tx, r.V2, nil, o, scopeID, expectedEpoch, now, false)
		if err != nil {
			return err
		}
		if nextGS.NextDueAt != nil && !nextGS.NextDueAt.After(now) {
			plan = gardenPlan{due: true, cardsRev: st.CardsRev, obs: obs}
		}
		return nil
	})
	return plan, err
}
