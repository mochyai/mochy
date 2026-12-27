package data_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	memorydata "github.com/mochyai/mochy/internal/memory/data"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit"
)

func TestV2MigrationParityAndLegacyPreserved(t *testing.T) {
	t.Parallel()
	matrix.CheckMigrationParity(t, []store.Migrations{memorydata.Migrations()})

	runMatrix(t, func(t *testing.T, db store.DB) {
		// Verify all 5 legacy pipeline tables still exist untouched alongside the v2 tables.
		legacyTables := []string{
			"memory_stage1_outputs",
			"memory_stage1_progress",
			"memory_consolidation_progress",
			"memory_threads",
			"memory_runs",
		}
		v2Tables := []string{
			"memory_cursors",
			"memory_card_stats",
			"memory_card_read_dedup",
			"memory_state",
			"memory_vectors",
		}
		err := db.Read(t.Context(), func(_ context.Context, h store.Snapshot) error {
			for _, tbl := range append(legacyTables, v2Tables...) {
				rows, err := query.Of(h).Query("SELECT * FROM " + tbl + " LIMIT 0")
				if err != nil {
					return err
				}
				if err := rows.Close(); err != nil {
					return err
				}
			}
			return nil
		})
		must(t, "check tables", err)
	})
}

func v2Tx(t *testing.T, db store.DB, fn func(v2 *memorydata.V2Store) error) {
	t.Helper()
	must(t, "v2 tx", db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
		return fn(memorydata.NewV2Store(tx, db.Engine()))
	}))
}

func TestV2DualSegmentForkCursorAndEpochFence(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		o := newOwner()
		scope := domain.DefaultScopeID
		t1 := time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)

		// Advance parent cursor to seq 10.
		v2Tx(t, db, func(v2 *memorydata.V2Store) error {
			if _, err := v2.ScheduleBranchDue(o, scope, "parent", t1); err != nil {
				return err
			}
			_, err := v2.AdvanceCursor(o, scope, "parent", 10, nil, 0)
			return err
		})

		// Fork child1 at forkSeq 6 (< 10): inherited clamped to 6, child branch_up_to_seq starts at 0.
		var child1 domain.Cursor
		v2Tx(t, db, func(v2 *memorydata.V2Store) error {
			var err error
			child1, err = v2.InitForkCursor(o, scope, "child1", "parent", 6)
			return err
		})
		if child1.InheritedParentBranch != "parent" || child1.InheritedUpToSeq != 6 || child1.BranchUpToSeq != 0 || child1.Closed {
			t.Fatalf("unexpected child1 cursor: %+v", child1)
		}

		// Replay InitForkCursor is idempotent.
		v2Tx(t, db, func(v2 *memorydata.V2Store) error {
			again, err := v2.InitForkCursor(o, scope, "child1", "parent", 99)
			if err != nil {
				return err
			}
			if again.InheritedUpToSeq != 6 || again.BranchUpToSeq != 0 {
				t.Fatalf("replay mutated cursor: %+v", again)
			}
			return nil
		})

		// Fork child2 at forkSeq 15 (> 10): inherited stays at parent's 10.
		var child2 domain.Cursor
		v2Tx(t, db, func(v2 *memorydata.V2Store) error {
			var err error
			child2, err = v2.InitForkCursor(o, scope, "child2", "parent", 15)
			return err
		})
		if child2.InheritedUpToSeq != 10 || child2.BranchUpToSeq != 0 {
			t.Fatalf("unexpected child2 cursor: %+v", child2)
		}

		// Advance child1 monotonically; smaller seq must not roll it back.
		v2Tx(t, db, func(v2 *memorydata.V2Store) error {
			if _, err := v2.AdvanceCursor(o, scope, "child1", 4, nil, 0); err != nil {
				return err
			}
			if _, err := v2.AdvanceCursor(o, scope, "child1", 2, nil, 0); err != nil {
				return err
			}
			got, found, err := v2.GetCursor(o, scope, "child1")
			if err != nil || !found || got.BranchUpToSeq != 4 || got.InheritedUpToSeq != 6 {
				t.Fatalf("cursor after monotonic check = %+v, found=%v, err=%v", got, found, err)
			}
			return nil
		})

		// Closing a branch prevents scheduling; historically tainted rows remain
		// preserved on reset for lossless N-1 rollback while closed branches stay closed.
		v2Tx(t, db, func(v2 *memorydata.V2Store) error {
			if _, err := v2.MarkCursorClosed(o, scope, "parent"); err != nil {
				return err
			}
			if _, err := v2.ScheduleBranchDue(o, scope, "parent", t1); err != nil {
				return err
			}
			got, _, err := v2.GetCursor(o, scope, "parent")
			if err != nil {
				return err
			}
			if !got.Closed || got.DueAt != nil {
				t.Fatalf("closed branch must stay closed and unscheduled, got %+v", got)
			}
			return nil
		})
		// Seed a historically tainted (non-closed) cursor directly to verify ResetScope
		// preserves its tainted bit for lossless N-1 rollback while resetting progress.
		must(t, "seed historical tainted", db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
			_, err := query.Of(tx).Exec(`INSERT INTO memory_cursors
(owner, scope_id, branch_id, branch_up_to_seq, due_at, tainted, closed, reset_epoch)
VALUES (?, ?, ?, ?, NULL, ?, ?, ?)`, string(o), scope, "hist-tainted", 7, true, false, 0)
			return err
		}))

		// Reset bumps epoch; stale expectedEpoch must fail AdvanceCursor with ErrEpochMismatch.
		// Non-tainted cursors (including ordinary closed ones) are deleted; historically
		// tainted cursors survive with progress/due cleared and tainted=true untouched
		// so N-1 rollback remains lossless.
		var newEpoch int64
		v2Tx(t, db, func(v2 *memorydata.V2Store) error {
			var err error
			newEpoch, err = v2.ResetScope(o, scope)
			return err
		})
		if newEpoch != 1 {
			t.Fatalf("reset epoch = %d, want 1", newEpoch)
		}
		err := db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
			_, err := memorydata.NewV2Store(tx, db.Engine()).AdvanceCursor(o, scope, "child1", 8, nil, 0)
			return err
		})
		if !errors.Is(err, domain.ErrEpochMismatch) {
			t.Fatalf("stale AdvanceCursor err = %v, want ErrEpochMismatch", err)
		}
		v2Tx(t, db, func(v2 *memorydata.V2Store) error {
			for _, id := range []kernel.BranchID{"child1", "parent"} {
				if _, found, err := v2.GetCursor(o, scope, id); err != nil || found {
					t.Fatalf("non-tainted %s should be deleted on reset, found=%v err=%v", id, found, err)
				}
			}
			// Historically tainted (non-closed) cursor survived with progress cleared and is
			// schedulable again under the new release while keeping tainted=true in SQL.
			gotHist, found, err := v2.GetCursor(o, scope, "hist-tainted")
			if err != nil || !found || gotHist.Closed || gotHist.BranchUpToSeq != 0 || gotHist.DueAt != nil || gotHist.ResetEpoch != newEpoch {
				t.Fatalf("hist-tainted after reset = (%+v, found=%v, err=%v)", gotHist, found, err)
			}
			if minDue, err := v2.ScheduleBranchDue(o, scope, "hist-tainted", t1); err != nil || minDue == nil {
				t.Fatalf("ScheduleBranchDue on hist-tainted after reset = %v, %v, want scheduled", minDue, err)
			}
			return nil
		})
		// Verify raw tainted bit on hist-tainted is still true after reset + schedule.
		must(t, "check raw tainted", db.Read(t.Context(), func(_ context.Context, h store.Snapshot) error {
			var tainted bool
			if err := query.Of(h).QueryRow(
				`SELECT tainted FROM memory_cursors WHERE owner = ? AND scope_id = ? AND branch_id = ?`,
				string(o), scope, "hist-tainted",
			).Scan(&tainted); err != nil {
				return err
			}
			if !tainted {
				t.Fatal("hist-tainted bit was cleared, breaking lossless N-1 rollback")
			}
			return nil
		}))
	})
}

func TestV2ScheduleDueMinDueAndOrdering(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		o := newOwner()
		scope := "work"
		base := time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC)

		v2Tx(t, db, func(v2 *memorydata.V2Store) error {
			min1, err := v2.ScheduleBranchDue(o, scope, "b1", base.Add(30*time.Minute))
			if err != nil || min1 == nil || !min1.Equal(base.Add(30*time.Minute)) {
				t.Fatalf("min1 = %v, %v", min1, err)
			}
			min2, err := v2.ScheduleBranchDue(o, scope, "b2", base.Add(5*time.Minute))
			if err != nil || min2 == nil || !min2.Equal(base.Add(5*time.Minute)) {
				t.Fatalf("min2 = %v, %v", min2, err)
			}
			// Fixed-window debounce: re-scheduling b2 while it already has a
			// pending due_at keeps its earlier due_at (5m) rather than pushing
			// it out to 20m.
			min3, err := v2.ScheduleBranchDue(o, scope, "b2", base.Add(20*time.Minute))
			if err != nil || min3 == nil || !min3.Equal(base.Add(5*time.Minute)) {
				t.Fatalf("min3 = %v, %v", min3, err)
			}
			// Same for b1: keeping its original 30m window; b2 (5m) remains earliest.
			min4, err := v2.ScheduleBranchDue(o, scope, "b1", base.Add(time.Minute))
			if err != nil || min4 == nil || !min4.Equal(base.Add(5*time.Minute)) {
				t.Fatalf("min4 = %v, %v", min4, err)
			}
			if _, err := v2.ScheduleBranchDue(o, scope, "b3", base.Add(15*time.Minute)); err != nil {
				return err
			}

			oldest, err := v2.ListDueCursors(o, scope, base.Add(35*time.Minute), true, 10)
			if err != nil {
				return err
			}
			if len(oldest) != 3 || oldest[0].BranchID != "b2" || oldest[1].BranchID != "b3" || oldest[2].BranchID != "b1" {
				t.Fatalf("oldest due = %+v", oldest)
			}
			newest, err := v2.ListDueCursors(o, scope, base.Add(35*time.Minute), false, 10)
			if err != nil {
				return err
			}
			if len(newest) != 3 || newest[0].BranchID != "b1" || newest[1].BranchID != "b3" || newest[2].BranchID != "b2" {
				t.Fatalf("newest due = %+v", newest)
			}

			// Closing b2 removes it from min(due_at); b3 (15m) becomes earliest.
			min5, err := v2.MarkCursorClosed(o, scope, "b2")
			if err != nil || min5 == nil || !min5.Equal(base.Add(15*time.Minute)) {
				t.Fatalf("min5 after close = %v, %v", min5, err)
			}
			return nil
		})
	})
}

func TestV2CardStatsDedupAndFrontpageHidden(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		o := newOwner()
		scope := domain.DefaultScopeID
		card := "global/cards/go-rules.md"
		t1 := time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC)
		t2 := t1.Add(time.Minute)

		v2Tx(t, db, func(v2 *memorydata.V2Store) error {
			if err := v2.TouchCardUsed(o, scope, "memory:/global/cards/go-rules.md", t1, t1); !errors.Is(err, domain.ErrInvalidRelPath) {
				t.Fatalf("pseudo-URI err = %v, want ErrInvalidRelPath", err)
			}
			if err := v2.TouchCardUsed(o, scope, card, t2, t1); err != nil {
				return err
			}
			// Out-of-order older touch never regresses last_used_at.
			if err := v2.TouchCardUsed(o, scope, card, t1, t1); err != nil {
				return err
			}
			t3 := t2.Add(time.Minute)
			if err := v2.TouchCardUsed(o, scope, card, t3, t3); err != nil {
				return err
			}

			list, err := v2.ListCardStats(o, scope)
			if err != nil || len(list) != 1 || list[0].RelPath != card {
				t.Fatalf("ListCardStats = %+v, %v", list, err)
			}
			got := list[0]
			if !got.CreatedAt.Equal(t1) || got.LastUsedAt == nil || !got.LastUsedAt.Equal(t3) {
				t.Fatalf("unexpected stats: %+v", got)
			}
			// Atomic cutoff guard: a cutoff <= t3 must NOT delete the freshly touched row.
			if err := v2.DeleteCardStatsForPaths(o, scope, []string{card}, t3); err != nil {
				return err
			}
			list, err = v2.ListCardStats(o, scope)
			if err != nil || len(list) != 1 {
				t.Fatalf("cutoff <= last_used_at wrongly deleted fresh row: %+v, %v", list, err)
			}
			// Cutoff > max(created_at, last_used_at) deletes the stale row.
			if err := v2.DeleteCardStatsForPaths(o, scope, []string{card}, t3.Add(time.Second)); err != nil {
				return err
			}
			list, err = v2.ListCardStats(o, scope)
			if err != nil || len(list) != 0 {
				t.Fatalf("ListCardStats after DeleteCardStatsForPaths = %+v, %v", list, err)
			}
			return nil
		})
	})
}

func TestV2MemoryStateBaselinesAndResetIsolation(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		o := newOwner()
		otherOwner := newOwner()
		t1 := time.Date(2026, 11, 2, 14, 0, 0, 0, time.UTC)
		t2 := t1.Add(time.Hour)

		v2Tx(t, db, func(v2 *memorydata.V2Store) error {
			en1, err := v2.EnsureEnabledAt(o, "s1", t1)
			if err != nil || !en1.Equal(t1) {
				t.Fatalf("EnsureEnabledAt 1 = %v, %v", en1, err)
			}
			en2, err := v2.EnsureEnabledAt(o, "s1", t2)
			if err != nil || !en2.Equal(t1) {
				t.Fatalf("EnsureEnabledAt 2 overwrote first time: %v, %v", en2, err)
			}

			acq, err := v2.TryAcquireActiveRun(o, "s1", "run-1", domain.ActiveTarget{Branch: "b-1", ToSeq: 7}, nil, 0)
			if err != nil || !acq {
				t.Fatalf("TryAcquireActiveRun 1 = %v, %v", acq, err)
			}
			acq2, err := v2.TryAcquireActiveRun(o, "s1", "run-2", domain.ActiveTarget{}, nil, 0)
			if err != nil || acq2 {
				t.Fatalf("TryAcquireActiveRun concurrent = %v, %v, want false", acq2, err)
			}
			if st, _, err := v2.GetState(o, "s1"); err != nil || st.ActiveRunID != "run-1" ||
				st.Active != (domain.ActiveTarget{Branch: "b-1", ToSeq: 7}) {
				t.Fatalf("active = %q %+v, %v; want run-1 holding the acquired target", st.ActiveRunID, st.Active, err)
			}
			relWrong, err := v2.ReleaseActiveRun(o, "s1", "run-2", t2)
			if err != nil || relWrong {
				t.Fatalf("ReleaseActiveRun wrong id = %v, %v", relWrong, err)
			}
			relOK, err := v2.ReleaseActiveRun(o, "s1", "run-1", t2)
			if err != nil || !relOK {
				t.Fatalf("ReleaseActiveRun = %v, %v", relOK, err)
			}
			if st, _, err := v2.GetState(o, "s1"); err != nil || st.ActiveRunID != "" || st.Active != (domain.ActiveTarget{}) {
				t.Fatalf("active after release = %q %+v, %v; want cleared", st.ActiveRunID, st.Active, err)
			}

			if err := v2.SaveSummaryState(o, "s1", 0, domain.SummaryStatePatch{
				Tokens:    map[string]string{domain.GlobalSummaryRelPath: "tok-1"},
				Summaries: map[string]string{domain.GlobalSummaryRelPath: "# Global\n"},
			}); err != nil {
				return err
			}
			if err := v2.SaveSummaryState(o, "s1", 0, domain.SummaryStatePatch{
				Tokens: map[string]string{"space:/.agents/memories/global/summary.md": "bad"},
			}); !errors.Is(err, domain.ErrInvalidRelPath) {
				t.Fatalf("pseudo-URI baseline err = %v, want ErrInvalidRelPath", err)
			}

			fc, err := v2.RecordRunFailure(o, "s1", t2.Add(5*time.Minute), t2)
			if err != nil || fc != 1 {
				t.Fatalf("RecordRunFailure = %d, %v", fc, err)
			}
			st, found, err := v2.GetState(o, "s1")
			if err != nil || !found {
				t.Fatalf("GetState = %+v, %v, %v", st, found, err)
			}
			if st.FailCount != 1 || st.BackoffUntil == nil ||
				st.LastTokens[domain.GlobalSummaryRelPath] != "tok-1" ||
				st.LastGeneratedSummaries[domain.GlobalSummaryRelPath] != "# Global\n" {
				t.Fatalf("unexpected state: %+v", st)
			}
			if err := v2.RecordRunSuccess(o, "s1", t2.Add(time.Minute)); err != nil {
				return err
			}

			// Seed sibling scope and another owner to verify ResetScope isolation.
			if _, err := v2.ScheduleBranchDue(o, "s1", "b1", t2); err != nil {
				return err
			}
			if _, err := v2.ScheduleBranchDue(o, "s2", "b2", t2); err != nil {
				return err
			}
			if _, err := v2.ScheduleBranchDue(otherOwner, "s1", "b3", t2); err != nil {
				return err
			}

			epoch, err := v2.ResetScope(o, "s1")
			if err != nil || epoch != 1 {
				t.Fatalf("ResetScope = %d, %v", epoch, err)
			}
			if err := v2.SaveSummaryState(o, "s1", 0, domain.SummaryStatePatch{
				Tokens:    map[string]string{},
				Summaries: map[string]string{},
			}); !errors.Is(err, domain.ErrEpochMismatch) {
				t.Fatalf("stale SaveSummaryState err = %v, want ErrEpochMismatch", err)
			}
			if _, found, err := v2.GetCursor(o, "s1", "b1"); err != nil || found {
				t.Fatalf("s1 cursor should be cleared, found=%v err=%v", found, err)
			}
			if _, found, err := v2.GetCursor(o, "s2", "b2"); err != nil || !found {
				t.Fatalf("s2 cursor must survive s1 reset, found=%v err=%v", found, err)
			}
			if _, found, err := v2.GetCursor(otherOwner, "s1", "b3"); err != nil || !found {
				t.Fatalf("other owner cursor must survive reset, found=%v err=%v", found, err)
			}
			return nil
		})
	})
}

func TestV2ConcurrentMinDueActiveRunAndDedup(t *testing.T) {
	t.Parallel()
	var lw storetest.LockWaits
	matrix.Run(t, migrations, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		o := newOwner()
		scope := domain.DefaultScopeID
		base := time.Date(2026, 11, 2, 15, 0, 0, 0, time.UTC)

		// 1. Concurrent ScheduleBranchDue across 8 branches: every transaction
		// succeeds and the final scope-wide MinDueAt equals the earliest dueAt.
		const workers = 8
		errs := make(chan error, workers)
		var wg sync.WaitGroup
		for i := range workers {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				branch := kernel.BranchID("br-" + string(rune('a'+idx)))
				due := base.Add(time.Duration(workers-idx) * time.Minute)
				err := db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
					_, err := memorydata.NewV2Store(tx, db.Engine()).ScheduleBranchDue(o, scope, branch, due)
					return err
				})
				errs <- err
			}(i)
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			must(t, "concurrent schedule", err)
		}
		var finalMin *time.Time
		v2Tx(t, db, func(v2 *memorydata.V2Store) error {
			var err error
			finalMin, err = v2.MinDueAt(o, scope)
			return err
		})
		wantMin := base.Add(time.Minute)
		if finalMin == nil || !finalMin.Equal(wantMin) {
			t.Fatalf("final MinDueAt = %v, want %v", finalMin, wantMin)
		}

		// 2. Concurrent TryAcquireActiveRun CAS: exactly one caller wins.
		wins := make(chan bool, workers)
		raceErrs := make(chan error, workers)
		for i := range workers {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				runID := kernel.RunID("run-" + string(rune('a'+idx)))
				var ok bool
				err := db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
					var err error
					ok, err = memorydata.NewV2Store(tx, db.Engine()).TryAcquireActiveRun(o, scope, runID, domain.ActiveTarget{}, nil, 0)
					return err
				})
				raceErrs <- err
				wins <- ok
			}(i)
		}
		wg.Wait()
		close(wins)
		close(raceErrs)
		for err := range raceErrs {
			must(t, "active run race", err)
		}
		winCount := 0
		for ok := range wins {
			if ok {
				winCount++
			}
		}
		if winCount != 1 {
			t.Fatalf("TryAcquireActiveRun winners = %d, want 1", winCount)
		}

		// 3. Concurrent TouchCardUsed with distinct timestamps monotonically
		// retains the maximum timestamp with zero SQL/race errors.
		touchErrs := make(chan error, workers)
		maxTouch := base.Add(time.Duration(workers-1) * time.Second)
		for i := range workers {
			wg.Add(1)
			at := base.Add(time.Duration(i) * time.Second)
			go func() {
				defer wg.Done()
				err := db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
					return memorydata.NewV2Store(tx, db.Engine()).TouchCardUsed(o, scope, "global/cards/race.md", at, base)
				})
				touchErrs <- err
			}()
		}
		wg.Wait()
		close(touchErrs)
		for err := range touchErrs {
			must(t, "touch race", err)
		}
		v2Tx(t, db, func(v2 *memorydata.V2Store) error {
			list, err := v2.ListCardStats(o, scope)
			if err != nil || len(list) != 1 || list[0].RelPath != "global/cards/race.md" || list[0].LastUsedAt == nil || !list[0].LastUsedAt.Equal(maxTouch) {
				t.Fatalf("race card stats = %+v, want max last_used_at=%v, err=%v", list, maxTouch, err)
			}
			return nil
		})

		// 4. On PostgreSQL, prove deterministic LockScope serialization between
		// two concurrent transactions updating due_at on different branches:
		// tx2 blocks on LockScope until tx1 commits, so tx2's computed min(due_at)
		// sees tx1's earlier due_at instead of overwriting it with a later one.
		if db.Engine() == store.EnginePG {
			oPG := newOwner()
			// Seed memory_state row so FOR UPDATE locks an existing row cleanly.
			v2Tx(t, db, func(v2 *memorydata.V2Store) error {
				return v2.LockScope(oPG, scope)
			})
			tx1Locked := make(chan struct{})
			releaseTx1 := make(chan struct{})
			tx1Done := make(chan error, 1)
			go func() {
				tx1Done <- db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
					v2 := memorydata.NewV2Store(tx, db.Engine())
					if _, err := v2.ScheduleBranchDue(oPG, scope, "pg-early", base.Add(time.Minute)); err != nil {
						return err
					}
					close(tx1Locked)
					<-releaseTx1
					return nil
				})
			}()
			select {
			case <-tx1Locked:
			case <-time.After(testkit.Patience):
				t.Fatal("tx1 never acquired scope lock")
			}

			var tx2Min *time.Time
			tx2Done := make(chan error, 1)
			go func() {
				tx2Done <- db.InTx(lw.Watch(ctx), func(_ context.Context, tx store.Tx) error {
					var err error
					tx2Min, err = memorydata.NewV2Store(tx, db.Engine()).ScheduleBranchDue(oPG, scope, "pg-late", base.Add(30*time.Minute))
					return err
				})
			}()
			lw.Await(t, 1)
			close(releaseTx1)
			must(t, "pg tx1", <-tx1Done)
			must(t, "pg tx2", <-tx2Done)
			if tx2Min == nil || !tx2Min.Equal(base.Add(time.Minute)) {
				t.Fatalf("pg tx2 MinDueAt = %v, want tx1's earlier %v", tx2Min, base.Add(time.Minute))
			}
		}
	}, matrix.Wrap(lw.Wrap))
}
