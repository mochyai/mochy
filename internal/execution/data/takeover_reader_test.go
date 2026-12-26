package data_test

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execution/app"
	executiondata "github.com/mochyai/mochy/internal/execution/data"
	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

// writesVia is an env whose service reads through e's database and writes
// through st, a store on a database that can refuse its writes (flakyStore).
func writesVia(t *testing.T, e *env, st *executiondata.Store) *env {
	t.Helper()
	svc, err := app.New(app.Deps{
		Tx: e.db, Bind: st.Bind, Leases: e.db.Leases(), Batcher: st.Batcher(), Tail: st, Hints: e.db.Hints(),
		Work: e.work, Clock: logicalclock.New(t0), Holds: e.db.Process(), Runs: st.Runs(),
	})
	must(t, "service", err)
	return &env{db: e.db, st: st, svc: svc, work: e.work}
}

// followed is a Follow of id from zero, collecting what it yields.
type followed struct {
	items chan app.FollowItem
	err   chan error
}

func follows(t *testing.T, e *env, id kernel.ExecID) *followed {
	t.Helper()
	ctx, cancel := context.WithTimeout(bg, 3*testkit.Patience)
	f := &followed{items: make(chan app.FollowItem, 64), err: make(chan error, 1)}
	done := make(chan struct{})
	t.Cleanup(func() {
		cancel()
		<-done
	})
	go func() {
		defer close(done)
		defer close(f.items)
		for it, err := range e.svc.Follow(ctx, owner, id, kernel.Cursor{}) {
			if err != nil {
				f.err <- err
				return
			}
			select {
			case f.items <- it:
			case <-ctx.Done():
				return
			}
		}
	}()
	return f
}

// until takes items until one is a data chunk with payload p, failing when
// the reader ends or errs first.
func (f *followed) until(t *testing.T, p string) {
	t.Helper()
	for it := range f.items {
		if it.Chunk != nil && it.Chunk.Kind == domain.ChunkData && string(it.Chunk.Payload) == p {
			return
		}
	}
	select {
	case err := <-f.err:
		t.Fatalf("reader failed before %q: %v", p, err)
	default:
		t.Fatalf("reader ended before %q", p)
	}
}

// rest takes everything until the reader ends, and returns it.
func (f *followed) rest(t *testing.T) []app.FollowItem {
	t.Helper()
	var out []app.FollowItem
	for it := range f.items {
		out = append(out, it)
	}
	select {
	case err := <-f.err:
		t.Fatalf("reader failed: %v", err)
	default:
	}
	return out
}

// shown renders the chunks a reader shows after its last reset, the history
// it ends with: a reset withdraws every chunk shown before it.
func shown(items []app.FollowItem) []string {
	var out []string
	for _, it := range items {
		if it.Reset {
			out = out[:0]
		}
		if it.Chunk != nil {
			out = append(out, fmt.Sprintf("%s/%d/%s", it.Chunk.Kind, it.Chunk.Gen, it.Chunk.Payload))
		}
	}
	return out
}

// TestRefusedGenIsWithdrawnFromLiveReaders (commits-4#69): every write of a
// gen is refused, so what it emitted reached its live readers and never the
// stream. The next holder opens a new gen. The live reader is told the
// output is withdrawn, and the history it ends with, like the one a reader
// that starts afterwards reads, holds only the new gen's output.
func TestRefusedGenIsWithdrawnFromLiveReaders(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{executiondata.Migrations()}, func(t *testing.T, db store.DB) {
		base := newEnv(t, db)
		st, down := flakyStore(t, base, executiondata.BatchOptions{})
		e := writesVia(t, base, st)
		id, l := startRun(t, e)
		a, err := e.svc.OpenAttempt(bg, id, l, 1, false, nil)
		must(t, "open", err)
		live := follows(t, e, id)

		down.refuse.Store(true)
		must(t, "emit lost-1", e.svc.Emit(a, 1, payloads("lost-1")))
		must(t, "emit lost-2", e.svc.Emit(a, 1, payloads("lost-2")))
		live.until(t, "lost-2") // the reader showed both
		if err := st.Batcher().Flush(bg); err == nil {
			t.Fatal("flush on a database that refuses writes returned nil")
		}
		down.refuse.Store(false)
		if n := tail(t, base, id); n != 1 {
			t.Fatalf("durable tail %d, want 1: nothing of the refused gen is durable", n)
		}

		next := takeover(t, base, l)
		b, err := e.svc.OpenAttempt(bg, id, next, 1, false, nil)
		must(t, "takeover attempt", err)
		select { // its queued writes are answered stale once the new gen opened
		case <-a.Done():
		case <-time.After(testkit.Patience):
			t.Fatal("the refused gen's attempt is still open after the takeover")
		}
		wantErr(t, "the refused gen writes again", e.svc.Emit(a, 1, payloads("zombie")), app.ErrLeaseLost)
		must(t, "emit new", e.svc.Emit(b, 1, payloads("new")))
		must(t, "flush", st.Batcher().Flush(bg))
		must(t, "end", e.svc.End(bg, b, domain.Outcome{Status: domain.Completed}, domain.ResultRef{}))

		want := []string{
			fmt.Sprintf("%s/%d/", domain.ChunkGenStart, next.Gen),
			fmt.Sprintf("%s/%d/new", domain.ChunkData, next.Gen),
			fmt.Sprintf("%s/%d/", domain.ChunkSeal, next.Gen),
		}
		if got := shown(live.rest(t)); !slices.Equal(got, want) {
			t.Fatalf("live reader ends with %q, want %q", got, want)
		}
		if got := shown(follows(t, base, id).rest(t)); !slices.Equal(got, want) {
			t.Fatalf("a reader that starts after the takeover reads %q, want %q", got, want)
		}
	})
}
