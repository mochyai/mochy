package app

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

// tree a -> b (user) -> d (delegate of b).
func deleteFixture(t *testing.T) (*fake, kernel.LeaseRef) {
	f := newFake()
	openRoot(t, f, "t", "a")
	la := acquire(t, f, "a")
	if _, err := appendAs(f, "a", 1, &la, user("n1", "q")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := fork(f, ForkInput{Owner: "o", Parent: "a", At: "n1", Kind: wire.BranchUser, Child: "b"}); err != nil {
		t.Fatal(err)
	}
	lb := acquire(t, f, "b")
	if _, err := appendAs(f, "b", 1, &lb, user("m1", "q")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := fork(f, ForkInput{Owner: "o", Parent: "b", At: "m1", Kind: wire.BranchDelegate, Child: "d"}); err != nil {
		t.Fatal(err)
	}
	return f, lb
}

// deleteIn runs LockDeleteIn and DeleteBranchIn in one fake Tx.
func deleteIn(f *fake, run running, owner kernel.OwnerID, b kernel.BranchID) (Deletion, error) {
	var d Deletion
	err := f.Do(context.Background(), func(r Repos) error {
		s, err := LockDeleteIn(context.Background(), r, owner, b)
		if err != nil {
			return err
		}
		d, err = DeleteBranchIn(context.Background(), r, s, run, t0)
		return err
	})
	return d, err
}

// Deleting b, forked at a's tail while a runs, tombstones b and its
// delegate d and keeps every row, log and meta (commits-2#50); the holder's
// next append is ErrBranchDeleted. Errors are the old ones.
func TestDeleteBranchIn(t *testing.T) {
	t.Parallel()
	f, lb := deleteFixture(t)
	before := len(f.st.branches["b"].log)
	if _, err := deleteIn(f, nil, "x", "b"); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("other owner: %v, want ErrForbidden", err)
	}
	if _, err := deleteIn(f, nil, "o", "zz"); !errors.Is(err, domain.ErrBranchNotFound) {
		t.Errorf("unknown: %v, want ErrBranchNotFound", err)
	}
	f.forkRaces = 1
	if _, err := deleteIn(f, running{"a": true}, "o", "b"); !errors.Is(err, ErrForkRace) {
		t.Fatalf("racing fork: %v", err)
	}
	if f.st.branches["b"].deleted || f.st.metas["b"].Deleted {
		t.Fatal("a failed delete left changes")
	}
	d, err := deleteIn(f, running{"a": true}, "o", "b")
	if err != nil {
		t.Fatal(err)
	}
	if want := []kernel.BranchID{"b", "d"}; d.TreeDeleted || !slices.Equal(d.Branches, want) {
		t.Fatalf("deletion %+v, want %v", d, want)
	}
	for _, x := range []kernel.BranchID{"b", "d"} {
		if br, ok := f.st.branches[x]; !ok || !br.deleted {
			t.Errorf("%s: kept %v, deleted %v", x, ok, br.deleted)
		}
	}
	if !f.st.metas["b"].Deleted || len(f.st.branches["b"].log) != before {
		t.Error("b's meta not deleted or its log changed")
	}
	if f.st.branches["a"].deleted {
		t.Error("the running parent went with b")
	}
	if _, err := appendAs(f, "b", 2, &lb, user("m2", "late")); !errors.Is(err, domain.ErrBranchDeleted) {
		t.Errorf("holder append after delete: %v", err)
	}
	fs := f.facts()
	got := []kernel.BranchID{fs[len(fs)-2].(wire.BranchDeleted).Branch, fs[len(fs)-1].(wire.BranchDeleted).Branch}
	if !slices.Equal(got, []kernel.BranchID{"b", "d"}) {
		t.Errorf("facts %v", got)
	}
	if _, err := deleteIn(f, nil, "o", "b"); !errors.Is(err, domain.ErrBranchNotFound) {
		t.Errorf("repeat: %v, want ErrBranchNotFound", err)
	}
}

// A deleted branch rejects appends, forks and meta changes.
func TestDeletedRejectsWrites(t *testing.T) {
	t.Parallel()
	f := newFake()
	openRoot(t, f, "t", "a")
	la := acquire(t, f, "a")
	if _, err := appendAs(f, "a", 1, &la, user("n1", "q")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := fork(f, ForkInput{Owner: "o", Parent: "a", At: "n1", Kind: wire.BranchUser, Child: "b"}); err != nil {
		t.Fatal(err)
	}
	lb := acquire(t, f, "b")
	if _, err := appendAs(f, "b", 1, &lb, user("m1", "q")); err != nil {
		t.Fatal(err)
	}
	// The tree stays: b has a node of its own.
	if _, err := deleteIn(f, nil, "o", "a"); err != nil {
		t.Fatal(err)
	}
	if !f.st.branches["a"].deleted {
		t.Fatal("a not tombstoned")
	}
	ctx := context.Background()
	if _, err := appendAs(f, "a", 2, &la, user("n2", "x")); !errors.Is(err, domain.ErrBranchDeleted) {
		t.Errorf("append: %v", err)
	}
	if _, _, err := fork(f, ForkInput{Owner: "o", Parent: "a", At: "n1", Kind: wire.BranchUser, Child: "c"}); !errors.Is(err, domain.ErrBranchDeleted) {
		t.Errorf("fork: %v", err)
	}
	if err := NewSetTitle(f.deps(logicalclock.New(t0))).Do(ctx, "o", "a", domain.Title{Text: "x", Source: wire.TitleUser}); !errors.Is(err, domain.ErrBranchDeleted) {
		t.Errorf("title: %v", err)
	}
	if err := NewSetPinned(f.deps(logicalclock.New(t0))).Do(ctx, "o", "a", true); !errors.Is(err, domain.ErrBranchDeleted) {
		t.Errorf("pin: %v", err)
	}
	if _, _, err := NewReadHistory(f.read().Branches()).Do(ctx, "o", "a", wire.NodeRef{}, 10); !errors.Is(err, domain.ErrBranchDeleted) {
		t.Errorf("history: %v", err)
	}
}

// Deleting the last user branch while a delegate child still runs lists the
// delegate in TreeDeleted.
func TestDeleteTreeListsDelegates(t *testing.T) {
	t.Parallel()
	f := newFake()
	openRoot(t, f, "t", "a")
	la := acquire(t, f, "a")
	if _, err := appendAs(f, "a", 1, &la, user("n1", "q")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := fork(f, ForkInput{Owner: "o", Parent: "a", At: "n1", Kind: wire.BranchDelegate, Child: "d"}); err != nil {
		t.Fatal(err)
	}
	acquire(t, f, "d")
	if _, err := deleteIn(f, nil, "o", "a"); err != nil {
		t.Fatal(err)
	}
	fs := f.facts()
	td, ok := fs[len(fs)-1].(wire.TreeDeleted)
	if !ok {
		t.Fatalf("last fact = %T, want TreeDeleted", fs[len(fs)-1])
	}
	if want := []kernel.BranchID{"a", "d"}; !slices.Equal(td.Branches, want) {
		t.Errorf("Branches = %v, want %v", td.Branches, want)
	}
}
