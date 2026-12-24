package app

import (
	"errors"
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// WakeIn wakes the item that drives an execution at the service clock's
// now; an execution without an item, or whose item ended, wakes nothing,
// and any other failure fails the Tx that wakes it.
func TestWakeIn(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	for _, c := range []struct {
		name    string
		exec    kernel.ExecID
		wakeErr error
		want    error
		woken   []workdomain.ItemID
	}{
		{"item", "root", nil, nil, []workdomain.ItemID{"w-root"}},
		{"no item", "fg", nil, nil, nil},
		{"ended item", "root", workdomain.ErrTerminal, nil, nil},
		{"failure", "root", boom, boom, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.startTool(t, "fg", h.startRoot(t, "root"))
			h.db.view(func(st *fakeState) { st.wakeErr = c.wakeErr })
			err := h.db.Do(ctx, func(u Unit) error { return h.WakeIn(ctx, u, c.exec) })
			if !errors.Is(err, c.want) {
				t.Fatalf("WakeIn = %v, want %v", err, c.want)
			}
			h.db.view(func(st *fakeState) {
				if !slices.Equal(st.woken, c.woken) {
					t.Errorf("woken %v, want %v", st.woken, c.woken)
				}
				for _, at := range st.wokenAt {
					if !at.Equal(t0) {
						t.Errorf("woken at %v, want the service clock's %v", at, t0)
					}
				}
			})
		})
	}
	t.Run("unknown execution", func(t *testing.T) {
		h := newHarness(t)
		if err := h.db.Do(ctx, func(u Unit) error { return h.WakeIn(ctx, u, "nope") }); err == nil {
			t.Fatal("WakeIn of an unknown execution = nil")
		}
	})
}
