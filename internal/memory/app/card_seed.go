package app

import (
	"context"
	"fmt"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

const legacyCardBodyBudget = domain.MaxCardBytes - 2048

// EnsureSeeded runs the per-scope one-time upgrade seed barrier before any
// memory read, write, epoch injection, readiness check, or maintenance pass.
// On steady-state scopes (seeded == true), it takes a single read-only snapshot
// with zero write transactions. It NEVER skips solely because reset_epoch > 0
// or memory_cards is non-empty, and NEVER seeds or mirrors while memory
// settings are disabled.
func (s *CardService) EnsureSeeded(ctx context.Context, o kernel.OwnerID, scopeID string) error {
	_, err := s.ensureSeededEpoch(ctx, o, scopeID)
	return err
}

// ensureSeededEpoch runs EnsureSeeded and returns the reset_epoch observed
// before acquiring LockScope so callers (Write/Delete) can fence against any
// concurrent Reset that landed while the operation was in flight.
func (s *CardService) ensureSeededEpoch(ctx context.Context, o kernel.OwnerID, scopeID string) (int64, error) {
	if s == nil || s.d.DB == nil {
		return 0, nil
	}
	sc := domain.NormalizeScopeID(scopeID)
	var (
		seeded        bool
		enabled       bool
		pendingReset  bool
		capturedEpoch int64
	)
	if s.d.BindRead != nil {
		if err := s.d.DB.Read(ctx, func(rctx context.Context, sn store.Snapshot) error {
			seeded, enabled, pendingReset, capturedEpoch = false, false, false, 0
			v2 := s.d.BindRead(sn)
			on, err := v2.SettingsEnabled(rctx, o)
			if err != nil {
				return err
			}
			st, _, err := v2.GetState(o, sc)
			if err != nil {
				return err
			}
			seeded, enabled, capturedEpoch = st.Seeded, on, st.ResetEpoch
			if !seeded && enabled {
				pendingReset, err = s.hasPendingLegacyResetAt(rctx, sn, o, capturedEpoch)
				if err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return 0, err
		}
	} else {
		if err := s.tx.do(ctx, func(r Repos) error {
			seeded, enabled, pendingReset, capturedEpoch = false, false, false, 0
			on, err := r.V2.SettingsEnabled(ctx, o)
			if err != nil {
				return err
			}
			st, _, err := r.V2.GetState(o, sc)
			if err != nil {
				return err
			}
			seeded, enabled, capturedEpoch = st.Seeded, on, st.ResetEpoch
			return nil
		}); err != nil {
			return 0, err
		}
	}
	if seeded || !enabled {
		return capturedEpoch, nil
	}

	var seedFiles []SeedFile
	if !pendingReset && s.d.Seed != nil {
		var err error
		seedFiles, err = s.d.Seed.ReadAll(ctx, o)
		if err != nil {
			return 0, err
		}
	}
	err := s.d.DB.InTx(ctx, func(txCtx context.Context, tx store.Tx) error {
		r := s.d.Bind(tx)
		if err := r.V2.LockScope(o, sc); err != nil {
			return err
		}
		on, err := r.V2.SettingsEnabled(txCtx, o)
		if err != nil || !on {
			return err
		}
		curSt, _, err := r.V2.GetState(o, sc)
		if err != nil {
			return err
		}
		if curSt.Seeded || curSt.ResetEpoch != capturedEpoch {
			return nil
		}

		// If a pre-upgrade KindReset work item is still live for this owner
		// (crashed N-1 Reset, which already incremented reset_epoch in DB),
		// mark seeded=true and bump revisions instead of resurrecting leftover
		// external files.
		if hasReset, err := s.hasPendingLegacyResetAt(txCtx, tx, o, curSt.ResetEpoch); err != nil {
			return err
		} else if hasReset {
			if err := r.V2.MarkSeeded(o, sc, true); err != nil {
				return err
			}
			if s.d.MirrorEnabled && s.d.Work != nil {
				if err := scheduleMirrorTx(txCtx, tx, s.d.Work, o, sc, curSt.ResetEpoch, s.d.Clock.Now().UTC()); err != nil {
					return err
				}
			}
			return nil
		}

		legacyStats, err := r.V2.ListLegacyCardStats(o, sc)
		if err != nil {
			return err
		}
		legacyOutputs, branchOf, err := r.V2.ListLegacyStage1Outputs(o)
		if err != nil {
			return err
		}

		now := s.d.Clock.Now().UTC()
		insertedAny := false
		byPath := make(map[string]SeedFile, len(seedFiles))
		for _, f := range seedFiles {
			byPath[f.RelPath] = f
		}

		insertParsedCard := func(rel string, rawBytes []byte, modTime time.Time, fallbackStatsKey string) error {
			norm := normalizeNewlines(string(rawBytes))
			if len(norm) > domain.MaxCardBytes {
				return nil
			}
			c, perr := domain.ParseCard([]byte(norm))
			if perr != nil {
				return nil
			}
			rec := buildCardRecord(o, sc, rel, norm, c, modTime, now)
			if st, ok := legacyStats[rel]; ok {
				applyLegacyStats(&rec, st)
			} else if fallbackStatsKey != "" {
				if st, ok := legacyStats[fallbackStatsKey]; ok {
					applyLegacyStats(&rec, st)
				}
			}
			inserted, err := r.V2.SeedCardIfAbsent(rec)
			if err != nil {
				return err
			}
			if inserted {
				insertedAny = true
			}
			return nil
		}

		// 1. Import existing v2 cards: global/cards/ first (wins collisions over
		//    legacy _global/cards/), then relinked _global/cards/, then section cards.
		var legacyGlobal, sectionCards []SeedFile
		for _, f := range seedFiles {
			switch {
			case strings.HasPrefix(f.RelPath, domain.GlobalCardsPrefix) && domain.IsCardRelPath(f.RelPath):
				if err := insertParsedCard(f.RelPath, f.Data, f.ModTime, ""); err != nil {
					return err
				}
			case strings.HasPrefix(f.RelPath, domain.LegacyGlobalPrefix+domain.CardsSubdir+"/"):
				legacyGlobal = append(legacyGlobal, f)
			case strings.HasPrefix(f.RelPath, domain.SectionsPrefix) && domain.IsCardRelPath(f.RelPath):
				sectionCards = append(sectionCards, f)
			}
		}
		for _, f := range legacyGlobal {
			target, ok := domain.MovedGlobalPath(f.RelPath)
			if !ok || !domain.IsCardRelPath(target) {
				continue
			}
			relinked, _ := domain.RelinkCard(f.Data)
			if err := insertParsedCard(target, relinked, f.ModTime, f.RelPath); err != nil {
				return err
			}
		}
		for _, f := range sectionCards {
			if err := insertParsedCard(f.RelPath, f.Data, f.ModTime, ""); err != nil {
				return err
			}
		}

		// 2. Import legacy non-card artifacts losslessly (splitting oversized
		//    documents across numbered cards) and guarded by memory_migrated
		//    tombstones with collision-safe path disambiguation so no legacy
		//    content is ever truncated or silently dropped.
		seedLegacyCard := func(baseRel string, c domain.Card, updated time.Time) error {
			done, err := r.V2.Migrated(o, sc, c.ID)
			if err != nil || done {
				return err
			}
			raw, err := domain.FormatCard(c)
			if err != nil {
				return err
			}
			norm := normalizeNewlines(string(raw))
			idSuffix := strings.TrimPrefix(c.ID, "c-")
			if len(idSuffix) > 6 {
				idSuffix = idSuffix[:6]
			}
			stemBase := strings.TrimSuffix(baseRel, ".md")
			for attempt := 0; attempt < 32; attempt++ {
				rel := baseRel
				if attempt == 1 {
					rel = stemBase + "-" + idSuffix + ".md"
				} else if attempt > 1 {
					rel = fmt.Sprintf("%s-%s-%d.md", stemBase, idSuffix, attempt)
				}
				rec := buildCardRecord(o, sc, rel, norm, c, updated, now)
				inserted, err := r.V2.SeedCardIfAbsent(rec)
				if err != nil {
					return err
				}
				if inserted {
					insertedAny = true
					_, err = r.V2.MarkMigrated(o, sc, c.ID, now)
					return err
				}
				existing, found, err := r.V2.GetCard(o, sc, rel)
				if err != nil {
					return err
				}
				if found && existing.CardID == c.ID {
					_, err = r.V2.MarkMigrated(o, sc, c.ID, now)
					return err
				}
			}
			return fmt.Errorf("memory: could not find non-colliding path for legacy card %s", baseRel)
		}

		seedLegacyArtifact := func(baseRel, seedKey, title, fallbackSummary, origin string, pinned bool, sources []domain.CardSource, body string, updated time.Time) error {
			baseID := domain.CardIDFromSeed(seedKey)
			done, err := r.V2.Migrated(o, sc, baseID)
			if err != nil || done {
				return err
			}
			chunks := splitCardBody(body, legacyCardBodyBudget)
			for i, chunk := range chunks {
				partRel := baseRel
				partTitle := title
				partID := baseID
				if len(chunks) > 1 {
					partRel = fmt.Sprintf("%s-part-%d.md", strings.TrimSuffix(baseRel, ".md"), i+1)
					partTitle = fmt.Sprintf("%s (Part %d/%d)", title, i+1, len(chunks))
					partID = domain.CardIDFromSeed(fmt.Sprintf("%s:part:%d", seedKey, i+1))
				}
				c := domain.Card{
					ID:        partID,
					Title:     partTitle,
					Summary:   domain.FirstLineSummary(chunk, fallbackSummary),
					Origin:    origin,
					Pinned:    pinned,
					Sources:   sources,
					UpdatedAt: updated,
					Body:      chunk,
				}
				if err := seedLegacyCard(partRel, c, updated); err != nil {
					return err
				}
			}
			if len(chunks) > 1 {
				if _, err := r.V2.MarkMigrated(o, sc, baseID, now); err != nil {
					return err
				}
			}
			return nil
		}

		if f, ok := byPath["MEMORY.md"]; ok {
			if body := strings.TrimSpace(string(f.Data)); body != "" {
				if err := seedLegacyArtifact(
					domain.GlobalCardsPrefix+"legacy-memory.md",
					"migrate:MEMORY.md:"+body,
					"Migrated Memory",
					"Migrated long-term memory",
					domain.OriginBackground,
					false,
					nil,
					body,
					pickTime(f.ModTime, now),
				); err != nil {
					return err
				}
			}
		}

		for _, f := range seedFiles {
			if !strings.HasPrefix(f.RelPath, domain.NotesDir+"/") || !strings.HasSuffix(f.RelPath, ".md") {
				continue
			}
			body := strings.TrimSpace(string(f.Data))
			if body == "" {
				continue
			}
			stem := domain.Slugify(strings.TrimSuffix(path.Base(f.RelPath), ".md"))
			seedKey := "migrate:note:" + f.RelPath + ":" + body
			id := domain.CardIDFromSeed(seedKey)
			rel := domain.GlobalCardsPrefix + "legacy-note-" + stem + "-" + strings.TrimPrefix(id, "c-")[:6] + ".md"
			if err := seedLegacyArtifact(
				rel,
				seedKey,
				"Ad-hoc Note: "+stem,
				"Migrated ad-hoc note",
				domain.OriginExplicit,
				false,
				nil,
				body,
				pickTime(f.ModTime, now),
			); err != nil {
				return err
			}
		}

		for _, out := range legacyOutputs {
			body := strings.TrimSpace(out.Summary)
			if body == "" {
				body = strings.TrimSpace(out.RawMemory)
			}
			if body == "" {
				continue
			}
			stem := domain.Slugify(out.ThreadID)
			if out.Slug != "" {
				stem = domain.Slugify(out.Slug)
			}
			seedKey := "migrate:stage1:" + out.ThreadID
			id := domain.CardIDFromSeed(seedKey)
			rel := domain.GlobalCardsPrefix + "legacy-s1-" + stem + "-" + strings.TrimPrefix(id, "c-")[:6] + ".md"
			updated := now
			if out.GeneratedAt > 0 {
				updated = time.Unix(out.GeneratedAt, 0).UTC()
			}
			var sources []domain.CardSource
			if b, ok := branchOf[out.ThreadID]; ok {
				sources = []domain.CardSource{{BranchID: string(b)}}
			}
			if err := seedLegacyArtifact(
				rel,
				seedKey,
				"Migrated Session: "+stem,
				"Migrated session summary",
				domain.OriginBackground,
				false,
				sources,
				body,
				updated,
			); err != nil {
				return err
			}
		}

		if _, hasV2Summary := byPath[domain.GlobalSummaryRelPath]; !hasV2Summary {
			if f, hasOld := byPath[domain.SummaryFile]; hasOld {
				if inline := strings.TrimSpace(string(f.Data)); inline != "" {
					if err := seedLegacyArtifact(
						domain.GlobalCardsPrefix+"legacy-summary.md",
						"migrate:summary:"+inline,
						"Migrated Summary",
						"Migrated memory summary",
						domain.OriginBackground,
						true,
						nil,
						inline,
						pickTime(f.ModTime, now),
					); err != nil {
						return err
					}
				}
			}
		}

		// 3. Migrate legacy sys:garden:* once into memory_garden_state.
		if legacyGS, found, err := r.V2.PopLegacyGardenState(o, sc); err != nil {
			return err
		} else if found {
			curGS, err := r.V2.GetGardenState(o, sc)
			if err != nil {
				return err
			}
			if gardenStateIsZero(curGS) {
				if err := r.V2.SaveGardenState(o, sc, legacyGS); err != nil {
					return err
				}
			}
		}

		if err := r.V2.MarkSeeded(o, sc, insertedAny); err != nil {
			return err
		}
		if insertedAny {
			if _, _, err := reconcileGardenIn(txCtx, tx, r.V2, s.d.Work, o, sc, curSt.ResetEpoch, now, true); err != nil {
				return err
			}
			if s.d.MirrorEnabled && s.d.Work != nil {
				if err := scheduleMirrorTx(txCtx, tx, s.d.Work, o, sc, curSt.ResetEpoch, now); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return capturedEpoch, err
}

func (s *CardService) hasPendingLegacyResetAt(ctx context.Context, sn store.Snapshot, o kernel.OwnerID, curEpoch int64) (bool, error) {
	if s.d.Work == nil {
		return false, nil
	}
	items, err := s.d.Work.LiveAt(ctx, sn, KindReset, string(o))
	if err != nil {
		return false, err
	}
	wantKey := workdomain.DedupeKey(o)
	for _, it := range items {
		if it.Key != wantKey {
			continue
		}
		t, perr := ParseTask(it.Payload)
		if perr != nil || t.Epoch >= curEpoch {
			return true, nil
		}
	}
	return false, nil
}

// splitCardBody splits body losslessly into deterministic UTF-8 chunks each at
// most maxBytes bytes long, preferring newline boundaries without dropping or
// modifying any internal bytes so strings.Join(chunks, "") == body.
func splitCardBody(body string, maxBytes int) []string {
	if maxBytes <= 0 || len(body) <= maxBytes {
		return []string{body}
	}
	var chunks []string
	rem := body
	for len(rem) > maxBytes {
		cut := maxBytes
		for cut > 0 && !utf8.RuneStart(rem[cut]) {
			cut--
		}
		if cut == 0 {
			_, size := utf8.DecodeRuneInString(rem)
			cut = size
		}
		if nl := strings.LastIndexByte(rem[:cut], '\n'); nl >= maxBytes/2 {
			cut = nl + 1
		}
		chunks = append(chunks, rem[:cut])
		rem = rem[cut:]
	}
	if rem != "" {
		chunks = append(chunks, rem)
	}
	return chunks
}

func applyLegacyStats(rec *domain.CardRecord, st domain.CardStats) {
	if !st.CreatedAt.IsZero() {
		rec.CreatedAt = st.CreatedAt.UTC()
	}
	if st.LastUsedAt != nil {
		t := st.LastUsedAt.UTC()
		rec.LastUsedAt = &t
	}
}

func gardenStateIsZero(gs domain.GardenState) bool {
	return gs.LastRunAt == nil &&
		gs.LastDigest == "" &&
		gs.NextDueAt == nil &&
		gs.ActiveRunID == "" &&
		gs.BaselineRunID == "" &&
		!gs.Failed
}
