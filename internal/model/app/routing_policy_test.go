package app

import (
	"errors"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
)

func TestRouterResolveWiresRoutingPolicy(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "own")
	userPolicy := domain.RoutingPolicy{
		StickyTTL:         10 * time.Minute,
		SlowTTFT:          15 * time.Second,
		SlowTTFTAuto:      true,
		FirstFrameTimeout: 90 * time.Second,
	}
	e.routes.policy = &userPolicy
	ch := e.routes.chans["own"]
	sticky, slow := 1800, 90 // slow == inherited hard timeout -> runtime normalizes slow to 0
	ch.Routing = domain.RoutingOverrides{StickyTTLSec: &sticky, SlowTTFTSec: &slow}
	e.routes.chans["own"] = ch

	list := []SystemListing{{Model: "m1"}}
	group := SystemChannel{
		ID:     "public",
		Models: list,
		Sources: []SystemChannel{{
			ID: "s1", Format: domain.FormatOpenAI, BaseURL: "https://s1.example",
			Key: kernel.NewSecret("k"), Models: list,
		}},
	}
	sys, err := NewSystemChannels([]SystemChannel{group}, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, e.images, e.usage.log(), true, WithSystem(sys), noBackoff)
	e.routes.order = []domain.ChannelID{"managed:public", "own"}

	route, _, _, _, _, err := e.router.resolve(t.Context(), owner, "m1", "", "", false)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if len(route.Candidates) != 2 {
		t.Fatalf("candidates = %d, want 2", len(route.Candidates))
	}

	// Aggregate public candidate receives userPolicy directly.
	if got := route.Candidates[0].Policy; got != userPolicy {
		t.Fatalf("aggregate policy = %+v, want %+v", got, userPolicy)
	}

	// Direct candidate merges per-channel overrides and normalizes SlowTTFT >= FirstFrameTimeout to 0.
	wantOwn := domain.RoutingPolicy{
		StickyTTL:         30 * time.Minute,
		SlowTTFT:          0,
		SlowTTFTAuto:      true,
		FirstFrameTimeout: 90 * time.Second,
	}
	if got := route.Candidates[1].Policy; got != wantOwn {
		t.Fatalf("direct policy = %+v, want %+v", got, wantOwn)
	}
}

func TestSettingsRoutingPolicyValidation(t *testing.T) {
	t.Parallel()
	s := NewSettings(nil)
	if _, err := s.UpdateRoutingPolicy(t.Context(), owner, domain.RoutingOverrides{}); !errors.Is(err, domain.ErrInvalidRoutingPolicy) {
		t.Fatalf("empty patch: err = %v, want ErrInvalidRoutingPolicy", err)
	}
	bad := 10
	if _, err := s.UpdateRoutingPolicy(t.Context(), owner, domain.RoutingOverrides{StickyTTLSec: &bad}); !errors.Is(err, domain.ErrInvalidRoutingPolicy) {
		t.Fatalf("out-of-range patch: err = %v, want ErrInvalidRoutingPolicy", err)
	}
}
