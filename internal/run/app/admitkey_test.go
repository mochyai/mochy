package app_test

import (
	"context"
	"errors"
	"testing"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	convdomain "github.com/mochyai/mochy/internal/conversation/domain"

	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg"
	runapp "github.com/mochyai/mochy/internal/run/app"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
)

// queueOnly queues text on b under key with the request hash h; it names
// the key's derived root as admitOnce does for a client's key.
func queueOnly(b kernel.BranchID, tree kernel.TreeID, key rundomain.AdmitKey, h string, text string) runapp.AdmissionPlan {
	return runapp.AdmissionPlan{Owner: owner, Branch: b, Tree: tree, Key: key, RequestHash: []byte(h),
		Target: rundomain.ExistingBranch(b), Message: &msg.Message{Role: "user", Content: text}, QueueIfBusy: true,
		Stop: runapp.StopRef{Owner: owner, Exec: rundomain.UserRootExec(owner, key)}}
}

// asRun is p retried once its branch looks idle: the same key, now with a
// run to admit.
func asRun(t *testing.T, p runapp.AdmissionPlan, id string) runapp.AdmissionPlan {
	t.Helper()
	r := plan(t, id, p.Target, p.Tree, p.Branch)
	r.Key, r.RequestHash, r.Message, r.QueueIfBusy, r.Stop = p.Key, p.RequestHash, p.Message, false, p.Stop
	run, err := rundomain.Admit(rundomain.AdmitRequest{Owner: owner, Target: p.Target, AdmitKey: p.Key,
		RequestHash: p.RequestHash, Kind: rundomain.KindUser,
		Config: chatConfig(t)},
		rundomain.Placement{Exec: kernel.ExecID("r-" + id), Tree: p.Tree, Branch: p.Branch},
		nil, convdomain.BranchStatus{Tree: p.Tree}, r.Run.AdmittedAt)
	if err != nil {
		t.Fatal(err)
	}
	r.Run = &run
	return r
}

// A request under the key of a queued receipt replays the receipt, also
// when the branch has gone idle since; it never admits a run.
func TestAdmitKeyOfAReceiptReplays(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		retry func(t *testing.T, p runapp.AdmissionPlan) runapp.AdmissionPlan
	}{
		{"queued again", func(_ *testing.T, p runapp.AdmissionPlan) runapp.AdmissionPlan { return p }},
		{"idle branch", func(t *testing.T, p runapp.AdmissionPlan) runapp.AdmissionPlan { return asRun(t, p, "3") }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			one(t, func(t *testing.T, d fx) {
				first := admitNew(t, d, "1")
				p := queueOnly(first.Branch, first.Tree, "k-q", "h", "later")
				a := d.Stores
				q, err := a.Admit(ctx, p)
				if err != nil || !q.Queued || q.Replayed || q.Item == "" {
					t.Fatalf("first Commit = %+v, %v", q, err)
				}
				again, err := a.Admit(ctx, c.retry(t, p))
				if err != nil || !again.Queued || !again.Replayed || again.Item != q.Item {
					t.Fatalf("retry = %+v, %v; want a replay of %s", again, err, q.Item)
				}
				if _, err := d.Runs.Get(ctx, "r-3"); !errors.Is(err, rundomain.ErrRunNotFound) {
					t.Fatalf("retry of a receipt admitted a run: %v", err)
				}
				if n := queue(t, d, first.Branch); n != 1 {
					t.Fatalf("inbox holds %d items, want 1", n)
				}
			})
		})
	}
}

// The same key with another request is a conflict, for a receipt as for a
// run, and writes nothing.
func TestAdmitKeyHashConflict(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		first := admitNew(t, d, "1")
		a := d.Stores
		p := queueOnly(first.Branch, first.Tree, "k-q", "h", "later")
		if _, err := a.Admit(ctx, p); err != nil {
			t.Fatal(err)
		}
		other := queueOnly(first.Branch, first.Tree, "k-q", "other", "something else")
		for name, retry := range map[string]runapp.AdmissionPlan{"queued": other, "idle branch": asRun(t, other, "3")} {
			if got, err := a.Admit(ctx, retry); !errors.Is(err, rundomain.ErrIdempotencyConflict) {
				t.Fatalf("%s: Commit = %+v, %v; want ErrIdempotencyConflict", name, got, err)
			}
		}
		items, err := d.Inbox.Queue(ctx, owner, first.Branch)
		if err != nil || len(items) != 1 || items[0].Content().Text != "later" {
			t.Fatalf("Queue = %d items, %v", len(items), err)
		}
	})
}

// Port of TestInboxSubmissionRetryAndWithdrawAreIdempotent: a retried send
// names the same receipt; withdrawing it twice is nil; a retry after the
// withdrawal does not bring it back.
func TestReceiptRetryAndWithdrawAreIdempotent(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		first := admitNew(t, d, "1")
		a := d.Stores
		p := queueOnly(first.Branch, first.Tree, "k-q", "h", "retry safely")
		q, err := a.Admit(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		again, err := a.Admit(ctx, p)
		if err != nil || again.Item != q.Item {
			t.Fatalf("retry = %+v, %v; want item %s", again, err, q.Item)
		}
		withdraw := inboxapp.NewWithdrawItem(d.Stores.InboxDeps())
		for range 2 {
			if err := withdraw.Do(ctx, kernel.Principal{Owner: owner}, inboxdomain.ItemID(q.Item)); err != nil {
				t.Fatalf("withdraw: %v", err)
			}
		}
		third, err := a.Admit(ctx, p)
		if err != nil || third.Item != q.Item || !third.Replayed {
			t.Fatalf("retry after withdraw = %+v, %v", third, err)
		}
		var state inboxdomain.ItemState
		err = d.Loop().InTx(ctx, func(ctx context.Context, _ store.Tx, l *actapp.Listing) error {
			it, _, err := runapp.InboxIn(d.Stores, l).Items.Get(ctx, inboxdomain.ItemID(q.Item))
			state = it.State()
			return err
		})
		if err != nil || state != inboxdomain.StateWithdrawn {
			t.Fatalf("item state = %q, %v; want withdrawn", state, err)
		}
	})
}

// A send-now retried under the key of a queued receipt is the same request
// only with its hash: the same one promotes the receipt, another is a
// conflict that changes nothing.
func TestSendNowKeyOfAReceipt(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		first := admitNew(t, d, "1")
		if _, err := d.Stores.Admit(ctx, queueOnly(first.Branch, first.Tree, "k-q", "h", "later")); err != nil {
			t.Fatal(err)
		}
		now := runapp.ReleasePlan{Run: *first.Run, Branch: first.Branch, Key: "k-q",
			Message: &msg.Message{Role: "user", Content: "later"}}
		for _, c := range []struct {
			hash string
			err  error
			mode inboxdomain.Mode
		}{{"other", rundomain.ErrIdempotencyConflict, inboxdomain.NextCall}, {"h", nil, inboxdomain.SendNow}} {
			now.RequestHash = []byte(c.hash)
			if err := runapp.Release(d.Stores, ctx, now); !errors.Is(err, c.err) {
				t.Fatalf("hash %q: Commit = %v, want %v", c.hash, err, c.err)
			}
			ts := turns(t, d, first.Branch)
			if len(ts) != 1 || ts[0].Mode() != c.mode {
				t.Fatalf("hash %q: turns %+v, want the receipt %s", c.hash, ts, c.mode)
			}
		}
	})
}
