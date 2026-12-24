package sql

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
)

func TestRouteState(t *testing.T) {
	t.Parallel()
	runMatrix(t, []repoCase{
		{"ChannelHealth", channelHealth},
		{"ChannelHealthLateWrites", channelHealthLateWrites},
		{"SaveRoute", saveRoute},
		{"SaveRouteFenced", saveRouteFenced},
		{"ForgetBranches", forgetBranches},
	})
}

// failing is the owner's channel failures as the route inputs read them.
func failing(t *testing.T, db store.DB, o kernel.OwnerID) map[string]time.Time {
	t.Helper()
	m := newModel(t, domain.OwnerScope(o), "m")
	bindSaved(t, db, m)
	in, err := NewRoutes(db).Load(t.Context(), o, m.ID(), "")
	if err != nil {
		t.Fatal(err)
	}
	return in.Failures
}

// Old TestChannelHealth: a channel whose retries were spent is recorded for
// its owner; a renewed failure is one row with the later time, serving
// clears it, and another owner's channel is apart.
func channelHealth(t *testing.T, db store.DB) {
	r := NewRoutes(db)
	ctx := t.Context()
	u, other := owner(), owner()
	if got := failing(t, db, u); len(got) != 0 {
		t.Fatalf("fresh: %v", got)
	}
	for _, at := range []int64{1000, 2000} { // a renewed failure is one row
		if err := r.MarkFailed(ctx, u, "a|up", time.UnixMilli(at)); err != nil {
			t.Fatal(err)
		}
	}
	if got := failing(t, db, u); len(got) != 1 || !got["a|up"].Equal(time.UnixMilli(2000)) {
		t.Fatalf("after a failure: %v", got)
	}
	if got := failing(t, db, other); len(got) != 0 {
		t.Fatalf("another owner: %v", got)
	}
	if err := r.MarkServed(ctx, u, "a|up", time.UnixMilli(3000)); err != nil {
		t.Fatal(err)
	}
	if got := failing(t, db, u); len(got) != 0 {
		t.Fatalf("after serving: %v", got)
	}
}

// Health writes from different runs land in any order. A failure written
// late with an earlier time keeps the later one, so the SuspectWindow does
// not shrink; a success written late clears only a failure at or before
// it.
func channelHealthLateWrites(t *testing.T, db store.DB) {
	r := NewRoutes(db)
	ctx := t.Context()
	u := owner()
	later := time.UnixMilli(10 * 60 * 1000)
	earlier := later.Add(-5 * time.Minute)
	for _, at := range []time.Time{later, earlier} {
		if err := r.MarkFailed(ctx, u, "a|up", at); err != nil {
			t.Fatal(err)
		}
	}
	if got := failing(t, db, u); !got["a|up"].Equal(later) {
		t.Fatalf("after a late earlier failure: %v, want %v (the window would end 5 minutes early)", got, later)
	}
	if err := r.MarkServed(ctx, u, "a|up", earlier.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := failing(t, db, u); !got["a|up"].Equal(later) {
		t.Fatalf("after a late success from before the failure: %v, want %v", got, later)
	}
	if err := r.MarkServed(ctx, u, "a|up", later); err != nil {
		t.Fatal(err)
	}
	if got := failing(t, db, u); len(got) != 0 {
		t.Fatalf("after a success at the failure's time: %v", got)
	}
}

// A branch's chain is one row per owner and branch, written over whole and
// read back with every field.
func saveRoute(t *testing.T, db store.DB) {
	r := NewRoutes(db)
	ctx := t.Context()
	u, b := owner(), kernel.BranchID(uid("br"))
	if s, manual, err := r.Route(ctx, u, b); err != nil || s != nil || manual {
		t.Fatalf("nothing recorded: %+v %v %v", s, manual, err)
	}
	want := domain.RouteState{Model: "m", Run: "r1", Admit: "k1",
		Channel: domain.ChannelRef{ID: "ch", Upstream: "up", Key: "key", Name: "名"}, Failed: []string{"x|y"},
		Chosen: true, Switch: true, Target: "t", ServedAt: time.UnixMilli(1760000123456).UTC(),
		WarmAt: time.UnixMilli(1760000456789).UTC()}
	if err := r.SaveRoute(ctx, u, b, domain.RouteState{Model: "old"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := r.SaveRoute(ctx, u, b, want, nil); err != nil {
		t.Fatal(err)
	}
	if err := NewSettings(db).SetManualSwitch(ctx, u, true); err != nil {
		t.Fatal(err)
	}
	s, manual, err := r.Route(ctx, u, b)
	if err != nil || s == nil || !manual || s.Model != want.Model || s.Run != want.Run || s.Admit != want.Admit ||
		s.Channel != want.Channel || !slices.Equal(s.Failed, want.Failed) || !s.Chosen || !s.Switch ||
		s.Target != want.Target || !s.ServedAt.Equal(want.ServedAt) || !s.WarmAt.Equal(want.WarmAt) {
		t.Fatalf("read back %+v manual %v %v", s, manual, err)
	}
	if s, _, _ := r.Route(ctx, owner(), b); s != nil {
		t.Fatalf("another owner sees %+v", s)
	}
}

func TestEncodeRouteServedAtCompatibility(t *testing.T) {
	t.Parallel()
	raw, err := encodeRoute(domain.RouteState{Model: "m", Run: "r1"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(raw, "served_at") || strings.Contains(raw, "warm_at") {
		t.Fatalf("zero ServedAt/WarmAt must omit served_at and warm_at for rollback compatibility: %s", raw)
	}
	decoded, err := decodeRoute(raw)
	if err != nil || !decoded.ServedAt.IsZero() || !decoded.WarmAt.IsZero() {
		t.Fatalf("decoded = %+v, err = %v", decoded, err)
	}
	at := time.UnixMilli(1760000999123).UTC()
	warm := time.UnixMilli(1760000888456).UTC()
	withAt, err := encodeRoute(domain.RouteState{Model: "m", Run: "r1", ServedAt: at, WarmAt: warm})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(withAt, `"served_at":1760000999123`) || !strings.Contains(withAt, `"warm_at":1760000888456`) {
		t.Fatalf("encoded = %s, want served_at and warm_at unix millis", withAt)
	}
	decoded, err = decodeRoute(withAt)
	if err != nil || !decoded.ServedAt.Equal(at) || !decoded.WarmAt.Equal(warm) {
		t.Fatalf("decoded = %+v, err = %v, want ServedAt %v WarmAt %v", decoded, err, at, warm)
	}
}

// Under a lease the chain is written only while the lease's Gen is the
// key's: once another attempt took the key over, the old lease's write is
// ErrLeaseLost and the row keeps the newer chain.
func saveRouteFenced(t *testing.T, db store.DB) {
	r := NewRoutes(db)
	ctx := t.Context()
	u, b := owner(), kernel.BranchID(uid("br"))
	key := kernel.WriterKey(b)
	old := storetest.TakeOver(t, db, key, false)
	if err := r.SaveRoute(ctx, u, b, domain.RouteState{Model: "m", Run: "r1"}, &old); err != nil {
		t.Fatalf("under the current lease: %v", err)
	}
	newer := storetest.TakeOver(t, db, key, false)
	if err := r.SaveRoute(ctx, u, b, domain.RouteState{Model: "m", Run: "r2"}, &newer); err != nil {
		t.Fatalf("under the newer lease: %v", err)
	}
	if err := r.SaveRoute(ctx, u, b, domain.RouteState{Model: "m", Run: "r1", Failed: []string{"a|up"}}, &old); !errors.Is(err, store.ErrLeaseLost) {
		t.Fatalf("under the old lease = %v, want ErrLeaseLost", err)
	}
	if s, _, err := r.Route(ctx, u, b); err != nil || s == nil || s.Run != "r2" || len(s.Failed) != 0 {
		t.Fatalf("after the refused write %+v, %v; want r2's chain", s, err)
	}
	if err := r.SaveRoute(ctx, u, b, domain.RouteState{Model: "m", Run: "r3"}, nil); err != nil {
		t.Fatalf("unfenced: %v", err)
	}
	if s, _, err := r.Route(ctx, u, b); err != nil || s == nil || s.Run != "r3" {
		t.Fatalf("after the unfenced write %+v, %v", s, err)
	}
}

// Forgetting branches deletes exactly their chains, whatever their owner;
// an empty list deletes nothing.
func forgetBranches(t *testing.T, db store.DB) {
	r := NewRoutes(db)
	ctx := t.Context()
	o1, o2 := owner(), owner()
	b := func() kernel.BranchID { return kernel.BranchID(uid("br")) }
	rows := []struct {
		o kernel.OwnerID
		b kernel.BranchID
	}{{o1, b()}, {o1, b()}, {o2, b()}, {o2, b()}}
	for _, x := range rows {
		if err := r.SaveRoute(ctx, x.o, x.b, domain.RouteState{Model: "m", Run: "r"}, nil); err != nil {
			t.Fatal(err)
		}
	}
	forget := func(bs ...kernel.BranchID) {
		t.Helper()
		if err := db.InTx(ctx, func(ctx context.Context, tx store.Tx) error { return r.ForgetBranchesIn(ctx, tx, bs) }); err != nil {
			t.Fatal(err)
		}
	}
	left := func() []bool {
		t.Helper()
		var out []bool
		for _, x := range rows {
			s, _, err := r.Route(ctx, x.o, x.b)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, s != nil)
		}
		return out
	}
	forget()
	if got := left(); !slices.Equal(got, []bool{true, true, true, true}) {
		t.Fatalf("after forgetting none: %v", got)
	}
	forget(rows[0].b, rows[2].b, b())
	if got := left(); !slices.Equal(got, []bool{false, true, false, true}) {
		t.Fatalf("after forgetting the first of each owner: %v", got)
	}
}
