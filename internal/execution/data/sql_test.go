package data_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execution/app"
	executiondata "github.com/mochyai/mochy/internal/execution/data"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/logicalclock"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// lockWaits tells testLockRoots when its second Tx is blocked on the lock.
var lockWaits storetest.LockWaits

func TestMigrationParity(t *testing.T) {
	t.Parallel()
	storetest.CheckMigrationParity(t, []store.Migrations{executiondata.Migrations()})
}

// env is one engine's store, batcher and service.
type env struct {
	db   store.DB
	st   *executiondata.Store
	svc  *app.Service
	work *workRec
}

// workRec records the items a stop voided; they commit with the caller's
// Tx only because the test reads them after Do returns.
type workRec struct {
	mu        sync.Mutex
	cancelled []workdomain.ItemID
}

func (w *workRec) VoidTx(_ context.Context, tx store.Tx, ref workapp.ItemRef) error {
	item := workdomain.ItemID(ref.ID)
	tx.OnCommit(func() { w.mu.Lock(); w.cancelled = append(w.cancelled, item); w.mu.Unlock() })
	return nil
}

func (w *workRec) WakeTx(context.Context, store.Tx, workapp.ItemRef, time.Time) error { return nil }

func newEnv(t *testing.T, db store.DB) *env {
	t.Helper()
	st, err := executiondata.New(db, executiondata.BatchOptions{Period: time.Hour})
	must(t, "store", err)
	w := &workRec{}
	svc, err := app.New(app.Deps{
		Tx: db, Bind: st.Bind, Leases: db.Leases(), Batcher: st.Batcher(), Tail: st, Hints: db.Hints(),
		Work: w, Clock: logicalclock.New(time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)),
		Holds: db.Process(), Runs: st.Runs(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return &env{db: db, st: st, svc: svc, work: w}
}

// hold Acquires key in u's Tx as this process, Holding it for the test as
// a writer that keeps using it does.
func (e *env) hold(t *testing.T, key string, u app.Unit) (kernel.LeaseRef, error) {
	e.holdKey(t, key)
	return e.db.Leases().Acquire(u.Tx(), key)
}

// holdKey marks key in use by this process until the test ends, as a
// writer that keeps using it does. A lease taken in one Tx and driven by
// an attempt opened in another gets no Hold from that attempt, so its key
// must be Held here or the store's renewal lets it go as unused.
func (e *env) holdKey(t *testing.T, key string) {
	t.Helper()
	_, done := e.db.Process().Hold(bg, key)
	t.Cleanup(done)
}

func TestMatrix(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		fn   func(*testing.T, *env)
	}{
		{"ExecutionRepo", testExecutionRepo},
		{"Ended", testEnded},
		{"Descendants", testDescendants},
		{"StreamFence", testStreamFence},
		{"StreamHead", testStreamHead},
		{"StreamRound", testStreamRound},
		{"StreamKept", testStreamKept},
		{"EarlyStops", testEarlyStops},
		{"StopWatchPeer", testStopWatchPeer},
		{"BatchNoGenStart", testBatchNoGenStart},
		{"BatchFlush", testBatchFlush},
		{"StreamWakeSplit", testStreamWakeSplit},
		{"BatchZombie", testBatchZombie},
		{"BatchZombieAlone", testBatchZombieAlone},
		{"BatchCutSettlesWithTx", testBatchCutSettlesWithTx},
		{"BatchSettled", testBatchSettled},
		{"BatchAdoptParentFence", testBatchAdoptParentFence},
		{"BatchRefusedStreamLostAlone", testBatchRefusedStreamLostAlone},
		{"BatchRefusedStreamAlone", testBatchRefusedStreamAlone},
		{"BatchDownDatabaseLosesNoStream", testBatchDownDatabaseLosesNoStream},
		{"BatchLostAck", testBatchLostAck},
		{"BatchLostAckBehindCut", testBatchLostAckBehindCut},
		{"BatchLostAckTwiceAroundCut", testBatchLostAckTwiceAroundCut},
		{"BatchForeignPrefix", testBatchForeignPrefix},
		{"BatchTailPastBatch", testBatchTailPastBatch},
		{"BatchByteBound", testBatchByteBound},
		{"BatchBackoff", testBatchBackoff},
		{"BatchRunsAtCut", testBatchRunsAtCut},
		{"BatchRunsAtCutEarly", testBatchRunsAtCutEarly},
		{"ServiceToolLifecycle", testServiceToolLifecycle},
		{"ServiceHandover", testServiceHandover},
		{"ServiceRollbackResume", testServiceRollbackResume},
		{"ServiceCancelVsStart", testServiceCancelVsStart},
		{"ServiceCrossOwner", testServiceCrossOwner},
		{"ServiceRoundVoid", testServiceRoundVoid},
		{"ServiceEndTree", testServiceEndTree},
		{"ServiceQuestion", testServiceQuestion},
		{"ForegroundTree", testForegroundTree},
		{"LockRoots", testLockRoots},
		{"LiveBranchRuns", testLiveBranchRuns},
		{"ServiceCancelIdempotent", testServiceCancelIdempotent},
		{"NUL", testNUL},
		{"PurgeEnded", testPurgeEnded},
		{"PurgeStops", testPurgeStops},
		{"PurgeIsBatched", testPurgeIsBatched},
	}
	matrix.Run(t, []store.Migrations{executiondata.Migrations()}, func(t *testing.T, db store.DB) {
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) { c.fn(t, newEnv(t, db)) })
		}
	}, matrix.Wrap(lockWaits.Wrap))
}

func must(t *testing.T, what string, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
}

func wantErr(t *testing.T, what string, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("%s: err = %v, want %v", what, err, want)
	}
}

// newID is unique across the cases sharing one instance.
func newID(prefix string) kernel.ExecID {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return kernel.ExecID(prefix + "-" + hex.EncodeToString(b))
}

func do(t *testing.T, e *env, fn func(u app.Unit) error) error {
	t.Helper()
	return e.db.InTx(context.Background(), func(_ context.Context, tx store.Tx) error { return fn(e.st.Bind(tx)) })
}
