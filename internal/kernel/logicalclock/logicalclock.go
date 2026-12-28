// Package logicalclock is a compatibility alias for internal/testkit/logicalclock
// preserved for external test suites. Production code must not import it.
package logicalclock

import (
	"time"

	tc "github.com/mochyai/mochy/internal/testkit/logicalclock"
)

// Clock is a logical kernel.Clock driven by AdvanceTo.
type Clock = tc.Clock

// New returns a logical clock starting at start.
func New(start time.Time) *Clock { return tc.New(start) }
