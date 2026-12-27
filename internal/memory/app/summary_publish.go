package app

import (
	"context"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
)

func commitSingleBaselineIn(v2 V2Repo, o kernel.OwnerID, scopeID string, st domain.MemoryState, relPath, token, text string) error {
	return v2.SaveSummaryState(o, scopeID, st.ResetEpoch, domain.UpdateSingleSummaryBaseline(st, relPath, token, text, false))
}

// removeSectionSummary deletes an empty non-global section's summary file (when
// present, guarded by expectedFile and expectedNodeID) and clears its summary
// baselines atomically via FileTree.RemoveSectionSummary.
func (s *Service) removeSectionSummary(ctx context.Context, o kernel.OwnerID, scopeID, relPath, expectedFile, expectedNodeID, observedBase string, fileExists bool, expectedEpoch int64) error {
	return s.d.Tree.RemoveSectionSummary(ctx, SummaryRemoveReq{
		Owner:          o,
		ScopeID:        scopeID,
		RelPath:        relPath,
		ExpectedEpoch:  expectedEpoch,
		ObservedBase:   observedBase,
		ExpectedFile:   expectedFile,
		ExpectedNodeID: expectedNodeID,
		FileExists:     fileExists,
	})
}

func (s *Service) selfHealBaseline(ctx context.Context, o kernel.OwnerID, scopeID, sumPath, observedBase, curTok, rendered string, expectedEpoch int64) error {
	return s.inActiveScope(ctx, o, scopeID, expectedEpoch, func(_ context.Context, _ store.Tx, r Repos, st domain.MemoryState) error {
		if st.LastTokens[sumPath] != observedBase {
			return ErrConflict
		}
		if err := r.V2.DeleteSummaryPublishMeta(o, scopeID, sumPath); err != nil {
			return err
		}
		return commitSingleBaselineIn(r.V2, o, scopeID, st, sumPath, curTok, rendered)
	})
}

// publishSummary is the single system write path for summary.md files across
// cloud and desktop deployments via FileTree.PublishSummary.
func (s *Service) publishSummary(ctx context.Context, o kernel.OwnerID, scopeID, relPath string, body []byte, expectedFile, expectedNodeID, observedBase string, expectedEpoch int64) error {
	text := string(body)
	_, err := s.d.Tree.PublishSummary(ctx, SummaryPublishReq{
		Owner:          o,
		ScopeID:        scopeID,
		RelPath:        relPath,
		ExpectedEpoch:  expectedEpoch,
		ObservedBase:   observedBase,
		FileExpected:   expectedFile,
		ExpectedNodeID: expectedNodeID,
		NewText:        text,
		Now:            s.d.Clock.Now().UTC(),
		CommitBaseline: func(_ context.Context, tx store.Tx, newTok string) error {
			v2 := s.d.Bind(tx).V2
			st, _, err := v2.GetState(o, scopeID)
			if err != nil {
				return err
			}
			if st.ResetEpoch != expectedEpoch {
				return domain.ErrEpochMismatch
			}
			return commitSingleBaselineIn(v2, o, scopeID, st, relPath, newTok, text)
		},
	})
	return err
}

const orphanStatsGraceWindow = time.Hour

func (s *Service) loadAndPruneCardStats(ctx context.Context, o kernel.OwnerID, scopeID, section string, listed map[string]domain.ListedFile, expectedEpoch int64) (map[string]domain.CardStats, error) {
	cutoff := s.d.Clock.Now().Add(-orphanStatsGraceWindow)
	foldCase := s.d.Tree.Root().FoldCase
	liveExact := map[string]bool{}
	liveLower := map[string]bool{}
	for p := range listed {
		if !domain.IsCardRelPath(p) {
			continue
		}
		if section != "" && domain.SectionOfRelPath(p) != section {
			continue
		}
		liveExact[p] = true
		if foldCase {
			liveLower[strings.ToLower(p)] = true
		}
	}
	var statsList []domain.CardStats
	if err := s.inActiveScope(ctx, o, scopeID, expectedEpoch, func(_ context.Context, _ store.Tx, r Repos, _ domain.MemoryState) error {
		statsList = nil
		var err error
		statsList, err = r.V2.ListCardStats(o, scopeID)
		if err != nil {
			return err
		}
		var orphans []string
		for _, cs := range statsList {
			if section != "" && domain.SectionOfRelPath(cs.RelPath) != section {
				continue
			}
			if liveExact[cs.RelPath] || (foldCase && liveLower[strings.ToLower(cs.RelPath)]) {
				continue
			}
			rowTime := cs.CreatedAt
			if cs.LastUsedAt != nil && cs.LastUsedAt.After(rowTime) {
				rowTime = *cs.LastUsedAt
			}
			if rowTime.Before(cutoff) {
				orphans = append(orphans, cs.RelPath)
			}
		}
		if len(orphans) > 0 {
			if err := r.V2.DeleteCardStatsForPaths(o, scopeID, orphans, cutoff); err != nil {
				return err
			}
			orphanSet := make(map[string]bool, len(orphans))
			for _, p := range orphans {
				orphanSet[p] = true
			}
			kept := statsList[:0]
			for _, cs := range statsList {
				if !orphanSet[cs.RelPath] {
					kept = append(kept, cs)
				}
			}
			statsList = kept
		}
		return nil
	}); err != nil {
		return nil, err
	}
	statsMap := make(map[string]domain.CardStats, len(statsList))
	for _, cs := range statsList {
		statsMap[cs.RelPath] = cs
	}
	return statsMap, nil
}

func normalizeStatsForCards(statsMap map[string]domain.CardStats, cards []domain.CardEntry, foldCase bool) map[string]domain.CardStats {
	if !foldCase || len(statsMap) == 0 || len(cards) == 0 {
		return statsMap
	}
	byLower := make(map[string]domain.CardStats, len(statsMap))
	for k, cs := range statsMap {
		lk := strings.ToLower(k)
		prev, ok := byLower[lk]
		if !ok {
			byLower[lk] = cs
			continue
		}
		if cs.LastUsedAt != nil && (prev.LastUsedAt == nil || cs.LastUsedAt.After(*prev.LastUsedAt)) {
			t := *cs.LastUsedAt
			prev.LastUsedAt = &t
		}
		if !cs.CreatedAt.IsZero() && (prev.CreatedAt.IsZero() || cs.CreatedAt.Before(prev.CreatedAt)) {
			prev.CreatedAt = cs.CreatedAt
		}
		byLower[lk] = prev
	}
	out := make(map[string]domain.CardStats, len(cards))
	for _, c := range cards {
		if cs, ok := byLower[strings.ToLower(c.RelPath)]; ok {
			cs.RelPath = c.RelPath
			out[c.RelPath] = cs
		}
	}
	return out
}
