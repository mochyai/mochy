package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/model/app/control"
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
	if b := l.begins()[0]; b.Metered != nil || !b.Attribution.Price.Equal(usagedomain.Price{}) {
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
		last.Metered.Grant != 1000 || !last.Attribution.Price.Equal(officialPrice.Usage()) || last.Attribution.UpstreamModel != "deepseek-flash" {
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
	e.chats.frames = []*llm.TokenUsage{{PromptTokens: 3, CompletionTokens: 2}}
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
	if b.Attribution.ChannelID != "managed:ds" || b.Metered != nil || !b.Attribution.Price.Equal(officialPrice.Usage()) {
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
	if first.Attribution.UpstreamModel != "deepseek-flash" || !first.Attribution.Price.Equal(officialPrice.Usage()) ||
		last.Attribution.UpstreamModel != "deepseek-flash-cheap" || !last.Attribution.Price.Equal(cheap.Usage()) {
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
	e.chats.frames = []*llm.TokenUsage{{PromptTokens: 100}}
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
		if _, err := bound.Model.Generate(t.Context(), []*llm.Message{llm.UserMessage("hi")}); err != nil {
			t.Fatal(err)
		}
		b := l.begins()[i]
		if !b.Attribution.Price.Equal(listing.Price.Usage()) || b.Attribution.UpstreamModel != "shared" {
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
	m, err := b.Model.WithTools([]*llm.ToolInfo{{Name: "t"}})
	if err != nil {
		t.Fatal(err)
	}
	sr, err := m.Stream(context.Background(), []*llm.Message{llm.UserMessage("hi")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sr.Recv(); err != nil {
		t.Fatal(err)
	}
	sr.Close()
	bs := l.begins()
	if len(bs) != 1 || bs[0].Metered == nil || !bs[0].Attribution.Price.Equal(officialPrice.Usage()) {
		t.Fatalf("begins %+v", bs)
	}
	select {
	case <-l.settled:
	case <-time.After(testkit.Patience):
		t.Fatal("a stopped stream was never finished")
	}
}

func TestParseCurrency(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want string
		ok   bool
	}{
		{"", "", true},
		{"  ", "", true},
		{"cny", "CNY", true},
		{" USD ", "USD", true},
		{"US", "", false},
		{"USDD", "", false},
		{"12A", "", false},
		{"¥¥¥", "", false},
	} {
		got, err := control.ParseCurrency(tc.raw)
		if (err == nil) != tc.ok || got != tc.want {
			t.Errorf("ParseCurrency(%q) = (%q, %v), want (%q, ok=%v)", tc.raw, got, err, tc.want, tc.ok)
		}
	}
}

func TestSystemChannelsReservedNamespace(t *testing.T) {
	sys, err := NewSystemChannels([]SystemChannel{
		{ID: "secret", Format: domain.FormatOpenAI, BaseURL: "https://example.invalid/v1", Currency: "cny", Models: []SystemListing{{Model: "chat"}}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !sys.Reserved("managed:secret") {
		t.Fatal("configured deployment channel must be reserved")
	}
	if sys.Reserved("managed:other-hidden") {
		t.Fatal("without gate, unconfigured managed: keys preserve prior behavior")
	}
	sys.SetGate(func(context.Context, kernel.OwnerID) (ChannelAccess, error) { return ChannelAccess{}, nil })
	if !sys.Reserved("managed:other-hidden") {
		t.Fatal("with gate installed, entire managed: namespace must be reserved to prevent ID enumeration")
	}
	if sys.Reserved("personal-relay") {
		t.Fatal("ordinary client key must not be reserved")
	}
	if got, err := NewSettings(&gateTestSettingsRepo{}, WithSystem(sys), WithClock(wallclock.Clock{})).OfficialChannels(t.Context(), owner); err != nil || len(got) != 1 || got[0].Currency != "CNY" {
		t.Fatalf("officials = %+v, err=%v, want currency CNY", got, err)
	}
	if got := sys.Currencies(); got["managed:secret"] != "CNY" || len(got) != 1 {
		t.Fatalf("Currencies = %+v, want {managed:secret:CNY}", got)
	}
}

func TestSystemChannelGateFiltersChannelsModelsAndOrder(t *testing.T) {
	sys, err := NewSystemChannels([]SystemChannel{
		{
			ID:       "pub",
			Format:   domain.FormatOpenAI,
			BaseURL:  "https://pub.example/v1",
			Currency: "USD",
			Models:   []SystemListing{{Model: "shared"}, {Model: "pub-only"}},
		},
		{
			ID:       "restricted",
			Format:   domain.FormatOpenAI,
			BaseURL:  "https://restricted.example/v1",
			Currency: "CNY",
			Models:   []SystemListing{{Model: "shared"}, {Model: "secret-model"}},
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	sys.SetOfficialOnly([]string{"pub-only", "secret-model"})
	sys.SetGate(func(_ context.Context, owner kernel.OwnerID) (ChannelAccess, error) {
		return ChannelAccess{Allow: func(key string) bool {
			if key == "managed:restricted" {
				return owner == "vip"
			}
			return true
		}}, nil
	})

	// Empty owner is evaluated by gate: public stays visible, restricted stays hidden.
	if ok, err := sys.Allows(t.Context(), "", "managed:pub"); err != nil || !ok {
		t.Fatalf("empty owner pub = %v, %v", ok, err)
	}
	if ok, err := sys.Allows(t.Context(), "", "managed:restricted"); err != nil || ok {
		t.Fatalf("empty owner restricted = %v, %v", ok, err)
	}

	// Build a minimal catalog & settings backed by fakes.
	ch := domain.RestoreChannel(domain.ChannelSnapshot{
		ID: "ch_byok", Scope: domain.OwnerScope("anon"), Name: "BYOK",
		BaseURL: "https://byok.example/v1", Format: domain.FormatOpenAI,
		Formats: []domain.Format{domain.FormatOpenAI}, State: domain.StateDisabled,
		Version: 1, ClientKey: "byok",
	})
	mShared := domain.RestoreCatalogModel(domain.CatalogModelSnapshot{
		ID: "mdl_shared", Scope: domain.OwnerScope("anon"), Name: "Shared", ClientKey: "shared", Version: 1,
	})
	mPub := domain.RestoreCatalogModel(domain.CatalogModelSnapshot{
		ID: "mdl_pub", Scope: domain.OwnerScope("anon"), Name: "Pub", ClientKey: "pub-only", Version: 1,
	})
	mSecret := domain.RestoreCatalogModel(domain.CatalogModelSnapshot{
		ID: "mdl_secret", Scope: domain.OwnerScope("anon"), Name: "Secret", ClientKey: "secret-model", Version: 1,
	})
	mSecretByok := domain.RestoreCatalogModel(domain.CatalogModelSnapshot{
		ID: "mdl_secret_byok", Scope: domain.OwnerScope("anon"), Name: "Secret", ClientKey: "secret-model", Version: 1,
		Bindings: []domain.ModelBinding{{Channel: ch.ID(), Upstream: "up"}},
	})

	// Unauthorized owner without BYOK binding does not see restricted channel or secret-model,
	// and Priority.Order filters hidden system channels without mutating persisted state.
	mShared.SetPriority(domain.Priority{
		Enabled: true,
		Order: []domain.BindingRef{
			{Channel: "managed:restricted", Upstream: "shared"},
			{Channel: "managed:pub", Upstream: "shared"},
		},
	})
	listing := &gateTestListing{entries: []ModelEntry{
		{ID: mShared.ID(), Key: "shared", Priority: mShared.Priority()},
		{ID: mPub.ID(), Key: "pub-only"},
		{ID: mSecret.ID(), Key: "secret-model"},
	}}
	catRepo := &gateTestCatalogRepo{models: map[domain.ModelID]*domain.CatalogModel{
		mShared.ID(): mShared,
		mPub.ID():    mPub,
		mSecret.ID(): mSecret,
	}}
	setRepo := &gateTestSettingsRepo{byKey: map[string]*domain.CatalogModel{
		"shared":       mShared,
		"pub-only":     mPub,
		"secret-model": mSecret,
	}}
	cat := NewCatalog(catRepo, nil, listing, WithSystem(sys))
	settings := NewSettings(setRepo, WithSystem(sys), WithCatalog(cat), WithClock(wallclock.Clock{}))

	// OfficialChannels returns only managed:pub with currency USD.
	offs, err := settings.OfficialChannels(t.Context(), "anon")
	if err != nil || len(offs) != 1 || offs[0].Key != "managed:pub" || offs[0].Currency != "USD" {
		t.Fatalf("anon OfficialChannels = %+v, %v", offs, err)
	}
	// VIP sees both channels.
	offsVip, err := settings.OfficialChannels(t.Context(), "vip")
	if err != nil || len(offsVip) != 2 {
		t.Fatalf("vip OfficialChannels = %+v, %v", offsVip, err)
	}

	// Catalog.List hides secret-model for anon and shows both for vip.
	listAnon, err := cat.List(t.Context(), "anon")
	if err != nil {
		t.Fatal(err)
	}
	gotAnon := []string{}
	for _, e := range listAnon {
		gotAnon = append(gotAnon, e.Key)
	}
	if !slices.Equal(gotAnon, []string{"shared", "pub-only"}) {
		t.Fatalf("anon models = %v, want [shared pub-only]", gotAnon)
	}
	if len(listAnon[0].Priority.Order) != 1 || listAnon[0].Priority.Order[0].Channel != "managed:pub" {
		t.Fatalf("anon Priority.Order leaked hidden channel: %+v", listAnon[0].Priority.Order)
	}
	if gotShared, err := cat.Get(t.Context(), domain.OwnerScope("anon"), mShared.ID()); err != nil || len(gotShared.Priority.Order) != 1 || gotShared.Priority.Order[0].Channel != "managed:pub" {
		t.Fatalf("anon Get Priority.Order = %+v, %v", gotShared.Priority.Order, err)
	}
	if len(mShared.Priority().Order) != 2 {
		t.Fatalf("underlying Priority.Order was mutated: %+v", mShared.Priority().Order)
	}
	if _, err := cat.Get(t.Context(), domain.OwnerScope("anon"), mSecret.ID()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("anon Get hidden model = %v, want ErrNotFound", err)
	}
	if _, err := cat.Capabilities(t.Context(), "anon", mSecret.ID()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("anon Capabilities hidden model = %v, want ErrNotFound", err)
	}
	if _, err := settings.ModelByKey(t.Context(), "anon", "secret-model"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("anon ModelByKey hidden model = %v, want ErrNotFound", err)
	}
	if _, err := cat.UpdateCapabilities(t.Context(), domain.OwnerScope("anon"), mSecret.ID(), 1, domain.Capabilities{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("anon UpdateCapabilities hidden model = %v, want ErrNotFound", err)
	}
	if err := cat.Delete(t.Context(), domain.OwnerScope("anon"), mSecret.ID(), 1); err != nil {
		t.Fatalf("anon Delete hidden model = %v, want nil (idempotent)", err)
	}
	if catRepo.deleted != 0 {
		t.Fatalf("anon Delete touched repo for hidden model (%d deletes)", catRepo.deleted)
	}

	// Owner with a disabled BYOK binding on secret-model still sees it (Available=false).
	listing.entries[2].Bindings = mSecretByok.Bindings()
	listWithByok, err := cat.List(t.Context(), "anon")
	if err != nil {
		t.Fatal(err)
	}
	if len(listWithByok) != 3 || listWithByok[2].Key != "secret-model" || listWithByok[2].Available {
		t.Fatalf("anon with disabled BYOK = %+v", listWithByok)
	}

	// ReorderModels rejects explicitly naming a hidden deployment-only model
	// with the same error contract as unknown models (no existence oracle).
	listing.entries[2].Bindings = nil
	if err := settings.ReorderModels(t.Context(), "anon", []string{"pub-only", "shared", "secret-model"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ReorderModels with hidden model = %v, want ErrInvalid", err)
	}
	if !slices.Equal(setRepo.hidden, []string{"secret-model"}) {
		t.Fatalf("ReorderModels hidden = %v, want [secret-model]", setRepo.hidden)
	}

	// ReorderModels passes visible keys and hidden keys to the repo atomically.
	if err := settings.ReorderModels(t.Context(), "anon", []string{"pub-only", "shared"}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(setRepo.reordered, []string{"pub-only", "shared"}) || !slices.Equal(setRepo.hidden, []string{"secret-model"}) {
		t.Fatalf("reordered = %v hidden = %v, want [pub-only shared] and [secret-model]", setRepo.reordered, setRepo.hidden)
	}
}

func TestRevokedAggregateChannelFailsFastWithoutBlamingHealth(t *testing.T) {
	if (domain.Failure{Class: domain.FailUnavailable, Setup: domain.ReasonChannelUnavailable}).ChannelFault() {
		t.Fatal("ReasonChannelUnavailable must not be counted as a channel fault")
	}
	if control.IsUpstreamHealthFailure(domain.Failure{Class: domain.FailUnavailable, Setup: domain.ReasonChannelUnavailable}) {
		t.Fatal("ReasonChannelUnavailable must not count toward rolling health failures")
	}
	sys, err := NewSystemChannels([]SystemChannel{
		{
			ID:     "agg",
			Name:   "Aggregate",
			Models: []SystemListing{{Model: "m1"}},
			Sources: []SystemChannel{
				{ID: "s1", Format: domain.FormatOpenAI, BaseURL: "https://s1.example/v1", Key: kernel.NewSecret("k1"), Models: []SystemListing{{Model: "m1"}}},
				{ID: "s2", Format: domain.FormatOpenAI, BaseURL: "https://s2.example/v1", Key: kernel.NewSecret("k2"), Models: []SystemListing{{Model: "m1"}}},
			},
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	allowed := true
	sys.SetGate(func(_ context.Context, _ kernel.OwnerID) (ChannelAccess, error) {
		return ChannelAccess{Allow: func(string) bool { return allowed }}, nil
	})
	e := newBindEnv(t)
	e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, e.images, e.usage.log(), true, WithSystem(sys), noBackoff)
	bound, err := e.router.Bind(t.Context(), CallSpec{Owner: owner, Branch: "b-rev", Run: "r-rev", Model: "m1"})
	if err != nil {
		t.Fatal(err)
	}
	defer bound.Release()

	// Revoke mid-call before sending.
	allowed = false
	_, err = bound.Model.Generate(t.Context(), []*llm.Message{llm.UserMessage("hi")})
	if err == nil {
		t.Fatal("expected revoked aggregate channel call to fail")
	}
	var ce *CallError
	if !errors.As(err, &ce) || ce.Stop != nil {
		t.Fatalf("revoked channel call must not expose hidden channel in CallStop: %+v", ce)
	}
	if got := len(e.chats.configs); got != 0 {
		t.Fatalf("expected 0 upstream sends across internal sources, got %d", got)
	}
	allowed = true
	offs, err := NewSettings(&gateTestSettingsRepo{}, WithSystem(sys), WithClock(wallclock.Clock{})).OfficialChannels(t.Context(), owner)
	if err != nil || len(offs) != 1 || len(offs[0].ModelDetails) != 1 || offs[0].ModelDetails[0].Health.Failed != 0 {
		t.Fatalf("revocation polluted rolling health: %+v (err=%v)", offs, err)
	}
}

func TestPureBYOKRoutingSkipsChannelGate(t *testing.T) {
	sys, err := NewSystemChannels([]SystemChannel{
		{ID: "official", Format: domain.FormatOpenAI, BaseURL: "https://official.example/v1", Models: []SystemListing{{Model: "other-model"}}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	gateCalls := 0
	sys.SetGate(func(_ context.Context, _ kernel.OwnerID) (ChannelAccess, error) {
		gateCalls++
		return ChannelAccess{}, errors.New("channel gate unavailable")
	})
	e := newBindEnv(t)
	e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, e.images, e.usage.log(), true, WithSystem(sys), noBackoff)
	if _, err := e.router.Preview(t.Context(), owner, "m1", "", ""); !errors.Is(err, domain.ErrNoCandidate) {
		t.Fatalf("pure BYOK preview err = %v, want ErrNoCandidate (not gate error)", err)
	}
	if gateCalls != 0 {
		t.Fatalf("pure BYOK preview called gate %d times, want 0", gateCalls)
	}
}

func TestHiddenStickySystemChannelDoesNotLeakChannelGoneError(t *testing.T) {
	sys, err := NewSystemChannels([]SystemChannel{
		{ID: "secret", Name: "Secret Channel", Format: domain.FormatOpenAI, BaseURL: "https://secret.example/v1", Models: []SystemListing{{Model: "m1"}}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	sys.SetGate(func(_ context.Context, _ kernel.OwnerID) (ChannelAccess, error) {
		return ChannelAccess{Allow: func(string) bool { return false }}, nil
	})
	e := newBindEnv(t)
	// Seed a sticky route on the now-hidden deployment channel with zero remaining candidates.
	if err := e.states.SaveRoute(t.Context(), owner, "b-gone", domain.RouteState{
		Model:    "m1",
		Run:      "r-old",
		Channel:  domain.ChannelRef{ID: "managed:secret", Key: "managed:secret", Name: "Secret Channel", Upstream: "m1"},
		ServedAt: time.Now(),
	}, nil); err != nil {
		t.Fatal(err)
	}
	e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, e.images, e.usage.log(), true, WithSystem(sys), noBackoff)
	_, err = e.router.Bind(t.Context(), CallSpec{Owner: owner, Branch: "b-gone", Run: "r-new", Model: "m1"})
	if err == nil {
		t.Fatal("expected Bind error when only hidden channel existed")
	}
	var gone *domain.ChannelGoneError
	if errors.As(err, &gone) || strings.Contains(err.Error(), "managed:secret") || strings.Contains(err.Error(), "Secret Channel") {
		t.Fatalf("Bind leaked hidden channel via ChannelGoneError: %v", err)
	}
}

func TestSystemChannelCreditPoolValidationAndMetadata(t *testing.T) {
	t.Parallel()
	const base = "https://example.invalid/v1"
	grant10 := 10.0
	grant20 := 20.0

	// Rejects invalid pool configs.
	for _, tc := range []struct {
		name string
		cs   []SystemChannel
	}{
		{
			name: "pool without grant",
			cs: []SystemChannel{
				{ID: "a", Format: domain.FormatOpenAI, BaseURL: base, CreditPool: "shared"},
			},
		},
		{
			name: "whitespace-only pool",
			cs: []SystemChannel{
				{ID: "a", Format: domain.FormatOpenAI, BaseURL: base, Grant: &grant10, CreditPool: "   "},
			},
		},
		{
			name: "pool with slash",
			cs: []SystemChannel{
				{ID: "a", Format: domain.FormatOpenAI, BaseURL: base, Grant: &grant10, CreditPool: "a/b"},
			},
		},
		{
			name: "pool with whitespace",
			cs: []SystemChannel{
				{ID: "a", Format: domain.FormatOpenAI, BaseURL: base, Grant: &grant10, CreditPool: "a b"},
			},
		},
		{
			name: "pool with control char",
			cs: []SystemChannel{
				{ID: "a", Format: domain.FormatOpenAI, BaseURL: base, Grant: &grant10, CreditPool: "a\x00b"},
			},
		},
		{
			name: "pool with del char",
			cs: []SystemChannel{
				{ID: "a", Format: domain.FormatOpenAI, BaseURL: base, Grant: &grant10, CreditPool: "a\x7fb"},
			},
		},
		{
			name: "pool too long",
			cs: []SystemChannel{
				{ID: "a", Format: domain.FormatOpenAI, BaseURL: base, Grant: &grant10, CreditPool: strings.Repeat("p", 125)},
			},
		},
		{
			name: "mismatched grants on same pool",
			cs: []SystemChannel{
				{ID: "a", Format: domain.FormatOpenAI, BaseURL: base, Grant: &grant10, CreditPool: "shared"},
				{ID: "b", Format: domain.FormatOpenAI, BaseURL: base, Grant: &grant20, CreditPool: "shared"},
			},
		},
		{
			name: "mismatched grant against direct channel with same key",
			cs: []SystemChannel{
				{ID: "shared", Format: domain.FormatOpenAI, BaseURL: base, Grant: &grant10},
				{ID: "b", Format: domain.FormatOpenAI, BaseURL: base, Grant: &grant20, CreditPool: "shared"},
			},
		},
		{
			name: "mismatched currencies on same pool",
			cs: []SystemChannel{
				{ID: "a", Format: domain.FormatOpenAI, BaseURL: base, Grant: &grant10, CreditPool: "shared", Currency: "USD"},
				{ID: "b", Format: domain.FormatOpenAI, BaseURL: base, Grant: &grant10, CreditPool: "shared", Currency: "CNY"},
			},
		},
		{
			name: "mismatched currencies with empty first entry",
			cs: []SystemChannel{
				{ID: "a", Format: domain.FormatOpenAI, BaseURL: base, Grant: &grant10, CreditPool: "shared"},
				{ID: "b", Format: domain.FormatOpenAI, BaseURL: base, Grant: &grant10, CreditPool: "shared", Currency: "USD"},
			},
		},
		{
			name: "mismatched currencies with empty second entry",
			cs: []SystemChannel{
				{ID: "a", Format: domain.FormatOpenAI, BaseURL: base, Grant: &grant10, CreditPool: "shared", Currency: "USD"},
				{ID: "b", Format: domain.FormatOpenAI, BaseURL: base, Grant: &grant10, CreditPool: "shared"},
			},
		},
		{
			name: "aggregate source with credit pool",
			cs: []SystemChannel{
				{
					ID:     "agg",
					Models: []SystemListing{{Model: "m1"}},
					Sources: []SystemChannel{
						{ID: "s1", Format: domain.FormatOpenAI, BaseURL: base, CreditPool: "shared", Models: []SystemListing{{Model: "m1"}}},
					},
				},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NewSystemChannels(tc.cs, nil); err == nil {
				t.Fatalf("%s: expected error, got nil", tc.name)
			}
		})
	}

	// Valid pooled configuration.
	sys, err := NewSystemChannels([]SystemChannel{
		{
			ID: "ch-a", Format: domain.FormatOpenAI, BaseURL: base,
			Grant: &grant10, CreditPool: " shared ", Currency: "usd",
			Models: []SystemListing{{Model: "m1"}},
		},
		{
			ID: "ch-b", Format: domain.FormatOpenAI, BaseURL: base,
			Grant: &grant10, CreditPool: "shared", Currency: "USD",
			Models: []SystemListing{{Model: "m1"}},
		},
		{
			ID: "solo", Format: domain.FormatOpenAI, BaseURL: base,
			Grant: &grant20, Currency: "CNY",
			Models: []SystemListing{{Model: "m1"}},
		},
		{
			ID: "free", Format: domain.FormatOpenAI, BaseURL: base,
			Models: []SystemListing{{Model: "m1"}},
		},
	}, nil)
	if err != nil {
		t.Fatalf("valid pool config failed: %v", err)
	}

	// Reserved includes pool key even when gate is nil.
	for _, key := range []string{"managed:ch-a", "managed:ch-b", "managed:shared", "managed:solo", "managed:free"} {
		if !sys.Reserved(key) {
			t.Errorf("Reserved(%q) = false, want true", key)
		}
	}
	if sys.Reserved("managed:unconfigured") {
		t.Errorf("Reserved(unconfigured) = true, want false")
	}

	// Terms sets BalanceID to pool key for pooled channels, and "" for solo channel.
	if _, m := sys.Terms("managed:ch-a", "m1", "m1", time.Time{}); m == nil || m.Grant != usagedomain.ToMicro(10) || m.BalanceID != "managed:shared" {
		t.Fatalf("ch-a terms = %+v", m)
	}
	if _, m := sys.Terms("managed:ch-b", "m1", "m1", time.Time{}); m == nil || m.Grant != usagedomain.ToMicro(10) || m.BalanceID != "managed:shared" {
		t.Fatalf("ch-b terms = %+v", m)
	}
	if _, m := sys.Terms("managed:solo", "m1", "m1", time.Time{}); m == nil || m.Grant != usagedomain.ToMicro(20) || m.BalanceID != "" {
		t.Fatalf("solo terms = %+v", m)
	}

	// Metered yields only real metered deployment channels, never synthetic pool keys.
	var meteredIDs []string
	for id := range sys.Metered {
		meteredIDs = append(meteredIDs, id)
	}
	if !slices.Equal(meteredIDs, []string{"managed:ch-a", "managed:ch-b", "managed:solo"}) {
		t.Fatalf("Metered = %v, want [managed:ch-a managed:ch-b managed:solo]", meteredIDs)
	}

	// BalanceKeys maps only real metered deployment channels to their effective balance key.
	gotKeys := sys.BalanceKeys()
	wantKeys := map[string]string{
		"managed:ch-a": "managed:shared",
		"managed:ch-b": "managed:shared",
		"managed:solo": "managed:solo",
	}
	if len(gotKeys) != len(wantKeys) {
		t.Fatalf("BalanceKeys = %v, want %v", gotKeys, wantKeys)
	}
	for k, w := range wantKeys {
		if gotKeys[k] != w {
			t.Errorf("BalanceKeys[%q] = %q, want %q", k, gotKeys[k], w)
		}
	}
	if _, ok := gotKeys["managed:shared"]; ok {
		t.Fatalf("BalanceKeys must not include synthetic pool key: %v", gotKeys)
	}

	// Currencies maps only real deployment channels, never synthetic pool keys.
	gotCur := sys.Currencies()
	wantCur := map[string]string{
		"managed:ch-a": "USD",
		"managed:ch-b": "USD",
		"managed:solo": "CNY",
	}
	if len(gotCur) != len(wantCur) {
		t.Fatalf("Currencies = %v, want %v", gotCur, wantCur)
	}
	for k, w := range wantCur {
		if gotCur[k] != w {
			t.Errorf("Currencies[%q] = %q, want %q", k, gotCur[k], w)
		}
	}
	if _, ok := gotCur["managed:shared"]; ok {
		t.Fatalf("Currencies must not include synthetic pool key: %v", gotCur)
	}

	// OfficialChannels populates BalanceKey on metered channels only.
	offs, err := NewSettings(&gateTestSettingsRepo{}, WithSystem(sys), WithClock(wallclock.Clock{})).OfficialChannels(t.Context(), owner)
	if err != nil || len(offs) != 4 {
		t.Fatalf("OfficialChannels = %+v, err=%v", offs, err)
	}
	if offs[0].BalanceKey != "managed:shared" || offs[1].BalanceKey != "managed:shared" ||
		offs[2].BalanceKey != "managed:solo" || offs[3].BalanceKey != "" {
		t.Fatalf("OfficialChannels balance keys = [%q %q %q %q]",
			offs[0].BalanceKey, offs[1].BalanceKey, offs[2].BalanceKey, offs[3].BalanceKey)
	}

	// Unmetered deployment returns nil BalanceKeys.
	unmetered, err := NewSystemChannels([]SystemChannel{
		{ID: "free", Format: domain.FormatOpenAI, BaseURL: base},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := unmetered.BalanceKeys(); got != nil {
		t.Fatalf("unmetered BalanceKeys = %v, want nil", got)
	}
}

type gateTestListing struct {
	entries []ModelEntry
}

func (g *gateTestListing) Models(context.Context, kernel.OwnerID) ([]ModelEntry, error) {
	return slices.Clone(g.entries), nil
}

func (g *gateTestListing) Keys(context.Context, []domain.ModelID) (map[domain.ModelID]string, error) {
	return map[domain.ModelID]string{}, nil
}

type gateTestCatalogRepo struct {
	CatalogRepo
	models  map[domain.ModelID]*domain.CatalogModel
	deleted int
}

func (r *gateTestCatalogRepo) Delete(context.Context, domain.Scope, domain.ModelID, int) error {
	r.deleted++
	return nil
}

func (r *gateTestCatalogRepo) Get(_ context.Context, _ domain.Scope, id domain.ModelID) (*domain.CatalogModel, error) {
	if m, ok := r.models[id]; ok {
		return m, nil
	}
	return nil, ErrNotFound
}

func (r *gateTestCatalogRepo) GetVisible(_ context.Context, _ kernel.OwnerID, id domain.ModelID) (*domain.CatalogModel, error) {
	if m, ok := r.models[id]; ok {
		return m, nil
	}
	return nil, ErrNotFound
}

type gateTestSettingsRepo struct {
	SettingsRepo
	byKey     map[string]*domain.CatalogModel
	reordered []string
	hidden    []string
}

func (r *gateTestSettingsRepo) ChannelOrder(context.Context, kernel.OwnerID, []string) ([]string, error) {
	return nil, nil
}

func (r *gateTestSettingsRepo) ModelByKey(_ context.Context, _ domain.Scope, key string) (*domain.CatalogModel, error) {
	if m, ok := r.byKey[key]; ok {
		return m, nil
	}
	return nil, ErrNotFound
}

func (r *gateTestSettingsRepo) ReorderModels(_ context.Context, _ kernel.OwnerID, keys, hidden []string) error {
	r.hidden = slices.Clone(hidden)
	var visible []string
	for k := range r.byKey {
		if !slices.Contains(hidden, k) {
			visible = append(visible, k)
		}
	}
	if !domain.CheckPermutation(visible, keys) {
		return ErrInvalid
	}
	r.reordered = slices.Clone(keys)
	return nil
}
