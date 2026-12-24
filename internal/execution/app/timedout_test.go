package app

import (
	"testing"

	"github.com/mochyai/mochy/internal/execution/domain"
)

func TestAbandonOutcome(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		end  AttemptEnd
		want domain.Status
	}{
		{"dead", AttemptEnd{Item: "w-root", Final: true}, domain.Interrupted},
		{"dead after a timeout", AttemptEnd{Item: "w-root", Final: true, TimedOut: true}, domain.TimedOut},
		{"cancelled wins", AttemptEnd{Item: "w-root", Final: true, TimedOut: true, Canceled: true}, domain.Cancelled},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			root := h.startCommand(t, "root")
			c.end.Lease = root.Lease()
			h.abandon(t, c.end)
			if got := h.exec(t, "root").Outcome().Status; got != c.want {
				t.Fatalf("outcome %s, want %s", got, c.want)
			}
		})
	}
}

// work runs its AttemptEnd hook (Abandon) before its Terminal hook, which
// may End the attempt this process still holds open under the same lease:
// that End finds the execution ended and writes nothing.
func TestEndAfterAbandonInOneTx(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	root := h.startCommand(t, "root")
	h.Emit(root, 1, payloads("queued"))
	err := h.db.Do(ctx, func(u Unit) error {
		if err := h.Abandon(ctx, u, AttemptEnd{Item: "w-root", Lease: root.Lease(), Final: true, TimedOut: true}); err != nil {
			return err
		}
		return h.EndIn(ctx, u, root, domain.Outcome{Status: domain.Failed}, domain.ResultRef{})
	})
	if err != nil {
		t.Fatalf("Abandon then EndIn: %v", err)
	}
	if got := h.exec(t, "root").Outcome().Status; got != domain.TimedOut {
		t.Fatalf("outcome %s, want the first close's timed_out", got)
	}
	if root.Err() == nil {
		t.Fatal("the attempt stays open after its execution ended")
	}
}
