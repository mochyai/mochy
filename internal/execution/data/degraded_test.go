package data_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execution/app"
	executiondata "github.com/mochyai/mochy/internal/execution/data"
	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/bustest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

// envWith is newEnv with batch options o; a non-zero Period runs the
// batcher until the test ends.
func envWith(t *testing.T, db store.DB, o executiondata.BatchOptions) *env {
	t.Helper()
	st, err := executiondata.New(db, o)
	must(t, "store", err)
	w := &workRec{}
	svc, err := app.New(app.Deps{
		Tx: db, Bind: st.Bind, Leases: db.Leases(), Batcher: st.Batcher(), Tail: st, Hints: db.Hints(),
		Work: w, Clock: logicalclock.New(time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)),
		Holds: db.Process(),
	})
	must(t, "service", err)
	if o.Period > 0 {
		running(t, st.Batcher())
	}
	return &env{db: db, st: st, svc: svc, work: w}
}

// TestFollowDegradedBus: on a bus that loses, merges, repeats and delays
// stream Hints and never delivers at once, making every loss up with a
// Resync, readers still read a live stream to its Seal without losing or
// repeating a chunk: a reader in the writing process, with the stream
// flushed every period and only at its cuts, and on PG a reader in another
// process. The matrix cases that read through Follow run on it too.
func TestFollowDegradedBus(t *testing.T) {
	t.Parallel()
	matrix.Reopen(t, []store.Migrations{executiondata.Migrations()}, "", func(t *testing.T, open func(*testing.T) store.DB) {
		db := open(t)
		for _, c := range []struct {
			name string
			fn   func(*testing.T, *env)
		}{
			{"ServiceToolLifecycle", testServiceToolLifecycle},
			{"ServiceRollbackResume", testServiceRollbackResume},
			{"ServiceRoundVoid", testServiceRoundVoid},
			{"PurgeEnded", testPurgeEnded},
		} {
			t.Run(c.name, func(t *testing.T) { c.fn(t, newEnv(t, db)) })
		}
		for _, atCut := range []bool{false, true} {
			t.Run(fmt.Sprintf("LiveInProcess/atCut=%v", atCut), func(t *testing.T) {
				w := envWith(t, db, executiondata.BatchOptions{Period: 5 * time.Millisecond, RunsAtCut: atCut})
				followLive(t, w, w)
			})
		}
		if db.Engine() == store.EnginePG {
			// The Seal's Hint is the one wake another process's reader has
			// no other way to get; repeating the run makes losing it, and
			// so relying on the Resync, near certain.
			r := envWith(t, open(t), executiondata.BatchOptions{Period: time.Hour})
			for i := range 8 {
				t.Run(fmt.Sprintf("LiveOtherProcess/%d", i), func(t *testing.T) {
					followLive(t, envWith(t, db, executiondata.BatchOptions{Period: 5 * time.Millisecond}), r)
				})
			}
		}
	}, matrix.HintBus(bustest.Degraded(t)))
}

// followLive writes a run of three rounds on w, each cut, with chunks
// spaced so readers wait on wakes, while r's Follow reads it from zero.
// The run ends only once the reader has read every chunk before the Seal
// and every earlier Hint has had time to arrive, so the Seal's Hint, or the
// Resync for losing it, is the reader's only wake. The reader must see
// every seq once, in order, and end at the Seal.
func followLive(t *testing.T, w, r *env) {
	t.Helper()
	id, l := startRun(t, w)
	a, err := w.svc.OpenAttempt(bg, id, l, 1, false, nil)
	must(t, "open", err)
	read := make(chan int64, 64)
	got := make(chan []int64, 1)
	errs := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(bg, bustest.Wait)
		defer cancel()
		var seqs []int64
		for it, err := range r.svc.Follow(ctx, owner, id, kernel.Cursor{}) {
			if err != nil {
				errs <- err
				return
			}
			if it.Chunk == nil || it.Reset && it.Chunk.Seq != 1 {
				errs <- fmt.Errorf("reset at %+v after %v", it, seqs)
				return
			}
			seqs = append(seqs, it.Chunk.Seq)
			read <- it.Chunk.Seq
		}
		got <- seqs
	}()
	for round := 1; round <= 3; round++ {
		for range 5 {
			must(t, "emit", w.svc.Emit(a, round, payloads("x")))
			time.Sleep(3 * time.Millisecond)
		}
		if round < 3 {
			cut(t, w, a)
		}
	}
	must(t, "flush", w.st.Batcher().Flush(bg))
	last := a.Head().Tail
	for deadline := time.After(bustest.Wait); ; {
		select {
		case s := <-read:
			if s < last {
				continue
			}
		case err := <-errs:
			t.Fatal(err)
		case <-deadline:
			t.Fatalf("reader did not reach seq %d", last)
		}
		break
	}
	time.Sleep(200 * time.Millisecond) // every earlier Hint has arrived
	must(t, "end", w.svc.End(bg, a, domain.Outcome{Status: domain.Completed}, domain.ResultRef{}))
	var seqs []int64
	select {
	case seqs = <-got:
	case err := <-errs:
		t.Fatal(err)
	}
	const want = 1 + 15 + 1 // GenStart, the data, the Seal
	if len(seqs) != want {
		t.Fatalf("read %d chunks %v, want %d", len(seqs), seqs, want)
	}
	for i, s := range seqs {
		if s != int64(i+1) {
			t.Fatalf("chunk %d has seq %d: %v", i, s, seqs)
		}
	}
}

// cut commits a's round as the run's writes do, under CutTx: a cut that
// loses the stream CAS to this process's flush in flight reruns once it
// settled.
func cut(t *testing.T, w *env, a *app.Attempt) {
	t.Helper()
	must(t, "cut", w.svc.CutTx(bg, a.Lease(), func() error {
		return w.db.InTx(bg, func(_ context.Context, tx store.Tx) error { return w.svc.CutRoundIn(bg, w.st.Bind(tx), a) })
	}))
}
