package app_test

import (
	"context"
	"errors"
	"testing"
	"time"

	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	convdomain "github.com/mochyai/mochy/internal/conversation/domain"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg"
	runapp "github.com/mochyai/mochy/internal/run/app"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

var ctx = context.Background()

const owner kernel.OwnerID = "u1"

// plan admits a new run; tree and branch are new unless target is an
// existing branch.
func plan(t *testing.T, id string, target rundomain.AdmitTarget, tree kernel.TreeID, b kernel.BranchID) runapp.AdmissionPlan {
	t.Helper()
	key := rundomain.AdmitKey("k-" + id)
	at := rundomain.Placement{Exec: kernel.ExecID("r-" + id), Tree: tree, Branch: b}
	r, err := rundomain.Admit(rundomain.AdmitRequest{Owner: owner, Target: target, AdmitKey: key,
		Kind: rundomain.KindUser, Config: rundomain.ConfigSnapshot{Body: snapshot("cfg"), Mode: agentdomain.ModeChat, FgWindow: time.Minute}},
		at, nil, convdomain.BranchStatus{Tree: tree}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return runapp.AdmissionPlan{Owner: owner, Run: &r, Branch: b, Tree: tree, RootBranch: b, Key: key, Target: target,
		Message: &msg.Message{Role: "user", Content: "hi " + id}, QueueIfBusy: target.Kind == rundomain.TargetExisting}
}

func admitNew(t *testing.T, d fx, id string) runapp.AdmissionPlan {
	t.Helper()
	p := plan(t, id, rundomain.NewTree(), kernel.TreeID("t-"+id), kernel.BranchID("b-"+id))
	if c, err := d.Stores.Admit(ctx, p); err != nil || c.Queued {
		t.Fatalf("Commit = %+v, %v", c, err)
	}
	return p
}

func queue(t *testing.T, d fx, b kernel.BranchID) int {
	t.Helper()
	items, err := d.Inbox.Queue(ctx, owner, b)
	if err != nil {
		t.Fatal(err)
	}
	return len(items)
}

func TestAdmitNewTree(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		p := admitNew(t, d, "1")
		r, err := d.Runs.Get(ctx, p.Run.ID)
		if err != nil || r.Branch != p.Branch {
			t.Fatalf("run %v, %v", r, err)
		}
		item, _, err := d.Work.Get(ctx, workapp.RefKey(runapp.KindAttempt, workdomain.DedupeKey(p.Run.ID)))
		if err != nil || item.FenceKey() != kernel.WriterKey(p.Branch) {
			t.Fatalf("attempt item %+v, %v", item, err)
		}
		err = d.DB.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			u := d.ExecStore.Bind(tx)
			e, _, err := u.Executions().Get(ctx, p.Run.Exec())
			if err == nil && (e.Kind() != execdomain.KindRun || string(e.Driver().Work) != string(item.ID())) {
				t.Errorf("execution %+v not bound to item %s", e.Driver(), item.ID())
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		// The first message is in history, the inbox empty.
		if n := queue(t, d, p.Branch); n != 0 {
			t.Fatalf("inbox holds %d items, want none", n)
		}
		if got := userTexts(t, d, p.Branch); len(got) != 1 || got[0] != "hi 1" {
			t.Fatalf("history users %q, want the first message", got)
		}
	})
}

func TestRunStartedReaction(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		p := plan(t, "started", rundomain.NewTree(), "t-started", "b-started")
		var got rundomain.RunStarted
		var called bool
		d.RunStarted = []runapp.OnRunStarted{func(_ context.Context, tx store.Tx, e rundomain.RunStarted) error {
			if tx == nil {
				t.Error("reaction without admission Tx")
			}
			got, called = e, true
			return nil
		}}
		if _, err := d.Stores.Admit(ctx, p); err != nil {
			t.Fatal(err)
		}
		want := rundomain.RunStarted{Run: p.Run.ID, Owner: p.Owner, Branch: p.Branch, Kind: rundomain.KindUser, Target: rundomain.TargetNewTree}
		if !called || got != want {
			t.Fatalf("RunStarted reaction = %+v called=%v, want %+v", got, called, want)
		}
	})
}

// dup is a second admission under first's key on a new tree.
func dup(t *testing.T, first runapp.AdmissionPlan) runapp.AdmissionPlan {
	t.Helper()
	p := plan(t, "2", rundomain.NewTree(), "t-2", "b-2")
	r, err := rundomain.Admit(rundomain.AdmitRequest{Owner: owner, Target: p.Target, AdmitKey: first.Key,
		Kind: rundomain.KindUser, Config: chatConfig(t)},
		rundomain.Placement{Exec: "r-2", Tree: "t-2", Branch: "b-2"}, nil,
		convdomain.BranchStatus{Tree: "t-2"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	p.Key, p.Run = first.Key, &r
	return p
}

func TestAdmitDuplicateKey(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		message bool
		wantErr error
	}{
		// ContinueRun carries no message: the run insert reports the race.
		{name: "no message", wantErr: runapp.ErrAdmitKeyTaken},
		// The key belongs to the run: neither a receipt nor a second run
		// (commits-3#84).
		{name: "message", message: true, wantErr: runapp.ErrAdmitKeyTaken},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			one(t, func(t *testing.T, d fx) {
				p := dup(t, admitNew(t, d, "1"))
				if !c.message {
					p.Message = nil
				}
				got, err := d.Stores.Admit(ctx, p)
				if !errors.Is(err, c.wantErr) || got.Queued {
					t.Fatalf("Commit = %+v, %v; want %v", got, err, c.wantErr)
				}
				if _, err := d.Runs.Get(ctx, "r-2"); !errors.Is(err, rundomain.ErrRunNotFound) {
					t.Fatalf("run r-2 was written: %v", err)
				}
				if n := queue(t, d, "b-2"); n != 0 {
					t.Fatalf("inbox of b-2 holds %d items", n)
				}
				if got := userTexts(t, d, "b-1"); len(got) != 1 || got[0] != "hi 1" {
					t.Fatalf("history of b-1 users %q, want the first run's message only", got)
				}
			})
		})
	}
}

func TestAdmitBusyBranchQueues(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		first := admitNew(t, d, "1")
		p := plan(t, "2", rundomain.ExistingBranch(first.Branch), first.Tree, first.Branch)
		c, err := d.Stores.Admit(ctx, p)
		if err != nil || !c.Queued {
			t.Fatalf("Commit = %+v, %v; want queued", c, err)
		}
		if _, err := d.Runs.Get(ctx, p.Run.ID); !errors.Is(err, rundomain.ErrRunNotFound) {
			t.Fatalf("queued admission inserted its run: %v", err)
		}
		if n := queue(t, d, first.Branch); n != 1 {
			t.Fatalf("inbox holds %d items, want 1", n)
		}
	})
}

func TestQueueOnlyIsIdempotent(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		first := admitNew(t, d, "1")
		p := runapp.AdmissionPlan{Owner: owner, Branch: first.Branch, Tree: first.Tree, Key: "k-q",
			Message: &msg.Message{Role: "user", Content: "later"}}
		for range 2 {
			if c, err := d.Stores.Admit(ctx, p); err != nil || !c.Queued {
				t.Fatalf("Commit = %+v, %v", c, err)
			}
		}
		if n := queue(t, d, first.Branch); n != 1 {
			t.Fatalf("inbox holds %d items, want 1 (the first turn is in history)", n)
		}
	})
}
