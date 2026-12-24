package app

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// A deleted branch's pending turns and notices are all withdrawn, one
// ItemWithdrawnV1 each; another branch's stay (TestInboxDeleteSessionDropsPending).
func TestWithdrawBranchIn(t *testing.T) {
	t.Parallel()
	db := newFakeDB()
	turn, _ := enqueue(t, db, "b1", domain.Turn, domain.Queued, "k1")
	notice, _ := enqueue(t, db, "b1", domain.TaskNotice, domain.Queued, "e1")
	other, _ := enqueue(t, db, "b2", domain.Turn, domain.Queued, "k2")
	facts := len(db.facts)
	var got []domain.Item
	if err := db.Do(ctx, func(r Repos) (err error) { got, err = WithdrawBranchIn(ctx, r, "b1"); return err }); err != nil {
		t.Fatal(err)
	}
	ids := make([]domain.ItemID, len(got))
	for i, it := range got {
		ids[i] = it.ID()
		if it.State() != domain.StateWithdrawn {
			t.Errorf("%s: %s", it.ID(), it.State())
		}
	}
	if !slices.Equal(ids, []domain.ItemID{turn.ID(), notice.ID()}) {
		t.Errorf("withdrawn %v", ids)
	}
	if n := len(db.facts) - facts; n != 2 {
		t.Errorf("%d facts, want 2", n)
	}
	for _, f := range db.facts[facts:] {
		if w, ok := f.(ItemWithdrawnV1); !ok || w.Branch != "b1" {
			t.Errorf("fact %+v", f)
		}
	}
	err := db.Do(ctx, func(r Repos) error {
		left, err := r.Items.Pending(ctx, "b2")
		if err != nil || len(left) != 1 || left[0].Item.ID() != other.ID() {
			t.Errorf("b2 pending %v, %v", left, err)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Do(ctx, func(r Repos) (err error) { got, err = WithdrawBranchIn(ctx, r, "b1"); return err }); err != nil || len(got) != 0 {
		t.Errorf("again: %v, %v", got, err)
	}
}

type conflictSaveRepo struct{ ItemRepo }

func (conflictSaveRepo) Save(context.Context, domain.Item, int64) error {
	return store.ErrVersionConflict
}

// WithdrawNoticeIn withdraws a caller's pending TaskNotice once, publishing
// ItemWithdrawnV1; missing, foreign, non-notice, already-withdrawn, claimed,
// or CAS-conflicted items return (false, nil) with no fact published.
func TestWithdrawNoticeIn(t *testing.T) {
	t.Parallel()
	db := newFakeDB()
	notice, _ := enqueue(t, db, "b1", domain.TaskNotice, domain.NextCall, "exec-1")
	claimed, _ := enqueue(t, db, "b1", domain.TaskNotice, domain.NextCall, "exec-2")
	turn, _ := enqueue(t, db, "b1", domain.Turn, domain.Queued, "turn-1")
	raced, _ := enqueue(t, db, "b1", domain.TaskNotice, domain.NextCall, "exec-3")

	// Claim the second notice so WithdrawNoticeIn sees it already claimed.
	if err := db.Do(ctx, func(r Repos) error {
		it, ver, err := r.Items.Get(ctx, claimed.ID())
		if err != nil {
			return err
		}
		if err := it.Claim("run-1", domain.RoundBoundary); err != nil {
			return err
		}
		return r.Items.Save(ctx, it, ver)
	}); err != nil {
		t.Fatal(err)
	}

	facts := len(db.facts)
	var ok bool
	// Pending TaskNotice owned by alice on b1 -> withdrawn + 1 fact.
	if err := db.Do(ctx, func(r Repos) (err error) { ok, err = WithdrawNoticeIn(ctx, r, "alice", "b1", notice.ID()); return err }); err != nil || !ok {
		t.Fatalf("first withdraw = (%v, %v), want (true, nil)", ok, err)
	}
	if n := len(db.facts) - facts; n != 1 {
		t.Fatalf("%d facts, want 1", n)
	}
	if w, isW := db.facts[facts].(ItemWithdrawnV1); !isW || w.Item != notice.ID() || w.Branch != "b1" || w.Owner != "alice" {
		t.Fatalf("fact = %+v", db.facts[facts])
	}
	if got := db.items[notice.ID()].snap.State; got != domain.StateWithdrawn {
		t.Fatalf("notice state = %s, want withdrawn", got)
	}

	// Idempotent cases: already withdrawn, already claimed, missing, wrong owner, wrong branch, non-TaskNotice.
	facts = len(db.facts)
	for _, tc := range []struct {
		name   string
		owner  string
		branch kernel.BranchID
		id     domain.ItemID
	}{
		{"already withdrawn", "alice", "b1", notice.ID()},
		{"already claimed", "alice", "b1", claimed.ID()},
		{"missing", "alice", "b1", "missing-id"},
		{"wrong owner", "bob", "b1", raced.ID()},
		{"wrong branch", "alice", "b2", raced.ID()},
		{"non-notice turn", "alice", "b1", turn.ID()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var withdrew bool
			err := db.Do(ctx, func(r Repos) (err error) {
				withdrew, err = WithdrawNoticeIn(ctx, r, kernel.OwnerID(tc.owner), tc.branch, tc.id)
				return err
			})
			if err != nil || withdrew {
				t.Errorf("WithdrawNoticeIn = (%v, %v), want (false, nil)", withdrew, err)
			}
		})
	}
	if len(db.facts) != facts {
		t.Errorf("no-op cases published %d facts", len(db.facts)-facts)
	}
	if got := db.items[turn.ID()].snap.State; got != domain.StatePending {
		t.Errorf("turn state = %s, want pending", got)
	}
	if got := db.items[raced.ID()].snap.State; got != domain.StatePending {
		t.Errorf("untouched notice state = %s, want pending", got)
	}

	// Version CAS conflict on Save (concurrent claim won) -> (false, nil), no fact.
	facts = len(db.facts)
	var withdrew bool
	err := db.Do(ctx, func(r Repos) (err error) {
		r.Items = conflictSaveRepo{r.Items}
		withdrew, err = WithdrawNoticeIn(ctx, r, "alice", "b1", raced.ID())
		return err
	})
	if err != nil || withdrew {
		t.Fatalf("CAS conflict = (%v, %v), want (false, nil)", withdrew, err)
	}
	if len(db.facts) != facts {
		t.Errorf("CAS conflict published %d facts", len(db.facts)-facts)
	}
}

type fakeGetReader struct {
	Reader
	db  *fakeDB
	err error
}

func (r fakeGetReader) ItemByID(_ context.Context, o kernel.OwnerID, id domain.ItemID) (domain.Item, error) {
	if r.err != nil {
		return domain.Item{}, r.err
	}
	row, ok := r.db.items[id]
	if !ok || !domain.OwnedBy(row.snap.Owner, o) {
		return domain.Item{}, ErrNotFound
	}
	return domain.RestoreItem(row.snap)
}

// PendingNotice performs a single-row lookup by deterministic ItemIDFor(owner, key)
// and matches only a Pending TaskNotice owned by the caller on the target branch.
func TestPendingNotice(t *testing.T) {
	t.Parallel()
	db := newFakeDB()
	pending, _ := enqueue(t, db, "b1", domain.TaskNotice, domain.Queued, "exec-pending")
	claimed, _ := enqueue(t, db, "b1", domain.TaskNotice, domain.Queued, "exec-claimed")
	withdrawn, _ := enqueue(t, db, "b1", domain.TaskNotice, domain.Queued, "exec-withdrawn")
	_, _ = enqueue(t, db, "b1", domain.Turn, domain.Queued, "turn-1")

	if err := db.Do(ctx, func(r Repos) error {
		it, ver, err := r.Items.Get(ctx, claimed.ID())
		if err != nil {
			return err
		}
		if err := it.Claim("run-1", domain.RoundBoundary); err != nil {
			return err
		}
		return r.Items.Save(ctx, it, ver)
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Do(ctx, func(r Repos) error {
		_, err := WithdrawNoticeIn(ctx, r, "alice", "b1", withdrawn.ID())
		return err
	}); err != nil {
		t.Fatal(err)
	}

	q := NewPendingNotice(fakeGetReader{db: db})
	got, ok, err := q.Do(ctx, kernel.Principal{Owner: "alice"}, "b1", "exec-pending")
	if err != nil || !ok || got.ID() != pending.ID() {
		t.Fatalf("pending notice = (%+v, %v, %v), want %s", got, ok, err, pending.ID())
	}

	for _, tc := range []struct {
		name   string
		owner  kernel.OwnerID
		branch kernel.BranchID
		key    domain.IdempotencyKey
	}{
		{"wrong owner", "bob", "b1", "exec-pending"},
		{"wrong branch", "alice", "b2", "exec-pending"},
		{"claimed", "alice", "b1", "exec-claimed"},
		{"withdrawn", "alice", "b1", "exec-withdrawn"},
		{"non-notice turn", "alice", "b1", "turn-1"},
		{"missing", "alice", "b1", "exec-missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, ok, err := q.Do(ctx, kernel.Principal{Owner: tc.owner}, tc.branch, tc.key); err != nil || ok {
				t.Fatalf("Do = (%v, %v), want (false, nil)", ok, err)
			}
		})
	}

	boom := errors.New("read failed")
	if _, ok, err := NewPendingNotice(fakeGetReader{db: db, err: boom}).Do(ctx, kernel.Principal{Owner: "alice"}, "b1", "exec-pending"); !errors.Is(err, boom) || ok {
		t.Fatalf("storage error = (%v, %v), want (false, boom)", ok, err)
	}
}
