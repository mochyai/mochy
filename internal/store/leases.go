package store

import (
	"context"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store/domain"
)

// LeaseInfo is a key's holder, Gen and whether that holder is alive.
type LeaseInfo = domain.LeaseInfo

// LivenessTopic is the Hint Retire and a re-registration publish; the store
// subscribes to it itself to re-read the live holders at once.
const LivenessTopic = domain.LivenessTopic

// AcquireOption modifies Acquire. Steal is the only one.
type AcquireOption interface{ acquireOption() }

type stealOption struct{}

func (stealOption) acquireOption() {}

// Steal makes Acquire move Gen on whether the holder is alive or not. Only
// for the machine and egress connections (one machine, one tab
// reconnecting); work items and attempts never use it.
func Steal() AcquireOption { return stealOption{} }

// Stealing reports whether opts carry Steal; providers call it.
func Stealing(opts []AcquireOption) bool {
	for _, o := range opts {
		if _, ok := o.(stealOption); ok {
			return true
		}
	}
	return false
}

// Leases are keys (key, gen, holder) without expiry. The holder is always
// the process identity, Process().Holder(); whether it is alive is its
// liveness row's business. While a key's row exists its Gen grows and is
// never reused.
type Leases interface {
	// Acquire takes key as this process when it has no live holder (absent,
	// released, or its holder's liveness row expired, retired or gone); Gen
	// moves on by one. A live holder, this process included, returns the
	// soft ErrLeaseHeld at once and holds no lock. A key not Held first
	// returns ErrUnregistered; a stopped process, or one whose own liveness
	// row has expired, ErrProcessStopped.
	Acquire(tx Tx, key string, opts ...AcquireOption) (kernel.LeaseRef, error)
	// WithTransient acquires a transient single-Tx fence on key when key has no
	// live holder (requiring key to be Held and this process alive). Inside fn,
	// tx's fence set treats key as held at prevGen+1 so fenced checks and
	// writes succeed; if fn returns nil, store_leases advances to prevGen+1
	// with holder cleared. If fn returns an error, store_leases.gen is never
	// advanced, tx's fence set is restored, and fn's error is returned unmasked.
	WithTransient(tx Tx, key string, fn func(kernel.LeaseRef) error) error
	// Check checks refs against the Tx's fence set (D-r3-4): a key already
	// in it (declared by Fenced, Acquired or Checked in this Tx) is judged
	// in memory; the new keys are read FOR SHARE in one statement and join
	// the set, so a later takeover waits for this Tx to commit. A moved Gen
	// or a released key returns the soft ErrLeaseLost, after every row was
	// read, so a caller of several refs Checks each one again in memory.
	// Liveness is not checked: a holder past its expiry nobody took over is
	// still the only writer.
	Check(tx Tx, refs ...kernel.LeaseRef) error
	// CheckBatch reads the refs not yet in the Tx's fence set FOR SHARE
	// SKIP LOCKED and joins the rows it read, so the caller can Check each
	// ref in memory. A key whose row another transaction holds is left out
	// and named in busy: the caller keeps its writes for a later Tx instead
	// of waiting. An absent key is in neither, and the caller's Check
	// reports it lost. SQLite's single writer holds no row back.
	CheckBatch(tx Tx, refs ...kernel.LeaseRef) (busy []string, err error)
	// Get reads the given keys; absent keys are left out, in no order.
	Get(s Snapshot, keys ...string) ([]LeaseInfo, error)
	// Release clears the holder; Gen is kept and the key can be taken at
	// once. A moved Gen returns the soft ErrLeaseLost.
	Release(tx Tx, ref kernel.LeaseRef) error
	// Forget deletes a key with no live holder. A live holder returns the
	// soft ErrLeaseHeld; a missing row is a no-op. Deleting a row discards
	// its Gen history (a later Acquire would start at Gen 1 again), so
	// callers must only Forget keys tied to permanently purged identities
	// that will never be acquired again.
	Forget(tx Tx, key string) error
}

// Process is the identity of one DB handle (each isolated instance is its
// own): one liveness row, one renewal timer and the in-memory register of
// the keys in use. Renewal, reconciliation and self-stop are the store's;
// consumers only Hold and call done.
type Process interface {
	// Holder is the current identity. After a self-stop a new one is made;
	// an old one is never reused.
	Holder() string
	// Hold registers key before the Tx that Acquires it; call done after
	// that Acquire failed or after the Tx that let the key go committed.
	// A key may be held several times; it is out of use after the last
	// done. held derives from ctx and is cancelled with ErrProcessStopped
	// when this identity ends; the holder runs its attempt, tool processes
	// and connections on it.
	Hold(ctx context.Context, key string) (held context.Context, done func())
	// Live returns the live holders and the earliest expiry among them by
	// the DB clock (zero when none).
	Live(s Snapshot) (holders []string, next time.Time, err error)
	// Alive reports whether the current identity holds a registered
	// liveness row: false from a self-stop (the row found expired or dead,
	// or renewals failing for 2/3 of the TTL) until a new identity
	// registers, and for good after Retire. A false Alive is the store's
	// own judgment that this process cannot hold keys now.
	Alive() bool
	// StartedAlone reports whether no other process held a live liveness
	// row when this handle registered its first identity, read in that
	// registration's Tx: true means nobody else was serving the DB until
	// this process started. A later re-registration does not change it.
	StartedAlone() bool
	// Retire marks this process's liveness row dead and publishes a
	// liveness Hint: the keys not yet let go are taken over at once. Later
	// Acquires return ErrProcessStopped. When the DB is unreachable it
	// returns the error and the row expires instead.
	Retire(ctx context.Context) error
}
