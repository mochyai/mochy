package store

import "github.com/mochyai/mochy/internal/store/domain"

// Typed errors. Every unmet condition is a soft result that leaves the Tx
// usable: ErrLeaseHeld, ErrLeaseLost, ErrSeqConflict, ErrFenceMismatch,
// ErrVersionConflict, ErrNotFound, ErrStreamExists, ErrEmptyAppend and
// Append's per-item results. Only an SQL-level error poisons the Tx;
// later calls then return ErrTxAborted.
var (
	ErrSeqConflict     = domain.ErrSeqConflict
	ErrLeaseLost       = domain.ErrLeaseLost
	ErrLeaseReleased   = domain.ErrLeaseReleased
	ErrLeaseHeld       = domain.ErrLeaseHeld
	ErrVersionConflict = domain.ErrVersionConflict
	ErrNotFound        = domain.ErrNotFound
	ErrStreamExists    = domain.ErrStreamExists
	ErrFenceMismatch   = domain.ErrFenceMismatch
	ErrEmptyAppend     = domain.ErrEmptyAppend
	ErrHintTooLarge    = domain.ErrHintTooLarge
	ErrInvalidName     = domain.ErrInvalidName

	ErrLocked              = domain.ErrLocked
	ErrUnknownEngine       = domain.ErrUnknownEngine
	ErrEngineSingleProcess = domain.ErrEngineSingleProcess
	ErrMigrationGap        = domain.ErrMigrationGap
	ErrMigrationChecksum   = domain.ErrMigrationChecksum

	ErrCommitUnknown   = domain.ErrCommitUnknown
	ErrNestedTx        = domain.ErrNestedTx
	ErrNestedIsolation = domain.ErrNestedIsolation
	ErrTxAborted       = domain.ErrTxAborted
	// ErrRetryable covers deadlock, serialization failure, SQLite BUSY, lock
	// timeout and statement timeout.
	ErrRetryable = domain.ErrRetryable
	// ErrRejected: the database refused the data (constraint, malformed or
	// out-of-range value); retrying the same statement cannot succeed.
	ErrRejected = domain.ErrRejected
	// ErrUnregistered: Acquire of a key not Held first, a programming error.
	ErrUnregistered = domain.ErrUnregistered
	// ErrProcessStopped: this process identity has ended (self-stop or
	// Retire). Hold's ctx is cancelled with it as the cause.
	ErrProcessStopped = domain.ErrProcessStopped
)
