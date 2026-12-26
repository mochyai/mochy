package probe

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

type relayReply struct {
	status int
	body   string
	header http.Header
}

type relayHit struct {
	method string
	path   string
	header http.Header
	body   string
}

type relayServer struct {
	*httptest.Server
	mu   sync.Mutex
	hits []relayHit
}

func newRelayServer(t *testing.T, fn func(method, path string, h http.Header, body string) relayReply) *relayServer {
	t.Helper()
	rs := &relayServer{}
	rs.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		h := relayHit{method: r.Method, path: r.URL.RequestURI(), header: r.Header.Clone(), body: string(b)}
		rs.mu.Lock()
		rs.hits = append(rs.hits, h)
		rs.mu.Unlock()
		rep := fn(h.method, h.path, h.header, h.body)
		for k, vs := range rep.header {
			w.Header()[k] = append([]string(nil), vs...)
		}
		if rep.status == 0 {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(rep.status)
		_, _ = w.Write([]byte(rep.body))
	}))
	t.Cleanup(rs.Close)
	return rs
}

func (rs *relayServer) paths() []string {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	out := make([]string, len(rs.hits))
	for i, h := range rs.hits {
		out[i] = h.method + " " + h.path
	}
	return out
}

func (rs *relayServer) reset() {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	rs.hits = nil
}

func customChannel(t *testing.T, baseURL, key, adapter string) app.ProbeChannel {
	t.Helper()
	c := testChannel(t, baseURL, []domain.Format{domain.FormatOpenAI}, domain.Endpoints{})
	if adapter != "" {
		if err := c.SetBalanceAdapter(adapter); err != nil {
			t.Fatal(err)
		}
	}
	return app.ProbeChannel{
		Channel: c,
		Key:     kernel.NewSecret(key),
		Target:  egress.Target{Location: egress.LocationServer, Owner: "o"},
	}
}

func TestRelayAdapterNewAPITokenAndStatusCache(t *testing.T) {
	statusCalls := 0
	displayType := "CNY"
	exchangeRate := 7.2
	quotaUnit := 500000.0
	tokenBody := `{"code":true,"data":{"object":"token_usage","total_granted":5000000,"total_used":1000000,"total_available":4000000,"unlimited_quota":false}}`
	subStatus := 200
	subBody := ""
	rs := newRelayServer(t, func(_, path string, h http.Header, _ string) relayReply {
		switch path {
		case "/api/usage/token/":
			if h.Get("Authorization") != "Bearer sk-relay" {
				t.Errorf("missing bearer on %s", path)
			}
			return relayReply{status: 200, body: tokenBody}
		case "/v1/dashboard/billing/subscription":
			if subBody == "" && subStatus == 200 {
				return relayReply{}
			}
			return relayReply{status: subStatus, body: subBody}
		case "/api/status":
			statusCalls++
			if h.Get("Authorization") != "" {
				t.Errorf("/api/status must not send Authorization: %q", h.Get("Authorization"))
			}
			b, _ := json.Marshal(map[string]any{
				"success": true,
				"data": map[string]any{
					"quota_per_unit":     quotaUnit,
					"quota_display_type": displayType,
					"usd_exchange_rate":  exchangeRate,
				},
			})
			return relayReply{status: 200, body: string(b)}
		}
		return relayReply{}
	})

	clk := logicalclock.New(time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC))
	r := NewReader(&sender{}, clk)
	c := customChannel(t, rs.URL+"/v1", "sk-relay", "")

	b, adapter, err := r.Balance(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	want := domain.ChannelBalance{
		Kind:      domain.BalanceKeyRemaining,
		Amount:    "57.60",
		Currency:  "CNY",
		Limit:     fp(72.0),
		UsedTotal: fp(14.4),
		Adapter:   domain.BalanceAdapterNewAPIToken,
	}
	if adapter != domain.BalanceAdapterNewAPIToken || !reflect.DeepEqual(*b, want) {
		t.Fatalf("got adapter=%q bal=%+v\nwant %+v", adapter, *b, want)
	}
	if statusCalls != 1 {
		t.Fatalf("status calls = %d, want 1", statusCalls)
	}

	// Within 10-minute TTL, /api/status is served from cache for the same target.
	clk.AdvanceTo(clk.Now().Add(9 * time.Minute))
	if _, _, err := r.Balance(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	if statusCalls != 1 {
		t.Fatalf("expected cached /api/status, got %d calls", statusCalls)
	}

	// Different egress target does not share /api/status cache on the same origin.
	otherTarget := c
	otherTarget.Target = egress.Target{Location: egress.LocationMachine, Owner: "o", Machine: "m2"}
	if _, _, err := r.Balance(t.Context(), otherTarget); err != nil {
		t.Fatal(err)
	}
	if statusCalls != 2 {
		t.Fatalf("expected separate /api/status fetch for different target, got %d", statusCalls)
	}

	// Past 10-minute TTL, /api/status is re-fetched; switch to USD.
	clk.AdvanceTo(clk.Now().Add(2 * time.Minute))
	displayType = "USD"
	b, _, err = r.Balance(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	if statusCalls != 3 || b.Currency != "USD" || b.Amount != "8.00" {
		t.Fatalf("after TTL: statusCalls=%d bal=%+v", statusCalls, *b)
	}

	// Unlimited token -> BalanceTotalUsed.
	tokenBody = `{"data":{"object":"token_usage","total_granted":-1,"total_used":1250000,"unlimited_quota":true}}`
	b, _, err = r.Balance(t.Context(), c)
	if err != nil || b.Kind != domain.BalanceTotalUsed || b.Amount != "2.50" || b.Currency != "USD" {
		t.Fatalf("unlimited: %+v, err=%v", b, err)
	}

	// Account-quota mode: unlimited_quota=true with real account remaining quota
	// confirmed by a non-sentinel hard_limit_usd on /v1/dashboard/billing/subscription.
	tokenBody = `{"code":true,"data":{"object":"token_usage","total_available":108496471,"total_granted":112300000,"total_used":3803529,"unlimited_quota":true}}`
	subBody = `{"object":"billing_subscription","hard_limit_usd":224.6}`
	b, _, err = r.Balance(t.Context(), c)
	if err != nil || b.Kind != domain.BalanceAccount || b.Amount != "216.99" || b.Currency != "USD" || b.Low || b.UsedTotal == nil {
		t.Fatalf("account-quota unlimited: %+v, err=%v", b, err)
	}

	// Quota-per-key mode: unlimited key with leftover positive total_available
	// and sentinel hard_limit_usd=100000000 must stay BalanceTotalUsed.
	tokenBody = `{"code":true,"data":{"object":"token_usage","total_available":400000,"total_granted":500000,"total_used":100000,"unlimited_quota":true}}`
	subBody = `{"object":"billing_subscription","hard_limit_usd":100000000}`
	b, _, err = r.Balance(t.Context(), c)
	if err != nil || b.Kind != domain.BalanceTotalUsed || b.Amount != "0.20" || b.Currency != "USD" {
		t.Fatalf("token-quota leftover unlimited: %+v, err=%v", b, err)
	}

	// Account-quota mode at zero balance keeps BalanceAccount with Low=true.
	tokenBody = `{"code":true,"data":{"object":"token_usage","total_available":0,"total_granted":3803529,"total_used":3803529,"unlimited_quota":true}}`
	subBody = `{"object":"billing_subscription","hard_limit_usd":7.61}`
	b, _, err = r.Balance(t.Context(), c)
	if err != nil || b.Kind != domain.BalanceAccount || b.Amount != "0.00" || !b.Low {
		t.Fatalf("account-quota zero: %+v, err=%v", b, err)
	}

	// Transient 503 on /v1/dashboard/billing/subscription surfaces error instead of
	// silently downgrading BalanceAccount to BalanceTotalUsed.
	subStatus = 503
	subBody = `{"error":"busy"}`
	if b, _, err := r.Balance(t.Context(), customChannel(t, rs.URL+"/v1", "sk-relay", domain.BalanceAdapterNewAPIToken)); err == nil || b != nil {
		t.Fatalf("transient subscription failure should fail: bal=%+v err=%v", b, err)
	}
	subStatus = 200
	subBody = ""

	// Scalar user_quota -> BalanceAccount.
	tokenBody = `{"code":true,"data":{"user_quota":0}}`
	b, _, err = r.Balance(t.Context(), c)
	if err != nil || b.Kind != domain.BalanceAccount || b.Amount != "0.00" || !b.Low || b.UsedTotal != nil {
		t.Fatalf("scalar user_quota: %+v, err=%v", b, err)
	}

	// Object user_quota -> BalanceAccount with UsedTotal.
	tokenBody = `{"code":true,"data":{"user_quota":{"total_available":3500000,"total_used":1500000}}}`
	b, _, err = r.Balance(t.Context(), c)
	wantObj := domain.ChannelBalance{
		Kind:      domain.BalanceAccount,
		Amount:    "7.00",
		Currency:  "USD",
		UsedTotal: fp(3.0),
		Adapter:   domain.BalanceAdapterNewAPIToken,
	}
	if err != nil || !reflect.DeepEqual(*b, wantObj) {
		t.Fatalf("object user_quota: got %+v err=%v, want %+v", b, err, wantObj)
	}
}

func TestRelayAdapterSub2APIUsage(t *testing.T) {
	cases := []struct {
		name string
		body string
		want *domain.ChannelBalance
	}{
		{
			"account balance CNY",
			`{"mode":"unrestricted","isValid":true,"unit":"cny","balance":25.5}`,
			&domain.ChannelBalance{Kind: domain.BalanceAccount, Amount: "25.50", Currency: "CNY", Adapter: domain.BalanceAdapterSub2APIUsage},
		},
		{
			"quota remaining with limit and used",
			`{"mode":"quota_limited","isValid":true,"unit":"USD","quota":{"limit":100,"used":40,"remaining":60}}`,
			&domain.ChannelBalance{Kind: domain.BalanceKeyRemaining, Amount: "60.00", Currency: "USD", Limit: fp(100), UsedTotal: fp(40), Adapter: domain.BalanceAdapterSub2APIUsage},
		},
		{
			"top-level remaining invalid marks low",
			`{"mode":"quota_limited","isValid":false,"remaining":12.3}`,
			&domain.ChannelBalance{Kind: domain.BalanceKeyRemaining, Amount: "12.30", Currency: "USD", Low: true, Adapter: domain.BalanceAdapterSub2APIUsage},
		},
		{
			"rate_limits array picks minimum without mislabeling window spend as UsedTotal",
			`{"mode":"quota_limited","isValid":true,"rate_limits":[{"limit":50,"used":10,"remaining":40},{"limit":20,"used":18,"remaining":2}]}`,
			&domain.ChannelBalance{Kind: domain.BalanceKeyRemaining, Amount: "2.00", Currency: "USD", Limit: fp(20), Adapter: domain.BalanceAdapterSub2APIUsage},
		},
		{
			"rate_limits object picks minimum",
			`{"mode":"quota_limited","isValid":true,"rate_limits":{"daily":{"remaining":5},"weekly":{"remaining":25}}}`,
			&domain.ChannelBalance{Kind: domain.BalanceKeyRemaining, Amount: "5.00", Currency: "USD", Adapter: domain.BalanceAdapterSub2APIUsage},
		},
		{
			"missing isValid rejected",
			`{"mode":"quota_limited","balance":10}`,
			nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rs := newRelayServer(t, func(_, path string, _ http.Header, _ string) relayReply {
				if path == "/v1/usage" {
					return relayReply{status: 200, body: tc.body}
				}
				return relayReply{}
			})
			b, adapter, err := newReader(&sender{}).Balance(t.Context(), customChannel(t, rs.URL+"/v1", "sk-s", ""))
			if tc.want == nil {
				if !errors.Is(err, domain.ErrNoBalance) || adapter != domain.BalanceAdapterNone {
					t.Fatalf("got bal=%+v adapter=%q err=%v, want ErrNoBalance/none", b, adapter, err)
				}
				return
			}
			if err != nil || adapter != domain.BalanceAdapterSub2APIUsage || !reflect.DeepEqual(*b, *tc.want) {
				t.Fatalf("got adapter=%q bal=%+v err=%v\nwant %+v", adapter, b, err, *tc.want)
			}
		})
	}
}

func TestRelayAdapterLiteLLMAndCRSAndBillingCompat(t *testing.T) {
	t.Run("litellm limited and unlimited", func(t *testing.T) {
		body := `{"info":{"key_name":"sk-1","spend":12.25,"max_budget":50}}`
		rs := newRelayServer(t, func(_, path string, _ http.Header, _ string) relayReply {
			if path == "/key/info" {
				return relayReply{status: 200, body: body}
			}
			return relayReply{}
		})
		r := newReader(&sender{})
		b, adapter, err := r.Balance(t.Context(), customChannel(t, rs.URL+"/v1", "sk-l", ""))
		want := domain.ChannelBalance{
			Kind: domain.BalanceKeyRemaining, Amount: "37.75", Currency: "USD",
			Limit: fp(50), UsedTotal: fp(12.25), Adapter: domain.BalanceAdapterLiteLLMKey,
		}
		if err != nil || adapter != domain.BalanceAdapterLiteLLMKey || !reflect.DeepEqual(*b, want) {
			t.Fatalf("limited: adapter=%q bal=%+v err=%v", adapter, b, err)
		}

		body = `{"info":{"spend":4.5,"max_budget":null}}`
		b, _, err = r.Balance(t.Context(), customChannel(t, rs.URL+"/v1", "sk-l", domain.BalanceAdapterLiteLLMKey))
		if err != nil || b.Kind != domain.BalanceTotalUsed || b.Amount != "4.50" || b.Adapter != domain.BalanceAdapterLiteLLMKey {
			t.Fatalf("unlimited: bal=%+v err=%v", b, err)
		}
	})

	t.Run("crs stats POST body without auth header", func(t *testing.T) {
		body := `{"success":true,"data":{"limits":{"totalCostLimit":20,"currentTotalCost":7.5}}}`
		rs := newRelayServer(t, func(method, path string, h http.Header, reqBody string) relayReply {
			if path == "/apiStats/api/user-stats" {
				if method != http.MethodPost || h.Get("Authorization") != "" || h.Get("Content-Type") != "application/json" {
					t.Errorf("bad crs request: %s auth=%q ct=%q", method, h.Get("Authorization"), h.Get("Content-Type"))
				}
				var got struct {
					APIKey string `json:"apiKey"`
				}
				if err := json.Unmarshal([]byte(reqBody), &got); err != nil || got.APIKey != "sk-crs" {
					t.Errorf("crs body = %q", reqBody)
				}
				return relayReply{status: 200, body: body}
			}
			return relayReply{}
		})
		r := newReader(&sender{})
		b, adapter, err := r.Balance(t.Context(), customChannel(t, rs.URL+"/v1", "sk-crs", ""))
		want := domain.ChannelBalance{
			Kind: domain.BalanceKeyRemaining, Amount: "12.50", Currency: "USD",
			Limit: fp(20), UsedTotal: fp(7.5), Adapter: domain.BalanceAdapterCRSStats,
		}
		if err != nil || adapter != domain.BalanceAdapterCRSStats || !reflect.DeepEqual(*b, want) {
			t.Fatalf("crs total: adapter=%q bal=%+v err=%v", adapter, b, err)
		}

		// DailyCostLimit must NOT mislabel daily spend as UsedTotal.
		body = `{"success":true,"data":{"limits":{"dailyCostLimit":10,"currentDailyCost":4}}}`
		b, _, err = r.Balance(t.Context(), customChannel(t, rs.URL+"/v1", "sk-crs", domain.BalanceAdapterCRSStats))
		if err != nil || b.Kind != domain.BalanceKeyRemaining || b.Amount != "6.00" || b.Limit == nil || *b.Limit != 10 || b.UsedTotal != nil {
			t.Fatalf("crs daily: bal=%+v err=%v", b, err)
		}

		body = `{"success":true,"data":{"usage":{"total":{"cost":3.25}}}}`
		b, _, err = r.Balance(t.Context(), customChannel(t, rs.URL+"/v1", "sk-crs", domain.BalanceAdapterCRSStats))
		if err != nil || b.Kind != domain.BalanceTotalUsed || b.Amount != "3.25" {
			t.Fatalf("crs usage only: bal=%+v err=%v", b, err)
		}

		// Limit without spend field must not fabricate full remaining balance.
		body = `{"success":true,"data":{"limits":{"totalCostLimit":20}}}`
		if _, adapter, err := r.Balance(t.Context(), customChannel(t, rs.URL+"/v1", "sk-crs", "")); !errors.Is(err, domain.ErrNoBalance) || adapter != domain.BalanceAdapterNone {
			t.Fatalf("crs limit without used: adapter=%q err=%v", adapter, err)
		}

		// Machine relay skips CRS so the API key never enters plaintext Body.
		rs.reset()
		body = `{"success":true,"data":{"limits":{"totalCostLimit":20,"currentTotalCost":7.5}}}`
		mc := customChannel(t, rs.URL+"/v1", "sk-crs", "")
		mc.Target = egress.Target{Location: egress.LocationMachine, Owner: "o", Machine: "m1"}
		if _, adapter, err := r.Balance(t.Context(), mc); !errors.Is(err, domain.ErrNoBalance) || adapter != domain.BalanceAdapterNone {
			t.Fatalf("crs on machine: adapter=%q err=%v", adapter, err)
		}
		if slices.Contains(rs.paths(), "POST /apiStats/api/user-stats") {
			t.Fatalf("machine relay must not POST key in body: %v", rs.paths())
		}
	})

	t.Run("billing compat uses origin /v1 even on non-/v1 base URLs", func(t *testing.T) {
		subBody := `{"object":"billing_subscription","hard_limit_usd":30}`
		usageBody := `{"total_usage":1250}`
		rs := newRelayServer(t, func(_, path string, _ http.Header, _ string) relayReply {
			switch path {
			case "/v1/dashboard/billing/subscription":
				return relayReply{status: 200, body: subBody}
			case "/v1/dashboard/billing/usage?start_date=1970-01-01&end_date=2026-06-16":
				return relayReply{status: 200, body: usageBody}
			}
			return relayReply{}
		})
		clk := logicalclock.New(time.Date(2026, 6, 15, 8, 30, 0, 0, time.UTC))
		r := NewReader(&sender{}, clk)
		// Base URL without /v1 (Anthropic/Gemini-style custom relay).
		b, adapter, err := r.Balance(t.Context(), customChannel(t, rs.URL+"/v1beta", "sk-b", ""))
		want := domain.ChannelBalance{
			Kind: domain.BalanceKeyRemaining, Amount: "17.50", Currency: "USD",
			Limit: fp(30), UsedTotal: fp(12.5), Adapter: domain.BalanceAdapterBillingCompat,
		}
		if err != nil || adapter != domain.BalanceAdapterBillingCompat || !reflect.DeepEqual(*b, want) {
			t.Fatalf("billing limited: adapter=%q bal=%+v err=%v", adapter, b, err)
		}

		// High sentinel hard_limit_usd falls back to BalanceTotalUsed.
		subBody = `{"object":"billing_subscription","hard_limit_usd":100000000}`
		usageBody = `{"used_usd":9.1}`
		b, _, err = r.Balance(t.Context(), customChannel(t, rs.URL, "sk-b", domain.BalanceAdapterBillingCompat))
		if err != nil || b.Kind != domain.BalanceTotalUsed || b.Amount != "9.10" {
			t.Fatalf("billing unlimited: bal=%+v err=%v", b, err)
		}

		// Direct balance field skips usage request.
		rs.reset()
		subBody = `{"balance":42}`
		b, _, err = r.Balance(t.Context(), customChannel(t, rs.URL, "sk-b", domain.BalanceAdapterBillingCompat))
		if err != nil || b.Kind != domain.BalanceAccount || b.Amount != "42.00" || len(rs.paths()) != 1 {
			t.Fatalf("billing account: bal=%+v err=%v paths=%v", b, err, rs.paths())
		}

		// Top-level error object is rejected.
		subBody = `{"error":{"message":"disabled"},"hard_limit_usd":30}`
		if _, adapter, err := r.Balance(t.Context(), customChannel(t, rs.URL+"/v1", "sk-b", "")); !errors.Is(err, domain.ErrNoBalance) || adapter != domain.BalanceAdapterNone {
			t.Fatalf("billing error: adapter=%q err=%v", adapter, err)
		}
	})
}

func TestRelayAdapterUserBalance(t *testing.T) {
	body := `{"total_balance":18.4,"subscription_balance":10,"pay_as_you_go_balance":8.4,"balance":18.4}`
	rs := newRelayServer(t, func(_, path string, h http.Header, _ string) relayReply {
		if path == "/api/v1/user/balance" {
			if h.Get("Authorization") != "Bearer cr_test" {
				t.Errorf("missing bearer on %s", path)
			}
			return relayReply{status: 200, body: body}
		}
		return relayReply{}
	})
	r := newReader(&sender{})

	b, adapter, err := r.Balance(t.Context(), customChannel(t, rs.URL+"/v1", "cr_test", ""))
	want := domain.ChannelBalance{
		Kind: domain.BalanceAccount, Amount: "18.40", Currency: "USD", Adapter: domain.BalanceAdapterUserBalance,
	}
	if err != nil || adapter != domain.BalanceAdapterUserBalance || !reflect.DeepEqual(*b, want) {
		t.Fatalf("positive: adapter=%q bal=%+v err=%v", adapter, b, err)
	}

	body = `{"total_balance":0,"subscription_balance":0,"pay_as_you_go_balance":0}`
	b, _, err = r.Balance(t.Context(), customChannel(t, rs.URL+"/v1", "cr_test", domain.BalanceAdapterUserBalance))
	if err != nil || b.Kind != domain.BalanceAccount || b.Amount != "0.00" || !b.Low {
		t.Fatalf("zero: bal=%+v err=%v", b, err)
	}

	// Generic total_balance without companion wallet fields must not false-match.
	body = `{"total_balance":10}`
	if _, adapter, err := r.Balance(t.Context(), customChannel(t, rs.URL+"/v1", "cr_test", "")); !errors.Is(err, domain.ErrNoBalance) || adapter != domain.BalanceAdapterNone {
		t.Fatalf("missing companions: adapter=%q err=%v", adapter, err)
	}
}

func TestRelayDetectionOrderPinningIsolationAndNoneRules(t *testing.T) {
	t.Run("oneapi header tries billing_compat second", func(t *testing.T) {
		rs := newRelayServer(t, func(_, path string, _ http.Header, _ string) relayReply {
			switch path {
			case "/v1/models":
				return relayReply{
					status: 200,
					body:   `{"data":[{"id":"m1"}]}`,
					header: http.Header{"X-Oneapi-Request-Id": {"req-1"}},
				}
			case "/v1/dashboard/billing/subscription":
				return relayReply{status: 200, body: `{"balance":9.5}`}
			}
			return relayReply{}
		})
		res := newReader(&sender{}).Probe(t.Context(), customChannel(t, rs.URL+"/v1", "sk-1", ""))
		if res.Auth != domain.AuthOK || res.BalanceAdapter != domain.BalanceAdapterBillingCompat ||
			res.Balance == nil || res.Balance.Amount != "9.50" || res.Balance.Adapter != domain.BalanceAdapterBillingCompat {
			t.Fatalf("probe = %+v", res)
		}
		wantPaths := []string{"GET /v1/models", "GET /api/usage/token/", "GET /v1/dashboard/billing/subscription"}
		if !slices.Equal(rs.paths(), wantPaths) {
			t.Fatalf("paths = %v, want %v", rs.paths(), wantPaths)
		}
	})

	t.Run("pinned none makes zero requests and pinned concrete makes one", func(t *testing.T) {
		rs := newRelayServer(t, func(_, path string, _ http.Header, _ string) relayReply {
			if path == "/key/info" {
				return relayReply{status: 200, body: `{"info":{"spend":1.2,"key_name":"k"}}`}
			}
			return relayReply{}
		})
		r := newReader(&sender{})
		if _, adapter, err := r.Balance(t.Context(), customChannel(t, rs.URL+"/v1", "sk-1", domain.BalanceAdapterNone)); !errors.Is(err, domain.ErrNoBalance) || adapter != "" {
			t.Fatalf("pinned none: adapter=%q err=%v", adapter, err)
		}
		if len(rs.paths()) != 0 {
			t.Fatalf("pinned none made requests: %v", rs.paths())
		}

		// Pinned concrete adapter makes only that single request.
		rs.reset()
		b, adapter, err := r.Balance(t.Context(), customChannel(t, rs.URL+"/v1", "sk-1", domain.BalanceAdapterLiteLLMKey))
		if err != nil || adapter != domain.BalanceAdapterLiteLLMKey || b.Adapter != domain.BalanceAdapterLiteLLMKey || !slices.Equal(rs.paths(), []string{"GET /key/info"}) {
			t.Fatalf("pinned concrete: adapter=%q bal=%+v err=%v paths=%v", adapter, b, err, rs.paths())
		}
	})

	t.Run("speculative failures never poison Probe auth and transient skips none", func(t *testing.T) {
		rs := newRelayServer(t, func(_, path string, _ http.Header, _ string) relayReply {
			switch path {
			case "/v1/models":
				return relayReply{status: 200, body: `{"data":[{"id":"m1"}]}`}
			case "/api/usage/token/":
				return relayReply{status: 401, body: `{"error":"unauthorized"}`}
			case "/v1/usage":
				return relayReply{status: 503, body: `{"error":"busy"}`}
			}
			return relayReply{}
		})
		res := newReader(&sender{}).Probe(t.Context(), customChannel(t, rs.URL+"/v1", "sk-1", ""))
		if res.Auth != domain.AuthOK || res.Error != nil || res.Balance != nil || res.BalanceAdapter != "" {
			t.Fatalf("transient probe poisoned result: %+v", res)
		}
	})

	t.Run("standalone balance auth refusals (401 and 400 API_KEY_INVALID) do not persist none", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			status int
			body   string
		}{
			{"401 unauthorized", 401, `{"error":"bad key"}`},
			{"400 API_KEY_INVALID", 400, `{"error":{"status":"INVALID_ARGUMENT","message":"API_KEY_INVALID"}}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				rs := newRelayServer(t, func(_, _ string, _ http.Header, _ string) relayReply {
					return relayReply{status: tc.status, body: tc.body}
				})
				_, adapter, err := newReader(&sender{}).Balance(t.Context(), customChannel(t, rs.URL+"/v1", "sk-bad", ""))
				var pe *domain.ProbeError
				if !errors.As(err, &pe) || pe.Kind != domain.ProbeAuth || adapter != "" {
					t.Fatalf("%s: adapter=%q err=%v", tc.name, adapter, err)
				}
			})
		}
	})

	t.Run("probe persists none only when AuthOK", func(t *testing.T) {
		rs := newRelayServer(t, func(_, path string, _ http.Header, _ string) relayReply {
			if path == "/v1/models" {
				return relayReply{status: 200, body: `{"data":[{"id":"m1"}]}`}
			}
			return relayReply{status: 404, body: `{}`}
		})
		res := newReader(&sender{}).Probe(t.Context(), customChannel(t, rs.URL+"/v1", "sk-ok", ""))
		if res.Auth != domain.AuthOK || res.BalanceAdapter != domain.BalanceAdapterNone {
			t.Fatalf("auth ok no balance: %+v", res)
		}

		rs404 := newRelayServer(t, func(_, _ string, _ http.Header, _ string) relayReply {
			return relayReply{status: 404, body: `{}`}
		})
		res = newReader(&sender{}).Probe(t.Context(), customChannel(t, rs404.URL+"/v1", "sk-ok", ""))
		if res.Auth != domain.AuthUnknown || res.BalanceAdapter != "" {
			t.Fatalf("models 404 must not persist none: %+v", res)
		}
	})

	t.Run("preset without balance never probes speculative endpoints", func(t *testing.T) {
		u := newUpstream(t, map[string]reply{"/v1/models": {200, `{"data":[{"id":"m1"}]}`}})
		res := newReader(&sender{}).Probe(t.Context(), channel(t, u, "openai", "sk-test"))
		if res.Auth != domain.AuthOK || res.Balance != nil || res.BalanceAdapter != "" || u.count() != 1 {
			t.Fatalf("preset probed extra paths: res=%+v count=%d", res, u.count())
		}
	})

	t.Run("sub-path prefix is preserved as bound on shared host", func(t *testing.T) {
		rs := newRelayServer(t, func(_, path string, _ http.Header, _ string) relayReply {
			switch path {
			case "/tenant-a/api/usage/token/":
				return relayReply{status: 200, body: `{"code":true,"data":{"object":"token_usage","total_granted":1000000,"total_used":250000,"total_available":750000,"unlimited_quota":false}}`}
			case "/tenant-a/api/status":
				return relayReply{status: 200, body: `{"data":{"quota_per_unit":500000,"quota_display_type":"USD"}}`}
			}
			return relayReply{}
		})
		b, adapter, err := newReader(&sender{}).Balance(t.Context(), customChannel(t, rs.URL+"/tenant-a/v1", "sk-t", ""))
		if err != nil || adapter != domain.BalanceAdapterNewAPIToken || b.Amount != "1.50" {
			t.Fatalf("sub-path: adapter=%q bal=%+v err=%v paths=%v", adapter, b, err, rs.paths())
		}
		for _, p := range rs.paths() {
			if p != "GET /tenant-a/api/usage/token/" && p != "GET /tenant-a/api/status" {
				t.Fatalf("escaped tenant path: %v", rs.paths())
			}
		}
	})

	t.Run("auth refusal on one adapter plus 404 on others returns ProbeAuth without caching none", func(t *testing.T) {
		rs := newRelayServer(t, func(_, path string, _ http.Header, _ string) relayReply {
			if path == "/api/usage/token/" {
				return relayReply{status: 401, body: `{"error":"invalid token"}`}
			}
			return relayReply{status: 404, body: `{}`}
		})
		_, adapter, err := newReader(&sender{}).Balance(t.Context(), customChannel(t, rs.URL+"/v1", "sk-bad", ""))
		var pe *domain.ProbeError
		if !errors.As(err, &pe) || pe.Kind != domain.ProbeAuth || adapter != "" {
			t.Fatalf("mixed 401+404: adapter=%q err=%v", adapter, err)
		}
	})

	t.Run("transient /api/status failure without prior cache fails transiently instead of wrong unit", func(t *testing.T) {
		rs := newRelayServer(t, func(_, path string, _ http.Header, _ string) relayReply {
			switch path {
			case "/api/usage/token/":
				return relayReply{status: 200, body: `{"code":true,"data":{"object":"token_usage","total_granted":1000000,"total_used":0,"total_available":1000000,"unlimited_quota":false}}`}
			case "/api/status":
				return relayReply{status: 503, body: `{"error":"busy"}`}
			}
			return relayReply{}
		})
		b, adapter, err := newReader(&sender{}).Balance(t.Context(), customChannel(t, rs.URL+"/v1", "sk-1", ""))
		if err == nil || b != nil || adapter != "" {
			t.Fatalf("transient /api/status should fail cleanly: adapter=%q bal=%+v err=%v", adapter, b, err)
		}
	})
}
