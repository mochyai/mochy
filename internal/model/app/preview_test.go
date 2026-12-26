package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

// Several bindings at one location share one readiness check.
func TestPreviewChecksEachLocationOnce(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a", "b", "c", "d")
	e.onMachine("machine", "c", "d")
	e.sender.notOK = map[egress.Location]bool{egress.LocationMachine: true}
	if _, err := e.router.Preview(t.Context(), owner, "m1", "", ""); err != nil {
		t.Fatal(err)
	}
	if e.sender.readies != 2 {
		t.Fatalf("Ready calls=%d, want one per distinct location", e.sender.readies)
	}
}

func TestPreviewBranchStickiness(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)

	t.Run("sticky fallback promoted with branch and unchanged without branch", func(t *testing.T) {
		e := newBindEnv(t, "a", "b", "c")
		clock := logicalclock.New(t0.Add(4 * time.Minute))
		e.router.opts.clock = clock
		e.routes.setState("a", domain.StateDisabled) // disabled hop ahead of candidates
		e.states.routes["b1"] = domain.RouteState{Model: "m1", Run: "run-0", Channel: ref("c"), ServedAt: t0}

		// Without branch: original order, no sticky flag.
		plain, err := e.router.Preview(t.Context(), owner, "m1", "", "")
		if err != nil {
			t.Fatal(err)
		}
		if len(plain.Candidates) != 2 || plain.Candidates[0].Channel != "b" || plain.Candidates[1].Channel != "c" {
			t.Fatalf("plain candidates = %+v", plain.Candidates)
		}
		if len(plain.Hops) != 3 || plain.Hops[0].Channel != "a" || plain.Hops[1].Channel != "b" || plain.Hops[2].Channel != "c" || plain.Hops[2].Sticky || plain.Hops[2].StickyExpiresInMs != 0 {
			t.Fatalf("plain hops = %+v", plain.Hops)
		}

		// With branch inside TTL: c (the 2nd available hop, index 2 in Hops) moves to index 0 with Sticky=true and remaining ms.
		sticky, err := e.router.Preview(t.Context(), owner, "m1", "b1", "")
		if err != nil {
			t.Fatal(err)
		}
		if len(sticky.Candidates) != 2 || sticky.Candidates[0].Channel != "c" || sticky.Candidates[1].Channel != "b" {
			t.Fatalf("sticky candidates = %+v", sticky.Candidates)
		}
		if len(sticky.Hops) != 3 || sticky.Hops[0].Channel != "c" || !sticky.Hops[0].Sticky || sticky.Hops[0].StickyExpiresInMs != 60000 ||
			sticky.Hops[1].Channel != "a" || sticky.Hops[1].StickyExpiresInMs != 0 ||
			sticky.Hops[2].Channel != "b" || sticky.Hops[2].Sticky || sticky.Hops[2].StickyExpiresInMs != 0 {
			t.Fatalf("sticky hops = %+v", sticky.Hops)
		}

		// Sub-millisecond remaining rounds up to 1ms.
		clock.AdvanceTo(t0.Add(5*time.Minute - 100*time.Microsecond))
		almostExpired, err := e.router.Preview(t.Context(), owner, "m1", "b1", "")
		if err != nil {
			t.Fatal(err)
		}
		if !almostExpired.Hops[0].Sticky || almostExpired.Hops[0].StickyExpiresInMs != 1 {
			t.Fatalf("almost expired hop = %+v, want Sticky=true StickyExpiresInMs=1", almostExpired.Hops[0])
		}

		// Past TTL: falls back to original order without Sticky or StickyExpiresInMs.
		clock.AdvanceTo(t0.Add(5 * time.Minute))
		expired, err := e.router.Preview(t.Context(), owner, "m1", "b1", "")
		if err != nil {
			t.Fatal(err)
		}
		if expired.Candidates[0].Channel != "b" || expired.Hops[0].Channel != "a" || expired.Hops[2].Sticky || expired.Hops[2].StickyExpiresInMs != 0 {
			t.Fatalf("expired preview = %+v", expired)
		}
	})

	t.Run("offline machine ahead keeps switch preview until machine returns", func(t *testing.T) {
		e := newBindEnv(t, "pc", "srv")
		e.onMachine("m-1", "pc")
		e.sender.notOK = map[egress.Location]bool{egress.LocationMachine: true}
		clock := logicalclock.New(t0.Add(2 * time.Minute))
		e.router.opts.clock = clock
		e.states.routes["b1"] = domain.RouteState{Model: "m1", Run: "run-0", Channel: ref("srv"), ServedAt: t0}

		// While pc is still offline, srv is candidate[0] (st.At == 0): keep pc first so UI describes the switch.
		offline, err := e.router.Preview(t.Context(), owner, "m1", "b1", "")
		if err != nil {
			t.Fatal(err)
		}
		if len(offline.Hops) != 2 || offline.Hops[0].Channel != "pc" || offline.Hops[0].Available ||
			offline.Hops[1].Channel != "srv" || !offline.Hops[1].Available || offline.Hops[1].Sticky || offline.Hops[1].StickyExpiresInMs != 0 {
			t.Fatalf("offline preview hops = %+v", offline.Hops)
		}

		// Once pc comes back online within TTL, srv is candidate[1] (st.At == 1): promote srv with Sticky=true and remaining ms.
		e.sender.notOK[egress.LocationMachine] = false
		back, err := e.router.Preview(t.Context(), owner, "m1", "b1", "")
		if err != nil {
			t.Fatal(err)
		}
		if len(back.Hops) != 2 || back.Hops[0].Channel != "srv" || !back.Hops[0].Sticky || back.Hops[0].StickyExpiresInMs != 180000 ||
			back.Hops[1].Channel != "pc" || back.Hops[1].Sticky || back.Hops[1].StickyExpiresInMs != 0 || back.Candidates[0].Channel != "srv" {
			t.Fatalf("online-again preview = %+v", back)
		}
	})

	t.Run("manual mode promotes recorded channel without Sticky flag", func(t *testing.T) {
		e := newBindEnv(t, "a", "b")
		e.manual()
		e.router.opts.clock = logicalclock.New(t0.Add(time.Hour))
		e.states.routes["b1"] = domain.RouteState{Model: "m1", Run: "run-0", Channel: ref("b")}

		p, err := e.router.Preview(t.Context(), owner, "m1", "b1", "")
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Hops) != 2 || p.Hops[0].Channel != "b" || p.Hops[0].Sticky || p.Hops[0].StickyExpiresInMs != 0 || p.Candidates[0].Channel != "b" {
			t.Fatalf("manual preview = %+v", p)
		}
	})
}

func TestCredentialsDispatch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	sealed, env := keyring{"k": true}, keyring{"": true}
	c := NewCredentials(sealed, env, nil, nil)
	s, err := c.Resolve(ctx, domain.Binding{}, domain.CredentialRef{Kind: domain.RefSealed, KeyID: "k", Payload: []byte("s")})
	if err != nil || s.Reveal() != "s" {
		t.Fatalf("sealed: %v", err)
	}
	s, err = c.Resolve(ctx, domain.Binding{}, domain.CredentialRef{Kind: domain.RefEnv, Payload: []byte("e")})
	if err != nil || s.Reveal() != "e" {
		t.Fatalf("env: %v", err)
	}
	if _, err := c.Resolve(ctx, domain.Binding{}, domain.CredentialRef{Kind: "vault"}); !errors.Is(err, ErrUnsupportedRef) {
		t.Fatalf("unknown kind: %v", err)
	}
	withDeploy := NewCredentials(sealed, env, system(t, "sk-d"), nil)
	s, err = withDeploy.Resolve(ctx, domain.Binding{}, domain.DeployCredential("managed:official").Ref)
	if err != nil || s.Reveal() != "sk-d" {
		t.Fatalf("deploy: %v", err)
	}
	noEnv := NewCredentials(sealed, nil, nil, nil)
	if _, err := noEnv.Resolve(ctx, domain.Binding{}, domain.CredentialRef{Kind: domain.RefEnv}); !errors.Is(err, ErrUnsupportedRef) {
		t.Fatalf("no env provider: %v", err)
	}
	if _, err := noEnv.Resolve(ctx, domain.Binding{}, domain.DeployCredential("official").Ref); !errors.Is(err, ErrUnsupportedRef) {
		t.Fatalf("no deploy provider: %v", err)
	}
	if _, err := noEnv.Seal(ctx, domain.Binding{}, kernel.NewSecret("x")); !errors.Is(err, ErrUnsupportedRef) {
		t.Fatalf("no sealer: %v", err)
	}
}
