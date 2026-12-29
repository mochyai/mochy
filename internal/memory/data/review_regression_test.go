package data_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	activitydata "github.com/mochyai/mochy/internal/activity/data"
	actdomain "github.com/mochyai/mochy/internal/activity/domain"
	agentapp "github.com/mochyai/mochy/internal/agent/app"
	"github.com/mochyai/mochy/internal/blob/localfs"
	convapp "github.com/mochyai/mochy/internal/conversation/app"
	convdata "github.com/mochyai/mochy/internal/conversation/data"
	environmentdata "github.com/mochyai/mochy/internal/environment/data"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdata "github.com/mochyai/mochy/internal/execution/data"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdata "github.com/mochyai/mochy/internal/files/data"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	filesworker "github.com/mochyai/mochy/internal/files/worker"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdata "github.com/mochyai/mochy/internal/inbox/data"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/app"
	memorydata "github.com/mochyai/mochy/internal/memory/data"
	"github.com/mochyai/mochy/internal/memory/domain"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modelsql "github.com/mochyai/mochy/internal/model/data/sql"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg/wire"
	runapp "github.com/mochyai/mochy/internal/run/app"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/toolrt"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdata "github.com/mochyai/mochy/internal/work/data"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

type failingModelDefaultsRepo struct{ err error }

func (r failingModelDefaultsRepo) Materialized(context.Context, kernel.OwnerID) (bool, error) {
	return true, nil
}
func (r failingModelDefaultsRepo) Materialize(context.Context, kernel.OwnerID, modelapp.Seed) (bool, error) {
	return false, nil
}
func (r failingModelDefaultsRepo) EnsureModels(context.Context, kernel.OwnerID, []*modeldomain.CatalogModel) error {
	return nil
}
func (r failingModelDefaultsRepo) ModelByKey(context.Context, modeldomain.Scope, string) (*modeldomain.CatalogModel, error) {
	return nil, r.err
}

// DefaultModel returns "" when deployment memory default is unset (even when
// deployment agent default is configured, since runtime resolves each branch's
// LastModel first), and Maintain propagates default-agent store errors rather
// than swallowing them when falling back to ModelDefaults.
func TestDefaultModelErrorPropagation(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		boom := errors.New("db unavailable")
		f := newFxWith(t, db, func(d app.Deps) app.Deps {
			d.ModelDefaults = modelapp.NewDefaults(modelapp.DeploymentDefaults{DefaultModel: "deploy-model"}, failingModelDefaultsRepo{err: boom})
			return d
		}, func(c *domain.Config) {
			c.ConsolidationModel = ""
			c.ExtractModel = ""
		})
		f.enable(true)
		got, err := f.svc.DefaultModel(ctx, f.owner)
		must(t, "DefaultModel unconfigured", err)
		if got != "" {
			t.Fatalf("DefaultModel unconfigured = %q, want empty", got)
		}

		// Manual-edit-only pass with no branch models falls back to ModelDefaults
		// and surfaces the store error as a retryable Maintain failure.
		must(t, "write manual edit", treeWrite(ctx, f.clouds, f.owner, domain.GlobalSummaryRelPath, []byte("- Owner edit\n"), ""))
		payload, err := json.Marshal(app.Task{Owner: f.owner, ScopeID: domain.DefaultScopeID, Epoch: 0})
		must(t, "marshal maintain", err)
		if out := f.svc.Maintain(ctx, workapp.AttemptInput{Payload: payload}); out.Kind != workdomain.OutcomeFailed {
			t.Fatalf("Maintain with failing ModelDefaults = %+v, want OutcomeFailed", out)
		}
	})
}

// When neither memory_settings.model nor deployment defaults are configured,
// Maintain resolves the model directly from each branch's activity entry
// (Marks -> Inherited) for branch maintenance, skips non-text branch models,
// and resolves the latest text-capable visible branch's model for manual-edit-
// only passes.
func TestMaintainResolvesBranchLastModelAndRecentVisibleModel(t *testing.T) {
	t.Parallel()
	matrix.Run(t, libAllMigs, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		conv := convdata.New(db, wire.NewRegistry())
		cs := convapp.NewService(conv.Bind, conv)
		es, err := execdata.New(db, execdata.BatchOptions{})
		must(t, "execdata.New", err)
		inb := inboxdata.New(db)
		inbSvc := inboxapp.NewService(inb.Bind, inb)
		act := activitydata.New(db)

		dep := modelapp.NewDeployment("", []modelapp.DefaultModel{
			{ID: "img-only", Name: "Image", ContextWindow: 4096, Caps: modeldomain.Capabilities{Modalities: modeldomain.Modalities{Out: []modeldomain.Modality{modeldomain.ModalityImage}}}},
			{ID: "branch-text-model", Name: "Branch Text", ContextWindow: 128000, Caps: modeldomain.Capabilities{Modalities: modeldomain.Modalities{Out: []modeldomain.Modality{modeldomain.ModalityText}}}},
		}, nil, nil)
		defaults := modelapp.NewDefaults(dep.Defaults, modelsql.NewSettings(db))
		catalog := modelapp.NewCatalog(modelsql.NewCatalog(db), modelsql.NewChannels(db), modelsql.NewRoutes(db), modelapp.WithDefaults(defaults))

		var (
			runs     *runapp.Runs
			sessions *runapp.SessionReads
		)
		f := newFxWith(t, db, func(d app.Deps) app.Deps {
			execSvc, eerr := execapp.New(execapp.Deps{
				Tx: db, Bind: es.Bind, Leases: db.Leases(), Holds: db.Process(),
				Batcher: es.Batcher(), Tail: es, Hints: db.Hints(), Work: d.Work,
				Clock: d.Clock, Runs: es.Runs(),
			})
			must(t, "execapp.New", eerr)
			bctx, cancel := context.WithCancel(t.Context())
			t.Cleanup(cancel)
			go es.Batcher().Run(bctx)
			runs = runapp.NewRuns(execSvc)
			sessions = &runapp.SessionReads{
				DB: db, Activity: actapp.NewGetSessions(act.SessionEntries),
				Exec: execSvc, Inbox: inbSvc, Conversation: cs,
			}
			stores := runapp.Stores{
				Tx: db, Leases: db.Leases(), Process: db.Process(), Hints: db.Hints(),
				Clock: d.Clock, Conversation: cs, Runs: runs, BindRuns: runs.Bind,
				Exec: execSvc, Inbox: inbSvc, Work: d.Work, Env: environmentdata.Binder(db),
				Activity: act.Bind,
			}
			d.Conv = cs
			d.Sessions = sessions
			d.Admission = runapp.NewAdmission(runs, cs, nil, stores, nil, nil)
			d.Runs = runs
			d.Models = catalog
			d.ModelDefaults = defaults
			return d
		}, func(c *domain.Config) {
			c.ConsolidationModel = ""
			c.ExtractModel = ""
		})
		for _, k := range []workdomain.KindName{runapp.KindAttempt, runapp.KindWake} {
			must(t, "register "+string(k), f.reg.Register(workapp.KindReg{
				Name: k,
				Handler: workapp.HandlerFunc(func(context.Context, workapp.AttemptInput) workdomain.Outcome {
					return workdomain.Outcome{Kind: workdomain.OutcomeSucceeded}
				}),
				MaxConcurrent: 1,
				Spec: workdomain.KindSpec{
					MaxAttempts: 3, Timeout: time.Minute, Retention: time.Hour,
					Backoff: workdomain.BackoffPolicy{Base: time.Second, Cap: time.Minute},
				},
			}))
		}
		f.enable(true)
		l := &libFx{fx: f, conv: conv, cs: cs, runs: runs, inbox: inbSvc, act: act, sessions: sessions}

		// 1. Branch maintenance resolves branch-text-model directly from activity Marks,
		// skipping a newer due branch whose LastModel is image-only.
		brText, _ := l.seedBranch("text-branch", []wire.Entry{
			uNode("Remember I prefer Go."),
			wire.Node{ID: kernel.NodeID("n-" + uniq()), Role: wire.RoleAssistant, Origin: wire.Origin{Mode: "chat", Model: "branch-text-model"}, Parts: wire.Parts{wire.Text{Text: "Noted."}}},
		})
		f.advance(time.Second)
		brImg, _ := l.seedBranch("img-branch", []wire.Entry{
			uNode("Draw a cat."),
			wire.Node{ID: kernel.NodeID("n-" + uniq()), Role: wire.RoleAssistant, Origin: wire.Origin{Mode: "chat", Model: "img-only"}, Parts: wire.Parts{wire.Text{Text: "Done."}}},
		})
		l.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			if _, err := r.V2.ScheduleBranchDue(l.owner, domain.DefaultScopeID, brText, l.clock.Now().Add(-time.Second)); err != nil {
				return err
			}
			_, err := r.V2.ScheduleBranchDue(l.owner, domain.DefaultScopeID, brImg, l.clock.Now())
			return err
		})

		runMaintain := func() admittedLibReq {
			t.Helper()
			f.advance(time.Second)
			payload, err := json.Marshal(app.Task{Owner: l.owner, ScopeID: domain.DefaultScopeID, Epoch: l.state().ResetEpoch})
			must(t, "encode maintain", err)
			out := l.svc.Maintain(ctx, workapp.AttemptInput{Payload: payload})
			if out.Kind != workdomain.OutcomeSucceeded {
				t.Fatalf("Maintain outcome = %+v, want succeeded", out)
			}
			st := l.state()
			if st.ActiveRunID == "" {
				t.Fatalf("expected active librarian run to be admitted")
			}
			rec, err := l.runs.Get(ctx, st.ActiveRunID)
			must(t, "get admitted run", err)
			rc, err := agentapp.DecodeRunConfig(rec.Config.Body)
			must(t, "decode run config", err)
			return admittedLibReq{run: rec, cfg: rc}
		}

		assertModelKey := func(got modeldomain.ModelID, wantKey string) {
			t.Helper()
			caps, err := catalog.Capabilities(ctx, f.owner, got)
			must(t, "catalog capabilities", err)
			if caps.Key != wantKey {
				t.Fatalf("admitted model %q key = %q, want %q", got, caps.Key, wantKey)
			}
		}

		req := runMaintain()
		assertModelKey(modeldomain.ModelID(req.cfg.Model), "branch-text-model")
		if st := f.state(); st.Active.Branch != brText {
			t.Fatalf("active branch = %q, want %q (image-only branch should be skipped)", st.Active.Branch, brText)
		}

		// Release the active branch slot and close both cursors so only a manual edit remains.
		l.releaseSlot(req.run.ID)
		l.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			if _, err := r.V2.MarkCursorClosed(l.owner, domain.DefaultScopeID, brText); err != nil {
				return err
			}
			_, err := r.V2.MarkCursorClosed(l.owner, domain.DefaultScopeID, brImg)
			return err
		})

		// 2. Manual-edit-only pass (no due branches) skips newer img-branch and
		// resolves branch-text-model via RecentVisibleModels.
		must(t, "write owner manual summary edit", treeWrite(ctx, f.clouds, f.owner, domain.GlobalSummaryRelPath, []byte("- Owner edited summary directly.\n"), ""))
		reqManual := runMaintain()
		assertModelKey(modeldomain.ModelID(reqManual.cfg.Model), "branch-text-model")
		if st := f.state(); st.Active.Branch != "" {
			t.Fatalf("manual-edit active branch = %q, want empty", st.Active.Branch)
		}
	})
}

// When A -> B (legacy-disabled) -> C (forked from an inherited message of A
// while on B), C's WriteView.Path is [A, C] and skips B, but its physical
// conv_branches.parent is B. Both MigrateLegacy (existing open cursor) and
// OnRunEnded (new cursor creation) must mark C/D closed so no content from a
// descendant of a disabled branch enters memory extraction.
func TestDisabledPhysicalParentForkPrivacy(t *testing.T) {
	t.Parallel()
	allMigs := []store.Migrations{convdata.Migrations(), memorydata.Migrations(), workdata.Migrations()}
	matrix.Run(t, allMigs, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		st := convdata.New(db, wire.NewRegistry())
		convSvc := convapp.NewService(st.Bind, st)

		f := newFxWith(t, db, func(d app.Deps) app.Deps {
			d.Conv = convSvc
			return d
		})
		f.enable(true)

		tree := kernel.TreeID("t-phys-" + uniq())
		bA := kernel.BranchID("b-a-" + uniq())
		bB := kernel.BranchID("b-b-" + uniq())
		bC := kernel.BranchID("b-c-" + uniq())
		bD := kernel.BranchID("b-d-" + uniq())

		heldA, relA := db.Process().Hold(ctx, kernel.WriterKey(bA))
		defer relA()
		heldB, relB := db.Process().Hold(ctx, kernel.WriterKey(bB))
		defer relB()

		nA := kernel.NodeID("n-a-" + uniq())
		must(t, "seed A and fork B", db.InTx(heldA, func(ctx context.Context, tx store.Tx) error {
			r := st.Bind(tx, noopFacts{})
			if err := convapp.NewOpenRoot().Do(ctx, r, f.owner, tree, bA, f.clock.Now()); err != nil {
				return err
			}
			lease, err := r.Leases().Acquire(ctx, kernel.WriterKey(bA))
			if err != nil {
				return err
			}
			if _, _, err := convapp.NewAppendEntries().Do(ctx, r, bA, 1, &lease, []wire.Entry{
				wire.Node{ID: nA, Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "msg on A"}}},
			}); err != nil {
				return err
			}
			_, _, err = convapp.NewForkBranch().Do(ctx, r, convapp.ForkInput{
				Owner: f.owner, Parent: bA, At: nA, Kind: wire.BranchUser, Child: bB, Time: f.clock.Now(),
			})
			return err
		}))
		// Fork C and D from B, targeting A's inherited message nA: physical
		// parent is B while timeline WriteView.Path is [A, C] / [A, D].
		must(t, "fork C and D from B at nA", db.InTx(heldB, func(ctx context.Context, tx store.Tx) error {
			r := st.Bind(tx, noopFacts{})
			if _, _, err := convapp.NewForkBranch().Do(ctx, r, convapp.ForkInput{
				Owner: f.owner, Parent: bB, At: nA, Kind: wire.BranchUser, Child: bC, Time: f.clock.Now(),
			}); err != nil {
				return err
			}
			_, _, err := convapp.NewForkBranch().Do(ctx, r, convapp.ForkInput{
				Owner: f.owner, Parent: bB, At: nA, Kind: wire.BranchUser, Child: bD, Time: f.clock.Now(),
			})
			return err
		}))

		// Verify test precondition: WriteView.Path of C skips B.
		must(t, "check C WriteView.Path skips B", convSvc.View(ctx, func(vctx context.Context, r convapp.Reads) error {
			v, err := r.Branches().WriteView(vctx, bC)
			if err != nil {
				return err
			}
			for _, seg := range v.Path {
				if seg.Branch == bB {
					t.Fatalf("expected WriteView.Path of %s to skip %s, got %+v", bC, bB, v.Path)
				}
			}
			return nil
		}))

		// Mark B legacy-disabled in memory_threads and seed an already-open cursor for C.
		seedLegacyMemory(f, legacyMemorySeed{
			Owner:   f.owner,
			Threads: []app.Thread{{Owner: f.owner, Branch: bB, Source: "src-b", Mode: app.ModeDisabled}},
		})
		f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			_, err := r.V2.ScheduleBranchDue(f.owner, domain.DefaultScopeID, bC, f.clock.Now())
			return err
		})

		// 1. Existing open cursor on C must be closed by MigrateLegacy.
		must(t, "MigrateLegacy", f.svc.MigrateLegacy(ctx, f.owner, domain.DefaultScopeID, 0))
		f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			cur, ok, err := r.V2.GetCursor(f.owner, domain.DefaultScopeID, bC)
			if err != nil || !ok || !cur.Closed {
				t.Fatalf("existing cursor C after MigrateLegacy = (%+v, ok=%v, err=%v), want Closed=true", cur, ok, err)
			}
			return nil
		})

		// 2. New cursor on D created via OnRunEnded (ensureCursorIn) must start Closed=true.
		must(t, "OnRunEnded on D", db.InTx(ctx, func(txCtx context.Context, tx store.Tx) error {
			return f.svc.OnRunEnded(txCtx, tx, rundomain.RunEnded{
				Owner: f.owner, Branch: bD, Run: "r-d", Kind: rundomain.KindUser, Succeeded: true,
			})
		}))
		f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			cur, ok, err := r.V2.GetCursor(f.owner, domain.DefaultScopeID, bD)
			if err != nil || !ok || !cur.Closed {
				t.Fatalf("new cursor D after OnRunEnded = (%+v, ok=%v, err=%v), want Closed=true", cur, ok, err)
			}
			return nil
		})

		// 3. Even after Reset (epoch > 0), an existing open due cursor on C
		// left over under disabled physical parent B must be closed by normal
		// Maintain before any due cursor dispatch.
		must(t, "reset scope", f.svc.Reset(ctx, f.owner))
		f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			_, err := r.V2.ScheduleBranchDue(f.owner, domain.DefaultScopeID, bC, f.clock.Now())
			return err
		})
		pReset, err := json.Marshal(app.Task{Owner: f.owner, ScopeID: domain.DefaultScopeID, Epoch: 1})
		must(t, "encode epoch 1 maintain", err)
		if out := f.svc.Maintain(ctx, workapp.AttemptInput{Payload: pReset}); out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("Maintain at epoch 1 = %+v, want succeeded", out)
		}
		f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			cur, ok, err := r.V2.GetCursor(f.owner, domain.DefaultScopeID, bC)
			if err != nil || !ok || !cur.Closed || cur.DueAt != nil {
				t.Fatalf("post-Reset cursor C after Maintain = (%+v, ok=%v, err=%v), want Closed=true DueAt=nil", cur, ok, err)
			}
			return nil
		})
	})
}

// syncAndLoadCardStats seeds missing created_at (falling back to now on zero
// loadAndPruneCardStats keeps memory_card_stats read-only for unread cards
// (using CardEntry.ModTime fallback in SelectActiveCards), prunes orphan rows
// older than the 1h grace window, preserves recent concurrent touches within 1h,
// and folds case-variant stats rows on Desktop.
func TestLoadAndPruneCardStatsGraceWindowAndModTimeFallback(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		root := filepath.Join(t.TempDir(), "memories")
		local := newTestLocalTree(t, db, root)
		var err error
		_ = err
		must(t, "NewLocal", err)
		hook := &afterListHookCloud{FileTree: local}
		f := newFxWith(t, db, func(d app.Deps) app.Deps {
			d.Tree = hook
			return d
		})
		f.enable(true)

		t0 := f.clock.Now()
		// Seed a genuinely stale orphan row older than the 1h grace window.
		orphanRel := domain.GlobalCardsPrefix + "gone.md"
		f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			return r.V2.TouchCardUsed(f.owner, domain.DefaultScopeID, orphanRel, t0.Add(-2*time.Hour), t0.Add(-2*time.Hour))
		})

		// Seed an unread card (must NOT be inserted into memory_card_stats) and a
		// card whose existing stats row uses different casing (Desktop case-fold).
		unreadCard := domain.GlobalCardsPrefix + "unread.md"
		unreadRaw, err := domain.FormatCard(domain.Card{
			ID: "c-unread", Title: "Unread", Summary: "Never read.",
			Origin: domain.OriginBackground, UpdatedAt: t0, Body: "body",
		})
		must(t, "format unread", err)
		must(t, "write unread", treeWrite(ctx, local, f.owner, unreadCard, unreadRaw, ""))

		diskCard := domain.GlobalCardsPrefix + "note.md"
		caseVariant := domain.GlobalCardsPrefix + "Note.md"
		raw, err := domain.FormatCard(domain.Card{
			ID: "c-note", Title: "Note", Summary: "Case-folded card.",
			Origin: domain.OriginBackground, UpdatedAt: t0, Body: "body",
		})
		must(t, "format note", err)
		must(t, "write note", treeWrite(ctx, local, f.owner, diskCard, raw, ""))
		f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			return r.V2.TouchCardUsed(f.owner, domain.DefaultScopeID, caseVariant, t0.Add(time.Minute), t0)
		})

		// Verify SelectActiveCards uses ModTime fallback (clamped <= now) for zero/future updated_at.
		sel := domain.SelectActiveCards([]domain.CardEntry{
			{RelPath: "global/cards/a.md", Card: domain.Card{ID: "c-a", Title: "A", Summary: "a", UpdatedAt: t0.Add(24 * time.Hour)}, ModTime: t0.Add(-2 * time.Hour)},
			{RelPath: "global/cards/b.md", Card: domain.Card{ID: "c-b", Title: "B", Summary: "b"}, ModTime: t0.Add(-30 * time.Minute)},
		}, nil, t0, 1)
		if len(sel) != 1 || sel[0].RelPath != "global/cards/b.md" {
			t.Fatalf("SelectActiveCards ModTime fallback = %+v, want b.md", sel)
		}

		// Inject a concurrent card read right after Cloud.List: within the 1h
		// grace window it must NOT be pruned, while stale orphanRel (> 2h old) MUST be pruned.
		f.clock.AdvanceTo(t0.Add(2 * time.Minute))
		concurrentCard := domain.GlobalCardsPrefix + "concurrent.md"
		tConcurrent := t0.Add(2 * time.Minute)
		hook.mu.Lock()
		hook.onAfterList = func() {
			cRaw, _ := domain.FormatCard(domain.Card{
				ID: "c-conc", Title: "Concurrent", Summary: "Created after List.",
				Origin: domain.OriginExplicit, UpdatedAt: tConcurrent, Body: "fresh",
			})
			_ = treeWrite(ctx, local, f.owner, concurrentCard, cRaw, "")
			f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
				return r.V2.TouchCardUsed(f.owner, domain.DefaultScopeID, concurrentCard, tConcurrent, tConcurrent)
			})
		}
		hook.mu.Unlock()

		must(t, "RefreshSummary", f.svc.RefreshSummary(ctx, f.owner, domain.DefaultScopeID, domain.GlobalSectionID, 0))

		stats := listStatsMap(t, f)
		if _, exists := stats[orphanRel]; exists {
			t.Fatalf("stale orphan %s should have been pruned, still present: %+v", orphanRel, stats[orphanRel])
		}
		if st, ok := stats[concurrentCard]; !ok || st.LastUsedAt == nil || !st.LastUsedAt.Equal(tConcurrent) {
			t.Fatalf("concurrent card %s stats lost during Refresh: (%+v, ok=%v)", concurrentCard, st, ok)
		}
		if _, exists := stats[unreadCard]; exists {
			t.Fatalf("unread card %s should not be seeded into stats: %+v", unreadCard, stats[unreadCard])
		}
	})
}

// FirstEnable cold-start backfill registers recent visible non-delegated
// branches and clears the pending marker in the same Tx, skips when prior
// legacy consolidation exists, and post-Reset Maintain skips v1 tables unless
// Restore explicitly marks a pending import.
func TestRunPendingBackfillAndResetMigrationIsolation(t *testing.T) {
	t.Parallel()
	migs := []store.Migrations{
		activitydata.Migrations(), convdata.Migrations(),
		memorydata.Migrations(), workdata.Migrations(),
	}
	matrix.Run(t, migs, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		act := activitydata.New(db)
		convStore := convdata.New(db, wire.NewRegistry())
		convSvc := convapp.NewService(convStore.Bind, convStore)
		reads := runapp.SessionReads{
			DB:           db,
			Activity:     actapp.NewGetSessions(act.SessionEntries),
			Conversation: convSvc,
		}
		f := newFxWith(t, db, func(d app.Deps) app.Deps {
			d.Conv = convSvc
			d.Sessions = &reads
			return d
		})
		f.enable(true)

		now := f.clock.Now()
		// Seed 1 visible user branch and 1 delegated branch in activity.
		must(t, "seed activity", db.InTx(ctx, func(txCtx context.Context, tx store.Tx) error {
			e := act.Bind(tx).Entries
			if err := e.Put(txCtx, actdomain.Entry{
				Owner: f.owner, Tree: "t-u", Branch: "b-hist-user", Title: "user", Listed: true,
				Origin: actdomain.OriginUser, LastActivityAt: now.Add(-time.Hour),
			}); err != nil {
				return err
			}
			return e.Put(txCtx, actdomain.Entry{
				Owner: f.owner, Tree: "t-u", Branch: "b-hist-del", Title: "del", Listed: true,
				Origin: actdomain.OriginDelegation, LastActivityAt: now.Add(-30 * time.Minute),
			})
		}))

		// First foreground OnRunEnded triggers FirstEnable + durable backfill marker.
		must(t, "first foreground OnRunEnded", db.InTx(ctx, func(txCtx context.Context, tx store.Tx) error {
			return f.svc.OnRunEnded(txCtx, tx, rundomain.RunEnded{
				Owner: f.owner, Branch: "b-trigger", Run: "r-1", Kind: rundomain.KindUser, Succeeded: true,
			})
		}))
		// Run Maintain: backfill must register b-hist-user (not b-hist-del) and clear marker.
		payload, err := json.Marshal(app.Task{Owner: f.owner, ScopeID: domain.DefaultScopeID, Epoch: 0})
		must(t, "encode maintain task", err)
		out := f.svc.Maintain(ctx, workapp.AttemptInput{Payload: payload})
		if out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("Maintain outcome = %+v, want succeeded", out)
		}
		f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			if _, ok, err := r.V2.GetCursor(f.owner, domain.DefaultScopeID, "b-hist-user"); err != nil || !ok {
				t.Fatalf("backfill missed b-hist-user: ok=%v err=%v", ok, err)
			}
			if _, ok, err := r.V2.GetCursor(f.owner, domain.DefaultScopeID, "b-hist-del"); err != nil || ok {
				t.Fatalf("backfill wrongly registered delegated b-hist-del: ok=%v err=%v", ok, err)
			}
			if pending, err := r.V2.Migrated(f.owner, domain.DefaultScopeID, "sys:backfill_pending"); err != nil || pending {
				t.Fatalf("backfill marker not cleared: pending=%v err=%v", pending, err)
			}
			return nil
		})

		// When prior legacy consolidation already exists (hasPrior=true),
		// FirstEnable backfill skips registering historical branches and clears the marker.
		fPrior := newFxWith(t, db, func(d app.Deps) app.Deps {
			d.Conv = convSvc
			d.Sessions = &reads
			return d
		})
		fPrior.enable(true)
		must(t, "seed prior activity", db.InTx(ctx, func(txCtx context.Context, tx store.Tx) error {
			return act.Bind(tx).Entries.Put(txCtx, actdomain.Entry{
				Owner: fPrior.owner, Tree: "t-prior", Branch: "b-prior-hist", Title: "prior", Listed: true,
				Origin: actdomain.OriginUser, LastActivityAt: now.Add(-time.Hour),
			})
		}))
		seedLegacyMemory(fPrior, legacyMemorySeed{
			Owner:          fPrior.owner,
			MaxThreadCount: 3,
		})
		must(t, "first enable on fPrior", db.InTx(ctx, func(txCtx context.Context, tx store.Tx) error {
			return fPrior.svc.OnRunEnded(txCtx, tx, rundomain.RunEnded{
				Owner: fPrior.owner, Branch: "b-prior-trig", Run: "r-prior", Kind: rundomain.KindUser, Succeeded: true,
			})
		}))
		pPrior, err := json.Marshal(app.Task{Owner: fPrior.owner, ScopeID: domain.DefaultScopeID, Epoch: 0})
		must(t, "encode fPrior maintain", err)
		if out := fPrior.svc.Maintain(ctx, workapp.AttemptInput{Payload: pPrior}); out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("fPrior Maintain = %+v, want succeeded", out)
		}
		fPrior.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			if _, ok, err := r.V2.GetCursor(fPrior.owner, domain.DefaultScopeID, "b-prior-hist"); err != nil || ok {
				t.Fatalf("hasPrior should skip registering b-prior-hist: ok=%v err=%v", ok, err)
			}
			if pending, err := r.V2.Migrated(fPrior.owner, domain.DefaultScopeID, "sys:backfill_pending"); err != nil || pending {
				t.Fatalf("hasPrior did not clear backfill marker: pending=%v err=%v", pending, err)
			}
			return nil
		})

		// Reset bumps epoch to 1. Simulate a stale v1 stage-1 output row left
		// over (e.g. from a rollback window): Maintain/Refresh at epoch 1 MUST NOT resurrect it.
		must(t, "reset", f.svc.Reset(ctx, f.owner))
		seedLegacyMemory(f, legacyMemorySeed{
			Owner: f.owner,
			Outputs: []legacyOutputSeed{{
				ThreadID: "stale-v1", Summary: "should not resurrect", GeneratedAt: now.Unix(),
			}},
		})
		p1, err := json.Marshal(app.Task{Owner: f.owner, ScopeID: domain.DefaultScopeID, Epoch: 1})
		must(t, "encode refresh epoch 1", err)
		if out := f.svc.Refresh(ctx, workapp.AttemptInput{Payload: p1}); out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("Refresh at epoch 1 = %+v, want succeeded", out)
		}
		listed, err := f.clouds.List(ctx, f.owner)
		must(t, "list after epoch-1 refresh", err)
		for p := range listed {
			if strings.Contains(p, "legacy-s1-stale-v1") {
				t.Fatalf("post-Reset Refresh resurrected legacy stage-1 output %s", p)
			}
		}
	})
}

// Cloud foreground card write (files WriteEntry.Put with PathPolicy.Commit
// enqueueing KindRefresh in the same Tx) racing concurrently with Reset
// (Cloud.DeleteIn under LockScope) must never deadlock on SQLite or PostgreSQL
// and must converge cleanly with reset_epoch advanced.
func TestCloudWriteCommitVsResetDeleteInRace(t *testing.T) {
	t.Parallel()
	migs := []store.Migrations{filesdata.Migrations(), memorydata.Migrations(), workdata.Migrations()}
	matrix.Run(t, migs, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		blobs, err := localfs.New(localfs.Config{Root: t.TempDir()})
		must(t, "localfs.New", err)
		t.Cleanup(func() { _ = blobs.Close() })
		cfg, err := filesapp.DeploymentConfig(1<<20, time.Minute)
		must(t, "filesapp.DeploymentConfig", err)

		var (
			f      *fx
			writer *filesapp.WriteEntry
		)
		f = newFxWith(t, db, func(d app.Deps) app.Deps {
			bind := filesapp.Binder{Rows: filesdata.Bind, Work: d.Work}
			writer = filesapp.NewWriteEntry(db, bind, blobs, d.Clock, cfg)
			d.Tree = &memorydata.SpaceTree{
				DB:      db,
				Bind:    memorydata.Binder(db),
				ReadB:   memorydata.ReadBinder(db),
				Space:   filesapp.NewSpace(db, bind, blobs, d.Clock, cfg, nil, time.Minute),
				Lister:  filesapp.NewListSpace(db, bind, cfg),
				Reader:  filesapp.NewReadEntry(db, bind, blobs, cfg),
				Writer:  writer,
				Deleter: filesapp.NewDeleteEntry(db, bind, d.Clock, cfg),
			}
			return d
		})
		for _, k := range filesworker.Kinds(nil) {
			must(t, "register files kind", f.reg.Register(k))
		}
		f.enable(true)

		// Seed a couple of cards before racing writes against Reset.
		cardRaw, err := domain.FormatCard(domain.Card{
			ID: "c-race", Title: "Race", Summary: "Concurrent cloud card.",
			Origin: domain.OriginExplicit, UpdatedAt: f.clock.Now(), Body: "body",
		})
		must(t, "format card", err)
		seedPath, err := filesdomain.ParsePath(domain.CloudRoot + "/" + domain.GlobalCardsPrefix + "seed.md")
		must(t, "parse seed path", err)
		_, err = writer.Do(ctx, filesapp.WriteRequest{
			Actor: filesdomain.Actor{Owner: f.owner}, Path: seedPath, Data: cardRaw, MediaType: "text/markdown",
		})
		must(t, "put seed card", err)

		pol := fgPolicy(t, f)
		var (
			wg    sync.WaitGroup
			errCh = make(chan error, 8)
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			for i := range 5 {
				rawPath := domain.CloudRoot + "/" + domain.GlobalCardsPrefix + "race-" + string(rune('a'+i)) + ".md"
				fp, err := filesdomain.ParsePath(rawPath)
				if err != nil {
					errCh <- err
					return
				}
				check := pol.CheckCommitFunc(toolrt.WriteCommit{Space: toolrt.PathSpaceCloud, Target: rawPath})
				if _, err := writer.Do(ctx, filesapp.WriteRequest{
					Actor: filesdomain.Actor{Owner: f.owner}, Path: fp, Data: cardRaw, MediaType: "text/markdown", Check: check,
				}); err != nil && !errors.Is(err, filesdomain.ErrVersionConflict) {
					errCh <- err
					return
				}
			}
		}()
		go func() {
			defer wg.Done()
			if err := f.svc.Reset(ctx, f.owner); err != nil {
				errCh <- err
			}
		}()
		wg.Wait()
		close(errCh)
		for err := range errCh {
			t.Fatalf("unexpected error in Cloud WriteCommit vs Reset race: %v", err)
		}
		if st := f.state(); st.ResetEpoch != 1 {
			t.Fatalf("post-race reset_epoch = %d, want 1", st.ResetEpoch)
		}
	})
}
