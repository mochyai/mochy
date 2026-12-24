package app

import (
	"context"
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/msg/wire"
)

// TestReadRefusesNextVersion: after a rollback, a branch holding an entry
// the next release wrote fails to read with ErrUnknownEntryVersion; the
// history page and the tail never skip it.
//
// 钉待定行为：code:conversation#62 — one unreadable entry fails the whole read
// today; the checklist marks that as undecided.
func TestReadRefusesNextVersion(t *testing.T) {
	t.Parallel()
	f := newFake()
	openRoot(t, f, "t", "b")
	l := acquire(t, f, "b")
	if _, err := appendAs(f, "b", 1, &l, user("n1", "1"), user("n2", "2")); err != nil {
		t.Fatal(err)
	}
	x := f.st.branches["b"]
	x.log[len(x.log)-1].Type.Version = 99 // newer than any version this build reads
	ctx := context.Background()
	if _, _, err := NewReadHistory(f.read().Branches()).Do(ctx, "o", "b", wire.NodeRef{}, 10); !errors.Is(err, wire.ErrUnknownEntryVersion) {
		t.Errorf("ReadHistory err = %v, want ErrUnknownEntryVersion", err)
	}
	if _, err := TailOf(ctx, f.read(), "b"); !errors.Is(err, wire.ErrUnknownEntryVersion) {
		t.Errorf("TailOf err = %v, want ErrUnknownEntryVersion", err)
	}
}
