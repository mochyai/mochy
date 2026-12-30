package domain

import (
	"errors"
	"slices"
	"testing"

	egressdomain "github.com/mochyai/mochy/internal/egress/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

func routeFixture(t *testing.T) (*CatalogModel, map[ChannelID]*Channel) {
	t.Helper()
	m, err := NewCatalogModel("m", alice, "n", thinkingCaps)
	if err != nil {
		t.Fatal(err)
	}
	chans := map[ChannelID]*Channel{}
	mk := func(id ChannelID, loc Location) {
		c, err := NewChannel(id, alice, "n", "https://h", FormatOpenAI, loc, sealed, nil)
		if err != nil {
			t.Fatal(err)
		}
		chans[id] = c
	}
	for _, id := range []ChannelID{"a", "b", "c", "d", "e"} {
		mk(id, server)
	}
	mk("m1", Location{Kind: egressdomain.LocationMachine, Machine: "mach"})
	for _, id := range []ChannelID{"a", "b", "c", "d", "e", "m1", "gone"} {
		if err := m.Bind(ModelBinding{Channel: id, Upstream: "up-" + string(id)}, alice); err != nil {
			t.Fatal(err)
		}
	}
	return m, chans
}

func ids(cs []Candidate) []ChannelID {
	var out []ChannelID
	for _, c := range cs {
		out = append(out, c.Channel)
	}
	return out
}

func TestResolveCandidates(t *testing.T) {
	m, chans := routeFixture(t)
	chans["b"].Disable()
	chans["c"].Delete()
	chans["d"] = RestoreChannel(ChannelSnapshot{ID: "d", Scope: OwnerScope("bob"), Location: server, State: StateEnabled})
	ready := map[Location]Readiness{server: {Ready: true}}
	r, err := resolveCandidates(m, chans, ready, "alice", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(r.Candidates); !slices.Equal(got, []ChannelID{"a", "e"}) {
		t.Fatalf("candidates = %v", got)
	}
	wantSkip := []Skipped{{"b", SkipDisabled}, {"c", SkipDeleted}, {"d", SkipScope}, {"m1", SkipNotReady}, {"gone", SkipMissing}}
	if !slices.Equal(r.Skipped, wantSkip) {
		t.Fatalf("skipped = %v", r.Skipped)
	}
	if r.Thinking != kernel.ThinkingHigh || r.Candidates[0].Thinking != kernel.ThinkingHigh {
		t.Fatalf("thinking = %q", r.Thinking)
	}
	c := r.Candidates[1]
	if c.Upstream != "up-e" || c.Binding != (Binding{ChannelID: "e", Owner: "alice"}) || c.Cred.KeyID != "k1" {
		t.Fatalf("candidate = %+v", c)
	}

	if c := r.Candidates[0]; c.Key != chans["a"].ClientKey() || c.Name != "n" {
		t.Fatalf("candidate names its channel: %+v", c)
	}
}

func TestResolveCandidatesErrors(t *testing.T) {
	m, chans := routeFixture(t)
	_, err := resolveCandidates(m, chans, nil, "alice", "")
	var nr *NoReadyError
	if !errors.Is(err, ErrNoReadyCandidate) || !errors.As(err, &nr) || len(nr.Skipped) != 7 {
		t.Fatalf("no ready: %v", err)
	}
	empty, _ := NewCatalogModel("e", alice, "n", thinkingCaps)
	if _, err := resolveCandidates(empty, chans, nil, "alice", ""); !errors.Is(err, ErrNoCandidate) {
		t.Fatalf("no binding: %v", err)
	}
}

func TestMayReleaseKey(t *testing.T) {
	c := Candidate{Location: Location{Kind: egressdomain.LocationMachine, Machine: "m1"}}
	if !MayReleaseKey(c, Location{Kind: egressdomain.LocationMachine, Machine: "m1"}) ||
		MayReleaseKey(c, Location{Kind: egressdomain.LocationMachine, Machine: "m2"}) || MayReleaseKey(c, server) {
		t.Fatal("MayReleaseKey")
	}
}

// Port of TestResolveCarriesPreset (main #161): a candidate keeps its
// channel's own base URL, by which a known channel's headers are found,
// even when the format it calls through sends to an endpoint elsewhere.
func TestCandidateKeepsChannelBaseURL(t *testing.T) {
	m, err := NewCatalogModel("m", alice, "n", thinkingCaps)
	if err != nil {
		t.Fatal(err)
	}
	c, err := NewChannel("or", alice, "n", "https://openrouter.ai/api/v1", FormatOpenAI, server, sealed, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SetEndpoints(Endpoints{FormatOpenAI: {Mode: EndpointBase, URL: "https://relay.example.com/v1"}}); err != nil {
		t.Fatal(err)
	}
	if err := m.Bind(ModelBinding{Channel: "or", Upstream: "up"}, alice); err != nil {
		t.Fatal(err)
	}
	r, err := resolveCandidates(m, map[ChannelID]*Channel{"or": c}, map[Location]Readiness{server: {Ready: true}}, "alice", "")
	if err != nil || len(r.Candidates) != 1 {
		t.Fatalf("%v %+v", err, r)
	}
	if got := r.Candidates[0]; got.BaseURL != "https://relay.example.com/v1" || got.ChannelBaseURL != "https://openrouter.ai/api/v1" {
		t.Fatalf("candidate base %q, channel base %q", got.BaseURL, got.ChannelBaseURL)
	}
}

func resolveCandidates(m *CatalogModel, chans map[ChannelID]*Channel, ready map[Location]Readiness,
	owner kernel.OwnerID, want kernel.ThinkingLevel) (Route, error) {
	return ResolveWithGroups(EmbeddedModelBundle(), m, chans, nil, nil, ready, owner, want, nil, DefaultRoutingPolicy())
}
