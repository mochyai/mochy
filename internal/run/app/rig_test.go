package app_test

import (
	"context"
	"sync"
	"testing"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	agentapp "github.com/mochyai/mochy/internal/agent/app"
	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	convapp "github.com/mochyai/mochy/internal/conversation/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg"
	runapp "github.com/mochyai/mochy/internal/run/app"
	loop "github.com/mochyai/mochy/internal/run/app/loop"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	ldomain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
)

// The use cases on the real stores (the port of the in-memory world the
// use-case tests ran on): reads and writes go through the stores, and only
// the agent config and the loop are the test's.

var p1 = kernel.Principal{Owner: owner}

// rig is the use cases of one process on d, with the config they resolve
// and the loop they drive.
type rig struct {
	fx
	mu       sync.Mutex
	config   rundomain.ConfigSnapshot
	resolved []resolved
	resolve  func() // called on every Resolve, outside the lock
	drive    func(in loop.DriveInput) (loop.DriveResult, error)
	// models is the catalog the rig's attempts read.
	models runapp.ImageModels
	// runs, when set, wraps the run store the rig's attempts read.
	runs func(runapp.RunStore) runapp.RunStore
}

// enqueueNotice queues a completed background task's notice, which carries
// no config, on b, as the task's end does.
func (r *rig) enqueueNotice(b kernel.BranchID, key string) error {
	return r.Loop().InTx(ctx, func(ctx context.Context, _ store.Tx, l *actapp.Listing) error {
		_, _, err := inboxapp.EnqueueIn(ctx, runapp.InboxIn(r.Stores, l), time.Now(), inboxapp.NewItem{Owner: owner, Branch: b,
			Kind: inboxdomain.TaskNotice, Mode: inboxdomain.Queued, Key: inboxdomain.IdempotencyKey(key),
			Content: inboxdomain.Content{Text: "done", Notice: toolsapp.TaskNotice(kernel.ExecID(key), execdomain.Completed)}})
		return err
	})
}

func (r *rig) notice(t *testing.T, b kernel.BranchID, key string) {
	t.Helper()
	if err := r.enqueueNotice(b, key); err != nil {
		t.Fatal(err)
	}
}

// failAfterBody runs each Tx body and, for the first left of them, fails
// with err after its writes, so they roll back; calls counts the Txs.
type failAfterBody struct {
	store.Transactor
	err         error
	left, calls int
}

func (f *failAfterBody) InTx(ctx context.Context, fn func(context.Context, store.Tx) error, opts ...store.TxOption) error {
	f.calls++
	return f.Transactor.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		if err := fn(ctx, tx); err != nil {
			return err
		}
		if f.left > 0 {
			f.left--
			return f.err
		}
		return nil
	}, opts...)
}

// resolved is one Resolve call: the branch and the selection.
type resolved struct {
	branch kernel.BranchID
	sel    *runapp.AgentSelection
}

func newRig(t *testing.T, d fx) *rig {
	t.Helper()
	return &rig{fx: d, config: rundomain.ConfigSnapshot{Body: snapshot("cfg"), Mode: agentdomain.ModeAgent,
		FgWindow: time.Minute}, models: textOnly{}}
}

// rigs runs fn on a rig on each engine.
func rigs(t *testing.T, fn func(t *testing.T, r *rig)) {
	both(t, func(t *testing.T, d fx) { fn(t, newRig(t, d)) })
}

// oneRig runs fn on a rig on the single engine selected by matrix.One.
func oneRig(t *testing.T, fn func(t *testing.T, r *rig)) {
	t.Helper()
	one(t, func(t *testing.T, d fx) { fn(t, newRig(t, d)) })
}

func (r *rig) Resolve(_ context.Context, _ kernel.OwnerID, b kernel.BranchID, sel *runapp.AgentSelection) (rundomain.ConfigSnapshot, error) {
	if r.resolve != nil {
		r.resolve()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.resolved = append(r.resolved, resolved{branch: b, sel: sel})
	return r.config, nil
}

func (r *rig) ResolveWithLast(ctx context.Context, o kernel.OwnerID, b kernel.BranchID, last *rundomain.Record) (rundomain.ConfigSnapshot, error) {
	if last != nil {
		return last.Config, nil
	}
	return r.Resolve(ctx, o, b, nil)
}

func (r *rig) Drive(_ context.Context, in loop.DriveInput) (loop.DriveResult, error) {
	if r.drive == nil {
		return ended(ldomain.OutcomeDone), nil
	}
	return r.drive(in)
}

// admission checks keys by owner prefix and lets every model take images.
func (r *rig) admission(opts ...runapp.Option) *runapp.Admission {
	return r.imageAdmission(ownKeys{}, textOnly{}, opts...)
}

func (r *rig) imageAdmission(keys runapp.ImageKeys, models runapp.ImageModels, opts ...runapp.Option) *runapp.Admission {
	return runapp.NewAdmission(r.Runs, r.Stores.Conversation, r, r.Stores, keys, models, opts...)
}

func (r *rig) attempts() *runapp.Attempts { return runapp.NewAttempts(r.attemptDeps()) }

func (r *rig) attemptDeps() runapp.AttemptsDeps {
	var runs runapp.RunStore = r.Runs
	if r.runs != nil {
		runs = r.runs(runs)
	}
	return runapp.AttemptsDeps{Runs: runs,
		Branches: r.Stores.Conversation, Config: r, Models: r.models, Drive: r.Drive, Stores: r.Stores, Stops: r.Exec, Clock: r.Clock,
		BranchesIn: func(tx store.Tx) runapp.BranchReader { return convapp.BranchReads{R: r.Conversation.ReadBind(tx)} }}
}

func (r *rig) sendNow() *runapp.SendNow { return runapp.NewSendNow(r.admission()) }

func (r *rig) wakes() *runapp.Wakes { return runapp.NewWakes(r.admission(), r.Stores.Inbox) }

// runCount is the number of p1's runs in the store.
func (r *rig) runCount(t *testing.T) int {
	t.Helper()
	var n int
	err := r.DB.Read(ctx, func(_ context.Context, rh store.Snapshot) error {
		return query.Of(rh).QueryRow(`SELECT COUNT(*) FROM execution_runs WHERE owner = ?`, string(owner)).Scan(&n)
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// run is run id as the store holds it.
func (r *rig) run(t *testing.T, id kernel.RunID) rundomain.Record {
	t.Helper()
	got, err := r.Runs.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// send sends key's text to b and fails on an error.
func (r *rig) send(t *testing.T, b kernel.BranchID, key string) runapp.AdmitOutput {
	t.Helper()
	out, err := r.admission().Send(ctx, p1, runapp.SendInput{Branch: b, Key: rundomain.AdmitKey(key), Message: text(key)})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// lease claims run's attempt item, taking its branch's writer key.
func (r *rig) lease(t *testing.T, run kernel.RunID) kernel.LeaseRef {
	t.Helper()
	return claim(t, r.fx, run, time.Minute).Lease
}

func text(s string) *msg.Message { return &msg.Message{Role: "user", Content: s} }

func chatConfig(t *testing.T) rundomain.ConfigSnapshot {
	t.Helper()
	body, err := agentapp.EncodeRunConfig(agentdomain.RunConfig{Mode: agentdomain.ModeChat}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return rundomain.ConfigSnapshot{Body: body, Mode: agentdomain.ModeChat}
}

// snapshot is a run config snapshot whose instructions are name, so tests
// tell configs apart by their bytes.
func snapshot(name string) []byte {
	b, err := agentapp.EncodeRunConfig(agentdomain.RunConfig{Instructions: name, Mode: agentdomain.ModeAgent}, nil)
	if err != nil {
		panic(err)
	}
	return b
}

func ended(k ldomain.OutcomeKind) loop.DriveResult {
	return loop.DriveResult{Kind: loop.Ended, Outcome: ldomain.AttemptOutcome{Kind: k}}
}

// idle is a tree whose branch holds a user and an assistant node and whose
// run has ended completed, its writer key released as work.End releases
// it, so the branch is idle; w is that run's write.
func (r *rig) idle(t *testing.T, id string) loop.Write {
	t.Helper()
	w := answered(t, r.fx, id)
	if err := r.EndRun(ctx, endPlan(t, r.fx, w.Ref.Run, w.Ref.Lease, rundomain.Completed())); err != nil {
		t.Fatal(err)
	}
	release(t, r.fx, w.Ref.Lease)
	return w
}

// release lets the writer lease go, as work.End does after the run end.
func release(t *testing.T, d fx, l kernel.LeaseRef) {
	t.Helper()
	if err := d.DB.InTx(ctx, func(_ context.Context, tx store.Tx) error { return d.DB.Leases().Release(tx, l) }); err != nil {
		t.Fatal(err)
	}
}

// pendingTurns is the number of b's pending user turns.
func (r *rig) pendingTurns(t *testing.T, b kernel.BranchID) int { return queue(t, r.fx, b) }

// deleteBranch deletes b, the stores' tombstone.
func (r *rig) deleteBranch(t *testing.T, b kernel.BranchID) {
	t.Helper()
	if _, err := deleteBranch(r.fx).Do(ctx, owner, b); err != nil {
		t.Fatal(err)
	}
}
