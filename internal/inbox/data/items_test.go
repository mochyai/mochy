package data_test

import (
	"context"
	"reflect"
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/inbox/app"
	"github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/store"
)

func testEnqueueDedupe(t *testing.T, h *harness) {
	first, inserted := h.enqueue(turn("o1", "b1", "k1"))
	if !inserted || first.Seq() <= 0 {
		t.Fatalf("first enqueue: inserted=%v seq=%d", inserted, first.Seq())
	}
	again, inserted := h.enqueue(turn("o1", "b1", "k1"))
	if inserted || !reflect.DeepEqual(again.Snapshot(), first.Snapshot()) {
		t.Fatalf("retry: inserted=%v item=%+v, want the stored %+v", inserted, again.Snapshot(), first.Snapshot())
	}
	second, _ := h.enqueue(turn("o1", "b1", "k2"))
	other, inserted := h.enqueue(turn("o2", "b1", "k1"))
	if !inserted || second.Seq() <= first.Seq() || other.ID() == first.ID() {
		t.Fatalf("second seq %d after %d; other owner inserted=%v", second.Seq(), first.Seq(), inserted)
	}
	var got domain.Item
	must(t, "get", h.tx(func(r app.Repos) error {
		var err error
		got, _, err = r.Items.Get(context.Background(), first.ID())
		return err
	}))
	if !reflect.DeepEqual(got.Snapshot(), first.Snapshot()) {
		t.Fatalf("Get = %+v, want %+v", got.Snapshot(), first.Snapshot())
	}
	wantErr(t, "get missing", h.tx(func(r app.Repos) error {
		_, _, err := r.Items.Get(context.Background(), "it_missing")
		return err
	}), app.ErrNotFound)
	fs := h.facts()
	if !slices.Equal(types(fs), []string{app.TypeItemQueued, app.TypeItemQueued, app.TypeItemQueued}) {
		t.Fatalf("facts = %v, want three ItemQueued", types(fs))
	}
	if f := fs[0].(app.ItemQueuedV1); f.Item != first.ID() || f.Seq != first.Seq() || f.Mode != domain.Queued {
		t.Fatalf("ItemQueued = %+v", f)
	}
}

// A key retried with another request hash is not a second item and does not
// rewrite the first: the stored item comes back unchanged, hash included, and
// telling the two requests apart is the caller's (Item.SameRequest). The same
// key of another owner is another item. Once the first copy is claimed, the
// retry still finds it and queues nothing new.
func testEnqueueKeepsFirstRequest(t *testing.T, h *harness) {
	first := turn("o1", "b1", "k1")
	first.RequestHash = []byte("hash-1")
	first.SentHash = []byte("sent-1")
	stored, inserted := h.enqueue(first)
	if !inserted {
		t.Fatal("first copy not inserted")
	}
	h.facts()
	other := first
	other.RequestHash = []byte("hash-2")
	other.SentHash = []byte("sent-2")
	other.Content = domain.Content{Text: "another body"}
	again, inserted := h.enqueue(other)
	if inserted || !reflect.DeepEqual(again.Snapshot(), stored.Snapshot()) {
		t.Fatalf("retry with another hash: inserted=%v item=%+v, want the stored %+v", inserted, again.Snapshot(), stored.Snapshot())
	}
	if again.SameRequest(other.RequestHash, other.SentHash) || !again.SameRequest(first.RequestHash) || !again.SameRequest([]byte("other-blob"), first.SentHash) {
		t.Fatalf("the stored item must still carry %q / %q, got %q / %q", first.RequestHash, first.SentHash, again.RequestHash(), again.SentHash())
	}
	foreign := first
	foreign.Owner = "o2"
	if got, inserted := h.enqueue(foreign); !inserted || got.ID() == stored.ID() {
		t.Fatalf("the same key of another owner: inserted=%v id=%s, want a new item", inserted, got.ID())
	}
	h.facts()
	must(t, "claim", h.tx(func(r app.Repos) error {
		_, err := app.ClaimIn(context.Background(), r, "b1", "run-1", domain.Admission)
		return err
	}))
	h.facts()
	late, inserted := h.enqueue(first)
	if inserted || late.State() != domain.StateClaimed || late.ID() != stored.ID() {
		t.Fatalf("retry after the claim: inserted=%v state=%s id=%s, want the claimed %s", inserted, late.State(), late.ID(), stored.ID())
	}
	if fs := h.facts(); len(fs) != 0 {
		t.Fatalf("the retries published %v", types(fs))
	}
	if q, err := h.st.Queue(context.Background(), "o1", "b1"); err != nil || len(q) != 0 {
		t.Fatalf("queue after the retries = %v, %v; want empty", q, err)
	}
}

func testClaimAndWithdraw(t *testing.T, h *harness) {
	ctx := context.Background()
	queued, _ := h.enqueue(turn("o1", "b1", "k1"))
	now, _ := h.enqueue(turn("o1", "b1", "k2"))
	n, _ := h.enqueue(taskNotice("o1", "b1", "exec-1"))
	must(t, "promote", h.tx(func(r app.Repos) error { return app.PromoteIn(ctx, r, now.ID()) }))
	var claimed []domain.Item
	must(t, "claim", h.tx(func(r app.Repos) error {
		var err error
		claimed, err = app.ClaimIn(ctx, r, "b1", "run-1", domain.RoundBoundary)
		return err
	}))
	ids := []domain.ItemID{}
	for _, it := range claimed {
		ids = append(ids, it.ID())
	}
	if !slices.Equal(ids, []domain.ItemID{now.ID(), n.ID()}) {
		t.Fatalf("claimed %v, want send-now turn then notice", ids)
	}
	queue, err := h.st.Queue(ctx, "o1", "b1")
	must(t, "queue", err)
	if len(queue) != 1 || queue[0].ID() != queued.ID() {
		t.Fatalf("queue after claim = %v", queue)
	}
	got, err := h.st.ItemByID(ctx, "o1", queued.ID())
	must(t, "get own item", err)
	if got.ID() != queued.ID() || got.Key() != queued.Key() {
		t.Fatalf("ItemByID = %+v, want %s", got, queued.ID())
	}
	wantErr(t, "get foreign item", func() error { _, err := h.st.ItemByID(ctx, "o2", queued.ID()); return err }(), app.ErrNotFound)
	wantErr(t, "get missing item", func() error { _, err := h.st.ItemByID(ctx, "o1", "missing-id"); return err }(), app.ErrNotFound)
	withdraw := app.NewWithdrawItem(h.atomic())
	wantErr(t, "foreign withdraw", withdraw.Do(ctx, principal("o2"), queued.ID()), app.ErrNotFound)
	must(t, "withdraw", withdraw.Do(ctx, principal("o1"), queued.ID()))
	must(t, "withdraw again", withdraw.Do(ctx, principal("o1"), queued.ID()))
	wantErr(t, "withdraw claimed", withdraw.Do(ctx, principal("o1"), now.ID()), domain.ErrItemClaimed)
	if queue, _ := h.st.Queue(ctx, "o1", "b1"); len(queue) != 0 {
		t.Fatalf("queue after withdraw = %v", queue)
	}
	fs := h.facts()
	want := []string{app.TypeItemQueued, app.TypeItemQueued, app.TypeItemQueued, app.TypeItemsClaimed, app.TypeItemWithdrawn}
	if !slices.Equal(types(fs), want) {
		t.Fatalf("facts = %v, want %v", types(fs), want)
	}
	if f := fs[3].(app.ItemsClaimedV1); f.Run != "run-1" || !slices.Equal(f.Items, ids) {
		t.Fatalf("ItemsClaimed = %+v", f)
	}
}

func testItemVersionConflict(t *testing.T, h *harness) {
	ctx := context.Background()
	it, _ := h.enqueue(turn("o1", "b1", "k1"))
	wantErr(t, "stale save", h.tx(func(r app.Repos) error {
		_, ver, err := r.Items.Get(ctx, it.ID())
		if err != nil {
			return err
		}
		return r.Items.Save(ctx, it, ver+1)
	}), store.ErrVersionConflict)
	// A command whose every Save loses the CAS runs in two Tx, then fails.
	d, calls := h.atomic(), 0
	bind := d.Bind
	d.Bind = func(tx store.Tx, f app.FactSink) app.Repos {
		calls++
		r := bind(tx, f)
		r.Items = staleItems{r.Items}
		return r
	}
	err := app.NewWithdrawItem(d).Do(ctx, principal(string(it.Owner())), it.ID())
	wantErr(t, "withdraw", err, store.ErrVersionConflict)
	if calls != 2 {
		t.Fatalf("withdraw ran %d Tx on a conflict, want 2", calls)
	}
}

// staleItems saves with a version one ahead, as a writer that lost a race.
type staleItems struct{ app.ItemRepo }

func (s staleItems) Save(ctx context.Context, it domain.Item, ver int64) error {
	return s.ItemRepo.Save(ctx, it, ver+1)
}
