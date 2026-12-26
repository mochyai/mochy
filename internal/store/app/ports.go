// Package app implements store.DB, except Isolate, over the engine ports a
// provider supplies: the ctx transaction mark, Tx abort state, OnCommit and
// Hint buffers, the lease and log use cases, and Bootstrap.
package app

import (
	"context"
	"iter"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/domain"
	"github.com/mochyai/mochy/internal/store/hintbus"
	"github.com/mochyai/mochy/internal/store/query"
)

// EngineTx is one engine transaction. Begin binds it to its ctx: when the
// ctx ends the engine rolls it back.
type EngineTx interface {
	query.Q
	Commit() error
	Rollback() error
}

// Engine opens transactions. PG writes at READ COMMITTED and reads at
// REPEATABLE READ READ ONLY; SQLite writes on its one connection with BEGIN
// IMMEDIATE and reads on the WAL pool. Errors come classified: deadlock,
// serialization failure, BUSY and timeouts wrap ErrRetryable; a connection
// failure during Commit wraps ErrCommitUnknown; a missing QueryRow row is
// ErrNotFound. Time reads back as UTC microseconds and a NUL is rejected.
type Engine interface {
	Begin(ctx context.Context) (EngineTx, error)
	BeginRead(ctx context.Context) (EngineTx, error)
	Engine() store.Engine
	Close() error
}

// HintBus is the bus of the instance; its contract is hintbus.Bus's.
type HintBus = hintbus.Bus

// MigrationLock is global within one instance (each isolated instance
// included): an advisory lock on PG, nothing on SQLite.
type MigrationLock interface {
	Lock(ctx context.Context) (unlock func(), err error)
}

// LeaseRepo works on the key rows (key, gen, holder). A holder is alive
// while its liveness row is unexpired by the DB realtime clock. Conflict
// and loss show as soft errors or ok=false, never as an SQL error, so they
// do not abort a PG transaction. Gen grows while the row exists; only
// Forget deletes it.
type LeaseRepo interface {
	// Acquire takes key for me when it has no live holder (any holder when
	// steal), in one conditional statement that also requires me alive.
	// Otherwise it returns ErrLeaseHeld, or ErrProcessStopped when me is
	// not alive.
	Acquire(tx query.Q, key, me string, steal bool) (kernel.LeaseRef, error)
	// LockFree locks key when it has no live holder without advancing gen,
	// inserting a temporary (key, '', 0) row if absent (inserted=true).
	LockFree(tx query.Q, key, me string) (prevGen int64, inserted bool, err error)
	// CommitTransient advances a LockFree-locked row from prevGen to nextGen
	// with holder cleared.
	CommitTransient(tx query.Q, key string, prevGen, nextGen int64) (ok bool, err error)
	// DiscardTransient deletes an uncommitted placeholder (gen=0, holder='')
	// inserted by LockFree when the transient operation is declined.
	DiscardTransient(tx query.Q, key string) error
	Release(tx query.Q, ref kernel.LeaseRef) (ok bool, err error)
	// Share reads the rows of keys FOR SHARE, so a later takeover waits for
	// this Tx. Absent keys are missing from the map.
	Share(tx query.Q, keys []string) (map[string]domain.LeaseState, error)
	// Lock reads the rows of keys FOR NO KEY UPDATE on PG, for a Tx that
	// intends to release one of those keys in the same Tx. Absent keys are
	// missing from the map.
	Lock(tx query.Q, keys []string) (map[string]domain.LeaseState, error)
	// ShareSkipLocked is Share, but a row another transaction holds is
	// skipped and named in busy. Absent keys are in neither result.
	ShareSkipLocked(tx query.Q, keys []string) (rows map[string]domain.LeaseState, busy []string, err error)
	Get(q query.Q, keys []string) ([]store.LeaseInfo, error)
	// Forget deletes a key with no live holder; a live one returns the soft
	// ErrLeaseHeld and a missing one is a no-op.
	Forget(tx query.Q, key string) error
}

// ProcessRepo works on the liveness rows (holder, expires_at), one per
// process identity, by the DB realtime clock.
type ProcessRepo interface {
	Register(tx query.Q, holder string, ttl time.Duration) error
	// Renew extends holder's row only while it is unexpired; ok=false means
	// the row expired, was marked dead or is gone.
	Renew(tx query.Q, holder string, ttl time.Duration) (ok bool, err error)
	// Owned lists the keys holder holds.
	Owned(q query.Q, holder string) ([]kernel.LeaseRef, error)
	// Let releases ref while holder still holds that gen.
	Let(tx query.Q, ref kernel.LeaseRef, holder string) (ok bool, err error)
	// Live lists the unexpired holders and their earliest expiry.
	Live(q query.Q) ([]string, time.Time, error)
	// Peers lists the unexpired holders other than me and the wait, by the
	// DB clock, until the first of them expires (zero when none).
	Peers(q query.Q, me string) ([]string, time.Duration, error)
	// ExpireAllBut marks dead every row whose holder does not start with
	// boot and returns how many it marked.
	ExpireAllBut(tx query.Q, boot string) (int64, error)
	Retire(tx query.Q, holder string) error
	Delete(tx query.Q, holder string) error
	// Purge deletes the rows dead for longer than age.
	Purge(tx query.Q, age time.Duration) error
}

// LogRepo works on owner tables <table>(key, seq, type, ver, data, at) and
// <table>_heads(key, head, fence_key). It validates table before splicing
// it into SQL. A conflict shows as no returned row.
type LogRepo interface {
	// Create inserts the stream's head row and initial rows atomically;
	// created is false when key already exists.
	Create(tx query.Q, table, key, fenceKey string, head kernel.Seq, rows []domain.KeyedEvent) (created bool, err error)
	// Heads returns the existing streams among keys.
	Heads(q query.Q, table string, keys []string) (map[string]domain.StreamState, error)
	// AppendFenced CASes each head From -> To conditioned on the stream being
	// unfenced or fenced by a key in ownedFences, and inserts rows for every
	// advanced stream. moved maps each advanced key to its fence_key.
	AppendFenced(tx query.Q, table string, adv []domain.Advance, rows []domain.KeyedEvent, ownedFences []string) (moved map[string]string, err error)
	Range(q query.Q, table, key string, after, upTo kernel.Seq) iter.Seq2[store.Record, error]
}

// LedgerRepo keys rows by (engine, component, version). Record commits in
// the Tx of the migration's DDL. The ledger lives inside the instance, so a
// reattached isolated instance knows what it has applied.
type LedgerRepo interface {
	Ensure(q query.Q) error
	Applied(q query.Q, e store.Engine, component string) ([]domain.AppliedMigration, error)
	Record(tx query.Q, component string, m domain.Migration) error
}
