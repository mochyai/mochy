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
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest"
)

func TestRouteState(t *testing.T) {
	t.Parallel()
	runMatrix(t, []repoCase{
		{"ChannelHealth", channelHealth},
		{"ChannelHealthSystemScope", channelHealthSystemScope},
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
	out := map[string]time.Time{}
	for e, at := range in.Failures {
		if prev, ok := out[e.Key]; !ok || at.After(prev) {
			out[e.Key] = at
		}
	}
	return out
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
		if err := r.MarkFailed(ctx, domain.OwnerScope(u), "a|up", time.UnixMilli(at)); err != nil {
			t.Fatal(err)
		}
	}
	if got := failing(t, db, u); len(got) != 1 || !got["a|up"].Equal(time.UnixMilli(2000)) {
		t.Fatalf("after a failure: %v", got)
	}
	if got := failing(t, db, other); len(got) != 0 {
		t.Fatalf("another owner: %v", got)
	}
	if err := r.MarkServed(ctx, domain.OwnerScope(u), "a|up", time.UnixMilli(3000)); err != nil {
		t.Fatal(err)
	}
	if got := failing(t, db, u); len(got) != 0 {
		t.Fatalf("after serving: %v", got)
	}
}

// SystemScope failures are shared across every owner while owner-scoped
// failures stay strictly isolated; MarkServed clears only its own scope and
// advances cleared_at so delayed stale failures cannot resurrect healed rows.
func channelHealthSystemScope(t *testing.T, db store.DB) {
	r := NewRoutes(db)
	ctx := t.Context()
	alice, bob := owner(), owner()
	t1 := time.UnixMilli(10_000)
	t2 := time.UnixMilli(20_000)
	if err := r.MarkFailed(ctx, domain.SystemScope(), "source:s1|up", t2); err != nil {
		t.Fatal(err)
	}
	// Late earlier write under SystemScope must not move failed_at backward.
	if err := r.MarkFailed(ctx, domain.SystemScope(), "source:s1|up", t1); err != nil {
		t.Fatal(err)
	}
	if err := r.MarkFailed(ctx, domain.OwnerScope(alice), "alice-ch|up", t1); err != nil {
		t.Fatal(err)
	}
	// An owner-scoped mark on a system channel (e.g., Alice's FirstFrameTimeout)
	// belongs strictly to Alice and must stay independent of SystemScope heals.
	if err := r.MarkFailed(ctx, domain.OwnerScope(alice), "source:s1|up", t2); err != nil {
		t.Fatal(err)
	}
	gotAlice := failing(t, db, alice)
	gotBob := failing(t, db, bob)
	if !gotAlice["source:s1|up"].Equal(t2) || !gotAlice["alice-ch|up"].Equal(t1) {
		t.Fatalf("alice failures = %v", gotAlice)
	}
	if !gotBob["source:s1|up"].Equal(t2) || len(gotBob) != 1 {
		t.Fatalf("bob failures = %v, want only shared source:s1|up", gotBob)
	}
	// Serving before t2 keeps the shared failure; serving at t2 clears SystemScope
	// for everyone without wiping Alice's own OwnerScope mark.
	if err := r.MarkServed(ctx, domain.SystemScope(), "source:s1|up", t1); err != nil {
		t.Fatal(err)
	}
	if got := failing(t, db, bob); !got["source:s1|up"].Equal(t2) {
		t.Fatalf("bob after early serve = %v, want %v", got, t2)
	}
	if err := r.MarkServed(ctx, domain.SystemScope(), "source:s1|up", t2); err != nil {
		t.Fatal(err)
	}
	if got := failing(t, db, bob); len(got) != 0 {
		t.Fatalf("bob after system serve = %v, want empty", got)
	}
	if got := failing(t, db, alice); !got["alice-ch|up"].Equal(t1) || !got["source:s1|up"].Equal(t2) {
		t.Fatalf("alice after system serve = %v, want alice's owner-scoped marks preserved", got)
	}
	// Clearing Alice's own OwnerScope mark removes it without affecting other keys.
	if err := r.MarkServed(ctx, domain.OwnerScope(alice), "source:s1|up", t2); err != nil {
		t.Fatal(err)
	}
	if got := failing(t, db, alice); len(got) != 1 || !got["alice-ch|up"].Equal(t1) {
		t.Fatalf("alice after owner serve = %v, want only alice-ch|up", got)
	}
	// Delayed earlier failures arriving after the cleared_at watermark must not
	// resurrect the cleared SystemScope failure; a strictly later failure does.
	for _, stale := range []time.Time{t1, t2} {
		if err := r.MarkFailed(ctx, domain.SystemScope(), "source:s1|up", stale); err != nil {
			t.Fatal(err)
		}
	}
	if got := failing(t, db, bob); len(got) != 0 {
		t.Fatalf("delayed stale MarkFailed resurrected healed SystemScope failure: %v", got)
	}
	t3 := time.UnixMilli(30_000)
	if err := r.MarkFailed(ctx, domain.SystemScope(), "source:s1|up", t3); err != nil {
		t.Fatal(err)
	}
	if got := failing(t, db, bob); len(got) != 1 || !got["source:s1|up"].Equal(t3) {
		t.Fatalf("bob after newer failure t3 = %v, want %v", got, t3)
	}
	if err := r.MarkServed(ctx, domain.SystemScope(), "source:s1|up", t3); err != nil {
		t.Fatal(err)
	}
	// MarkServed on a deleted/absent row must not insert an orphan tombstone row.
	if err := r.MarkServed(ctx, domain.OwnerScope(alice), "deleted-ch|up", t3); err != nil {
		t.Fatal(err)
	}
	var orphans int
	if err := db.Read(ctx, func(_ context.Context, snap store.Snapshot) error {
		return query.Of(snap).QueryRow(`SELECT COUNT(*) FROM model_channel_failures WHERE channel = ?`, "deleted-ch|up").Scan(&orphans)
	}); err != nil {
		t.Fatal(err)
	}
	if orphans != 0 {
		t.Fatalf("MarkServed on absent channel inserted %d orphan row(s)", orphans)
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
		if err := r.MarkFailed(ctx, domain.OwnerScope(u), "a|up", at); err != nil {
			t.Fatal(err)
		}
	}
	if got := failing(t, db, u); !got["a|up"].Equal(later) {
		t.Fatalf("after a late earlier failure: %v, want %v (the window would end 5 minutes early)", got, later)
	}
	if err := r.MarkServed(ctx, domain.OwnerScope(u), "a|up", earlier.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := failing(t, db, u); !got["a|up"].Equal(later) {
		t.Fatalf("after a late success from before the failure: %v, want %v", got, later)
	}
	if err := r.MarkServed(ctx, domain.OwnerScope(u), "a|up", later); err != nil {
		t.Fatal(err)
	}
	if got := failing(t, db, u); len(got) != 0 {
		t.Fatalf("after a success at the failure's time: %v", got)
	}
	// Delayed failure from before or at the healed watermark cannot resurrect it.
	if err := r.MarkFailed(ctx, domain.OwnerScope(u), "a|up", earlier); err != nil {
		t.Fatal(err)
	}
	if err := r.MarkFailed(ctx, domain.OwnerScope(u), "a|up", later); err != nil {
		t.Fatal(err)
	}
	if got := failing(t, db, u); len(got) != 0 {
		t.Fatalf("delayed failure resurrected healed owner row: %v", got)
	}
	// Simulate a rolling-upgrade N-1 instance executing the legacy 3-column
	// MarkFailed upsert (comparing only failed_at) with an earlier timestamp
	// after N healed the row (failed_at=0, cleared_at=later): loadRouteState
	// requires failed_at > cleared_at, so the stale row stays ignored.
	if err := db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		_, err := query.Of(tx).Exec(`INSERT INTO model_channel_failures (owner, channel, failed_at) VALUES (?, ?, ?)
			ON CONFLICT (owner, channel) DO UPDATE SET failed_at = excluded.failed_at
			WHERE excluded.failed_at > model_channel_failures.failed_at`,
			string(u), "a|up", earlier.UnixMilli())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if got := failing(t, db, u); len(got) != 0 {
		t.Fatalf("mixed-version legacy MarkFailed resurrected healed row: %v", got)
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
		WarmAt: time.UnixMilli(1760000456789).UTC(),
		Inner: &domain.InnerRoute{
			Model: "inner-m",
			LayerState: domain.LayerState{
				Channel:  domain.ChannelRef{ID: "source:s2", Upstream: "up2", Key: "source:s2", Name: "s2"},
				Failed:   []string{"source:s1|up1"},
				ServedAt: time.UnixMilli(1760000222333).UTC(),
				WarmAt:   time.UnixMilli(1760000333444).UTC(),
				Calls:    2,
			},
		}}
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
		s.Target != want.Target || !s.ServedAt.Equal(want.ServedAt) || !s.WarmAt.Equal(want.WarmAt) ||
		s.Inner == nil || s.Inner.Model != want.Inner.Model || s.Inner.Channel != want.Inner.Channel ||
		!slices.Equal(s.Inner.Failed, want.Inner.Failed) || !s.Inner.ServedAt.Equal(want.Inner.ServedAt) ||
		!s.Inner.WarmAt.Equal(want.Inner.WarmAt) || s.Inner.Calls != want.Inner.Calls {
		t.Fatalf("read back %+v (inner=%+v) manual %v %v", s, s.Inner, manual, err)
	}
	if s, _, _ := r.Route(ctx, owner(), b); s != nil {
		t.Fatalf("another owner sees %+v", s)
	}
}

func TestEncodeRouteServedAtCompatibility(t *testing.T) {
	t.Parallel()
	raw, err := encodeRoute(domain.RouteState{
		Model: "m",
		Run:   "r1",
		Inner: &domain.InnerRoute{
			Model: "inner-m",
			LayerState: domain.LayerState{
				Channel: domain.ChannelRef{ID: "source:s1", Upstream: "up1"},
				Failed:  []string{"source:s0|up0"},
				Calls:   1,
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(raw, "served_at") || strings.Contains(raw, "warm_at") {
		t.Fatalf("zero ServedAt/WarmAt must omit served_at and warm_at for rollback compatibility: %s", raw)
	}
	for _, wantKey := range []string{`"model":"inner-m"`, `"Channel":{"ID":"source:s1"`, `"Failed":["source:s0|up0"]`, `"calls":1`} {
		if !strings.Contains(raw, wantKey) {
			t.Fatalf("inner JSON missing rollback-compatible key %s: %s", wantKey, raw)
		}
	}
	decoded, err := decodeRoute(raw)
	if err != nil || !decoded.ServedAt.IsZero() || !decoded.WarmAt.IsZero() ||
		decoded.Inner == nil || !decoded.Inner.ServedAt.IsZero() || !decoded.Inner.WarmAt.IsZero() || decoded.Inner.Calls != 1 {
		t.Fatalf("decoded = %+v, err = %v", decoded, err)
	}
	at := time.UnixMilli(1760000999123).UTC()
	warm := time.UnixMilli(1760000888456).UTC()
	innerAt := time.UnixMilli(1760000777321).UTC()
	innerWarm := time.UnixMilli(1760000666654).UTC()
	withAt, err := encodeRoute(domain.RouteState{
		Model: "m", Run: "r1", ServedAt: at, WarmAt: warm,
		Inner: &domain.InnerRoute{
			Model: "inner-m",
			LayerState: domain.LayerState{
				Channel:  domain.ChannelRef{ID: "source:s2", Upstream: "up2"},
				ServedAt: innerAt,
				WarmAt:   innerWarm,
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"served_at":1760000999123`, `"warm_at":1760000888456`, `"served_at":1760000777321`, `"warm_at":1760000666654`} {
		if !strings.Contains(withAt, want) {
			t.Fatalf("encoded = %s, want %s", withAt, want)
		}
	}
	decoded, err = decodeRoute(withAt)
	if err != nil || !decoded.ServedAt.Equal(at) || !decoded.WarmAt.Equal(warm) ||
		decoded.Inner == nil || !decoded.Inner.ServedAt.Equal(innerAt) || !decoded.Inner.WarmAt.Equal(innerWarm) {
		t.Fatalf("decoded = %+v (inner=%+v), err = %v", decoded, decoded.Inner, err)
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
