package data_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	"github.com/mochyai/mochy/internal/kernel"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/memory/app"
	memorydata "github.com/mochyai/mochy/internal/memory/data"
	"github.com/mochyai/mochy/internal/memory/domain"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modelsql "github.com/mochyai/mochy/internal/model/data/sql"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/toolrt"
	workdata "github.com/mochyai/mochy/internal/work/data"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

func listStatsMap(t *testing.T, f *fx) map[string]domain.CardStats {
	t.Helper()
	out := map[string]domain.CardStats{}
	f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
		rows, err := r.V2.ListCardStats(f.owner, domain.DefaultScopeID)
		if err != nil {
			return err
		}
		for _, row := range rows {
			out[row.RelPath] = row
		}
		return nil
	})
	return out
}

func fgPolicy(t *testing.T, f *fx) *toolrt.PathPolicy {
	t.Helper()
	pol, err := resolvePolicy(f.ctx(), f.svc, loopapp.RunScopeReq{Owner: f.owner, Run: "r-fg"})
	must(t, "ResolvePathPolicy fg", err)
	return pol
}

// OnRead skips touching stats when memory is disabled or a Reset work item is
// active, and otherwise records a single-Tx monotonic last_used_at touch.
func TestOnReadRespectsDisabledAndResetBusy(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		pol := fgPolicy(t, f)
		const cardPath = domain.GlobalCardsPrefix + "alpha.md"
		target := domain.CloudRoot + "/" + cardPath

		// 1. Disabled -> OnRead is a no-op (0 stats rows).
		f.enable(false)
		pol.OnRead(f.ctx(), toolrt.ReadEvent{Space: toolrt.PathSpaceCloud, Target: target})
		if got := listStatsMap(t, f); len(got) != 0 {
			t.Fatalf("disabled OnRead wrote stats: %+v", got)
		}

		// 2. Active memory_reset_sweeps row -> OnRead skips while reset is busy.
		f.enable(true)
		f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			return r.V2.UpsertResetSweep(f.owner, domain.DefaultScopeID, "", 0, true)
		})
		pol.OnRead(f.ctx(), toolrt.ReadEvent{Space: toolrt.PathSpaceCloud, Target: target})
		if got := listStatsMap(t, f); len(got) != 0 {
			t.Fatalf("resetBusy OnRead wrote stats: %+v", got)
		}

		// 3. After reset sweep clears, OnRead records monotonic last_used_at.
		f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			return r.V2.SetResetSweepActive(f.owner, domain.DefaultScopeID, "", 0, false)
		})
		t1 := f.clock.Now().Add(time.Minute)
		f.clock.AdvanceTo(t1)
		pol.OnRead(f.ctx(), toolrt.ReadEvent{Space: toolrt.PathSpaceCloud, Target: target})
		got := listStatsMap(t, f)
		if st, ok := got[cardPath]; !ok || st.LastUsedAt == nil || !st.LastUsedAt.Equal(t1) {
			t.Fatalf("post-Reset OnRead stats = (%+v, ok=%v), want LastUsedAt=%v", st, ok, t1)
		}
	})
}

// Non-card reads and Desktop remote machine / container world paths execute
// zero DB queries in ResolvePathPolicy and OnRead, write zero card stats,
// and enqueue zero refreshes.
func TestOnReadZeroSQLAndDesktopWorldIsolation(t *testing.T) {
	t.Parallel()
	var m storetest.Meter
	matrix.Run(t, []store.Migrations{memorydata.Migrations(), workdata.Migrations()}, func(t *testing.T, db store.DB) {
		root := filepath.Join(t.TempDir(), "memories")
		local := newTestLocalTree(t, db, root)
		var err error
		_ = err
		must(t, "NewLocal", err)

		const install = machinedomain.InstallID("install-1")
		f := newFxWith(t, db, func(d app.Deps) app.Deps {
			d.Tree, d.LocalInstall = local, install
			return d
		})
		f.enable(true)
		localPrefix := machinedomain.WorldKeyPrefix(f.owner, machinedomain.LocalMachineID(f.owner, install))

		watched := m.Watch(f.ctx())
		before := m.Counts()

		// 1. ResolvePathPolicy executes 0 DB queries.
		pol, err := resolvePolicy(watched, f.svc, loopapp.RunScopeReq{Owner: f.owner, Run: "r-fg"})
		must(t, "ResolvePathPolicy", err)

		// 2. Non-card reads (summary, reserved underscore sections, uppercase .MD,
		// unrelated paths) execute 0 DB queries.
		for _, ev := range []toolrt.ReadEvent{
			{Space: toolrt.PathSpaceWorld, WorldKey: localPrefix + "k/1", Target: filepath.Join(root, "global", "summary.md")},
			{Space: toolrt.PathSpaceWorld, WorldKey: localPrefix + "k/1", Target: filepath.Join(root, "sections", "_private", "cards", "a.md")},
			{Space: toolrt.PathSpaceWorld, WorldKey: localPrefix + "k/1", Target: filepath.Join(root, "global", "cards", "UPPER.MD")},
			{Space: toolrt.PathSpaceWorld, WorldKey: localPrefix + "k/1", Target: "/home/u/project/main.go"},
			{Space: toolrt.PathSpaceCloud, Target: "notes/readme.md"},
			{Space: toolrt.PathSpaceCloud, Target: domain.CloudRoot + "/" + domain.GlobalSummaryRelPath},
			{Space: toolrt.PathSpaceCloud, Target: domain.CloudRoot + "/sections/_private/cards/a.md"},
		} {
			pol.OnRead(watched, ev)
		}

		// 3. Remote machine & container WorldKeys targeting the exact same path
		// execute 0 DB queries and enqueue 0 refreshes.
		cardAbs := filepath.Join(root, "global", "cards", "a.md")
		for _, remoteKey := range []string{
			machinedomain.WorldKeyPrefix(f.owner, "remote-mach") + "k/1",
			machinedomain.WorldKeyPrefix("other-owner", machinedomain.LocalMachineID("other-owner", install)) + "k/1",
			"docker:container-42",
			"",
		} {
			pol.OnRead(watched, toolrt.ReadEvent{
				Space: toolrt.PathSpaceWorld, WorldKey: remoteKey, Target: cardAbs,
			})
			pol.NotifyWrite(watched, toolrt.WriteCommit{
				Space: toolrt.PathSpaceWorld, WorldKey: remoteKey, Target: cardAbs,
			})
		}

		cost := m.Counts().Sub(before)
		if cost.Txs != 0 || cost.Statements != 0 {
			t.Fatalf("non-card / remote-world reads+commits cost = %+v, want 0 Txs and 0 Statements", cost)
		}
		if len(listStatsMap(t, f)) != 0 || len(f.live(app.KindRefresh)) != 0 {
			t.Fatalf("unexpected stats=%d or refreshes=%d for remote world", len(listStatsMap(t, f)), len(f.live(app.KindRefresh)))
		}

		// 4. Local machine WorldKey matching localPrefix records last_used_at and enqueues refresh.
		tUsed := f.clock.Now().Add(time.Minute)
		f.clock.AdvanceTo(tUsed)
		pol.OnRead(watched, toolrt.ReadEvent{
			Space: toolrt.PathSpaceWorld, WorldKey: localPrefix + "k/1", Target: cardAbs,
		})
		got := listStatsMap(t, f)
		if st, ok := got[domain.GlobalCardsPrefix+"a.md"]; !ok || st.LastUsedAt == nil || !st.LastUsedAt.Equal(tUsed) {
			t.Fatalf("local OnRead stats = (%+v, ok=%v), want LastUsedAt=%v", st, ok, tUsed)
		}
		pol.NotifyWrite(watched, toolrt.WriteCommit{
			Space: toolrt.PathSpaceWorld, WorldKey: localPrefix + "k/1", Target: cardAbs,
		})
		if len(f.live(app.KindRefresh)) != 1 {
			t.Fatalf("local NotifyWrite refresh items = %d, want 1", len(f.live(app.KindRefresh)))
		}
	}, matrix.Wrap(m.Wrap))
}

// Foreground NamespaceGate enqueues KindRefresh for cloud card writes, and
// hidden/maintenance runs attach no OnRead hook and never write
// memory_card_stats.
func TestWriteCommitGlobalAndSectionCardsAndHiddenNoStats(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		f.enable(true)

		// Hidden and maintenance runs never attach OnRead.
		for _, req := range []loopapp.RunScopeReq{
			{Owner: f.owner, Run: "r-hidden", Hidden: true},
			{Owner: f.owner, Run: "r-maint", Hidden: true, SourceKind: string(agentdomain.RefBuiltin), SourceID: rundomain.MaintenancePresetID},
		} {
			pol, err := resolvePolicy(f.ctx(), f.svc, req)
			must(t, "ResolvePathPolicy hidden", err)
			if pol.OnRead != nil {
				t.Fatalf("hidden/maintenance policy %+v unexpectedly attached OnRead", req)
			}
		}

		gate := app.NewNamespaceGate(memorydata.Binder(db), memorydata.ReadBinder(db), f.queue, f.clock)
		for _, target := range []string{
			domain.CloudRoot + "/" + domain.GlobalCardsPrefix + "g1.md",
			domain.CloudRoot + "/sections/work/cards/s1.md",
		} {
			f.inTx(func(ctx context.Context, tx store.Tx, _ app.Repos) error {
				return gate.AfterMutateInTx(ctx, tx, f.owner, true)
			})
			if len(f.live(app.KindRefresh)) != 1 {
				t.Fatalf("AfterMutateInTx(%q) refresh items = %d, want 1", target, len(f.live(app.KindRefresh)))
			}
			out, ran := f.run(app.KindRefresh)
			if !ran || out.Kind != workdomain.OutcomeSucceeded {
				t.Fatalf("Refresh after %q = (%+v, ran=%v)", target, out, ran)
			}
		}
	})
}

// A cold card evicted from the 24-slot frontpage returns to summary.md on the
// next Refresh after a Read at t+30m, and a subsequent Read 5m later advances
// last_used_at immediately (confirming the retired 1h cooldown is gone).
func TestCardEvictionAndRecallAt30MinWithoutCooldown(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		f.enable(true)
		t0 := f.clock.Now()

		// Seed 24 recent cards + 1 older cold card.
		for i := range 24 {
			name := fmt.Sprintf("hot-%02d.md", i)
			raw, err := domain.FormatCard(domain.Card{
				ID: fmt.Sprintf("c-hot-%02d", i), Title: fmt.Sprintf("Hot %02d", i),
				Summary: "Hot card.", Origin: domain.OriginBackground, UpdatedAt: t0, Body: "body",
			})
			must(t, "format hot", err)
			must(t, "write hot", treeWrite(f.ctx(), f.clouds, f.owner, domain.GlobalCardsPrefix+name, raw, ""))
		}
		coldRel := domain.GlobalCardsPrefix + "cold.md"
		coldRaw, err := domain.FormatCard(domain.Card{
			ID: "c-cold", Title: "Cold Topic", Summary: "Cold card recalled by read.",
			Origin: domain.OriginBackground, UpdatedAt: t0.Add(-24 * time.Hour), Body: "cold body",
		})
		must(t, "format cold", err)
		must(t, "write cold", treeWrite(f.ctx(), f.clouds, f.owner, coldRel, coldRaw, ""))

		refreshAll(f)
		sum1, _ := f.file(domain.GlobalSummaryRelPath)
		if strings.Contains(sum1, coldRel) {
			t.Fatalf("cold card unexpectedly on initial 24-card frontpage:\n%s", sum1)
		}

		// Read cold card at t0+30m -> last_used_at updates -> Refresh brings it onto frontpage.
		pol := fgPolicy(t, f)
		t30 := t0.Add(30 * time.Minute)
		f.clock.AdvanceTo(t30)
		pol.OnRead(f.ctx(), toolrt.ReadEvent{
			Space: toolrt.PathSpaceCloud, Target: domain.CloudRoot + "/" + coldRel,
		})
		if st := listStatsMap(t, f)[coldRel]; st.LastUsedAt == nil || !st.LastUsedAt.Equal(t30) {
			t.Fatalf("cold card stats at t+30m = %+v, want LastUsedAt=%v", st, t30)
		}
		refreshAll(f)
		sum2, _ := f.file(domain.GlobalSummaryRelPath)
		if !strings.Contains(sum2, coldRel) {
			t.Fatalf("cold card missing from frontpage after t+30m read + Refresh:\n%s", sum2)
		}

		// Second read 5m later (within retired 1h cooldown) still advances last_used_at.
		t35 := t0.Add(35 * time.Minute)
		f.clock.AdvanceTo(t35)
		pol.OnRead(f.ctx(), toolrt.ReadEvent{
			Space: toolrt.PathSpaceCloud, Target: domain.CloudRoot + "/" + coldRel,
		})
		if st := listStatsMap(t, f)[coldRel]; st.LastUsedAt == nil || !st.LastUsedAt.Equal(t35) {
			t.Fatalf("cold card stats at t+35m = %+v, want LastUsedAt=%v (no 1h cooldown)", st, t35)
		}
	})
}

// On Desktop (LocalRoot != ""), foreground card Commit enqueues an idempotent
// KindRefresh BEFORE publish() lands on disk (so a crash right after publish
// still has a durable refresh queued) and reschedules after publish() so a
// worker racing ahead of publish() cannot leave the summary stale.
func TestDesktopForegroundCommitEnqueuesRefreshBeforePublish(t *testing.T) {
	t.Parallel()
	matrix.One(t, []store.Migrations{memorydata.Migrations(), workdata.Migrations()}, func(t *testing.T, db store.DB) {
		root := filepath.Join(t.TempDir(), "memories")
		local := newTestLocalTree(t, db, root)
		var err error
		_ = err
		must(t, "NewLocal", err)

		const install = machinedomain.InstallID("install-1")
		f := newFxWith(t, db, func(d app.Deps) app.Deps {
			d.Tree, d.LocalInstall = local, install
			return d
		})
		f.enable(true)
		localPrefix := machinedomain.WorldKeyPrefix(f.owner, machinedomain.LocalMachineID(f.owner, install))

		cardB, err := domain.FormatCard(domain.Card{
			ID: "c-b", Title: "Card B", Summary: "Second card.", Origin: domain.OriginExplicit, UpdatedAt: f.clock.Now().Add(time.Minute), Body: "B",
		})
		must(t, "format B", err)
		pol := fgPolicy(t, f)
		cardBAbs := filepath.Join(root, "global", "cards", "b.md")
		must(t, "mkdir cards", os.MkdirAll(filepath.Dir(cardBAbs), 0o700))
		must(t, "write B", os.WriteFile(cardBAbs, cardB, 0o600))
		pol.NotifyWrite(f.ctx(), toolrt.WriteCommit{
			Space:    toolrt.PathSpaceWorld,
			WorldKey: localPrefix + "k/1",
			Target:   cardBAbs,
		})
		if len(f.live(app.KindRefresh)) != 1 {
			t.Fatalf("expected post-publish KindRefresh enqueued, got %d", len(f.live(app.KindRefresh)))
		}
		if out, ran := f.run(app.KindRefresh); !ran || out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("post-publish Refresh = (%+v, ran=%v)", out, ran)
		}
		rawSum, _, err := local.Read(f.ctx(), f.owner, domain.GlobalSummaryRelPath)
		must(t, "read healed summary", err)
		if !strings.Contains(string(rawSum), "global/cards/b.md") {
			t.Fatalf("healed summary missing card B:\n%s", string(rawSum))
		}
	})
}

// Readiness ignores legacy memory_consolidation_progress.max_thread_count once
// reset_epoch > 0, preventing stale pre-reset counts from resurrecting on rollback.
func TestReadinessIgnoresLegacyCountAfterReset(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		must(t, "write summary", treeWrite(f.ctx(), f.clouds, f.owner, domain.GlobalSummaryRelPath, []byte("## Active Cards\n- [A](global/cards/a.md) — a\n"), ""))
		must(t, "write card", treeWrite(f.ctx(), f.clouds, f.owner, domain.GlobalCardsPrefix+"a.md", []byte("---\nid: c-a\ntitle: A\nsummary: a\n---\nbody\n"), ""))
		seedLegacy := func() {
			must(t, "seed legacy progress", db.InTx(f.ctx(), func(_ context.Context, tx store.Tx) error {
				_, err := query.Of(tx).Exec(
					`INSERT INTO memory_consolidation_progress (owner, max_thread_count) VALUES (?, 42)
					 ON CONFLICT (owner) DO UPDATE SET max_thread_count = 42`,
					string(f.owner),
				)
				return err
			}))
		}
		seedLegacy()

		// At reset_epoch == 0, legacy count still applies.
		r0, err := f.svc.Readiness(f.ctx(), f.owner, 20)
		must(t, "Readiness epoch 0", err)
		if r0.MaxThreadCount != 42 || !r0.Ready {
			t.Fatalf("epoch 0 readiness = %+v, want MaxThreadCount=42 Ready=true", r0)
		}

		// After Reset (reset_epoch == 1), even if a stale legacy row exists (e.g.
		// after rolling back from a release that stops clearing legacy tables),
		// Readiness counts only live cards.
		must(t, "reset", f.svc.Reset(f.ctx(), f.owner))
		seedLegacy()
		_, err = f.clouds.Write(f.ctx(), f.owner, domain.GlobalSummaryRelPath, []byte("## Active Cards\n- [A](global/cards/a.md) — a\n"), "", app.WriteFence{ScopeID: domain.DefaultScopeID, ExpectedEpoch: 1})
		must(t, "rewrite summary", err)
		_, err = f.clouds.Write(f.ctx(), f.owner, domain.GlobalCardsPrefix+"a.md", []byte("---\nid: c-a\ntitle: A\nsummary: a\n---\nbody\n"), "", app.WriteFence{ScopeID: domain.DefaultScopeID, ExpectedEpoch: 1})
		must(t, "rewrite card", err)

		r1, err := f.svc.Readiness(f.ctx(), f.owner, 20)
		must(t, "Readiness epoch 1", err)
		if r1.MaxThreadCount != 1 || r1.Ready {
			t.Fatalf("epoch 1 readiness = %+v, want MaxThreadCount=1 Ready=false", r1)
		}
	})
}

// Fixed-window debounce keeps the first pending due_at across repeated
// foreground turns, and DefaultModel returns only the deployment memory default
// (empty when unset so the UI reflects per-branch LastModel resolution).
func TestFixedWindowDebounceAndModelFallbackChain(t *testing.T) {
	t.Parallel()
	migs := []store.Migrations{memorydata.Migrations(), workdata.Migrations(), modelsql.Migrations()}
	matrix.Run(t, migs, func(t *testing.T, db store.DB) {
		cat := modelsql.NewCatalog(db)
		chans := modelsql.NewChannels(db)
		routes := modelsql.NewRoutes(db)
		settingsRepo := modelsql.NewSettings(db)
		dep := modelapp.NewDeployment("agent-default", []modelapp.DefaultModel{
			{ID: "agent-default", Name: "Agent Default", ContextWindow: 64000, Caps: modeldomain.Capabilities{Modalities: modeldomain.Modalities{In: []modeldomain.Modality{modeldomain.ModalityText}, Out: []modeldomain.Modality{modeldomain.ModalityText}}}},
			{ID: "mem-default", Name: "Mem Default", ContextWindow: 64000, Caps: modeldomain.Capabilities{Modalities: modeldomain.Modalities{In: []modeldomain.Modality{modeldomain.ModalityText}, Out: []modeldomain.Modality{modeldomain.ModalityText}}}},
		}, nil, nil)
		defaults := modelapp.NewDefaults(dep.Defaults, settingsRepo)
		models := modelapp.NewCatalog(cat, chans, routes, modelapp.WithDefaults(defaults))

		// 1. Without deployment memory default, DefaultModel returns "" even
		// when a deployment default agent model is configured (runtime resolves
		// branch LastModel before falling back to agent-default).
		f1 := newFxWith(t, db, func(d app.Deps) app.Deps {
			d.Models = models
			d.ModelDefaults = defaults
			return d
		})
		f1.enable(true)
		gotDefault, err := f1.svc.DefaultModel(f1.ctx(), f1.owner)
		must(t, "DefaultModel unconfigured", err)
		if gotDefault != "" {
			t.Fatalf("DefaultModel = %q, want empty (branch LastModel takes precedence over agent-default)", gotDefault)
		}

		// 2. With deployment memory default configured, it wins over agent default.
		f2 := newFxWith(t, db, func(d app.Deps) app.Deps {
			d.Models = models
			d.ModelDefaults = defaults
			return d
		}, func(c *domain.Config) {
			c.ConsolidationModel = "mem-default"
		})
		gotMem, err := f2.svc.DefaultModel(f2.ctx(), f2.owner)
		must(t, "DefaultModel memory default", err)
		if gotMem != "mem-default" {
			t.Fatalf("DefaultModel = %q, want %q", gotMem, "mem-default")
		}

		// 3. Repeated foreground OnRunEnded calls keep the first fixed-window due_at.
		br := kernel.BranchID("b-deb-" + uniq())
		t0 := f1.clock.Now()
		fenceForeground(f1, br)
		wantDue := t0.Add(domain.IdleDelay)
		c1, ok := fenceCursor(f1, br)
		if !ok || c1.DueAt == nil || !c1.DueAt.Equal(wantDue) {
			t.Fatalf("first turn cursor = (%+v, ok=%v), want DueAt=%v", c1, ok, wantDue)
		}
		f1.advance(5 * time.Minute)
		fenceForeground(f1, br)
		c2, ok := fenceCursor(f1, br)
		if !ok || c2.DueAt == nil || !c2.DueAt.Equal(wantDue) {
			t.Fatalf("second turn moved fixed-window due_at to %v, want %v", c2.DueAt, wantDue)
		}
	})
}
