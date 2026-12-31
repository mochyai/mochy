package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
)

const (
	defaultActiveCardCap = 24
	maxInspectRetries    = 3
)

var errHealedReanchor = errors.New("memory: healed pending summary requires re-anchor")

type handedCandidate struct {
	pending   domain.PendingSummaryPublish
	exists    bool
	curTok    string
	curNodeID string
}

type summaryObservation struct {
	exists              bool
	corrupt             bool
	curText             string
	curTok              string
	curNodeID           string
	baseText            string
	baseTok             string
	hasBaseline         bool
	adopted             bool
	diff                string
	healedPending       bool
	candidateTargetText string
	pendingRecord       *domain.PendingSummaryPublish
}

// sectionCards holds a single refresh's parsed cards, in path order, the
// versions Read actually returned, and health observations for every card
// (valid and invalid). A later List during manual-edit inspection may reuse
// the same versions, never an earlier listing's guess.
type sectionCards struct {
	entries []domain.CardEntry
	tokens  []string
	obs     []domain.GardenCardObservation
}

func (s *Service) readCardEntries(ctx context.Context, o kernel.OwnerID, listed map[string]domain.ListedFile, section string, prior sectionCards) (sectionCards, error) {
	var paths []string
	for p := range listed {
		if domain.IsCardRelPath(p) && domain.SectionOfRelPath(p) == section {
			paths = append(paths, p)
		}
	}
	return s.readCardPaths(ctx, o, listed, paths, prior)
}

func (s *Service) readCardPaths(ctx context.Context, o kernel.OwnerID, listed map[string]domain.ListedFile, paths []string, prior sectionCards) (sectionCards, error) {
	slices.Sort(paths)
	out := sectionCards{
		entries: make([]domain.CardEntry, 0, len(paths)),
		tokens:  make([]string, 0, len(paths)),
		obs:     make([]domain.GardenCardObservation, 0, len(paths)),
	}
	i := 0
	for _, p := range paths {
		file := listed[p]
		for i < len(prior.entries) && prior.entries[i].RelPath < p {
			i++
		}
		if i < len(prior.entries) && prior.entries[i].RelPath == p && file.Token != "" && prior.tokens[i] == file.Token {
			entry := prior.entries[i]
			entry.ModTime = file.ModTime
			out.entries = append(out.entries, entry)
			out.tokens = append(out.tokens, file.Token)
			continue
		}
		raw, tok, rerr := s.d.Tree.Read(ctx, o, p)
		if errors.Is(rerr, fs.ErrNotExist) {
			continue
		}
		if rerr != nil {
			return sectionCards{}, rerr
		}
		card, perr := domain.ParseCard(raw)
		if perr != nil {
			s.d.Log.WarnContext(ctx, "memory: skip invalid card", "owner", o, "path", p, "err", perr)
			out.obs = append(out.obs, domain.GardenCardObservation{
				RelPath:  p,
				Section:  domain.SectionOfRelPath(p),
				Bytes:    len(raw),
				Tokens:   domain.EstimateTokens(string(raw)),
				ModTime:  file.ModTime,
				ParseErr: perr.Error(),
			})
			continue
		}
		out.entries = append(out.entries, domain.CardEntry{RelPath: p, Card: card, ModTime: file.ModTime})
		out.tokens = append(out.tokens, tok)
		out.obs = append(out.obs, domain.GardenCardObservation{
			RelPath: p,
			Section: domain.SectionOfRelPath(p),
			Bytes:   len(raw),
			Tokens:  domain.EstimateTokens(string(raw)),
			ModTime: file.ModTime,
			Card:    card,
		})
	}
	return out, nil
}

// loadAllSectionCards reads every valid card across all sections in one
// listing pass, returning cards grouped independently per section so
// supersedes is computed strictly per section.
func (s *Service) loadAllSectionCards(ctx context.Context, o kernel.OwnerID, listed map[string]domain.ListedFile) (map[string]sectionCards, error) {
	pathsBySec := map[string][]string{}
	for p := range listed {
		if !domain.IsCardRelPath(p) {
			continue
		}
		if sec := domain.SectionOfRelPath(p); sec != "" {
			pathsBySec[sec] = append(pathsBySec[sec], p)
		}
	}
	out := make(map[string]sectionCards, len(pathsBySec))
	for _, sec := range slices.Sorted(maps.Keys(pathsBySec)) {
		entries, err := s.readCardPaths(ctx, o, listed, pathsBySec[sec], sectionCards{})
		if err != nil {
			return nil, err
		}
		out[sec] = entries
	}
	return out, nil
}

// inspectSummary is the single pure observation helper used by both
// AbsorbManualEdits and refreshSummary. It pins LastTokens[sumPath] before
// reading the file, then acquires LockScope and verifies LastTokens[sumPath]
// did not move while reading (retrying up to maxInspectRetries times).
//
// Pending desktop publishes (pending_publish_json[sumPath]) are reconciled
// through FileTree.RecoverPendingSummary while keeping LockScope serialization
// for baseline observations:
//   - Stale ResetEpoch (!= expectedEpoch): cleared (alongside side-table meta) and ignored.
//   - SummaryRecoveryCommitted: rename landed (or retried & committed) and cleared.
//   - SummaryRecoveryHandedToAdmin: external edit preserved on disk; surfaced
//     as a manual diff alongside CandidateTargetText for the librarian.
func (s *Service) inspectSummary(ctx context.Context, o kernel.OwnerID, scopeID, section string, expectedEpoch int64, prior sectionCards) (summaryObservation, error) {
	sumPath := domain.SummaryRelPathOfSection(section)
	for range maxInspectRetries {
		var (
			baseTokBefore string
			pending       domain.PendingSummaryPublish
			hasPending    bool
			pubMeta       domain.SummaryPublishMeta
			hasMeta       bool
		)
		if err := s.tx.do(ctx, func(r Repos) error {
			baseTokBefore = ""
			pending, hasPending = domain.PendingSummaryPublish{}, false
			pubMeta, hasMeta = domain.SummaryPublishMeta{}, false
			st, _, err := r.V2.GetState(o, scopeID)
			if err != nil {
				return err
			}
			if st.ResetEpoch != expectedEpoch {
				return domain.ErrEpochMismatch
			}
			baseTokBefore = st.LastTokens[sumPath]
			pending, hasPending = st.PendingPublish[sumPath]
			if hasPending {
				pubMeta, hasMeta, err = r.V2.GetSummaryPublishMeta(o, scopeID, sumPath)
				if err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return summaryObservation{}, err
		}

		var handedPending *domain.PendingSummaryPublish
		var candidateTargetText string
		if hasPending {
			if pending.ResetEpoch != expectedEpoch {
				stale := false
				if err := s.d.DB.InTx(ctx, func(txCtx context.Context, tx store.Tx) error {
					stale = false
					r := s.d.Bind(tx)
					if err := r.V2.LockScope(o, scopeID); err != nil {
						return err
					}
					st, _, err := r.V2.GetState(o, scopeID)
					if err != nil {
						return err
					}
					if st.ResetEpoch != expectedEpoch {
						return domain.ErrEpochMismatch
					}
					if st.LastTokens[sumPath] != baseTokBefore {
						stale = true
						return nil
					}
					cur, ok := st.PendingPublish[sumPath]
					if !ok || cur != pending {
						stale = true
						return nil
					}
					if busy, err := s.resetBusy(txCtx, tx, o); err != nil {
						return err
					} else if busy {
						return ErrBusy
					}
					nextPending := maps.Clone(st.PendingPublish)
					delete(nextPending, sumPath)
					if err := r.V2.DeleteSummaryPublishMeta(o, scopeID, sumPath); err != nil {
						return err
					}
					return r.V2.SaveSummaryState(o, scopeID, expectedEpoch, domain.SummaryStatePatch{Pending: nextPending})
				}); err != nil {
					return summaryObservation{}, err
				}
				if stale {
					continue
				}
			} else {
				outcome, rerr := s.d.Tree.RecoverPendingSummary(ctx, o, scopeID, sumPath, expectedEpoch, pending, pubMeta, hasMeta)
				if errors.Is(rerr, ErrConflict) {
					continue
				}
				if rerr != nil {
					return summaryObservation{}, rerr
				}
				switch outcome {
				case SummaryRecoveryCommitted:
					curBytes, curTok, rerr := s.d.Tree.Read(ctx, o, sumPath)
					if rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
						return summaryObservation{}, rerr
					}
					return summaryObservation{
						exists:        rerr == nil,
						curText:       string(curBytes),
						curTok:        curTok,
						baseText:      pending.TargetText,
						baseTok:       pending.TargetToken,
						healedPending: true,
					}, nil
				case SummaryRecoveryCleared:
					// Stale cross-root or absent create-only pending record was
					// cleared without writing disk; loop to observe live state.
					continue
				case SummaryRecoveryHandedToAdmin:
					pCopy := pending
					handedPending = &pCopy
					candidateTargetText = pending.TargetText
					if candidateTargetText == "" && hasMeta {
						candidateTargetText = pubMeta.CandidateTargetText
					}
				}
			}
		}

		res, rerr := s.d.Tree.ReadMeta(ctx, o, sumPath)
		exists := rerr == nil
		if rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
			return summaryObservation{}, rerr
		}
		curBytes, curTok, curNodeID := res.Data, res.Token, res.NodeID
		curText := string(curBytes)
		hardCorrupt := exists && domain.IsHardCorruptSummary(curBytes)

		var (
			lastTok     string
			lastText    string
			hasBaseline bool
			adopted     bool
			memEnabled  bool
			stale       bool
		)
		if err := s.d.DB.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			lastTok, lastText, hasBaseline, adopted, memEnabled, stale = "", "", false, false, false, false
			r := s.d.Bind(tx)
			if err := r.V2.LockScope(o, scopeID); err != nil {
				return err
			}
			st, _, err := r.V2.GetState(o, scopeID)
			if err != nil {
				return err
			}
			if st.ResetEpoch != expectedEpoch {
				return domain.ErrEpochMismatch
			}
			var hasTok, hasSum, hasPend bool
			lastTok, hasTok = st.LastTokens[sumPath]
			if lastTok != baseTokBefore {
				stale = true
				return nil
			}
			lastText, hasSum = st.LastGeneratedSummaries[sumPath]
			_, hasPend = st.PendingPublish[sumPath]
			hasBaseline = hasTok || hasSum || hasPend
			adopted = st.HandedEdits[sumPath].IsAdopted(lastTok)
			if hardCorrupt {
				memEnabled, err = r.V2.SettingsEnabled(ctx, o)
				if err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return summaryObservation{}, err
		}
		if stale {
			continue
		}

		base := domain.CardOnlySummary(lastText)
		obs := summaryObservation{
			exists:              exists,
			curText:             curText,
			curTok:              curTok,
			curNodeID:           curNodeID,
			baseText:            base,
			baseTok:             lastTok,
			hasBaseline:         hasBaseline,
			adopted:             adopted,
			candidateTargetText: candidateTargetText,
			pendingRecord:       handedPending,
		}
		diffBase := base
		if adopted {
			diffBase = lastText
			obs.baseText = diffBase
		}
		if !exists {
			if handedPending != nil {
				obs.diff = domain.UnifiedDiff(sumPath, diffBase, "")
				if obs.diff == "" {
					obs.diff = fmt.Sprintf("--- %s\n+++ %s\n@@ -1 +0,0 @@\n-(deleted during pending publish)\n", sumPath, sumPath)
				}
			}
			return obs, nil
		}
		if curTok != "" && curTok == lastTok && (adopted || domain.CanonicalText(lastText) == domain.CanonicalText(base)) {
			return obs, nil
		}
		if hardCorrupt && memEnabled {
			hasValid, err := s.sectionHasValidCard(ctx, o, section, prior)
			if err != nil {
				return summaryObservation{}, err
			}
			if hasValid {
				obs.corrupt = true
				return obs, nil
			}
		}
		obs.diff = domain.UnifiedDiff(sumPath, diffBase, curText)
		if obs.diff != "" && handedPending == nil {
			// Legacy/fallback crash-after-rename recovery: if the on-disk file
			// already equals the deterministic card-only render, self-heal the
			// baseline so neither Maintain nor Refresh misreports a system write
			// as an owner edit.
			rendered, rerr := s.renderSectionSummary(ctx, o, scopeID, section, expectedEpoch, prior)
			if rerr == nil && domain.CanonicalText(curText) == domain.CanonicalText(rendered) {
				if err := s.selfHealBaseline(ctx, o, scopeID, sumPath, lastTok, curTok, rendered, expectedEpoch); err != nil {
					if errors.Is(err, ErrConflict) {
						continue
					}
					return summaryObservation{}, err
				}
				obs.baseTok = curTok
				obs.baseText = rendered
				obs.diff = ""
				obs.healedPending = true
			}
		}
		return obs, nil
	}
	return summaryObservation{}, ErrConflict
}

func (s *Service) sectionHasValidCard(ctx context.Context, o kernel.OwnerID, section string, prior sectionCards) (bool, error) {
	listed, err := s.d.Tree.List(ctx, o)
	if err != nil {
		return false, err
	}
	for i, e := range prior.entries {
		if file, ok := listed[e.RelPath]; ok && file.Token != "" && prior.tokens[i] == file.Token {
			return true, nil
		}
	}
	for p := range listed {
		if !domain.IsCardRelPath(p) || domain.SectionOfRelPath(p) != section {
			continue
		}
		raw, _, rerr := s.d.Tree.Read(ctx, o, p)
		if errors.Is(rerr, fs.ErrNotExist) {
			continue
		}
		if rerr != nil {
			return false, rerr
		}
		if _, perr := domain.ParseCard(raw); perr == nil {
			return true, nil
		}
	}
	return false, nil
}

func (s *Service) loadStatsMap(ctx context.Context, o kernel.OwnerID, scopeID string, expectedEpoch int64) (map[string]domain.CardStats, error) {
	var statsList []domain.CardStats
	if err := s.tx.do(ctx, func(r Repos) error {
		statsList = nil
		st, _, err := r.V2.GetState(o, scopeID)
		if err != nil {
			return err
		}
		if st.ResetEpoch != expectedEpoch {
			return domain.ErrEpochMismatch
		}
		statsList, err = r.V2.ListCardStats(o, scopeID)
		return err
	}); err != nil {
		return nil, err
	}
	statsMap := make(map[string]domain.CardStats, len(statsList))
	for _, cs := range statsList {
		statsMap[cs.RelPath] = cs
	}
	return statsMap, nil
}

func (s *Service) renderSectionSummary(ctx context.Context, o kernel.OwnerID, scopeID, section string, expectedEpoch int64, prior sectionCards) (string, error) {
	listed, err := s.d.Tree.List(ctx, o)
	if err != nil {
		return "", err
	}
	cards, err := s.readCardEntries(ctx, o, listed, section, prior)
	if err != nil {
		return "", err
	}
	statsMap, err := s.loadStatsMap(ctx, o, scopeID, expectedEpoch)
	if err != nil {
		return "", err
	}
	joinedStats := normalizeStatsForCards(statsMap, cards.entries, s.d.Tree.Root().FoldCase)
	active := domain.SelectActiveCards(cards.entries, joinedStats, s.d.Clock.Now(), defaultActiveCardCap)
	return domain.RenderSummary(active, domain.SummaryMaxTokens, domain.SummaryMaxLines), nil
}

// AbsorbManualEdits inspects global/summary.md and all sections/*/summary.md
// via inspectSummary. Owner deviations within MaxManualDiffPageBytes (24,000 B)
// are delivered intact as a unified diff; larger diffs are truncated cleanly on
// a line boundary with a one-line Read hint so the maintenance agent can inspect
// the full file on demand. Pure observation: never writes snapshot files.
func (s *Service) AbsorbManualEdits(ctx context.Context, o kernel.OwnerID, scopeID string, expectedEpoch int64) ([]string, map[string]domain.HandedEdit, error) {
	if err := s.EnsureScopeRoot(ctx, o); err != nil {
		return nil, nil, err
	}
	listed, err := s.d.Tree.List(ctx, o)
	if err != nil {
		return nil, nil, err
	}
	diffs, handed, _, err := s.absorbManualEditsWithListed(ctx, o, scopeID, expectedEpoch, listed)
	return diffs, handed, err
}

func (s *Service) absorbManualEditsWithListed(ctx context.Context, o kernel.OwnerID, scopeID string, expectedEpoch int64, listed map[string]domain.ListedFile) ([]string, map[string]domain.HandedEdit, map[string]handedCandidate, error) {
	var st domain.MemoryState
	if err := s.tx.do(ctx, func(r Repos) error {
		st = domain.MemoryState{}
		var err error
		st, _, err = r.V2.GetState(o, scopeID)
		return err
	}); err != nil {
		return nil, nil, nil, err
	}
	if st.ResetEpoch != expectedEpoch {
		return nil, nil, nil, domain.ErrEpochMismatch
	}
	sections := map[string]bool{domain.GlobalSectionID: true}
	hasCards := map[string]bool{}
	for p := range listed {
		if sec := domain.SectionOfRelPath(p); sec != "" {
			sections[sec] = true
			if domain.IsCardRelPath(p) {
				hasCards[sec] = true
			}
		}
	}
	for p := range st.LastGeneratedSummaries {
		if sec := domain.SectionOfRelPath(p); sec != "" {
			sections[sec] = true
		}
	}

	var (
		explicitDiffs []string
		handed        map[string]domain.HandedEdit
		candidates    map[string]handedCandidate
		usedBytes     int
		needRefresh   bool
	)
	for _, sec := range slices.Sorted(maps.Keys(sections)) {
		sumPath := domain.SummaryRelPathOfSection(sec)
		obs, err := s.inspectSummary(ctx, o, scopeID, sec, expectedEpoch, sectionCards{})
		if err != nil {
			return nil, nil, nil, err
		}
		if !obs.exists && obs.pendingRecord == nil {
			if hasCards[sec] {
				needRefresh = true
			}
			continue
		}
		if obs.corrupt {
			needRefresh = true
			continue
		}
		if obs.diff == "" {
			continue
		}
		remBytes := domain.MaxManualDiffPageBytes - usedBytes
		if len(explicitDiffs) > 0 && len(obs.diff) > remBytes {
			// Leave overflowing sections out of handed so Refresh preserves them
			// and schedules Maintain for the next pass.
			continue
		}
		diffPrompt, consumed := formatManualDiff(sumPath, obs.diff)
		if obs.candidateTargetText != "" {
			diffPrompt += "\n\n[crash-window candidate system summary]\n" +
				domain.TruncateUTF8Lines(obs.candidateTargetText, domain.MaxInlineObservedSummaryBytes)
		}
		usedBytes += consumed
		explicitDiffs = append(explicitDiffs, diffPrompt)
		if handed == nil {
			handed = map[string]domain.HandedEdit{}
		}
		handed[sumPath] = domain.HandedEdit{
			BaseToken:     obs.baseTok,
			ObservedToken: obs.curTok,
			ObservedText:  domain.TruncateUTF8Lines(obs.curText, domain.MaxInlineObservedSummaryBytes),
			DiffTruncated: len(obs.diff) > domain.MaxManualDiffPageBytes,
		}
		if obs.pendingRecord != nil {
			if candidates == nil {
				candidates = map[string]handedCandidate{}
			}
			candidates[sumPath] = handedCandidate{
				pending:   *obs.pendingRecord,
				exists:    obs.exists,
				curTok:    obs.curTok,
				curNodeID: obs.curNodeID,
			}
		}
	}
	if needRefresh && s.d.Work != nil {
		now := s.d.Clock.Now()
		if err := s.inEpoch(ctx, o, scopeID, expectedEpoch, func(ctx context.Context, tx store.Tx, _ Repos, _ domain.MemoryState) error {
			return s.scheduleRefreshTx(ctx, tx, o, scopeID, expectedEpoch, now)
		}); err != nil {
			return nil, nil, nil, err
		}
	}
	return explicitDiffs, handed, candidates, nil
}

func formatManualDiff(sumPath, diffText string) (string, int) {
	if len(diffText) <= domain.MaxManualDiffPageBytes {
		return diffText, len(diffText)
	}
	chunk := domain.TruncateUTF8Lines(diffText, domain.MaxManualDiffPageBytes)
	hint := fmt.Sprintf("\n[... diff truncated (%d of %d bytes shown); use Read on %s to inspect the full file.]", len(chunk), len(diffText), sumPath)
	return strings.TrimSuffix(chunk, "\n") + hint, len(chunk)
}

// refreshSummaries anchors per-path baselines and GardenState under LockScope
// (verifying reset_epoch and !resetBusy), reads all cards once outside the
// lock, computes supersedes strictly per section, and verifies & publishes each
// section summary.
func (s *Service) refreshSummaries(ctx context.Context, o kernel.OwnerID, scopeID string, expectedEpoch int64) (bool, domain.GardenState, map[string]domain.ListedFile, []domain.GardenCardObservation, error) {
	var (
		anchoredTokens map[string]string
		statePaths     []string
		anchoredGS     domain.GardenState
	)
	if err := s.inActiveScope(ctx, o, scopeID, expectedEpoch, func(_ context.Context, _ store.Tx, repos Repos, st domain.MemoryState) error {
		anchoredTokens, statePaths, anchoredGS = nil, nil, domain.GardenState{}
		anchoredTokens = maps.Clone(st.LastTokens)
		statePaths = make([]string, 0, len(st.LastTokens)+len(st.LastGeneratedSummaries)+len(st.PendingPublish))
		for p := range st.LastTokens {
			statePaths = append(statePaths, p)
		}
		for p := range st.LastGeneratedSummaries {
			statePaths = append(statePaths, p)
		}
		for p := range st.PendingPublish {
			statePaths = append(statePaths, p)
		}
		var err error
		anchoredGS, err = repos.V2.GetGardenState(o, scopeID, expectedEpoch)
		return err
	}); err != nil {
		return false, domain.GardenState{}, nil, nil, err
	}
	listed, err := s.d.Tree.List(ctx, o)
	if err != nil {
		return false, domain.GardenState{}, nil, nil, err
	}
	cardsBySection, err := s.loadAllSectionCards(ctx, o, listed)
	if err != nil {
		return false, domain.GardenState{}, nil, nil, err
	}
	statsMap, err := s.loadAndPruneCardStats(ctx, o, scopeID, "", listed, expectedEpoch)
	if err != nil {
		return false, domain.GardenState{}, nil, nil, err
	}
	sections := map[string]bool{domain.GlobalSectionID: true}
	hasCards := map[string]bool{}
	for p := range listed {
		if sec := domain.SectionOfRelPath(p); sec != "" {
			sections[sec] = true
			if domain.IsCardRelPath(p) {
				hasCards[sec] = true
			}
		}
	}
	for _, p := range statePaths {
		if sec := domain.SectionOfRelPath(p); sec != "" {
			sections[sec] = true
		}
	}
	skippedAny := false
	for _, sec := range slices.Sorted(maps.Keys(sections)) {
		sumPath := domain.SummaryRelPathOfSection(sec)
		skipped, err := s.refreshSectionWithCards(ctx, o, scopeID, sec, cardsBySection[sec], hasCards[sec], statsMap, anchoredTokens[sumPath], expectedEpoch)
		if errors.Is(err, errHealedReanchor) {
			// inspectSummary healed a crash-pending publish; re-anchor and
			// re-read fresh cards for this section so stale cards never
			// overwrite the healed summary.
			skipped, err = s.refreshSectionOnce(ctx, o, scopeID, sec, expectedEpoch)
			if errors.Is(err, errHealedReanchor) {
				err = ErrConflict
			}
		}
		if err != nil {
			return false, domain.GardenState{}, nil, nil, err
		}
		if skipped {
			skippedAny = true
		}
	}
	return skippedAny, anchoredGS, listed, flattenCardObservations(cardsBySection), nil
}

// RefreshSummary refreshes section's summary without overwriting any unhanded
// owner edit.
func (s *Service) RefreshSummary(ctx context.Context, o kernel.OwnerID, scopeID, section string, expectedEpoch int64) error {
	_, err := s.refreshSectionOnce(ctx, o, scopeID, section, expectedEpoch)
	if errors.Is(err, errHealedReanchor) {
		_, err = s.refreshSectionOnce(ctx, o, scopeID, section, expectedEpoch)
		if errors.Is(err, errHealedReanchor) {
			return ErrConflict
		}
	}
	return err
}

func (s *Service) refreshSectionOnce(ctx context.Context, o kernel.OwnerID, scopeID, section string, expectedEpoch int64) (bool, error) {
	var anchoredBase string
	sumPath := domain.SummaryRelPathOfSection(section)
	if err := s.inActiveScope(ctx, o, scopeID, expectedEpoch, func(_ context.Context, _ store.Tx, _ Repos, st domain.MemoryState) error {
		anchoredBase = st.LastTokens[sumPath]
		return nil
	}); err != nil {
		return false, err
	}
	listed, err := s.d.Tree.List(ctx, o)
	if err != nil {
		return false, err
	}
	entries, err := s.readCardEntries(ctx, o, listed, section, sectionCards{})
	if err != nil {
		return false, err
	}
	hasCards := false
	for p := range listed {
		if domain.IsCardRelPath(p) && domain.SectionOfRelPath(p) == section {
			hasCards = true
			break
		}
	}
	statsMap, err := s.loadAndPruneCardStats(ctx, o, scopeID, section, listed, expectedEpoch)
	if err != nil {
		return false, err
	}
	return s.refreshSectionWithCards(ctx, o, scopeID, section, entries, hasCards, statsMap, anchoredBase, expectedEpoch)
}

func (s *Service) refreshSectionWithCards(ctx context.Context, o kernel.OwnerID, scopeID, section string, cards sectionCards, hasCards bool, statsMap map[string]domain.CardStats, anchoredBase string, expectedEpoch int64) (bool, error) {
	sumPath := domain.SummaryRelPathOfSection(section)
	obs, err := s.inspectSummary(ctx, o, scopeID, section, expectedEpoch, cards)
	if err != nil {
		return false, err
	}
	if obs.healedPending || (obs.corrupt && len(cards.entries) == 0) {
		return false, errHealedReanchor
	}
	if obs.baseTok != anchoredBase {
		return false, ErrConflict
	}
	if obs.diff != "" {
		return true, nil
	}
	if section != domain.GlobalSectionID && !hasCards {
		if obs.exists || obs.hasBaseline {
			if err := s.removeSectionSummary(ctx, o, scopeID, sumPath, obs.curTok, obs.curNodeID, obs.baseTok, obs.exists, expectedEpoch); err != nil {
				return false, err
			}
		}
		return false, nil
	}
	joinedStats := normalizeStatsForCards(statsMap, cards.entries, s.d.Tree.Root().FoldCase)
	active := domain.SelectActiveCards(cards.entries, joinedStats, s.d.Clock.Now(), defaultActiveCardCap)
	rendered := domain.RenderSummary(active, domain.SummaryMaxTokens, domain.SummaryMaxLines)
	if obs.exists && (!obs.corrupt || obs.curText == rendered) && domain.CanonicalText(obs.curText) == domain.CanonicalText(rendered) {
		if obs.adopted || obs.baseTok != obs.curTok || domain.CanonicalText(obs.baseText) != domain.CanonicalText(rendered) {
			if err := s.selfHealBaseline(ctx, o, scopeID, sumPath, obs.baseTok, obs.curTok, rendered, expectedEpoch); err != nil {
				return false, err
			}
		}
		return false, nil
	}
	if rendered == "" && !obs.exists {
		return false, nil
	}
	// Separate DB baseline obs.baseTok from file CAS expectedFile: a 1A
	// missing-file rebuild uses expectedFile == "" even when obs.baseTok != "".
	expectedFile := ""
	expectedNodeID := ""
	if obs.exists {
		expectedFile = obs.curTok
		expectedNodeID = obs.curNodeID
	}
	if err := s.publishSummary(ctx, o, scopeID, sumPath, []byte(rendered), expectedFile, expectedNodeID, obs.baseTok, expectedEpoch); err != nil {
		return false, err
	}
	return false, nil
}

func (s *Service) verifyEpoch(ctx context.Context, o kernel.OwnerID, scopeID string, expectedEpoch int64) error {
	return s.tx.do(ctx, func(r Repos) error {
		st, _, err := r.V2.GetState(o, scopeID)
		if err != nil {
			return err
		}
		if st.ResetEpoch != expectedEpoch {
			return domain.ErrEpochMismatch
		}
		return nil
	})
}

func pendingMapOf(cands map[string]handedCandidate) map[string]domain.PendingSummaryPublish {
	out := make(map[string]domain.PendingSummaryPublish, len(cands))
	for k, c := range cands {
		out[k] = c.pending
	}
	return out
}

// clearPendingForDrainFreeze clears conflicting pending_publish_json rows,
// handed_edits_json entries, active maintenance slots, and side-table metadata
// under LockScope while strictly preserving on-disk summary.md and prior
// LastTokens/LastGeneratedSummaries baselines. Revoked active runs are
// cancelled after LockScope commits.
func (s *Service) clearPendingForDrainFreeze(ctx context.Context, o kernel.OwnerID, scopeID string, expectedEpoch int64, targets map[string]domain.PendingSummaryPublish, reason string) error {
	var (
		prevLib    kernel.RunID
		prevGarden kernel.RunID
	)
	now := s.d.Clock.Now().UTC()
	if err := s.inActiveScope(ctx, o, scopeID, expectedEpoch, func(txCtx context.Context, _ store.Tx, r Repos, st domain.MemoryState) error {
		prevLib, prevGarden = "", ""
		if len(st.PendingPublish) == 0 && len(st.HandedEdits) == 0 && st.ActiveRunID == "" {
			return nil
		}
		gs, err := r.V2.GetGardenState(o, scopeID, expectedEpoch)
		if err != nil {
			return err
		}
		prevLib = st.ActiveRunID
		prevGarden = gs.ActiveRunID
		return clearPendingInTx(txCtx, r, o, scopeID, st, gs, targets, reason, now, s.d.Log)
	}); err != nil {
		return err
	}
	s.cancelRun(ctx, o, prevLib)
	if prevGarden != prevLib {
		s.cancelRun(ctx, o, prevGarden)
	}
	return nil
}

func clearPendingInTx(txCtx context.Context, r Repos, o kernel.OwnerID, scopeID string, st domain.MemoryState, gs domain.GardenState, targets map[string]domain.PendingSummaryPublish, reason string, now time.Time, log *slog.Logger) error {
	nextPending := maps.Clone(st.PendingPublish)
	nextHanded := maps.Clone(st.HandedEdits)
	cleared := false
	for rel, expect := range targets {
		cur, ok := nextPending[rel]
		if !ok || cur != expect {
			continue
		}
		delete(nextPending, rel)
		if nextHanded != nil {
			delete(nextHanded, rel)
		}
		if err := r.V2.DeleteSummaryPublishMeta(o, scopeID, rel); err != nil {
			return err
		}
		cleared = true
		if log != nil {
			log.WarnContext(txCtx, "memory: cleared conflicting pending summary publish without overwriting disk",
				"owner", o, "scope", scopeID, "path", rel, "epoch", st.ResetEpoch, "reason", reason)
		}
	}
	if !cleared {
		return nil
	}
	if err := r.V2.SaveSummaryState(o, scopeID, st.ResetEpoch, domain.SummaryStatePatch{
		Pending: nextPending,
		Handed:  nextHanded,
	}); err != nil {
		return err
	}
	if st.ActiveRunID != "" {
		if _, err := r.V2.ReleaseActiveRun(o, scopeID, st.ActiveRunID, now); err != nil {
			return err
		}
	}
	if gs.ActiveRunID != "" {
		gs.ActiveRunID = ""
		if err := r.V2.SaveGardenState(o, scopeID, st.ResetEpoch, gs, now); err != nil {
			return err
		}
	}
	return nil
}
