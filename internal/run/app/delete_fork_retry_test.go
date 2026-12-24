package app_test

import (
	"errors"
	"testing"

	convapp "github.com/mochyai/mochy/internal/conversation/app"
	runapp "github.com/mochyai/mochy/internal/run/app"
)

// A fork can invalidate the delete after its writes; the whole attempt
// rolls back and the use case must obtain a fresh map in another Tx.
func TestDeleteRetriesForkConflict(t *testing.T) {
	t.Parallel()
	for _, n := range []int{1, 3} {
		t.Run(string(rune('0'+n)), func(t *testing.T) {
			t.Parallel()
			rigs(t, func(t *testing.T, r *rig) {
				w := r.idle(t, "base")
				deps := r.DeleteDeps()
				f := &failAfterBody{Transactor: deps.Tx, err: convapp.ErrForkRace, left: n}
				deps.Tx = f
				_, err := runapp.NewDeleteBranch(deps).Do(t.Context(), owner, w.Branch)
				status, statusErr := r.Stores.Conversation.Status(t.Context(), w.Branch)
				if statusErr != nil {
					t.Fatal(statusErr)
				}
				if n == 1 {
					if err != nil || f.calls != 2 || !status.Deleted {
						t.Fatalf("retry: %v calls=%d deleted=%v", err, f.calls, status.Deleted)
					}
				} else if !errors.Is(err, convapp.ErrForkRace) || f.calls != 3 || status.Deleted {
					t.Fatalf("exhaustion: %v calls=%d deleted=%v", err, f.calls, status.Deleted)
				}
			})
		})
	}
}
