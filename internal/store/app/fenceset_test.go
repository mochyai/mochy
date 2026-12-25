package app

import (
	"context"
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/domain"
)

// The fence set is the Tx's own (D-r3-4): declared keys are read FOR SHARE
// in one statement at open, keys Acquired or Checked in the Tx join it, and
// every later Check or append of a key in it reads nothing.
func TestFenceSetReadsEachKeyOnce(t *testing.T) {
	tests := []struct {
		name      string
		declare   bool
		body      func(ctx context.Context, f *fixture, tx store.Tx, ref kernel.LeaseRef) error
		wantErr   error // the last Check's
		wantReads [][]string
	}{
		{name: "declared, appended, acquired, checked", declare: true,
			body: func(ctx context.Context, f *fixture, tx store.Tx, ref kernel.LeaseRef) error {
				if err := appendS(f, tx); err != nil {
					return err
				}
				_, done := f.db.Process().Hold(ctx, "w2")
				defer done()
				r2, err := f.db.Leases().Acquire(tx, "w2")
				if err != nil {
					return err
				}
				return f.db.Leases().Check(tx, r2)
			}, wantReads: [][]string{{"w"}}},
		{name: "checked, appended, checked", body: func(_ context.Context, f *fixture, tx store.Tx, ref kernel.LeaseRef) error {
			if err := f.db.Leases().Check(tx, ref); err != nil {
				return err
			}
			if err := appendS(f, tx); err != nil {
				return err
			}
			return f.db.Leases().Check(tx, ref)
		}, wantReads: [][]string{{"w"}}},
		{name: "released in the Tx", declare: true, body: func(_ context.Context, f *fixture, tx store.Tx, ref kernel.LeaseRef) error {
			if err := f.db.Leases().Release(tx, ref); err != nil {
				return err
			}
			return f.db.Leases().Check(tx, ref)
		}, wantErr: store.ErrLeaseLost, wantReads: [][]string{{"w"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, store.EngineSQLite)
			ref := *fencedT(f)
			var opts []store.TxOption
			if tt.declare {
				opts = append(opts, store.Fenced(ref))
			}
			var last error
			err := f.db.InTx(context.Background(), func(ctx context.Context, tx store.Tx) error {
				last = tt.body(ctx, f, tx, ref)
				return nil
			}, opts...)
			if err != nil {
				t.Fatal(err)
			}
			if !errors.Is(last, tt.wantErr) {
				t.Fatalf("body = %v, want %v", last, tt.wantErr)
			}
			if len(f.leases.shared) != len(tt.wantReads) || len(f.leases.shared[0]) != len(tt.wantReads[0]) {
				t.Fatalf("lease reads %v, want %v", f.leases.shared, tt.wantReads)
			}
		})
	}
}

// A declared key whose Gen moved fails the whole InTx before fn runs.
func TestFencedOpenLost(t *testing.T) {
	f := newFixture(t, store.EngineSQLite)
	ref := *fencedT(f)
	f.leases.set(domain.LeaseState{Key: ref.Key, Holder: "b", Gen: ref.Gen + 1})
	ran := false
	err := f.db.InTx(context.Background(), func(context.Context, store.Tx) error { ran = true; return nil },
		store.Fenced(kernel.LeaseRef{Key: "other-absent", Gen: 1}, ref))
	if !errors.Is(err, store.ErrLeaseLost) || ran {
		t.Fatalf("InTx = %v, ran %v; want ErrLeaseLost before fn", err, ran)
	}
	if len(f.leases.shared) != 1 || len(f.leases.shared[0]) != 2 {
		t.Fatalf("lease reads %v, want both keys in one read", f.leases.shared)
	}
}

// An initial store.Fenced on an already-released lease (empty holder, same Gen)
// fails with ErrLeaseLost before fn runs.
func TestFencedOpenReleased(t *testing.T) {
	f := newFixture(t, store.EngineSQLite)
	ref := *fencedT(f)
	if err := f.db.InTx(context.Background(), func(_ context.Context, tx store.Tx) error {
		return f.db.Leases().Release(tx, ref)
	}); err != nil {
		t.Fatal(err)
	}
	f.leases.shared = nil
	ran := false
	err := f.db.InTx(context.Background(), func(context.Context, store.Tx) error {
		ran = true
		return nil
	}, store.Fenced(ref))
	if !errors.Is(err, store.ErrLeaseReleased) || !errors.Is(err, store.ErrLeaseLost) || ran {
		t.Fatalf("InTx on released lease = %v, ran %v; want ErrLeaseReleased (wrapping ErrLeaseLost) before fn", err, ran)
	}
	if len(f.leases.shared) != 1 || len(f.leases.shared[0]) != 1 {
		t.Fatalf("lease reads %v, want one Share read", f.leases.shared)
	}
}

// FencedRelease locks the declared keys via Lock instead of Share, and combining
// Fenced with FencedRelease deduplicates keys into one Lock call.
func TestFencedReleaseUsesLock(t *testing.T) {
	f := newFixture(t, store.EngineSQLite)
	ref := *fencedT(f)
	f.leases.shared = nil
	f.leases.locked = nil
	err := f.db.InTx(context.Background(), func(_ context.Context, tx store.Tx) error {
		return f.db.Leases().Check(tx, ref)
	}, store.FencedRelease(ref), store.Fenced(ref))
	if err != nil {
		t.Fatalf("InTx = %v, want nil", err)
	}
	if len(f.leases.shared) != 0 {
		t.Fatalf("shared reads %v, want none", f.leases.shared)
	}
	if len(f.leases.locked) != 1 || len(f.leases.locked[0]) != 1 || f.leases.locked[0][0] != ref.Key {
		t.Fatalf("locked reads %v, want [[%s]]", f.leases.locked, ref.Key)
	}
}

// Each Tx reads the row itself: a second Tx sees a takeover the first did
// not.
func TestFenceSetNotKeptAcrossTx(t *testing.T) {
	f := newFixture(t, store.EngineSQLite)
	ref := fencedT(f)
	check := func() error {
		return f.db.InTx(context.Background(), func(_ context.Context, tx store.Tx) error {
			return f.db.Leases().Check(tx, *ref)
		})
	}
	if err := check(); err != nil {
		t.Fatal(err)
	}
	f.leases.set(domain.LeaseState{Key: ref.Key, Holder: "b", Gen: ref.Gen + 1})
	if err := check(); !errors.Is(err, store.ErrLeaseLost) {
		t.Fatalf("Check after a steal = %v, want ErrLeaseLost", err)
	}
	if len(f.leases.shared) != 2 {
		t.Fatalf("lease reads %v, want 2", f.leases.shared)
	}
}

func appendS(f *fixture, tx store.Tx) error {
	head, _, err := f.db.Logs().Head(tx, table, "s")
	if err != nil {
		return err
	}
	return f.db.Logs().Append(tx, table, []store.AppendItem{{Key: "s", ExpectedSeq: head, Events: evs(1)}})[0].Err
}

// fencedRef is the current ref of lease w that fencedT acquired.
func fencedRef(f *fixture) *kernel.LeaseRef {
	s := f.leases.rows["w"]
	return &kernel.LeaseRef{Key: "w", Gen: s.Gen}
}

// A ref that failed its Check guards nothing: an append to its stream in
// the same Tx is ErrLeaseLost, though the row stays read once.
func TestFenceSetStaleCheckGuardsNothing(t *testing.T) {
	f := newFixture(t, store.EngineSQLite)
	ref := *fencedT(f)
	stale := kernel.LeaseRef{Key: ref.Key, Gen: ref.Gen - 1}
	var checkErr, appendErr error
	err := f.db.InTx(context.Background(), func(_ context.Context, tx store.Tx) error {
		checkErr = f.db.Leases().Check(tx, stale)
		appendErr = appendS(f, tx)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !errors.Is(checkErr, store.ErrLeaseLost) || !errors.Is(appendErr, store.ErrLeaseLost) {
		t.Fatalf("Check = %v, append = %v; want ErrLeaseLost for both", checkErr, appendErr)
	}
	if len(f.logs.rows) != 0 {
		t.Fatalf("rows %+v, want none", f.logs.rows)
	}
}

// Check of several refs reads the new keys in one statement and reports a
// loss; each ref Checked again is judged in memory.
func TestFenceSetCheckMany(t *testing.T) {
	f := newFixture(t, store.EngineSQLite)
	a := *fencedT(f)
	b, err := f.leases.Acquire(nil, "w2", f.db.Process().Holder(), false)
	if err != nil {
		t.Fatal(err)
	}
	stale := kernel.LeaseRef{Key: b.Key, Gen: b.Gen - 1}
	err = f.db.InTx(context.Background(), func(_ context.Context, tx store.Tx) error {
		if err := f.db.Leases().Check(tx, a, stale); !errors.Is(err, store.ErrLeaseLost) {
			t.Errorf("Check(a, stale) = %v, want ErrLeaseLost", err)
		}
		if err := f.db.Leases().Check(tx, a); err != nil {
			t.Errorf("Check(a) = %v", err)
		}
		if err := f.db.Leases().Check(tx, b); err != nil {
			t.Errorf("Check(b) = %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.leases.shared) != 1 || len(f.leases.shared[0]) != 2 {
		t.Fatalf("lease reads %v, want one read of both keys", f.leases.shared)
	}
}
