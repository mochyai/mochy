package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	usageapp "github.com/mochyai/mochy/internal/usage/app"
	usagedata "github.com/mochyai/mochy/internal/usage/data"
	usagedomain "github.com/mochyai/mochy/internal/usage/domain"
)

func TestOfficialChannelModelDetailsResponse(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)

	sys, err := app.NewSystemChannels([]app.SystemChannel{
		{
			ID:    "official",
			Name:  "Official Channel",
			Label: "Official",
			Models: []app.SystemListing{
				{
					Model:    "model-fast",
					Upstream: "internal-fast-alias",
					Price:    app.Price{Input: 1.2, Cached: 0.3, CacheWrite: 1.5, Output: 4.8},
					SourceOrder: []domain.BindingRef{
						{Channel: "src-a", Upstream: "secret-upstream-fast"},
					},
				},
				{
					Model:    "model-idle",
					Upstream: "internal-idle-alias",
					Price:    app.Price{Input: 0.5, Cached: 0.1, Output: 2.0},
				},
			},
			Sources: []app.SystemChannel{
				{
					ID:      "src-a",
					Name:    "Private Source A",
					Format:  domain.FormatOpenAI,
					BaseURL: "https://internal-secret-source.example/v1",
					Key:     kernel.NewSecret("sk-super-secret-deployment-key"),
					Models: []app.SystemListing{
						{Model: "internal-fast-alias", Upstream: "secret-upstream-fast"},
						{Model: "internal-idle-alias", Upstream: "secret-upstream-idle"},
					},
				},
			},
		},
		{
			ID:      "direct",
			Name:    "Direct Channel",
			Format:  domain.FormatOpenAI,
			BaseURL: "https://direct-secret-host.example/v1",
			Key:     kernel.NewSecret("sk-direct-secret-key"),
			Models: []app.SystemListing{
				{Model: "model-dup", Upstream: "up-dup-1", Price: app.Price{Input: 2.0, Cached: 0.5, Output: 6.0}},
				{Model: "model-dup", Upstream: "up-dup-2", Price: app.Price{Input: 9.0, Output: 9.0}},
			},
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	ttft1, ttft2, ttft3 := int64(120), int64(300), int64(180)
	sys.RecordSuccess("managed:official", "model-fast", now.Add(-10*time.Minute), &ttft1)
	sys.RecordSuccess("managed:official", "model-fast", now.Add(-5*time.Minute), &ttft2)
	sys.RecordSuccess("managed:official", "model-fast", now.Add(-1*time.Minute), &ttft3)
	// Expired sample must be excluded from both counts and median.
	stale := int64(9999)
	sys.RecordSuccess("managed:official", "model-fast", now.Add(-2*time.Hour), &stale)

	sys.RecordFailure("managed:direct", "model-dup", now.Add(-2*time.Minute))
	sys.RecordFailure("managed:direct", "model-dup", now.Add(-1*time.Minute))

	f := newFakes()
	f.services.Settings = app.NewSettings(f.settings,
		app.WithCatalog(f.services.Catalog),
		app.WithSystem(sys),
		app.WithClock(fixedClock{now: now}),
	)

	w := do(t, f.handler(), alice, "GET", "/channels/official", "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET /channels/official = %d %s", w.Code, w.Body.String())
	}

	raw := w.Body.String()
	for _, forbidden := range []string{
		"internal-secret-source.example",
		"direct-secret-host.example",
		"sk-super-secret-deployment-key",
		"sk-direct-secret-key",
		"src-a",
		"Private Source A",
		"secret-upstream-fast",
		"secret-upstream-idle",
		"internal-fast-alias",
		"internal-idle-alias",
		"up-dup-1",
		"up-dup-2",
		`"sources"`,
		`"source_order"`,
	} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("response leaked internal field %q: %s", forbidden, raw)
		}
	}

	var payload struct {
		Channels []map[string]any `json:"channels"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
		t.Fatalf("unmarshal raw payload: %v", err)
	}
	if len(payload.Channels) != 2 {
		t.Fatalf("channels len = %d, want 2", len(payload.Channels))
	}

	// Verify omitempty behavior on raw JSON maps.
	offDetails := payload.Channels[0]["model_details"].([]any)
	if len(offDetails) != 2 {
		t.Fatalf("official model_details len = %d, want 2", len(offDetails))
	}
	fastPrice := offDetails[0].(map[string]any)["price"].(map[string]any)
	if _, ok := fastPrice["cache_write"]; !ok {
		t.Fatalf("expected cache_write when non-zero: %v", fastPrice)
	}
	idleEntry := offDetails[1].(map[string]any)
	idlePrice := idleEntry["price"].(map[string]any)
	if _, ok := idlePrice["cache_write"]; ok {
		t.Fatalf("expected cache_write omitted when zero: %v", idlePrice)
	}
	idleHealth := idleEntry["health"].(map[string]any)
	if _, ok := idleHealth["median_ttft_ms"]; ok {
		t.Fatalf("expected median_ttft_ms omitted when nil: %v", idleHealth)
	}
	if _, ok := idleHealth["buckets"]; ok {
		t.Fatalf("expected buckets omitted when all 24h idle: %v", idleHealth)
	}

	// Verify typed decoding matches expected fields and backward-compatible models array.
	var typed struct {
		Channels []officialChannelJSON `json:"channels"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &typed); err != nil {
		t.Fatalf("unmarshal typed payload: %v", err)
	}

	ch0 := typed.Channels[0]
	if ch0.ID != "managed:official" || ch0.Name != "Official Channel" || ch0.Label != "Official" {
		t.Fatalf("ch0 header = %+v", ch0)
	}
	if len(ch0.Models) != 2 || ch0.Models[0] != "model-fast" || ch0.Models[1] != "model-idle" {
		t.Fatalf("ch0 models = %v", ch0.Models)
	}
	if len(ch0.ModelDetails) != 2 {
		t.Fatalf("ch0 model_details = %+v", ch0.ModelDetails)
	}
	fast := ch0.ModelDetails[0]
	if fast.ID != "model-fast" ||
		!reflect.DeepEqual(fast.Price, officialModelPriceJSON{Input: 1.2, Cached: 0.3, CacheWrite: 1.5, Output: 4.8}) ||
		fast.Health.Status != "healthy" || fast.Health.Total != 3 || fast.Health.Succeeded != 3 || fast.Health.Failed != 0 ||
		fast.Health.MedianTTFTMs == nil || *fast.Health.MedianTTFTMs != 180 ||
		len(fast.Health.Buckets) != 24 ||
		fast.Health.Buckets[21].Status != "healthy" || fast.Health.Buckets[21].Total != 1 ||
		fast.Health.Buckets[22].Status != "healthy" || fast.Health.Buckets[22].Total != 3 {
		t.Fatalf("fast detail = %+v", fast)
	}
	idle := ch0.ModelDetails[1]
	if idle.ID != "model-idle" ||
		!reflect.DeepEqual(idle.Price, officialModelPriceJSON{Input: 0.5, Cached: 0.1, Output: 2.0}) ||
		idle.Health.Status != "idle" || idle.Health.Total != 0 || idle.Health.MedianTTFTMs != nil {
		t.Fatalf("idle detail = %+v", idle)
	}

	ch1 := typed.Channels[1]
	if len(ch1.Models) != 2 || ch1.Models[0] != "model-dup" || ch1.Models[1] != "model-dup" {
		t.Fatalf("ch1 models should remain intact: %v", ch1.Models)
	}
	if len(ch1.ModelDetails) != 1 {
		t.Fatalf("ch1 model_details should deduplicate by model key: %+v", ch1.ModelDetails)
	}
	dup := ch1.ModelDetails[0]
	if dup.ID != "model-dup" ||
		!reflect.DeepEqual(dup.Price, officialModelPriceJSON{Input: 2.0, Cached: 0.5, Output: 6.0}) ||
		dup.Health.Status != "unavailable" || dup.Health.Total != 2 || dup.Health.Failed != 2 || dup.Health.MedianTTFTMs != nil {
		t.Fatalf("dup detail = %+v", dup)
	}
}

func TestOfficialChannelModelDetailsTieredAndSearchPricing(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 7, 1, 2, 30, 0, 0, time.UTC)

	sys, err := app.NewSystemChannels([]app.SystemChannel{
		{
			ID:       "tiered",
			Name:     "Tiered Channel",
			Currency: "USD",
			Format:   domain.FormatOpenAI,
			BaseURL:  "https://tiered.example/v1",
			Key:      kernel.NewSecret("sk-tiered"),
			Models: []app.SystemListing{
				{
					Model: "model-rich",
					Price: app.Price{
						Input:      2.0,
						Cached:     0.2,
						CacheWrite: 2.5,
						Output:     10.0,
						Search:     0.012,
						Tiers: []app.PriceTier{
							{AboveTokens: 100_000, Input: 4.0, Cached: 0.4, CacheWrite: 5.0, Output: 15.0},
						},
					},
				},
				{
					Model: "model-plain",
					Price: app.Price{Input: 1.0, Cached: 0.1, Output: 4.0},
				},
			},
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	f := newFakes()
	f.services.Settings = app.NewSettings(f.settings,
		app.WithCatalog(f.services.Catalog),
		app.WithSystem(sys),
		app.WithClock(fixedClock{now: now}),
	)

	w := do(t, f.handler(), alice, "GET", "/channels/official", "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET /channels/official = %d %s", w.Code, w.Body.String())
	}

	// Verify omitempty on plain model.
	var raw struct {
		Channels []struct {
			ModelDetails []map[string]any `json:"model_details"`
		} `json:"channels"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	plainPrice := raw.Channels[0].ModelDetails[1]["price"].(map[string]any)
	for _, key := range []string{"search", "tiers"} {
		if _, exists := plainPrice[key]; exists {
			t.Fatalf("plain model unexpectedly emitted %q: %v", key, plainPrice)
		}
	}

	var typed struct {
		Channels []officialChannelJSON `json:"channels"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &typed); err != nil {
		t.Fatal(err)
	}
	rich := typed.Channels[0].ModelDetails[0].Price
	if rich.Input != 2.0 || rich.Output != 10.0 || rich.Search != 0.012 ||
		len(rich.Tiers) != 1 || rich.Tiers[0].AboveTokens != 100_000 || rich.Tiers[0].Input != 4.0 {
		t.Fatalf("tiered price = %+v", rich)
	}
}

func TestOfficialChannelsSharedPoolBalance(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	grant := 5.0
	sys, err := app.NewSystemChannels([]app.SystemChannel{
		{
			ID: "ch-a", Name: "Channel A", Currency: "USD",
			Format: domain.FormatOpenAI, BaseURL: "https://a.example/v1",
			Grant: &grant, CreditPool: "shared-pool",
			Models: []app.SystemListing{{Model: "m1"}},
		},
		{
			ID: "ch-b", Name: "Channel B", Currency: "USD",
			Format: domain.FormatOpenAI, BaseURL: "https://b.example/v1",
			Grant: &grant, CreditPool: "shared-pool",
			Models: []app.SystemListing{{Model: "m1"}},
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	matrix.One(t, []store.Migrations{usagedata.Migrations()}, func(t *testing.T, db store.DB) {
		credit := usageapp.NewCredit(usagedata.Bind, wallclock.Clock{})
		if err := db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
			_, err := credit.In(ctx, tx, usagedomain.CreditSpec{
				ID: "topup-1", Owner: alice.Owner, ChannelID: "managed:shared-pool",
				Amount: usagedomain.ToMicro(3.5), Grant: usagedomain.ToMicro(grant), Reason: "topup",
			})
			return err
		}); err != nil {
			t.Fatal(err)
		}

		// Gate hides ch-a for alice; ch-b still reports the shared pool balance (8.5).
		sys.SetGate(func(context.Context, kernel.OwnerID) (app.ChannelAccess, error) {
			return app.ChannelAccess{Allow: func(k string) bool { return k == "managed:ch-b" }}, nil
		})
		f := newFakes()
		f.services.Balance = usageapp.NewBalance(db, usagedata.Bind)
		f.services.Settings = app.NewSettings(f.settings,
			app.WithCatalog(f.services.Catalog),
			app.WithSystem(sys),
			app.WithClock(fixedClock{now: now}),
		)

		w := do(t, f.handler(), alice, "GET", "/channels/official", "")
		if w.Code != http.StatusOK {
			t.Fatalf("GET /channels/official = %d %s", w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "shared-pool") {
			t.Fatalf("response leaked internal balance pool key: %s", w.Body.String())
		}
		var typed struct {
			Channels []officialChannelJSON `json:"channels"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &typed); err != nil {
			t.Fatal(err)
		}
		if len(typed.Channels) != 1 || typed.Channels[0].ID != "managed:ch-b" ||
			typed.Channels[0].Balance == nil || *typed.Channels[0].Balance != 8.5 {
			t.Fatalf("official channels = %+v, want ch-b with balance 8.5", typed.Channels)
		}
	})
}
