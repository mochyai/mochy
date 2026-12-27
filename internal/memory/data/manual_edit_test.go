package data_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/memory/app"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

// Manual edits to a markerless summary.md persist: the service tells a user's
// edit apart from its own last render only by the stored baseline (token and
// full text in memory_state), never by comment markers in the file.

const editSection = "proj"

func editCard(id string) domain.Card {
	return domain.Card{ID: id, Title: "Title " + id, Summary: "summary of " + id,
		Origin: domain.OriginBackground, UpdatedAt: start, Body: "body of " + id}
}

// editPutCards writes one card per id under prefix and returns their paths.
func editPutCards(f *fx, prefix string, ids ...string) []string {
	f.t.Helper()
	var rels []string
	for _, id := range ids {
		rel := prefix + id + ".md"
		f.putCard(rel, editCard("c-"+id))
		rels = append(rels, rel)
	}
	return rels
}

func editSectionCardsPrefix(sec string) string {
	return domain.SectionsPrefix + sec + "/" + domain.CardsSubdir + "/"
}

func editRefresh(f *fx, sec string) {
	f.t.Helper()
	must(f.t, "refresh "+sec, f.svc.RefreshSummary(f.ctx(), f.owner, domain.DefaultScopeID, sec, f.state().ResetEpoch))
}

func editAbsorb(f *fx) []string {
	f.t.Helper()
	diffs, _, err := f.svc.AbsorbManualEdits(f.ctx(), f.owner, domain.DefaultScopeID, f.state().ResetEpoch)
	must(f.t, "absorb", err)
	return diffs
}

func editAbsorbWithHanded(f *fx) ([]string, map[string]domain.HandedEdit) {
	f.t.Helper()
	diffs, handed, err := f.svc.AbsorbManualEdits(f.ctx(), f.owner, domain.DefaultScopeID, f.state().ResetEpoch)
	must(f.t, "absorb", err)
	return diffs, handed
}

// editCompleteHandedPass simulates a librarian pass that acquires the slot with
// handed, succeeds (adopting handed in RunEnded), and runs Cleanup refresh.
func editCompleteHandedPass(f *fx, handed map[string]domain.HandedEdit) {
	f.t.Helper()
	run := fenceRun("handed")
	epoch := f.state().ResetEpoch
	var acq bool
	f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) (err error) {
		acq, err = r.V2.TryAcquireActiveRun(f.owner, domain.DefaultScopeID, run, domain.ActiveTarget{}, handed, epoch)
		return err
	})
	if !acq {
		f.t.Fatal("failed to acquire slot for handed pass")
	}
	must(f.t, "handed pass end", fenceEnd(f, fenceLibrarian(f, run, true)))
	refreshAll(f)
}

// editSummary is the summary at p; the test fails when it is absent.
func editSummary(f *fx, p string) string {
	f.t.Helper()
	got, ok := f.file(p)
	if !ok {
		f.t.Fatalf("%s is absent", p)
	}
	return got
}

// editLinked reports whether summary links rel in a Markdown link.
func editLinked(summary, rel string) bool {
	return strings.Contains(summary, "]("+rel+")")
}

// editDropLink removes the Active Cards line linking rel.
func editDropLink(f *fx, summary, rel string) string {
	f.t.Helper()
	var kept []string
	dropped := false
	for line := range strings.SplitSeq(summary, "\n") {
		if strings.Contains(line, "]("+rel+")") {
			dropped = true
			continue
		}
		kept = append(kept, line)
	}
	if !dropped {
		f.t.Fatalf("no link line for %s in:\n%s", rel, summary)
	}
	return strings.Join(kept, "\n")
}

func editHidden(f *fx, rel string) bool {
	f.t.Helper()
	var hidden bool
	f.inTx(func(_ context.Context, tx store.Tx, _ app.Repos) error {
		err := query.Of(tx).QueryRow(
			`SELECT frontpage_hidden FROM memory_card_stats WHERE owner = ? AND scope_id = ? AND rel_path = ?`,
			string(f.owner), domain.DefaultScopeID, rel,
		).Scan(&hidden)
		if err == store.ErrNotFound {
			return nil
		}
		return err
	})
	return hidden
}

// editAssertBaseline requires memory_state's baseline for p to equal the file
// now on disk, both its token and its full text.
func editAssertBaseline(f *fx, p string) {
	f.t.Helper()
	body, tok, err := f.clouds.Read(f.ctx(), f.owner, p)
	must(f.t, "read "+p, err)
	st := f.state()
	if st.LastTokens[p] != tok || st.LastGeneratedSummaries[p] != string(body) {
		f.t.Fatalf("baseline for %s = (%q, %q), file = (%q, %q)", p, st.LastTokens[p], st.LastGeneratedSummaries[p], tok, body)
	}
}

func editNoMarkers(f *fx, summary string) {
	f.t.Helper()
	if strings.Contains(summary, "<!--") {
		f.t.Fatalf("summary carries comment markers:\n%s", summary)
	}
}

// Deleting an Active Cards link emits a uniform unified diff without
// prematurely mutating card stats; once the librarian marks the card
// frontpage_hidden and the handed pass succeeds, the card file stays and
// neither later refreshes nor card rewrites put the link back.
func TestManualEditLinkDeletionHidesCard(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		rels := editPutCards(f, domain.GlobalCardsPrefix, "alpha", "beta")
		editRefresh(f, domain.GlobalSectionID)
		sum := editSummary(f, domain.GlobalSummaryRelPath)
		editNoMarkers(f, sum)
		if !editLinked(sum, rels[0]) || !editLinked(sum, rels[1]) {
			t.Fatalf("baseline summary misses a card:\n%s", sum)
		}

		edited := editDropLink(f, sum, rels[0])
		f.putFile(domain.GlobalSummaryRelPath, []byte(edited))
		diffs, handed := editAbsorbWithHanded(f)
		if len(diffs) != 1 || !strings.Contains(diffs[0], rels[0]) {
			t.Fatalf("link deletion diffs = %q, want unified diff naming %s", diffs, rels[0])
		}
		if editHidden(f, rels[0]) || editHidden(f, rels[1]) {
			t.Fatal("absorb must not prematurely set frontpage_hidden before the librarian runs")
		}
		// Refresh must stay strictly read-only on an unhanded owner edit.
		editRefresh(f, domain.GlobalSectionID)
		if got := editSummary(f, domain.GlobalSummaryRelPath); got != edited {
			t.Fatalf("refresh overwrote unhanded link deletion:\n%s", got)
		}

		// Librarian processes the diff by marking alpha frontpage_hidden in its card.
		hiddenAlpha := editCard("c-alpha")
		hiddenAlpha.FrontpageHidden = true
		f.putCard(rels[0], hiddenAlpha)
		editCompleteHandedPass(f, handed)

		if _, ok := f.file(rels[0]); !ok {
			t.Fatal("hiding a link deleted the card file")
		}
		editAssertBaseline(f, domain.GlobalSummaryRelPath)

		// Later maintenance: a new card arrives, time passes; every refresh must
		// still leave the hidden card off the frontpage.
		f.advance(time.Hour)
		hiddenAlpha.UpdatedAt = f.clock.Now()
		f.putCard(rels[0], hiddenAlpha)
		gamma := editPutCards(f, domain.GlobalCardsPrefix, "gamma")[0]
		for range 3 {
			editRefresh(f, domain.GlobalSectionID)
			if diffs := editAbsorb(f); len(diffs) != 0 {
				t.Fatalf("unchanged summary produced diffs %q", diffs)
			}
			f.advance(24 * time.Hour)
		}
		sum = editSummary(f, domain.GlobalSummaryRelPath)
		editNoMarkers(f, sum)
		if editLinked(sum, rels[0]) {
			t.Fatalf("hidden card came back:\n%s", sum)
		}
		if !editLinked(sum, rels[1]) || !editLinked(sum, gamma) {
			t.Fatalf("visible cards missing:\n%s", sum)
		}
	})
}

// Editing or adding text in a summary hands consolidation one uniform unified
// diff (with at most 3 context lines per hunk, omitting distant unchanged
// lines) and leaves the user's text and the baseline alone until a librarian
// run that received handed succeeds, updates cards, adopts the handed baseline
// in RunEnded, and Cleanup rebuilds the deterministic card-only summary.
func TestManualEditInlineFactsReturnDiff(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		rels := editPutCards(f, domain.GlobalCardsPrefix, "alpha", "bravo", "charlie", "delta", "echo", "foxtrot")
		editRefresh(f, domain.GlobalSectionID)
		sum := editSummary(f, domain.GlobalSummaryRelPath)
		if !editLinked(sum, rels[0]) || !editLinked(sum, rels[5]) {
			t.Fatalf("baseline summary:\n%s", sum)
		}

		edited := "- Lives in Berlin\n- Prefers tea\n\n" + sum
		f.putFile(domain.GlobalSummaryRelPath, []byte(edited))

		diffs, handed := editAbsorbWithHanded(f)
		if len(diffs) != 1 || len(handed) != 1 {
			t.Fatalf("diffs = %q, handed = %+v, want one each", diffs, handed)
		}
		d := diffs[0]
		for _, want := range []string{"--- a/" + domain.GlobalSummaryRelPath, "+++ b/" + domain.GlobalSummaryRelPath, "+- Lives in Berlin", "+- Prefers tea"} {
			if !strings.Contains(d, want) {
				t.Fatalf("diff misses %q:\n%s", want, d)
			}
		}
		// Distant unchanged cards beyond 3 context lines are omitted from the hunk.
		if strings.Contains(d, "foxtrot") {
			t.Fatalf("unified diff included distant unchanged card beyond 3 context lines:\n%s", d)
		}

		if sum = editSummary(f, domain.GlobalSummaryRelPath); sum != edited {
			t.Fatalf("absorb rewrote an unconsolidated edit:\n%s", sum)
		}
		if again := editAbsorb(f); len(again) != 1 || again[0] != d {
			t.Fatalf("second absorb before consolidation = %q, want the same diff", again)
		}
		// Refresh without a succeeded handed pass must NOT swallow the owner edit.
		refreshAll(f)
		if sum = editSummary(f, domain.GlobalSummaryRelPath); sum != edited {
			t.Fatalf("Refresh swallowed an unhanded owner edit:\n%s", sum)
		}

		// Librarian processes the diff by creating/updating a pinned card, then succeeds.
		f.putCard(domain.GlobalCardsPrefix+"profile.md", domain.Card{
			ID: "c-profile", Title: "Profile", Summary: "Lives in Berlin, prefers tea",
			Origin: domain.OriginExplicit, Pinned: true, UpdatedAt: start, Body: "Lives in Berlin and prefers tea.",
		})
		editCompleteHandedPass(f, handed)

		sum = editSummary(f, domain.GlobalSummaryRelPath)
		editNoMarkers(f, sum)
		if !strings.Contains(sum, "Lives in Berlin, prefers tea") || !editLinked(sum, rels[0]) {
			t.Fatalf("rebuilt summary missing pinned card or alpha:\n%s", sum)
		}
		if editHidden(f, rels[0]) {
			t.Fatal("a content edit hid a card")
		}
		editAssertBaseline(f, domain.GlobalSummaryRelPath)
		if again := editAbsorb(f); len(again) != 0 {
			t.Fatalf("absorb after consolidation diffs = %q, want none", again)
		}
	})
}

// Deleting a summary file on disk is treated as a deterministic rebuild from
// cards (0 LLM calls, no cards hidden).
func TestManualEditWholeFileDeleteRegenerates(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		rels := editPutCards(f, domain.GlobalCardsPrefix, "alpha", "beta")
		editRefresh(f, domain.GlobalSectionID)
		_, tok, err := f.clouds.Read(f.ctx(), f.owner, domain.GlobalSummaryRelPath)
		must(t, "read summary", err)
		must(t, "delete summary", treeDelete(f.ctx(), f.clouds, f.owner, domain.GlobalSummaryRelPath, tok))

		diffs, handed := editAbsorbWithHanded(f)
		if len(diffs) != 0 || len(handed) != 0 {
			t.Fatalf("whole-file delete diffs = %q, handed = %+v; want none (rebuild)", diffs, handed)
		}
		editRefresh(f, domain.GlobalSectionID)

		sum := editSummary(f, domain.GlobalSummaryRelPath)
		editNoMarkers(f, sum)
		for _, rel := range rels {
			if !editLinked(sum, rel) {
				t.Fatalf("regenerated summary misses %s:\n%s", rel, sum)
			}
			if editHidden(f, rel) {
				t.Fatalf("whole-file delete hid %s", rel)
			}
		}
		editAssertBaseline(f, domain.GlobalSummaryRelPath)
	})
}

// A non-empty summary the service has no baseline for is treated uniformly as
// an owner edit from "" -> current (never silently absorbed and overwritten by
// a card-only refresh).
func TestManualEditNoBaselineAbsorbsAsIs(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		editPutCards(f, domain.GlobalCardsPrefix, "alpha")
		secRel := editPutCards(f, editSectionCardsPrefix(editSection), "delta")[0]
		const global = "# Me\n\n- Handwritten fact\n\n## Active Cards\n- [Old](global/cards/gone.md) — stale\n"
		secPath := domain.SummaryRelPathOfSection(editSection)
		const section = "Section notes only\n"
		f.putFile(domain.GlobalSummaryRelPath, []byte(global))
		f.putFile(secPath, []byte(section))

		diffs, handed := editAbsorbWithHanded(f)
		if len(diffs) != 2 || len(handed) != 2 {
			t.Fatalf("unbaselined notes diffs=%q handed=%+v, want 2 each", diffs, handed)
		}
		joined := strings.Join(diffs, "\n")
		if !strings.Contains(joined, "+- Handwritten fact") || !strings.Contains(joined, "+Section notes only") {
			t.Fatalf("unbaselined diffs missing owner text:\n%s", joined)
		}
		// Refresh must leave both unbaselined owner files untouched until handed pass succeeds.
		refreshAll(f)
		if got := editSummary(f, domain.GlobalSummaryRelPath); got != global {
			t.Fatalf("global summary overwritten:\n%s", got)
		}
		if got := editSummary(f, secPath); got != section {
			t.Fatalf("section summary overwritten:\n%s", got)
		}
		if editHidden(f, secRel) || editHidden(f, "global/cards/gone.md") {
			t.Fatal("absorbing unbaselined notes hid a card")
		}
		// After librarian writes cards for the notes and succeeds, summaries refresh cleanly.
		editCompleteHandedPass(f, handed)
		editAssertBaseline(f, domain.GlobalSummaryRelPath)
		editAssertBaseline(f, secPath)
		if again := editAbsorb(f); len(again) != 0 {
			t.Fatalf("absorb after adoption diffs = %q, want none", again)
		}
	})
}

// A section summary follows the same rules as the global one, and an edit in
// one summary leaves the other alone.
func TestManualEditSectionSummary(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		globalRels := editPutCards(f, domain.GlobalCardsPrefix, "alpha")
		rels := editPutCards(f, editSectionCardsPrefix(editSection), "delta", "epsilon")
		secPath := domain.SummaryRelPathOfSection(editSection)
		editRefresh(f, domain.GlobalSectionID)
		editRefresh(f, editSection)
		globalBefore := editSummary(f, domain.GlobalSummaryRelPath)
		sum := editSummary(f, secPath)
		if !editLinked(sum, rels[0]) || !editLinked(sum, rels[1]) || editLinked(sum, globalRels[0]) {
			t.Fatalf("section baseline links the wrong cards:\n%s", sum)
		}

		edited := "- Ships daily\n\n" + editDropLink(f, sum, rels[0])
		f.putFile(secPath, []byte(edited))
		diffs, handed := editAbsorbWithHanded(f)
		if len(diffs) != 1 || !strings.Contains(diffs[0], "--- a/"+secPath) || !strings.Contains(diffs[0], "+- Ships daily") || !strings.Contains(diffs[0], rels[0]) {
			t.Fatalf("section diffs = %q", diffs)
		}
		if editHidden(f, rels[0]) || editHidden(f, rels[1]) {
			t.Fatal("absorb must not prematurely hide section cards")
		}
		if _, ok := f.file(rels[0]); !ok {
			t.Fatal("section edit deleted the card file")
		}
		// A routine refresh leaves an edit no librarian run has seen alone.
		editRefresh(f, editSection)
		if got := editSummary(f, secPath); got != edited {
			t.Fatalf("a routine refresh rewrote an unconsolidated edit:\n%s", got)
		}
		// Librarian acts on the unified diff: hides delta and creates a pinned cadence card.
		hiddenDelta := editCard("c-delta")
		hiddenDelta.FrontpageHidden = true
		f.putCard(rels[0], hiddenDelta)
		f.putCard(editSectionCardsPrefix(editSection)+"cadence.md", domain.Card{
			ID: "c-cadence", Title: "Release Cadence", Summary: "Ships daily",
			Origin: domain.OriginExplicit, Pinned: true, UpdatedAt: start, Body: "Ships daily.",
		})
		editCompleteHandedPass(f, handed)
		sum = editSummary(f, secPath)
		editNoMarkers(f, sum)
		if !strings.Contains(sum, "Ships daily") || editLinked(sum, rels[0]) || !editLinked(sum, rels[1]) {
			t.Fatalf("refreshed section summary:\n%s", sum)
		}
		editAssertBaseline(f, secPath)
		if got := editSummary(f, domain.GlobalSummaryRelPath); got != globalBefore {
			t.Fatalf("section edit changed the global summary:\n%s", got)
		}

		// Whole-file delete of the section summary rebuilds cleanly from cards (0 diffs).
		_, tok, err := f.clouds.Read(f.ctx(), f.owner, secPath)
		must(t, "read section summary", err)
		must(t, "delete section summary", treeDelete(f.ctx(), f.clouds, f.owner, secPath, tok))
		delDiffs, delHanded := editAbsorbWithHanded(f)
		if len(delDiffs) != 0 || len(delHanded) != 0 {
			t.Fatalf("section delete diffs = %q, handed = %+v; want none", delDiffs, delHanded)
		}
		editRefresh(f, editSection)
		sum = editSummary(f, secPath)
		if editLinked(sum, rels[0]) || !editLinked(sum, rels[1]) {
			t.Fatalf("regenerated section summary:\n%s", sum)
		}
		editAssertBaseline(f, secPath)
	})
}
