package app

import (
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// A deleted branch's root and its background children are cancelled with
// reason Deleted; a foreground child ends with its parent (EndTree), so
// the delete leaves it to that end. An ended child, another owner's root
// and an absent root are left as they are (code:execution#81).
func TestCancelDeletedIn(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	root := h.startRoot(t, "root")
	h.startTool(t, "fg", root)
	h.startTool(t, "bg", root)
	done := h.startTool(t, "done", root)
	if err := h.End(ctx, done, domain.Outcome{Status: domain.Completed}, domain.ResultRef{}); err != nil {
		t.Fatal(err)
	}
	h.db.view(func(st *fakeState) {
		r := st.execs["bg"]
		r.snap.Delivery, r.snap.Work = domain.Background, "w-bg"
		st.execs["bg"] = r
	})
	var got []kernel.ExecID
	err := h.db.Do(ctx, func(u Unit) (err error) {
		got, err = h.CancelDeletedIn(ctx, u, "o2", []kernel.ExecID{"root"})
		return err
	})
	if err != nil || len(got) != 0 || h.exec(t, "root").State() != domain.StateLive {
		t.Fatalf("another owner cancelled %v, %v", got, err)
	}
	err = h.db.Do(ctx, func(u Unit) (err error) {
		got, err = h.CancelDeletedIn(ctx, u, "o1", []kernel.ExecID{"root", "absent", "root"})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	if want := []kernel.ExecID{"bg", "root"}; !slices.Equal(got, want) {
		t.Errorf("cancelled %v, want %v", got, want)
	}
	if h.exec(t, "fg").State() != domain.StateLive {
		t.Error("the delete wrote a foreground child")
	}
	for _, id := range []kernel.ExecID{"root", "bg"} {
		if e := h.exec(t, id); e.State() != domain.StateStopping || e.CancelReason() != domain.Deleted {
			t.Errorf("%s: %s %s", id, e.State(), e.CancelReason())
		}
	}
	if e := h.exec(t, "done"); e.State() == domain.StateStopping {
		t.Error("an ended child was cancelled")
	}
	h.db.view(func(st *fakeState) {
		if !slices.Contains(st.voided, "w-bg") || !slices.Contains(st.voided, "w-root") {
			t.Errorf("work voided %v", st.voided)
		}
	})
	err = h.db.Do(ctx, func(u Unit) (err error) {
		got, err = h.CancelDeletedIn(ctx, u, "o1", []kernel.ExecID{"root"})
		return err
	})
	if err != nil || len(got) != 0 {
		t.Errorf("again: %v, %v", got, err)
	}
}
