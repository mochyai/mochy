// Package loop drives one agent attempt of a run directly over the bound
// streaming chat model and segmented tool barrier: every round commits
// through the attempt's own writes (Writes) under its fence, and history is
// the only checkpoint. The ports it reads other contexts through are
// declared here.
package loop

import (
	"errors"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/runevent"
)

var (
	// ErrYield is the cancel cause of a Drive ctx when the process is
	// draining; a stop is execdomain.ErrStopped (D-r4-2).
	ErrYield = errors.New("loop: yield to another process")

	// The writes' and ToolExecs' errors, wrapping the store's so errors.Is
	// works on both.
	ErrFenced        = errors.New("loop: fenced")
	ErrSeqConflict   = errors.New("loop: seq conflict")
	ErrInputsChanged = errors.New("loop: inputs changed")
	ErrLeaseHeld     = errors.New("loop: exec lease held")
	// ErrBranchDeleted is wire.ErrBranchDeleted: the branch was deleted
	// under the attempt, which then ends cancelled (D-convapp-17).
	ErrBranchDeleted = wire.ErrBranchDeleted
)

// ModelFailure is the classification a model error carries when the
// model context gave up on it.
type ModelFailure interface {
	error
	FailureKind() runevent.FailureKind
	Retryable() bool
}
