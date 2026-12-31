package app

import (
	"context"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
)

// DetachedContext derives a context that preserves ctx's values, detaches from
// caller cancellation, and cancels once d has elapsed on clk. The returned
// stop function releases the timer and cancels the derived context.
func DetachedContext(ctx context.Context, clk kernel.Clock, d time.Duration) (context.Context, func()) {
	c, cancel := kernel.ClockTimeout(context.WithoutCancel(ctx), clk, d)
	return c, cancel
}
