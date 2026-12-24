package app_test

import (
	"context"
	"errors"
	"testing"

	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/msg/wire"
	runapp "github.com/mochyai/mochy/internal/run/app"
	loop "github.com/mochyai/mochy/internal/run/app/loop"
	ldomain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/store"
)

// Both entry points preserve the committed cancellation and fence the old holder.
func TestFailAbandonedRun(t *testing.T) {
	t.Parallel()
	for _, callerTx := range []bool{false, true} {
		name := "own transaction"
		if callerTx {
			name = "caller transaction"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, state := range []string{"running", "cancelled", "ended", "stale"} {
				t.Run(state, func(t *testing.T) {
					t.Parallel()
					oneRig(t, func(t *testing.T, r *rig) {
						out, lease := r.admitOn(t, "k1")
						want := execdomain.Failed
						switch state {
						case "cancelled":
							stopUnseen(t, r, out.Exec)
							want = execdomain.Cancelled
						case "ended":
							r.drive = drivesDone
							r.attempt(t, runapp.Attempt{Run: out.Run, Lease: lease})
							want = execdomain.Completed
						}
						fresh := steal(t, r.fx, lease.Key, "")
						if state != "stale" {
							lease = fresh
						}
						giveUp := func() error {
							a := r.attempts()
							g := runapp.GiveUp{Run: out.Run, Lease: lease}
							if callerTx {
								return r.DB.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error { return a.FailAbandonedRunIn(ctx, a.ScopeIn(tx), g) }, store.Fenced(lease))
							}
							return a.FailAbandonedRun(t.Context(), g)
						}
						before := r.run(t, out.Run)
						err := giveUp()
						if state == "stale" {
							if !errors.Is(err, store.ErrLeaseLost) || r.run(t, out.Run).State != before.State {
								t.Fatalf("stale holder: %v", err)
							}
							return
						}
						if err != nil {
							t.Fatal(err)
						}
						if got := r.run(t, out.Run); !got.Ended() || got.Outcome.Status != want {
							t.Fatalf("run %+v, want %s", got, want)
						}
						if err := giveUp(); err != nil {
							t.Fatalf("second give-up: %v", err)
						}
						release(t, r.fx, lease)
						if next := r.send(t, out.Branch, "next"); next.Queued {
							t.Fatal("slot still held after give-up")
						}
					})
				})
			}
		})
	}
}

// A run failed by a round cut short ends with its finish reason and the
// loop's text, which its live stream showed (old RunErrorText); its
// failure entry keeps how it stopped on its channels. A cancellation drops
// all of it: the run's outcome is its root's, which names the stop.
func TestFailureReachesRunEnd(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name           string
		canceled       bool
		reason, finish string
	}{{"failed", false, "loop's own cause", "max_tokens"}, {"canceled", true, string(execdomain.UserStop), ""}} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			oneRig(t, func(t *testing.T, r *rig) {
				out, lease := r.admitOn(t, "k1")
				r.drive = func(loop.DriveInput) (loop.DriveResult, error) {
					res := ended(ldomain.OutcomeFailed)
					res.Outcome.Failure, res.Outcome.Finish, res.Outcome.Reason = "output_truncated", "max_tokens", "loop's own cause"
					res.Outcome.ChannelStop = &wire.RunStop{Kind: "all_channels_failed", Channel: "c", ProviderID: "p",
						Error: "loop's own cause"}
					return res, nil
				}
				if tt.canceled {
					stopUnseen(t, r, out.Exec)
				}
				r.attempt(t, runapp.Attempt{Run: out.Run, Lease: lease})
				o := r.run(t, out.Run).Outcome
				var f *wire.Failure
				for _, e := range entries(t, r.fx, out.Branch, 0) {
					if e, ok := e.(wire.Failure); ok {
						f = &e
					}
				}
				if o.Reason != tt.reason || (f != nil) == tt.canceled || f != nil && (f.FinishReason != tt.finish ||
					f.Message != tt.reason || f.Stop == nil || f.Stop.Kind != "all_channels_failed") {
					t.Fatalf("outcome %+v, failure entry %+v", o, f)
				}
			})
		})
	}
}
