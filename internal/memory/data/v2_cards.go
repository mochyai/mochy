package data

import (
	"errors"
	"strings"
	"time"
	"unicode"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
)

const cardCols = `doc_id, owner, scope_id, rel_path, section, card_id, title, summary, body,
	raw_markdown, content_hash, pinned, frontpage_hidden, created_at, updated_at, last_used_at`

func scanCardRecord(sc interface{ Scan(...any) error }) (domain.CardRecord, error) {
	var (
		rec   domain.CardRecord
		owner string
	)
	err := sc.Scan(
		&rec.DocID, &owner, &rec.ScopeID, &rec.RelPath, &rec.Section, &rec.CardID,
		&rec.Title, &rec.Summary, &rec.Body, &rec.RawMarkdown, &rec.ContentHash,
		&rec.Pinned, &rec.FrontpageHidden, &rec.CreatedAt, &rec.UpdatedAt, &rec.LastUsedAt,
	)
	if err != nil {
		return domain.CardRecord{}, err
	}
	rec.Owner = kernel.OwnerID(owner)
	rec.CreatedAt = rec.CreatedAt.UTC()
	rec.UpdatedAt = rec.UpdatedAt.UTC()
	if rec.LastUsedAt != nil {
		t := rec.LastUsedAt.UTC()
		rec.LastUsedAt = &t
	}
	return rec, nil
}

// GetCard reads one card by (owner, scope_id, rel_path).
func (s *V2Store) GetCard(o kernel.OwnerID, scopeID, relPath string) (domain.CardRecord, bool, error) {
	sc := domain.NormalizeScopeID(scopeID)
	rec, err := scanCardRecord(s.q().QueryRow(
		`SELECT `+cardCols+` FROM memory_cards WHERE owner = ? AND scope_id = ? AND rel_path = ?`,
		string(o), sc, relPath,
	))
	if errors.Is(err, store.ErrNotFound) {
		return domain.CardRecord{}, false, nil
	}
	return rec, err == nil, wrap("get card", err)
}

// ListCards returns all cards for (owner, scope_id), optionally filtered by
// section, in deterministic rel_path ASC order inside one snapshot query.
func (s *V2Store) ListCards(o kernel.OwnerID, scopeID, section string) ([]domain.CardRecord, error) {
	sc := domain.NormalizeScopeID(scopeID)
	var (
		stmt string
		args []any
	)
	if section != "" {
		stmt = `SELECT ` + cardCols + ` FROM memory_cards WHERE owner = ? AND scope_id = ? AND section = ? ORDER BY rel_path ASC`
		args = []any{string(o), sc, section}
	} else {
		stmt = `SELECT ` + cardCols + ` FROM memory_cards WHERE owner = ? AND scope_id = ? ORDER BY rel_path ASC`
		args = []any{string(o), sc}
	}
	rows, err := s.q().Query(stmt, args...)
	if err != nil {
		return nil, wrap("list cards", err)
	}
	defer rows.Close()
	var out []domain.CardRecord
	for rows.Next() {
		rec, err := scanCardRecord(rows)
		if err != nil {
			return nil, wrap("scan card", err)
		}
		out = append(out, rec)
	}
	return out, wrap("iterate cards", rows.Err())
}

// CountCards returns the total number of cards stored for (owner, scope_id).
func (s *V2Store) CountCards(o kernel.OwnerID, scopeID string) (int, error) {
	return s.CountSectionCards(o, scopeID, "")
}

// CountSectionCards returns the number of cards stored for (owner, scope_id),
// optionally filtered to one section.
func (s *V2Store) CountSectionCards(o kernel.OwnerID, scopeID, section string) (int, error) {
	sc := domain.NormalizeScopeID(scopeID)
	var (
		stmt string
		args []any
	)
	if section != "" {
		stmt = `SELECT COUNT(*) FROM memory_cards WHERE owner = ? AND scope_id = ? AND section = ?`
		args = []any{string(o), sc, section}
	} else {
		stmt = `SELECT COUNT(*) FROM memory_cards WHERE owner = ? AND scope_id = ?`
		args = []any{string(o), sc}
	}
	var n int
	err := s.q().QueryRow(stmt, args...).Scan(&n)
	return n, wrap("count cards", err)
}

// ListCardsPage returns up to limit cards in deterministic rel_path ASC order
// along with the total matching card count from one single snapshot SQL query
// using COUNT(*) OVER() so total and page rows never diverge under PG READ COMMITTED.
func (s *V2Store) ListCardsPage(o kernel.OwnerID, scopeID, section string, limit int) ([]domain.CardRecord, int, error) {
	sc := domain.NormalizeScopeID(scopeID)
	if limit <= 0 {
		total, err := s.CountSectionCards(o, sc, section)
		return nil, total, err
	}
	var (
		stmt string
		args []any
	)
	if section != "" {
		stmt = `SELECT COUNT(*) OVER(), ` + cardCols + ` FROM memory_cards WHERE owner = ? AND scope_id = ? AND section = ? ORDER BY rel_path ASC LIMIT ?`
		args = []any{string(o), sc, section, limit}
	} else {
		stmt = `SELECT COUNT(*) OVER(), ` + cardCols + ` FROM memory_cards WHERE owner = ? AND scope_id = ? ORDER BY rel_path ASC LIMIT ?`
		args = []any{string(o), sc, limit}
	}
	rows, err := s.q().Query(stmt, args...)
	if err != nil {
		return nil, 0, wrap("list cards page", err)
	}
	defer rows.Close()
	var (
		out   []domain.CardRecord
		total int
	)
	for rows.Next() {
		var (
			rec   domain.CardRecord
			owner string
		)
		if err := rows.Scan(
			&total,
			&rec.DocID, &owner, &rec.ScopeID, &rec.RelPath, &rec.Section, &rec.CardID,
			&rec.Title, &rec.Summary, &rec.Body, &rec.RawMarkdown, &rec.ContentHash,
			&rec.Pinned, &rec.FrontpageHidden, &rec.CreatedAt, &rec.UpdatedAt, &rec.LastUsedAt,
		); err != nil {
			return nil, 0, wrap("scan card page", err)
		}
		rec.Owner = kernel.OwnerID(owner)
		rec.CreatedAt = rec.CreatedAt.UTC()
		rec.UpdatedAt = rec.UpdatedAt.UTC()
		if rec.LastUsedAt != nil {
			t := rec.LastUsedAt.UTC()
			rec.LastUsedAt = &t
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, wrap("iterate cards page", err)
	}
	return out, total, nil
}

// ReadMirrorSnapshot reads memory_state.export_rev and all ordered cards in
// one single SQL statement so PostgreSQL READ COMMITTED never observes a stale
// export_rev paired with newer cards (or vice versa).
func (s *V2Store) ReadMirrorSnapshot(o kernel.OwnerID, scopeID string) (domain.MirrorSnapshot, error) {
	sc := domain.NormalizeScopeID(scopeID)
	rows, err := s.q().Query(`WITH st AS (
	SELECT export_rev FROM memory_state WHERE owner = ? AND scope_id = ?
)
SELECT COALESCE((SELECT export_rev FROM st), 0),
	c.doc_id, c.owner, c.scope_id, c.rel_path, c.section, c.card_id,
	c.title, c.summary, c.body, c.raw_markdown, c.content_hash,
	c.pinned, c.frontpage_hidden, c.created_at, c.updated_at, c.last_used_at
FROM (SELECT 1 AS anchor) a
LEFT JOIN memory_cards c ON c.owner = ? AND c.scope_id = ?
ORDER BY c.rel_path ASC`,
		string(o), sc, string(o), sc,
	)
	if err != nil {
		return domain.MirrorSnapshot{}, wrap("read mirror snapshot", err)
	}
	defer rows.Close()
	var (
		exportRev int64
		cards     []domain.CardRecord
	)
	for rows.Next() {
		var (
			docID                           *int64
			owner, cScope, rel, sec, cardID *string
			title, summary, body, raw, hash *string
			pinned, hidden                  *bool
			createdAt, updatedAt, usedAt    *time.Time
		)
		if err := rows.Scan(
			&exportRev,
			&docID, &owner, &cScope, &rel, &sec, &cardID,
			&title, &summary, &body, &raw, &hash,
			&pinned, &hidden, &createdAt, &updatedAt, &usedAt,
		); err != nil {
			return domain.MirrorSnapshot{}, wrap("scan mirror snapshot", err)
		}
		if docID == nil {
			continue
		}
		rec := domain.CardRecord{
			DocID:           *docID,
			Owner:           kernel.OwnerID(*owner),
			ScopeID:         *cScope,
			RelPath:         *rel,
			Section:         *sec,
			CardID:          *cardID,
			Title:           *title,
			Summary:         *summary,
			Body:            *body,
			RawMarkdown:     *raw,
			ContentHash:     *hash,
			Pinned:          *pinned,
			FrontpageHidden: *hidden,
			CreatedAt:       createdAt.UTC(),
			UpdatedAt:       updatedAt.UTC(),
		}
		if usedAt != nil {
			t := usedAt.UTC()
			rec.LastUsedAt = &t
		}
		cards = append(cards, rec)
	}
	if err := rows.Err(); err != nil {
		return domain.MirrorSnapshot{}, wrap("iterate mirror snapshot", err)
	}
	return domain.MirrorSnapshot{ExportRev: exportRev, Cards: cards}, nil
}

// PutCard creates or updates one card under strict CAS (expectedHash == "" is
// create-only; non-empty expectedHash updates only when content_hash matches).
// Always uses INSERT ON CONFLICT DO NOTHING / UPDATE (never INSERT OR REPLACE)
// so doc_id stays stable and SQLite FTS5 triggers stay synchronized.
func (s *V2Store) PutCard(rec domain.CardRecord, expectedHash string) (domain.CardRecord, error) {
	sc := domain.NormalizeScopeID(rec.ScopeID)
	rec.ScopeID = sc
	rec.CreatedAt = rec.CreatedAt.UTC()
	rec.UpdatedAt = rec.UpdatedAt.UTC()
	if expectedHash == "" {
		ok, err := s.affected("create card", `INSERT INTO memory_cards
(owner, scope_id, rel_path, section, card_id, title, summary, body, raw_markdown,
 content_hash, pinned, frontpage_hidden, created_at, updated_at, last_used_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (owner, scope_id, rel_path) DO NOTHING`,
			string(rec.Owner), sc, rec.RelPath, rec.Section, rec.CardID,
			rec.Title, rec.Summary, rec.Body, rec.RawMarkdown,
			rec.ContentHash, rec.Pinned, rec.FrontpageHidden,
			rec.CreatedAt, rec.UpdatedAt, rec.LastUsedAt,
		)
		if err != nil {
			return domain.CardRecord{}, err
		}
		if !ok {
			return domain.CardRecord{}, domain.ErrCardConflict
		}
	} else {
		ok, err := s.affected("update card", `UPDATE memory_cards
SET section = ?, card_id = ?, title = ?, summary = ?, body = ?, raw_markdown = ?,
	content_hash = ?, pinned = ?, frontpage_hidden = ?, updated_at = ?
WHERE owner = ? AND scope_id = ? AND rel_path = ? AND content_hash = ?`,
			rec.Section, rec.CardID, rec.Title, rec.Summary, rec.Body, rec.RawMarkdown,
			rec.ContentHash, rec.Pinned, rec.FrontpageHidden, rec.UpdatedAt,
			string(rec.Owner), sc, rec.RelPath, expectedHash,
		)
		if err != nil {
			return domain.CardRecord{}, err
		}
		if !ok {
			return domain.CardRecord{}, domain.ErrCardConflict
		}
	}
	stored, found, err := s.GetCard(rec.Owner, sc, rec.RelPath)
	if err != nil {
		return domain.CardRecord{}, err
	}
	if !found {
		return domain.CardRecord{}, domain.ErrCardNotFound
	}
	return stored, nil
}

// SeedCardIfAbsent inserts a migrated card if rel_path is absent, returning
// true when inserted.
func (s *V2Store) SeedCardIfAbsent(rec domain.CardRecord) (bool, error) {
	sc := domain.NormalizeScopeID(rec.ScopeID)
	return s.affected("seed card", `INSERT INTO memory_cards
(owner, scope_id, rel_path, section, card_id, title, summary, body, raw_markdown,
 content_hash, pinned, frontpage_hidden, created_at, updated_at, last_used_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (owner, scope_id, rel_path) DO NOTHING`,
		string(rec.Owner), sc, rec.RelPath, rec.Section, rec.CardID,
		rec.Title, rec.Summary, rec.Body, rec.RawMarkdown,
		rec.ContentHash, rec.Pinned, rec.FrontpageHidden,
		rec.CreatedAt.UTC(), rec.UpdatedAt.UTC(), rec.LastUsedAt,
	)
}

// DeleteCard removes a card when rel_path exists and its content_hash matches
// expectedHash. Returns ErrCardNotFound if absent, ErrCardConflict on hash mismatch.
func (s *V2Store) DeleteCard(o kernel.OwnerID, scopeID, relPath, expectedHash string) error {
	if expectedHash == "" {
		return domain.ErrCardConflict
	}
	sc := domain.NormalizeScopeID(scopeID)
	ok, err := s.affected("delete card", `DELETE FROM memory_cards
WHERE owner = ? AND scope_id = ? AND rel_path = ? AND content_hash = ?`,
		string(o), sc, relPath, expectedHash,
	)
	if err != nil {
		return err
	}
	if ok {
		return nil
	}
	_, found, err := s.GetCard(o, sc, relPath)
	if err != nil {
		return err
	}
	if !found {
		return domain.ErrCardNotFound
	}
	return domain.ErrCardConflict
}

// TouchCardUsed monotonically advances last_used_at for the exact card row
// (doc_id + content_hash) only when last_used_at is NULL or older than usedAt,
// avoiding unnecessary updates and never firing FTS5 content triggers.
func (s *V2Store) TouchCardUsed(o kernel.OwnerID, scopeID string, docID int64, contentHash string, usedAt time.Time) error {
	sc := domain.NormalizeScopeID(scopeID)
	_, err := s.q().Exec(`UPDATE memory_cards
SET last_used_at = ?
WHERE owner = ? AND scope_id = ? AND doc_id = ? AND content_hash = ?
  AND (last_used_at IS NULL OR last_used_at < ?)`,
		usedAt.UTC(), string(o), sc, docID, contentHash, usedAt.UTC(),
	)
	return wrap("touch card used", err)
}

const (
	maxSearchTerms   = 8
	defaultSearchCap = 20
	maxSearchCap     = 50
)

// SearchCards performs dual-engine weighted lexical search (SQLite FTS5 BM25
// or PostgreSQL GIN tsvector ts_rank_cd) supplemented by multi-term escaped
// substring matching for CJK, punctuation, and partial-token queries.
func (s *V2Store) SearchCards(o kernel.OwnerID, scopeID, queryText, section string, limit int) ([]domain.SearchHit, error) {
	terms := strings.Fields(strings.TrimSpace(queryText))
	if len(terms) == 0 {
		return nil, nil
	}
	if len(terms) > maxSearchTerms {
		terms = terms[:maxSearchTerms]
	}
	if limit <= 0 {
		limit = defaultSearchCap
	}
	if limit > maxSearchCap {
		limit = maxSearchCap
	}
	sc := domain.NormalizeScopeID(scopeID)

	var (
		hits []domain.SearchHit
		err  error
	)
	// When any term contains technical punctuation (e.g. C++, foo-bar, a:b),
	// FTS tokenizers strip punctuation and would fill limit with loose matches
	// (such as plain "C") before exact substring matching runs. Route
	// punctuation-sensitive queries directly to escaped multi-term LIKE.
	if hasPunctuation(terms) {
		return s.searchLike(o, sc, terms, section, limit)
	}
	if ftsEligible(terms) {
		switch s.engine {
		case store.EngineSQLite:
			hits, err = s.searchSQLiteFTS(o, sc, terms, section, limit)
		case store.EnginePG:
			hits, err = s.searchPGFTS(o, sc, terms, section, limit)
		}
		if err != nil {
			return nil, err
		}
	}
	if len(hits) < limit && (len(hits) == 0 || hasCJKTerm(terms)) {
		likeHits, lerr := s.searchLike(o, sc, terms, section, limit)
		if lerr != nil {
			return nil, lerr
		}
		seen := make(map[string]bool, len(hits))
		for _, h := range hits {
			seen[h.RelPath] = true
		}
		for _, h := range likeHits {
			if len(hits) >= limit {
				break
			}
			if !seen[h.RelPath] {
				seen[h.RelPath] = true
				hits = append(hits, h)
			}
		}
	}
	return hits, nil
}

func ftsEligible(terms []string) bool {
	for _, t := range terms {
		hasWord := false
		for _, r := range t {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				hasWord = true
				break
			}
		}
		if !hasWord {
			return false
		}
	}
	return true
}

func hasPunctuation(terms []string) bool {
	for _, t := range terms {
		for _, r := range t {
			if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
				return true
			}
		}
	}
	return false
}

func hasCJKTerm(terms []string) bool {
	for _, t := range terms {
		for _, r := range t {
			if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) {
				return true
			}
		}
	}
	return false
}

func (s *V2Store) searchSQLiteFTS(o kernel.OwnerID, sc string, terms []string, section string, limit int) ([]domain.SearchHit, error) {
	parts := make([]string, len(terms))
	for i, t := range terms {
		parts[i] = `"` + strings.ReplaceAll(t, `"`, `""`) + `"`
	}
	matchExpr := strings.Join(parts, " ")
	var (
		stmt string
		args []any
	)
	if section != "" {
		stmt = `SELECT c.rel_path, c.section, c.card_id, c.title, c.summary, c.content_hash, c.updated_at, c.pinned
FROM memory_cards_fts f
JOIN memory_cards c ON c.doc_id = f.rowid
WHERE memory_cards_fts MATCH ? AND c.owner = ? AND c.scope_id = ? AND c.section = ?
ORDER BY bm25(memory_cards_fts, 4.0, 2.0, 1.0) ASC, c.updated_at DESC, c.rel_path ASC
LIMIT ?`
		args = []any{matchExpr, string(o), sc, section, limit}
	} else {
		stmt = `SELECT c.rel_path, c.section, c.card_id, c.title, c.summary, c.content_hash, c.updated_at, c.pinned
FROM memory_cards_fts f
JOIN memory_cards c ON c.doc_id = f.rowid
WHERE memory_cards_fts MATCH ? AND c.owner = ? AND c.scope_id = ?
ORDER BY bm25(memory_cards_fts, 4.0, 2.0, 1.0) ASC, c.updated_at DESC, c.rel_path ASC
LIMIT ?`
		args = []any{matchExpr, string(o), sc, limit}
	}
	return s.scanSearchHits("search cards fts", stmt, args...)
}

func (s *V2Store) searchPGFTS(o kernel.OwnerID, sc string, terms []string, section string, limit int) ([]domain.SearchHit, error) {
	const vecExpr = `(setweight(to_tsvector('simple', coalesce(title, '')), 'A') || setweight(to_tsvector('simple', coalesce(summary, '')), 'B') || setweight(to_tsvector('simple', coalesce(body, '')), 'C'))`
	q := strings.Join(terms, " ")
	var (
		stmt string
		args []any
	)
	if section != "" {
		stmt = `SELECT rel_path, section, card_id, title, summary, content_hash, updated_at, pinned
FROM memory_cards
WHERE owner = ? AND scope_id = ? AND section = ? AND ` + vecExpr + ` @@ plainto_tsquery('simple', ?)
ORDER BY ts_rank_cd(` + vecExpr + `, plainto_tsquery('simple', ?)) DESC, updated_at DESC, rel_path ASC
LIMIT ?`
		args = []any{string(o), sc, section, q, q, limit}
	} else {
		stmt = `SELECT rel_path, section, card_id, title, summary, content_hash, updated_at, pinned
FROM memory_cards
WHERE owner = ? AND scope_id = ? AND ` + vecExpr + ` @@ plainto_tsquery('simple', ?)
ORDER BY ts_rank_cd(` + vecExpr + `, plainto_tsquery('simple', ?)) DESC, updated_at DESC, rel_path ASC
LIMIT ?`
		args = []any{string(o), sc, q, q, limit}
	}
	return s.scanSearchHits("search cards pg fts", stmt, args...)
}

func (s *V2Store) searchLike(o kernel.OwnerID, sc string, terms []string, section string, limit int) ([]domain.SearchHit, error) {
	var b strings.Builder
	b.WriteString(`SELECT rel_path, section, card_id, title, summary, content_hash, updated_at, pinned FROM memory_cards WHERE owner = ? AND scope_id = ?`)
	args := []any{string(o), sc}
	if section != "" {
		b.WriteString(` AND section = ?`)
		args = append(args, section)
	}
	for _, t := range terms {
		b.WriteString(` AND LOWER(title || ' ' || summary || ' ' || body) LIKE ? ESCAPE '\'`)
		args = append(args, "%"+escapeLike(strings.ToLower(t))+"%")
	}
	b.WriteString(` ORDER BY pinned DESC, updated_at DESC, rel_path ASC LIMIT ?`)
	args = append(args, limit)
	return s.scanSearchHits("search cards like", b.String(), args...)
}

func (s *V2Store) scanSearchHits(what, stmt string, args ...any) ([]domain.SearchHit, error) {
	rows, err := s.q().Query(stmt, args...)
	if err != nil {
		return nil, wrap(what, err)
	}
	defer rows.Close()
	var out []domain.SearchHit
	for rows.Next() {
		var h domain.SearchHit
		if err := rows.Scan(&h.RelPath, &h.Section, &h.CardID, &h.Title, &h.Summary, &h.ContentHash, &h.UpdatedAt, &h.Pinned); err != nil {
			return nil, wrap(what+" scan", err)
		}
		h.UpdatedAt = h.UpdatedAt.UTC()
		out = append(out, h)
	}
	return out, wrap(what, rows.Err())
}

func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}
