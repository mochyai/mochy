package app

import (
	"errors"
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	usageapp "github.com/mochyai/mochy/internal/usage/app"
	usagedata "github.com/mochyai/mochy/internal/usage/data"
	usagedomain "github.com/mochyai/mochy/internal/usage/domain"
)

func TestMeteredChannelsPreserveOrderAndZeroGrant(t *testing.T) {
	system, err := NewSystemChannels([]SystemChannel{
		{ID: "second", Format: domain.FormatOpenAI, BaseURL: "https://example.invalid", Grant: new(0.0)},
		{ID: "free", Format: domain.FormatOpenAI, BaseURL: "https://example.invalid"},
		{ID: "first", Format: domain.FormatOpenAI, BaseURL: "https://example.invalid", Grant: new(2.0)},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var channels MeteredChannels = system.Metered
	var ids []string
	for id := range channels {
		ids = append(ids, id)
	}
	if !slices.Equal(ids, []string{"managed:second", "managed:first"}) {
		t.Fatal(ids)
	}
	if v, ok := channels.Grant("managed:second"); !ok || v != 0 {
		t.Fatal(v, ok)
	}
	if v, ok := channels.Grant("managed:first"); !ok || v != 2000000 {
		t.Fatal(v, ok)
	}
	if _, ok := channels.Grant("managed:free"); ok {
		t.Fatal("unmetered channel has a grant")
	}
	var empty MeteredChannels
	if _, ok := empty.Grant("managed:first"); ok {
		t.Fatal("nil channels has a grant")
	}
}

func TestMeteredChannelsAndManualCreditPoolMapping(t *testing.T) {
	system, err := NewSystemChannels([]SystemChannel{
		{ID: "a", Format: domain.FormatOpenAI, BaseURL: "https://example.invalid", Grant: new(1.0), CreditPool: "shared"},
		{ID: "b", Format: domain.FormatOpenAI, BaseURL: "https://example.invalid", Grant: new(1.0), CreditPool: "shared"},
		{ID: "solo", Format: domain.FormatOpenAI, BaseURL: "https://example.invalid", Grant: new(2.0)},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var channels MeteredChannels = system.Metered
	var ids []string
	for id := range channels {
		ids = append(ids, id)
	}
	if !slices.Equal(ids, []string{"managed:a", "managed:b", "managed:solo"}) {
		t.Fatalf("metered order = %v", ids)
	}
	for _, id := range []string{"managed:a", "managed:b"} {
		if g, ok := channels.Grant(id); !ok || g != 1_000_000 {
			t.Fatalf("Grant(%q) = (%d, %v), want (1000000, true)", id, g, ok)
		}
	}
	if _, ok := channels.Grant("managed:shared"); ok {
		t.Fatal("synthetic pool key must not appear in Metered")
	}

	matrix.One(t, []store.Migrations{usagedata.Migrations()}, func(t *testing.T, db store.DB) {
		mc := ManualCredit{
			DB:          db,
			Channels:    system.Metered,
			BalanceKeys: system.BalanceKeys(),
			Ledger:      usageapp.NewCredit(usagedata.Bind, wallclock.Clock{}),
		}
		// Crediting managed:a lands on managed:shared.
		res1, err := mc.Apply(t.Context(), usagedomain.CreditSpec{
			ID: "c1", Owner: "u1", ChannelID: "managed:a", Amount: 500_000, Reason: "topup",
		})
		if err != nil || !res1.Applied || res1.Balance != 1_500_000 {
			t.Fatalf("credit via ch-a = %+v, err=%v", res1, err)
		}
		// Crediting managed:b lands on the same managed:shared balance.
		res2, err := mc.Apply(t.Context(), usagedomain.CreditSpec{
			ID: "c2", Owner: "u1", ChannelID: "managed:b", Amount: 250_000, Reason: "topup",
		})
		if err != nil || !res2.Applied || res2.Balance != 1_750_000 {
			t.Fatalf("credit via ch-b = %+v, err=%v", res2, err)
		}
		// Synthetic pool key is not a real deployment channel and is rejected.
		if _, err := mc.Apply(t.Context(), usagedomain.CreditSpec{
			ID: "c3", Owner: "u1", ChannelID: "managed:shared", Amount: 50_000, Reason: "topup",
		}); !errors.Is(err, domain.ErrNoBalance) {
			t.Fatalf("synthetic pool channel err = %v, want ErrNoBalance", err)
		}
		// Unknown channel is rejected with ErrNoBalance.
		if _, err := mc.Apply(t.Context(), usagedomain.CreditSpec{
			ID: "c4", Owner: "u1", ChannelID: "managed:unknown", Amount: 1, Reason: "topup",
		}); !errors.Is(err, domain.ErrNoBalance) {
			t.Fatalf("unknown channel err = %v, want ErrNoBalance", err)
		}
		// Verify the stored balance sits on managed:shared, not managed:a.
		bal, err := usageapp.NewBalance(db, usagedata.Bind).Do(t.Context(), "u1", "managed:shared", 0)
		if err != nil || bal != 1_750_000 {
			t.Fatalf("pool balance = %d, err=%v", bal, err)
		}
	})
}
