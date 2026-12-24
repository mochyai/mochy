package app_test

import (
	"errors"
	"testing"

	runapp "github.com/mochyai/mochy/internal/run/app"
	"github.com/mochyai/mochy/internal/store"
)

func TestSendNowRedoesOnVersionConflict(t *testing.T) {
	t.Parallel()
	for _, conflicts := range []int{1, 2} {
		t.Run(string(rune('0'+conflicts)), func(t *testing.T) {
			t.Parallel()
			rigs(t, func(t *testing.T, r *rig) {
				out, _ := r.admitOn(t, "busy")
				f := &failAfterBody{Transactor: r.Stores.Tx, err: store.ErrVersionConflict, left: conflicts}
				r.Stores.Tx = f
				got, err := r.sendNow().Do(t.Context(), p1, runapp.SendInput{Branch: out.Branch, Key: "now", Message: text("new turn")})
				if f.calls != 2 {
					t.Fatalf("transaction calls %d, want 2", f.calls)
				}
				if conflicts == 2 {
					if !errors.Is(err, store.ErrVersionConflict) || r.pendingTurns(t, out.Branch) != 0 {
						t.Fatalf("double conflict: %v, pending %d", err, r.pendingTurns(t, out.Branch))
					}
				} else if err != nil || !got.Queued || r.pendingTurns(t, out.Branch) != 1 {
					t.Fatalf("retry %+v, %v; pending %d", got, err, r.pendingTurns(t, out.Branch))
				}
			})
		})
	}
}
