package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
)

// Canonical tool names for the database-backed memory tool group.
const (
	ToolMemoryList   = "MemoryList"
	ToolMemorySearch = "MemorySearch"
	ToolMemoryRead   = "MemoryRead"
	ToolMemoryWrite  = "MemoryWrite"
	ToolMemoryDelete = "MemoryDelete"

	DefaultListLimit   = 100
	MaxListLimit       = 200
	DefaultSearchLimit = 20
	MaxSearchLimit     = 50
)

var (
	// ErrInvalidRelPath is a path that does not name a global or section card.
	ErrInvalidRelPath = domain.ErrInvalidRelPath
	// ErrInvalidCard is card markdown that fails frontmatter or size checks.
	ErrInvalidCard = domain.ErrInvalidCard
	// ErrEditMismatch is an old_string edit that matched zero or multiple times.
	ErrEditMismatch = errors.New("memory: old_string edit mismatch")
)

// CardServiceDeps are the Stage-1 dependencies of CardService. It holds only
// storage, work enqueueing, and optional read-only seeding — zero run or model
// dependencies — so host/wire constructs it before building tools.
type CardServiceDeps struct {
	DB            store.DB
	Bind          Binder
	BindRead      ReadBinder
	Work          *workapp.Queue
	Seed          SeedSource
	MirrorEnabled bool
	Clock         kernel.Clock
	Log           *slog.Logger
}

// CardService owns authoritative database card CRUD, lexical search, lazy
// one-time upgrade seeding, derived section summaries, and inline Garden
// reconciliation.
type CardService struct {
	d  CardServiceDeps
	tx txRepos
}

// NewCardService constructs CardService.
func NewCardService(d CardServiceDeps) *CardService {
	if d.Log == nil {
		d.Log = slog.Default()
	}
	return &CardService{d: d, tx: txRepos{d.DB, d.Bind}}
}

// MirrorEnabled reports whether async desktop mirror enqueueing is configured.
func (s *CardService) MirrorEnabled() bool { return s != nil && s.d.MirrorEnabled }

// ListItem is one compact entry returned by MemoryList.
type ListItem struct {
	RelPath     string    `json:"rel_path"`
	Section     string    `json:"section"`
	Title       string    `json:"title"`
	Summary     string    `json:"summary"`
	ContentHash string    `json:"content_hash"`
	Pinned      bool      `json:"pinned,omitempty"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// ListResult is the bounded result of MemoryList.
type ListResult struct {
	Cards     []ListItem `json:"cards"`
	Total     int        `json:"total"`
	Truncated bool       `json:"truncated,omitempty"`
}

// WriteCardReq is one MemoryWrite mutation request.
type WriteCardReq struct {
	Owner         kernel.OwnerID
	RunID         kernel.RunID
	Hidden        bool
	RelPath       string
	Content       string
	OldString     string
	NewString     string
	ExpectedHash  string
	ExpectedEpoch *int64
}

// WriteCardResult is the committed card and any soft-budget health warning.
type WriteCardResult struct {
	Card    domain.CardRecord
	Warning string
}

// DeleteCardReq is one MemoryDelete mutation request.
type DeleteCardReq struct {
	Owner         kernel.OwnerID
	RunID         kernel.RunID
	Hidden        bool
	RelPath       string
	ExpectedHash  string
	ExpectedEpoch *int64
}

// DerivedSnapshot is a consistent read-only summary view computed from one
// ordered ListCards query.
type DerivedSnapshot struct {
	GlobalSummary string
	Sections      []domain.SectionInfo
	CardCount     int
}

func validSectionFilter(section string) bool {
	if section == "" || section == domain.GlobalSectionID {
		return true
	}
	return domain.SectionOfRelPath(domain.SectionsPrefix+section+"/"+domain.CardsSubdir+"/x.md") == section
}

// List returns a bounded compact index of cards in o's default scope,
// optionally filtered by section ("_global" or a section name).
func (s *CardService) List(ctx context.Context, o kernel.OwnerID, section string, limit int) (ListResult, error) {
	if !validSectionFilter(section) {
		return ListResult{}, fmt.Errorf("%w: invalid section %q", ErrInvalidRelPath, section)
	}
	if limit <= 0 {
		limit = DefaultListLimit
	}
	if limit > MaxListLimit {
		limit = MaxListLimit
	}
	const sc = domain.DefaultScopeID
	if err := s.EnsureSeeded(ctx, o, sc); err != nil {
		return ListResult{}, err
	}
	var res ListResult
	err := s.readView(ctx, func(v2 V2ReadRepo) error {
		res = ListResult{}
		on, err := v2.SettingsEnabled(ctx, o)
		if err != nil {
			return err
		}
		if !on {
			return ErrOff
		}
		cards, total, err := v2.ListCardsPage(o, sc, section, limit)
		if err != nil {
			return err
		}
		res.Total = total
		res.Truncated = total > len(cards)
		res.Cards = make([]ListItem, len(cards))
		for i, c := range cards {
			res.Cards[i] = ListItem{
				RelPath:     c.RelPath,
				Section:     c.Section,
				Title:       c.Title,
				Summary:     c.Summary,
				ContentHash: c.ContentHash,
				Pinned:      c.Pinned,
				UpdatedAt:   c.UpdatedAt,
			}
		}
		return nil
	})
	return res, err
}

// Search performs dual-engine lexical + substring search over o's cards.
func (s *CardService) Search(ctx context.Context, o kernel.OwnerID, query, section string, limit int) ([]domain.SearchHit, error) {
	if !validSectionFilter(section) {
		return nil, fmt.Errorf("%w: invalid section %q", ErrInvalidRelPath, section)
	}
	if limit <= 0 {
		limit = DefaultSearchLimit
	}
	if limit > MaxSearchLimit {
		limit = MaxSearchLimit
	}
	const sc = domain.DefaultScopeID
	if err := s.EnsureSeeded(ctx, o, sc); err != nil {
		return nil, err
	}
	var hits []domain.SearchHit
	err := s.readView(ctx, func(v2 V2ReadRepo) error {
		hits = nil
		on, err := v2.SettingsEnabled(ctx, o)
		if err != nil {
			return err
		}
		if !on {
			return ErrOff
		}
		hits, err = v2.SearchCards(o, sc, query, section, limit)
		return err
	})
	return hits, err
}

// Read returns one card by relative path and, for non-hidden foreground runs,
// performs a best-effort conditional last_used_at update on (doc_id,
// content_hash) without triggering FTS5 rewrites.
func (s *CardService) Read(ctx context.Context, o kernel.OwnerID, relPath string, hidden bool) (domain.CardRecord, error) {
	if !domain.IsCardRelPath(relPath) {
		return domain.CardRecord{}, fmt.Errorf("%w: %q", ErrInvalidRelPath, relPath)
	}
	const sc = domain.DefaultScopeID
	if err := s.EnsureSeeded(ctx, o, sc); err != nil {
		return domain.CardRecord{}, err
	}
	var (
		rec   domain.CardRecord
		found bool
	)
	if err := s.readView(ctx, func(v2 V2ReadRepo) error {
		rec, found = domain.CardRecord{}, false
		on, err := v2.SettingsEnabled(ctx, o)
		if err != nil {
			return err
		}
		if !on {
			return ErrOff
		}
		rec, found, err = v2.GetCard(o, sc, relPath)
		return err
	}); err != nil {
		return domain.CardRecord{}, err
	}
	if !found {
		return domain.CardRecord{}, domain.ErrCardNotFound
	}
	if !hidden && s.d.DB != nil && s.d.Bind != nil {
		now := s.d.Clock.Now().UTC()
		if err := s.tx.do(ctx, func(r Repos) error {
			return r.V2.TouchCardUsed(o, sc, rec.DocID, rec.ContentHash, now)
		}); err != nil {
			s.d.Log.WarnContext(ctx, "memory: touch card last_used_at", "owner", o, "rel_path", relPath, "err", err)
		}
	}
	return rec, nil
}

// Write creates, replaces, or edits one memory card under strict CAS and
// LockScope serialization.
func (s *CardService) Write(ctx context.Context, req WriteCardReq) (WriteCardResult, error) {
	if !domain.IsCardRelPath(req.RelPath) {
		return WriteCardResult{}, fmt.Errorf("%w: %q", ErrInvalidRelPath, req.RelPath)
	}
	hasContent := req.Content != ""
	hasEdit := req.OldString != ""
	if hasContent == hasEdit {
		return WriteCardResult{}, fmt.Errorf("%w: specify either content or old_string/new_string (mutually exclusive)", ErrInvalidCard)
	}
	if hasEdit && req.ExpectedHash == "" {
		return WriteCardResult{}, fmt.Errorf("%w: expected_hash from MemoryRead is required when editing a card", domain.ErrCardConflict)
	}
	const sc = domain.DefaultScopeID
	epochBefore, err := s.ensureSeededEpoch(ctx, req.Owner, sc)
	if err != nil {
		return WriteCardResult{}, err
	}
	var out WriteCardResult
	err = s.d.DB.InTx(ctx, func(txCtx context.Context, tx store.Tx) error {
		out = WriteCardResult{}
		r := s.d.Bind(tx)
		if err := r.V2.LockScope(req.Owner, sc); err != nil {
			return err
		}
		on, err := r.V2.SettingsEnabled(txCtx, req.Owner)
		if err != nil {
			return err
		}
		if !on {
			return ErrOff
		}
		st, _, err := r.V2.GetState(req.Owner, sc)
		if err != nil {
			return err
		}
		if st.ResetEpoch != epochBefore {
			return fmt.Errorf("%w: memory was reset during write", domain.ErrCardConflict)
		}
		if req.ExpectedEpoch != nil && st.ResetEpoch != *req.ExpectedEpoch {
			return fmt.Errorf("%w: memory reset epoch mismatch", domain.ErrCardConflict)
		}
		if req.Hidden && !holdsSlot(st, req.RunID) {
			return fmt.Errorf("%w: maintenance run does not hold active slot", domain.ErrCardConflict)
		}

		var raw string
		if hasEdit {
			cur, found, err := r.V2.GetCard(req.Owner, sc, req.RelPath)
			if err != nil {
				return err
			}
			if !found {
				return domain.ErrCardNotFound
			}
			if cur.ContentHash != req.ExpectedHash {
				return domain.ErrCardConflict
			}
			oldNorm := normalizeNewlines(req.OldString)
			newNorm := normalizeNewlines(req.NewString)
			idx := strings.Index(cur.RawMarkdown, oldNorm)
			if idx < 0 {
				return fmt.Errorf("%w: old_string not found in %s", ErrEditMismatch, req.RelPath)
			}
			if strings.Contains(cur.RawMarkdown[idx+1:], oldNorm) {
				return fmt.Errorf("%w: old_string matched multiple times in %s; provide more surrounding context", ErrEditMismatch, req.RelPath)
			}
			raw = cur.RawMarkdown[:idx] + newNorm + cur.RawMarkdown[idx+len(oldNorm):]
		} else {
			raw = normalizeNewlines(req.Content)
		}

		if len(raw) > domain.MaxCardBytes {
			return fmt.Errorf("%w: size %d exceeds %d bytes", ErrInvalidCard, len(raw), domain.MaxCardBytes)
		}
		card, err := domain.ParseCard([]byte(raw))
		if err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidCard, err)
		}
		now := s.d.Clock.Now().UTC()
		rec := buildCardRecord(req.Owner, sc, req.RelPath, raw, card, now, now)
		saved, err := r.V2.PutCard(rec, req.ExpectedHash)
		if err != nil {
			return err
		}
		if _, _, err := r.V2.BumpRevisions(req.Owner, sc); err != nil {
			return err
		}
		out.Card = saved
		if len(raw) > domain.CardWarnBytes {
			out.Warning = fmt.Sprintf("card size (%d bytes) exceeds soft budget (%d bytes); consider splitting or trimming", len(raw), domain.CardWarnBytes)
		}
		if !req.Hidden {
			// Check soft health triggers inline so foreground oversized/overflow
			// writes schedule Gardener without waiting for background Librarian.
			if len(raw) > domain.CardWarnBytes {
				if _, _, err := reconcileGardenIn(txCtx, tx, r.V2, s.d.Work, req.Owner, sc, st.ResetEpoch, now, true); err != nil {
					return err
				}
			} else {
				n, err := r.V2.CountSectionCards(req.Owner, sc, saved.Section)
				if err != nil {
					return err
				}
				if n > domain.SectionCardSoftCap {
					if _, _, err := reconcileGardenIn(txCtx, tx, r.V2, s.d.Work, req.Owner, sc, st.ResetEpoch, now, true); err != nil {
						return err
					}
				}
			}
		}
		if s.d.MirrorEnabled && s.d.Work != nil {
			if err := scheduleMirrorTx(txCtx, tx, s.d.Work, req.Owner, sc, st.ResetEpoch, now); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

// Delete removes one memory card under strict CAS (expected_hash required) and
// LockScope serialization.
func (s *CardService) Delete(ctx context.Context, req DeleteCardReq) error {
	if !domain.IsCardRelPath(req.RelPath) {
		return fmt.Errorf("%w: %q", ErrInvalidRelPath, req.RelPath)
	}
	if req.ExpectedHash == "" {
		return fmt.Errorf("%w: expected_hash from MemoryRead is required to delete a card", domain.ErrCardConflict)
	}
	const sc = domain.DefaultScopeID
	epochBefore, err := s.ensureSeededEpoch(ctx, req.Owner, sc)
	if err != nil {
		return err
	}
	return s.d.DB.InTx(ctx, func(txCtx context.Context, tx store.Tx) error {
		r := s.d.Bind(tx)
		if err := r.V2.LockScope(req.Owner, sc); err != nil {
			return err
		}
		on, err := r.V2.SettingsEnabled(txCtx, req.Owner)
		if err != nil {
			return err
		}
		if !on {
			return ErrOff
		}
		st, _, err := r.V2.GetState(req.Owner, sc)
		if err != nil {
			return err
		}
		if st.ResetEpoch != epochBefore {
			return fmt.Errorf("%w: memory was reset during delete", domain.ErrCardConflict)
		}
		if req.ExpectedEpoch != nil && st.ResetEpoch != *req.ExpectedEpoch {
			return fmt.Errorf("%w: memory reset epoch mismatch", domain.ErrCardConflict)
		}
		if req.Hidden && !holdsSlot(st, req.RunID) {
			return fmt.Errorf("%w: maintenance run does not hold active slot", domain.ErrCardConflict)
		}
		if err := r.V2.DeleteCard(req.Owner, sc, req.RelPath, req.ExpectedHash); err != nil {
			return err
		}
		if _, _, err := r.V2.BumpRevisions(req.Owner, sc); err != nil {
			return err
		}
		if s.d.MirrorEnabled && s.d.Work != nil {
			now := s.d.Clock.Now().UTC()
			if err := scheduleMirrorTx(txCtx, tx, s.d.Work, req.Owner, sc, st.ResetEpoch, now); err != nil {
				return err
			}
		}
		return nil
	})
}

// DeriveSnapshot computes global summary, section list/summaries, and card
// count from a single read-only ordered ListCards query.
func (s *CardService) DeriveSnapshot(ctx context.Context, o kernel.OwnerID, scopeID string) (DerivedSnapshot, error) {
	sc := domain.NormalizeScopeID(scopeID)
	if err := s.EnsureSeeded(ctx, o, sc); err != nil {
		return DerivedSnapshot{}, err
	}
	var out DerivedSnapshot
	err := s.readView(ctx, func(v2 V2ReadRepo) error {
		out = DerivedSnapshot{}
		cards, err := v2.ListCards(o, sc, "")
		if err != nil {
			return err
		}
		now := s.d.Clock.Now().UTC()
		globalSummary, sections, _, _ := deriveFromCards(cards, now)
		out = DerivedSnapshot{
			GlobalSummary: globalSummary,
			Sections:      sections,
			CardCount:     len(cards),
		}
		return nil
	})
	return out, err
}

// Sections lists every non-global memory section with its derived summary.
func (s *CardService) Sections(ctx context.Context, o kernel.OwnerID) ([]domain.SectionInfo, error) {
	snap, err := s.DeriveSnapshot(ctx, o, domain.DefaultScopeID)
	if err != nil {
		return nil, err
	}
	return snap.Sections, nil
}

// Readiness reports whether the owner has a valid global summary and at least
// minimum cards.
func (s *CardService) Readiness(ctx context.Context, o kernel.OwnerID, minimum int) (domain.Readiness, error) {
	snap, err := s.DeriveSnapshot(ctx, o, domain.DefaultScopeID)
	if err != nil {
		return domain.Readiness{}, err
	}
	valid := domain.ValidV2Summary(snap.GlobalSummary)
	return domain.Readiness{
		Ready:          valid && snap.CardCount >= minimum,
		MaxThreadCount: snap.CardCount,
		ValidSummary:   valid,
	}, nil
}

func (s *CardService) readView(ctx context.Context, fn func(V2ReadRepo) error) error {
	if s.d.BindRead != nil {
		return s.d.DB.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
			return fn(s.d.BindRead(sn))
		})
	}
	return s.tx.do(ctx, func(r Repos) error {
		return fn(r.V2)
	})
}

func deriveFromCards(cards []domain.CardRecord, now time.Time) (globalSummary string, sections []domain.SectionInfo, obs []domain.GardenCardObservation, digest string) {
	if len(cards) == 0 {
		return "", nil, nil, ""
	}
	digestEntries := make([]domain.CardDigestEntry, 0, len(cards))
	obs = make([]domain.GardenCardObservation, 0, len(cards))
	bySection := map[string][]domain.CardEntry{}
	stats := make(map[string]domain.CardStats, len(cards))
	for _, rec := range cards {
		digestEntries = append(digestEntries, domain.CardDigestEntry{
			RelPath: rec.RelPath,
			Token:   rec.ContentHash,
		})
		o := domain.GardenCardObservation{
			RelPath: rec.RelPath,
			Section: rec.Section,
			Bytes:   len(rec.RawMarkdown),
			Tokens:  domain.EstimateTokens(rec.RawMarkdown),
			ModTime: rec.UpdatedAt,
		}
		c, err := domain.ParseCard([]byte(rec.RawMarkdown))
		if err != nil {
			o.ParseErr = err.Error()
		} else {
			o.Card = c
			bySection[rec.Section] = append(bySection[rec.Section], domain.CardEntry{
				RelPath: rec.RelPath,
				Card:    c,
				ModTime: rec.UpdatedAt,
			})
			stats[rec.RelPath] = domain.CardStats{
				Owner:      rec.Owner,
				ScopeID:    rec.ScopeID,
				RelPath:    rec.RelPath,
				LastUsedAt: rec.LastUsedAt,
				CreatedAt:  rec.CreatedAt,
			}
		}
		obs = append(obs, o)
	}
	digest = domain.ComputeCardDigest(digestEntries)
	if gEntries := bySection[domain.GlobalSectionID]; len(gEntries) > 0 {
		sel := domain.SelectActiveCards(gEntries, stats, now, len(gEntries))
		globalSummary = strings.TrimSpace(domain.RenderSummary(sel, domain.SummaryMaxTokens, domain.SummaryMaxLines))
	}
	for _, sec := range slices.Sorted(maps.Keys(bySection)) {
		if sec == domain.GlobalSectionID {
			continue
		}
		entries := bySection[sec]
		sel := domain.SelectActiveCards(entries, stats, now, len(entries))
		rendered := strings.TrimSpace(domain.RenderSummary(sel, domain.SummaryMaxTokens, domain.SummaryMaxLines))
		sections = append(sections, domain.SectionInfo{
			Name:        sec,
			Summary:     rendered,
			Description: domain.SectionDescription(rendered, ""),
		})
	}
	return globalSummary, sections, obs, digest
}

func buildCardRecord(o kernel.OwnerID, scopeID, relPath, raw string, c domain.Card, modTime, now time.Time) domain.CardRecord {
	ts := pickTime(modTime, now)
	return domain.CardRecord{
		Owner:           o,
		ScopeID:         scopeID,
		RelPath:         relPath,
		Section:         domain.SectionOfRelPath(relPath),
		CardID:          c.ID,
		Title:           c.Title,
		Summary:         c.Summary,
		Body:            c.Body,
		RawMarkdown:     raw,
		ContentHash:     domain.CardContentHash([]byte(raw)),
		Pinned:          c.Pinned,
		FrontpageHidden: c.FrontpageHidden,
		CreatedAt:       ts,
		UpdatedAt:       ts,
	}
}

func normalizeNewlines(s string) string {
	return strings.ReplaceAll(s, "\r\n", "\n")
}

func pickTime(t, fallback time.Time) time.Time {
	if !t.IsZero() {
		return t.UTC()
	}
	return fallback.UTC()
}
