package data_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/conversation/app"
	conversationdata "github.com/mochyai/mochy/internal/conversation/data"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

func TestMigrationParity(t *testing.T) {
	t.Parallel()
	storetest.CheckMigrationParity(t, []store.Migrations{conversationdata.Migrations()})
}

// TestRepository runs every case on both engines; cases share one
// instance, so each uses IDs of its own.
func TestRepository(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{conversationdata.Migrations()}, func(t *testing.T, db store.DB) {
		for _, c := range []struct {
			name string
			fn   func(*testing.T, *fixture)
		}{
			{"OpenRootReplay", testOpenRootReplay},
			{"FencedAppend", testFencedAppend},
			{"ConcurrentBranches", testConcurrentBranches},
			{"ForkDuringRun", testForkDuringRun},
			{"DeleteKeepsRows", testDeleteKeepsRows},
			{"ForkRace", testForkRace},
			{"MetaCAS", testMetaCAS},
			{"FactsAfterCommit", testFacts},
			{"ReadSnapshotIsReadOnly", testReadOnly},
			{"ViewNested", testViewNested},
			{"MessagesRoundTrip", testMessagesRoundTrip},
			{"MessagesConvertAllOrNothing", testMessagesAllOrNothing},
			{"UnknownEntryVersion", testUnknownVersion},
			{"ImportTree", testImportTree},
			{"ImportAfterDelete", testImportAfterDelete},
			{"ConcurrentImport", testConcurrentImport},
			{"ImportAppend", testImportAppend},
			{"ImportQuota", testImportQuota},
			{"ImportSameKeyOtherContentRace", testImportSameKeyOtherContentRace},
			{"ImportRefusedWritesNothing", testImportRefusedWritesNothing},
			{"ImportQuotaRace", testImportQuotaRace},
			{"Dangling", testDangling},
			{"DanglingOrder", testDanglingOrder},
			{"LeafFollowsAppend", testLeaf},
			{"HistorySegments", testHistorySegments},
			{"Status", testStatus},
			{"RangeOwner", testRange},
			{"ReadsInTx", testReadsInTx},
			{"BranchReads", testBranchReads},
			{"CloseRun", testCloseRun},
			{"CloseRunFailureOnly", testCloseRunFailureOnly},
			{"CloseRunRejected", testCloseRunRejected},
			{"LastActive", testLastActive},
			{"NosIncrease", testNosIncrease},
			{"GenesisFork", testGenesisFork},
			{"HistoryRows", testHistoryRows},
			{"LeafAndTitle", testLeafAndTitle},
			{"HistoryMatchesWholeTreeRead", testHistoryMatchesWholeTreeRead},
			{"HistoryReadsNoSiblingBodies", testHistoryReadsNoSiblingBodies},
			{"TreeReadsOnlyLiveCover", testTreeReadsOnlyLiveCover},
			{"ToolSnapshotsAndReadMessages", testToolSnapshotsAndReadMessages},
			{"ResolveAttachments", testResolveAttachments},
			// The purges sweep every earlier case's deletes; the restores
			// write message numbers ahead of the allocator, so they follow.
			{"PurgeAfterRetention", testPurgeAfterRetention},
			{"PurgeKeepsSharedPrefix", testPurgeKeepsSharedPrefix},
			{"PurgeBatches", testPurgeBatches},
			{"PurgeStampsUndated", testPurgeStampsUndated},
			{"RestoreTree", testRestoreTree},
			{"RestoreOpenFork", testRestoreOpenFork},
			{"RestoreHeld", testRestoreHeld},
		} {
			t.Run(c.name, func(t *testing.T) { c.fn(t, newFixture(db, c.name)) })
		}
	})
}

var t0 = time.Now().UTC().Truncate(time.Microsecond)

type fixture struct {
	db store.DB
	st *conversationdata.Store
	// conv is conversation's Service on st, which holds its reads.
	conv *app.Service
	rec  *recorder
	id   string // prefix of every ID the case creates
}

// newFixture is a fixture on db with a store of its own; id prefixes every
// ID the case creates.
func newFixture(db store.DB, id string) *fixture {
	st := conversationdata.New(db, wire.NewRegistry())
	return &fixture{db: db, st: st, conv: app.NewService(st.Bind, st), rec: &recorder{}, id: id}
}

// recorder keeps the facts of committed Txs, as the Listing folds a
// writer's facts only in that writer's Tx.
type recorder struct {
	mu    sync.Mutex
	facts []wire.Fact
}

func (r *recorder) add(fs []wire.Fact) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.facts = append(r.facts, fs...)
}

func (r *recorder) all() []wire.Fact {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]wire.Fact(nil), r.facts...)
}

// Publish records facts written outside atomic (Bind, AppendMessages) at
// once: those callers commit or fail the case.
func (r *recorder) Publish(_ context.Context, fs ...wire.Fact) error {
	r.add(fs)
	return nil
}

// txFacts is one Tx's sink.
type txFacts struct{ fs []wire.Fact }

func (t *txFacts) Publish(_ context.Context, fs ...wire.Fact) error {
	t.fs = append(t.fs, fs...)
	return nil
}

// atomic runs fn in one Tx of the store, recording the Tx's facts once it
// commits.
type atomic struct{ f *fixture }

func (f *fixture) atomic() atomic { return atomic{f} }

func (a atomic) Do(ctx context.Context, fn func(app.Repos) error) error {
	sink := &txFacts{}
	err := a.f.db.InTx(ctx, func(_ context.Context, tx store.Tx) error { return fn(a.f.st.Bind(tx, sink)) })
	if err == nil {
		a.f.rec.add(sink.fs)
	}
	return err
}

// deps are the standalone commands' Deps over the store. Their Tx's facts
// go to the recorder once it commits instead of to the list, which these
// cases do not hold.
func (f *fixture) deps(c kernel.Clock) app.Deps {
	return app.Deps{Tx: f.db, Clock: c, Bind: func(tx store.Tx, _ app.FactSink) app.Repos {
		sink := &txFacts{}
		tx.OnCommit(func() { f.rec.add(sink.fs) })
		return f.st.Bind(tx, sink)
	}}
}

func (f *fixture) tree(s string) kernel.TreeID     { return kernel.TreeID(f.id + "-" + s) }
func (f *fixture) branch(s string) kernel.BranchID { return kernel.BranchID(f.id + "-" + s) }
func (f *fixture) node(s string) kernel.NodeID     { return kernel.NodeID(f.id + "-" + s) }

func (f *fixture) do(t *testing.T, fn func(app.Repos) error) {
	t.Helper()
	if err := f.atomic().Do(context.Background(), fn); err != nil {
		t.Fatal(err)
	}
}

// deleteBranch soft-deletes b with no run counted, in one Tx.
func (f *fixture) deleteBranch(t *testing.T, b kernel.BranchID) {
	t.Helper()
	f.do(t, func(r app.Repos) error {
		s, err := app.LockDeleteIn(context.Background(), r, "owner", b)
		if err != nil {
			return err
		}
		_, err = app.DeleteBranchIn(context.Background(), r, s, nil, t0)
		return err
	})
}

func (f *fixture) openRoot(t *testing.T, tree kernel.TreeID, root kernel.BranchID) {
	t.Helper()
	f.do(t, func(r app.Repos) error {
		return app.NewOpenRoot().Do(context.Background(), r, "owner", tree, root, t0)
	})
}

func (f *fixture) acquire(t *testing.T, b kernel.BranchID) kernel.LeaseRef {
	t.Helper()
	_, done := f.db.Process().Hold(context.Background(), kernel.WriterKey(b))
	t.Cleanup(done)
	var ref kernel.LeaseRef
	f.do(t, func(r app.Repos) (err error) {
		ref, err = r.Leases().Acquire(context.Background(), kernel.WriterKey(b))
		return err
	})
	return ref
}

func (f *fixture) release(t *testing.T, ref kernel.LeaseRef) {
	t.Helper()
	f.do(t, func(r app.Repos) error { return r.Leases().Release(context.Background(), ref) })
}

func (f *fixture) append(b kernel.BranchID, expected kernel.Seq, lease *kernel.LeaseRef, es ...wire.Entry) (kernel.Seq, error) {
	var head kernel.Seq
	err := f.atomic().Do(context.Background(), func(r app.Repos) (err error) {
		_, head, err = app.NewAppendEntries().Do(context.Background(), r, b, expected, lease, es)
		return err
	})
	return head, err
}

func (f *fixture) fold(t *testing.T, b kernel.BranchID) wire.PathView {
	t.Helper()
	var v wire.PathView
	if err := f.st.View(context.Background(), func(ctx context.Context, r app.Reads) (err error) {
		v, err = app.NewFoldBranch(r.Branches()).Do(ctx, b)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return v
}

func user(id kernel.NodeID, s string) wire.Node {
	return wire.Node{ID: id, Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: s}}}
}

func assistant(id kernel.NodeID, s string) wire.Node {
	return wire.Node{ID: id, Role: wire.RoleAssistant, Parts: wire.Parts{wire.Text{Text: s}}}
}
