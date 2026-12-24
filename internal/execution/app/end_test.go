package app

import (
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

func TestEndSealsAndRoutes(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	root := h.startRoot(t, "root")
	tool := h.startTool(t, "t1", root)
	h.Emit(tool, 1, payloads("out"))
	if err := h.End(ctx, tool, domain.Outcome{Status: domain.Completed}, domain.ResultRef{Inline: []byte("42")}); err != nil {
		t.Fatal(err)
	}
	want := []domain.ChunkKind{domain.ChunkGenStart, domain.ChunkData, domain.ChunkSeal}
	if got := kinds(h.chunks("t1")); !slices.Equal(got, want) {
		t.Fatalf("tool chunks = %v, want %v", got, want)
	}
	// A foreground child of a live parent waits for ToParent delivery.
	if e := h.exec(t, "t1"); e.State() != domain.StateEnded {
		t.Fatalf("tool state = %s", e.State())
	}
	h.db.view(func(st *fakeState) {
		if st.leases[kernel.ExecFenceKey("t1")].held {
			t.Error("exec-key lease not released at End")
		}
	})
	<-tool.Done()
	wantErr(t, h.ClaimDelivery(ctx, "t1", domain.ToNone), domain.ErrRouteMismatch)
	if err := h.ClaimDelivery(ctx, "t1", domain.ToParent); err != nil {
		t.Fatal(err)
	}
	wantErr(t, h.ClaimDelivery(ctx, "t1", domain.ToParent), domain.ErrAlreadyDelivered)
	st, err := h.ReadResult(ctx, "t1")
	if err != nil || st.Ended == nil || !st.Delivered || string(st.Result.Inline) != "42" {
		t.Fatalf("settlement = %+v, %v", st, err)
	}
	// A root is delivered nowhere, in the End Tx itself.
	if err := h.End(ctx, root, domain.Outcome{Status: domain.Completed}, domain.ResultRef{}); err != nil {
		t.Fatal(err)
	}
	if e := h.exec(t, "root"); e.State() != domain.StateDelivered || e.Route() != domain.ToNone {
		t.Fatalf("root = %s %s", e.State(), e.Route())
	}
	// Ending it again through its closed attempt is a no-op.
	if err := h.End(ctx, root, domain.Outcome{Status: domain.Completed}, domain.ResultRef{}); err != nil {
		t.Fatalf("second End: %v", err)
	}
}

func TestEndInterruptsLiveChildren(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	root := h.startRoot(t, "root")
	h.startTool(t, "t1", root)
	if err := h.End(ctx, root, domain.Outcome{Status: domain.Completed}, domain.ResultRef{}); err != nil {
		t.Fatal(err)
	}
	e := h.exec(t, "t1")
	if !e.IsEnded() || e.Outcome().Status != domain.Interrupted {
		t.Fatalf("child = %s %+v", e.State(), e.Outcome())
	}
	// The child ends after its parent in the same Tx (EndTree walks down),
	// so its result routes nowhere and is delivered at once: nobody would
	// claim a ToParent result of an ended parent.
	if e.State() != domain.StateDelivered {
		t.Fatalf("child state = %s", e.State())
	}
}

func TestEndRollbackResumesCut(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	a := h.startRoot(t, "root")
	h.Emit(a, 1, payloads("a"))
	h.db.fails = 1
	wantErr(t, h.End(ctx, a, domain.Outcome{Status: domain.Completed}, domain.ResultRef{}), errInjected)
	if a.Err() != nil || len(h.chunks("root")) != 1 {
		t.Fatalf("after rollback: err %v chunks %v", a.Err(), kinds(h.chunks("root")))
	}
	// The cut chunk went back to the batcher and the attempt goes on.
	h.Emit(a, 1, payloads("b"))
	h.batch.flush()
	if got := kinds(h.chunks("root")); len(got) != 3 {
		t.Fatalf("chunks after resume = %v", got)
	}
	if err := h.End(ctx, a, domain.Outcome{Status: domain.Completed}, domain.ResultRef{}); err != nil {
		t.Fatal(err)
	}
}

func TestSetDeliveryHandsOverTheExecKey(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	root := h.startRoot(t, "root")
	tool := h.startTool(t, "t1", root)
	h.Emit(tool, 1, payloads("before"))
	wantErr(t, h.SetDelivery(ctx, SetDeliveryCmd{ID: "t1", D: domain.Background, Item: "w-await"}), ErrHandoverRequired)
	err := h.SetDelivery(ctx, SetDeliveryCmd{ID: "t1", D: domain.Background, Item: "w-await", Attempt: tool, Handle: []byte("h")})
	if err != nil {
		t.Fatal(err)
	}
	<-tool.Done()
	if got := kinds(h.chunks("t1")); len(got) != 2 {
		t.Fatalf("handover must write the rest under the old lease: %v", got)
	}
	e := h.exec(t, "t1")
	if e.Delivery() != domain.Background || e.Work() != "w-await" {
		t.Fatalf("exec = %s %s", e.Delivery(), e.Work())
	}
	// The continuation claims the same key and gets the next gen.
	next, err := h.OpenAttempt(ctx, "t1", h.claim(t, kernel.ExecFenceKey("t1")), 0, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if next.Lease().Gen != tool.Lease().Gen+1 || next.Head().Round != tool.Head().Round+1 {
		t.Fatalf("continuation gen %d round %d", next.Lease().Gen, next.Head().Round)
	}
	wantErr(t, h.SetDelivery(ctx, SetDeliveryCmd{ID: "t1", D: domain.Foreground}), domain.ErrDeliveryIrreversible)
	st, _ := h.ReadResult(ctx, "t1")
	if string(st.Handle) != "h" || st.Ended != nil {
		t.Fatalf("settlement = %+v", st)
	}
}

func TestEndInChildThenParentInOneUnit(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	root := h.startRoot(t, "root")
	tool := h.startTool(t, "t1", root)
	err := h.db.Do(ctx, func(u Unit) error {
		for _, a := range []*Attempt{tool, root} {
			if err := h.EndIn(ctx, u, a, domain.Outcome{Status: domain.Completed}, domain.ResultRef{}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []kernel.ExecID{"t1", "root"} {
		seals := 0
		for _, c := range h.chunks(id) {
			if c.Kind == domain.ChunkSeal {
				seals++
			}
		}
		if seals != 1 {
			t.Errorf("%s seals = %d, want 1", id, seals)
		}
	}
	// The child kept the outcome it ended with, not the parent's interrupt.
	if e := h.exec(t, "t1"); e.Outcome().Status != domain.Completed {
		t.Fatalf("child outcome = %+v", e.Outcome())
	}
	<-tool.Done()
	<-root.Done()
}
