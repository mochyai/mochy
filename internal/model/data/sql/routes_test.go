package sql

import (
	"errors"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
)

func TestRoutes(t *testing.T) {
	t.Parallel()
	runMatrix(t, []repoCase{
		{"Load", routesLoad},
		{"LoadRoutingPolicy", routesLoadRoutingPolicy},
		{"Models", routesModels},
	})
}

// bindSaved saves m bound to the given channels in order.
func bindSaved(t *testing.T, db store.DB, m *domain.CatalogModel, chans ...*domain.Channel) {
	t.Helper()
	for _, c := range chans {
		if err := m.Bind(domain.ModelBinding{Channel: c.ID(), Upstream: "up"}, c.Scope()); err != nil {
			t.Fatal(err)
		}
	}
	if err := NewCatalog(db).Save(t.Context(), m); err != nil {
		t.Fatal(err)
	}
}

func saveChannels(t *testing.T, db store.DB, chans ...*domain.Channel) {
	t.Helper()
	for _, c := range chans {
		if err := NewChannels(db).Save(t.Context(), c); err != nil {
			t.Fatal(err)
		}
	}
}

func routesLoad(t *testing.T, db store.DB) {
	alice := owner()
	scope := domain.OwnerScope(alice)
	a, gone := newChannel(t, scope, "a"), newChannel(t, scope, "gone")
	saveChannels(t, db, a)
	m := newModel(t, scope, "m")
	bindSaved(t, db, m, gone, a)
	branch := kernel.BranchID(uid("br"))
	r := NewRoutes(db)
	in, err := r.Load(t.Context(), alice, m.ID(), branch)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(in.Model.Bindings()) != 2 || len(in.Channels) != 1 || in.Channels[a.ID()] == nil {
		t.Fatalf("Load: %d bindings, channels %v; want 2 and only %s", len(in.Model.Bindings()), in.Channels, a.ID())
	}
	if in.Route != nil || in.Manual || len(in.Failures) != 0 || in.RoutingPolicy != domain.DefaultRoutingPolicy() {
		t.Fatalf("nothing recorded: %+v %v %v %+v", in.Route, in.Manual, in.Failures, in.RoutingPolicy)
	}
	in, err = r.Load(t.Context(), alice, m.ID(), "")
	if err != nil || in.Route != nil {
		t.Fatalf("zero branch: route %+v, %v; want nil", in.Route, err)
	}
	if _, err := r.Load(t.Context(), owner(), m.ID(), branch); !errors.Is(err, app.ErrNotFound) {
		t.Fatalf("invisible model: %v, want ErrNotFound", err)
	}
	empty := newModel(t, domain.SystemScope(), "empty")
	bindSaved(t, db, empty)
	in, err = r.Load(t.Context(), owner(), empty.ID(), "")
	if err != nil || len(in.Channels) != 0 {
		t.Fatalf("system model without bindings: %v, %v", in.Channels, err)
	}
}

func routesLoadRoutingPolicy(t *testing.T, db store.DB) {
	alice := owner()
	scope := domain.OwnerScope(alice)
	a := newChannel(t, scope, "a")
	chTTL := 1800
	if err := a.SetRoutingOverrides(domain.RoutingOverrides{StickyTTLSec: &chTTL}); err != nil {
		t.Fatal(err)
	}
	saveChannels(t, db, a)
	m := newModel(t, scope, "m")
	bindSaved(t, db, m, a)

	s := NewSettings(db)
	r := NewRoutes(db)

	// Without a model_settings row, Load returns DefaultRoutingPolicy and channel overrides.
	in, err := r.Load(t.Context(), alice, m.ID(), "")
	if err != nil {
		t.Fatal(err)
	}
	if in.RoutingPolicy != domain.DefaultRoutingPolicy() {
		t.Fatalf("default policy = %+v, want %+v", in.RoutingPolicy, domain.DefaultRoutingPolicy())
	}
	if got := in.Channels[a.ID()].RoutingOverrides(); got.StickyTTLSec == nil || *got.StickyTTLSec != 1800 {
		t.Fatalf("channel overrides = %+v", got)
	}

	// Update user default policy (including explicit zero disable) and verify Load reads it.
	zero, auto := 0, true
	if _, err := s.UpdateRoutingPolicy(t.Context(), alice, func(cur domain.RoutingOverrides) (domain.RoutingOverrides, error) {
		return domain.MergeUserRoutingOverrides(cur, domain.RoutingOverrides{
			StickyTTLSec:         &zero,
			SlowTTFTSec:          &zero,
			SlowTTFTAuto:         &auto,
			FirstFrameTimeoutSec: &zero,
		})
	}); err != nil {
		t.Fatal(err)
	}
	in, err = r.Load(t.Context(), alice, m.ID(), "")
	if err != nil {
		t.Fatal(err)
	}
	want := domain.RoutingPolicy{StickyTTL: 0, SlowTTFT: 0, SlowTTFTAuto: true, FirstFrameTimeout: 0}
	if in.RoutingPolicy != want {
		t.Fatalf("loaded policy = %+v, want %+v", in.RoutingPolicy, want)
	}
	if in.Manual {
		t.Fatalf("manual switch should remain false")
	}

	// Updating user policy to non-zero values works alongside manual switch.
	if err := s.SetManualSwitch(t.Context(), alice, true); err != nil {
		t.Fatal(err)
	}
	sticky := 600
	if _, err := s.UpdateRoutingPolicy(t.Context(), alice, func(cur domain.RoutingOverrides) (domain.RoutingOverrides, error) {
		return domain.MergeUserRoutingOverrides(cur, domain.RoutingOverrides{StickyTTLSec: &sticky})
	}); err != nil {
		t.Fatal(err)
	}
	in, err = r.Load(t.Context(), alice, m.ID(), "")
	if err != nil {
		t.Fatal(err)
	}
	if !in.Manual || in.RoutingPolicy.StickyTTL != 10*time.Minute {
		t.Fatalf("manual = %v, policy = %+v", in.Manual, in.RoutingPolicy)
	}
}

func routesModels(t *testing.T, db store.DB) {
	alice := owner()
	scope := domain.OwnerScope(alice)
	on, off := newChannel(t, scope, "on"), newChannel(t, scope, "off")
	if err := off.Disable(); err != nil {
		t.Fatal(err)
	}
	saveChannels(t, db, on, off)
	live, dead, bare := newModel(t, scope, "live"), newModel(t, scope, "dead"), newModel(t, scope, "bare")
	bindSaved(t, db, live, off, on)
	bindSaved(t, db, dead, off)
	bindSaved(t, db, bare)
	sys := newModel(t, domain.SystemScope(), "sys")
	bindSaved(t, db, sys)
	foreign := newModel(t, domain.OwnerScope(owner()), "foreign")
	bindSaved(t, db, foreign)

	got, err := NewRoutes(db).Models(t.Context(), alice)
	if err != nil {
		t.Fatalf("Models: %v", err)
	}
	seen := map[domain.ModelID]app.ModelEntry{}
	for _, e := range got {
		seen[e.ID] = e
	}
	want := map[domain.ModelID]bool{live.ID(): true, dead.ID(): false, bare.ID(): false, sys.ID(): false}
	for id, avail := range want {
		e, ok := seen[id]
		if !ok || e.Available != avail {
			t.Errorf("%s: listed %v available %v, want listed and %v", id, ok, e.Available, avail)
		}
	}
	if e := seen[live.ID()]; e.Name != "live" || e.Scope != scope || e.Caps.Limits != caps().Limits {
		t.Errorf("entry %+v", e)
	}
	if _, ok := seen[foreign.ID()]; ok {
		t.Error("another owner's model is listed")
	}
}
