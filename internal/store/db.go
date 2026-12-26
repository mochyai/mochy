// Package store is the storage seam: transactions, post-commit callbacks,
// keys and liveness (fences), append logs and post-commit Hints.
// It holds interfaces, errors and value types only; the pg and sqlite
// providers each export Open, and host picks one by DSN scheme.
package store

import (
	"context"

	"github.com/mochyai/mochy/internal/kernel"
)

// Transactor opens a write transaction; DB is one.
type Transactor interface {
	// InTx runs fn in one atomic commit. The ctx fn receives carries the
	// transaction mark and deadline; fn uses only that ctx. Calling InTx or
	// Read with a marked ctx returns ErrNestedTx. An error from fn, a panic,
	// ctx cancellation before COMMIT or the deadline roll back.
	//
	// Redo rule: a failure known not to have committed (ErrRetryable) runs
	// fn again; ErrCommitUnknown does only under Fenced, where unchanged
	// Gens and an advanced head on a stream the previous run appended to
	// under a declared fence mean that run committed: InTx rolls back the
	// probe, runs the previous run's OnCommit callbacks and returns nil.
	// Every exit after ErrCommitUnknown emits a Resync.
	// A moved Gen returns ErrLeaseLost; an unfenced ErrCommitUnknown is
	// returned as is. Backoff starts at 20ms, doubles, is capped at TTL/6
	// and stops after 2/3 of the liveness TTL, at ctx end or at self-stop.
	// fn may run more than once, so it leaves effects only through tx and
	// OnCommit; an error fn returns itself is never redone.
	InTx(ctx context.Context, fn func(ctx context.Context, tx Tx) error, opts ...TxOption) error
}

// SnapshotReader opens a consistent read-only snapshot; DB is one.
type SnapshotReader interface {
	// Read gives fn one consistent read-only snapshot without blocking
	// writers. The ctx fn receives carries the mark and the same deadline
	// as InTx's; fn uses only that ctx. Past the deadline statements return
	// ErrTxAborted and Read returns the error.
	Read(ctx context.Context, fn func(ctx context.Context, s Snapshot) error) error
}

// DB is the one storage handle of a deployment.
type DB interface {
	Transactor
	SnapshotReader
	// Isolate derives or attaches the isolated instance named id. One id
	// always names the same instance and migrations run idempotently.
	// cleanup destroys all its data. Isolate on an isolated instance returns
	// ErrNestedIsolation.
	Isolate(ctx context.Context, id IsolationID) (db DB, cleanup func(), err error)
	Engine() Engine
	Leases() Leases
	Process() Process
	Logs() Logs
	Hints() Hints
	// SchemaAhead lists, as found when this DB migrated at open, the
	// components whose database holds migrations this binary does not
	// know: a newer release migrated it, and this one serves it after a
	// rollback. Empty when none.
	SchemaAhead() []SchemaAhead
	// Close stops the renewal timer and closes the connections without
	// marking the liveness row dead: to other processes it is a crash. A
	// clean shutdown calls Process().Retire first.
	Close() error
}

// TxOption modifies InTx.
type TxOption interface{ txOption() }

type confirmCommitOption struct{}

func (confirmCommitOption) txOption() {}

// ConfirmCommit keeps caller cancellation from interrupting the reply
// once COMMIT starts. The earlier of the caller and transaction deadlines
// still applies. Work before COMMIT and retries remain cancellable.
func ConfirmCommit() TxOption { return confirmCommitOption{} }

type fencedOption struct {
	refs      []kernel.LeaseRef
	exclusive bool
}

func (fencedOption) txOption() {}

// Fenced declares that the Tx writes under refs (D-r3-4): InTx reads their
// rows FOR SHARE in one statement when the Tx opens, returns ErrLeaseLost
// without running fn when a Gen has moved, and applies the ErrCommitUnknown
// redo rule to them. Several Fenced options add up.
//
// On ErrCommitUnknown, InTx recognizes an already-committed attempt without
// re-running fn only when it advanced a log head under a declared fence
// (Logs().Append) or released a declared key (Leases().Release). Any other
// Fenced closure may run again after an unknown commit, so fn must be
// idempotent by domain key, CAS, or upsert without overwriting newer committed
// state or assuming an earlier attempt's OnCommit ran.
func Fenced(refs ...kernel.LeaseRef) TxOption { return fencedOption{refs: refs} }

// FencedRelease is Fenced for a Tx that intends to release one or more of
// refs in the same Tx: InTx locks their rows FOR NO KEY UPDATE on PG when
// the Tx opens, avoiding FOR SHARE -> FOR NO KEY UPDATE upgrade deadlocks
// with concurrent readers of the same lease.
func FencedRelease(refs ...kernel.LeaseRef) TxOption {
	return fencedOption{refs: refs, exclusive: true}
}

// FencesOf returns every ref the Fenced or FencedRelease options in opts
// declare; providers call it.
func FencesOf(opts []TxOption) []kernel.LeaseRef {
	var refs []kernel.LeaseRef
	for _, o := range opts {
		if f, is := o.(fencedOption); is {
			refs = append(refs, f.refs...)
		}
	}
	return refs
}

// FencedExclusive reports whether any fence option in opts requests exclusive
// row locking (FencedRelease); providers call it.
func FencedExclusive(opts []TxOption) bool {
	for _, o := range opts {
		if f, is := o.(fencedOption); is && f.exclusive {
			return true
		}
	}
	return false
}

// Snapshot is the opaque handle of one consistent read. An app holds it and
// passes it on; only the data layer runs SQL on it, through store/query.
type Snapshot interface {
	snapshot() // only Read and InTx create one
}

// Tx is the opaque handle of one atomic commit, bound to the ctx InTx gave
// fn. It is also a Snapshot that reads its own writes. It is not nested
// and not shared across goroutines.
type Tx interface {
	Snapshot
	// OnCommit callbacks run in registration order only after COMMIT is
	// confirmed. They do not run on rollback or ErrCommitUnknown.
	OnCommit(fn func())
	// Done is closed once this run of fn has ended, after its OnCommit
	// callbacks when it committed, and never earlier (a cancelled ctx does
	// not close it). A holder that took something for the Tx lets it go
	// here when its OnCommit never ran.
	Done() <-chan struct{}
	tx() // only InTx creates a Tx, bound to InTx's ctx
}

// TxSeal is embedded by a provider's handle type to satisfy the unexported
// markers of Snapshot and Tx; nothing else embeds it.
type TxSeal struct{}

func (TxSeal) snapshot() {}
func (TxSeal) tx()       {}

// The markers are reached only through embedding, which unused analysis
// cannot see from this package.
var _ interface {
	snapshot()
	tx()
} = TxSeal{}
