package wire

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/egress"
	egressdomain "github.com/mochyai/mochy/internal/egress/domain"
	hostdomain "github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	usagedomain "github.com/mochyai/mochy/internal/usage/domain"
)

func TestExtensionUsesServerEgress(t *testing.T) {
	matrix.One(t, Migrations(), func(t *testing.T, db store.DB) {
		plan := testPlan(t, hostdomain.BinaryServer, hostdomain.FormSingle, "")
		plan.Egress.BlockPrivateNetworks = true
		wantProxies := httpkit.TrustedProxies{netip.MustParsePrefix("10.0.0.0/8")}
		var (
			sender  egress.Sender
			proxies httpkit.TrustedProxies
		)
		opt := Options{
			TrustedProxies: wantProxies,
			Extension: Extension{Build: func(_ context.Context, d ExtensionDeps) (ExtensionRuntime, error) {
				sender = d.Sender
				proxies = d.TrustedProxies
				return ExtensionRuntime{}, nil
			}},
		}
		s, err := buildStack(t.Context(), db, testKeys(t), plan, catalogWith(nil), opt, "", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer s.releaseBlob()
		if sender == nil {
			t.Fatal("missing server sender")
		}
		if len(proxies) != 1 || proxies[0] != wantProxies[0] {
			t.Fatalf("extension trusted proxies = %v, want %v", proxies, wantProxies)
		}
		req := egress.Request{Method: http.MethodGet, URL: "http://127.0.0.1/"}
		if _, err := sender.Send(t.Context(), egress.Target{Location: egress.LocationMachine, Machine: "m"}, req); !errors.Is(err, egressdomain.ErrLocationInvalid) {
			t.Fatalf("extension should have no machine transport: %v", err)
		}
		if _, err := sender.Send(t.Context(), egress.Target{Location: egress.LocationServer}, req); !errors.Is(err, egressdomain.ErrPrivateNetworkBlocked) {
			t.Fatalf("server policy: %v", err)
		}
	})
}

func TestExtensionChannelAccessSeams(t *testing.T) {
	matrix.One(t, Migrations(), func(t *testing.T, db store.DB) {
		plan := testPlan(t, hostdomain.BinaryServer, hostdomain.FormSingle, "")
		var (
			depKeys       []string
			depMetered    []string
			depCurrencies map[string]string
			depBalances   map[string]string
			gotTZ         bool
			gotCredited   bool
		)
		grant := 2.0
		opt := Options{
			Deploy: &DeployConfig{
				Channels: []DeployChannel{
					{ID: "free", Format: "openai", BaseURL: "https://free.example/v1", Currency: "USD", Grant: &grant, CreditPool: "shared", Models: []DeployBinding{{ID: "chat"}}},
					{ID: "alt", Format: "openai", BaseURL: "https://alt.example/v1", Currency: "USD", Grant: &grant, CreditPool: "shared", Models: []DeployBinding{{ID: "chat"}}},
				},
			},
			Extension: Extension{Build: func(_ context.Context, d ExtensionDeps) (ExtensionRuntime, error) {
				depKeys = d.DeploymentChannels
				for id := range d.Channels {
					depMetered = append(depMetered, id)
				}
				depCurrencies = d.ChannelCurrencies
				depBalances = d.ChannelBalances
				gotTZ = d.AccountTimeZone != nil
				gotCredited = d.PositiveCreditedChannels != nil
				return ExtensionRuntime{
					ChannelGate: func(_ context.Context, owner kernel.OwnerID) (modelapp.ChannelAccess, error) {
						return modelapp.ChannelAccess{Allow: func(k string) bool { return owner == "allowed" && k == "managed:free" }}, nil
					},
					OnTimeZoneChanged: func(context.Context, store.Tx, kernel.OwnerID, string) error { return nil },
					WrapAuthed: func(next http.Handler) http.Handler {
						return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
							next.ServeHTTP(w, r)
						})
					},
				}, nil
			}},
		}
		s, err := buildStack(t.Context(), db, testKeys(t), plan, catalogWith(nil), opt, "", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer s.releaseBlob()
		if !slices.Equal(depKeys, []string{"managed:free", "managed:alt"}) ||
			!slices.Equal(depMetered, []string{"managed:free", "managed:alt"}) ||
			len(depCurrencies) != 2 || depCurrencies["managed:free"] != "USD" || depCurrencies["managed:alt"] != "USD" ||
			len(depBalances) != 2 || depBalances["managed:free"] != "managed:shared" || depBalances["managed:alt"] != "managed:shared" ||
			!gotTZ || !gotCredited {
			t.Fatalf("deps = keys:%v metered:%v currencies:%v balances:%v tz:%v credited:%v", depKeys, depMetered, depCurrencies, depBalances, gotTZ, gotCredited)
		}
		if off, err := s.Model.Settings.OfficialChannels(t.Context(), "blocked"); err != nil || len(off) != 0 {
			t.Fatalf("blocked official channels = %+v, %v", off, err)
		}
		if off, err := s.Model.Settings.OfficialChannels(t.Context(), "allowed"); err != nil || len(off) != 1 || off[0].Currency != "USD" {
			t.Fatalf("allowed official channels = %+v, %v", off, err)
		}
		// WrapAuthed preserving ResponseWriter keeps http.Flusher intact.
		wrapped := s.extension.WrapAuthed(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if _, ok := w.(http.Flusher); !ok {
				t.Error("expected ResponseWriter to keep http.Flusher")
			}
		}))
		wrapped.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	})
}

func TestExtensionListingPoliciesSeam(t *testing.T) {
	matrix.One(t, Migrations(), func(t *testing.T, db store.DB) {
		plan := testPlan(t, hostdomain.BinaryServer, hostdomain.FormSingle, "")
		var gotListings []modelapp.DeploymentListing
		opt := Options{
			Deploy: &DeployConfig{
				Channels: []DeployChannel{
					{
						ID:       "pub",
						Currency: "USD",
						Models: []DeployBinding{{
							ID:          "m1",
							Input:       2.0,
							Output:      10.0,
							SourceOrder: []modeldomain.BindingRef{{Channel: "s1"}, {Channel: "s2"}},
						}},
						Sources: []DeployChannel{
							{ID: "s1", Format: "openai", BaseURL: "https://s1.example/v1", Key: kernel.NewSecret("k1"), Models: []DeployBinding{{ID: "m1"}}},
							{ID: "s2", Format: "openai", BaseURL: "https://s2.example/v1", Key: kernel.NewSecret("k2"), Models: []DeployBinding{{ID: "m1"}}},
						},
					},
				},
			},
			Extension: Extension{Build: func(_ context.Context, d ExtensionDeps) (ExtensionRuntime, error) {
				gotListings = d.DeploymentListings
				swapped, err := d.ResolveSourceOrder("managed:pub", "m1", []modeldomain.BindingRef{{Channel: "s2"}, {Channel: "s1"}})
				if err != nil {
					return ExtensionRuntime{}, err
				}
				return ExtensionRuntime{
					ListingPolicies: map[modelapp.ChannelModelBinding]modelapp.ListingPolicy{
						gotListings[0].Binding: {
							PriceAt: func(time.Time) modelapp.Price {
								return modelapp.Price{Input: 1.0, Output: 5.0}
							},
							SourceOrderAt: func(time.Time) ([]modeldomain.BindingRef, time.Time) {
								return swapped, time.Time{}
							},
						},
					},
				}, nil
			}},
		}
		s, err := buildStack(t.Context(), db, testKeys(t), plan, catalogWith(nil), opt, "", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer s.releaseBlob()
		if len(gotListings) != 1 || !gotListings[0].Aggregate || gotListings[0].Price.Input != 2.0 {
			t.Fatalf("DeploymentListings = %+v", gotListings)
		}
		p, _ := s.Model.System.Terms("managed:pub", "m1", "m1", time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC))
		if p.Input != usagedomain.ToMicro(1.0) || p.Output != usagedomain.ToMicro(5.0) {
			t.Fatalf("dynamic Terms = %+v, want 1.0/5.0", p)
		}
	})
}
