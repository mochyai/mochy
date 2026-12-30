package data_test

import (
	"context"
	"fmt"
	"math"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/usage/app"
	usagedata "github.com/mochyai/mochy/internal/usage/data"
	"github.com/mochyai/mochy/internal/usage/domain"
)

// tenPerToken prices an input token at 10 micro-credits.
var tenPerToken = domain.Price{Input: 10 * domain.MicroCredits}

func balance(t *testing.T, db store.DB, owner, channel string, grant int64) int64 {
	t.Helper()
	b, err := app.NewBalance(db, usagedata.Bind).Do(t.Context(), kernel.OwnerID(owner), channel, grant)
	must(t, "balance", err)
	return b
}

// charged begins and finishes one request of owner on channel at price
// with in input tokens, metered with grant when grant is not nil.
func charged(t *testing.T, u useCases, ref kernel.LeaseRef, id, owner, channel string, price domain.Price,
	in int64, grant *int64) error {
	t.Helper()
	a := attr(owner, ref)
	a.ChannelID, a.Price = channel, price
	b := app.BeginInput{RequestID: domain.RequestID(id), Lease: ref, Attribution: a}
	if grant != nil {
		b.Metered = &app.Metered{Grant: *grant}
	}
	if err := u.begin.Do(t.Context(), b); err != nil {
		return err
	}
	return u.finish.Do(t.Context(), app.FinishInput{RequestID: b.RequestID, Usage: known(in, 0)})
}

// Ports old TestCreditLedgerChargesThroughUsageEvents: the first read
// grants the balance and later reads keep what was charged, whatever grant
// they carry. A finished request's charge comes off the balance on its own
// channel only, in the Tx that records it; without a balance there is
// nothing to take off, and a request without a price takes nothing.
func testBalanceChargesThroughRecords(t *testing.T, db store.DB) {
	u := wire(db)
	ref := acquire(t, db, "bal/lease")
	if b := balance(t, db, "o-bal", "managed:ds", 10_000); b != 10_000 {
		t.Fatalf("first read %d", b)
	}
	must(t, "charge", charged(t, u, ref, "bal-1", "o-bal", "managed:ds", tenPerToken, 300, nil))
	must(t, "no balance yet", charged(t, u, ref, "bal-2", "o-bal-2", "managed:ds", tenPerToken, 1, nil))
	must(t, "no price", charged(t, u, ref, "bal-3", "o-bal", "managed:ds", domain.Price{}, 500, nil))
	must(t, "other channel", charged(t, u, ref, "bal-4", "o-bal", "managed:other", tenPerToken, 7, nil))
	if b := balance(t, db, "o-bal", "managed:ds", 99_999); b != 7_000 {
		t.Fatalf("second read %d", b)
	}
	if b := balance(t, db, "o-bal-2", "managed:ds", 5); b != 5 {
		t.Fatalf("other owner %d", b)
	}
	rec, _ := get(t, db, "bal-1")
	if a := rec.Attribution(); !a.Price.Equal(tenPerToken) {
		t.Fatalf("price %+v not frozen in the record", a.Price)
	}
}

// Ports old TestCreditLedgerConcurrency: concurrent first reads all read
// the one granted balance, and concurrent charges all land.
func testBalanceConcurrency(t *testing.T, db store.DB) {
	u := wire(db)
	ref := acquire(t, db, "balc/lease")
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if b, err := app.NewBalance(db, usagedata.Bind).Do(t.Context(), "o-balc", "managed:ds", 1_000); err != nil || b != 1_000 {
				t.Errorf("first use %d, %v", b, err)
			}
		})
	}
	wg.Wait()
	grant := int64(1_000)
	for i := range 20 {
		wg.Go(func() {
			if err := charged(t, u, ref, fmt.Sprintf("balc-%d", i), "o-balc", "managed:ds", tenPerToken, 1, &grant); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if b := balance(t, db, "o-balc", "managed:ds", 0); b != 800 {
		t.Fatalf("balance %d", b)
	}
}

// A metered request is admitted on a balance above zero and refused on
// one at or below it, before anything is written: the refused Begin leaves
// no record and no view row. The admitted one is charged in full, so the
// balance goes below zero by at most what the requests in flight cost.
func testBalanceAdmission(t *testing.T, db store.DB) {
	u := wire(db)
	ref := acquire(t, db, "adm/lease")
	grant := int64(15)
	for i := range 3 {
		a := attr("o-adm", ref)
		a.ChannelID, a.Price = "managed:ds", tenPerToken
		must(t, "admitted in flight", u.begin.Do(t.Context(), app.BeginInput{RequestID: domain.RequestID(fmt.Sprintf("adm-%d", i)),
			Lease: ref, Attribution: a, Metered: &app.Metered{Grant: grant}}))
	}
	for i := range 3 {
		must(t, "finish", u.finish.Do(t.Context(), app.FinishInput{RequestID: domain.RequestID(fmt.Sprintf("adm-%d", i)),
			Usage: known(1, 0)}))
	}
	if b := balance(t, db, "o-adm", "managed:ds", grant); b != 15-3*10 {
		t.Fatalf("balance %d: each request in flight was admitted and charged in full", b)
	}
	before := hourly(t, u.st, "o-adm")
	err := charged(t, u, ref, "adm-refused", "o-adm", "managed:ds", tenPerToken, 1, &grant)
	wantErr(t, "spent", err, domain.ErrCreditsExhausted)
	if rec, _ := get(t, db, "adm-refused"); rec != nil {
		t.Fatalf("refused request recorded: %+v", rec.Snapshot())
	}
	if after := hourly(t, u.st, "o-adm"); len(after) != len(before) || after[0] != before[0] {
		t.Fatalf("refused request touched the views: %+v", after)
	}
	zero := int64(0)
	wantErr(t, "no grant", charged(t, u, ref, "adm-zero", "o-adm-zero", "managed:ds", tenPerToken, 1, &zero),
		domain.ErrCreditsExhausted)
}

// A request interrupted by a takeover has no usage and is charged nothing;
// its late Finish brings the usage and is charged: the upstream was paid.
func testBalanceLateFinishCharged(t *testing.T, db store.DB) {
	u := wire(db)
	ref := acquire(t, db, "late/lease")
	grant := int64(1_000)
	a := attr("o-late", ref)
	a.ChannelID, a.Price = "managed:ds", tenPerToken
	must(t, "begin", u.begin.Do(t.Context(), app.BeginInput{RequestID: "late-1", Lease: ref, Attribution: a,
		Metered: &app.Metered{Grant: grant}}))
	steal(t, db, "late/lease")
	must(t, "interrupt", inTx(t, db, func(ctx context.Context, r app.Repos) error {
		return app.NewMarkInterrupted().Do(ctx, r, ref, t0)
	}))
	if b := balance(t, db, "o-late", "managed:ds", grant); b != 1_000 {
		t.Fatalf("interrupted charged: %d", b)
	}
	must(t, "late finish", u.finish.Do(t.Context(), app.FinishInput{RequestID: "late-1", Usage: known(4, 0)}))
	if b := balance(t, db, "o-late", "managed:ds", grant); b != 1_000-40 {
		t.Fatalf("late finish charged %d", 1_000-b)
	}
}

// A count no model can have is refused before anything is written, on both
// engines: the record stays open at its version, the views and the balance
// keep their values (a wrapped product would credit the owner), and the
// request is still settled by a sane late Finish after its interrupt.
func testBalanceImplausibleReportRefused(t *testing.T, db store.DB) {
	u := wire(db)
	ctx := t.Context()
	ref := acquire(t, db, "implausible/lease")
	grant := int64(1_000_000)
	a := attr("o-imp", ref)
	a.ChannelID = "managed:ds"
	a.Price = domain.Price{Input: 10_000 * domain.MicroCredits, Output: 10_000 * domain.MicroCredits}
	must(t, "begin", u.begin.Do(ctx, app.BeginInput{RequestID: "imp-1", Lease: ref, Attribution: a, Metered: &app.Metered{Grant: grant}}))
	rec, ver := get(t, db, "imp-1")
	before := hourly(t, u.st, "o-imp")
	for _, bad := range []domain.TokenUsage{
		{Known: true, Input: 1 << 62, Output: 1},
		{Known: true, Input: 1, Output: math.MaxInt64},
		{Known: true, Input: domain.MaxTokens + 1},
	} {
		wantErr(t, fmt.Sprintf("finish %+v", bad), u.finish.Do(ctx, app.FinishInput{RequestID: "imp-1", Usage: bad}), domain.ErrInvalidUsage)
		got, gotVer := get(t, db, "imp-1")
		sameSnap(t, "record after the refusal", got.Snapshot(), rec.Snapshot())
		if gotVer != ver || balance(t, db, "o-imp", "managed:ds", 0) != grant || !slices.Equal(hourly(t, u.st, "o-imp"), before) {
			t.Fatalf("%+v: refused Finish moved version %d->%d, the balance or the views", bad, ver, gotVer)
		}
	}
	must(t, "interrupt", inTx(t, db, func(ctx context.Context, r app.Repos) error {
		return app.NewMarkInterrupted().Do(ctx, r, ref, t0)
	}))
	must(t, "late finish", u.finish.Do(ctx, app.FinishInput{RequestID: "imp-1", Usage: known(3, 2)}))
	if b := balance(t, db, "o-imp", "managed:ds", 0); b != grant-5*10_000 {
		t.Fatalf("balance %d, want %d: 5 tokens at 10_000 micro-credits each", b, grant-5*10_000)
	}
}

// Two channels sharing a BalanceID admit and deduct against one usage_balances
// row while preserving distinct channel_id attribution on records, OwnerHourly,
// and ListRequests. Legacy/non-pooled rows with balance_id=” charge channel_id.
func testBalanceSharedPool(t *testing.T, db store.DB) {
	u := wire(db)
	ctx := t.Context()
	ref := acquire(t, db, "pool/lease")
	const owner = "o-pool"
	const poolKey = "managed:shared-pool"
	const grant = int64(250)

	// First request on ch-a grants 250 on managed:shared-pool and spends 100.
	a1 := attr(owner, ref)
	a1.ChannelID, a1.Price = "managed:ch-a", tenPerToken
	must(t, "begin a1", u.begin.Do(ctx, app.BeginInput{
		RequestID: "pool-1", Lease: ref, Attribution: a1,
		Metered: &app.Metered{Grant: grant, BalanceID: poolKey},
	}))
	must(t, "finish a1", u.finish.Do(ctx, app.FinishInput{RequestID: "pool-1", Usage: known(10, 0)}))
	if b := balance(t, db, owner, poolKey, 0); b != 150 {
		t.Fatalf("pool balance after a1 = %d, want 150", b)
	}

	// Second request on ch-b shares the same pool row and spends 160 -> balance -10.
	a2 := attr(owner, ref)
	a2.ChannelID, a2.Price = "managed:ch-b", tenPerToken
	must(t, "begin a2", u.begin.Do(ctx, app.BeginInput{
		RequestID: "pool-2", Lease: ref, Attribution: a2,
		Metered: &app.Metered{Grant: grant, BalanceID: poolKey},
	}))
	must(t, "finish a2", u.finish.Do(ctx, app.FinishInput{RequestID: "pool-2", Usage: known(16, 0)}))
	if b := balance(t, db, owner, poolKey, 0); b != -10 {
		t.Fatalf("pool balance after a2 = %d, want -10", b)
	}

	// Third request on ch-a is refused because the shared pool is exhausted.
	a3 := attr(owner, ref)
	a3.ChannelID, a3.Price = "managed:ch-a", tenPerToken
	wantErr(t, "exhausted pool", u.begin.Do(ctx, app.BeginInput{
		RequestID: "pool-3", Lease: ref, Attribution: a3,
		Metered: &app.Metered{Grant: grant, BalanceID: poolKey},
	}), domain.ErrCreditsExhausted)

	// MatchBegin detects BalanceID mismatch on SQL-loaded records.
	wantErr(t, "balance id conflict", u.begin.Do(ctx, app.BeginInput{
		RequestID: "pool-1", Lease: ref, Attribution: a1,
		Metered: &app.Metered{Grant: grant, BalanceID: "managed:other-pool"},
	}), domain.ErrBeginConflict)

	// Stored records preserve distinct ChannelID and BalanceID.
	rec1, _ := get(t, db, "pool-1")
	rec2, _ := get(t, db, "pool-2")
	if rec1.Attribution().ChannelID != "managed:ch-a" || rec1.Attribution().BalanceID != poolKey {
		t.Fatalf("rec1 attribution = %+v", rec1.Attribution())
	}
	if rec2.Attribution().ChannelID != "managed:ch-b" || rec2.Attribution().BalanceID != poolKey {
		t.Fatalf("rec2 attribution = %+v", rec2.Attribution())
	}

	// OwnerHourly and ListRequests preserve actual serving channel_id.
	rows := hourly(t, u.st, owner)
	if len(rows) != 2 || rows[0].ChannelID != "managed:ch-a" || rows[0].Tokens.Input != 10 ||
		rows[1].ChannelID != "managed:ch-b" || rows[1].Tokens.Input != 16 {
		t.Fatalf("hourly rows = %+v, want distinct ch-a (10) and ch-b (16)", rows)
	}
	reqsA, _, err := app.NewListRequests(u.st).Do(ctx, owner, app.Filter{
		From: t0.Add(-time.Hour), To: t0.Add(time.Hour), ChannelID: "managed:ch-a",
	}, app.Cursor{}, 10)
	must(t, "list ch-a", err)
	if len(reqsA) != 1 || reqsA[0].ID != "pool-1" || reqsA[0].Attribution.ChannelID != "managed:ch-a" {
		t.Fatalf("list ch-a = %+v", reqsA)
	}

	// Non-pooled/legacy row keeps balance_id='' and charges channel_id.
	leg := attr(owner, ref)
	leg.ChannelID, leg.Price = "managed:legacy", tenPerToken
	must(t, "begin legacy", u.begin.Do(ctx, app.BeginInput{
		RequestID: "pool-legacy", Lease: ref, Attribution: leg,
		Metered: &app.Metered{Grant: 100},
	}))
	must(t, "finish legacy", u.finish.Do(ctx, app.FinishInput{RequestID: "pool-legacy", Usage: known(3, 0)}))
	recLeg, _ := get(t, db, "pool-legacy")
	if recLeg.Attribution().BalanceID != "" {
		t.Fatalf("legacy balance_id = %q, want empty", recLeg.Attribution().BalanceID)
	}
	if b := balance(t, db, owner, "managed:legacy", 0); b != 70 {
		t.Fatalf("legacy balance = %d, want 70", b)
	}
}
