package loop_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	runapp "github.com/mochyai/mochy/internal/run/app"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	loopdomain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/store"
	storeapp "github.com/mochyai/mochy/internal/store/app"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/sqlite"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

// acquire takes the branch's WriterKey lease, as run.attempt's claim does.
// write admits a new run and holds its writer lease at the branch head.
// chunks reads the durable stream of w's root execution.
// pending is the branch's claimable plan at at.
func TestOpenStreamStaleGen(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, d fx) {
		w := write(t, d, "1")
		stale := w
		err := d.DB.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			if err := d.DB.Leases().Release(tx, w.Ref.Lease); err != nil {
				return err
			}
			_, err := storetest.Take(t, d.DB, tx, w.Ref.Lease.Key)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := writes(d).OpenStream(ctx, stale, 1, loopapp.Resume{}); !errors.Is(err, loopapp.ErrFenced) {
			t.Fatalf("OpenStream = %v, want ErrFenced", err)
		}
		if n := count(chunks(t, d, w), execdomain.ChunkGenStart); n != 0 {
			t.Fatalf("%d GenStarts written, want 0", n)
		}
	})
}

func TestEmitNeedsOpenStream(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, d fx) {
		w := write(t, d, "1")
		c := writes(d)
		if cur := c.Emit(w.Ref, runevent.NewTextMessageStart("m")); cur != (kernel.Cursor{Gen: w.Ref.Lease.Gen}) {
			t.Fatalf("Emit before OpenStream = %+v, want the zero cursor of gen %d", cur, w.Ref.Lease.Gen)
		}
		open(t, d, w)
		cur := c.Emit(w.Ref, runevent.NewTextMessageStart("m"))
		if cur.Gen != w.Ref.Lease.Gen || cur.Offset == 0 {
			t.Fatalf("Emit after OpenStream = %+v", cur)
		}
		if _, ok := d.Exec.Live(w.Ref.Lease); !ok {
			t.Fatal("no live attempt after OpenStream")
		}
	})
}

// queued queues text as a turn on w's busy branch and returns its item.
func queued(t *testing.T, d fx, w loopapp.Write, key, text string) loopdomain.InputItem {
	t.Helper()
	p := runapp.AdmissionPlan{Owner: owner, Branch: w.Branch, Tree: w.Tree, Key: rundomain.AdmitKey(key),
		Target: rundomain.ExistingBranch(w.Branch), Message: &msg.Message{Role: "user", Content: text}}
	if c, err := d.Admit(ctx, p); err != nil || !c.Queued {
		t.Fatalf("queue = %+v, %v", c, err)
	}
	items := pending(t, d, w.Branch, inboxdomain.RoundBoundary)
	if len(items) != 1 {
		t.Fatalf("pending %+v, want the queued turn", items)
	}
	return items[0]
}

func TestClaimWithdrawn(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, d fx) {
		w := write(t, d, "1")
		open(t, d, w)
		p := loopdomain.ClaimPlan{Items: []loopdomain.InputItem{queued(t, d, w, "k-q", "later")}}
		id := inboxdomain.ItemID(p.Items[0].ID)
		if err := inboxapp.NewWithdrawItem(d.Stores.InboxDeps()).Do(ctx, kernel.Principal{Owner: owner}, id); err != nil {
			t.Fatal(err)
		}
		if _, err := writes(d).ClaimInputs(ctx, w, p, nil, nil); !errors.Is(err, loopapp.ErrInputsChanged) {
			t.Fatalf("ClaimInputs = %v, want ErrInputsChanged", err)
		}
		if h := head(t, d, w.Branch); h != w.Expected {
			t.Fatalf("head moved %d -> %d", w.Expected, h)
		}
	})
}

// A run_end turn is not claimed at a round boundary: only a new run's
// admission moves it; a next_call turn is, as its user node.
func TestClaimQueuedTurnNotAtRoundBoundary(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, d fx) {
		w := write(t, d, "1")
		open(t, d, w)
		c := writes(d)
		item := queued(t, d, w, "k-q", "later")
		if _, err := inboxapp.NewSetDelivery(d.Stores.InboxDeps()).Do(ctx, kernel.Principal{Owner: owner},
			inboxdomain.ItemID(item.ID), inboxdomain.DeliverRunEnd); err != nil {
			t.Fatal(err)
		}
		if n := len(pending(t, d, w.Branch, inboxdomain.RoundBoundary)); n != 0 {
			t.Fatalf("a run_end turn is claimable at a round boundary (%d)", n)
		}
		if _, err := c.ClaimInputs(ctx, w, loopdomain.ClaimPlan{Items: []loopdomain.InputItem{item}}, nil, nil); !errors.Is(err, loopapp.ErrInputsChanged) {
			t.Fatalf("ClaimInputs = %v, want ErrInputsChanged", err)
		}
		if _, err := inboxapp.NewSetDelivery(d.Stores.InboxDeps()).Do(ctx, kernel.Principal{Owner: owner},
			inboxdomain.ItemID(item.ID), inboxdomain.DeliverNextCall); err != nil {
			t.Fatal(err)
		}
		got, err := c.ClaimInputs(ctx, w, loopdomain.ClaimPlan{Items: []loopdomain.InputItem{item}}, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		want := kernel.NodeID("in-" + item.ID)
		var first wire.Node
		if len(got.Entries) == 1 {
			first, _ = got.Entries[0].Entry.(wire.Node)
		}
		if len(got.Entries) != 1 || first.ID != want || got.Head == w.Expected {
			t.Fatalf("Claimed = %+v, want one node %s past %d", got, want, w.Expected)
		}
		h, err := d.Stores.Conversation.ReadMessages(ctx, w.Branch)
		if err != nil {
			t.Fatal(err)
		}
		ms := messagesOf(t, h)
		last := ms[len(ms)-1]
		if h.View.Head != got.Head || last.ID != want || last.Msg.Content != "later" || last.Meta.Origin.Run != w.Ref.Run {
			t.Fatalf("history head %d, last %+v", h.View.Head, last)
		}
	})
}

func TestCommitRoundStaleExpected(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, d fx) {
		w := write(t, d, "1")
		open(t, d, w)
		c := writes(d)
		if _, err := c.CommitRound(ctx, w, assistant(w, "a1")); err != nil {
			t.Fatal(err)
		}
		if _, err := c.CommitRound(ctx, w, assistant(w, "a2")); !errors.Is(err, loopapp.ErrSeqConflict) {
			t.Fatalf("CommitRound at stale Expected = %v, want ErrSeqConflict", err)
		}
	})
}

func TestCommitRoundFlushesStream(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, d fx) {
		w := write(t, d, "1")
		open(t, d, w)
		c := writes(d)
		for _, ev := range []runevent.Event{runevent.NewTextMessageStart("m"), runevent.NewTextMessageContent("m", "hi"), runevent.NewTextMessageEnd("m")} {
			w.StreamUpTo = c.Emit(w.Ref, ev)
		}
		res, err := c.CommitRound(ctx, w, assistant(w, "a1"))
		h := res.Head
		if err != nil || h == w.Expected {
			t.Fatalf("CommitRound = %d, %v", h, err)
		}
		var last int64
		for _, ch := range chunks(t, d, w) {
			if ch.Kind == execdomain.ChunkData && ch.Gen == w.StreamUpTo.Gen {
				last = max(last, ch.Seq)
			}
		}
		if last < w.StreamUpTo.Offset {
			t.Fatalf("durable data up to %d, StreamUpTo %+v", last, w.StreamUpTo)
		}
	})
}

type faultStatementEngine struct {
	inner storeapp.Engine
	match string
	armed *atomic.Bool
}

func (e faultStatementEngine) Begin(ctx context.Context) (storeapp.EngineTx, error) {
	tx, err := e.inner.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return faultStatementTx{EngineTx: tx, match: e.match, armed: e.armed}, nil
}

func (e faultStatementEngine) BeginRead(ctx context.Context) (storeapp.EngineTx, error) {
	return e.inner.BeginRead(ctx)
}

func (e faultStatementEngine) Engine() store.Engine { return e.inner.Engine() }
func (e faultStatementEngine) Close() error         { return e.inner.Close() }

type faultStatementTx struct {
	storeapp.EngineTx
	match string
	armed *atomic.Bool
}

func (t faultStatementTx) Query(sql string, args ...any) (query.Rows, error) {
	if strings.Contains(sql, t.match) && t.armed.CompareAndSwap(true, false) {
		return nil, fmt.Errorf("%w: injected statement failure on %s", store.ErrRetryable, t.match)
	}
	return t.EngineTx.Query(sql, args...)
}

func (t faultStatementTx) Exec(sql string, args ...any) (query.Result, error) {
	if strings.Contains(sql, t.match) && t.armed.CompareAndSwap(true, false) {
		return nil, fmt.Errorf("%w: injected statement failure on %s", store.ErrRetryable, t.match)
	}
	return t.EngineTx.Exec(sql, args...)
}

// Retrying a round write before or after staging held stream events commits
// exactly one inbox_delivered or ask_user_question frame.
func TestRetryPreservesSingleHeldEvent(t *testing.T) {
	t.Parallel()
	openFaultDB := func(t *testing.T, match string, armed *atomic.Bool) fx {
		t.Helper()
		db, err := sqlite.OpenWrapped(nil, func(e storeapp.Engine) storeapp.Engine {
			return faultStatementEngine{inner: e, match: match, armed: armed}
		})(t.Context(), matrix.Storage(t, store.EngineSQLite, migrations), migrations)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := db.Close(); err != nil {
				t.Error(err)
			}
		})
		return newFx(t, db)
	}
	for _, match := range []string{"inbox_items", "conv_log"} {
		t.Run("delivered/"+match, func(t *testing.T) {
			t.Parallel()
			var armed atomic.Bool
			d := openFaultDB(t, match, &armed)
			w := write(t, d, "1")
			open(t, d, w)
			item := queued(t, d, w, "k-retry", "next input")
			armed.Store(true)
			got, err := writes(d).ClaimInputs(t.Context(), w, loopdomain.ClaimPlan{Items: []loopdomain.InputItem{item}}, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if armed.Load() || len(got.Entries) != 1 {
				t.Fatalf("armed=%v entries=%d", armed.Load(), len(got.Entries))
			}
			n := 0
			for _, ch := range chunks(t, d, w) {
				if strings.Contains(string(ch.Payload), runevent.InboxDeliveredName) {
					n++
				}
			}
			if n != 1 {
				t.Fatalf("inbox_delivered events = %d, want 1", n)
			}
		})
	}
	for _, match := range []string{"inbox_questions", "activity_entries"} {
		t.Run("question/"+match, func(t *testing.T) {
			t.Parallel()
			var armed atomic.Bool
			d := openFaultDB(t, match, &armed)
			w := write(t, d, "1")
			rs := adopted(t, d, &w, 1)
			rs[0].Effect, rs[0].Approval = loopapp.EffectAsk, "m1"
			armed.Store(true)
			if _, err := writes(d).RecordResults(t.Context(), w, rs); err != nil {
				t.Fatal(err)
			}
			if armed.Load() {
				t.Fatal("statement fault was not reached")
			}
			n := 0
			for _, ch := range chunks(t, d, w) {
				if strings.Contains(string(ch.Payload), runevent.AskUserQuestionName) {
					n++
				}
			}
			if n != 1 {
				t.Fatalf("ask_user_question events = %d, want 1", n)
			}
		})
	}
}
