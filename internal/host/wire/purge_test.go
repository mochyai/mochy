package wire

import (
	"context"
	"errors"
	"testing"
	"time"

	captureworker "github.com/mochyai/mochy/internal/capture/worker"
	"github.com/mochyai/mochy/internal/execution/job"
	hostdomain "github.com/mochyai/mochy/internal/host/domain"
	inboxworker "github.com/mochyai/mochy/internal/inbox/worker"
	monitorworker "github.com/mochyai/mochy/internal/monitor/worker"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// liveItems counts the live items of kind.
func liveItems(t *testing.T, db store.DB, kind string) int {
	t.Helper()
	var n int
	err := db.Read(t.Context(), func(_ context.Context, rh store.Snapshot) error {
		q := query.Of(rh)

		return q.QueryRow(`SELECT COUNT(*) FROM work_items WHERE kind = ? AND state IN (1, 2, 3)`, kind).Scan(&n)
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// TestPurgeKindsRunOnBoot: two processes on one store each join work.purge,
// the execution.purge chain (old execution_repo.go:53-58), capture.sweep,
// inbox.purge and monitor.purge at Start; each kind keeps one live item,
// and all of them run.
func TestPurgeKindsRunOnBoot(t *testing.T) {
	t.Parallel()
	matrix.One(t, Migrations(), func(t *testing.T, db store.DB) {
		plan := testPlan(t, hostdomain.BinaryServer, hostdomain.FormSingle, "")
		var stacks []*stack
		clock := logicalclock.New(time.Now())
		for range 2 {
			s, err := buildStack(t.Context(), db, testKeys(t), plan, catalogWith(nil), Options{}, "", nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := RegisterKinds(s.Kinds, s.Jobs, nil); err != nil {
				t.Fatal(err)
			}
			s.Clock = clock
			stacks = append(stacks, s)
		}
		// Both boot requests use the same logical purge window.
		for _, s := range stacks {
			s.JoinPurges(t.Context())
		}

		for _, kind := range []string{string(workapp.PurgeKind), job.PurgeKind, string(captureworker.SweepKind),
			string(inboxworker.KindPurge), string(monitorworker.PurgeKind)} {
			if n := liveItems(t, db, kind); n != 1 {
				t.Errorf("%s: %d live items after two boots, want 1", kind, n)
			}
		}
		clock.AdvanceTo(time.Now())
		w := stacks[0].worker(db)
		w.Start(context.WithoutCancel(t.Context()))
		defer w.Drain(context.WithoutCancel(t.Context()), time.Second)
		for _, kind := range []workdomain.KindName{workapp.PurgeKind, job.PurgeKind, captureworker.SweepKind,
			inboxworker.KindPurge, monitorworker.PurgeKind} {
			testkit.EventuallyNoError(t, string(kind)+" to run once", testkit.Patience, func() error {
				if ranOnce(t, db, kind) {
					return nil
				}
				return errors.New("not yet")
			})
		}
		if n := liveItems(t, db, job.PurgeKind); n != 1 {
			t.Errorf("execution.purge: %d live links after a run, want 1", n)
		}
	})
}

// ranOnce reports an item of kind that ran an attempt without failing:
// work.purge rescheduled itself, an execution.purge link succeeded.
func ranOnce(t *testing.T, db store.DB, kind workdomain.KindName) bool {
	t.Helper()
	var n int
	err := db.Read(t.Context(), func(_ context.Context, rh store.Snapshot) error {
		q := query.Of(rh)

		return q.QueryRow(`SELECT COUNT(*) FROM work_items WHERE kind = ? AND seq >= 1 AND failures = 0
			AND state IN (?, ?)`, string(kind), int(workdomain.Scheduled), int(workdomain.Succeeded)).Scan(&n)
	})
	if err != nil {
		t.Fatal(err)
	}
	return n > 0
}
