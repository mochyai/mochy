package app

import (
	"context"
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

func TestSetTitleAndPin(t *testing.T) {
	t.Parallel()
	f := newFake()
	openRoot(t, f, "t", "a")
	ctx := context.Background()
	title := NewSetTitle(f.deps(logicalclock.New(t0)))
	pin := NewSetPinned(f.deps(logicalclock.New(t0)))

	f.metaConflicts = 2
	if err := title.Do(ctx, "o", "a", domain.Title{Text: "mine", Source: wire.TitleUser}); err != nil {
		t.Fatalf("title after two conflicts: %v", err)
	}
	if err := title.Do(ctx, "o", "a", domain.Title{Text: "gen", Source: wire.TitleAuto}); err != nil {
		t.Fatal(err)
	}
	if m := f.st.metas["a"]; m.Title.Text != "mine" || m.Version != 1 {
		t.Errorf("meta = %+v, auto must not replace user", m)
	}
	f.metaConflicts = retries
	if err := pin.Do(ctx, "o", "a", true); !errors.Is(err, domain.ErrMetaVersionConflict) {
		t.Errorf("pin with conflicts exhausted: %v", err)
	}
	if err := pin.Do(ctx, "o", "a", true); err != nil {
		t.Fatal(err)
	}
	if err := pin.Do(ctx, "o", "a", true); err != nil {
		t.Fatal(err)
	}
	if err := pin.Do(ctx, "x", "a", false); !errors.Is(err, domain.ErrTreeNotFound) {
		t.Errorf("other owner: %v", err)
	}
	var titles, pins int
	for _, fact := range f.facts() {
		switch fact.(type) {
		case wire.TitleSet:
			titles++
		case wire.PinSet:
			pins++
		}
	}
	if titles != 1 || pins != 1 || !f.st.metas["a"].Pinned {
		t.Errorf("titles %d pins %d meta %+v", titles, pins, f.st.metas["a"])
	}
}
