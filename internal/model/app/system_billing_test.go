package app

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/testkit"
	usageapp "github.com/mochyai/mochy/internal/usage/app"
	usagedomain "github.com/mochyai/mochy/internal/usage/domain"
)

// fakeLedger is usage's Begin and Finish as the store keeps them: a
// metered Begin reads (granting) the owner's balance and refuses one at or
// below zero, writing nothing; Finish charges the request at its frozen
// price. readErrs fail that many balance reads first.
type fakeLedger struct {
	mu       sync.Mutex
	balances map[string]int64
	attrs    map[kernel.RequestID]usagedomain.Attribution
	begun    []usageapp.BeginInput
	readErrs int
	readErr  error
	settled  chan struct{}
}

func newFakeLedger() *fakeLedger {
	return &fakeLedger{balances: map[string]int64{}, attrs: map[kernel.RequestID]usagedomain.Attribution{}}
}

func (l *fakeLedger) log() UsageLog {
	return UsageLog{Begin: beginFunc(l.begin), Finish: finishFunc(l.finish)}
}

func (l *fakeLedger) begin(_ context.Context, in usageapp.BeginInput) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if m := in.Metered; m != nil {
		if l.readErrs > 0 {
			l.readErrs--
			return l.readErr
		}
		k := string(in.Attribution.Owner) + "/" + in.Attribution.ChannelID
		b, ok := l.balances[k]
		if !ok {
			b = m.Grant
			l.balances[k] = b
		}
		if b <= 0 {
			return usagedomain.ErrCreditsExhausted
		}
	}
	l.attrs[in.RequestID] = in.Attribution
	l.begun = append(l.begun, in)
	return nil
}

func (l *fakeLedger) finish(_ context.Context, in usageapp.FinishInput) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.settled != nil {
		defer close(l.settled)
	}
	a := l.attrs[in.RequestID]
	k := string(a.Owner) + "/" + a.ChannelID
	if _, ok := l.balances[k]; ok {
		l.balances[k] -= a.Price.Cost(usagedomain.TokenUsage(in.Usage))
	}
	return nil
}

func (l *fakeLedger) balance(ch string) int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.balances[string(owner)+"/"+ch]
}

func (l *fakeLedger) begins() []usageapp.BeginInput {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.begun)
}

// officialPrice is old officialPrice, in credits per million tokens.
var officialPrice = Price{Input: 2, Cached: 0.5, CacheWrite: 3, Output: 8}

// billingEnv is alice's channel "a" serving model m1 with the deployment's
// "ds" serving it too, at officialPrice and with grant (nil: no balance),
// after a (unplaced) unless order says otherwise.
func billingEnv(t *testing.T, grant *float64, order ...domain.ChannelID) (*bindEnv, *fakeLedger) {
	t.Helper()
	e := newBindEnv(t, "a")
	s, err := NewSystemChannels([]SystemChannel{{ID: "ds", Name: "官方渠道", Format: domain.FormatOpenAI,
		BaseURL: "https://ds.test", Key: kernel.NewSecret("sk-ds"), Grant: grant,
		Models: []SystemListing{{Model: "m1", Upstream: "deepseek-flash", Price: officialPrice}}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.routes.order = order
	l := newFakeLedger()
	e.router = NewRouter(e.routes, e.states, e.sender, e.chats, NewCredentials(e.creds, nil, s, nil), e.images,
		l.log(), true, WithSystem(s), noBackoff)
	return e, l
}

func credits(c float64) *float64 { return &c }

// Ports old TestRoutingPrefersUserChannelThenChargesOfficial and
// TestUsageEventRecordsCharge: the user's own channel serves first and is
// never charged, its requests priced at nothing and read against no
// balance; when its retries are spent the official channel serves and is
// charged at its price, the record carrying the price it was admitted at.
func TestUserChannelFirstThenOfficialCharged(t *testing.T) {
	t.Parallel()
	e, l := billingEnv(t, credits(0.001))
	if _, err := e.run(t, nil, false); err != nil {
		t.Fatal(err)
	}
	if got := e.sender.channels(); !slices.Equal(got, []string{"a"}) || l.balance("managed:ds") != 0 {
		t.Fatalf("sent %v, ds balance %d: the user's channel touched the official balance", got, l.balance("managed:ds"))
	}
	if b := l.begins()[0]; b.Metered != nil || b.Attribution.Price != (usagedomain.Price{}) {
		t.Fatalf("own channel begin %+v", b)
	}
	e.sender.script["a"] = failing(11, 503, overloaded)
	if _, err := e.run(t, nil, false); err != nil {
		t.Fatal(err)
	}
	// 3 prompt × 2 + 2 output × 8 credits per million tokens = 22 µ.
	if got := l.balance("managed:ds"); got != 1000-22 {
		t.Fatalf("ds balance %d", got)
	}
	bs := l.begins()
	last := bs[len(bs)-1]
	if len(bs) != 1+11+1 || last.Attribution.ChannelID != "managed:ds" || last.Metered == nil ||
		last.Metered.Grant != 1000 || last.Attribution.Price != officialPrice.usage() || last.Attribution.UpstreamModel != "deepseek-flash" {
		t.Fatalf("begins %d, last %+v", len(bs), last)
	}
}

// Ports old TestExhaustedOfficialChannelMovesOnWithoutRetrying: an
// official channel whose balance is spent is refused before anything is
// sent and cannot serve on a retry: the call moves on at once, with no
// retry, reason credits_exhausted and the channel's text. With it alone
// the run ends credits exhausted and nothing is sent (old
// TestRoutingReportsExhaustedOfficial).
func TestExhaustedOfficialMovesOnWithoutRetrying(t *testing.T) {
	t.Parallel()
	e, l := billingEnv(t, credits(0), "managed:ds", "a")
	var log noticeLog
	if _, err := e.run(t, &log, false); err != nil {
		t.Fatal(err)
	}
	retries, fallbacks := log.snapshot()
	if got := e.sender.channels(); !slices.Equal(got, []string{"a"}) || len(retries) != 0 {
		t.Fatalf("sent %v, retries %+v", got, retries)
	}
	var ce *CallError
	if len(fallbacks) != 1 || fallbacks[0].From.Key != "managed:ds" || fallbacks[0].Reason != domain.ReasonCreditsExhausted ||
		!errors.As(fallbacks[0].Err, &ce) || ce.FailureKind() != runevent.FailureCreditsExhausted {
		t.Fatalf("fallbacks %+v", fallbacks)
	}
	if got := len(l.begins()); got != 1 {
		t.Fatalf("%d begins: a refused request records none", got)
	}

	alone, _ := billingEnv(t, credits(0), "managed:ds")
	alone.routes.model.Bindings = nil
	_, err := alone.run(t, nil, false)
	if !errors.As(err, &ce) || ce.FailureKind() != runevent.FailureCreditsExhausted || ce.Stop == nil ||
		ce.Stop.Kind != domain.StopAllChannels || len(alone.sender.sent) != 0 {
		t.Fatalf("alone: err %v, sent %d", err, len(alone.sender.sent))
	}
}

// Ports old TestMeteredChannelChargesUntilExhausted and the stream half of
// TestMeteredChannelChargesStreamsAndBoundTools: the first request grants
// the balance and is charged what it used, a stream when it ends; once the
// balance is spent the next is refused before the upstream sees it. A
// request admitted on a positive balance is charged in full.
func TestOfficialChargedUntilExhausted(t *testing.T) {
	t.Parallel()
	e, l := billingEnv(t, credits(0.00003), "managed:ds")
	e.routes.model.Bindings = nil
	if _, err := e.run(t, nil, false); err != nil {
		t.Fatal(err)
	}
	if got := l.balance("managed:ds"); got != 30-22 {
		t.Fatalf("balance %d", got)
	}
	e.chats.frames = []*schema.TokenUsage{{PromptTokens: 3, CompletionTokens: 2}}
	if _, err := e.run(t, nil, true); err != nil {
		t.Fatal(err)
	}
	if got := l.balance("managed:ds"); got != 30-44 {
		t.Fatalf("balance %d: the request admitted on a positive balance is charged in full", got)
	}
	if _, err := e.run(t, nil, false); !errors.Is(err, usagedomain.ErrCreditsExhausted) || e.sender.count("managed:ds") != 2 {
		t.Fatalf("err %v, sent %d", err, e.sender.count("managed:ds"))
	}
}

// Old TestMeteredChannelFailsClosedOnLedgerError, as arch-round2 3.6 has
// it: a balance that cannot be read refuses the request, nothing is sent,
// and it is a storage failure, not the channel's: retried on the same
// channel, which is not given up or marked failed, so the next try
// serves. Storage that stays down ends the call with its error.
func TestBalanceReadFailureIsRetriedNotBlamed(t *testing.T) {
	t.Parallel()
	down := errors.New("db down")
	e, l := billingEnv(t, credits(10), "managed:ds", "a")
	l.readErrs, l.readErr = 1, down
	var log noticeLog
	if _, err := e.run(t, &log, false); err != nil {
		t.Fatal(err)
	}
	retries, fallbacks := log.snapshot()
	if got := e.sender.channels(); !slices.Equal(got, []string{"managed:ds"}) || len(fallbacks) != 0 || len(retries) != 1 ||
		!errors.Is(retries[0].Err, down) {
		t.Fatalf("sent %v, retries %+v, fallbacks %+v", got, retries, fallbacks)
	}
	if marks := e.states.markLog(); len(marks) != 0 {
		t.Fatalf("health %v", marks)
	}

	e, l = billingEnv(t, credits(10), "managed:ds", "a")
	l.readErrs, l.readErr = 1<<10, down
	if _, err := e.run(t, nil, false); !errors.Is(err, down) || len(e.sender.sent) != 0 || len(e.states.markLog()) != 0 {
		t.Fatalf("err %v, sent %d, health %v", err, len(e.sender.sent), e.states.markLog())
	}
}

// Ports old TestUnmeteredCandidatesAreNotRefused: a deployment channel
// without balances admits every request, reading none, and its records
// still carry the price.
func TestUnmeteredOfficialIsNotRefused(t *testing.T) {
	t.Parallel()
	e, l := billingEnv(t, nil, "managed:ds")
	l.readErrs, l.readErr = 1<<10, errors.New("db down")
	if _, err := e.run(t, nil, false); err != nil {
		t.Fatal(err)
	}
	b := l.begins()[0]
	if b.Attribution.ChannelID != "managed:ds" || b.Metered != nil || b.Attribution.Price != officialPrice.usage() {
		t.Fatalf("begin %+v", b)
	}
}

// Ports old TestManualCreditsFailureWaitsForASwitch at the model: switching
// by hand, an official channel out of credits stops the run on its first
// call with the channel failed and another left, without sending it.
func TestManualCreditsFailureStopsOnTheChannel(t *testing.T) {
	t.Parallel()
	e, _ := billingEnv(t, credits(0), "managed:ds", "a")
	e.manual()
	_, err := e.run(t, nil, false)
	var ce *CallError
	if !errors.As(err, &ce) || ce.FailureKind() != runevent.FailureCreditsExhausted || ce.Stop == nil ||
		ce.Stop.Kind != domain.StopChannelFailed || ce.Stop.Channel.Key != "managed:ds" || ce.Stop.Channel.Name != "官方渠道" {
		t.Fatalf("err %v stop %+v", err, ce)
	}
	if len(e.sender.sent) != 0 {
		t.Fatalf("sent %v", e.sender.channels())
	}
}

// Ports old TestManagedChannelPricesEachListing: a channel listing a
// catalog model twice serves it as each upstream id at that listing's own
// price, and each request is charged that price.
func TestOfficialPricesEachListing(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t)
	cheap := Price{Input: 1}
	s, err := NewSystemChannels([]SystemChannel{{ID: "ds", Format: domain.FormatOpenAI, BaseURL: "https://ds.test",
		Key: kernel.NewSecret("k"), Grant: credits(1), Models: []SystemListing{
			{Model: "m1", Upstream: "deepseek-flash", Price: officialPrice},
			{Model: "m1", Upstream: "deepseek-flash-cheap", Price: cheap}}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	l := newFakeLedger()
	e.router = NewRouter(e.routes, e.states, e.sender, e.chats, NewCredentials(e.creds, nil, s, nil), e.images,
		l.log(), true, WithSystem(s), noBackoff)
	e.sender.script["managed:ds"] = failing(11, 503, overloaded)
	if _, err := e.run(t, nil, false); err != nil {
		t.Fatal(err)
	}
	bs := l.begins()
	first, last := bs[0], bs[len(bs)-1]
	if first.Attribution.UpstreamModel != "deepseek-flash" || first.Attribution.Price != officialPrice.usage() ||
		last.Attribution.UpstreamModel != "deepseek-flash-cheap" || last.Attribution.Price != cheap.usage() {
		t.Fatalf("first %+v, last %+v", first.Attribution, last.Attribution)
	}
	// The served request: 3 prompt tokens × 1 credit per million = 3 µ.
	if got := l.balance("managed:ds"); got != 1_000_000-3 {
		t.Fatalf("balance %d", got)
	}
}

func TestListingPriceIncludesCatalogModel(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t)
	listings := []SystemListing{
		{Model: "listed-a", Upstream: "shared", Price: Price{Input: 1}},
		{Model: "listed-b", Upstream: "shared", Price: Price{Input: 2}},
	}
	s, err := NewSystemChannels([]SystemChannel{{ID: "shared", Format: domain.FormatOpenAI, BaseURL: "https://shared.test",
		Key: kernel.NewSecret("k"), Grant: new(1.0), Models: listings}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	l := newFakeLedger()
	e.router = NewRouter(e.routes, e.states, e.sender, e.chats, NewCredentials(e.creds, nil, s, nil), e.images,
		l.log(), true, WithSystem(s), noBackoff)
	e.chats.frames = []*schema.TokenUsage{{PromptTokens: 100}}
	wantBalance := int64(1_000_000)
	for i, listing := range listings {
		e.routes.model.ID = domain.ModelID("catalog-" + listing.Model)
		e.routes.model.ClientKey = listing.Model
		e.spec.Model = e.routes.model.ID
		bound, err := e.router.Bind(t.Context(), e.spec)
		if err != nil {
			t.Fatal(err)
		}
		defer bound.Release()
		if _, err := bound.Model.Generate(t.Context(), []*schema.Message{schema.UserMessage("hi")}); err != nil {
			t.Fatal(err)
		}
		b := l.begins()[i]
		if b.Attribution.Price != listing.Price.usage() || b.Attribution.UpstreamModel != "shared" {
			t.Errorf("%s: attribution %+v", listing.Model, b.Attribution)
		}
		wantBalance -= int64(i+1) * 100
		if got := l.balance("managed:shared"); got != wantBalance {
			t.Errorf("%s: balance %d, want %d", listing.Model, got, wantBalance)
		}
	}
}

// The other half of old TestMeteredChannelChargesStreamsAndBoundTools: a
// stream its reader stops is still finished, so charged for what it
// reported, and tools bound later leave the call metered.
func TestOfficialChargesCancelledStreamsAndBoundTools(t *testing.T) {
	t.Parallel()
	e, l := billingEnv(t, credits(1), "managed:ds")
	l.settled = make(chan struct{})
	e.routes.model.Bindings = nil
	b, err := e.router.Bind(context.Background(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Release()
	m, err := b.Model.WithTools([]*schema.ToolInfo{{Name: "t"}})
	if err != nil {
		t.Fatal(err)
	}
	sr, err := m.Stream(context.Background(), []*schema.Message{schema.UserMessage("hi")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sr.Recv(); err != nil {
		t.Fatal(err)
	}
	sr.Close()
	bs := l.begins()
	if len(bs) != 1 || bs[0].Metered == nil || bs[0].Attribution.Price != officialPrice.usage() {
		t.Fatalf("begins %+v", bs)
	}
	select {
	case <-l.settled:
	case <-time.After(testkit.Patience):
		t.Fatal("a stopped stream was never finished")
	}
}
