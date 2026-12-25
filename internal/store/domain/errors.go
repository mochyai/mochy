// Package domain holds the store rules: the Lease aggregate, the Log and
// Facts rules, the migration ledger, Hint coalescing and identifier checks.
// It is pure: time comes in as the DB clock reading, nothing does I/O.
package domain

import (
	"errors"
	"fmt"
)

// Errors marked soft leave the Tx usable.
var (
	// ErrLeaseHeld is soft: Acquire or Forget found a live holder.
	ErrLeaseHeld = errors.New("store: lease held")
	// ErrLeaseLost is soft: the gen moved on or the key was released.
	ErrLeaseLost = errors.New("store: lease lost")
	// ErrLeaseReleased is soft: the key is still at the caller's gen with
	// holder cleared (already released). It wraps ErrLeaseLost so existing
	// ErrLeaseLost checks keep matching.
	ErrLeaseReleased = fmt.Errorf("%w: released", ErrLeaseLost)
	// ErrUnregistered: Acquire of a key the process did not Hold first.
	ErrUnregistered = errors.New("store: key not held by the process")
	// ErrProcessStopped: the process identity ended (self-stop or Retire).
	ErrProcessStopped = errors.New("store: process stopped")
	// ErrFenceMismatch: a fence is missing, unexpected, or names another key.
	ErrFenceMismatch = errors.New("store: fence mismatch")
	// ErrSeqConflict: expectedSeq differs from the stream head.
	ErrSeqConflict = errors.New("store: seq conflict")
	// ErrStreamExists is soft: Create found the stream already there.
	ErrStreamExists = errors.New("store: stream exists")
	// ErrEmptyAppend: an append carried no events.
	ErrEmptyAppend = errors.New("store: empty append")
	// ErrVersionConflict is soft: a small-aggregate version CAS matched no row.
	ErrVersionConflict = errors.New("store: version conflict")
	// ErrNotFound is soft: the aggregate, stream, lease or row does not exist.
	ErrNotFound = errors.New("store: not found")
	// ErrMigrationGap: a catalog or ledger is not a contiguous prefix from 1.
	ErrMigrationGap = errors.New("store: migration gap")
	// ErrMigrationChecksum: an applied migration's checksum changed.
	ErrMigrationChecksum = errors.New("store: migration checksum changed")
	// ErrUnknownEngine: the DSN scheme names no engine.
	ErrUnknownEngine = errors.New("store: unknown engine")
	// ErrEngineSingleProcess: a multi-instance form was configured with SQLite.
	ErrEngineSingleProcess = errors.New("store: engine is single-process")
	// ErrLocked: another process holds the SQLite state directory.
	ErrLocked = errors.New("store: state directory locked")
	// ErrHintTooLarge: a Hint payload exceeds MaxHintBytes.
	ErrHintTooLarge = errors.New("store: hint payload too large")
	// ErrInvalidName: a table name or IsolationID is not a safe identifier.
	ErrInvalidName = errors.New("store: invalid name")

	// ErrNestedTx: InTx or Read was called with a ctx already inside InTx.
	ErrNestedTx = errors.New("store: nested transaction")
	// ErrTxAborted: an earlier SQL error or the Tx deadline poisoned the Tx.
	ErrTxAborted = errors.New("store: transaction aborted")
	// ErrCommitUnknown: COMMIT was sent but its outcome is unknown.
	ErrCommitUnknown = errors.New("store: commit outcome unknown")
	// ErrRetryable: known not committed: deadlock, serialization failure,
	// SQLite BUSY, lock or statement timeout, a connection lost before
	// COMMIT. InTx redoes it.
	ErrRetryable = errors.New("store: retryable")
	// ErrNestedIsolation: Isolate was called on an isolated instance.
	ErrNestedIsolation = errors.New("store: nested isolation")
	// ErrRejected: the database refused the data itself, a constraint or a
	// malformed or out-of-range value (PG SQLSTATE class 22 and 23, SQLite
	// CONSTRAINT and TOOBIG). The same statement fails again, so nothing
	// redoes it.
	ErrRejected = errors.New("store: data rejected")
)
