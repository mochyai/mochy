package app_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
)

// Port of old internal/data/channel_positions_test.go: the owner's own
// channels with the deployment's among them.

// positionsEnv has alice's channels a, b, c, created in that order.
func positionsEnv(t *testing.T, e *compatEnv) kernel.OwnerID {
	t.Helper()
	o := newOwner()
	for _, k := range []string{"a", "b", "c"} {
		createChannel(t, e, o, k, server)
	}
	return o
}

func order(t *testing.T, e *compatEnv, o kernel.OwnerID) []string {
	t.Helper()
	got, err := e.settings.ChannelOrder(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// Each id takes its index in the list.
func TestReorderPlacesChannels(t *testing.T) {
	t.Parallel()
	runCompat(t, noDefaults(), func(t *testing.T, e *compatEnv) {
		o := positionsEnv(t, e)
		for _, ids := range [][]string{{"b", "a", "c"}, {"c", "b", "a"}, {"a", "b", "c"}} {
			if err := e.settings.ReorderChannels(t.Context(), o, ids); err != nil {
				t.Fatal(err)
			}
			if got := order(t, e, o); !slices.Equal(got, ids) {
				t.Fatalf("order = %v, want %v", got, ids)
			}
		}
		if bob := order(t, e, newOwner()); len(bob) != 0 {
			t.Fatalf("bob %v", bob)
		}
	})
}

// An unknown id and a list missing one of the owner's channels are refused
// and change nothing; the check and the write are one transaction.
func TestReorderRejectsUnknownAndIncompleteLists(t *testing.T) {
	t.Parallel()
	runCompat(t, noDefaults(), func(t *testing.T, e *compatEnv) {
		o := positionsEnv(t, e)
		if err := e.settings.ReorderChannels(t.Context(), o, []string{"c", "a", "b"}); err != nil {
			t.Fatal(err)
		}
		for _, ids := range [][]string{{"a", "managed:other", "b", "c"}, {"a", "b", "c", "d"}, {"c", "b"}} {
			if err := e.settings.ReorderChannels(t.Context(), o, ids); !errors.Is(err, app.ErrInvalid) {
				t.Fatalf("%v: err %v", ids, err)
			}
		}
		if got := order(t, e, o); !slices.Equal(got, []string{"c", "a", "b"}) {
			t.Fatalf("order changed: %v", got)
		}
	})
}

// A channel added after the user placed the others goes after them.
func TestCreatedChannelGoesAfterPlaced(t *testing.T) {
	t.Parallel()
	runCompat(t, noDefaults(), func(t *testing.T, e *compatEnv) {
		o := positionsEnv(t, e)
		if err := e.settings.ReorderChannels(t.Context(), o, []string{"c", "b", "a"}); err != nil {
			t.Fatal(err)
		}
		createChannel(t, e, o, "d", server)
		if got := order(t, e, o); !slices.Equal(got, []string{"c", "b", "a", "d"}) {
			t.Fatalf("order = %v", got)
		}
	})
}

// Resetting the channels forgets the owner's positions, the deployment
// channel's included (old ResetRow); other owners keep theirs.
func TestResetForgetsChannelPositions(t *testing.T) {
	t.Parallel()
	runCompat(t, defaultsCfg(), func(t *testing.T, e *compatEnv) {
		ctx := t.Context()
		alice, bob := positionsEnv(t, e), positionsEnv(t, e)
		for _, o := range []kernel.OwnerID{alice, bob} {
			if err := e.settings.ReorderChannels(ctx, o, []string{"c", "managed:aihubmix", "a", "b"}); err != nil {
				t.Fatal(err)
			}
		}
		if err := e.settings.ResetChannels(ctx, alice); err != nil {
			t.Fatal(err)
		}
		if got := order(t, e, alice); len(got) != 0 {
			t.Fatalf("alice %v", got)
		}
		if got := order(t, e, bob); !slices.Equal(got, []string{"c", "managed:aihubmix", "a", "b"}) {
			t.Fatalf("bob %v", got)
		}
	})
}

// The global order decides resolution for a model without its own
// priority.
func TestGlobalOrderResolves(t *testing.T) {
	t.Parallel()
	runCompat(t, noDefaults(), func(t *testing.T, e *compatEnv) {
		ctx, o := t.Context(), positionsEnv(t, e)
		m, _ := e.catalog.CreateModel(ctx, app.CreateModelInput{Scope: domain.OwnerScope(o), Key: "m", Name: "m"})
		for _, k := range []string{"a", "b", "c"} {
			ch, _ := e.settings.ChannelByKey(ctx, o, k)
			m = bind(t, e, o, m, ch.ID, "up-"+k)
		}
		if err := e.settings.ReorderChannels(ctx, o, []string{"c", "a", "b"}); err != nil {
			t.Fatal(err)
		}
		p, err := e.router.Preview(ctx, o, m.ID, "", "")
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, h := range p.Hops {
			got = append(got, h.Key)
		}
		if !slices.Equal(got, []string{"c", "a", "b"}) {
			t.Fatalf("hops = %v", got)
		}
	})
}
