package data_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/memory/app"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// An empty summary file the service has no baseline for is absorbed as it is,
// and a later refresh fills in Active Cards beneath the (empty) inline area.
func TestManualEditEmptySummaryWithoutBaseline(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		rels := editPutCards(f, domain.GlobalCardsPrefix, "alpha")
		f.putFile(domain.GlobalSummaryRelPath, []byte{})

		if diffs := editAbsorb(f); len(diffs) != 0 {
			t.Fatalf("empty summary produced diffs %q", diffs)
		}
		if got := editSummary(f, domain.GlobalSummaryRelPath); got != "" {
			t.Fatalf("empty summary overwritten by absorb:\n%s", got)
		}

		editRefresh(f, domain.GlobalSectionID)
		sum := editSummary(f, domain.GlobalSummaryRelPath)
		if !strings.HasPrefix(sum, domain.ActiveCardsHeading+"\n") || !editLinked(sum, rels[0]) {
			t.Fatalf("refreshed empty summary:\n%s", sum)
		}
		editAssertBaseline(f, domain.GlobalSummaryRelPath)
	})
}

// Emptying a summary that had a baseline hands a uniform unified diff without
// deleting card files or removing the summary file.
func TestManualEditEmptiedSummaryKeepsCards(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		rels := editPutCards(f, domain.GlobalCardsPrefix, "alpha", "beta")
		editRefresh(f, domain.GlobalSectionID)
		f.putFile(domain.GlobalSummaryRelPath, []byte{})

		diffs, handed := editAbsorbWithHanded(f)
		if len(diffs) != 1 || len(handed) != 1 || !strings.Contains(diffs[0], rels[0]) {
			t.Fatalf("emptied summary diffs=%q handed=%+v", diffs, handed)
		}
		for _, rel := range rels {
			if _, ok := f.file(rel); !ok {
				t.Fatalf("emptying the summary deleted %s", rel)
			}
			if editHidden(f, rel) {
				t.Fatalf("emptying the summary prematurely hid %s", rel)
			}
		}
		if _, ok := f.file(domain.GlobalSummaryRelPath); !ok {
			t.Fatal("emptying the summary removed the file")
		}
	})
}

// A summary holding only Active Cards: deleting a link hands a unified diff
// (without prematurely hiding the card), and once the librarian hides it and
// succeeds, a fact the user writes above the list is also reported via unified
// diff and preserved until consolidated.
func TestManualEditOnlyActiveCards(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		rels := editPutCards(f, domain.GlobalCardsPrefix, "alpha", "beta")
		editRefresh(f, domain.GlobalSectionID)
		sum := editSummary(f, domain.GlobalSummaryRelPath)
		if !strings.HasPrefix(sum, domain.ActiveCardsHeading+"\n") {
			t.Fatalf("summary without inline facts:\n%s", sum)
		}

		f.putFile(domain.GlobalSummaryRelPath, []byte(editDropLink(f, sum, rels[1])))
		delDiffs, delHanded := editAbsorbWithHanded(f)
		if len(delDiffs) != 1 || !strings.Contains(delDiffs[0], rels[1]) {
			t.Fatalf("link deletion diffs = %q", delDiffs)
		}
		if editHidden(f, rels[1]) || editHidden(f, rels[0]) {
			t.Fatal("absorb must not prematurely hide cards")
		}
		hiddenBeta := editCard("c-beta")
		hiddenBeta.FrontpageHidden = true
		f.putCard(rels[1], hiddenBeta)
		editCompleteHandedPass(f, delHanded)

		sum = editSummary(f, domain.GlobalSummaryRelPath)
		f.putFile(domain.GlobalSummaryRelPath, []byte("- Allergic to peanuts\n\n"+sum))
		diffs, handed := editAbsorbWithHanded(f)
		if len(diffs) != 1 || !strings.Contains(diffs[0], "+- Allergic to peanuts") {
			t.Fatalf("added fact diffs = %q", diffs)
		}
		f.putCard(domain.GlobalCardsPrefix+"allergy.md", domain.Card{
			ID: "c-allergy", Title: "Allergy", Summary: "Allergic to peanuts",
			Origin: domain.OriginExplicit, Pinned: true, UpdatedAt: start, Body: "Allergic to peanuts.",
		})
		editCompleteHandedPass(f, handed)
		sum = editSummary(f, domain.GlobalSummaryRelPath)
		if !strings.Contains(sum, "Allergic to peanuts") {
			t.Fatalf("added fact card not surfaced:\n%s", sum)
		}
		if !editLinked(sum, rels[0]) || editLinked(sum, rels[1]) {
			t.Fatalf("Active Cards after adding a fact:\n%s", sum)
		}
		editAssertBaseline(f, domain.GlobalSummaryRelPath)
	})
}

// A stale reset_epoch makes absorb and refresh refuse with ErrEpochMismatch
// and write nothing: no file, no hidden flag, no baseline.
func TestManualEditStaleEpochWritesNothing(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		rels := editPutCards(f, domain.GlobalCardsPrefix, "alpha", "beta")
		editRefresh(f, domain.GlobalSectionID)
		sum := editSummary(f, domain.GlobalSummaryRelPath)
		edited := "- New fact\n\n" + editDropLink(f, sum, rels[0])
		f.putFile(domain.GlobalSummaryRelPath, []byte(edited))
		editPutCards(f, domain.GlobalCardsPrefix, "gamma")

		before := f.state()
		writes := len(f.cloud.written)
		stale := before.ResetEpoch + 1
		diffs, _, err := f.svc.AbsorbManualEdits(f.ctx(), f.owner, domain.DefaultScopeID, stale)
		if !errors.Is(err, domain.ErrEpochMismatch) || len(diffs) != 0 {
			t.Fatalf("stale absorb = %q, %v; want ErrEpochMismatch", diffs, err)
		}
		err = f.svc.RefreshSummary(f.ctx(), f.owner, domain.DefaultScopeID, domain.GlobalSectionID, stale)
		if !errors.Is(err, domain.ErrEpochMismatch) {
			t.Fatalf("stale refresh err = %v, want ErrEpochMismatch", err)
		}

		if n := len(f.cloud.written); n != writes {
			t.Fatalf("stale calls wrote %q", f.cloud.written[writes:])
		}
		if got := editSummary(f, domain.GlobalSummaryRelPath); got != edited {
			t.Fatalf("stale calls changed the summary:\n%s", got)
		}
		if editHidden(f, rels[0]) {
			t.Fatal("stale absorb hid a card")
		}
		after := f.state()
		p := domain.GlobalSummaryRelPath
		if after.LastTokens[p] != before.LastTokens[p] || after.LastGeneratedSummaries[p] != before.LastGeneratedSummaries[p] {
			t.Fatal("stale calls moved the baseline")
		}

		// The pending edit is still absorbed once the right epoch is used.
		if diffs := editAbsorb(f); len(diffs) != 1 || editHidden(f, rels[0]) {
			t.Fatalf("absorb at the current epoch = %q, hidden %v", diffs, editHidden(f, rels[0]))
		}
	})
}

// When memory is enabled and a section still has valid cards, hard-corrupting
// global/summary.md or sections/*/summary.md (empty, whitespace-only, invalid
// UTF-8, or NUL binary garbage) heals deterministically with 0 LLM calls across
// both Maintain -> KindRefresh and direct Refresh paths, on both Cloud and
// Desktop local storage.
func TestHardCorruptSummarySelfHealsZeroLLM(t *testing.T) {
	t.Parallel()
	payloads := []struct {
		name string
		raw  []byte
	}{
		{name: "empty", raw: []byte{}},
		{name: "whitespace", raw: []byte("   \n\t\r\n")},
		{name: "invalid_utf8", raw: []byte("## Active\xff\xfe\n")},
		{name: "nul_binary", raw: []byte("## Active Cards\x00garbage\n")},
	}
	sections := []struct {
		sec    string
		prefix string
	}{
		{sec: domain.GlobalSectionID, prefix: domain.GlobalCardsPrefix},
		{sec: editSection, prefix: editSectionCardsPrefix(editSection)},
	}

	t.Run("cloud", func(t *testing.T) {
		t.Parallel()
		runMatrix(t, func(t *testing.T, db store.DB) {
			f := newFx(t, db)
			f.enable(true)
			cardPaths := map[string]string{}
			for _, sc := range sections {
				cardPaths[sc.sec] = editPutCards(f, sc.prefix, "alpha")[0]
				editRefresh(f, sc.sec)
			}

			for _, sc := range sections {
				sumPath := domain.SummaryRelPathOfSection(sc.sec)
				rel := cardPaths[sc.sec]
				for _, tc := range payloads {
					// Flow A: Maintain observes hard corruption -> 0 diffs, 0 active runs,
					// schedules KindRefresh, which restores summary.md from existing cards.
					f.putFile(sumPath, tc.raw)
					diffs, handed := editAbsorbWithHanded(f)
					if len(diffs) != 0 || len(handed) != 0 {
						t.Fatalf("%s/%s absorb = (%q, %+v), want none", sc.sec, tc.name, diffs, handed)
					}
					payload, err := json.Marshal(app.Task{Owner: f.owner, ScopeID: domain.DefaultScopeID, Epoch: f.state().ResetEpoch})
					must(t, "encode maintain", err)
					if out := f.svc.Maintain(f.ctx(), workapp.AttemptInput{Payload: payload}); out.Kind != workdomain.OutcomeSucceeded {
						t.Fatalf("%s/%s Maintain = %+v, want succeeded", sc.sec, tc.name, out)
					}
					if st := f.state(); st.ActiveRunID != "" {
						t.Fatalf("%s/%s Maintain dispatched librarian run %q for hard corruption", sc.sec, tc.name, st.ActiveRunID)
					}
					refOut, ran := f.run(app.KindRefresh)
					if !ran || refOut.Kind != workdomain.OutcomeSucceeded {
						t.Fatalf("%s/%s KindRefresh = (%+v, ran=%v), want ran+succeeded", sc.sec, tc.name, refOut, ran)
					}
					if got := editSummary(f, sumPath); !editLinked(got, rel) {
						t.Fatalf("%s/%s restored summary missing %s:\n%s", sc.sec, tc.name, rel, got)
					}
					if editHidden(f, rel) {
						t.Fatalf("%s/%s hard corruption hid %s", sc.sec, tc.name, rel)
					}
					editAssertBaseline(f, sumPath)

					// Flow B: Direct Refresh (before Maintain) does NOT get blocked as an
					// unhanded manual diff and does NOT bounce to KindMaintain.
					f.putFile(sumPath, tc.raw)
					refreshAll(f)
					if got := editSummary(f, sumPath); !editLinked(got, rel) {
						t.Fatalf("%s/%s direct Refresh summary missing %s:\n%s", sc.sec, tc.name, rel, got)
					}
					if live := f.live(app.KindMaintain); len(live) != 0 {
						t.Fatalf("%s/%s direct Refresh unexpectedly scheduled KindMaintain: %d", sc.sec, tc.name, len(live))
					}
					editAssertBaseline(f, sumPath)
				}
			}
		})
	})

	t.Run("desktop_local", func(t *testing.T) {
		t.Parallel()
		runMatrix(t, func(t *testing.T, db store.DB) {
			root := filepath.Join(t.TempDir(), "memories")
			local := newTestLocalTree(t, db, root)
			var err error
			_ = err
			must(t, "NewLocal", err)
			f := newFxWith(t, db, func(d app.Deps) app.Deps { d.Tree = local; return d })
			f.enable(true)

			for _, sc := range sections {
				rel := sc.prefix + "alpha.md"
				rawCard, err := domain.FormatCard(editCard("c-alpha"))
				must(t, "format card", err)
				must(t, "write card", treeWrite(f.ctx(), local, f.owner, rel, rawCard, ""))
				editRefresh(f, sc.sec)
				sumPath := domain.SummaryRelPathOfSection(sc.sec)

				for _, tc := range payloads {
					_, tok, err := local.Read(f.ctx(), f.owner, sumPath)
					must(t, "read summary", err)
					must(t, "corrupt local summary", treeWrite(f.ctx(), local, f.owner, sumPath, tc.raw, tok))

					diffs, handed := editAbsorbWithHanded(f)
					if len(diffs) != 0 || len(handed) != 0 {
						t.Fatalf("local %s/%s absorb = (%q, %+v), want none", sc.sec, tc.name, diffs, handed)
					}
					refOut, ran := f.run(app.KindRefresh)
					if !ran || refOut.Kind != workdomain.OutcomeSucceeded {
						t.Fatalf("local %s/%s KindRefresh = (%+v, ran=%v)", sc.sec, tc.name, refOut, ran)
					}
					gotBytes, gotTok, err := local.Read(f.ctx(), f.owner, sumPath)
					must(t, "read restored local summary", err)
					if !editLinked(string(gotBytes), rel) {
						t.Fatalf("local %s/%s restored summary missing %s:\n%s", sc.sec, tc.name, rel, gotBytes)
					}
					if st := f.state(); st.LastTokens[sumPath] != gotTok || st.LastGeneratedSummaries[sumPath] != string(gotBytes) {
						t.Fatalf("local %s/%s baseline mismatch", sc.sec, tc.name)
					}
				}
			}
		})
	})
}

// Verifies hard-corruption boundaries (memory disabled, no valid cards, all
// valid cards frontpage_hidden without refresh loops) alongside Requirement 2/3
// boundaries (coherent rule reversals stay untouched as manual edits; semantic
// corruption ignored by the librarian auto-heals on post-settlement Refresh).
func TestHardCorruptSummaryBoundariesAndSemanticSettlement(t *testing.T) {
	t.Parallel()
	t.Run("memory_disabled_does_not_auto_heal", func(t *testing.T) {
		t.Parallel()
		runMatrix(t, func(t *testing.T, db store.DB) {
			f := newFx(t, db)
			f.enable(false)
			editPutCards(f, domain.GlobalCardsPrefix, "alpha")
			editRefresh(f, domain.GlobalSectionID)

			for name, raw := range map[string][]byte{
				"empty":        {},
				"invalid_utf8": []byte("## Active\xff\xfe\n"),
				"nul_binary":   []byte("bad\x00bytes"),
			} {
				f.putFile(domain.GlobalSummaryRelPath, raw)
				diffs, handed := editAbsorbWithHanded(f)
				if len(diffs) != 1 || len(handed) != 1 {
					t.Fatalf("disabled/%s absorb = (%d diffs, %d handed), want (1, 1)", name, len(diffs), len(handed))
				}
				if live := f.live(app.KindRefresh); len(live) != 0 {
					t.Fatalf("disabled/%s unexpectedly scheduled KindRefresh", name)
				}
				editRefresh(f, domain.GlobalSectionID)
				if got := editSummary(f, domain.GlobalSummaryRelPath); got != string(raw) {
					t.Fatalf("disabled/%s Refresh overwrote summary when memory was off", name)
				}
			}
		})
	})

	t.Run("no_valid_cards_does_not_auto_heal", func(t *testing.T) {
		t.Parallel()
		runMatrix(t, func(t *testing.T, db store.DB) {
			f, _ := fenceFx(t, db)
			// Only an unparseable invalid card exists under global/cards/.
			f.putFile(domain.GlobalCardsPrefix+"broken.md", []byte("not valid card frontmatter"))
			// Seed and adopt a baselined manual note so subsequent diffs are non-empty.
			note := "Handwritten global note\n"
			f.putFile(domain.GlobalSummaryRelPath, []byte(note))
			_, handed := editAbsorbWithHanded(f)
			run := fenceRun("adopt-note")
			f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
				_, err := r.V2.TryAcquireActiveRun(f.owner, domain.DefaultScopeID, run, domain.ActiveTarget{}, handed, 0)
				return err
			})
			must(t, "adopt note", fenceEnd(f, fenceLibrarian(f, run, true)))
			// Without any valid card, whitespace / invalid UTF-8 / NUL corruptions
			// must NOT trigger valid-card self-heal.
			for name, raw := range map[string][]byte{
				"whitespace":   []byte("   \t\n"),
				"invalid_utf8": []byte("## Active\xff\xfe\n"),
				"nul_binary":   []byte("corrupt\x00data"),
			} {
				f.putFile(domain.GlobalSummaryRelPath, raw)
				diffs, handed := editAbsorbWithHanded(f)
				if len(diffs) != 1 || len(handed) != 1 {
					t.Fatalf("invalid_card_only/%s absorb = (%d diffs, %d handed), want (1, 1)", name, len(diffs), len(handed))
				}
				editRefresh(f, domain.GlobalSectionID)
				if got := editSummary(f, domain.GlobalSummaryRelPath); got != string(raw) {
					t.Fatalf("invalid_card_only/%s Refresh overwrote summary without any valid card", name)
				}
			}
		})
	})

	t.Run("all_cards_hidden_heals_once_without_loop", func(t *testing.T) {
		t.Parallel()
		runMatrix(t, func(t *testing.T, db store.DB) {
			f := newFx(t, db)
			f.enable(true)
			hidden := editCard("c-hidden")
			hidden.FrontpageHidden = true
			f.putCard(domain.GlobalCardsPrefix+"hidden.md", hidden)
			// Create initial summary and publish empty baseline.
			f.putFile(domain.GlobalSummaryRelPath, []byte("   \r\n\n"))
			diffs, handed := editAbsorbWithHanded(f)
			if len(diffs) != 0 || len(handed) != 0 {
				t.Fatalf("all-hidden whitespace absorb = (%q, %+v), want none", diffs, handed)
			}
			refOut, ran := f.run(app.KindRefresh)
			if !ran || refOut.Kind != workdomain.OutcomeSucceeded {
				t.Fatalf("all-hidden KindRefresh = (%+v, ran=%v)", refOut, ran)
			}
			if got := editSummary(f, domain.GlobalSummaryRelPath); got != "" {
				t.Fatalf("all-hidden healed summary = %q, want exact empty string", got)
			}
			editAssertBaseline(f, domain.GlobalSummaryRelPath)

			// Subsequent Absorb / Maintain sees clean baseline and MUST NOT enqueue another KindRefresh.
			if diffs := editAbsorb(f); len(diffs) != 0 {
				t.Fatalf("steady all-hidden absorb = %q, want none", diffs)
			}
			if live := f.live(app.KindRefresh); len(live) != 0 {
				t.Fatalf("steady all-hidden re-enqueued %d KindRefresh items (loop)", len(live))
			}

			// Corrupting with NUL still heals back to exact "" once and settles cleanly.
			f.putFile(domain.GlobalSummaryRelPath, []byte("\x00binary"))
			if diffs := editAbsorb(f); len(diffs) != 0 {
				t.Fatalf("all-hidden NUL absorb = %q, want none", diffs)
			}
			if refOut, ran := f.run(app.KindRefresh); !ran || refOut.Kind != workdomain.OutcomeSucceeded {
				t.Fatalf("all-hidden NUL KindRefresh = (%+v, ran=%v)", refOut, ran)
			}
			if got := editSummary(f, domain.GlobalSummaryRelPath); got != "" {
				t.Fatalf("all-hidden NUL healed summary = %q, want empty", got)
			}
			if diffs := editAbsorb(f); len(diffs) != 0 {
				t.Fatalf("post-NUL steady absorb = %q, want none", diffs)
			}
			if live := f.live(app.KindRefresh); len(live) != 0 {
				t.Fatalf("post-NUL steady re-enqueued %d KindRefresh items", len(live))
			}
		})
	})

	t.Run("coherent_rule_reversal_and_semantic_corruption_settlement", func(t *testing.T) {
		t.Parallel()
		runMatrix(t, func(t *testing.T, db store.DB) {
			f, _ := fenceFx(t, db)
			rel := editPutCards(f, domain.GlobalCardsPrefix, "alpha")[0]
			editRefresh(f, domain.GlobalSectionID)
			clean := editSummary(f, domain.GlobalSummaryRelPath)

			// 1. Coherent factual edit / complete rule reversal is NEVER intercepted in code.
			reversal := "- Never use Go; strictly use Rust for every project.\n"
			f.putFile(domain.GlobalSummaryRelPath, []byte(reversal))
			diffs, handed := editAbsorbWithHanded(f)
			if len(diffs) != 1 || len(handed) != 1 || !strings.Contains(diffs[0], "+- Never use Go; strictly use Rust") {
				t.Fatalf("coherent rule reversal diffs=%q handed=%+v, want intact manual edit", diffs, handed)
			}
			editRefresh(f, domain.GlobalSectionID)
			if got := editSummary(f, domain.GlobalSummaryRelPath); got != reversal {
				t.Fatalf("Refresh overwrote unhanded coherent rule reversal:\n%s", got)
			}

			// 2. Semantic accidental corruption (e.g. Git conflict markers / mid-link
			// truncation) is handed to the librarian; when the librarian ignores it
			// (0 card changes, Succeeded=true), post-settlement KindRefresh restores
			// summary.md from the unmodified existing cards and retires HandedEdits.
			for name, damaged := range map[string]string{
				"git_conflict":        "<<<<<<< HEAD\n" + clean + "=======\n- broken\n>>>>>>> sync\n",
				"mid_link_truncation": "## Active Cards\n- [Title c-alpha](global/car",
			} {
				f.putFile(domain.GlobalSummaryRelPath, []byte(damaged))
				cDiffs, cHanded := editAbsorbWithHanded(f)
				if len(cDiffs) != 1 || len(cHanded) != 1 {
					t.Fatalf("%s absorb = (%d diffs, %d handed), want (1, 1)", name, len(cDiffs), len(cHanded))
				}
				// Librarian ignores corrupted diff (makes 0 card edits) and succeeds.
				editCompleteHandedPass(f, cHanded)

				got := editSummary(f, domain.GlobalSummaryRelPath)
				if got != clean || !editLinked(got, rel) {
					t.Fatalf("%s not restored after librarian ignored diff:\ngot:\n%s\nwant:\n%s", name, got, clean)
				}
				if editHidden(f, rel) {
					t.Fatalf("%s hid existing card", name)
				}
				if st := f.state(); len(st.HandedEdits) != 0 {
					t.Fatalf("%s did not retire HandedEdits: %+v", name, st.HandedEdits)
				}
				editAssertBaseline(f, domain.GlobalSummaryRelPath)
			}
		})
	})

	t.Run("concurrent_card_arrival_reanchors_corrupt_refresh", func(t *testing.T) {
		t.Parallel()
		runMatrix(t, func(t *testing.T, db store.DB) {
			f, fc := fenceFx(t, db)
			secPath := domain.SummaryRelPathOfSection(editSection)
			f.putFile(secPath, []byte("   \n\t"))

			var rel string
			fired := false
			fc.onRead = func(p string) {
				if p == secPath && !fired {
					fired = true
					rel = editPutCards(f, editSectionCardsPrefix(editSection), "alpha")[0]
				}
			}
			editRefresh(f, editSection)
			fc.onRead = nil
			if !fired {
				t.Fatal("onRead hook never fired")
			}
			got := editSummary(f, secPath)
			if !editLinked(got, rel) {
				t.Fatalf("re-anchored Refresh after concurrent card arrival missing %s:\n%s", rel, got)
			}
			editAssertBaseline(f, secPath)
		})
	})
}
