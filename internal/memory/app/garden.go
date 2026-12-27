package app

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
)

type gardenPlan struct {
	due bool
	obs []domain.GardenCardObservation
}

func cardDigestFromListed(listed map[string]domain.ListedFile) string {
	if len(listed) == 0 {
		return ""
	}
	entries := make([]domain.CardDigestEntry, 0, len(listed))
	for p, lf := range listed {
		if domain.IsCardRelPath(p) {
			entries = append(entries, domain.CardDigestEntry{RelPath: p, Token: lf.Token})
		}
	}
	return domain.ComputeCardDigest(entries)
}

func hasAnyCardInListed(listed map[string]domain.ListedFile) bool {
	for p := range listed {
		if domain.IsCardRelPath(p) {
			return true
		}
	}
	return false
}

func flattenCardObservations(cardsBySection map[string]sectionCards) []domain.GardenCardObservation {
	var total int
	for _, sc := range cardsBySection {
		total += len(sc.obs)
	}
	if total == 0 {
		return nil
	}
	out := make([]domain.GardenCardObservation, 0, total)
	for _, sec := range slices.Sorted(maps.Keys(cardsBySection)) {
		out = append(out, cardsBySection[sec].obs...)
	}
	return out
}

// reconcileGardenState commits a PlanGardenDue transition under LockScope only
// when GardenState still matches anchoredGS (captured before Cloud.List), so a
// stale directory snapshot never overwrites newer scheduling or stamps a
// pre-gardener digest.
func (s *Service) reconcileGardenState(ctx context.Context, o kernel.OwnerID, scopeID string, expectedEpoch int64, anchoredGS domain.GardenState, digest string, obs []domain.GardenCardObservation, now time.Time, enqueue bool) (domain.GardenState, bool, error) {
	var (
		resGS domain.GardenState
		stale bool
	)
	err := s.inActiveScope(ctx, o, scopeID, expectedEpoch, func(txCtx context.Context, tx store.Tx, repos Repos, st domain.MemoryState) error {
		resGS, stale = domain.GardenState{}, false
		enabled, err := repos.V2.SettingsEnabled(txCtx, o)
		if err != nil || !enabled {
			return err
		}
		curGS, err := repos.V2.GetGardenState(o, scopeID, expectedEpoch)
		if err != nil {
			return err
		}
		if !domain.GardenStateEqual(curGS, anchoredGS) {
			resGS, stale = curGS, true
			return nil
		}
		allowStamp := st.ActiveRunID == "" && curGS.ActiveRunID == ""
		nextGS, changed := domain.PlanGardenDue(curGS, digest, obs, allowStamp, now)
		if changed {
			if err := repos.V2.SaveGardenState(o, scopeID, expectedEpoch, nextGS, now.UTC()); err != nil {
				return err
			}
		}
		resGS = nextGS
		if enqueue && nextGS.NextDueAt != nil {
			due := *nextGS.NextDueAt
			if st.BackoffUntil != nil && st.BackoffUntil.After(now) {
				due = later(due, *st.BackoffUntil)
			}
			return s.enqueueMaintainTx(txCtx, tx, o, scopeID, expectedEpoch, due)
		}
		return nil
	})
	return resGS, stale, err
}

// syncGardenScheduleAfterRefresh updates gardener scheduling metadata using the
// card observations already collected during Refresh (zero extra file reads)
// and enqueues KindMaintain without pushing any earlier cursor later. If a
// Gardener finished while this Refresh was in flight (stale && BaselineRunID),
// it schedules one follow-up Refresh to stamp the post-gardener baseline.
func (s *Service) syncGardenScheduleAfterRefresh(ctx context.Context, o kernel.OwnerID, scopeID string, expectedEpoch int64, anchoredGS domain.GardenState, listed map[string]domain.ListedFile, obs []domain.GardenCardObservation) error {
	now := s.d.Clock.Now()
	digest := cardDigestFromListed(listed)
	curGS, stale, err := s.reconcileGardenState(ctx, o, scopeID, expectedEpoch, anchoredGS, digest, obs, now, true)
	if err != nil || !stale || curGS.BaselineRunID == "" {
		return err
	}
	return s.inEpoch(ctx, o, scopeID, expectedEpoch, func(txCtx context.Context, tx store.Tx, _ Repos, _ domain.MemoryState) error {
		return s.scheduleRefreshTx(txCtx, tx, o, scopeID, expectedEpoch, now)
	})
}

// planGardenPass checks whether a background gardener pass is due now. When
// GardenState is settled, not due yet, and matches the directory digest, it
// returns immediately with zero card reads.
func (s *Service) planGardenPass(ctx context.Context, o kernel.OwnerID, scopeID string, expectedEpoch int64, anchoredGS domain.GardenState, listed map[string]domain.ListedFile, now time.Time) (gardenPlan, error) {
	for attempt := range 2 {
		digest := cardDigestFromListed(listed)
		if anchoredGS.LastRunAt != nil && anchoredGS.BaselineRunID == "" &&
			((anchoredGS.NextDueAt != nil && anchoredGS.NextDueAt.After(now)) ||
				(anchoredGS.NextDueAt == nil && digest == anchoredGS.LastDigest)) {
			return gardenPlan{}, nil
		}
		if !hasAnyCardInListed(listed) {
			if anchoredGS.NextDueAt == nil && anchoredGS.BaselineRunID == "" {
				return gardenPlan{}, nil
			}
			curGS, stale, err := s.reconcileGardenState(ctx, o, scopeID, expectedEpoch, anchoredGS, "", nil, now, false)
			if err != nil {
				return gardenPlan{}, err
			}
			if stale && attempt == 0 {
				anchoredGS = curGS
				listed, err = s.d.Tree.List(ctx, o)
				if err != nil {
					return gardenPlan{}, err
				}
				continue
			}
			return gardenPlan{}, nil
		}
		cardsBySection, err := s.loadAllSectionCards(ctx, o, listed)
		if err != nil {
			return gardenPlan{}, err
		}
		obs := flattenCardObservations(cardsBySection)
		nextGS, stale, err := s.reconcileGardenState(ctx, o, scopeID, expectedEpoch, anchoredGS, digest, obs, now, false)
		if err != nil {
			return gardenPlan{}, err
		}
		if stale && attempt == 0 {
			anchoredGS = nextGS
			listed, err = s.d.Tree.List(ctx, o)
			if err != nil {
				return gardenPlan{}, err
			}
			continue
		}
		if stale {
			return gardenPlan{}, nil
		}
		if nextGS.NextDueAt != nil && !nextGS.NextDueAt.After(now) {
			return gardenPlan{due: true, obs: obs}, nil
		}
		return gardenPlan{}, nil
	}
	return gardenPlan{}, nil
}
