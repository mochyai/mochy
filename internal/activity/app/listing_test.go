package app

import (
	"context"
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/store"
)

// A Listing folds what several writers added in one Tx once per tree, in
// the order they added it, at Flush (D-r3-14); a Tx that added nothing
// binds no activity repository, and a second Flush folds nothing again.
func TestListingFlushesOnce(t *testing.T) {
	t.Parallel()
	s := newFakeStore()
	binds := 0
	bind := Binder(func(tx store.Tx) Repos { binds++; return s.Bind(tx) })
	err := s.InTx(context.Background(), func(ctx context.Context, tx store.Tx) error {
		l := bind.Begin(tx)
		if l.Tx() != tx {
			t.Error("Listing of another Tx")
		}
		l.Add(listed("o", "t", "b")...)
		l.Add(domain.TitleSet{Branch: "b", Title: "T"})
		if err := l.Flush(ctx); err != nil {
			return err
		}
		return l.Flush(ctx)
	})
	if err != nil {
		t.Fatal(err)
	}
	if binds != 1 || s.version("o", "t") != 1 || !slices.Equal(s.hints, []hint{{"o", "t"}}) || s.entries["b"].Title != "T" {
		t.Fatalf("binds %d, version %d, hints %v, title %q", binds, s.version("o", "t"), s.hints, s.entries["b"].Title)
	}
	err = s.InTx(context.Background(), func(ctx context.Context, tx store.Tx) error { return bind.Begin(tx).Flush(ctx) })
	if err != nil || binds != 1 {
		t.Fatalf("empty Tx: %v, binds %d", err, binds)
	}
}
