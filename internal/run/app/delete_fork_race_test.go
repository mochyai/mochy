package app_test

import (
	"context"
	"slices"
	"sync"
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
	storeapp "github.com/mochyai/mochy/internal/store/app"
	"github.com/mochyai/mochy/internal/store/pg"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit"
)

// A fork races a delete on two connections. The delete reads the tree's live
// runs before its Tx and plans the tombstones in it; a fork that commits in
// either half leaves the delete's plan stale, and the whole attempt reruns in
// a fresh Tx: after the map read the parent's moved child epoch refuses the
// tombstone (ErrForkRace), before it a run on a branch about to go was not
// locked first (errRootsMoved). A user fork keeps the parent from being taken
// along and lives on its own branch; a delegated fork belongs to its nearest
// user ancestor, so it goes, cancelled, with the branch whose deletion the
// fork raced. That three lost races surface is TestDeleteRetriesForkConflict's.
func TestDeleteRacesFork(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		delegate bool
	}{
		{"a user fork keeps its own branch", false},
		{"a delegated fork goes with its parent branch", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			raceForkWithDelete(t, tc.delegate)
		})
	}
}

// raceForkWithDelete holds a fork admission at its COMMIT on one connection,
// starts DeleteBranch on the other, and releases the fork only once the delete
// is blocked on a lock the fork holds, so the two are ordered by the store
// rather than by chance.
func raceForkWithDelete(t *testing.T, delegate bool) {
	t.Helper()
	dsn := matrix.Storage(t, store.EnginePG, migrations)
	hold, lw := newPauseCommit(), &storetest.LockWaits{}
	forkDB, err := pg.OpenWrapped(nil, hold.Wrap)(ctx, dsn, migrations)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = forkDB.Close() })
	delDB, err := pg.OpenWrapped(nil, lw.Wrap)(ctx, dsn, migrations)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = delDB.Close() })
	forker, deleter := newRig(t, newDepsWired(t, forkDB)), newRig(t, newDepsWired(t, delDB))

	main := forker.idle(t, "main")
	rows, err := forker.Conversation.BranchRows(ctx, owner, main.Branch)
	if err != nil || len(rows.Rows) == 0 {
		t.Fatalf("rows %+v, %v", rows.Rows, err)
	}
	tailNo := rows.Rows[len(rows.Rows)-1].No
	// keep holds the tree open so the delete does not take it all.
	keep := commitFork(t, forker.fx, "keep", main.Tree, rundomain.ForkAtNo(main.Tree, firstNo(t, forker.fx, main.Branch)))
	// tail forks at main's tail, so deleting it would climb into main.
	tail := commitFork(t, forker.fx, "tail", main.Tree, rundomain.ForkAtNo(main.Tree, tailNo))

	admitted := make(chan forkOutcome, 1)
	if delegate {
		// A delegated run is admitted under a live run; keep's still runs,
		// while the branch the delegate forks is main, which the delete takes.
		parent, err := forker.Runs.Active(ctx, keep)
		if err != nil || parent == nil {
			t.Fatalf("delegating run on %s: %v, %v", keep, parent, err)
		}
		at := rundomain.Placement{Exec: "r-sub", Tree: main.Tree, Branch: "b-sub"}
		req := rundomain.AdmitRequest{Owner: owner, Target: rundomain.ForkAtNo(main.Tree, tailNo),
			AdmitKey: "k-sub", Kind: rundomain.KindDelegated, Lineage: rundomain.ChildLineage(*parent),
			Config: rundomain.ConfigSnapshot{Body: snapshot("cfg"), Mode: agentdomain.ModeAgent}}
		sub, err := rundomain.Admit(req, at, nil, convdomain.BranchStatus{Tree: main.Tree}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		plan := runapp.AdmissionPlan{Owner: owner, Run: &sub, Branch: at.Branch, Tree: at.Tree,
			RootBranch: sub.Lineage.RootBranch, Key: req.AdmitKey, RequestHash: req.RequestHash, Target: req.Target,
			Message: &msg.Message{Role: "user", Content: "sub task"}, ToolCall: "call-sub",
			Delegate: &runapp.SubagentPlan{Title: "Sub", Context: true, ParentTree: main.Tree, ParentBranch: main.Branch}}
		go func() {
			_, err := forker.Stores.Admit(hold.Hold(ctx), plan)
			admitted <- forkOutcome{branch: at.Branch, exec: sub.Exec(), err: err}
		}()
	} else {
		go func() {
			out, err := forker.admission().AdmitRun(hold.Hold(ctx), p1, runapp.AdmitRunInput{
				Target: rundomain.ForkAtNo(main.Tree, tailNo), Key: "k-fork", Message: text("kid")})
			admitted <- forkOutcome{branch: out.Branch, exec: out.Exec, err: err}
		}()
	}
	select {
	case <-hold.Reached():
	case f := <-admitted:
		t.Fatalf("the fork finished before its COMMIT: %v", f.err)
	case <-time.After(testkit.Patience):
		t.Fatal("the fork never reached its COMMIT")
	}

	deps := deleter.DeleteDeps()
	tries := &countTx{Transactor: deps.Tx}
	deps.Tx = tries
	done := make(chan deleteOutcome, 1)
	go func() {
		out, err := runapp.NewDeleteBranch(deps).Do(lw.Watch(ctx), owner, tail)
		done <- deleteOutcome{del: out, err: err}
	}()
	lw.Await(t, 1)
	hold.Release()

	fork := <-admitted
	res := <-done
	if res.err != nil {
		t.Fatalf("delete: %v", res.err)
	}
	del := res.del
	if tries.calls != 2 {
		t.Fatalf("delete ran %d Txs, want 2: the fork must rerun it", tries.calls)
	}
	if fork.err != nil {
		t.Fatalf("fork: %v", fork.err)
	}
	if slices.Contains(del.Branches, main.Branch) != delegate {
		t.Fatalf("delete tombstoned %v, want main taken along only for a delegated fork", del.Branches)
	}
	// The forked run is cancelled with the branch its delete took, or
	// untouched on the branch of its own that survived.
	if slices.Contains(del.Branches, fork.branch) {
		if !slices.Contains(del.Cancelled, fork.exec) {
			t.Fatalf("delete took %s but did not cancel its run %s", fork.branch, fork.exec)
		}
		st, reason := state(t, forker.fx, fork.exec)
		if reason != execdomain.Deleted || st == execdomain.StateLive {
			t.Fatalf("%s: %s %q, want cancelled for the delete", fork.exec, st, reason)
		}
		return
	}
	wantLive(t, forker.fx, fork.exec)
}

// forkOutcome is what a paused fork admission committed.
type forkOutcome struct {
	branch kernel.BranchID
	exec   kernel.ExecID
	err    error
}

// deleteOutcome is what one delete returned.
type deleteOutcome struct {
	del runapp.Deleted
	err error
}

// countTx counts the Txs a use case opens, which for the delete is one per
// deleteTries attempt.
type countTx struct {
	store.Transactor
	calls int
}

func (c *countTx) InTx(ctx context.Context, fn func(context.Context, store.Tx) error, opts ...store.TxOption) error {
	c.calls++
	return c.Transactor.InTx(ctx, fn, opts...)
}

// pauseCommit holds the first write Tx begun under its ctx at COMMIT until
// Release, so a test can order a second connection's writes after the Tx's
// writes are visible to no one but its own locks are held.
type pauseCommit struct {
	once    sync.Once
	reached chan struct{}
	release chan struct{}
}

func newPauseCommit() *pauseCommit {
	return &pauseCommit{reached: make(chan struct{}), release: make(chan struct{})}
}

type pauseKey struct{ p *pauseCommit }

// Hold marks ctx so its write Tx pauses at COMMIT.
func (p *pauseCommit) Hold(ctx context.Context) context.Context {
	return context.WithValue(ctx, pauseKey{p}, true)
}

// Reached closes when the held Tx first reaches COMMIT.
func (p *pauseCommit) Reached() <-chan struct{} { return p.reached }

// Release lets the held Tx commit.
func (p *pauseCommit) Release() { close(p.release) }

// Wrap is the engine wrapper for a provider's OpenWrapped.
func (p *pauseCommit) Wrap(e storeapp.Engine) storeapp.Engine { return pauseEngine{e, p} }

type pauseEngine struct {
	inner storeapp.Engine
	p     *pauseCommit
}

func (e pauseEngine) BeginRead(ctx context.Context) (storeapp.EngineTx, error) {
	return e.inner.BeginRead(ctx)
}
func (e pauseEngine) Engine() store.Engine { return e.inner.Engine() }
func (e pauseEngine) Close() error         { return e.inner.Close() }

func (e pauseEngine) Begin(ctx context.Context) (storeapp.EngineTx, error) {
	tx, err := e.inner.Begin(ctx)
	if err != nil || ctx.Value(pauseKey{e.p}) == nil {
		return tx, err
	}
	return pauseTx{tx, e.p}, nil
}

type pauseTx struct {
	storeapp.EngineTx
	p *pauseCommit
}

func (t pauseTx) Commit() error {
	t.p.once.Do(func() { close(t.p.reached) })
	<-t.p.release
	return t.EngineTx.Commit()
}
