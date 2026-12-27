package data_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/app"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

const (
	moveOld     = domain.LegacyGlobalDir + "/"
	moveNew     = domain.GlobalDir + "/"
	moveSection = "sections/work/cards/w.md"
)

var errMoveInjected = errors.New("injected cloud failure")

// moveVectors are the owner's rows in memory_vectors for scope as path -> section.
func moveVectors(t *testing.T, db store.DB, o kernel.OwnerID, scope string) map[string]string {
	t.Helper()
	out := map[string]string{}
	must(t, "query vectors", db.Read(t.Context(), func(_ context.Context, sn store.Snapshot) error {
		rows, err := query.Of(sn).Query(`SELECT rel_path, section FROM memory_vectors WHERE owner = ? AND scope_id = ?`, string(o), scope)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var p, sec string
			if err := rows.Scan(&p, &sec); err != nil {
				return err
			}
			out[p] = sec
		}
		return rows.Err()
	}))
	return out
}

func seedMoveVector(t *testing.T, db store.DB, o kernel.OwnerID, scope, relPath, token, section string) {
	t.Helper()
	must(t, "seed vector "+relPath, db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
		_, err := query.Of(tx).Exec(`INSERT INTO memory_vectors (owner, scope_id, rel_path, content_token, section, embedding)
VALUES (?, ?, ?, ?, ?, ?)`, string(o), scope, relPath, token, section, []byte{0, 0, 128, 63})
		return err
	}))
}

func seedMoveHiddenStat(t *testing.T, tx store.Tx, o kernel.OwnerID, scope, relPath string) error {
	t.Helper()
	_, err := query.Of(tx).Exec(`INSERT INTO memory_card_stats
(owner, scope_id, rel_path, read_count, cited_count, frontpage_hidden, last_used_at, created_at)
VALUES (?, ?, ?, 0, 0, ?, NULL, ?)`, string(o), scope, relPath, true, start)
	return err
}

func moveHiddenFlags(t *testing.T, db store.DB, o kernel.OwnerID, scope string) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	must(t, "query hidden flags", db.Read(t.Context(), func(_ context.Context, sn store.Snapshot) error {
		rows, err := query.Of(sn).Query(`SELECT rel_path, frontpage_hidden FROM memory_card_stats WHERE owner = ? AND scope_id = ?`, string(o), scope)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var p string
			var hidden bool
			if err := rows.Scan(&p, &hidden); err != nil {
				return err
			}
			out[p] = hidden
		}
		return rows.Err()
	}))
	return out
}

func moveStats(f *fx, scope string) map[string]domain.CardStats {
	f.t.Helper()
	out := map[string]domain.CardStats{}
	f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
		list, err := r.V2.ListCardStats(f.owner, scope)
		for _, cs := range list {
			out[cs.RelPath] = cs
		}
		return err
	})
	return out
}

// Re-keying the global rows moves the scope's stats, vectors and summary
// baselines from the old directory to global/ and nothing else, and points
// the baseline summaries' links there; where the new path already has an
// entry it stays, and the old one is gone.
func TestMoveGlobalRowsRekeysOneScope(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		other := newOwner()
		const scope = domain.DefaultScopeID
		at := start
		f.inTx(func(_ context.Context, tx store.Tx, r app.Repos) error {
			for _, key := range []struct {
				o     kernel.OwnerID
				scope string
			}{{f.owner, scope}, {other, scope}, {f.owner, "other-scope"}} {
				if err := seedMoveHiddenStat(t, tx, key.o, key.scope, moveOld+"cards/a.md"); err != nil {
					return err
				}
			}
			if err := r.V2.TouchCardUsed(f.owner, scope, moveOld+"cards/b.md", at, at); err != nil {
				return err
			}
			// The new path of b already has a row with a newer timestamp: it stays.
			if err := r.V2.TouchCardUsed(f.owner, scope, moveNew+"cards/b.md", at.Add(time.Hour), at.Add(time.Hour)); err != nil {
				return err
			}
			// "_" is a single-character wildcard in LIKE: a lookalike path must not move.
			if err := seedMoveHiddenStat(t, tx, f.owner, scope, "xglobal/cards/c.md"); err != nil {
				return err
			}
			return r.V2.SaveSummaryState(f.owner, scope, 0, domain.SummaryStatePatch{
				Tokens:    map[string]string{moveOld + "summary.md": "tok-old", moveNew + "summary.md": "tok-new", "sections/work/summary.md": "tok-w"},
				Summaries: map[string]string{moveOld + "summary.md": "old text\n- [A](" + moveOld + "cards/a.md)", "sections/work/summary.md": "w text, see [A](" + moveOld + "cards/a.md)"},
			})
		})
		seedMoveVector(t, db, f.owner, scope, moveOld+"cards/a.md", "", domain.GlobalSectionID)
		seedMoveVector(t, db, f.owner, scope, moveOld+"cards/b.md", "", domain.GlobalSectionID)
		seedMoveVector(t, db, f.owner, scope, moveNew+"cards/b.md", "kept", domain.GlobalSectionID)
		seedMoveVector(t, db, f.owner, scope, moveSection, "", "work")
		seedMoveVector(t, db, other, scope, moveOld+"cards/a.md", "", domain.GlobalSectionID)

		var mismatch error
		f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			mismatch = r.V2.MoveGlobalRows(f.owner, scope, 7)
			return nil
		})
		if !errors.Is(mismatch, domain.ErrEpochMismatch) {
			t.Fatalf("move at a stale epoch = %v, want ErrEpochMismatch", mismatch)
		}
		if _, ok := moveStats(f, scope)[moveOld+"cards/a.md"]; !ok {
			t.Fatal("a move at a stale epoch changed the stats")
		}

		for range 2 { // a second move finds nothing left to move
			f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
				return r.V2.MoveGlobalRows(f.owner, scope, 0)
			})
		}

		stats := moveStats(f, scope)
		if got := slices.Sorted(maps.Keys(stats)); !slices.Equal(got, []string{moveNew + "cards/a.md", moveNew + "cards/b.md", "xglobal/cards/c.md"}) {
			t.Fatalf("stats paths = %v", got)
		}
		if !moveHiddenFlags(t, db, f.owner, scope)[moveNew+"cards/a.md"] {
			t.Fatal("the hidden flag did not move with its card")
		}
		if b := stats[moveNew+"cards/b.md"]; b.LastUsedAt == nil || !b.LastUsedAt.Equal(at.Add(time.Hour)) {
			t.Fatalf("stats at the taken path = %+v, want the row already there", b)
		}
		if _, ok := moveStats(f, "other-scope")[moveOld+"cards/a.md"]; !ok {
			t.Fatal("another scope's stats moved")
		}
		otherHidden := moveHiddenFlags(t, db, other, scope)
		if len(otherHidden) != 1 || !otherHidden[moveOld+"cards/a.md"] {
			t.Fatalf("another owner's stats moved: %+v", otherHidden)
		}

		vecs := moveVectors(t, db, f.owner, scope)
		want := map[string]string{moveNew + "cards/a.md": domain.GlobalSectionID, moveNew + "cards/b.md": domain.GlobalSectionID, moveSection: "work"}
		if len(vecs) != len(want) {
			t.Fatalf("vectors = %v, want %v", vecs, want)
		}
		for p, sec := range want {
			if vecs[p] != sec {
				t.Fatalf("vectors = %v, want %v", vecs, want)
			}
		}
		if _, ok := moveVectors(t, db, other, scope)[moveOld+"cards/a.md"]; !ok {
			t.Fatal("another owner's vectors moved")
		}

		st := f.state()
		wantTok := map[string]string{moveNew + "summary.md": "tok-new", "sections/work/summary.md": "tok-w"}
		wantSum := map[string]string{moveNew + "summary.md": "old text\n- [A](" + moveNew + "cards/a.md)", "sections/work/summary.md": "w text, see [A](" + moveNew + "cards/a.md)"}
		if !mapsEqual(st.LastTokens, wantTok) || !mapsEqual(st.LastGeneratedSummaries, wantSum) {
			t.Fatalf("baselines = %v / %v, want %v / %v", st.LastTokens, st.LastGeneratedSummaries, wantTok, wantSum)
		}
	})
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

// moveFx is an owner with memory on and the global part in the old directory
// as the previous release left it: cards (one linking another, one hidden from
// the frontpage, one that does not parse), a stray file, the summary with its
// baseline, stats, legacy vector rows, a section card linking into the old
// directory, and the legacy summary the first upgrade bridged from.
type moveFx struct {
	*fx
	inline string
}

func newMoveFx(t *testing.T, db store.DB, edit ...func(*domain.Config)) *moveFx {
	t.Helper()
	f := newFxWith(t, db, func(d app.Deps) app.Deps { return d }, edit...)
	f.enable(true)
	m := &moveFx{fx: f, inline: "# Me\n\n- Likes green tea"}
	card := func(id string, links ...string) domain.Card {
		c := editCard(id)
		c.Links = links
		return c
	}
	a, b, hidden := card("c-a", moveOld+"cards/b.md", moveSection), card("c-b"), card("c-h")
	hidden.FrontpageHidden = true
	f.putCard(moveOld+"cards/a.md", a)
	f.putCard(moveOld+"cards/b.md", b)
	f.putCard(moveOld+"cards/hidden.md", hidden)
	f.putFile(moveOld+"cards/bad.md", []byte("no frontmatter here\n"))
	f.putFile(moveOld+"notes.txt", []byte("free text\n"))
	f.putFile(domain.SummaryFile, []byte("The legacy summary.\n"))
	f.putCard(moveSection, card("c-w", moveOld+"cards/a.md"))
	summary := m.inline + "\n\n" + domain.RenderSummary([]domain.CardEntry{
		{RelPath: moveOld + "cards/a.md", Card: a}, {RelPath: moveOld + "cards/b.md", Card: b},
	}, domain.SummaryMaxTokens, domain.SummaryMaxLines)
	f.putFile(moveOld+"summary.md", []byte(summary))
	_, tok, err := f.clouds.Read(f.ctx(), f.owner, moveOld+"summary.md")
	must(t, "read old summary", err)
	f.inTx(func(_ context.Context, tx store.Tx, r app.Repos) error {
		if err := seedMoveHiddenStat(t, tx, f.owner, domain.DefaultScopeID, moveOld+"cards/hidden.md"); err != nil {
			return err
		}
		if err := r.V2.TouchCardUsed(f.owner, domain.DefaultScopeID, moveOld+"cards/a.md", start, start); err != nil {
			return err
		}
		return r.V2.SaveSummaryState(f.owner, domain.DefaultScopeID, 0, domain.SummaryStatePatch{
			Tokens:    map[string]string{moveOld + "summary.md": tok},
			Summaries: map[string]string{moveOld + "summary.md": summary},
		})
	})
	seedMoveVector(t, db, f.owner, domain.DefaultScopeID, moveOld+"cards/a.md", "", domain.GlobalSectionID)
	return m
}

func (m *moveFx) maintain() workdomain.Outcome {
	m.t.Helper()
	return m.svc.Maintain(m.ctx(), workapp.AttemptInput{Payload: m.task(app.Task{})})
}

// cleanup runs a cleanup job, the job that does least besides settling the
// layout.
func (m *moveFx) cleanup(t app.Task) workdomain.Outcome {
	m.t.Helper()
	return m.svc.Cleanup(m.ctx(), workapp.AttemptInput{Payload: m.task(t)})
}

// task is t's payload for the owner's default scope at its current epoch.
func (m *moveFx) task(t app.Task) []byte {
	m.t.Helper()
	t.Owner, t.ScopeID, t.Epoch = m.owner, domain.DefaultScopeID, m.state().ResetEpoch
	payload, err := json.Marshal(t)
	must(m.t, "encode task", err)
	return payload
}

// wantMoved checks that nothing is left in the old directory and everything
// the global part had is at its new path.
func (m *moveFx) wantMoved() {
	t := m.t
	t.Helper()
	if left := upgradeFiles(m.fx, moveOld); len(left) != 0 {
		t.Fatalf("left in the old directory: %v", left)
	}
	a := upgradeCard(m.fx, moveNew+"cards/a.md")
	if !slices.Equal(a.Links, []string{moveNew + "cards/b.md", moveSection}) {
		t.Fatalf("moved card links = %v", a.Links)
	}
	if w := upgradeCard(m.fx, moveSection); !slices.Equal(w.Links, []string{moveNew + "cards/a.md"}) {
		t.Fatalf("section card links = %v", w.Links)
	}
	for p, want := range map[string]string{moveNew + "cards/bad.md": "no frontmatter here\n", moveNew + "notes.txt": "free text\n"} {
		if got, _ := m.file(p); got != want {
			t.Fatalf("%s = %q, want it moved as it was", p, got)
		}
	}
	upgradeCard(m.fx, moveNew+"cards/b.md")
	upgradeCard(m.fx, moveNew+"cards/hidden.md")

	sum := editSummary(m.fx, domain.GlobalSummaryRelPath)
	if !strings.Contains(sum, m.inline) {
		t.Fatalf("moved global summary lost inline prose %q:\n%s", m.inline, sum)
	}
	if strings.Contains(sum, domain.LegacyGlobalDir) || strings.Contains(sum, "legacy summary") {
		t.Fatalf("global summary keeps an old path or took the legacy summary:\n%s", sum)
	}
	if !editLinked(sum, moveNew+"cards/a.md") || !editLinked(sum, moveNew+"cards/b.md") || editLinked(sum, moveNew+"cards/hidden.md") {
		t.Fatalf("global Active Cards not relinked on the new paths, hidden card kept off:\n%s", sum)
	}
	st := m.state()
	if st.LastGeneratedSummaries[domain.GlobalSummaryRelPath] != sum {
		t.Fatalf("baseline summary = %q, file = %q", st.LastGeneratedSummaries[domain.GlobalSummaryRelPath], sum)
	}
	for p := range st.LastTokens {
		if strings.HasPrefix(p, moveOld) {
			t.Fatalf("baseline still keyed by %s", p)
		}
	}

	stats := moveStats(m.fx, domain.DefaultScopeID)
	hiddenFlags := moveHiddenFlags(m.t, m.db, m.owner, domain.DefaultScopeID)
	if !hiddenFlags[moveNew+"cards/hidden.md"] || stats[moveNew+"cards/a.md"].LastUsedAt == nil || !stats[moveNew+"cards/a.md"].LastUsedAt.Equal(start) {
		t.Fatalf("stats did not move with their cards: stats=%+v hidden=%+v", stats, hiddenFlags)
	}
	for p := range stats {
		if strings.HasPrefix(p, moveOld) {
			t.Fatalf("stats still keyed by %s", p)
		}
	}
	if vecs := moveVectors(t, m.db, m.owner, domain.DefaultScopeID); len(vecs) != 1 || vecs[moveNew+"cards/a.md"] != domain.GlobalSectionID {
		t.Fatalf("vectors = %v, want the card's at its new path in the global section", vecs)
	}

	// Legacy N-1 inline prose surfaces uniformly as + lines in the diff, while
	// the relinked Active Cards lines themselves produce zero spurious diffs.
	diffs := editAbsorb(m.fx)
	if len(diffs) != 1 || !strings.Contains(diffs[0], "+- Likes green tea") ||
		strings.Contains(diffs[0], "-- [Title") || strings.Contains(diffs[0], "+- [Title") ||
		strings.Contains(diffs[0], domain.LegacyGlobalDir) {
		t.Fatalf("moved legacy summary absorb = %q, want only inline prose diff with clean relinked cards", diffs)
	}
}

// The first maintenance pass after the rename moves the global part out of
// the old directory whole, and a later pass has nothing left to do.
func TestGlobalMoveCarriesTheOldLayout(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		m := newMoveFx(t, db)
		if out := m.maintain(); out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("maintain = %+v", out)
		}
		m.wantMoved()

		m.cloud.mu.Lock()
		writes := len(m.cloud.written)
		m.cloud.mu.Unlock()
		if out := m.maintain(); out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("second maintain = %+v", out)
		}
		m.cloud.mu.Lock()
		again := m.cloud.written[writes:]
		m.cloud.mu.Unlock()
		if len(again) != 0 {
			t.Fatalf("a pass after the move wrote %v", again)
		}
		m.wantMoved()
	})
}

// A pass that fails partway fails the maintenance round, and a later pass
// finishes the move: before any source is deleted it starts over, and after
// some are it moves the rest.
func TestGlobalMoveFinishesAfterAFailedPass(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		m := newMoveFx(t, db)
		failOn := func(op, p string) {
			m.cloud.mu.Lock()
			defer m.cloud.mu.Unlock()
			m.cloud.fail = func(gotOp, gotP string) error {
				if gotOp == op && gotP == p {
					return errMoveInjected
				}
				return nil
			}
		}

		failOn("write", moveNew+"cards/hidden.md")
		if out := m.maintain(); out.Kind != workdomain.OutcomeFailed {
			t.Fatalf("maintain with a failed copy = %+v, want failed", out)
		}
		if left := upgradeFiles(m.fx, moveOld); len(left) != 6 {
			t.Fatalf("a failed copy deleted sources: %v left", left)
		}

		failOn("delete", moveOld+"cards/hidden.md")
		if out := m.maintain(); out.Kind != workdomain.OutcomeFailed {
			t.Fatalf("maintain with a failed delete = %+v, want failed", out)
		}
		if left := upgradeFiles(m.fx, moveOld); len(left) == 0 || len(left) == 6 {
			t.Fatalf("after a failed delete %v are left, want some", left)
		}

		failOn("", "")
		if out := m.maintain(); out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("maintain after the failures = %+v", out)
		}
		m.wantMoved()
	})
}

// On the desktop's disk the move leaves no old directory behind, and the
// summary's baseline (a content hash there) holds across the copy.
func TestGlobalMoveOnLocalDiskRemovesTheOldDirectory(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		root := filepath.Join(t.TempDir(), "memories")
		local := newTestLocalTree(t, db, root)
		var err error
		_ = err
		must(t, "local root", err)
		f := newFxWith(t, db, func(d app.Deps) app.Deps { d.Tree = local; return d })
		f.enable(true)
		card, err := domain.FormatCard(editCard("c-a"))
		must(t, "format card", err)
		must(t, "write card", treeWrite(f.ctx(), local, f.owner, moveOld+"cards/a.md", card, ""))
		summary := domain.RenderSummary([]domain.CardEntry{{RelPath: moveOld + "cards/a.md", Card: editCard("c-a")}},
			domain.SummaryMaxTokens, domain.SummaryMaxLines)
		must(t, "write summary", treeWrite(f.ctx(), local, f.owner, moveOld+"summary.md", []byte(summary), ""))
		_, tok, err := local.Read(f.ctx(), f.owner, moveOld+"summary.md")
		must(t, "read summary", err)
		f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			return r.V2.SaveSummaryState(f.owner, domain.DefaultScopeID, 0, domain.SummaryStatePatch{
				Tokens:    map[string]string{moveOld + "summary.md": tok},
				Summaries: map[string]string{moveOld + "summary.md": summary},
			})
		})

		m := &moveFx{fx: f}
		if out := m.maintain(); out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("maintain = %+v", out)
		}
		if _, err := os.Stat(filepath.Join(root, domain.LegacyGlobalDir)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("old directory on disk: %v", err)
		}
		got, tok, err := local.Read(f.ctx(), f.owner, domain.GlobalSummaryRelPath)
		must(t, "read moved summary", err)
		if !editLinked(string(got), moveNew+"cards/a.md") {
			t.Fatalf("moved summary:\n%s", got)
		}
		diffs, _, err := f.svc.AbsorbManualEdits(f.ctx(), f.owner, domain.DefaultScopeID, f.state().ResetEpoch)
		must(t, "absorb", err)
		if len(diffs) != 0 {
			t.Fatalf("the move reads as an owner's edit: %v", diffs)
		}
		editRefresh(f, domain.GlobalSectionID)
		if st := f.state(); st.LastTokens[domain.GlobalSummaryRelPath] != tok || st.LastGeneratedSummaries[domain.GlobalSummaryRelPath] != string(got) {
			t.Fatalf("baseline does not match the moved summary: %+v", st)
		}
	})
}

// An owner's edits to the old summary that no pass absorbed yet survive the
// move as they were: a link the owner removed hides its card at the new
// path, and an inline change still reaches the librarian, now as an edit of
// global/summary.md.
func TestGlobalMoveKeepsPendingSummaryEdits(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		m := newMoveFx(t, db)
		old, _ := m.file(moveOld + "summary.md")
		edited := strings.Replace(editDropLink(m.fx, old, moveOld+"cards/b.md"), "- Likes green tea", "- Likes black tea", 1)
		m.putFile(moveOld+"summary.md", []byte(edited))

		if out := m.cleanup(app.Task{}); out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("cleanup = %+v", out)
		}
		if left := upgradeFiles(m.fx, moveOld); len(left) != 0 {
			t.Fatalf("left in the old directory: %v", left)
		}
		diffs := editAbsorb(m.fx)
		if len(diffs) != 1 || !strings.Contains(diffs[0], "--- a/"+domain.GlobalSummaryRelPath+"\n+++ b/"+domain.GlobalSummaryRelPath) ||
			!strings.Contains(diffs[0], "black tea") || !strings.Contains(diffs[0], moveNew+"cards/b.md") || strings.Contains(diffs[0], domain.LegacyGlobalDir) {
			t.Fatalf("explicit diffs = %q, want unified diff of the owner's change to the global summary", diffs)
		}
		if moveHiddenFlags(m.t, m.db, m.owner, domain.DefaultScopeID)[moveNew+"cards/b.md"] {
			t.Fatal("absorb must not prematurely hide a card before the librarian runs")
		}
		sum := editSummary(m.fx, domain.GlobalSummaryRelPath)
		if !editLinked(sum, moveNew+"cards/a.md") || editLinked(sum, moveNew+"cards/b.md") || strings.Contains(sum, moveOld) {
			t.Fatalf("global summary after the move:\n%s", sum)
		}
	})
}

// A cleanup job before the first maintenance pass settles the legacy global
// directory layout first, moving _global/ into global/ before maintenance runs.
func TestCleanupBeforeFirstMaintenanceSettlesGlobalDir(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		m := newMoveFx(t, db)
		if out := m.cleanup(app.Task{}); out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("cleanup = %+v", out)
		}
		if left := upgradeFiles(m.fx, moveOld); len(left) != 0 {
			t.Fatalf("cleanup left files in legacy global dir: %v", left)
		}
		if out := m.maintain(); out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("maintain = %+v", out)
		}
		m.wantMoved()
	})
}

// After a rollback the previous release writes the old directory again, and
// the next pass moves what it wrote; a file the move already put at its new
// path wins over a later one at the old path.
func TestGlobalMoveAgainAfterARollback(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		m := newMoveFx(t, db)
		if out := m.maintain(); out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("maintain = %+v", out)
		}
		m.wantMoved()

		// The previous release bridges the legacy summary into the old
		// directory again, with its baseline, and writes a card there.
		m.putFile(moveOld+"summary.md", []byte("The legacy summary.\n"))
		m.putCard(moveOld+"cards/new.md", editCard("c-new"))
		_, tok, err := m.clouds.Read(m.ctx(), m.owner, moveOld+"summary.md")
		must(t, "read bridged summary", err)
		st := m.state()
		tokens, sums := maps.Clone(st.LastTokens), maps.Clone(st.LastGeneratedSummaries)
		tokens[moveOld+"summary.md"], sums[moveOld+"summary.md"] = tok, "The legacy summary.\n"
		m.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			return r.V2.SaveSummaryState(m.owner, domain.DefaultScopeID, st.ResetEpoch, domain.SummaryStatePatch{
				Tokens:    tokens,
				Summaries: sums,
			})
		})

		if out := m.maintain(); out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("maintain after the rollback = %+v", out)
		}
		upgradeCard(m.fx, moveNew+"cards/new.md")
		m.wantMoved()
	})
}

// With a legacy note still to import, the global cards keep their existing
// memory_vectors rows re-keyed to the new paths (no legacy paths remain).
func TestGlobalMoveKeepsVectorsAcrossALegacyImport(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		m := newMoveFx(t, db)
		m.putFile("extensions/ad_hoc/notes/n.md", []byte("A note from the old release.\n"))
		if out := m.maintain(); out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("maintain = %+v", out)
		}
		vecs := moveVectors(t, m.db, m.owner, domain.DefaultScopeID)
		if vecs[moveNew+"cards/a.md"] != domain.GlobalSectionID {
			t.Fatalf("vectors = %v, want %scards/a.md in the global section", vecs, moveNew)
		}
		for p := range vecs {
			if strings.HasPrefix(p, moveOld) {
				t.Fatalf("vector still keyed by %s", p)
			}
		}
	})
}
