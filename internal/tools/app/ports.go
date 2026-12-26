package app

import (
	"context"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/toolrt"
)

// ExecStreams opens a new attempt generation of a tool exec's stream under
// lease and returns its Emitter. It is idempotent per (exec, gen).
type ExecStreams interface {
	OpenAttempt(ctx context.Context, id kernel.ExecID, lease kernel.LeaseRef) (toolrt.Emitter, error)
}

// ExecStops is execution's stop path as a background call sees it: Watch
// derives the call's ctx, run for owner, cancelled with the stop cause once
// exec is stopping; Stopping reads the cause it already has, nil when it is
// not stopping.
type ExecStops interface {
	Watch(ctx context.Context, exec kernel.ExecID, owner kernel.OwnerID) (context.Context, func())
	Stopping(ctx context.Context, exec kernel.ExecID) (stop error, err error)
}

// Compile-time checks that the base functions keep the signatures toolrt expects.
var (
	_ toolrt.Exec      = (&Catalog{}).Execute
	_ toolrt.AwaitFunc = (&Catalog{}).AwaitCall
)
