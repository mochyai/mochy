package app

import (
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/store"
)

// A standalone command that loses a version CAS runs once more in a new
// Tx; a second loss is returned as is (D-r3-3, the rule of inbox's former
// Atomic). Any other error is never rerun.
func TestStandaloneRetriesOnceOnVersionConflict(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		conflicts int
		wantTxs   int
		wantErr   error
	}{
		{"no conflict", 0, 1, nil},
		{"one conflict", 1, 2, nil},
		{"two conflicts", 2, 2, store.ErrVersionConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := newFakeDB()
			it, _ := enqueue(t, db, "b1", domain.Turn, domain.Queued, "k1")
			db.conflicts, db.txs = tc.conflicts, 0
			err := NewWithdrawItem(db.deps()).Do(ctx, alice, it.ID())
			if !errors.Is(err, tc.wantErr) || (tc.wantErr == nil && err != nil) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if db.txs != tc.wantTxs {
				t.Fatalf("%d Tx, want %d", db.txs, tc.wantTxs)
			}
		})
	}
	db := newFakeDB()
	if err := NewWithdrawItem(db.deps()).Do(ctx, alice, "it-missing"); !errors.Is(err, ErrNotFound) || db.txs != 1 {
		t.Fatalf("missing item: %v after %d Tx, want ErrNotFound after 1", err, db.txs)
	}
}
