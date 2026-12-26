package app

import (
	"context"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/work/domain"
)

// Items is implemented by work/data. The *Tx methods run in the caller's
// Tx, Queue's commands through them, with the ref valid and the times
// final; every other method is one Tx of its own. On a version CAS
// conflict a method re-reads and redoes the domain command in the Tx a
// bounded number of times. Final errors: domain.ErrStaleAttempt,
// domain.ErrNotClaimable, store.ErrLeaseHeld, store.ErrLeaseLost,
// store.ErrProcessStopped, domain.ErrTerminal, ErrNotFound.
type Items interface {
	// EnqueueTx creates item id from req, or answers with the item
	// already holding {Kind, Key} (created false) by its
	// domain.Item.Keeps. A concurrent insert under the key is redone.
	EnqueueTx(ctx context.Context, tx store.Tx, req EnqueueReq, id domain.ItemID, now time.Time) (domain.ItemID, bool, error)
	WakeTx(ctx context.Context, tx store.Tx, ref ItemRef, at, now time.Time) error
	RescheduleTx(ctx context.Context, tx store.Tx, ref ItemRef, at, now time.Time) error
	// VoidTx ends a never-started Scheduled item; any other live item is
	// domain.ErrNotVoidable. When the kind has a Terminal hook it runs
	// under an Acquire of the FenceKey taken before the item row is
	// locked, the order a claim takes them in.
	VoidTx(ctx context.Context, tx store.Tx, ref ItemRef, now time.Time) error
	// LiveTx reads the live items of kind whose dedupe key starts with
	// prefix, oldest first, without locking them.
	LiveTx(ctx context.Context, tx store.Tx, kind domain.KindName, prefix string) ([]LiveItem, error)
	// LiveAt reads the live items of kind whose dedupe key starts with prefix
	// on a read-only store.Snapshot without opening a write transaction.
	LiveAt(ctx context.Context, sn store.Snapshot, kind domain.KindName, prefix string) ([]LiveItem, error)
	// LockLiveItemTx locks and reads the live work_items row id inside the
	// caller's Tx (FOR UPDATE on PostgreSQL). Returns found=false when id is
	// absent or already terminal.
	LockLiveItemTx(ctx context.Context, tx store.Tx, id domain.ItemID) (LiveItem, bool, error)
	// EndTx ends the attempt Running under lease with out, as End does,
	// and lets lease go; no item Running under lease is a no-op.
	EndTx(ctx context.Context, tx store.Tx, lease kernel.LeaseRef, out domain.Outcome, now time.Time) error
	// ProgressTx resets the failures of the item Running under lease, as
	// domain.Item.Progress does; no item Running under lease is a no-op.
	ProgressTx(ctx context.Context, tx store.Tx, lease kernel.LeaseRef) error
	// Candidates is one claim round's read of items of kinds.
	// Takeovers are exact: the Running items whose holder is not among
	// Process.Live's live holders (D-r2-7), read from the source of truth
	// in the same snapshot as the liveness table; an implementation that
	// cannot share that snapshot cannot replace this half. Due are
	// Scheduled items due at now, at most limit-len(Takeovers). An
	// implementation may leave out the items whose FenceKey a live
	// holder's Running item keeps; they come back when the commit that
	// frees the key hints ready, or on the Resync a dead holder brings.
	// NextDue, when HasNext, is the earliest Due after now.
	// Due and NextDue may come from an index that is stale, repeats or
	// misses items, or reports NextDue late; a later Hint or Resync makes
	// up for it:
	//   - an item a call missed is found by the next call after the
	//     item's own ready Hint or the next Resync, so an index has to
	//     locate the item from that Hint (its payload stays the due time:
	//     the bus dedups by topic and payload);
	//   - an index that loses data sends a Resync or rebuilds from the
	//     source of truth, and on a Resync it rebuilds.
	// NextDue is after now whatever the index: a waiting loop arms its
	// timer with it. One snapshot meets the whole contract in one read.
	Candidates(ctx context.Context, kinds []domain.KindName, now time.Time, limit int) (Round, error)
	// Orphans returns one bounded page of Running items of kinds held by this
	// process's identity, ordered by (started_at, id), excluding item IDs in
	// exclude and starting strictly after after (when after.ID != "").
	// limit <= 0 falls back to a bounded default page size.
	Orphans(ctx context.Context, kinds []domain.KindName, exclude []domain.ItemID, after OrphanCursor, limit int) (OrphanPage, error)
	// Acquire takes the FenceKey, Held by the caller, with Leases.Acquire as
	// this process, for a first claim and a takeover alike, and writes the
	// holder column in the same Tx; on takeover it ends the old attempt as
	// Abandoned and runs the AttemptEnd hooks with the old LeaseRef. Acquire
	// and End classify by the item's spec snapshot; their spec argument is
	// the registry's and is not read.
	Acquire(ctx context.Context, id domain.ItemID, now time.Time, spec domain.KindSpec) (AttemptInput, error)
	// AcquireTx is Acquire in the caller's tx, for an item created
	// earlier in it (ClaimLocal.In).
	AcquireTx(ctx context.Context, tx store.Tx, id domain.ItemID, now time.Time) (AttemptInput, error)
	// End's Tx is Fenced(lease): InTx redoes it by the store rule, and a
	// redo that finds the attempt already ended by this lease succeeds.
	End(ctx context.Context, no domain.AttemptNo, lease kernel.LeaseRef, out domain.Outcome, now time.Time, spec domain.KindSpec) (domain.ItemState, error)
	Get(ctx context.Context, ref ItemRef) (domain.Item, []domain.AttemptRecord, error)
	// Purge deletes terminal items of the kinds in specs whose snapshotted
	// retention has passed; the spec values themselves are not read.
	Purge(ctx context.Context, now time.Time, specs map[domain.KindName]domain.KindSpec, limit int) (int, error)
}

// Round is what one Candidates call found.
type Round struct {
	Takeovers []domain.ClaimableView
	Due       []domain.ClaimableView
	NextDue   time.Time
	HasNext   bool
}

// OrphanCursor is the (started_at, id) keyset position for paginating Orphans.
// A zero cursor (ID == "") starts from the oldest Running item.
type OrphanCursor struct {
	StartedAt time.Time
	ID        domain.ItemID
}

// OrphanPage is one bounded page of Running items held by this identity.
type OrphanPage struct {
	Views []domain.ClaimableView
	Next  OrphanCursor
	More  bool
}

// Liveness is the subset of store.Process the job use cases call: the
// process identity attempts run as, and the Hold of a FenceKey before the
// Tx that claims it.
type Liveness interface {
	Holder() string
	Hold(ctx context.Context, key string) (held context.Context, done func())
}

var _ Liveness = (store.Process)(nil)

// Hints is a verbatim subset of store.Hints.
type Hints interface {
	Subscribe(ctx context.Context, topics ...string) <-chan store.Hint
}

var _ Hints = (store.Hints)(nil)

// Handler runs one attempt. Other contexts provide it through a host
// adapter. Business writes are fenced by in.Lease; after a takeover the same
// Payload may run again, so the owner makes it idempotent. When Yield
// closes, the handler returns Yielded at a committed boundary. Its ctx ends
// with store.ErrProcessStopped when the process stops itself; it then
// writes nothing more.
type Handler interface {
	Handle(ctx context.Context, in AttemptInput) domain.Outcome
}

// AttemptInput is one claimed attempt. Lease.Key is the item's FenceKey.
type AttemptInput struct {
	ItemID   domain.ItemID
	Kind     domain.KindName
	Key      domain.DedupeKey
	Payload  []byte
	No       domain.AttemptNo
	Lease    kernel.LeaseRef
	Deadline time.Time
	Yield    <-chan struct{}
}

// EnqueueReq asks for an item. A zero Due means now.
type EnqueueReq struct {
	Kind    domain.KindName
	Key     domain.DedupeKey
	Payload []byte
	Due     time.Time
}

// LiveItem is a live item as a consumer reads it in its Tx: Running while
// an attempt holds it, Started once any attempt has (a Scheduled item in
// backoff is Started).
type LiveItem struct {
	ID      domain.ItemID
	Key     domain.DedupeKey
	Payload []byte
	Running bool
	Started bool
}
