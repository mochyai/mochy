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

// Ports old TestRoutingOrdersOfficialChannelWhereTheUserPlacedIt: the
// official channel goes right before the first of the user's channels
// placed after it, and last when never placed; the user's channels keep
// their order, a per-model priority included. The old positions a=1, b=3,
// c=5 and the official channel's are the server's order list sorted by position.
// Old "positions fail" ranked it last because positions were a second
// read; the server reads the order in the route's own snapshot, so a failed read
// fails the route, and the row here is the route with no order stored.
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
		// Priority a, c, b: placed between a and b, it goes before c, the
		// first ranked after it, though b is ranked after it too.
		{"priority, first", []ChannelID{ds, "a", "b", "c"}, []ChannelID{"a", "c"}, []ChannelID{ds, "a", "c", "b"}},
		{"priority, middle", []ChannelID{"a", ds, "b", "c"}, []ChannelID{"a", "c"}, []ChannelID{"a", ds, "c", "b"}},
		{"priority, never placed", []ChannelID{"a", "b", "c"}, []ChannelID{"a", "c"}, []ChannelID{"a", "c", "b", ds}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := systemRoute(t, []ChannelID{ds}, tt.order, tt.priority); !slices.Equal(got, tt.want) {
				t.Fatalf("route %v, want %v", got, tt.want)
			}
		})
	}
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
