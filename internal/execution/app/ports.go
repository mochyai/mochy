package app

import (
	"context"
	"time"

	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// Transactor opens the use cases' own transactions; store.DB is one. In
// forms never open a Tx or retry; Hints and OnCommit take effect only
// after the outermost commit (D-r3-3).
type Transactor interface {
	InTx(ctx context.Context, fn func(ctx context.Context, tx store.Tx) error, opts ...store.TxOption) error
}

// Binder returns the Unit of tx; execution/data's Store.Bind is one.
type Binder func(tx store.Tx) Unit

// Unit is one store.Tx; data/sql.Bind(tx) returns it. There is no
// OnRollback: what a Tx holds that its commit would settle is let go on
// Tx.Done.
type Unit interface {
	Executions() ExecutionRepo
	EarlyStops() EarlyStopRepo
	Stream() StreamLog
	Purges() PurgeStore
	Runs() RunRepo
	Tx() store.Tx
	OnCommit(f func())
}

// ExecutionRepo: Create is unique per ExecID (ErrExists) and is the only
// write of Placement. Work goes from empty to set once and is unique
// when set. Save CASes on version (ErrConflict). A missing row is
// ErrNotFound. Every write hints ExecTopic in the Tx, and a Save whose
// events hold CancelRequested hints StopTopic with the execution id.
type ExecutionRepo interface {
	Get(ctx context.Context, id kernel.ExecID) (*domain.Execution, Version, error)
	// Lock is Get with the row locked for the rest of the Tx (FOR UPDATE on
	// PG; SQLite's one writer already is the lock).
	Lock(ctx context.Context, id kernel.ExecID) (*domain.Execution, Version, error)
	ByWorkItem(ctx context.Context, item workdomain.ItemID) (*domain.Execution, Version, error)
	Create(ctx context.Context, e *domain.Execution, ev domain.ExecutionStarted) error
	Save(ctx context.Context, e *domain.Execution, ifVersion Version, evs ...domain.Event) error
	SetHandle(ctx context.Context, id kernel.ExecID, h []byte) error
	Settlement(ctx context.Context, id kernel.ExecID) (Settlement, error)
	Children(ctx context.Context, parent kernel.ExecID) ([]*domain.Execution, error)
	Descendants(ctx context.Context, root kernel.ExecID) ([]domain.EdgeRow, error)
	// ForegroundTree reads, in one query, the descendants below root
	// reached over foreground edges only, parents before children.
	ForegroundTree(ctx context.Context, root kernel.ExecID) ([]TreeNode, error)
	// LockRoots locks the root rows of ids for the rest of the Tx, in id
	// order (FOR UPDATE on PG; SQLite's one writer already is the lock).
	LockRoots(ctx context.Context, ids []kernel.ExecID) error
	// Stopping returns those of ids that are stopping, with their reason,
	// in one query.
	Stopping(ctx context.Context, ids []kernel.ExecID) (map[kernel.ExecID]domain.CancelReason, error)
	// ByIDs reads those of ids that exist, in one query, in id order.
	ByIDs(ctx context.Context, ids []kernel.ExecID) ([]*domain.Execution, error)
	// LiveQuestions lists the questions not yet ended, in id order.
	LiveQuestions(ctx context.Context) ([]kernel.ExecID, error)
	// LiveBranchRuns lists owner's run executions on bs that have not ended
	// or still keep a live descendant, in id order.
	LiveBranchRuns(ctx context.Context, owner kernel.OwnerID, bs []kernel.BranchID) ([]kernel.ExecID, error)
}

// TreeNode is one execution of a ForegroundTree read and its version.
type TreeNode struct {
	Exec    *domain.Execution
	Version Version
}

// EarlyStopRepo is for root executions only, unique on (owner, id); a
// unique-key insert conflict serializes Record against ClaimStart. Record
// reports started when the execution row exists, and ErrStartClaimed when
// a claim without an execution holds id. ClaimStart returns nil when there
// is no stop, and fresh when this call wrote the claim, so no admission
// committed under id before; repeating it in one Tx, or after a Start, is
// a no-op.
type EarlyStopRepo interface {
	Record(ctx context.Context, owner kernel.OwnerID, id kernel.ExecID, r domain.CancelReason) (started bool, err error)
	ClaimStart(ctx context.Context, owner kernel.OwnerID, id kernel.ExecID) (stop *domain.EarlyStop, fresh bool, err error)
}

// StreamLog is the fenced append: a key other than the stream's FenceKey
// is ErrFenceMismatch, a gen not current or expired by the DB clock is
// ErrLeaseLost, an expectedSeq other than the tail is ErrSeqConflict.
// It hints StreamTopic after commit.
type StreamLog interface {
	StreamReads
	Create(ctx context.Context, id kernel.ExecID, fenceKey string) error
	// PlanHead is Head plus every Round mark, which a reader planning from
	// an old cursor needs to know the round a seq is in. It may read the
	// run's control chunks, so only planning uses it.
	PlanHead(ctx context.Context, id kernel.ExecID) (domain.StreamHead, error)
	Append(ctx context.Context, id kernel.ExecID, expectedSeq int64, lease kernel.LeaseRef, cs []domain.Chunk) error
}

// StreamReads read a stream: a StreamLog's in its Tx, RunReader.ReadTasks'
// in a snapshot of its own.
type StreamReads interface {
	// Head is the state a writer continues from; its cost does not grow
	// with the rounds of the run.
	Head(ctx context.Context, id kernel.ExecID) (domain.StreamHead, error)
	ReadRange(ctx context.Context, id kernel.ExecID, from int64, limit int) ([]domain.Chunk, error)
}

// PurgeStore deletes what ended executions no longer need. PurgeStreams
// drops the stream of up to limit executions that ended
// (Ended or Delivered) at or before endedBefore, keeping their rows; an
// exec-key lease still held keeps that execution's stream for a later
// round.
// PurgeStops drops up to limit early stops recorded more than age ago by
// the DB clock, which dated them.
// PurgeBranches drops every execution on the branches with its run row,
// stream and early stop; their writer keys are conversation's.
type PurgeStore interface {
	PurgeStreams(ctx context.Context, endedBefore time.Time, limit int) (int, error)
	PurgeStops(ctx context.Context, age time.Duration, limit int) (int, error)
	PurgeBranches(ctx context.Context, bs []kernel.BranchID) (int, error)
}

// Leases is a verbatim subset of store.Leases, which satisfies it.
type Leases interface {
	// Acquire takes key as this process; the service Holds it first
	// (execHolds).
	Acquire(tx store.Tx, key string, opts ...store.AcquireOption) (kernel.LeaseRef, error)
	Release(tx store.Tx, ref kernel.LeaseRef) error
	Forget(tx store.Tx, key string) error
}

// StreamBatcher is the one in-process write path of registered streams,
// one Append per period. Write of a gen never Opened returns
// domain.ErrNoGenStart at once (the channel already holds it when Write
// returns) and queues nothing. An adopted child's appends need the parent
// stream's lease too, checked in the batch Tx. Cut hands the unflushed
// chunks to tx: its commit acknowledges them, and a tx that ended without
// commit gives them back (Tx.Done), so a redo of the Tx cuts them again;
// nobody resumes a cut by hand.
type StreamBatcher interface {
	// Settled returns once every flush in flight at the call has settled
	// and every Tx holding a cut has ended, or with ctx's error. A Cut
	// refused for an open cut is ErrCutOutstanding.
	Settled(ctx context.Context) error
	Write(id kernel.ExecID, lease kernel.LeaseRef, cs []domain.Chunk) <-chan error
	// Opened registers a gen of a stream of kind k.
	Opened(id kernel.ExecID, lease kernel.LeaseRef, k domain.Kind)
	Cut(tx store.Tx, id kernel.ExecID) (cs []domain.Chunk, expectedSeq int64, err error)
	Adopt(parent, child kernel.ExecID, lease kernel.LeaseRef)
}

// Tail wakes only after commit; wakes may merge, and a lost one comes back
// as a Resync wake, so callers reread on every wake and never poll.
type Tail interface {
	Subscribe(ctx context.Context, keys ...string) (wake <-chan struct{}, cancel func())
	// SubscribeStream is Subscribe on id's stream, the commits of this
	// Store's batcher flushes waking own; every other commit and a Resync
	// wake wake.
	SubscribeStream(ctx context.Context, id kernel.ExecID) (wake, own <-chan struct{}, cancel func())
	// ByIDsAt reads those of ids that exist inside a caller's read-only snapshot.
	ByIDsAt(ctx context.Context, sn store.Snapshot, ids []kernel.ExecID) ([]*domain.Execution, error)
}

// Work is the work.Queue commands execution calls, narrowed for this
// package's fakes. VoidTx ends a never-started item
// (workdomain.ErrNotVoidable otherwise); WakeTx wakes a live item's holder.
type Work interface {
	VoidTx(ctx context.Context, tx store.Tx, ref workapp.ItemRef) error
	WakeTx(ctx context.Context, tx store.Tx, ref workapp.ItemRef, at time.Time) error
}

// Hints is a verbatim subset of store.Hints, which satisfies it.
type Hints interface {
	Subscribe(ctx context.Context, topics ...string) <-chan store.Hint
}

var _ Hints = (store.Hints)(nil)
