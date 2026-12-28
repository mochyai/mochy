package data_test

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execution/app"
	executiondata "github.com/mochyai/mochy/internal/execution/data"
	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

// TestCutAfterLostFlushAck: a flush commits and its ack is lost, so its
// writes go back to the queue though they are durable. A Cut that comes
// before the next flush recognises them by seq, as the flush does: it hands
// out only the writes behind them, acknowledges the durable ones once, and
// an End on top of it succeeds. A durable row with other content at a
// queued seq is another writer's, and the Cut is refused as a lost seq CAS.
// A flush that was in flight during a Cut and then fails leaves its own
// writes in doubt for the next Cut.
func TestCutAfterLostFlushAck(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{executiondata.Migrations()}, func(t *testing.T, db store.DB) {
		t.Run("Cut", func(t *testing.T) { testCutAfterLostAck(t, newEnv(t, db)) })
		t.Run("CutAllDurable", func(t *testing.T) { testCutAllDurable(t, newEnv(t, db)) })
		t.Run("CutBehindForeignRow", func(t *testing.T) { testCutBehindForeignRow(t, newEnv(t, db)) })
		t.Run("CutDuringFailingFlush", func(t *testing.T) { testCutDuringFailingFlush(t, newEnv(t, db)) })
		t.Run("End", func(t *testing.T) { testEndAfterLostAck(t, db, nil) })
		t.Run("EndWithWriteBehind", func(t *testing.T) { testEndAfterLostAck(t, db, []string{"c"}) })
	})
}

// testCutAfterLostAck is the Cut itself: after a lost ack and a write
// queued behind it, the Cut holds only that write, expected right after the
// durable ones.
func testCutAfterLostAck(t *testing.T, e *env) {
	st, f := flakyStore(t, e, executiondata.BatchOptions{})
	b := st.Batcher()
	id, l := newStream(t, e)
	must(t, "gen start", appendChunks(t, e, id, 0, l, genStart(1, l.Gen, 1)))
	b.Opened(id, l, domain.KindTool)
	first := b.Write(id, l, []domain.Chunk{data(2, l.Gen, 1, "a"), data(3, l.Gen, 1, "b")})
	f.lose.Store(true)
	wantErr(t, "lost ack", b.Flush(bg), errAckLost)
	pendingAnswer(t, "requeued", first)
	behind := b.Write(id, l, []domain.Chunk{data(4, l.Gen, 1, "c")})

	must(t, "cut", e.db.InTx(bg, func(_ context.Context, tx store.Tx) error {
		cs, expected, err := b.Cut(tx, id)
		if err != nil {
			return err
		}
		if len(cs) != 1 || cs[0].Seq != 4 || expected != 3 {
			t.Fatalf("cut of %d chunks after %d, want the one write behind the durable ones, after 3", len(cs), expected)
		}
		return st.Bind(tx).Stream().Append(bg, id, expected, l, cs)
	}))
	must(t, "first", result(t, "first", first))
	must(t, "behind", result(t, "behind", behind))
	must(t, "flush", b.Flush(bg))
	if got, want := payloadsOf(t, e, id), []string{"", "a", "b", "c"}; !slices.Equal(got, want) {
		t.Fatalf("stream %q, want %q", got, want)
	}
}

// testCutAllDurable: when every queued write is already durable the Cut
// hands out nothing and leaves no cut open, as for an empty queue, so a
// later Cut of the same Tx takes the writes queued since.
func testCutAllDurable(t *testing.T, e *env) {
	st, f := flakyStore(t, e, executiondata.BatchOptions{})
	b := st.Batcher()
	id, l := newStream(t, e)
	must(t, "gen start", appendChunks(t, e, id, 0, l, genStart(1, l.Gen, 1)))
	b.Opened(id, l, domain.KindTool)
	first := b.Write(id, l, []domain.Chunk{data(2, l.Gen, 1, "a")})
	f.lose.Store(true)
	wantErr(t, "lost ack", b.Flush(bg), errAckLost)

	var later <-chan error
	must(t, "cuts", e.db.InTx(bg, func(_ context.Context, tx store.Tx) error {
		cs, _, err := b.Cut(tx, id)
		if err != nil || len(cs) != 0 {
			t.Fatalf("cut of the durable write: %d chunks, err %v; want none", len(cs), err)
		}
		must(t, "first", result(t, "first", first))
		later = b.Write(id, l, []domain.Chunk{data(3, l.Gen, 1, "b")})
		cs, expected, err := b.Cut(tx, id)
		if err != nil {
			return err
		}
		if len(cs) != 1 || expected != 2 {
			t.Fatalf("second cut of %d chunks after %d, want the one new write after 2", len(cs), expected)
		}
		return st.Bind(tx).Stream().Append(bg, id, expected, l, cs)
	}))
	must(t, "later", result(t, "later", later))
	if got, want := payloadsOf(t, e, id), []string{"", "a", "b"}; !slices.Equal(got, want) {
		t.Fatalf("stream %q, want %q", got, want)
	}
}

// testCutBehindForeignRow: the flush failed, and another writer put a
// different row at the seq the queued write wants. The Cut does not take
// the row for its own write.
func testCutBehindForeignRow(t *testing.T, e *env) {
	st, f := flakyStore(t, e, executiondata.BatchOptions{})
	b := st.Batcher()
	id, l := newStream(t, e)
	must(t, "gen start", appendChunks(t, e, id, 0, l, genStart(1, l.Gen, 1)))
	b.Opened(id, l, domain.KindTool)
	mine := b.Write(id, l, []domain.Chunk{data(2, l.Gen, 1, "mine")})
	f.refuse.Store(true)
	if err := b.Flush(bg); err == nil {
		t.Fatal("flush of a refused Tx succeeded")
	}
	f.refuse.Store(false)
	must(t, "foreign row", appendChunks(t, e, id, 1, l, data(2, l.Gen, 1, "theirs")))

	err := e.db.InTx(bg, func(_ context.Context, tx store.Tx) error {
		cs, expected, err := b.Cut(tx, id)
		if err != nil {
			return err
		}
		return st.Bind(tx).Stream().Append(bg, id, expected, l, cs)
	})
	wantErr(t, "cut over a foreign row", err, store.ErrSeqConflict)
	pendingAnswer(t, "write over a foreign row", mine)
	if got, want := payloadsOf(t, e, id), []string{"", "theirs"}; !slices.Equal(got, want) {
		t.Fatalf("stream %q, want %q", got, want)
	}
}

// headHookDB runs onHead once, before the next stream-head read through it.
type headHookDB struct {
	store.DB
	onHead func()
}

func (h *headHookDB) Logs() store.Logs { return headHookLogs{Logs: h.DB.Logs(), h: h} }

type headHookLogs struct {
	store.Logs
	h *headHookDB
}

func (l headHookLogs) Head(s store.Snapshot, table, key string) (kernel.Seq, string, error) {
	if hook := l.h.onHead; hook != nil {
		l.h.onHead = nil
		hook()
	}
	return l.Logs.Head(s, table, key)
}

// testCutDuringFailingFlush: a refused flush left a in doubt. A second
// flush of a and b commits and is still in flight when a Cut takes c and
// commits; then its ack is lost and a and b go back to the queue durable.
// The doubt belongs to the writes, not to the stream, so the Cut that took
// only c does not clear it: the next Cut finds a and b durable,
// acknowledges them and hands out only d.
func testCutDuringFailingFlush(t *testing.T, e *env) {
	f := &flakyDB{DB: e.db}
	h := &headHookDB{DB: f}
	st, err := executiondata.New(h, executiondata.BatchOptions{Period: time.Hour})
	must(t, "store", err)
	b := st.Batcher()
	id, l := newStream(t, e)
	must(t, "gen start", appendChunks(t, e, id, 0, l, genStart(1, l.Gen, 1)))
	b.Opened(id, l, domain.KindTool)
	ra := b.Write(id, l, []domain.Chunk{data(2, l.Gen, 1, "a")})
	f.refuse.Store(true)
	if err := b.Flush(bg); err == nil {
		t.Fatal("flush of a refused Tx succeeded")
	}
	f.refuse.Store(false)
	rb := b.Write(id, l, []domain.Chunk{data(3, l.Gen, 1, "b")})

	committed, release, flushed := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	f.lose.Store(true)
	f.onLost = func() { close(committed); <-release }
	go func() { flushed <- b.Flush(bg) }()
	<-committed
	settle := sync.OnceFunc(func() {
		close(release)
		wantErr(t, "lost ack", <-flushed, errAckLost)
	})
	// Tripwire: a doubt kept per stream would make the first Cut read Head,
	// and the flush would fail inside that read. Kept per write, only the
	// second Cut reads Head, after the explicit settle below.
	h.onHead = settle
	rc := b.Write(id, l, []domain.Chunk{data(4, l.Gen, 1, "c")})
	cut := func(what string) {
		must(t, what, e.db.InTx(bg, func(_ context.Context, tx store.Tx) error {
			cs, expected, err := b.Cut(tx, id)
			if err != nil || len(cs) == 0 {
				return err
			}
			return st.Bind(tx).Stream().Append(bg, id, expected, l, cs)
		}))
	}
	cut("first cut")
	settle()
	rd := b.Write(id, l, []domain.Chunk{data(5, l.Gen, 1, "d")})
	cut("second cut")
	for name, r := range map[string]<-chan error{"a": ra, "b": rb, "c": rc, "d": rd} {
		must(t, name, result(t, name, r))
	}
	if got, want := payloadsOf(t, e, id), []string{"", "a", "b", "c", "d"}; !slices.Equal(got, want) {
		t.Fatalf("stream %q, want %q", got, want)
	}
}

// testEndAfterLostAck is the user-visible end: a tool emits, its flush
// loses the ack, and End comes before the next flush. The tool ends once,
// its output in the stream once, then the Seal.
func testEndAfterLostAck(t *testing.T, db store.DB, behind []string) {
	f := &flakyDB{DB: db}
	st, err := executiondata.New(f, executiondata.BatchOptions{Period: time.Hour})
	must(t, "store", err)
	svc, err := app.New(app.Deps{
		Tx: f, Bind: st.Bind, Leases: db.Leases(), Batcher: st.Batcher(), Tail: st, Hints: db.Hints(),
		Work: &workRec{}, Clock: logicalclock.New(time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)),
		Holds: db.Process(), Runs: st.Runs(),
	})
	must(t, "service", err)
	e := &env{db: f, st: st, svc: svc}

	id, lease := startRoot(t, e, domain.KindTool, "")
	a, err := e.svc.OpenAttempt(bg, id, *lease, 0, false, nil)
	must(t, "open", err)
	must(t, "emit", e.svc.Emit(a, 1, payloads("a", "b")))
	f.lose.Store(true)
	wantErr(t, "lost ack", st.Batcher().Flush(bg), errAckLost)
	if len(behind) > 0 {
		must(t, "emit behind", e.svc.Emit(a, 1, payloads(behind...)))
	}

	must(t, "end", e.svc.End(bg, a, domain.Outcome{Status: domain.Completed}, domain.ResultRef{}))
	want := append(append([]string{"", "a", "b"}, behind...), "")
	if got := payloadsOf(t, e, id); !slices.Equal(got, want) {
		t.Fatalf("stream %q, want %q", got, want)
	}
	if ks := streamKinds(t, e, id); ks[len(ks)-1] != domain.ChunkSeal {
		t.Fatalf("stream kinds %v: no Seal last", ks)
	}
	if x, _ := get(t, e, id); !x.IsEnded() {
		t.Fatalf("tool %s after End", x.State())
	}
}
