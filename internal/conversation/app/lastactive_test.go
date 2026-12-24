package app

import (
	"context"
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
)

// TestLastActiveBranchIn: a tree resolves to its newest live branch; a
// missing tree is ErrTreeNotFound and another owner's ErrForbidden (old
// ResolveThread).
func TestLastActiveBranchIn(t *testing.T) {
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
	resolve := func(owner kernel.OwnerID, tree kernel.TreeID) (b kernel.BranchID, err error) {
		err = f.Do(context.Background(), func(r Repos) (err error) {
			b, err = LastActiveBranchIn(context.Background(), r, owner, tree)
			return err
		})
		return b, err
	}
	if b, err := resolve("o", "t"); err != nil || b != "a" {
		t.Fatalf("fork without nodes of its own: %q, %v; want a", b, err)
	}
	lb := acquire(t, f, "b")
	if _, err := appendAs(f, "b", 1, &lb, user("m1", "q")); err != nil {
		t.Fatal(err)
	}
	if b, err := resolve("o", "t"); err != nil || b != "b" {
		t.Fatalf("b written last: %q, %v; want b", b, err)
	}
	for _, c := range []struct {
		name  string
		owner kernel.OwnerID
		tree  kernel.TreeID
		want  error
	}{{"missing tree", "o", "zz", domain.ErrTreeNotFound}, {"other owner", "x", "t", domain.ErrForbidden}} {
		if _, err := resolve(c.owner, c.tree); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
	}
}
