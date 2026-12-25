package data_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/inbox/app"
	"github.com/mochyai/mochy/internal/inbox/domain"
)

// Port of TestInboxCapacityAndBoundedClaim: the 33rd turn on a branch is
// ErrInboxFull (a retry of a stored key is not), a notice is never
// refused, and one claim takes 8 of 10 pending items.
func testCapacityAndBoundedClaim(t *testing.T, h *harness) {
	ctx := context.Background()
	for i := range domain.MaxPending {
		h.enqueue(turn("o1", "b1", fmt.Sprintf("k%02d", i)))
	}
	err := h.tx(func(r app.Repos) error {
		_, _, err := app.EnqueueIn(ctx, r, h.clock.now, turn("o1", "b1", "overflow"))
		return err
	})
	if !errors.Is(err, domain.ErrInboxFull) {
		t.Fatalf("33rd turn = %v, want ErrInboxFull", err)
	}
	if _, inserted := h.enqueue(turn("o1", "b1", "k00")); inserted {
		t.Fatal("a retry of a stored key inserted")
	}
	h.enqueue(taskNotice("o1", "b1", "x1"))
	h.enqueue(turn("o1", "b2", "other"))

	for i := range 10 {
		h.enqueue(turn("o1", "b3", fmt.Sprintf("c%d", i)))
	}
	var claimed []domain.Item
	must(t, "claim", h.tx(func(r app.Repos) error {
		var err error
		claimed, err = app.ClaimIn(ctx, r, "b3", "run-1", domain.Admission)
		return err
	}))
	if len(claimed) != domain.ClaimBatch {
		t.Fatalf("claimed %d of 10, want %d", len(claimed), domain.ClaimBatch)
	}
}

// A listing returns the pending turns and the 20 latest settled ones; the
// first by its key is still found; notices never appear (row 34).
func testListTurns(t *testing.T, h *harness) {
	ctx := context.Background()
	keys := make([]string, 25)
	for i := range keys {
		keys[i] = fmt.Sprintf("s%02d", i)
		h.enqueue(turn("o1", "b1", keys[i]))
	}
	must(t, "claim", h.tx(func(r app.Repos) error {
		for range 4 {
			if _, err := app.ClaimIn(ctx, r, "b1", "run-1", domain.Admission); err != nil {
				return err
			}
		}
		return nil
	}))
	pending, _ := h.enqueue(turn("o1", "b1", "p1"))
	h.enqueue(taskNotice("o1", "b1", "x1"))
	list := app.NewListTurns(h.st)
	got, err := list.Do(ctx, principal("o1"), "b1", "")
	must(t, "list", err)
	if len(got) != 21 || got[0].ID() != pending.ID() || got[1].Key() != "s24" || got[20].Key() != "s05" {
		t.Fatalf("listing = %d items, first %s, want pending p1 then s24..s05", len(got), got[0].Key())
	}
	for _, it := range got {
		if it.Kind() != domain.Turn {
			t.Fatalf("listing holds a %s", it.Kind())
		}
	}
	one, err := list.Do(ctx, principal("o1"), "b1", "s00")
	must(t, "by key", err)
	if len(one) != 1 || one[0].Key() != "s00" || one[0].State() != domain.StateClaimed {
		t.Fatalf("by key = %v", one)
	}
	if n, err := list.Do(ctx, principal("o1"), "b1", "x1"); err != nil || len(n) != 0 {
		t.Fatalf("a notice's key lists %d, %v", len(n), err)
	}
	if other, err := list.Do(ctx, principal("o2"), "b1", ""); err != nil || len(other) != 0 {
		t.Fatalf("someone else's listing = %d, %v", len(other), err)
	}
	at, err := h.st.Item(ctx, "o1", "b1", pending.Seq())
	if err != nil || at.ID() != pending.ID() {
		t.Fatalf("Item = %s, %v", at.ID(), err)
	}
	_, err = h.st.Item(ctx, "o2", "b1", pending.Seq())
	wantErr(t, "Item foreign", err, app.ErrNotFound)
}

// Port of TestSetQueuedDeliveryRoute (store half) and
// TestInboxRunConfigSnapshot (column half).
func testSetDelivery(t *testing.T, h *harness) {
	ctx := context.Background()
	in := turn("o1", "b1", "k1")
	in.Mode, in.Config = domain.NextCall, []byte(`{"model":"m1"}`)
	it, _ := h.enqueue(in)
	set := app.NewSetDelivery(h.atomic())
	got, err := set.Do(ctx, principal("o1"), it.ID(), domain.DeliverRunEnd)
	must(t, "run_end", err)
	if got.Delivery() != domain.DeliverRunEnd {
		t.Fatalf("delivery = %s", got.Delivery())
	}
	_, err = set.Do(ctx, principal("o2"), it.ID(), domain.DeliverNow)
	wantErr(t, "foreign", err, app.ErrNotFound)
	must(t, "claim", h.tx(func(r app.Repos) error {
		claimed, err := app.ClaimIn(ctx, r, "b1", "run-1", domain.RoundBoundary)
		if len(claimed) != 0 {
			t.Errorf("a run_end turn was claimed at a round boundary")
		}
		return err
	}))
	_, err = set.Do(ctx, principal("o1"), it.ID(), domain.DeliverNow)
	must(t, "now", err)
	var claimed []domain.Item
	must(t, "claim", h.tx(func(r app.Repos) error {
		claimed, err = app.ClaimIn(ctx, r, "b1", "run-1", domain.RoundBoundary)
		return err
	}))
	if !slices.EqualFunc(claimed, []domain.Item{it}, func(a, b domain.Item) bool { return a.ID() == b.ID() }) ||
		string(claimed[0].Config()) != `{"model":"m1"}` {
		t.Fatalf("claimed %v, want %s with its config", claimed, it.ID())
	}
	_, err = set.Do(ctx, principal("o1"), it.ID(), domain.DeliverRunEnd)
	wantErr(t, "delivered", err, domain.ErrNotPending)
}
