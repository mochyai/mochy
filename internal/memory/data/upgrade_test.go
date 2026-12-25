package data_test

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/app"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

const (
	upgradeMemoryMD = "MEMORY.md"
	upgradeNoteA    = domain.NotesDir + "/groceries.md"
	upgradeNoteB    = domain.NotesDir + "/travel.md"
)

const legacyModePolluted = "polluted"

type legacyMemorySeed struct {
	Owner                     kernel.OwnerID
	Threads                   []app.Thread
	Outputs                   []legacyOutputSeed
	Watermarks                map[string]int64
	MaxThreadCount, NotBefore int64
	Files                     map[string][]byte
}

type legacyOutputSeed struct {
	ThreadID                string
	SourceUpdatedAt         int64
	RawMemory, Summary      string
	Slug                    *string
	GeneratedAt             int64
	UsageCount, LastUsage   *int64
	Selected                int64
	SelectedSourceUpdatedAt *int64
}

// upgradeLegacy is one owner's state as the previous release left it: an
// enabled, a historically polluted and a disabled session, two un-consolidated
// stage-1 outputs, the legacy summary, MEMORY.md and one ad-hoc note.
func upgradeLegacy(o kernel.OwnerID) legacyMemorySeed {
	slug := "deploy-notes"
	return legacyMemorySeed{
		Owner: o,
		Threads: []app.Thread{
			{Owner: o, Branch: "b-ok", Source: "s-ok-" + uniq(), Mode: app.ModeEnabled},
			{Owner: o, Branch: "b-bad", Source: "s-bad-" + uniq(), Mode: legacyModePolluted},
			{Owner: o, Branch: "b-off", Source: "s-off-" + uniq(), Mode: app.ModeDisabled, Delegate: true, Context: []string{"ctx"}},
		},
		Outputs: []legacyOutputSeed{
			{ThreadID: "thr-1", SourceUpdatedAt: 100, Summary: "Deploy with make release", Slug: &slug, GeneratedAt: 1_700_000_000},
			{ThreadID: "thr-2", SourceUpdatedAt: 200, RawMemory: "User keeps tabs over spaces", GeneratedAt: 1_700_000_100},
		},
		Watermarks:     map[string]int64{"thr-1": 100, "thr-2": 200},
		MaxThreadCount: 7, NotBefore: 1_700_000_500,
		Files: map[string][]byte{
			domain.SummaryFile: []byte("User prefers Go.\n"),
			upgradeMemoryMD:    []byte("# Long term\n- likes green tea\n"),
			upgradeNoteA:       []byte("remember the oat milk\n"),
		},
	}
}

// seedLegacyMemory writes legacy release rows and files directly for upgrade tests.
func seedLegacyMemory(f *fx, s legacyMemorySeed) {
	f.t.Helper()
	o := string(s.Owner)
	f.inTx(func(_ context.Context, tx store.Tx, r app.Repos) error {
		if err := r.State.LockUser(s.Owner); err != nil {
			return err
		}
		q := query.Of(tx)
		for _, th := range s.Threads {
			var ctxVal any
			if th.Context != nil {
				b, err := json.Marshal(th.Context)
				if err != nil {
					return err
				}
				ctxVal = string(b)
			}
			if _, err := q.Exec(`INSERT INTO memory_threads (owner, branch, source, mode, delegate, context) VALUES (?, ?, ?, ?, ?, ?)`,
				o, string(th.Branch), th.Source, th.Mode, th.Delegate, ctxVal); err != nil {
				return err
			}
		}
		for _, x := range s.Outputs {
			if _, err := q.Exec(`INSERT INTO memory_stage1_outputs (owner, thread_id, source_updated_at, raw_memory, rollout_summary,
	rollout_slug, generated_at, usage_count, last_usage, selected_for_phase2, selected_for_phase2_source_updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, o, x.ThreadID, x.SourceUpdatedAt, x.RawMemory, x.Summary,
				x.Slug, x.GeneratedAt, x.UsageCount, x.LastUsage, x.Selected, x.SelectedSourceUpdatedAt); err != nil {
				return err
			}
		}
		threads := make([]string, 0, len(s.Watermarks))
		for t := range s.Watermarks {
			threads = append(threads, t)
		}
		sort.Strings(threads)
		for _, t := range threads {
			if _, err := q.Exec(`INSERT INTO memory_stage1_progress (thread_id, watermark, owner) VALUES (?, ?, ?)
ON CONFLICT (owner, thread_id) DO UPDATE SET
	watermark = CASE WHEN excluded.watermark > memory_stage1_progress.watermark THEN excluded.watermark ELSE memory_stage1_progress.watermark END`,
				t, s.Watermarks[t], o); err != nil {
				return err
			}
		}
		if s.MaxThreadCount != 0 || s.NotBefore != 0 {
			if _, err := q.Exec(`UPDATE memory_consolidation_progress SET max_thread_count = ?, phase2_not_before = ? WHERE owner = ?`,
				s.MaxThreadCount, s.NotBefore, o); err != nil {
				return err
			}
		}
		return nil
	})
	paths := make([]string, 0, len(s.Files))
	for p := range s.Files {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	for _, p := range paths {
		must(f.t, "write legacy file "+p, f.clouds.Write(f.ctx(), s.Owner, p, s.Files[p], ""))
	}
}

func upgradeRestore(f *fx, s legacyMemorySeed) {
	f.t.Helper()
	seedLegacyMemory(f, s)
}

func upgradeMigrate(f *fx) {
	f.t.Helper()
	must(f.t, "migrate legacy", f.svc.MigrateLegacy(f.ctx(), f.owner, domain.DefaultScopeID, f.state().ResetEpoch))
	for {
		out, ok := f.run(app.KindRefresh)
		if !ok {
			break
		}
		if out.Kind != workdomain.OutcomeSucceeded {
			f.t.Fatalf("refresh after migrate = %+v", out)
		}
	}
}

// upgradeFiles are the owner's paths starting with prefix, sorted.
func upgradeFiles(f *fx, prefix string) []string {
	f.t.Helper()
	listed, err := f.cloud.List(f.ctx(), f.owner)
	must(f.t, "list", err)
	var out []string
	for p := range listed {
		if strings.HasPrefix(p, prefix) {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}

// upgradeCard is the card at rel; it must exist and parse.
func upgradeCard(f *fx, rel string) domain.Card {
	f.t.Helper()
	raw, ok := f.file(rel)
	if !ok {
		f.t.Fatalf("card %s missing; cards: %v", rel, upgradeFiles(f, domain.GlobalCardsPrefix))
	}
	c, err := domain.ParseCard([]byte(raw))
	must(f.t, "parse "+rel, err)
	return c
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

func upgradeWantClosed(f *fx, b kernel.BranchID) {
	f.t.Helper()
	c, ok := upgradeCursor(f, b)
	if !ok || !c.Closed || c.DueAt != nil {
		f.t.Fatalf("cursor %s = %+v (found %v), want closed and not due", b, c, ok)
	}
}

// upgradeSeedThreads writes legacy session rows the way the previous release
// does, without anything of this release reacting to them.
func upgradeSeedThreads(f *fx, threads ...app.Thread) {
	f.t.Helper()
	seedLegacyMemory(f, legacyMemorySeed{Owner: f.owner, Threads: threads})
}

// Legacy state rows and files are readable through StateRepo, and migrating
// closes disabled sessions without freezing historically polluted sessions.
func TestUpgradeRestoreKeepsLegacyAndClosesDisabled(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		legacy := upgradeLegacy(f.owner)
		upgradeRestore(f, legacy)

		for p, want := range legacy.Files {
			if got, ok := f.file(p); !ok || got != string(want) {
				t.Fatalf("seeded %s = %q (present %v), want %q", p, got, ok, want)
			}
		}
		if got := upgradeFiles(f, domain.GlobalDir+"/"); len(got) != 0 {
			t.Fatalf("seed wrote memory v2 files %v", got)
		}
		f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			outs, err := r.State.ListLegacyOutputs(f.owner)
			if err != nil {
				return err
			}
			if len(outs) != 2 || outs[0].ThreadID != "thr-1" || outs[0].Slug != "deploy-notes" || outs[0].Summary != "Deploy with make release" ||
				outs[1].ThreadID != "thr-2" || outs[1].RawMemory != "User keeps tabs over spaces" {
				t.Fatalf("legacy outputs = %+v", outs)
			}
			threads, err := r.State.ListLegacyThreads(f.owner)
			if err != nil {
				return err
			}
			if len(threads) != 3 {
				t.Fatalf("legacy threads = %+v", threads)
			}
			off, ok, err := r.State.Thread(f.owner, "b-off")
			if err != nil || !ok || off.Mode != app.ModeDisabled || !off.Delegate || !slices.Equal(off.Context, []string{"ctx"}) {
				t.Fatalf("disabled thread = %+v (found %v, err %v)", off, ok, err)
			}
			n, err := r.State.MaxThreadCount(f.owner)
			if err != nil || n != 7 {
				t.Fatalf("max thread count = %d, %v; want 7", n, err)
			}
			return nil
		})
		upgradeMigrate(f)
		upgradeWantClosed(f, "b-off")
		if c, ok := upgradeCursor(f, "b-bad"); ok {
			t.Fatalf("historically polluted session got closed cursor %+v", c)
		}
		if c, ok := upgradeCursor(f, "b-ok"); ok {
			t.Fatalf("enabled session got cursor %+v", c)
		}
	})
}

// Migration lands every legacy memory in global/ once: MEMORY.md, each note
// and each un-consolidated stage-1 output become cards, the legacy summary
// becomes the inline part of global/summary.md, and the legacy files and rows
// stay so the previous release still finds them after a rollback. A second
// pass writes nothing.
func TestUpgradeMigrateLegacyIsIdempotentAndKeepsLegacy(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		legacy := upgradeLegacy(f.owner)
		upgradeRestore(f, legacy)
		upgradeMigrate(f)

		mem := upgradeCard(f, domain.GlobalCardsPrefix+"legacy-memory.md")
		if !strings.Contains(mem.Body, "likes green tea") {
			t.Fatalf("MEMORY.md card body = %q", mem.Body)
		}
		notes := upgradeFiles(f, domain.GlobalCardsPrefix+"legacy-note-groceries-")
		if len(notes) != 1 || !strings.Contains(upgradeCard(f, notes[0]).Body, "oat milk") {
			t.Fatalf("note cards = %v", notes)
		}
		s1 := upgradeFiles(f, domain.GlobalCardsPrefix+"legacy-s1-deploy-notes-")
		if len(s1) != 1 || !strings.Contains(upgradeCard(f, s1[0]).Body, "make release") {
			t.Fatalf("stage-1 cards = %v", s1)
		}
		raw := upgradeFiles(f, domain.GlobalCardsPrefix+"legacy-s1-thr-2-")
		if len(raw) != 1 || !strings.Contains(upgradeCard(f, raw[0]).Body, "tabs over spaces") {
			t.Fatalf("raw-memory stage-1 cards = %v", raw)
		}
		// Every inline fact of the migrated summary has a card of its own.
		if !strings.Contains(upgradeCard(f, domain.GlobalCardsPrefix+"legacy-summary.md").Body, "User prefers Go.") {
			t.Fatal("the legacy summary has no source card")
		}

		summary, ok := f.file(domain.GlobalSummaryRelPath)
		if !ok || !strings.Contains(summary, "User prefers Go.") {
			t.Fatalf("summary = %q (present %v), want the legacy summary inline", summary, ok)
		}
		for _, c := range upgradeFiles(f, domain.GlobalCardsPrefix) {
			if !strings.Contains(summary, "("+c+")") {
				t.Fatalf("summary does not link %s:\n%s", c, summary)
			}
		}

		for p, want := range legacy.Files {
			if got, ok := f.file(p); !ok || got != string(want) {
				t.Fatalf("legacy %s after migration = %q (present %v), want %q", p, got, ok, want)
			}
		}
		f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			outs, err := r.State.ListLegacyOutputs(f.owner)
			if err == nil && len(outs) != 2 {
				t.Fatalf("legacy outputs after migration = %+v", outs)
			}
			return err
		})

		before, err := f.cloud.List(f.ctx(), f.owner)
		must(t, "list", err)
		writes := len(f.cloud.written)
		upgradeMigrate(f)
		after, err := f.cloud.List(f.ctx(), f.owner)
		must(t, "list", err)
		if len(f.cloud.written) != writes || !maps.Equal(before, after) {
			t.Fatalf("second migration wrote %v", f.cloud.written[writes:])
		}
	})
}

// A note the previous release wrote after a rollback is picked up by the next
// upgrade, while notes already migrated are not migrated again.
func TestUpgradeAfterRollbackPicksUpNewNotesOnly(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		upgradeRestore(f, upgradeLegacy(f.owner))
		upgradeMigrate(f)
		cardsBefore := upgradeFiles(f, domain.GlobalCardsPrefix)

		// Rolled back: the previous release adds a note.
		f.putFile(upgradeNoteB, []byte("pack the passport\n"))
		upgradeMigrate(f)

		travel := upgradeFiles(f, domain.GlobalCardsPrefix+"legacy-note-travel-")
		if len(travel) != 1 || !strings.Contains(upgradeCard(f, travel[0]).Body, "passport") {
			t.Fatalf("new note cards = %v", travel)
		}
		if got := upgradeFiles(f, domain.GlobalCardsPrefix+"legacy-note-groceries-"); len(got) != 1 {
			t.Fatalf("unchanged note migrated again: %v", got)
		}
		if got := upgradeFiles(f, domain.GlobalCardsPrefix); len(got) != len(cardsBefore)+1 {
			t.Fatalf("cards after re-upgrade = %v, before %v", got, cardsBefore)
		}
		if summary, _ := f.file(domain.GlobalSummaryRelPath); !strings.Contains(summary, "("+travel[0]+")") ||
			!strings.Contains(summary, "User prefers Go.") {
			t.Fatalf("summary after re-upgrade misses the new card or the inline part:\n%s", summary)
		}
		if got, ok := f.file(upgradeNoteB); !ok || got != "pack the passport\n" {
			t.Fatalf("rollback-period note = %q (present %v)", got, ok)
		}
	})
}

// Legacy sessions the previous release marked disabled are closed by
// migration, also when a cursor already had them due; historically polluted
// and enabled ones are left alone.
func TestUpgradeMigrateClosesDisabledLegacyThreads(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		upgradeSeedThreads(f,
			app.Thread{Owner: f.owner, Branch: "b-ok", Source: "s-ok-" + uniq(), Mode: app.ModeEnabled},
			app.Thread{Owner: f.owner, Branch: "b-bad", Source: "s-bad-" + uniq(), Mode: legacyModePolluted},
			app.Thread{Owner: f.owner, Branch: "b-off", Source: "s-off-" + uniq(), Mode: app.ModeDisabled},
		)
		f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			if _, err := r.V2.ScheduleBranchDue(f.owner, domain.DefaultScopeID, "b-off", f.clock.Now()); err != nil {
				return err
			}
			_, err := r.V2.ScheduleBranchDue(f.owner, domain.DefaultScopeID, "b-bad", f.clock.Now())
			return err
		})
		upgradeMigrate(f)

		upgradeWantClosed(f, "b-off")
		if c, ok := upgradeCursor(f, "b-bad"); !ok || c.Closed || c.DueAt == nil {
			t.Fatalf("historically polluted session cursor = %+v (found %v), want active", c, ok)
		}
		if c, ok := upgradeCursor(f, "b-ok"); ok {
			t.Fatalf("enabled session got cursor %+v", c)
		}
	})
}

// upgradeEnqueueLegacy queues one item of a legacy kind with payload, due now,
// as the previous release left it in the queue.
func upgradeEnqueueLegacy(f *fx, kind workdomain.KindName, payload map[string]any) {
	f.t.Helper()
	raw, err := json.Marshal(payload)
	must(f.t, "encode payload", err)
	must(f.t, "enqueue", f.db.InTx(f.ctx(), func(ctx context.Context, tx store.Tx) error {
		_, _, err := f.queue.EnqueueTx(ctx, tx, workapp.EnqueueReq{Kind: kind,
			Key: workdomain.DedupeKey(string(f.owner) + "/" + uniq()), Payload: raw, Due: f.clock.Now()})
		return err
	}))
}

func upgradeDrain(f *fx, kind workdomain.KindName) {
	f.t.Helper()
	out, ok := f.run(kind)
	if !ok {
		f.t.Fatalf("no %s item due", kind)
	}
	if out.Kind != workdomain.OutcomeSucceeded {
		f.t.Fatalf("drain %s = %+v, want succeeded", kind, out)
	}
	if live := f.live(kind); len(live) != 0 {
		f.t.Fatalf("%s items still live after drain: %d", kind, len(live))
	}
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

// A legacy item without a session still schedules maintenance now, so the
// owner's backlog is looked at.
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

// A queued legacy item for a session the previous release marked disabled
// closes the session instead of making it due, and schedules no maintenance
// for it; a historically polluted session is scheduled normally.
func TestUpgradeDrainLegacyClosesDisabledBranch(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		upgradeSeedThreads(f,
			app.Thread{Owner: f.owner, Branch: "b-off", Source: "s-off-" + uniq(), Mode: app.ModeDisabled},
			app.Thread{Owner: f.owner, Branch: "b-pol", Source: "s-pol-" + uniq(), Mode: legacyModePolluted},
		)
		upgradeEnqueueLegacy(f, app.KindStage1, map[string]any{
			"owner": string(f.owner), "epoch": 0, "branch": "b-off", "thread": "src-2", "watermark": 3,
		})
		upgradeDrain(f, app.KindStage1)

		upgradeWantClosed(f, "b-off")
		if live := f.live(app.KindMaintain); len(live) != 0 {
			t.Fatalf("maintenance scheduled for a closed-only backlog: %d items", len(live))
		}

		upgradeEnqueueLegacy(f, app.KindStage1, map[string]any{
			"owner": string(f.owner), "epoch": 0, "branch": "b-pol", "thread": "src-3", "watermark": 4,
		})
		upgradeDrain(f, app.KindStage1)
		if c, ok := upgradeCursor(f, "b-pol"); !ok || c.Closed || c.DueAt == nil {
			t.Fatalf("historically polluted cursor = %+v (found %v), want due", c, ok)
		}
		if _, ok := f.claim(app.KindMaintain); !ok {
			t.Fatal("maintenance not scheduled for historically polluted branch")
		}
	})
}

// Stage-1 outputs the last consolidation already took in, at the version it
// took, are in MEMORY.md and are not migrated again; an output re-generated
// after its selection is. Outputs of sessions marked disabled are never
// migrated; historically polluted sessions are no longer excluded.
func TestUpgradeMigratesOnlyUnconsolidatedNonDisabledOutputs(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		at := int64(50)
		s := upgradeLegacy(f.owner)
		s.Outputs = []legacyOutputSeed{
			{ThreadID: "taken", SourceUpdatedAt: 100, Summary: "already in MEMORY.md", GeneratedAt: 1, Selected: 1, SelectedSourceUpdatedAt: new(int64(100))},
			{ThreadID: "regenerated", SourceUpdatedAt: 200, Summary: "newer than its selection", GeneratedAt: 2, Selected: 1, SelectedSourceUpdatedAt: &at},
			{ThreadID: s.Threads[1].Source, SourceUpdatedAt: 300, Summary: "from a historically polluted session", GeneratedAt: 3},
			{ThreadID: s.Threads[2].Source, SourceUpdatedAt: 400, Summary: "from a disabled session", GeneratedAt: 4},
		}
		upgradeRestore(f, s)
		upgradeMigrate(f)
		var got []string
		for _, p := range upgradeFiles(f, domain.GlobalCardsPrefix+"legacy-s1-") {
			got = append(got, strings.TrimSpace(upgradeCard(f, p).Body))
		}
		slices.Sort(got)
		want := []string{"from a historically polluted session", "newer than its selection"}
		if !slices.Equal(got, want) {
			t.Fatalf("migrated stage-1 outputs = %q, want %q", got, want)
		}
	})
}

// A migrated card the owner deletes stays deleted: the next migration pass
// knows the legacy item was already migrated.
func TestUpgradeDeletedMigratedCardStaysDeleted(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		upgradeRestore(f, upgradeLegacy(f.owner))
		upgradeMigrate(f)
		rel := domain.GlobalCardsPrefix + "legacy-memory.md"
		_, tok, err := f.clouds.Read(f.ctx(), f.owner, rel)
		must(t, "read migrated card", err)
		must(t, "owner deletes the card", f.clouds.Delete(f.ctx(), f.owner, rel, tok))
		upgradeMigrate(f)
		if _, ok := f.file(rel); ok {
			t.Fatal("a migrated card the owner deleted came back")
		}
	})
}
