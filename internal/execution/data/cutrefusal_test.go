package data_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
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
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// settleSpy tells a test when a caller waits in Settled, and whether
// Settled came back before the test let the cut's Tx go.
type settleSpy struct {
	app.StreamBatcher
	waiting  chan struct{} // closed by the first Settled
	once     sync.Once
	released atomic.Bool // set just before the test lets the Tx go
	early    atomic.Bool // a Settled returned before that
}

func (s *settleSpy) Settled(ctx context.Context) error {
	s.once.Do(func() { close(s.waiting) })
	err := s.StreamBatcher.Settled(ctx)
	if err == nil && !s.released.Load() {
		s.early.Store(true)
	}
	return err
}

// spiedEnv is newEnv with the service's batcher behind spy.
func spiedEnv(t *testing.T, db store.DB) (*env, *settleSpy) {
	t.Helper()
	st, err := executiondata.New(db, executiondata.BatchOptions{Period: time.Hour})
	must(t, "store", err)
	spy := &settleSpy{StreamBatcher: st.Batcher(), waiting: make(chan struct{})}
	w := &workRec{}
	svc, err := app.New(app.Deps{
		Tx: db, Bind: st.Bind, Leases: db.Leases(), Batcher: spy, Tail: st, Hints: db.Hints(),
		Work: w, Clock: logicalclock.New(time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)),
		Holds: db.Process(), Runs: st.Runs(),
	})
	must(t, "service", err)
	return &env{db: db, st: st, svc: svc, work: w}, spy
}

// toolUnderRun is a root run with a live foreground tool whose "out" chunk
// is queued in the batcher, not yet written.
type toolUnderRun struct {
	root, tool kernel.ExecID
	rl, tl     kernel.LeaseRef
	ra, ta     *app.Attempt
	item       workdomain.ItemID
}

func startToolUnderRun(t *testing.T, e *env) toolUnderRun {
	t.Helper()
	var f toolUnderRun
	var err error
	f.root, f.rl = startRun(t, e)
	f.ra, err = e.svc.OpenAttempt(bg, f.root, f.rl, 1, false, nil)
	must(t, "open root", err)
	rx, _ := get(t, e, f.root)
	f.tool = newID("tool")
	_, tl, err := e.svc.Start(bg, app.StartCmd{ID: f.tool, Kind: domain.KindTool, Parent: f.root, Delivery: domain.Foreground,
		Owner: "o1", Branch: rx.Placement().Branch, RootRun: rx.Placement().RootRun})
	must(t, "start tool", err)
	f.tl = *tl
	f.ta, err = e.svc.OpenAttempt(bg, f.tool, f.tl, 0, false, f.ra)
	must(t, "open tool", err)
	must(t, "tool emit", e.svc.Emit(f.ta, 1, payloads("out")))
	f.item = workdomain.ItemID(newID("cont"))
	return f
}

// handOver turns the tool background in u, binding f.item.
func (f toolUnderRun) handOver(ctx context.Context, e *env, u app.Unit) error {
	return e.svc.SetDeliveryIn(ctx, u, app.SetDeliveryCmd{ID: f.tool, D: domain.Background, Item: f.item, Attempt: f.ta, Handle: []byte("h")})
}

// streamKinds reads id's chunk kinds in order.
func streamKinds(t *testing.T, e *env, id kernel.ExecID) []domain.ChunkKind {
	t.Helper()
	var cs []domain.Chunk
	must(t, "read", do(t, e, func(u app.Unit) error {
		var err error
		cs, err = u.Stream().ReadRange(bg, id, 1, 1000)
		return err
	}))
	ks := make([]domain.ChunkKind, len(cs))
	for i, c := range cs {
		ks[i] = c.Kind
	}
	return ks
}

// TestCutRefusedByOpenTxWaitsForIt: a write that moves a foreground tool
// without its tree's root lock can meet another Tx's cut of the tool's
// stream still open. The refused Tx rolls back and, outside any Tx, waits
// for the cut's Tx to end before it reruns, and then judges the tool as it
// is: a tool handed over is no longer in the foreground of its parent, an
// attempt that closed refuses its End, an ended tool refuses a hand-over.
// None of them is a failure of the refused call. This needs two concurrent
// Txs, so it has no SQLite leg.
func TestCutRefusedByOpenTxWaitsForIt(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		// hold is the Tx whose cut stays outstanding until it commits.
		hold func(ctx context.Context, e *env, u app.Unit, f toolUnderRun) error
		// second runs outside it and meets the outstanding cut first.
		second func(ctx context.Context, e *env, f toolUnderRun) error
		want   error // second's result once the holder committed; nil for success
		after  func(t *testing.T, e *env, f toolUnderRun)
	}{
		{
			name: "ToolEndAfterHandOver",
			hold: func(ctx context.Context, e *env, u app.Unit, f toolUnderRun) error { return f.handOver(ctx, e, u) },
			second: func(ctx context.Context, e *env, f toolUnderRun) error {
				return e.svc.End(ctx, f.ta, domain.Outcome{Status: domain.Completed}, domain.ResultRef{})
			},
			want: app.ErrAttemptClosed,
			after: func(t *testing.T, e *env, f toolUnderRun) {
				x, _ := get(t, e, f.tool)
				if x.IsEnded() || x.Delivery() != domain.Background || x.Work() != f.item {
					t.Fatalf("tool ended %v delivery %s work %q; want live, background, bound to %s", x.IsEnded(), x.Delivery(), x.Work(), f.item)
				}
				wantKinds(t, streamKinds(t, e, f.tool), domain.ChunkGenStart, domain.ChunkData)
			},
		},
		{
			name: "HandOverAfterToolEnd",
			hold: func(ctx context.Context, e *env, u app.Unit, f toolUnderRun) error {
				return e.svc.EndIn(ctx, u, f.ta, domain.Outcome{Status: domain.Completed}, domain.ResultRef{})
			},
			second: func(ctx context.Context, e *env, f toolUnderRun) error {
				return e.svc.SetDelivery(ctx, app.SetDeliveryCmd{ID: f.tool, D: domain.Background, Item: f.item, Attempt: f.ta, Handle: []byte("h")})
			},
			want: domain.ErrAlreadyEnded,
			after: func(t *testing.T, e *env, f toolUnderRun) {
				x, _ := get(t, e, f.tool)
				if !x.IsEnded() || x.Work() != "" {
					t.Fatalf("tool ended %v work %q; want ended with no continuation bound", x.IsEnded(), x.Work())
				}
				wantKinds(t, streamKinds(t, e, f.tool), domain.ChunkGenStart, domain.ChunkData, domain.ChunkSeal)
			},
		},
		{
			name: "ParentEndAfterHandOver",
			hold: func(ctx context.Context, e *env, u app.Unit, f toolUnderRun) error { return f.handOver(ctx, e, u) },
			second: func(ctx context.Context, e *env, f toolUnderRun) error {
				return e.svc.CutTx(ctx, f.rl, func() error {
					return e.db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
						return e.svc.EndTree(ctx, e.st.Bind(tx), f.root, f.rl, domain.Outcome{Status: domain.Completed}, domain.ResultRef{})
					}, store.Fenced(f.rl))
				})
			},
			after: func(t *testing.T, e *env, f toolUnderRun) {
				r, _ := get(t, e, f.root)
				x, _ := get(t, e, f.tool)
				if !r.IsEnded() || x.IsEnded() || x.Delivery() != domain.Background {
					t.Fatalf("root ended %v, tool ended %v delivery %s; want the root ended and the tool live in the background", r.IsEnded(), x.IsEnded(), x.Delivery())
				}
				wantKinds(t, streamKinds(t, e, f.tool), domain.ChunkGenStart, domain.ChunkData)
			},
		},
	}
	t.Run("pg", func(t *testing.T) {
		migs := []store.Migrations{executiondata.Migrations()}
		dsn := matrix.Storage(t, store.EnginePG, migs)
		db, err := matrix.OpenWith(store.EnginePG, nil)(t.Context(), dsn, migs)
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		t.Cleanup(func() { _ = db.Close() })
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				e, spy := spiedEnv(t, db)
				f := startToolUnderRun(t, e)
				ctx, cancel := context.WithTimeout(t.Context(), 3*testkit.Patience)
				defer cancel()

				held, release := make(chan struct{}), make(chan struct{})
				let := sync.OnceFunc(func() { close(release) })
				defer let()
				holderErr := make(chan error, 1)
				go func() {
					holderErr <- db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
						if err := c.hold(ctx, e, e.st.Bind(tx), f); err != nil {
							return err
						}
						close(held)
						<-release
						return nil
					})
				}()
				select {
				case <-held:
				case err := <-holderErr:
					t.Fatalf("holder ended before it held the cut: %v", err)
				}

				done := make(chan error, 1)
				go func() { done <- c.second(ctx, e, f) }()
				select {
				case <-spy.waiting:
				case err := <-done:
					t.Fatalf("second call returned %v while another Tx's cut was outstanding; it must wait for that Tx", err)
				}
				spy.released.Store(true)
				let()
				must(t, "holder", <-holderErr)
				err := <-done
				if c.want == nil {
					must(t, "second call", err)
				} else if !errors.Is(err, c.want) {
					t.Fatalf("second call = %v, want %v", err, c.want)
				}
				if spy.early.Load() {
					t.Fatal("Settled returned while the cut's Tx was still open")
				}
				c.after(t, e, f)
			})
		}
	})
}

func wantKinds(t *testing.T, got []domain.ChunkKind, want ...domain.ChunkKind) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("stream kinds %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("stream kinds %v, want %v", got, want)
		}
	}
}
