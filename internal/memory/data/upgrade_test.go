package data_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/app"
	memorydata "github.com/mochyai/mochy/internal/memory/data"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

const (
	upgradeMemoryMD = "MEMORY.md"
	upgradeNoteA    = domain.NotesDir + "/groceries.md"
)

type fakeSeedSource struct {
	files []app.SeedFile
}

func (s *fakeSeedSource) ReadAll(context.Context, kernel.OwnerID) ([]app.SeedFile, error) {
	return slices.Clone(s.files), nil
}

func upgradeEnqueueLegacy(f *fx, kind workdomain.KindName, payload map[string]any) {
	f.t.Helper()
	b, err := json.Marshal(payload)
	must(f.t, "encode legacy payload", err)
	must(f.t, "enqueue legacy", f.db.InTx(f.ctx(), func(ctx context.Context, tx store.Tx) error {
		_, _, err := f.queue.EnqueueTx(ctx, tx, workapp.EnqueueReq{
			Kind:    kind,
			Key:     workdomain.DedupeKey(string(f.owner) + "/" + uniq()),
			Payload: b,
			Due:     f.clock.Now(),
		})
		return err
	}))
}

func upgradeDrain(f *fx, kind workdomain.KindName) {
	f.t.Helper()
	out, ok := f.run(kind)
	if !ok || out.Kind != workdomain.OutcomeSucceeded {
		f.t.Fatalf("drain %s = (%+v, ok=%v), want succeeded", kind, out, ok)
	}
	if live := f.live(kind); len(live) != 0 {
		f.t.Fatalf("%s items still live after drain: %d", kind, len(live))
	}
}

func upgradeCursor(f *fx, b kernel.BranchID) (domain.Cursor, bool) {
	f.t.Helper()
	var (
		c  domain.Cursor
		ok bool
	)
	f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) (err error) {
		c, ok, err = r.V2.GetCursor(f.owner, domain.DefaultScopeID, b)
		return err
	})
	return c, ok
}

// A queued legacy item hands its session to memory_cursors due now and
// schedules maintenance now, whichever legacy kind carried it.
func TestUpgradeDrainLegacyHandsBranchToCursors(t *testing.T) {
	t.Parallel()
	for _, kind := range []workdomain.KindName{app.KindGenerate, app.KindStage1, app.KindConsolidate} {
		t.Run(string(kind), func(t *testing.T) {
			runMatrix(t, func(t *testing.T, db store.DB) {
				f := newFx(t, db)
				upgradeEnqueueLegacy(f, kind, map[string]any{
					"owner": string(f.owner), "epoch": 0, "branch": "b-live", "thread": "src-1", "watermark": 12,
				})
				upgradeDrain(f, kind)

				c, ok := upgradeCursor(f, "b-live")
				if !ok || c.Closed || c.DueAt == nil || c.DueAt.After(f.clock.Now()) {
					t.Fatalf("cursor = %+v (found %v), want due now", c, ok)
				}
				if _, ok := f.claim(app.KindMaintain); !ok {
					t.Fatal("no maintenance due after draining the legacy item")
				}
			})
		})
	}
}

// A legacy item without a session still schedules maintenance now.
func TestUpgradeDrainLegacyWithoutBranchSchedulesMaintenance(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		upgradeEnqueueLegacy(f, app.KindConsolidate, map[string]any{"owner": string(f.owner), "epoch": 0, "wake": true})
		upgradeDrain(f, app.KindConsolidate)
		if _, ok := f.claim(app.KindMaintain); !ok {
			t.Fatal("no maintenance due after draining the legacy item")
		}
	})
}

// Queued pre-upgrade KindRefresh, KindReset, and KindPostRun items drain cleanly.
func TestUpgradeDrainHistoricalV2Kinds(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		f.enable(true)
		upgradeEnqueueLegacy(f, app.KindRefresh, map[string]any{"owner": string(f.owner), "epoch": 0})
		upgradeDrain(f, app.KindRefresh)
		upgradeEnqueueLegacy(f, app.KindReset, map[string]any{"owner": string(f.owner), "epoch": 0})
		upgradeDrain(f, app.KindReset)
		upgradeEnqueueLegacy(f, app.KindPostRun, map[string]any{"owner": string(f.owner), "epoch": 0, "first_enable": true})
		upgradeDrain(f, app.KindPostRun)
		if _, ok := f.claim(app.KindMaintain); !ok {
			t.Fatal("KindPostRun(first_enable) did not schedule KindMaintain")
		}
	})
}

// EnsureSeeded imports only unconsolidated, non-disabled stage-1 outputs plus
// legacy MEMORY.md, memory_summary.md (pinned), and ad-hoc notes, and respects
// memory_migrated tombstones so deleted migrated cards are never resurrected.
func TestUpgradeSeedStage1FilteringAndTombstones(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		seed := &fakeSeedSource{files: []app.SeedFile{
			{RelPath: upgradeMemoryMD, Data: []byte("# Long term\n- likes green tea\n"), ModTime: start},
			{RelPath: upgradeNoteA, Data: []byte("remember the oat milk\n"), ModTime: start},
			{RelPath: domain.SummaryFile, Data: []byte("User prefers Go.\n"), ModTime: start},
		}}
		f := newFxWith(t, db, func(d app.Deps) app.Deps {
			d.Cards = app.NewCardService(app.CardServiceDeps{
				DB: db, Bind: d.Bind, BindRead: d.BindRead, Work: d.Work, Seed: seed, Clock: d.Clock,
			})
			return d
		})
		f.enable(true)

		// Seed legacy memory_threads + memory_stage1_outputs.
		f.inTx(func(_ context.Context, tx store.Tx, _ app.Repos) error {
			q := query.Of(tx)
			o := string(f.owner)
			for _, row := range []struct {
				br, src, mode string
			}{
				{"b-pol", "src-pol", "polluted"},
				{"b-off", "src-off", "disabled"},
			} {
				if _, err := q.Exec(`INSERT INTO memory_threads (owner, branch, source, mode, delegate) VALUES (?, ?, ?, ?, ?)`,
					o, row.br, row.src, row.mode, false); err != nil {
					return err
				}
			}
			for _, out := range []struct {
				tid, sum string
				upd      int64
				sel      int64
				selUpd   *int64
			}{
				{"taken", "already in MEMORY.md", 100, 1, new(int64(100))},
				{"regenerated", "newer than its selection", 200, 1, new(int64(50))},
				{"src-pol", "from a historically polluted session", 300, 0, nil},
				{"src-off", "from a disabled session", 400, 0, nil},
			} {
				if _, err := q.Exec(`INSERT INTO memory_stage1_outputs
(owner, thread_id, source_updated_at, raw_memory, rollout_summary, generated_at, selected_for_phase2, selected_for_phase2_source_updated_at)
VALUES (?, ?, ?, '', ?, 1700000000, ?, ?)`,
					o, out.tid, out.upd, out.sum, out.sel, out.selUpd); err != nil {
					return err
				}
			}
			return nil
		})

		must(t, "EnsureSeeded", f.cards.EnsureSeeded(f.ctx(), f.owner, domain.DefaultScopeID))

		var s1Bodies []string
		f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			cards, err := r.V2.ListCards(f.owner, domain.DefaultScopeID, "")
			must(t, "list cards", err)
			for _, c := range cards {
				if strings.HasPrefix(c.RelPath, domain.GlobalCardsPrefix+"legacy-s1-") {
					s1Bodies = append(s1Bodies, strings.TrimSpace(c.Body))
				}
			}
			return nil
		})
		slices.Sort(s1Bodies)
		wantS1 := []string{"from a historically polluted session", "newer than its selection"}
		if !slices.Equal(s1Bodies, wantS1) {
			t.Fatalf("seeded stage-1 outputs = %q, want %q", s1Bodies, wantS1)
		}

		// Delete migrated legacy-memory.md, force seeded=false (simulating re-seed),
		// and verify memory_migrated tombstone prevents resurrection!
		rec, ok := f.getCard(domain.GlobalCardsPrefix + "legacy-memory.md")
		if !ok {
			t.Fatal("legacy-memory.md not seeded")
		}
		must(t, "delete legacy-memory", f.cards.Delete(f.ctx(), app.DeleteCardReq{
			Owner: f.owner, RelPath: rec.RelPath, ExpectedHash: rec.ContentHash,
		}))
		f.inTx(func(_ context.Context, tx store.Tx, _ app.Repos) error {
			_, err := query.Of(tx).Exec(`UPDATE memory_state SET seeded = ? WHERE owner = ?`, false, string(f.owner))
			return err
		})
		must(t, "re-seed", f.cards.EnsureSeeded(f.ctx(), f.owner, domain.DefaultScopeID))
		if _, ok := f.getCard(domain.GlobalCardsPrefix + "legacy-memory.md"); ok {
			t.Fatal("deleted migrated legacy-memory.md was resurrected despite memory_migrated tombstone")
		}

		// Verify pinned legacy-summary.md was seeded.
		sumCard, ok := f.getCard(domain.GlobalCardsPrefix + "legacy-summary.md")
		if !ok || !sumCard.Pinned {
			t.Fatalf("legacy-summary.md = (%+v, ok=%v), want pinned", sumCard, ok)
		}
		_ = memorydata.Migrations
	})
}
