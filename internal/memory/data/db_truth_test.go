package data_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/app"
	memorydata "github.com/mochyai/mochy/internal/memory/data"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/sqlite"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdata "github.com/mochyai/mochy/internal/work/data"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

func migrationsUpTo0007(t *testing.T, migs store.Migrations) store.Migrations {
	t.Helper()
	filter := func(src fs.FS) fs.FS {
		out := fstest.MapFS{}
		entries, err := fs.ReadDir(src, ".")
		must(t, "readdir migrations", err)
		for _, e := range entries {
			if e.Name() >= "0008_" {
				continue
			}
			raw, err := fs.ReadFile(src, e.Name())
			must(t, "read "+e.Name(), err)
			out[e.Name()] = &fstest.MapFile{Data: raw}
		}
		return out
	}
	return store.Migrations{
		Component: migs.Component,
		PG:        filter(migs.PG),
		SQLite:    filter(migs.SQLite),
	}
}

// SQLite real VACUUM outside any transaction + close/reopen preserves doc_id
// and FTS5 integrity (with rank=1 integrity-check and direct FTS5 MATCH),
// TouchCardUsed causes exactly 1 total_changes() row update (zero FTS5
// shadow-table rewrites), and AUTOINCREMENT guarantees deleting the max doc_id
// and recreating an identical card never reuses doc_id.
func TestSQLiteVacuumFTSIntegrityAndTouchZeroFTSRewrite(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	db, err := sqlite.Open(t.Context(), "sqlite:"+dir, migrations())
	must(t, "open sqlite", err)

	f := newFx(t, db)
	f.enable(true)

	rec1 := f.putCard(domain.GlobalCardsPrefix+"alpha.md", domain.Card{
		ID: "c-alpha", Title: "Alpha Architecture", Summary: "SQLite vacuum safety", Origin: domain.OriginBackground, UpdatedAt: start, Body: "Content survives vacuum.",
	})
	rec2 := f.putCard(domain.GlobalCardsPrefix+"beta.md", domain.Card{
		ID: "c-beta", Title: "Beta Notes", Summary: "Second card", Origin: domain.OriginBackground, UpdatedAt: start, Body: "Secondary content.",
	})
	// Delete rec1 to create a doc_id gap before VACUUM.
	f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
		return r.V2.DeleteCard(f.owner, domain.DefaultScopeID, rec1.RelPath, rec1.ContentHash)
	})
	must(t, "close sqlite before vacuum", db.Close())

	// Execute REAL VACUUM outside any transaction directly on store.db, then
	// verify FTS5 integrity-check with rank=1 and direct MATCH.
	rawDB, err := sql.Open("sqlite", filepath.Join(dir, "store.db"))
	must(t, "open raw sqlite", err)
	if _, err := rawDB.ExecContext(t.Context(), `VACUUM`); err != nil {
		_ = rawDB.Close()
		t.Fatalf("VACUUM failed: %v", err)
	}
	if _, err := rawDB.ExecContext(t.Context(), `INSERT INTO memory_cards_fts(memory_cards_fts, rank) VALUES ('integrity-check', 1)`); err != nil {
		_ = rawDB.Close()
		t.Fatalf("fts5 integrity-check failed after VACUUM: %v", err)
	}
	var matchedDocID int64
	if err := rawDB.QueryRowContext(t.Context(), `SELECT rowid FROM memory_cards_fts WHERE memory_cards_fts MATCH '"Beta"'`).Scan(&matchedDocID); err != nil {
		_ = rawDB.Close()
		t.Fatalf("direct FTS5 MATCH after VACUUM failed: %v", err)
	}
	if matchedDocID != rec2.DocID {
		_ = rawDB.Close()
		t.Fatalf("FTS5 rowid after VACUUM = %d, want %d", matchedDocID, rec2.DocID)
	}
	must(t, "close raw sqlite", rawDB.Close())

	// Reopen via sqlite.Open and verify doc_id stability + zero FTS5 writes on TouchCardUsed.
	db2, err := sqlite.Open(t.Context(), "sqlite:"+dir, migrations())
	must(t, "reopen sqlite", err)
	defer func() { _ = db2.Close() }()
	f2 := newFx(t, db2)
	f2.owner = f.owner

	got2, ok := f2.getCard(rec2.RelPath)
	if !ok || got2.DocID != rec2.DocID {
		t.Fatalf("doc_id after VACUUM + reopen = %d, want %d", got2.DocID, rec2.DocID)
	}

	// Prove via SQLite total_changes() that TouchCardUsed updates ONLY the 1
	// memory_cards row (0 FTS5 shadow-table writes), whereas updating title
	// increments total_changes() by >1 (memory_cards + FTS5 shadow tables).
	usedAt := start.Add(10 * time.Minute)
	var touchDelta, titleDelta int64
	f2.inTx(func(_ context.Context, tx store.Tx, r app.Repos) error {
		q := query.Of(tx)
		var before, after int64
		if err := q.QueryRow(`SELECT total_changes()`).Scan(&before); err != nil {
			return err
		}
		if err := r.V2.TouchCardUsed(f.owner, domain.DefaultScopeID, rec2.DocID, rec2.ContentHash, usedAt); err != nil {
			return err
		}
		if err := q.QueryRow(`SELECT total_changes()`).Scan(&after); err != nil {
			return err
		}
		touchDelta = after - before
		return nil
	})
	if touchDelta != 1 {
		t.Fatalf("TouchCardUsed total_changes() delta = %d, want 1 (zero FTS5 shadow writes)", touchDelta)
	}
	got2, _ = f2.getCard(rec2.RelPath)
	if got2.LastUsedAt == nil || !got2.LastUsedAt.Equal(usedAt) {
		t.Fatalf("last_used_at = %v, want %v", got2.LastUsedAt, usedAt)
	}

	f2.inTx(func(_ context.Context, tx store.Tx, r app.Repos) error {
		q := query.Of(tx)
		var before, after int64
		if err := q.QueryRow(`SELECT total_changes()`).Scan(&before); err != nil {
			return err
		}
		renamed := got2
		renamed.Title = "Gamma Renamed"
		renamed.ContentHash = domain.CardContentHash([]byte("renamed"))
		if _, err := r.V2.PutCard(renamed, got2.ContentHash); err != nil {
			return err
		}
		if err := q.QueryRow(`SELECT total_changes()`).Scan(&after); err != nil {
			return err
		}
		titleDelta = after - before
		return nil
	})
	if titleDelta <= 1 {
		t.Fatalf("title update total_changes() delta = %d, want >1 (FTS5 trigger synced)", titleDelta)
	}
	f2.inTx(func(_ context.Context, tx store.Tx, _ app.Repos) error {
		q := query.Of(tx)
		var oldCount int
		if err := q.QueryRow(`SELECT COUNT(*) FROM memory_cards_fts WHERE memory_cards_fts MATCH '"Beta"'`).Scan(&oldCount); err != nil {
			return err
		}
		if oldCount != 0 {
			t.Fatalf("old FTS5 term still matched %d rows after rename", oldCount)
		}
		var newRowID int64
		if err := q.QueryRow(`SELECT rowid FROM memory_cards_fts WHERE memory_cards_fts MATCH '"Renamed"'`).Scan(&newRowID); err != nil {
			return err
		}
		if newRowID != rec2.DocID {
			t.Fatalf("new FTS5 rowid = %d, want %d", newRowID, rec2.DocID)
		}
		_, err := q.Exec(`INSERT INTO memory_cards_fts(memory_cards_fts, rank) VALUES ('integrity-check', 1)`)
		return err
	})
	hits, err := f2.cards.Search(f2.ctx(), f.owner, "Renamed", "", 10)
	must(t, "search renamed", err)
	if len(hits) != 1 || hits[0].RelPath != rec2.RelPath {
		t.Fatalf("search hits after rename = %+v, want [%s]", hits, rec2.RelPath)
	}
}

// Deleting the highest doc_id card and recreating an identical card NEVER
// reuses doc_id on either SQLite (AUTOINCREMENT) or PostgreSQL (IDENTITY), so
// a stale TouchCardUsed carrying the old (doc_id, content_hash) never touches
// the recreated card.
func TestDeleteMaxDocIDRecreateSameContentTouchIsIgnored(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		f.enable(true)

		rel := domain.GlobalCardsPrefix + "recreate.md"
		card := domain.Card{
			ID: "c-recreate", Title: "Recreate", Summary: "Exact same content", Origin: domain.OriginExplicit, UpdatedAt: start, Body: "Identical body.",
		}
		first := f.putCard(rel, card)
		must(t, "delete max doc_id", f.cards.Delete(f.ctx(), app.DeleteCardReq{
			Owner: f.owner, RelPath: rel, ExpectedHash: first.ContentHash,
		}))
		second := f.putCard(rel, card)
		if second.ContentHash != first.ContentHash {
			t.Fatalf("expected identical content_hash: %s vs %s", first.ContentHash, second.ContentHash)
		}
		if second.DocID <= first.DocID {
			t.Fatalf("doc_id reused after deleting max row: first=%d second=%d", first.DocID, second.DocID)
		}

		// Stale TouchCardUsed with old doc_id + identical content_hash must be a no-op.
		f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			return r.V2.TouchCardUsed(f.owner, domain.DefaultScopeID, first.DocID, first.ContentHash, start.Add(time.Hour))
		})
		after, ok := f.getCard(rel)
		if !ok || after.LastUsedAt != nil {
			t.Fatalf("stale TouchCardUsed mutated recreated card: last_used_at=%v", after.LastUsedAt)
		}
	})
}

// Dual-engine lexical + fallback substring search across SQLite FTS5 and
// PostgreSQL GIN tsvector: weighted ranking (title > summary > body), CJK
// substrings, punctuation-sensitive queries (C++ never matched by plain C even
// at limit=1), escaped SQL wildcards (%, _, \), strict 8-term cap, empty query,
// and section filtering.
func TestDualEngineLexicalSearch(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		f.enable(true)

		f.putCard(domain.GlobalCardsPrefix+"body-hit.md", domain.Card{
			ID: "c-1", Title: "Misc Notes", Summary: "General items", Origin: domain.OriginBackground, UpdatedAt: start,
			Body: "We standardize on kubernetes deployments.",
		})
		f.putCard(domain.GlobalCardsPrefix+"summary-hit.md", domain.Card{
			ID: "c-2", Title: "Infra", Summary: "Kubernetes cluster topology", Origin: domain.OriginBackground, UpdatedAt: start,
			Body: "Cluster nodes live in us-west.",
		})
		f.putCard(domain.GlobalCardsPrefix+"title-hit.md", domain.Card{
			ID: "c-3", Title: "Kubernetes Policy", Summary: "Cluster rules", Origin: domain.OriginBackground, UpdatedAt: start,
			Body: "Rollouts are blue-green alpha beta gamma delta epsilon zeta eta.",
		})
		// Plain "C" decoy card to verify "C++" never matches plain "C" even when limit=1.
		f.putCard(domain.GlobalCardsPrefix+"plain-c-decoy.md", domain.Card{
			ID: "c-plain", Title: "C Language Guide", Summary: "C pointers and C structs", Origin: domain.OriginExplicit, UpdatedAt: start.Add(time.Hour),
			Body: "Plain C systems programming without plus signs.",
		})
		f.putCard("sections/work/cards/cjk.md", domain.Card{
			ID: "c-4", Title: "数据库偏好", Summary: "主库使用 SQLite 与 PostgreSQL", Origin: domain.OriginExplicit, UpdatedAt: start,
			Body: "团队代码习惯缩进用制表符，并维护 C++ 扩展库。",
		})
		f.putCard("sections/work/cards/wildcards.md", domain.Card{
			ID: "c-5", Title: "Escaping 100% Rule", Summary: "Use foo_bar and a\\b literals", Origin: domain.OriginExplicit, UpdatedAt: start,
			Body: "Literal percent 100% underscore foo_bar backslash a\\b.",
		})
		f.putCard("sections/work/cards/decoy.md", domain.Card{
			ID: "c-6", Title: "Escaping 1000 Rule", Summary: "Use fooXbar and aXb literals", Origin: domain.OriginExplicit, UpdatedAt: start,
			Body: "Decoy 1000 fooXbar aXb.",
		})

		// 1. Weighted ranking: title > summary > body.
		hits, err := f.cards.Search(f.ctx(), f.owner, "kubernetes", domain.GlobalSectionID, 10)
		must(t, "weighted search", err)
		if len(hits) != 3 ||
			hits[0].RelPath != domain.GlobalCardsPrefix+"title-hit.md" ||
			hits[1].RelPath != domain.GlobalCardsPrefix+"summary-hit.md" ||
			hits[2].RelPath != domain.GlobalCardsPrefix+"body-hit.md" {
			t.Fatalf("weighted ranking = %+v, want [title-hit, summary-hit, body-hit]", hits)
		}

		// 2. CJK multi-term substring search + section filter.
		cjkHits, err := f.cards.Search(f.ctx(), f.owner, "数据库 制表符", "work", 10)
		must(t, "cjk search", err)
		if len(cjkHits) != 1 || cjkHits[0].RelPath != "sections/work/cards/cjk.md" {
			t.Fatalf("CJK search = %+v, want [sections/work/cards/cjk.md]", cjkHits)
		}
		if miss, err := f.cards.Search(f.ctx(), f.owner, "数据库", domain.GlobalSectionID, 10); err != nil || len(miss) != 0 {
			t.Fatalf("wrong section filter = (%+v, %v), want empty", miss, err)
		}

		// 3. Punctuation-sensitive search ("C++") at limit=1 MUST return cjk.md
		//    and NEVER plain-c-decoy.md!
		cppHits, err := f.cards.Search(f.ctx(), f.owner, "C++", "", 1)
		must(t, "punctuation search", err)
		if len(cppHits) != 1 || cppHits[0].RelPath != "sections/work/cards/cjk.md" {
			t.Fatalf("C++ search (limit=1) = %+v, want only sections/work/cards/cjk.md", cppHits)
		}

		// 4. Escaped SQL wildcards (%, _, \) must NOT match decoys (1000, fooXbar, aXb).
		for _, q := range []string{"100%", "foo_bar", `a\b`} {
			wHits, err := f.cards.Search(f.ctx(), f.owner, q, "work", 10)
			must(t, "wildcard search "+q, err)
			if len(wHits) != 1 || wHits[0].RelPath != "sections/work/cards/wildcards.md" {
				t.Fatalf("wildcard query %q = %+v, want only wildcards.md (not decoy)", q, wHits)
			}
		}

		// 5. Empty / whitespace query returns 0 hits before SQL.
		if emptyHits, err := f.cards.Search(f.ctx(), f.owner, "   \t\n ", "", 10); err != nil || len(emptyHits) != 0 {
			t.Fatalf("empty query = (%+v, %v), want empty", emptyHits, err)
		}

		// 6. Strict 8-term cap: 8 matching terms + 9th non-matching term STILL
		//    matches (9th term dropped), while 7 matching + 8th non-matching returns 0.
		hit8, err := f.cards.Search(f.ctx(), f.owner, "kubernetes policy alpha beta gamma delta epsilon zeta nonmatching9th", "", 10)
		must(t, "8-term cap match", err)
		if len(hit8) != 1 || hit8[0].RelPath != domain.GlobalCardsPrefix+"title-hit.md" {
			t.Fatalf("9th term was not capped: hits = %+v", hit8)
		}
		miss8, err := f.cards.Search(f.ctx(), f.owner, "kubernetes policy alpha beta gamma delta epsilon nonmatching8th", "", 10)
		must(t, "8-term cap miss", err)
		if len(miss8) != 0 {
			t.Fatalf("8th non-matching term unexpectedly matched: %+v", miss8)
		}
	})
}

// Per-scope EnsureSeeded runs even when reset_epoch > 0 or memory_cards is
// already non-empty, preserves memory_card_stats and sys:garden:*, resolves
// global/ vs _global/ collisions with global/ winning, losslessly splits
// oversized (>16 KiB) legacy MEMORY.md into numbered valid cards, disambiguates
// colliding legacy paths before marking migrated, respects disabled settings,
// honors crashed pre-upgrade KindReset without resurrecting files, and Reset
// sets seeded=true so legacy external files are never resurrected.
func TestUpgradeSeedBarriersLosslessSplitAndResetSafety(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		globalCardRaw, err := domain.FormatCard(domain.Card{
			ID: "c-win", Title: "Global Winner", Summary: "global wins", Origin: domain.OriginBackground, UpdatedAt: start, Body: "from global/",
		})
		must(t, "format global card", err)
		legacyCollisionRaw, err := domain.FormatCard(domain.Card{
			ID: "c-lose", Title: "Legacy Loser", Summary: "legacy loses", Origin: domain.OriginBackground, UpdatedAt: start, Body: "from _global/",
		})
		must(t, "format legacy collision", err)
		legacyUniqueRaw := []byte("---\nid: c-uniq\ntitle: Tea\nsummary: Drinks tea.\nlinks:\n  - _global/cards/win.md\norigin: background\nupdated_at: 2026-11-01T12:00:00Z\n---\nGreen tea.\n")
		secCardRaw, err := domain.FormatCard(domain.Card{
			ID: "c-sec", Title: "Work Card", Summary: "work summary", Origin: domain.OriginExplicit, UpdatedAt: start, Body: "work body",
		})
		must(t, "format sec card", err)

		// Build a 22 KiB legacy MEMORY.md that MUST split losslessly across 2 cards
		// with distinctive sentinel markers near the beginning and very end.
		var bigMem strings.Builder
		bigMem.WriteString("BEGIN_SENTINEL_MEMORY\n")
		for i := range 280 {
			fmt.Fprintf(&bigMem, "fact line %03d: durable user preference value with enough text to exceed 16KiB cleanly.\n", i)
		}
		bigMem.WriteString("END_SENTINEL_MEMORY\n")

		// Legacy note colliding with an already-present card at the target path.
		collidingTarget := domain.GlobalCardsPrefix + "legacy-summary.md"
		preCollidingRaw, err := domain.FormatCard(domain.Card{
			ID: "c-user-owned", Title: "User Summary Card", Summary: "user card at colliding path", Origin: domain.OriginExplicit, UpdatedAt: start, Body: "user content",
		})
		must(t, "format pre-colliding card", err)

		seed := &fakeSeedSource{files: []app.SeedFile{
			{RelPath: domain.GlobalCardsPrefix + "win.md", Data: globalCardRaw, ModTime: start},
			{RelPath: domain.LegacyGlobalPrefix + domain.CardsSubdir + "/win.md", Data: legacyCollisionRaw, ModTime: start},
			{RelPath: domain.LegacyGlobalPrefix + domain.CardsSubdir + "/tea.md", Data: legacyUniqueRaw, ModTime: start},
			{RelPath: "sections/work/cards/w.md", Data: secCardRaw, ModTime: start},
			{RelPath: "MEMORY.md", Data: []byte(bigMem.String()), ModTime: start},
			{RelPath: domain.SummaryFile, Data: []byte("legacy summary sentinel content"), ModTime: start},
		}}
		f := newFxWith(t, db, func(d app.Deps) app.Deps {
			d.Cards = app.NewCardService(app.CardServiceDeps{
				DB: db, Bind: d.Bind, BindRead: d.BindRead, Work: d.Work, Seed: seed, Clock: d.Clock,
			})
			return d
		})

		// Disabled user MUST NOT seed or set seeded=true.
		must(t, "EnsureSeeded while disabled", f.cards.EnsureSeeded(f.ctx(), f.owner, domain.DefaultScopeID))
		if st := f.state(); st.Seeded {
			t.Fatal("EnsureSeeded marked seeded=true while settings disabled")
		}
		if _, ok := f.getCard(domain.GlobalCardsPrefix + "win.md"); ok {
			t.Fatal("EnsureSeeded imported cards while settings disabled")
		}

		f.enable(true)

		// Verify PopLegacyGardenState returns an error on corrupt JSON WITHOUT deleting the row.
		f.inTx(func(_ context.Context, tx store.Tx, r app.Repos) error {
			if err := r.V2.LockScope(f.owner, domain.DefaultScopeID); err != nil {
				return err
			}
			_, err := query.Of(tx).Exec(`INSERT INTO memory_migrated (owner, scope_id, source_key, migrated_at) VALUES (?, ?, ?, ?)`,
				string(f.owner), domain.DefaultScopeID, "sys:garden:{not-valid-json", start)
			return err
		})
		f.inTx(func(_ context.Context, tx store.Tx, r app.Repos) error {
			if _, _, err := r.V2.PopLegacyGardenState(f.owner, domain.DefaultScopeID); err == nil {
				t.Fatal("PopLegacyGardenState swallowed corrupt JSON")
			}
			var n int
			must(t, "check corrupt row retained", query.Of(tx).QueryRow(`SELECT COUNT(*) FROM memory_migrated WHERE owner = ? AND source_key = ?`,
				string(f.owner), "sys:garden:{not-valid-json").Scan(&n))
			if n != 1 {
				t.Fatalf("corrupt garden row deleted before decode: count=%d", n)
			}
			_, err := query.Of(tx).Exec(`DELETE FROM memory_migrated WHERE owner = ? AND source_key = ?`, string(f.owner), "sys:garden:{not-valid-json")
			return err
		})

		// Simulate upgraded user with reset_epoch=3, preexisting card at colliding
		// path, legacy memory_card_stats, and valid sys:garden:* row.
		lastUsed := start.Add(-2 * time.Hour)
		createdAt := start.Add(-48 * time.Hour)
		gardenAt := start.Add(-3 * time.Hour)
		legacyGS := domain.GardenState{LastRunAt: &gardenAt, LastDigest: "legacy-digest"}
		rawGS, err := json.Marshal(legacyGS)
		must(t, "marshal garden state", err)

		f.inTx(func(_ context.Context, tx store.Tx, r app.Repos) error {
			q := query.Of(tx)
			if err := r.V2.LockScope(f.owner, domain.DefaultScopeID); err != nil {
				return err
			}
			if _, err := q.Exec(`UPDATE memory_state SET reset_epoch = 3, seeded = ? WHERE owner = ?`, false, string(f.owner)); err != nil {
				return err
			}
			if _, err := q.Exec(`INSERT INTO memory_card_stats (owner, scope_id, rel_path, last_used_at, created_at) VALUES (?, ?, ?, ?, ?)`,
				string(f.owner), domain.DefaultScopeID, domain.LegacyGlobalPrefix+domain.CardsSubdir+"/tea.md", lastUsed, createdAt); err != nil {
				return err
			}
			if _, err := q.Exec(`INSERT INTO memory_migrated (owner, scope_id, source_key, migrated_at) VALUES (?, ?, ?, ?)`,
				string(f.owner), domain.DefaultScopeID, "sys:garden:"+string(rawGS), start); err != nil {
				return err
			}
			// Insert preexisting user card at legacy-summary.md to test collision disambiguation.
			c, perr := domain.ParseCard(preCollidingRaw)
			must(t, "parse pre-colliding", perr)
			_, err = r.V2.PutCard(domain.CardRecord{
				Owner: f.owner, ScopeID: domain.DefaultScopeID, RelPath: collidingTarget, Section: domain.GlobalSectionID,
				CardID: c.ID, Title: c.Title, Summary: c.Summary, Body: c.Body, RawMarkdown: string(preCollidingRaw),
				ContentHash: domain.CardContentHash(preCollidingRaw), CreatedAt: start, UpdatedAt: start,
			}, "")
			return err
		})

		must(t, "EnsureSeeded", f.cards.EnsureSeeded(f.ctx(), f.owner, domain.DefaultScopeID))

		// Verify collision resolution (global/ won), _global/ relinking + stats,
		// lossless multi-part MEMORY.md split, and disambiguated legacy-summary!
		winRec, ok := f.getCard(domain.GlobalCardsPrefix + "win.md")
		if !ok || !strings.Contains(winRec.Body, "from global/") {
			t.Fatalf("win.md = (%+v, ok=%v), want global/ winner", winRec, ok)
		}
		teaRec, ok := f.getCard(domain.GlobalCardsPrefix + "tea.md")
		if !ok || !strings.Contains(teaRec.RawMarkdown, "global/cards/win.md") || strings.Contains(teaRec.RawMarkdown, "_global/") {
			t.Fatalf("relinked tea.md = (%+v, ok=%v)", teaRec, ok)
		}
		if teaRec.LastUsedAt == nil || !teaRec.LastUsedAt.Equal(lastUsed) || !teaRec.CreatedAt.Equal(createdAt) {
			t.Fatalf("tea.md stats not preserved: last_used_at=%v created_at=%v", teaRec.LastUsedAt, teaRec.CreatedAt)
		}

		// Verify lossless split of >16 KiB MEMORY.md: exact byte-for-byte
		// reassembled body matches original trimmed input, all parts <= MaxCardBytes.
		p1, ok1 := f.getCard(domain.GlobalCardsPrefix + "legacy-memory-part-1.md")
		p2, ok2 := f.getCard(domain.GlobalCardsPrefix + "legacy-memory-part-2.md")
		if !ok1 || !ok2 {
			t.Fatalf("oversized MEMORY.md not split losslessly: part1=%v part2=%v", ok1, ok2)
		}
		if len(p1.RawMarkdown) > domain.MaxCardBytes || len(p2.RawMarkdown) > domain.MaxCardBytes {
			t.Fatalf("split parts exceed MaxCardBytes: %d / %d", len(p1.RawMarkdown), len(p2.RawMarkdown))
		}
		if gotReassembled := p1.Body + p2.Body; gotReassembled != strings.TrimSpace(bigMem.String()) {
			t.Fatalf("reassembled multi-part body length=%d != original length=%d", len(gotReassembled), len(strings.TrimSpace(bigMem.String())))
		}
		// Deleting split parts and re-running EnsureSeeded (even if seeded were
		// cleared) must NOT resurrect MEMORY.md because the base seedKey tombstone
		// was recorded atomically.
		must(t, "delete part 1", f.cards.Delete(f.ctx(), app.DeleteCardReq{Owner: f.owner, RelPath: p1.RelPath, ExpectedHash: p1.ContentHash}))
		must(t, "delete part 2", f.cards.Delete(f.ctx(), app.DeleteCardReq{Owner: f.owner, RelPath: p2.RelPath, ExpectedHash: p2.ContentHash}))
		f.inTx(func(_ context.Context, tx store.Tx, _ app.Repos) error {
			_, err := query.Of(tx).Exec(`UPDATE memory_state SET seeded = ? WHERE owner = ?`, false, string(f.owner))
			return err
		})
		must(t, "re-seed after user deletion of split parts", f.cards.EnsureSeeded(f.ctx(), f.owner, domain.DefaultScopeID))
		if _, ok := f.getCard(p1.RelPath); ok {
			t.Fatal("deleted multi-part legacy MEMORY.md resurrected as part-1")
		}
		if _, ok := f.getCard(p2.RelPath); ok {
			t.Fatal("deleted multi-part legacy MEMORY.md resurrected as part-2")
		}

		// Verify colliding legacy-summary was inserted under a disambiguated path without overwriting user's card.
		userCard, ok := f.getCard(collidingTarget)
		if !ok || userCard.CardID != "c-user-owned" {
			t.Fatalf("colliding user card overwritten: %+v", userCard)
		}
		hits, err := f.cards.Search(f.ctx(), f.owner, "legacy summary sentinel", "", 10)
		must(t, "search disambiguated summary", err)
		if len(hits) != 1 || hits[0].RelPath == collidingTarget {
			t.Fatalf("disambiguated legacy summary hits = %+v, want 1 card at disambiguated path", hits)
		}

		gs := gardenStateOf(f)
		if gs.LastRunAt == nil || !gs.LastRunAt.Equal(gardenAt) {
			t.Fatalf("legacy sys:garden:* not migrated: %+v", gs)
		}

		// Reset clears DB cards and keeps seeded=true so EnsureSeeded NEVER resurrects seed files.
		must(t, "Reset", f.svc.Reset(f.ctx(), f.owner))
		must(t, "EnsureSeeded after Reset", f.cards.EnsureSeeded(f.ctx(), f.owner, domain.DefaultScopeID))
		if _, ok := f.getCard(domain.GlobalCardsPrefix + "win.md"); ok {
			t.Fatal("Reset resurrected legacy seed files")
		}

		// Crashed pre-upgrade KindReset in work_items prevents EnsureSeeded on a
		// peer owner from reading an unreadable seed dir or resurrecting files!
		peer := f.peer()
		peer.enable(true)
		errSeedCards := app.NewCardService(app.CardServiceDeps{
			DB: db, Bind: memorydata.Binder(db), BindRead: memorydata.ReadBinder(db),
			Work: peer.queue, Seed: failingSeedSource{err: errors.New("seed dir unreadable")}, Clock: peer.clock,
		})
		payload, err := json.Marshal(app.Task{Owner: peer.owner, ScopeID: domain.DefaultScopeID, Epoch: 0})
		must(t, "marshal reset task", err)
		peer.inTx(func(txCtx context.Context, tx store.Tx, _ app.Repos) error {
			_, _, err := peer.queue.EnqueueTx(txCtx, tx, workapp.EnqueueReq{
				Kind:    app.KindReset,
				Key:     workdomain.DedupeKey(peer.owner),
				Payload: payload,
				Due:     start.Add(time.Minute),
			})
			return err
		})
		must(t, "EnsureSeeded with pending legacy KindReset", errSeedCards.EnsureSeeded(peer.ctx(), peer.owner, domain.DefaultScopeID))
		if _, ok := peer.getCard(domain.GlobalCardsPrefix + "win.md"); ok {
			t.Fatal("EnsureSeeded resurrected files despite pending pre-upgrade KindReset")
		}
		if st := peer.state(); !st.Seeded {
			t.Fatal("pending legacy KindReset did not finalize seeded=true")
		}
	})
}

// Upgrading from 0007 to 0008 on both SQLite and PostgreSQL materializes
// legacy memory_threads WHERE mode = 'disabled' into memory_cursors
// (closed=true), INCLUDING closing pre-existing open cursors via ON CONFLICT DO
// UPDATE, and preserves closure across Reset.
func TestMigration0008MaterializesDisabledThreads(t *testing.T) {
	t.Parallel()
	mig07 := []store.Migrations{migrationsUpTo0007(t, memorydata.Migrations()), workdata.Migrations()}
	mig08 := migrations()
	for _, eng := range []store.Engine{store.EngineSQLite, store.EnginePG} {
		t.Run(string(eng), func(t *testing.T) {
			ctx := t.Context()
			var dsn string
			if eng == store.EnginePG {
				dsn = matrix.PGDatabase(t)
			} else {
				dsn = "sqlite:" + t.TempDir()
			}
			open := matrix.OpenWith(eng, nil)

			db07, err := open(ctx, dsn, mig07)
			must(t, "open 0007", err)

			o := newOwner()
			must(t, "seed 0007 disabled threads + open cursor", db07.InTx(ctx, func(_ context.Context, tx store.Tx) error {
				q := query.Of(tx)
				if _, err := q.Exec(`INSERT INTO memory_threads (owner, branch, source, mode, delegate) VALUES (?, ?, ?, 'disabled', ?)`,
					string(o), "b-disabled-cursorless", "src-1", false); err != nil {
					return err
				}
				if _, err := q.Exec(`INSERT INTO memory_threads (owner, branch, source, mode, delegate) VALUES (?, ?, ?, 'disabled', ?)`,
					string(o), "b-disabled-had-open-cursor", "src-2", false); err != nil {
					return err
				}
				if _, err := q.Exec(`INSERT INTO memory_cursors (owner, scope_id, branch_id, due_at, closed, reset_epoch) VALUES (?, 'default', ?, ?, ?, 0)`,
					string(o), "b-disabled-had-open-cursor", start, false); err != nil {
					return err
				}
				_, err := q.Exec(`INSERT INTO memory_threads (owner, branch, source, mode, delegate) VALUES (?, ?, ?, 'enabled', ?)`,
					string(o), "b-enabled", "src-3", false)
				return err
			}))
			must(t, "close db07", db07.Close())

			db08, err := open(ctx, dsn, mig08)
			must(t, "reopen 0008", err)
			defer func() { _ = db08.Close() }()

			for _, br := range []kernel.BranchID{"b-disabled-cursorless", "b-disabled-had-open-cursor"} {
				c, found := forkCursorOf(t, db08, o, br)
				if !found || !c.Closed || c.DueAt != nil {
					t.Fatalf("0008 cursor %s = (%+v, found=%v), want Closed=true DueAt=nil", br, c, found)
				}
			}
			if _, found := forkCursorOf(t, db08, o, "b-enabled"); found {
				t.Fatal("0008 unexpectedly materialized enabled thread as cursor")
			}

			// Closure survives ResetScope.
			v2Tx(t, db08, func(v2 *memorydata.V2Store) error {
				_, err := v2.ResetScope(o, domain.DefaultScopeID)
				return err
			})
			for _, br := range []kernel.BranchID{"b-disabled-cursorless", "b-disabled-had-open-cursor"} {
				cAfter, found := forkCursorOf(t, db08, o, br)
				if !found || !cAfter.Closed {
					t.Fatalf("disabled cursor %s lost across Reset: (%+v, found=%v)", br, cAfter, found)
				}
			}
		})
	}
}

// Strict CAS create / replace / edit (including overlapping old_string and
// concurrent same-hash CAS race), stale maintenance RunID rejection,
// deterministic foreground Reset-epoch fencing during Write, and
// SetSettings(false) serialization against concurrent CardService.Write.
func TestStrictCASCardCRUDAndDeterministicFencing(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		f.enable(true)

		rel := domain.GlobalCardsPrefix + "prefs.md"
		raw1, err := domain.FormatCard(domain.Card{
			ID: "c-prefs", Title: "Prefs", Summary: "Editor prefs", Origin: domain.OriginExplicit, UpdatedAt: start, Body: "Use tabs.\naaa\n",
		})
		must(t, "format v1", err)

		// Create with expected_hash == "" succeeds once; second create conflicts.
		res1, err := f.cards.Write(f.ctx(), app.WriteCardReq{Owner: f.owner, RelPath: rel, Content: string(raw1)})
		must(t, "create", err)
		if _, err := f.cards.Write(f.ctx(), app.WriteCardReq{Owner: f.owner, RelPath: rel, Content: string(raw1)}); !errors.Is(err, domain.ErrCardConflict) {
			t.Fatalf("duplicate create = %v, want ErrCardConflict", err)
		}

		// Mutually exclusive content + old_string rejected.
		if _, err := f.cards.Write(f.ctx(), app.WriteCardReq{
			Owner: f.owner, RelPath: rel, Content: string(raw1), OldString: "tabs", NewString: "spaces", ExpectedHash: res1.Card.ContentHash,
		}); !errors.Is(err, domain.ErrInvalidCard) {
			t.Fatalf("both content and old_string = %v, want ErrInvalidCard", err)
		}

		// Edit without expected_hash rejected.
		if _, err := f.cards.Write(f.ctx(), app.WriteCardReq{
			Owner: f.owner, RelPath: rel, OldString: "Use tabs.", NewString: "Use spaces.",
		}); !errors.Is(err, domain.ErrCardConflict) {
			t.Fatalf("edit without hash = %v, want ErrCardConflict", err)
		}

		// Edit with missing old_string returns ErrEditMismatch.
		if _, err := f.cards.Write(f.ctx(), app.WriteCardReq{
			Owner: f.owner, RelPath: rel, OldString: "not present", NewString: "x", ExpectedHash: res1.Card.ContentHash,
		}); !errors.Is(err, app.ErrEditMismatch) {
			t.Fatalf("missing old_string = %v, want ErrEditMismatch", err)
		}

		// Overlapping old_string ("aa" inside "aaa") MUST be rejected as ambiguous.
		if _, err := f.cards.Write(f.ctx(), app.WriteCardReq{
			Owner: f.owner, RelPath: rel, OldString: "aa", NewString: "bb", ExpectedHash: res1.Card.ContentHash,
		}); !errors.Is(err, app.ErrEditMismatch) {
			t.Fatalf("overlapping old_string = %v, want ErrEditMismatch", err)
		}

		// Stale maintenance RunID (Hidden=true without holding active_run_id) MUST conflict.
		if _, err := f.cards.Write(f.ctx(), app.WriteCardReq{
			Owner: f.owner, RunID: "stale-maint-run", Hidden: true, RelPath: rel,
			OldString: "Use tabs.", NewString: "Use spaces.", ExpectedHash: res1.Card.ContentHash,
		}); !errors.Is(err, domain.ErrCardConflict) {
			t.Fatalf("stale maintenance write = %v, want ErrCardConflict", err)
		}

		// Concurrent same-hash CAS writers: strictly 1 succeeds, the other conflicts.
		var (
			wins, conflicts atomic.Int32
			winnerMu        sync.Mutex
			winnerCard      domain.CardRecord
		)
		var casWG sync.WaitGroup
		casWG.Add(2)
		for i := range 2 {
			go func(n int) {
				defer casWG.Done()
				res, werr := f.cards.Write(f.ctx(), app.WriteCardReq{
					Owner: f.owner, RelPath: rel, OldString: "Use tabs.",
					NewString: fmt.Sprintf("Use spaces %d.", n), ExpectedHash: res1.Card.ContentHash,
				})
				switch {
				case werr == nil:
					wins.Add(1)
					winnerMu.Lock()
					winnerCard = res.Card
					winnerMu.Unlock()
				case errors.Is(werr, domain.ErrCardConflict):
					conflicts.Add(1)
				default:
					t.Errorf("concurrent CAS write %d unexpected err: %v", n, werr)
				}
			}(i)
		}
		casWG.Wait()
		if wins.Load() != 1 || conflicts.Load() != 1 {
			t.Fatalf("concurrent same-hash CAS: wins=%d conflicts=%d, want 1/1", wins.Load(), conflicts.Load())
		}
		if winnerCard.ContentHash == res1.Card.ContentHash || !strings.Contains(winnerCard.Body, "Use spaces ") {
			t.Fatalf("unexpected edited winner card: %+v", winnerCard)
		}

		// Stale-hash replace & delete fail with ErrCardConflict; valid-hash delete
		// succeeds and duplicate delete returns ErrCardNotFound.
		if _, err := f.cards.Write(f.ctx(), app.WriteCardReq{
			Owner: f.owner, RelPath: rel, Content: string(raw1), ExpectedHash: res1.Card.ContentHash,
		}); !errors.Is(err, domain.ErrCardConflict) {
			t.Fatalf("stale replace = %v, want ErrCardConflict", err)
		}
		if err := f.cards.Delete(f.ctx(), app.DeleteCardReq{
			Owner: f.owner, RelPath: rel, ExpectedHash: res1.Card.ContentHash,
		}); !errors.Is(err, domain.ErrCardConflict) {
			t.Fatalf("stale delete = %v, want ErrCardConflict", err)
		}
		must(t, "valid delete", f.cards.Delete(f.ctx(), app.DeleteCardReq{
			Owner: f.owner, RelPath: rel, ExpectedHash: winnerCard.ContentHash,
		}))
		if err := f.cards.Delete(f.ctx(), app.DeleteCardReq{
			Owner: f.owner, RelPath: rel, ExpectedHash: winnerCard.ContentHash,
		}); !errors.Is(err, domain.ErrCardNotFound) {
			t.Fatalf("duplicate delete = %v, want ErrCardNotFound", err)
		}

		// Deterministic Reset-during-Write fencing: pause right after EnsureSeeded
		// reads reset_epoch (before Write opens its write Tx / LockScope), run
		// Reset, then let Write proceed -> Write MUST fail with ErrCardConflict
		// and NOT resurrect a card after Reset on either SQLite or PostgreSQL!
		resetEntered := make(chan struct{})
		resetRelease := make(chan struct{})
		var pauseOnce sync.Once
		fencedCards := app.NewCardService(app.CardServiceDeps{
			DB:   db,
			Bind: memorydata.Binder(db),
			BindRead: func(sn store.Snapshot) app.V2ReadRepo {
				return &readPauseV2Repo{
					V2ReadRepo: memorydata.ReadBinder(db)(sn),
					onGetState: func() {
						pauseOnce.Do(func() {
							close(resetEntered)
							<-resetRelease
						})
					},
				}
			},
			Work:  f.queue,
			Clock: f.clock,
		})
		writeErrCh := make(chan error, 1)
		go func() {
			_, werr := fencedCards.Write(f.ctx(), app.WriteCardReq{
				Owner: f.owner, RelPath: domain.GlobalCardsPrefix + "zombie.md", Content: string(raw1),
			})
			writeErrCh <- werr
		}()
		<-resetEntered
		must(t, "reset during paused write", f.svc.Reset(f.ctx(), f.owner))
		close(resetRelease)
		if werr := <-writeErrCh; !errors.Is(werr, domain.ErrCardConflict) {
			t.Fatalf("in-flight write across Reset = %v, want ErrCardConflict", werr)
		}
		if _, ok := f.getCard(domain.GlobalCardsPrefix + "zombie.md"); ok {
			t.Fatal("in-flight write resurrected zombie card after Reset")
		}

		// Deterministic Settings-disable-during-Write fencing: pause right after
		// EnsureSeeded, disable settings, then resume -> Write MUST return ErrOff!
		disEntered := make(chan struct{})
		disRelease := make(chan struct{})
		var disOnce sync.Once
		disCards := app.NewCardService(app.CardServiceDeps{
			DB:   db,
			Bind: memorydata.Binder(db),
			BindRead: func(sn store.Snapshot) app.V2ReadRepo {
				return &readPauseV2Repo{
					V2ReadRepo: memorydata.ReadBinder(db)(sn),
					onGetState: func() {
						disOnce.Do(func() {
							close(disEntered)
							<-disRelease
						})
					},
				}
			},
			Work:  f.queue,
			Clock: f.clock,
		})
		disWriteErrCh := make(chan error, 1)
		go func() {
			_, werr := disCards.Write(f.ctx(), app.WriteCardReq{
				Owner: f.owner, RelPath: domain.GlobalCardsPrefix + "disabled-mid-write.md", Content: string(raw1),
			})
			disWriteErrCh <- werr
		}()
		<-disEntered
		off := false
		_, err = f.svc.SetSettings(f.ctx(), kernel.Principal{Owner: f.owner}, &off, nil)
		must(t, "disable settings during paused write", err)
		close(disRelease)
		if werr := <-disWriteErrCh; !errors.Is(werr, app.ErrOff) {
			t.Fatalf("write raced with SetSettings(false) = %v, want ErrOff", werr)
		}
		if _, ok := f.getCard(domain.GlobalCardsPrefix + "disabled-mid-write.md"); ok {
			t.Fatal("disabled write inserted card")
		}

		// Deterministic Settings-disable-during-EnsureSeeded fencing: disable while
		// EnsureSeeded is reading seed files -> EnsureSeeded leaves seeded=false
		// and inserts 0 cards!
		peer2 := f.peer()
		peer2.enable(true)
		sDisEntered := make(chan struct{})
		sDisRelease := make(chan struct{})
		peer2Cards := app.NewCardService(app.CardServiceDeps{
			DB: db, Bind: memorydata.Binder(db), BindRead: memorydata.ReadBinder(db),
			Work: peer2.queue,
			Seed: blockingSeedSource{
				files:  []app.SeedFile{{RelPath: domain.GlobalCardsPrefix + "disabled-seed.md", Data: raw1, ModTime: start}},
				onRead: func() { close(sDisEntered); <-sDisRelease },
			},
			Clock: peer2.clock,
		})
		sDisErrCh := make(chan error, 1)
		go func() { sDisErrCh <- peer2Cards.EnsureSeeded(peer2.ctx(), peer2.owner, domain.DefaultScopeID) }()
		<-sDisEntered
		_, err = peer2.svc.SetSettings(peer2.ctx(), kernel.Principal{Owner: peer2.owner}, &off, nil)
		must(t, "disable during seed", err)
		close(sDisRelease)
		must(t, "EnsureSeeded returns cleanly after disable", <-sDisErrCh)
		if peer2.state().Seeded {
			t.Fatal("EnsureSeeded marked seeded=true after Settings disabled")
		}
		if _, ok := peer2.getCard(domain.GlobalCardsPrefix + "disabled-seed.md"); ok {
			t.Fatal("EnsureSeeded imported card after Settings disabled")
		}

		// Concurrent EnsureSeeded vs Reset barrier: if Reset lands while
		// EnsureSeeded is reading seed files, EnsureSeeded observes the epoch
		// change under LockScope and NEVER resurrects legacy files.
		peer := f.peer()
		peer.enable(true)
		seedEntered := make(chan struct{})
		seedRelease := make(chan struct{})
		blockingSeed := blockingSeedSource{
			files: []app.SeedFile{{RelPath: domain.GlobalCardsPrefix + "late-seed.md", Data: raw1, ModTime: start}},
			onRead: func() {
				close(seedEntered)
				<-seedRelease
			},
		}
		peerCards := app.NewCardService(app.CardServiceDeps{
			DB: db, Bind: memorydata.Binder(db), BindRead: memorydata.ReadBinder(db),
			Work: peer.queue, Seed: blockingSeed, Clock: peer.clock,
		})
		seedErrCh := make(chan error, 1)
		go func() {
			seedErrCh <- peerCards.EnsureSeeded(peer.ctx(), peer.owner, domain.DefaultScopeID)
		}()
		<-seedEntered
		must(t, "reset during seed read", peer.svc.Reset(peer.ctx(), peer.owner))
		close(seedRelease)
		must(t, "EnsureSeeded returns cleanly", <-seedErrCh)
		if _, ok := peer.getCard(domain.GlobalCardsPrefix + "late-seed.md"); ok {
			t.Fatal("concurrent EnsureSeeded resurrected legacy card after Reset")
		}
	})
}

type failingSeedSource struct{ err error }

func (s failingSeedSource) ReadAll(context.Context, kernel.OwnerID) ([]app.SeedFile, error) {
	return nil, s.err
}

type blockingSeedSource struct {
	files  []app.SeedFile
	onRead func()
}

func (s blockingSeedSource) ReadAll(context.Context, kernel.OwnerID) ([]app.SeedFile, error) {
	if s.onRead != nil {
		s.onRead()
	}
	return s.files, nil
}

type readPauseV2Repo struct {
	app.V2ReadRepo
	onGetState func()
}

func (r *readPauseV2Repo) GetState(o kernel.OwnerID, scopeID string) (domain.MemoryState, bool, error) {
	st, ok, err := r.V2ReadRepo.GetState(o, scopeID)
	if err == nil && r.onGetState != nil {
		r.onGetState()
	}
	return st, ok, err
}

// 2-connection PostgreSQL concurrency test proving the unified lock order
// (memory_state -> memory_cards / memory_settings -> work_items, and WorkDead
// never acquiring LockScope inside work.End's work_items row lock) never
// deadlocks under concurrent WorkDead (Dead), Wake, Write, SetSettings, and Reset.
func TestTwoConnPGLockOrderNoDeadlock(t *testing.T) {
	t.Parallel()
	matrix.Run(t, migrations(), func(t *testing.T, db store.DB) {
		if db.Engine() != store.EnginePG {
			t.Skip("PG only: concurrent 2-connection lock-order check requires PostgreSQL")
		}
		f := newFx(t, db)
		f.enable(true)

		raw, err := domain.FormatCard(domain.Card{
			ID: "c-lo", Title: "Lock Order", Summary: "No deadlocks", Origin: domain.OriginExplicit, UpdatedAt: start, Body: "body",
		})
		must(t, "format card", err)

		var (
			wg   sync.WaitGroup
			mu   sync.Mutex
			errs []error
		)
		record := func(err error) {
			if err == nil || errors.Is(err, domain.ErrCardConflict) || errors.Is(err, app.ErrOff) || errors.Is(err, domain.ErrEpochMismatch) {
				return
			}
			mu.Lock()
			errs = append(errs, err)
			mu.Unlock()
		}

		// Goroutine 1: CardService.Write + Wake (LockScope -> memory_cards -> work_items)
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 8 {
				rel := domain.GlobalCardsPrefix + "lo-" + string(rune('a'+i)) + ".md"
				_, err := f.cards.Write(f.ctx(), app.WriteCardReq{Owner: f.owner, RelPath: rel, Content: string(raw)})
				record(err)
				record(f.svc.Wake(f.ctx(), f.owner))
			}
		}()

		// Goroutine 2: SetSettings toggles + Reset (LockScope -> memory_settings / memory_cards -> work_items)
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 6 {
				on := i%2 == 0
				_, err := f.svc.SetSettings(f.ctx(), kernel.Principal{Owner: f.owner}, &on, nil)
				record(err)
				if i%2 == 1 {
					record(f.svc.Reset(f.ctx(), f.owner))
				}
			}
		}()

		// Goroutine 3: Repeatedly claim KindMaintain and terminate as Dead
		// (triggering Terminal[KindMaintain] -> WorkDead while holding work_items lock!).
		var deadExecs atomic.Int32
		wg.Add(1)
		go func() {
			defer wg.Done()
			spec, _ := f.reg.Spec(app.KindMaintain)
			spec.MaxAttempts = 1
			for range 6 {
				payload, merr := json.Marshal(app.Task{Owner: f.owner, ScopeID: domain.DefaultScopeID, Epoch: 0})
				if merr != nil {
					record(merr)
					continue
				}
				if err := db.InTx(f.ctx(), func(txCtx context.Context, tx store.Tx) error {
					_, _, err := f.queue.EnqueueTx(txCtx, tx, workapp.EnqueueReq{
						Kind:    app.KindMaintain,
						Key:     workdomain.DedupeKey(fmt.Sprintf("%s/%s", f.owner, domain.DefaultScopeID)),
						Payload: payload,
						Due:     f.clock.Now(),
					})
					return err
				}); err != nil {
					record(err)
					continue
				}
				if in, ok := f.claim(app.KindMaintain); ok {
					res, eerr := f.work.End(f.ctx(), in.No, in.Lease, workdomain.Outcome{
						Kind:  workdomain.OutcomeFailed,
						Class: "transient",
					}, f.clock.Now(), spec)
					record(eerr)
					if eerr == nil && res == workdomain.Dead {
						deadExecs.Add(1)
					}
				}
			}
		}()

		wg.Wait()
		if len(errs) > 0 {
			t.Fatalf("unexpected concurrent PG lock-order errors: %v", errs)
		}
		if deadExecs.Load() == 0 {
			t.Fatal("expected at least one Dead/WorkDead terminal execution during concurrency test")
		}
	})
}
