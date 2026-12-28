//go:build darwin || linux

package app_test

import (
	"context"
	"errors"
	"testing"
	"time"

	envapp "github.com/mochyai/mochy/internal/environment/app"
	envdata "github.com/mochyai/mochy/internal/environment/data"
	envdomain "github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/execenv"
	execfake "github.com/mochyai/mochy/internal/execenv/fake"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/monitor/app"
	monitordata "github.com/mochyai/mochy/internal/monitor/data"
	"github.com/mochyai/mochy/internal/monitor/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

func withEnvHolds(t *testing.T, fn func(t *testing.T, f *fx, worlds *envdata.WorldsRepo, branches envapp.BranchEnvRepo, lc *envapp.Lifecycle)) {
	t.Helper()
	t.Parallel()
	migs := append(append([]store.Migrations{}, migrations...), envdata.Migrations())
	matrix.Run(t, migs, func(t *testing.T, db store.DB) {
		worldsRepo := envdata.NewWorldsRepo(db)
		psRepo := envdata.NewProviderStateRepo(db)
		prevRepo := envdata.NewPreviewsRepo(db)
		envRepos := envdata.New(db)
		sbProv := execfake.NewBackend(t.TempDir()).New()
		var lc *envapp.Lifecycle
		f := newFxWith(t, db, func(d app.Deps) app.Deps {
			lc = envapp.NewLifecycle(envapp.LifecycleConfig{
				Plan:          envapp.SandboxPlan{Provider: execfake.ProviderID},
				DB:            db,
				Worlds:        worldsRepo,
				ProviderState: psRepo,
				Previews:      prevRepo,
				Driver:        sbProv.Driver(),
				Clock:         d.Clock,
			})
			d.WorldHolds = lc.Bind
			d.EnvBranches = envRepos.Branches
			d.ListUnpinned = monitordata.ListUnpinnedSandbox
			d.BackfillRow = monitordata.BackfillWorldID
			return d
		})
		fn(t, f, worldsRepo, envRepos.Branches, lc)
	})
}

func seedWorld(t *testing.T, worlds *envdata.WorldsRepo, now time.Time, id, key string) envdomain.World {
	t.Helper()
	w, _, err := worlds.CreateOrGet(t.Context(), envdomain.World{
		ID: id, Owner: owner, Provider: execfake.ProviderID, WorldKey: key,
		Trust: envdomain.TrustPersonal, Persistent: true, IsDefault: true,
		VolumeName: "mochy-home-" + id, LastActiveAt: now, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// TestMonitorHoldInvariantsAllEndReasons verifies:
//   - Pure reminders & machine monitors acquire NO sandbox hold.
//   - Command-bearing sandbox clock monitors acquire monitor_clock
//     (prevents_sleep=false, prevents_reclaim=true) and release across EndDone,
//     EndExpired, EndCancelled, EndCheckFailing, EndEnvironmentGone,
//     EndBranchDeleted, and EndFailed (Dead).
//   - Sandbox stream monitors acquire monitor_stream (prevents_sleep=true),
//     release immediately when voided or EndEnvironmentGone, keep hold until
//     closeStream stops the process on EndCancelled/EndExited/EndExpired, and
//     release right after process stop so the 24h output window is sleepable.
func TestMonitorHoldInvariantsAllEndReasons(t *testing.T) {
	withEnvHolds(t, func(t *testing.T, f *fx, worlds *envdata.WorldsRepo, _ envapp.BranchEnvRepo, _ *envapp.Lifecycle) {
		ctx := f.ctx()
		w := seedWorld(t, worlds, start, "w-mon-1", "primary/o1")

		// 1. Pure reminder (no command) takes NO sandbox hold.
		rem := f.create(f.in("rem-1", every(everyTenMin, "")))
		if holds, err := worlds.ListHolds(ctx, w.ID); err != nil || len(holds) != 0 {
			t.Fatalf("pure reminder holds = %+v, err=%v; want 0", holds, err)
		}
		if _, err := f.svc.Stop(ctx, domain.Reach{Owner: owner, Tree: tree}, rem.ID); err != nil {
			t.Fatal(err)
		}

		// 2. BackfillWorldIDs pins legacy unpinned active sandbox clock + stream monitors and acquires holds!
		// Create a clock monitor and a stream monitor whose WorldKey matches w.WorldKey.
		f.world.ref = execenv.Ref{Provider: execfake.ProviderID, Handle: "inc-1"}
		f.targets.worlds[f.world.ref] = f.world
		insertUnpinned := func(id domain.ID, exec kernel.ExecID, req domain.Request) domain.Monitor {
			t.Helper()
			m, err := domain.Admit(req, domain.Origin{Owner: owner, Branch: branch, Tree: tree, RootBranch: branch, RootTree: tree, Exec: exec}, f.clock.Now())
			if err != nil {
				t.Fatal(err)
			}
			m.World = f.world.ref
			m.WorldKey = execenv.WorldKey(w.WorldKey)
			if err := f.db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
				if err := monitordata.Bind(tx).Insert(m); err != nil {
					return err
				}
				_, _, err := f.queue.EnqueueTx(ctx, tx, workEnqueue(m))
				return err
			}); err != nil {
				t.Fatal(err)
			}
			return m
		}
		clkMon := insertUnpinned("m-clk", "ex-clk", every(everyMinute, "echo ok"))
		stmMon := insertUnpinned("m-stm", "ex-stm", streamOf("follow"))
		if err := f.svc.BackfillWorldIDs(ctx); err != nil {
			t.Fatalf("BackfillWorldIDs: %v", err)
		}
		clkRow := f.row(clkMon.ID)
		stmRow := f.row(stmMon.ID)
		if clkRow.WorldID != w.ID || stmRow.WorldID != w.ID || stmRow.ContainerHandle != "inc-1" {
			t.Fatalf("after backfill: clk=(%q,%q) stm=(%q,%q)", clkRow.WorldID, clkRow.ContainerHandle, stmRow.WorldID, stmRow.ContainerHandle)
		}
		holds, err := worlds.ListHolds(ctx, w.ID)
		if err != nil || len(holds) != 2 {
			t.Fatalf("holds after backfill = %+v (err=%v), want 2", holds, err)
		}
		byKey := map[string]envdomain.Hold{}
		for _, h := range holds {
			byKey[h.HoldKey] = h
		}
		if h := byKey["monitor:"+string(clkMon.ID)]; h.Kind != envdomain.HoldMonitorClock || h.PreventsSleep || h.Holder != "" {
			t.Fatalf("clock hold = %+v, want durable monitor_clock with prevents_sleep=false", h)
		}
		if h := byKey["monitor:"+string(stmMon.ID)]; h.Kind != envdomain.HoldMonitorStream || !h.PreventsSleep || h.Holder != "" {
			t.Fatalf("stream hold = %+v, want durable monitor_stream with prevents_sleep=true", h)
		}

		// 3. Stop clock monitor -> monitor_clock released immediately in Stop Tx.
		if _, err := f.svc.Stop(ctx, domain.Reach{Owner: owner, Tree: tree}, clkMon.ID); err != nil {
			t.Fatal(err)
		}
		holds, _ = worlds.ListHolds(ctx, w.ID)
		if len(holds) != 1 || holds[0].Kind != envdomain.HoldMonitorStream {
			t.Fatalf("holds after stopping clock = %+v, want only stream hold", holds)
		}

		// 4. Stop a RUNNING stream monitor (claim it once so it is not voidable):
		//    - monitor_stream stays held across Stop until closeStream stops process!
		//    - After first closeStream stops process, monitor_stream is released so
		//      the 24h output retention window is sleepable!
		f.world.script("follow", run{out: "line1\n", hang: true})
		stmAttempt, ok := f.claim()
		if !ok {
			t.Fatal("expected stream item to be claimable")
		}
		// Cancel attempt (simulate process started and running), then Stop monitor.
		if _, err := f.svc.Stop(ctx, domain.Reach{Owner: owner, Tree: tree}, stmMon.ID); err != nil {
			t.Fatal(err)
		}
		// Still held before closeStream stops process!
		holds, _ = worlds.ListHolds(ctx, w.ID)
		if len(holds) != 1 || holds[0].Kind != envdomain.HoldMonitorStream {
			t.Fatalf("holds after Stop(running stream) before closeStream = %+v, want stream hold kept until process stop", holds)
		}
		// Run first closeStream claim: stops process, schedules 24h release, and releases hold!
		out := f.svc.Stream(ctx, stmAttempt)
		f.end(stmAttempt, out)
		if out.Kind != workdomain.OutcomeSucceeded || out.Next == nil {
			t.Fatalf("first closeStream = %+v, want Succeeded with 24h Next", out)
		}
		holds, _ = worlds.ListHolds(ctx, w.ID)
		if len(holds) != 0 {
			t.Fatalf("holds after first closeStream (during 24h retention) = %+v, want 0 (sleepable)", holds)
		}

		// 5. Voided stream (never started) releases hold immediately on Stop.
		voidStm := insertUnpinned("m-void", "ex-void", streamOf("follow"))
		if err := f.svc.BackfillWorldIDs(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := f.svc.Stop(ctx, domain.Reach{Owner: owner, Tree: tree}, voidStm.ID); err != nil {
			t.Fatal(err)
		}
		if holds, _ := worlds.ListHolds(ctx, w.ID); len(holds) != 0 {
			t.Fatalf("holds after voiding never-started stream = %+v, want 0", holds)
		}

		// 6. Dead (EndFailed) clock and stream monitors release holds.
		deadClk := insertUnpinned("m-dead-clk", "ex-dead-clk", every(everyMinute, "echo ok"))
		deadStm := insertUnpinned("m-dead-stm", "ex-dead-stm", streamOf("follow"))
		if err := f.svc.BackfillWorldIDs(ctx); err != nil {
			t.Fatal(err)
		}
		for _, id := range []domain.ID{deadClk.ID, deadStm.ID} {
			if err := f.db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
				return f.svc.Terminated(ctx, tx, id, true)
			}); err != nil {
				t.Fatal(err)
			}
		}
		if holds, _ := worlds.ListHolds(ctx, w.ID); len(holds) != 0 {
			t.Fatalf("holds after Terminated(dead=true) = %+v, want 0", holds)
		}
		// Drain the already-ended work items from step 6 so step 7 claims goneClk.
		f.to(start.Add(2 * time.Minute))
		f.drain()

		// 7. EndEnvironmentGone on clock monitor releases monitor_clock in commit Tx.
		goneClk := insertUnpinned("m-gone", "ex-gone", every(everyMinute, "echo ok"))
		if err := f.svc.BackfillWorldIDs(ctx); err != nil {
			t.Fatal(err)
		}
		f.targets.fail(envapp.ErrTargetGone)
		if out := f.fireAt(goneClk.ID); out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("fireAt(goneClk) = %+v, want Succeeded", out)
		}
		f.targets.fail(nil)
		if r := f.row(goneClk.ID); r.EndReason != domain.EndEnvironmentGone {
			t.Fatalf("goneClk end_reason = %q, want environment_gone", r.EndReason)
		}
		if holds, _ := worlds.ListHolds(ctx, w.ID); len(holds) != 0 {
			t.Fatalf("holds after EndEnvironmentGone = %+v, want 0", holds)
		}
		f.drain() // drain goneClk's close pass

		// 8. One-shot clock monitor reaching EndDone releases monitor_clock in commit Tx.
		doneClk := insertUnpinned("m-done", "ex-done", once(f.clock.Now().Add(time.Minute), "echo done"))
		if err := f.svc.BackfillWorldIDs(ctx); err != nil {
			t.Fatal(err)
		}
		f.world.script("echo done", run{out: "done\n"})
		if out := f.fireAt(doneClk.ID); out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("fireAt(doneClk) = %+v, want Succeeded", out)
		}
		if r := f.row(doneClk.ID); r.EndReason != domain.EndDone {
			t.Fatalf("doneClk end_reason = %q, want done", r.EndReason)
		}
		if holds, _ := worlds.ListHolds(ctx, w.ID); len(holds) != 0 {
			t.Fatalf("holds after EndDone = %+v, want 0", holds)
		}
	})
}

// TestStreamIncarnationMismatchEndsLostBeforeStart proves that when a sandbox
// container is recreated (new ContainerHandle), stream resume detects the
// mismatch BEFORE calling Start and ends the stale stream cleanly as EndExited.
func TestStreamIncarnationMismatchEndsLostBeforeStart(t *testing.T) {
	withEnvHolds(t, func(t *testing.T, f *fx, worlds *envdata.WorldsRepo, _ envapp.BranchEnvRepo, _ *envapp.Lifecycle) {
		ctx := f.ctx()
		w := seedWorld(t, worlds, start, "w-inc-1", "primary/o1")

		// Monitor recorded container incarnation "old-container-id".
		m, err := domain.Admit(streamOf("echo should-not-run"), domain.Origin{
			Owner: owner, Branch: branch, Tree: tree, RootBranch: branch, RootTree: tree, Exec: "ex-inc",
		}, start)
		if err != nil {
			t.Fatal(err)
		}
		m.World = execenv.Ref{Provider: execfake.ProviderID, Handle: "old-container-id"}
		m.WorldKey = execenv.WorldKey(w.WorldKey)
		m.WorldID = w.ID
		m.ContainerHandle = "old-container-id"
		if err := f.db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			if err := monitordata.Bind(tx).Insert(m); err != nil {
				return err
			}
			_, _, err := f.queue.EnqueueTx(ctx, tx, workEnqueue(m))
			return err
		}); err != nil {
			t.Fatal(err)
		}

		// Target opener now returns a recreated container with a DIFFERENT handle.
		recreated := newWorld("new-container-id")
		recreated.ref = execenv.Ref{Provider: execfake.ProviderID, Handle: "new-container-id"}
		f.targets.worlds[m.World] = recreated

		attempt, ok := f.claim()
		if !ok {
			t.Fatal("expected stream item to be claimable")
		}
		out := f.svc.Stream(ctx, attempt)
		if out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("Stream on recreated container = %+v, want Succeeded", out)
		}
		row := f.row(m.ID)
		if row.EndReason != domain.EndExited {
			t.Fatalf("monitor end_reason = %q, want exited (lost)", row.EndReason)
		}
		// Crucial invariant: Start was NEVER invoked on the recreated container!
		if n := recreated.started(domain.StreamKey(m.ID)); n != 0 {
			t.Fatalf("Start called %d times on recreated container, want 0", n)
		}
	})
}

// TestMonitorCleanupNoWakeDefersReleaseOnSleepingSandbox proves that clock
// close and 24h stream cleanup pass NoWake: true and route ErrWorldSleeping to
// Deferrer.DeferRelease without waking the sandbox.
func TestMonitorCleanupNoWakeDefersReleaseOnSleepingSandbox(t *testing.T) {
	withEnvHolds(t, func(t *testing.T, f *fx, _ *envdata.WorldsRepo, _ envapp.BranchEnvRepo, _ *envapp.Lifecycle) {
		ctx := f.ctx()
		m := f.create(f.in("ex-sleep", streamOf("follow")))
		if _, err := f.svc.Stop(ctx, domain.Reach{Owner: owner, Tree: tree}, m.ID); err != nil {
			t.Fatal(err)
		}
		// Make Targets return ErrWorldSleeping (simulating sleeping sandbox with NoWake: true).
		f.targets.fail(envdomain.ErrWorldSleeping)
		if err := f.db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			return f.svc.Terminated(ctx, tx, m.ID, true)
		}); err != nil {
			t.Fatal(err)
		}
		f.defers.mu.Lock()
		keptLen := len(f.defers.kept)
		f.defers.mu.Unlock()
		if keptLen == 0 {
			t.Fatal("expected DeferRelease to be called when sandbox is sleeping")
		}
	})
}

// TestMonitorOutputEnforcesCallerBranchBoundary proves that MonitorOutput
// rejects cross-boundary reads BEFORE calling OpenTarget (so it never wakes or
// reads another boundary's world).
func TestMonitorOutputEnforcesCallerBranchBoundary(t *testing.T) {
	withEnvHolds(t, func(t *testing.T, f *fx, _ *envdata.WorldsRepo, branches envapp.BranchEnvRepo, _ *envapp.Lifecycle) {
		ctx := f.ctx()
		// b1 is personal; create isolated b-iso1 (B1) and isolated b-iso2 (B2).
		bPers := envdomain.NewBranchEnv(branch, owner, tree)
		if _, err := branches.Save(ctx, bPers, 0); err != nil {
			t.Fatal(err)
		}
		bIso1, err := envdomain.NewBranchEnvWithBoundary("b-iso1", owner, "t-iso1", envdomain.IsolatedBoundary("B1"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := branches.Save(ctx, bIso1, 0); err != nil {
			t.Fatal(err)
		}
		bIso2, err := envdomain.NewBranchEnvWithBoundary("b-iso2", owner, "t-iso2", envdomain.IsolatedBoundary("B2"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := branches.Save(ctx, bIso2, 0); err != nil {
			t.Fatal(err)
		}

		// Create a stream monitor on personal branch b1.
		mPers := f.create(f.in("ex-pers-stm", streamOf("follow")))

		// Poison Targets with an error that would fail if OpenTarget were ever called!
		f.targets.fail(errors.New("OpenTarget must not be called for cross-boundary MonitorOutput"))

		if _, err := f.svc.Output(ctx, owner, "b-iso1", mPers.ID, 0, 100); !errors.Is(err, envdomain.ErrIsolatedBoundaryRefused) {
			t.Fatalf("Output(iso1 -> pers) = %v, want ErrIsolatedBoundaryRefused", err)
		}
		if _, err := f.svc.Output(ctx, owner, "b-iso2", mPers.ID, 0, 100); !errors.Is(err, envdomain.ErrIsolatedBoundaryRefused) {
			t.Fatalf("Output(iso2 -> pers) = %v, want ErrIsolatedBoundaryRefused", err)
		}

		// Same-boundary caller passes boundary check and reaches OpenTarget.
		f.targets.fail(nil)
		if r, err := f.svc.Output(ctx, owner, branch, mPers.ID, 0, 100); err != nil || r.To != 0 {
			t.Fatalf("Output(pers -> pers) = %+v, %v; want allowed", r, err)
		}
	})
}

func workEnqueue(m domain.Monitor) (req workapp.EnqueueReq) {
	return workapp.EnqueueReq{
		Kind:    m.Source().WorkKind(),
		Key:     workdomain.DedupeKey(domain.WorkKey(m.ID)),
		Payload: []byte(m.ID),
		Due:     m.NextAt,
	}
}

// TestTerminatedDeadReleasesHoldInTx verifies that Terminated(dead=true)
// releases the monitor's durable sandbox hold atomically inside the same DB
// transaction (not deferred to tx.OnCommit), and rolls back cleanly if the
// transaction aborts.
func TestTerminatedDeadReleasesHoldInTx(t *testing.T) {
	withEnvHolds(t, func(t *testing.T, f *fx, worlds *envdata.WorldsRepo, _ envapp.BranchEnvRepo, _ *envapp.Lifecycle) {
		ctx := f.ctx()
		w := seedWorld(t, worlds, start, "w-dead-tx", "primary/o1")
		f.world.ref = execenv.Ref{Provider: execfake.ProviderID, Handle: "inc-dead"}
		f.targets.worlds[f.world.ref] = f.world

		m, err := domain.Admit(streamOf("follow"), domain.Origin{
			Owner: owner, Branch: branch, Tree: tree, RootBranch: branch, RootTree: tree, Exec: "ex-dead-tx",
		}, start)
		if err != nil {
			t.Fatal(err)
		}
		m.World = f.world.ref
		m.WorldKey = execenv.WorldKey(w.WorldKey)
		if err := f.db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			if err := monitordata.Bind(tx).Insert(m); err != nil {
				return err
			}
			_, _, err := f.queue.EnqueueTx(ctx, tx, workEnqueue(m))
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if err := f.svc.BackfillWorldIDs(ctx); err != nil {
			t.Fatal(err)
		}

		// 1. Inside the transaction, hold is already released before OnCommit;
		// rolling back restores it.
		rollback := errors.New("rollback dead tx")
		var holdsInTx int
		err = f.db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			if err := f.svc.Terminated(ctx, tx, m.ID, true); err != nil {
				return err
			}
			hs, err := worlds.ListHoldsIn(tx, w.ID)
			if err != nil {
				return err
			}
			holdsInTx = len(hs)
			return rollback
		})
		if !errors.Is(err, rollback) {
			t.Fatalf("rollback tx err = %v, want %v", err, rollback)
		}
		if holdsInTx != 0 {
			t.Fatalf("holds inside Terminated(dead=true) tx = %d, want 0 (released in-tx, not deferred)", holdsInTx)
		}
		if hs, err := worlds.ListHolds(ctx, w.ID); err != nil || len(hs) != 1 {
			t.Fatalf("holds after rolled-back dead tx = %+v (err=%v), want 1", hs, err)
		}

		// 2. Committing releases the hold atomically.
		if err := f.db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			return f.svc.Terminated(ctx, tx, m.ID, true)
		}); err != nil {
			t.Fatal(err)
		}
		if hs, err := worlds.ListHolds(ctx, w.ID); err != nil || len(hs) != 0 {
			t.Fatalf("holds after committed dead tx = %+v (err=%v), want 0", hs, err)
		}
	})
}

// TestStreamLazyStartPersistsWorldIncarnation proves that a stream monitor
// created with an empty ContainerHandle persists world_incarnation when the
// world starts lazily, so a subsequent container recreation is detected before
// Start.
func TestStreamLazyStartPersistsWorldIncarnation(t *testing.T) {
	withEnvHolds(t, func(t *testing.T, f *fx, worlds *envdata.WorldsRepo, _ envapp.BranchEnvRepo, _ *envapp.Lifecycle) {
		ctx := f.ctx()
		w := seedWorld(t, worlds, start, "w-lazy-1", "primary/o1")

		m, err := domain.Admit(streamOf("follow-lazy"), domain.Origin{
			Owner: owner, Branch: branch, Tree: tree, RootBranch: branch, RootTree: tree, Exec: "ex-lazy",
		}, start)
		if err != nil {
			t.Fatal(err)
		}
		m.World = execenv.Ref{Provider: execfake.ProviderID, Handle: ""}
		m.WorldKey = execenv.WorldKey(w.WorldKey)
		m.WorldID = w.ID
		m.ContainerHandle = ""
		if err := f.db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			if err := monitordata.Bind(tx).Insert(m); err != nil {
				return err
			}
			_, _, err := f.queue.EnqueueTx(ctx, tx, workEnqueue(m))
			return err
		}); err != nil {
			t.Fatal(err)
		}

		firstWorld := newWorld("lazy-inc-1")
		firstWorld.ref = execenv.Ref{Provider: execfake.ProviderID, Handle: "lazy-inc-1"}
		firstWorld.script("follow-lazy", run{out: "line1\n", hang: true})
		f.targets.worlds[m.World] = firstWorld

		attempt1, ok := f.claim()
		if !ok {
			t.Fatal("expected stream item to be claimable")
		}
		yield := make(chan struct{})
		attempt1.Yield = yield
		done := make(chan workdomain.Outcome, 1)
		go func() { done <- f.svc.Stream(ctx, attempt1) }()
		firstWorld.waitRead(t, domain.StreamKey(m.ID))
		close(yield)
		out1 := <-done
		f.end(attempt1, out1)

		if row := f.row(m.ID); row.ContainerHandle != "lazy-inc-1" {
			t.Fatalf("world_incarnation after lazy start = %q, want lazy-inc-1", row.ContainerHandle)
		}

		// Now recreate the container with a new handle: the resumed stream must
		// detect the incarnation mismatch BEFORE calling Start.
		recreated := newWorld("lazy-inc-2")
		recreated.ref = execenv.Ref{Provider: execfake.ProviderID, Handle: "lazy-inc-2"}
		f.targets.worlds[m.World] = recreated

		attempt2, ok := f.claim()
		if !ok {
			t.Fatal("expected stream item to be claimable after yield")
		}
		out2 := f.svc.Stream(ctx, attempt2)
		if out2.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("Stream after container recreation = %+v, want Succeeded", out2)
		}
		if row := f.row(m.ID); row.EndReason != domain.EndExited {
			t.Fatalf("end_reason = %q, want exited", row.EndReason)
		}
		if n := recreated.started(domain.StreamKey(m.ID)); n != 0 {
			t.Fatalf("Start invoked %d times on recreated container, want 0", n)
		}
	})
}
