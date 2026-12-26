package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
)

const (
	defaultActiveCardCap = 24
	maxInspectRetries    = 3
)

var errHealedReanchor = errors.New("memory: healed pending summary requires re-anchor")

type summaryObservation struct {
	exists        bool
	corrupt       bool
	curText       string
	curTok        string
	baseText      string
	baseTok       string
	hasBaseline   bool
	adopted       bool
	diff          string
	healedPending bool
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
		raw, tok, rerr := s.d.Cloud.Read(ctx, o, p)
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
// atomically inside the same LockScope transaction:
//   - Stale ResetEpoch (!= expectedEpoch): cleared and ignored.
//   - On-disk curTok == TargetToken: committed as baseline and cleared
//     (post-rename crash recovery).
//   - On-disk matches FileExpected (in-flight write): NEVER cleared here.
//   - On-disk differs from both FileExpected and TargetToken (external
//     overwrite): cleared and surfaced as a manual diff.
func (s *Service) inspectSummary(ctx context.Context, o kernel.OwnerID, scopeID, section string, expectedEpoch int64, prior sectionCards) (summaryObservation, error) {
	sumPath := domain.SummaryRelPathOfSection(section)
	for range maxInspectRetries {
		var baseTokBefore string
		if err := s.tx.do(ctx, func(r Repos) error {
			baseTokBefore = ""
			st, _, err := r.V2.GetState(o, scopeID)
			if err != nil {
				return err
			}
			if st.ResetEpoch != expectedEpoch {
				return domain.ErrEpochMismatch
			}
			baseTokBefore = st.LastTokens[sumPath]
			return nil
		}); err != nil {
			return summaryObservation{}, err
		}

		curBytes, curTok, rerr := s.d.Cloud.Read(ctx, o, sumPath)
		exists := rerr == nil
		if rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
			return summaryObservation{}, rerr
		}
		curText := string(curBytes)
		hardCorrupt := exists && domain.IsHardCorruptSummary(curBytes)

		var (
			lastTok     string
			lastText    string
			hasBaseline bool
			adopted     bool
			memEnabled  bool
			stale       bool
			healed      bool
			healedText  string
		)
		if err := s.d.DB.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			lastTok, lastText, hasBaseline, adopted, memEnabled, stale, healed, healedText = "", "", false, false, false, false, false, ""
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

			if pending, hasPending := st.PendingPublish[sumPath]; hasPending {
				if pending.ResetEpoch != expectedEpoch {
					if busy, err := s.resetBusy(ctx, tx, o); err != nil {
						return err
					} else if busy {
						return ErrBusy
					}
					nextPending := maps.Clone(st.PendingPublish)
					delete(nextPending, sumPath)
					return r.V2.SaveSummaryState(o, scopeID, expectedEpoch, domain.SummaryStatePatch{Pending: nextPending})
				}
				switch {
				case exists && curTok == pending.TargetToken:
					if busy, err := s.resetBusy(ctx, tx, o); err != nil {
						return err
					} else if busy {
						return ErrBusy
					}
					if err := commitSingleBaselineIn(r.V2, o, scopeID, st, sumPath, pending.TargetToken, pending.TargetText); err != nil {
						return err
					}
					healed = true
					healedText = pending.TargetText
					return nil
				case (!exists && pending.FileExpected == "") || (exists && curTok == pending.FileExpected):
					// In-flight publish managed by single-writer Refresh: never clear it here.
				default:
					if busy, err := s.resetBusy(ctx, tx, o); err != nil {
						return err
					} else if busy {
						return ErrBusy
					}
					nextPending := maps.Clone(st.PendingPublish)
					delete(nextPending, sumPath)
					return r.V2.SaveSummaryState(o, scopeID, expectedEpoch, domain.SummaryStatePatch{Pending: nextPending})
				}
			}
			return nil
		}); err != nil {
			return summaryObservation{}, err
		}
		if stale {
			continue
		}
		if healed {
			return summaryObservation{
				exists:        true,
				curText:       curText,
				curTok:        curTok,
				baseText:      healedText,
				baseTok:       curTok,
				healedPending: true,
			}, nil
		}

		base := domain.CardOnlySummary(lastText)
		obs := summaryObservation{
			exists:      exists,
			curText:     curText,
			curTok:      curTok,
			baseText:    base,
			baseTok:     lastTok,
			hasBaseline: hasBaseline,
			adopted:     adopted,
		}
		if !exists {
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
		diffBase := base
		if adopted {
			diffBase = lastText
			obs.baseText = diffBase
		}
		obs.diff = domain.UnifiedDiff(sumPath, diffBase, curText)
		if obs.diff != "" {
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
	listed, err := s.d.Cloud.List(ctx, o)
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
		raw, _, rerr := s.d.Cloud.Read(ctx, o, p)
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
	listed, err := s.d.Cloud.List(ctx, o)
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
	joinedStats := normalizeStatsForCards(statsMap, cards.entries, s.d.Cloud.LocalRoot() != "")
	active := domain.SelectActiveCards(cards.entries, joinedStats, s.d.Clock.Now(), defaultActiveCardCap)
	return domain.RenderSummary(active, domain.SummaryMaxTokens, domain.SummaryMaxLines), nil
}

// AbsorbManualEdits inspects global/summary.md and all sections/*/summary.md
// via inspectSummary. Owner deviations within MaxManualDiffPageBytes (24,000 B)
// are delivered intact as a unified diff; larger diffs are truncated cleanly on
// a line boundary with a one-line Read hint so the maintenance agent can inspect
// the full file on demand. Pure observation: never writes snapshot files.
func (s *Service) AbsorbManualEdits(ctx context.Context, o kernel.OwnerID, scopeID string, expectedEpoch int64) ([]string, map[string]domain.HandedEdit, error) {
	listed, err := s.d.Cloud.List(ctx, o)
	if err != nil {
		return nil, nil, err
	}
	return s.absorbManualEditsWithListed(ctx, o, scopeID, expectedEpoch, listed)
}

func (s *Service) absorbManualEditsWithListed(ctx context.Context, o kernel.OwnerID, scopeID string, expectedEpoch int64, listed map[string]domain.ListedFile) ([]string, map[string]domain.HandedEdit, error) {
	var st domain.MemoryState
	if err := s.tx.do(ctx, func(r Repos) error {
		st = domain.MemoryState{}
		var err error
		st, _, err = r.V2.GetState(o, scopeID)
		return err
	}); err != nil {
		return nil, nil, err
	}
	if st.ResetEpoch != expectedEpoch {
		return nil, nil, domain.ErrEpochMismatch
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
		usedBytes     int
		needRefresh   bool
	)
	for _, sec := range slices.Sorted(maps.Keys(sections)) {
		sumPath := domain.SummaryRelPathOfSection(sec)
		obs, err := s.inspectSummary(ctx, o, scopeID, sec, expectedEpoch, sectionCards{})
		if err != nil {
			return nil, nil, err
		}
		if !obs.exists {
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
		usedBytes += consumed
		explicitDiffs = append(explicitDiffs, diffPrompt)
		if handed == nil {
			handed = map[string]domain.HandedEdit{}
		}
		handed[sumPath] = domain.HandedEdit{
			BaseToken:     obs.baseTok,
			ObservedToken: obs.curTok,
			ObservedText:  domain.TruncateUTF8Lines(obs.curText, domain.MaxInlineObservedSummaryBytes),
		}
	}
	if needRefresh && s.d.Work != nil {
		now := s.d.Clock.Now()
		if err := s.inEpoch(ctx, o, scopeID, expectedEpoch, func(ctx context.Context, tx store.Tx, _ Repos, _ domain.MemoryState) error {
			return s.scheduleRefreshTx(ctx, tx, o, scopeID, expectedEpoch, now)
		}); err != nil {
			return nil, nil, err
		}
	}
	return explicitDiffs, handed, nil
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
		anchoredGS, err = repos.V2.GetGardenState(o, scopeID)
		return err
	}); err != nil {
		return false, domain.GardenState{}, nil, nil, err
	}
	listed, err := s.d.Cloud.List(ctx, o)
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
	listed, err := s.d.Cloud.List(ctx, o)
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
			if err := s.removeSectionSummary(ctx, o, scopeID, sumPath, obs.curTok, obs.baseTok, obs.exists, expectedEpoch); err != nil {
				return false, err
			}
		}
		return false, nil
	}
	joinedStats := normalizeStatsForCards(statsMap, cards.entries, s.d.Cloud.LocalRoot() != "")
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
	if obs.exists {
		expectedFile = obs.curTok
	}
	if err := s.publishSummary(ctx, o, scopeID, sumPath, []byte(rendered), expectedFile, obs.baseTok, expectedEpoch); err != nil {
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
