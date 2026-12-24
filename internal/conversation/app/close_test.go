package app

import (
	"context"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
)

// CloseRunAt writes from the WriteView its caller read in the same Tx and
// reads the row no second time.
func TestCloseRunAtReadsNoView(t *testing.T) {
	t.Parallel()
	f := newFake()
	openRoot(t, f, "t", "a")
	l := acquire(t, f, "a")
	head, err := appendAs(f, "a", 1, &l, user("n1", "hi"))
	if err != nil {
		t.Fatal(err)
	}
	var got kernel.Seq
	err = f.Do(context.Background(), func(r Repos) error {
		v, err := r.Branches().WriteView(context.Background(), "a")
		if err != nil {
			return err
		}
		f.views = 0
		fail := &wire.Failure{Run: "r", OnNode: "n1", Kind: "internal"}
		_, got, err = CloseRunAt(context.Background(), r, v, "r", l, wire.ToolInterrupted, fail, "end-r")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if got != head+1 {
		t.Fatalf("head %d, want %d", got, head+1)
	}
	if f.views != 0 {
		t.Fatalf("CloseRunAt read the WriteView %d times, want 0", f.views)
	}
}
