package domain

import (
	"slices"
	"testing"
)

// systemRoute is the try order of "flash" for alice, whose channels a, b
// and c serve it, with the deployment's channels sys serving it too, under
// the owner's channel order and the model's priority (nil: none).
func systemRoute(t *testing.T, sys []ChannelID, order []ChannelID, priority []ChannelID) []ChannelID {
	t.Helper()
	m, err := NewCatalogModel("flash", alice, "flash", thinkingCaps)
	if err != nil {
		t.Fatal(err)
	}
	chans := map[ChannelID]*Channel{}
	for _, id := range []ChannelID{"a", "b", "c"} {
		c, err := NewChannel(id, alice, string(id), "https://h", FormatOpenAI, server, sealed, nil)
		if err != nil {
			t.Fatal(err)
		}
		chans[id] = c
		if err := m.Bind(ModelBinding{Channel: id, Upstream: "flash"}, alice); err != nil {
			t.Fatal(err)
		}
	}
	var system []ModelBinding
	for _, id := range sys {
		c, err := NewChannel(id, SystemScope(), string(id), "https://ds.test", FormatOpenAI, server,
			DeployCredential(string(id)), nil)
		if err != nil {
			t.Fatal(err)
		}
		chans[id] = c
		system = append(system, ModelBinding{Channel: id, Upstream: "deepseek-flash"})
	}
	if priority != nil {
		p := Priority{Enabled: true}
		for _, id := range priority {
			p.Order = append(p.Order, BindingRef{Channel: id, Upstream: "flash"})
		}
		m.SetPriority(p)
	}
	r, err := ResolveWithGroups(EmbeddedModelBundle(), m, chans, order, system, map[Location]Readiness{server: {Ready: true}}, "alice", "", nil, DefaultRoutingPolicy())
	if err != nil {
		t.Fatal(err)
	}
	return ids(r.Candidates)
}

// Ports old TestRoutingOrdersOfficialChannelWhereTheUserPlacedIt: without a
// per-model priority, the official channel goes right before the first of the
// user's channels placed after it, and last when never placed. With a
// per-model priority enabled, listed bindings (owner or official) come first
// in priority order and unlisted bindings follow in global order.
func TestSystemChannelGoesWhereTheUserPlacedIt(t *testing.T) {
	const ds = "managed:ds"
	for _, tt := range []struct {
		name     string
		order    []ChannelID
		priority []ChannelID
		want     []ChannelID
	}{
		{"first", []ChannelID{ds, "a", "b", "c"}, nil, []ChannelID{ds, "a", "b", "c"}},
		{"middle", []ChannelID{"a", ds, "b", "c"}, nil, []ChannelID{"a", ds, "b", "c"}},
		{"never placed", []ChannelID{"a", "b", "c"}, nil, []ChannelID{"a", "b", "c", ds}},
		{"placed after all", []ChannelID{"a", "b", "c", ds}, nil, []ChannelID{"a", "b", "c", ds}},
		{"no order stored", nil, nil, []ChannelID{"a", "b", "c", ds}},
		// Priority a, c: listed bindings move ahead of unlisted ones (including
		// a deployment channel placed first globally); unlisted bindings keep
		// their global order.
		{"priority, first", []ChannelID{ds, "a", "b", "c"}, []ChannelID{"a", "c"}, []ChannelID{"a", "c", ds, "b"}},
		{"priority, middle", []ChannelID{"a", ds, "b", "c"}, []ChannelID{"a", "c"}, []ChannelID{"a", "c", ds, "b"}},
		{"priority, never placed", []ChannelID{"a", "b", "c"}, []ChannelID{"a", "c"}, []ChannelID{"a", "c", "b", ds}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := systemRoute(t, []ChannelID{ds}, tt.order, tt.priority); !slices.Equal(got, tt.want) {
				t.Fatalf("route %v, want %v", got, tt.want)
			}
		})
	}
}

func TestPerModelPriorityOrdersSystemAndOwnerChannels(t *testing.T) {
	const sys = ChannelID("managed:sys")

	t.Run("owner before system when system is first globally", func(t *testing.T) {
		got := systemRoute(t, []ChannelID{sys}, []ChannelID{sys, "a", "b", "c"}, []ChannelID{"b", sys, "a"})
		want := []ChannelID{"b", sys, "a", "c"}
		if !slices.Equal(got, want) {
			t.Fatalf("route %v, want %v", got, want)
		}
	})

	t.Run("system promoted to first even when unplaced globally", func(t *testing.T) {
		got := systemRoute(t, []ChannelID{sys}, []ChannelID{"a", "b", "c"}, []ChannelID{sys, "c"})
		want := []ChannelID{sys, "c", "a", "b"}
		if !slices.Equal(got, want) {
			t.Fatalf("route %v, want %v", got, want)
		}
	})

	t.Run("system binding matched by catalog key, empty upstream, or exact upstream", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			ref  BindingRef
		}{
			{"catalog key", BindingRef{Channel: sys, Upstream: "flash"}},
			{"empty upstream", BindingRef{Channel: sys, Upstream: ""}},
			{"exact upstream", BindingRef{Channel: sys, Upstream: "vendor-flash"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				m, err := NewCatalogModel("flash", alice, "flash", thinkingCaps)
				if err != nil {
					t.Fatal(err)
				}
				if err := m.Bind(ModelBinding{Channel: "a", Upstream: "flash"}, alice); err != nil {
					t.Fatal(err)
				}
				if err := m.Bind(ModelBinding{Channel: "b", Upstream: "flash"}, alice); err != nil {
					t.Fatal(err)
				}
				m.SetPriority(Priority{
					Enabled: true,
					Order:   []BindingRef{{Channel: "b", Upstream: "flash"}, tc.ref},
				})
				got := m.TryOrder([]ChannelID{"a", sys, "b"}, ModelBinding{Channel: sys, Upstream: "vendor-flash"})
				want := []BindingRef{
					{Channel: "b", Upstream: "flash"},
					{Channel: sys, Upstream: "vendor-flash"},
					{Channel: "a", Upstream: "flash"},
				}
				if !slices.Equal(refs(got), want) {
					t.Fatalf("TryOrder = %v, want %v", refs(got), want)
				}
			})
		}
	})

	t.Run("dual-upstream system channel groups on catalog key and separates on explicit upstreams", func(t *testing.T) {
		newModel := func(order []BindingRef) *CatalogModel {
			m, err := NewCatalogModel("flash", alice, "flash", thinkingCaps)
			if err != nil {
				t.Fatal(err)
			}
			if err := m.Bind(ModelBinding{Channel: "a", Upstream: "flash"}, alice); err != nil {
				t.Fatal(err)
			}
			m.SetPriority(Priority{Enabled: true, Order: order})
			return m
		}
		sysBindings := []ModelBinding{
			{Channel: sys, Upstream: "up-1"},
			{Channel: sys, Upstream: "up-2"},
		}

		// Catalog-key ref moves both system upstreams together in configured order.
		got := newModel([]BindingRef{{Channel: sys, Upstream: "flash"}}).TryOrder([]ChannelID{"a", sys}, sysBindings...)
		want := []BindingRef{
			{Channel: sys, Upstream: "up-1"},
			{Channel: sys, Upstream: "up-2"},
			{Channel: "a", Upstream: "flash"},
		}
		if !slices.Equal(refs(got), want) {
			t.Fatalf("grouped TryOrder = %v, want %v", refs(got), want)
		}

		// Explicit upstream refs order each system upstream individually.
		got = newModel([]BindingRef{
			{Channel: sys, Upstream: "up-2"},
			{Channel: "a", Upstream: "flash"},
			{Channel: sys, Upstream: "up-1"},
		}).TryOrder([]ChannelID{"a", sys}, sysBindings...)
		want = []BindingRef{
			{Channel: sys, Upstream: "up-2"},
			{Channel: "a", Upstream: "flash"},
			{Channel: sys, Upstream: "up-1"},
		}
		if !slices.Equal(refs(got), want) {
			t.Fatalf("explicit TryOrder = %v, want %v", refs(got), want)
		}

		// Explicit upstream + catalog-key fallback moves the remaining upstream ahead of a.
		got = newModel([]BindingRef{
			{Channel: sys, Upstream: "up-2"},
			{Channel: sys, Upstream: "flash"},
		}).TryOrder([]ChannelID{"a", sys}, sysBindings...)
		want = []BindingRef{
			{Channel: sys, Upstream: "up-2"},
			{Channel: sys, Upstream: "up-1"},
			{Channel: "a", Upstream: "flash"},
		}
		if !slices.Equal(refs(got), want) {
			t.Fatalf("mixed TryOrder = %v, want %v", refs(got), want)
		}
	})

	t.Run("disabled priority falls back to global order", func(t *testing.T) {
		m, err := NewCatalogModel("flash", alice, "flash", thinkingCaps)
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range []ChannelID{"a", "b", "c"} {
			if err := m.Bind(ModelBinding{Channel: id, Upstream: "flash"}, alice); err != nil {
				t.Fatal(err)
			}
		}
		m.SetPriority(Priority{
			Enabled: false,
			Order:   []BindingRef{{Channel: "b", Upstream: "flash"}, {Channel: sys, Upstream: "flash"}},
		})
		got := m.TryOrder([]ChannelID{sys, "a", "b", "c"}, ModelBinding{Channel: sys, Upstream: "vendor-flash"})
		want := []BindingRef{
			{Channel: sys, Upstream: "vendor-flash"},
			{Channel: "a", Upstream: "flash"},
			{Channel: "b", Upstream: "flash"},
			{Channel: "c", Upstream: "flash"},
		}
		if !slices.Equal(refs(got), want) {
			t.Fatalf("TryOrder = %v, want %v", refs(got), want)
		}
	})
}

// Ports old TestRoutingOrdersOfficialChannelsByPosition: official channels
// are ordered by where the user placed them, not by configuration, each
// among the user's channels.
func TestSystemChannelsGoByPlacement(t *testing.T) {
	got := systemRoute(t, []ChannelID{"managed:one", "managed:two"},
		[]ChannelID{"a", "managed:two", "b", "managed:one", "c"}, nil)
	if want := []ChannelID{"a", "managed:two", "b", "managed:one", "c"}; !slices.Equal(got, want) {
		t.Fatalf("route %v, want %v", got, want)
	}
}

// A model only the deployment serves resolves to its system channels; an
// owner's model is not refused a system channel for its scope.
func TestSystemChannelServesWithoutBindings(t *testing.T) {
	m, err := NewCatalogModel("flash", alice, "flash", thinkingCaps)
	if err != nil {
		t.Fatal(err)
	}
	c, err := NewChannel("managed:ds", SystemScope(), "ds", "https://ds.test", FormatOpenAI, server,
		DeployCredential("managed:ds"), nil)
	if err != nil {
		t.Fatal(err)
	}
	r, err := ResolveWithGroups(EmbeddedModelBundle(), m, map[ChannelID]*Channel{"managed:ds": c}, nil,
		[]ModelBinding{{Channel: "managed:ds", Upstream: "deepseek-flash"}},
		map[Location]Readiness{server: {Ready: true}}, "alice", "", nil, DefaultRoutingPolicy())
	if err != nil || len(r.Candidates) != 1 || r.Candidates[0].Upstream != "deepseek-flash" {
		t.Fatalf("route %+v, %v", r, err)
	}
	if _, err := ResolveWithGroups(EmbeddedModelBundle(), m, nil, nil, nil, nil, "alice", "", nil, DefaultRoutingPolicy()); err != ErrNoCandidate {
		t.Fatalf("no binding at all: %v", err)
	}
}
