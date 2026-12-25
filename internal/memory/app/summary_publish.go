package app

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
)

// commitSingleBaselineIn merges one summary path update into st's baseline
// maps, clears any pending_publish record for relPath, and retires any idle
// Adopted marker on handed_edits for relPath, committing atomically via
// V2Repo.SaveSummaryState under reset_epoch fencing.
func commitSingleBaselineIn(v2 V2Repo, o kernel.OwnerID, scopeID string, st domain.MemoryState, relPath, token, text string) error {
	return updateSingleBaselineIn(v2, o, scopeID, st, relPath, token, text, false)
}

// deleteSingleBaselineIn removes relPath's summary baseline entries from st's
// maps, clears any pending_publish record for relPath, and retires any idle
// Adopted marker on handed_edits for relPath.
func deleteSingleBaselineIn(v2 V2Repo, o kernel.OwnerID, scopeID string, st domain.MemoryState, relPath string) error {
	return updateSingleBaselineIn(v2, o, scopeID, st, relPath, "", "", true)
}

func updateSingleBaselineIn(v2 V2Repo, o kernel.OwnerID, scopeID string, st domain.MemoryState, relPath, token, text string, remove bool) error {
	tokens := maps.Clone(st.LastTokens)
	if tokens == nil {
		tokens = map[string]string{}
	}
	summaries := maps.Clone(st.LastGeneratedSummaries)
	if summaries == nil {
		summaries = map[string]string{}
	}
	pending := maps.Clone(st.PendingPublish)
	if pending == nil {
		pending = map[string]domain.PendingSummaryPublish{}
	}
	handed := maps.Clone(st.HandedEdits)
	if handed == nil {
		handed = map[string]domain.HandedEdit{}
	}
	if remove {
		delete(tokens, relPath)
		delete(summaries, relPath)
	} else {
		tokens[relPath] = token
		summaries[relPath] = text
	}
	delete(pending, relPath)
	if h, ok := handed[relPath]; ok {
		if h.RunID == "" {
			delete(handed, relPath)
		} else {
			h.Adopted = false
			h.AdoptedToken = ""
			handed[relPath] = h
		}
	}
	return v2.SaveSummaryState(o, scopeID, st.ResetEpoch, domain.SummaryStatePatch{
		Tokens:    tokens,
		Summaries: summaries,
		Pending:   pending,
		Handed:    handed,
	})
}

// removeSectionSummary deletes an empty non-global section's summary file (when
// present, guarded by expectedFile) and clears its summary baselines under
// LockScope fencing. On desktop local disk, file deletion runs outside DB InTx
// via DeleteIf with a read-only epoch/baseline preCheck under Local.mu.
func (s *Service) removeSectionSummary(ctx context.Context, o kernel.OwnerID, scopeID, relPath, expectedFile, observedBase string, fileExists bool, expectedEpoch int64) error {
	if s.d.Cloud.LocalRoot() != "" {
		if fileExists {
			preCheck := s.localActivePreCheck(o, scopeID, expectedEpoch, func(st domain.MemoryState) error {
				if st.LastTokens[relPath] != observedBase {
					return ErrConflict
				}
				return nil
			})
			if err := s.d.Cloud.DeleteIf(ctx, o, relPath, expectedFile, preCheck); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
		return s.inActiveScope(ctx, o, scopeID, expectedEpoch, func(_ context.Context, _ store.Tx, r Repos, st domain.MemoryState) error {
			if st.LastTokens[relPath] != observedBase {
				return ErrConflict
			}
			return deleteSingleBaselineIn(r.V2, o, scopeID, st, relPath)
		})
	}
	return s.inActiveScope(ctx, o, scopeID, expectedEpoch, func(ctx context.Context, tx store.Tx, r Repos, st domain.MemoryState) error {
		if st.LastTokens[relPath] != observedBase {
			return ErrConflict
		}
		if fileExists {
			if err := s.d.Cloud.DeleteIn(ctx, tx, o, relPath, expectedFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
		return deleteSingleBaselineIn(r.V2, o, scopeID, st, relPath)
	})
}

func (s *Service) selfHealBaseline(ctx context.Context, o kernel.OwnerID, scopeID, sumPath, observedBase, curTok, rendered string, expectedEpoch int64) error {
	return s.inActiveScope(ctx, o, scopeID, expectedEpoch, func(_ context.Context, _ store.Tx, r Repos, st domain.MemoryState) error {
		if st.LastTokens[sumPath] != observedBase {
			return ErrConflict
		}
		return commitSingleBaselineIn(r.V2, o, scopeID, st, sumPath, curTok, rendered)
	})
}

func (s *Service) commitPendingPublish(ctx context.Context, o kernel.OwnerID, scopeID, sumPath, targetTok, targetText string, expectedEpoch int64) error {
	return s.inActiveScope(ctx, o, scopeID, expectedEpoch, func(_ context.Context, _ store.Tx, r Repos, st domain.MemoryState) error {
		p, ok := st.PendingPublish[sumPath]
		if !ok {
			if st.LastTokens[sumPath] == targetTok {
				// Already committed by a concurrent inspectSummary self-heal.
				return nil
			}
			return ErrConflict
		}
		if p.ResetEpoch != expectedEpoch || p.TargetToken != targetTok {
			return ErrConflict
		}
		return commitSingleBaselineIn(r.V2, o, scopeID, st, sumPath, targetTok, targetText)
	})
}

func (s *Service) clearPendingPublish(ctx context.Context, o kernel.OwnerID, scopeID, sumPath, targetTok string, expectedEpoch int64) error {
	return s.inActiveScope(ctx, o, scopeID, expectedEpoch, func(_ context.Context, _ store.Tx, r Repos, st domain.MemoryState) error {
		p, ok := st.PendingPublish[sumPath]
		if !ok || p.ResetEpoch != expectedEpoch || p.TargetToken != targetTok {
			return nil
		}
		pending := maps.Clone(st.PendingPublish)
		delete(pending, sumPath)
		return r.V2.SaveSummaryState(o, scopeID, expectedEpoch, domain.SummaryStatePatch{Pending: pending})
	})
}

// publishSummary is the single system write path for summary.md files.
//
// On cloud space (LocalRoot == ""), blob upload runs outside DB transactions
// and entry placement + baseline commit share a single LockScope transaction
// fenced by reset_epoch, !resetBusy, and st.LastTokens[relPath] == observedBase.
//
// On desktop local disk (LocalRoot != ""), writes follow a 3-step protocol
// obeying the global lock order (DB write Tx -> Local.mu; never DB.InTx inside
// Local.mu):
//  1. Tx1 (LockScope): verify reset_epoch, !resetBusy, and observedBase; record
//     pending_publish_json[relPath] stamped with ResetEpoch.
//  2. Disk write (Local.WriteIf): hold Local.mu once, run read-only DB.Read
//     preCheck verifying reset_epoch and pending target token, then write via
//     lock-free strict CAS writeRelLocked using expectedFile ("" for 1A rebuild).
//     If ErrConflict and on-disk token already equals newTok, treat as landed.
//  3. Tx2 (LockScope): verify reset_epoch, !resetBusy, and pending target
//     token (or already-committed baseline); atomically commit baseline and
//     clear pending_publish_json[relPath].
func (s *Service) publishSummary(ctx context.Context, o kernel.OwnerID, scopeID, relPath string, body []byte, expectedFile, observedBase string, expectedEpoch int64) error {
	if s.d.Cloud.LocalRoot() != "" {
		return s.publishSummaryLocal(ctx, o, scopeID, relPath, body, expectedFile, observedBase, expectedEpoch)
	}
	publish, newTok, err := s.d.Cloud.PrepareWrite(ctx, o, relPath, body, expectedFile)
	if err != nil {
		return err
	}
	text := string(body)
	return s.inActiveScope(ctx, o, scopeID, expectedEpoch, func(ctx context.Context, tx store.Tx, r Repos, st domain.MemoryState) error {
		if st.LastTokens[relPath] != observedBase {
			return ErrConflict
		}
		if err := publish(ctx, tx); err != nil {
			return err
		}
		return commitSingleBaselineIn(r.V2, o, scopeID, st, relPath, newTok, text)
	})
}

func (s *Service) publishSummaryLocal(ctx context.Context, o kernel.OwnerID, scopeID, relPath string, body []byte, expectedFile, observedBase string, expectedEpoch int64) error {
	_, newTok, err := s.d.Cloud.PrepareWrite(ctx, o, relPath, body, expectedFile)
	if err != nil {
		return err
	}
	text := string(body)

	// Step 1 (Tx1): register pending_publish_json[relPath] under LockScope.
	if err := s.inActiveScope(ctx, o, scopeID, expectedEpoch, func(_ context.Context, _ store.Tx, r Repos, st domain.MemoryState) error {
		if st.LastTokens[relPath] != observedBase {
			return ErrConflict
		}
		pending := maps.Clone(st.PendingPublish)
		if pending == nil {
			pending = map[string]domain.PendingSummaryPublish{}
		}
		pending[relPath] = domain.PendingSummaryPublish{
			ResetEpoch:   expectedEpoch,
			FileExpected: expectedFile,
			TargetToken:  newTok,
			TargetText:   text,
		}
		return r.V2.SaveSummaryState(o, scopeID, expectedEpoch, domain.SummaryStatePatch{Pending: pending})
	}); err != nil {
		return err
	}

	// Step 2: write disk via Local.WriteIf (holds Local.mu once; read-only
	// DB.Read preCheck verifies reset_epoch and pending target before rename).
	preCheck := s.localActivePreCheck(o, scopeID, expectedEpoch, func(st domain.MemoryState) error {
		p, ok := st.PendingPublish[relPath]
		if !ok || p.ResetEpoch != expectedEpoch || p.TargetToken != newTok {
			return ErrConflict
		}
		return nil
	})
	if werr := s.d.Cloud.WriteIf(ctx, o, relPath, body, expectedFile, preCheck); werr != nil {
		landed := false
		if errors.Is(werr, ErrConflict) {
			if _, curTok, rerr := s.d.Cloud.Read(ctx, o, relPath); rerr == nil && curTok == newTok {
				landed = true
			} else if rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
				s.d.Log.WarnContext(ctx, "memory: probe local summary after conflict", "owner", o, "path", relPath, "err", rerr)
			}
		}
		if !landed {
			if !errors.Is(werr, domain.ErrEpochMismatch) && !errors.Is(werr, ErrBusy) {
				if cerr := s.clearPendingPublish(ctx, o, scopeID, relPath, newTok, expectedEpoch); cerr != nil && !errors.Is(cerr, domain.ErrEpochMismatch) && !errors.Is(cerr, ErrBusy) {
					s.d.Log.WarnContext(ctx, "memory: clear failed pending summary publish", "owner", o, "path", relPath, "err", cerr)
				}
			}
			return werr
		}
	}

	// Step 3 (Tx2): atomically commit baseline and clear pending_publish[relPath].
	return s.commitPendingPublish(ctx, o, scopeID, relPath, newTok, text, expectedEpoch)
}

const orphanStatsGraceWindow = time.Hour

// loadAndPruneCardStats loads memory_card_stats under LockScope + reset_epoch
// fencing and prunes rows whose card is absent from listed and whose latest
// recorded timestamp is older than orphanStatsGraceWindow (1h). Unread cards
// are never seeded into memory_card_stats; SelectActiveCards falls back to
// CardEntry.ModTime from Cloud.List.
func (s *Service) loadAndPruneCardStats(ctx context.Context, o kernel.OwnerID, scopeID, section string, listed map[string]domain.ListedFile, expectedEpoch int64) (map[string]domain.CardStats, error) {
	cutoff := s.d.Clock.Now().Add(-orphanStatsGraceWindow)
	foldCase := s.d.Cloud.LocalRoot() != ""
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

// normalizeStatsForCards joins statsMap onto cards' canonical RelPaths. On
// Desktop (foldCase=true), any stats rows recorded under case-variant paths are
// folded in memory (max LastUsedAt, earliest non-zero CreatedAt) with zero
// extra filesystem I/O on the read hot path.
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
