package probe

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
)

const (
	statusTTL          = 10 * time.Minute
	defaultQuotaUnit   = 500000.0
	maxStatusCacheSize = 128
	unlimitedHardLimit = 1_000_000.0
)

type statusKey struct {
	target egress.Target
	root   string
}

type statusEntry struct {
	quotaPerUnit float64
	displayType  string
	exchangeRate float64
	at           time.Time
}

type relayTry struct {
	balance   *domain.ChannelBalance
	res       result
	transient bool
	nonAuth   bool
}

type relayProbe struct {
	id              string
	gatewayPriority bool
	run             func(r *Reader, ctx context.Context, c app.ProbeChannel, root string, memo *billingMemo) relayTry
}

var (
	relayProbes = []relayProbe{
		{id: "newapi_token", gatewayPriority: true, run: func(r *Reader, ctx context.Context, c app.ProbeChannel, root string, memo *billingMemo) relayTry {
			return r.tryNewAPIToken(ctx, c, root, memo)
		}},
		{id: "sub2api_usage", run: func(r *Reader, ctx context.Context, c app.ProbeChannel, root string, _ *billingMemo) relayTry {
			return r.trySub2APIUsage(ctx, c, root)
		}},
		{id: "litellm_key", run: func(r *Reader, ctx context.Context, c app.ProbeChannel, root string, _ *billingMemo) relayTry {
			return r.tryLiteLLMKey(ctx, c, root)
		}},
		{id: "crs_stats", run: func(r *Reader, ctx context.Context, c app.ProbeChannel, root string, _ *billingMemo) relayTry {
			return r.tryCRSStats(ctx, c, root)
		}},
		{id: "user_balance", run: func(r *Reader, ctx context.Context, c app.ProbeChannel, root string, _ *billingMemo) relayTry {
			return r.tryUserBalance(ctx, c, root)
		}},
		{id: "billing_compat", gatewayPriority: true, run: func(r *Reader, ctx context.Context, c app.ProbeChannel, root string, memo *billingMemo) relayTry {
			return r.tryBillingCompat(ctx, c, root, memo)
		}},
	}
	relayProtocolSuffixes = []string{
		"/openai/v1",
		"/api/v1",
		"/v1beta",
		"/v1alpha",
		"/v1",
		"/anthropic",
		"/gemini",
	}
)

func relayOrder(modelsHeader http.Header) []relayProbe {
	if !hasGatewayRequestHeader(modelsHeader) {
		return relayProbes
	}
	order := make([]relayProbe, 0, len(relayProbes))
	for _, p := range relayProbes {
		if p.gatewayPriority {
			order = append(order, p)
		}
	}
	for _, p := range relayProbes {
		if !p.gatewayPriority {
			order = append(order, p)
		}
	}
	return order
}

func findRelayProbe(id string) (relayProbe, bool) {
	for _, p := range relayProbes {
		if p.id == id {
			return p, true
		}
	}
	return relayProbe{}, false
}

// trimTrailingSegment strips seg (case-insensitively) from a slash-trimmed URL
// path when it matches the whole path or a clean path-segment suffix.
func trimTrailingSegment(p, seg string) (string, bool) {
	if strings.EqualFold(p, seg) {
		return "", true
	}
	if len(p) > len(seg) && strings.EqualFold(p[len(p)-len(seg):], seg) {
		return p[:len(p)-len(seg)], true
	}
	return p, false
}

// relayRoot strips at most one known trailing API protocol suffix while
// preserving any shared-host deployment prefix (e.g. /tenant-a/v1 -> /tenant-a)
// so balance requests stay within the channel's path boundary.
func relayRoot(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	p := strings.TrimRight(u.Path, "/")
	for _, suf := range relayProtocolSuffixes {
		if trimmed, ok := trimTrailingSegment(p, suf); ok {
			p = trimmed
			break
		}
	}
	return u.Scheme + "://" + u.Host + p
}

// mayProbeRelayBalance skips speculative custom-relay balance requests when
// the channel's model list failed with auth, redirect, transport, or 5xx.
func mayProbeRelayBalance(auth domain.ProbeAuthResult, hasList bool, list result) bool {
	if auth == domain.AuthOK {
		return true
	}
	return hasList && list.Err != nil && list.Err.Kind == domain.ProbeHTTP &&
		(list.Err.Status == http.StatusNotFound || list.Err.Status == http.StatusMethodNotAllowed)
}

func (r *Reader) probeRelayBalance(ctx context.Context, c app.ProbeChannel, modelsHeader http.Header, allowNone bool) (*domain.ChannelBalance, string) {
	b, adapter, _ := r.runRelayBalance(ctx, c, modelsHeader, true, allowNone) // speculative balance errors never override Probe's auth/model judgement
	return b, adapter
}

func (r *Reader) readRelayBalance(ctx context.Context, c app.ProbeChannel) (*domain.ChannelBalance, string, error) {
	return r.runRelayBalance(ctx, c, nil, false, false)
}

func (r *Reader) runRelayBalance(ctx context.Context, c app.ProbeChannel, modelsHeader http.Header, fromProbe, allowNone bool) (*domain.ChannelBalance, string, error) {
	pinned := c.Channel.BalanceAdapter()
	if pinned == domain.BalanceAdapterNone {
		return nil, "", domain.ErrNoBalance
	}
	root := relayRoot(c.Channel.BaseURL())
	if root == "" {
		return nil, "", domain.ErrNoBalance
	}
	var memo billingMemo
	if pinned != "" {
		var t relayTry
		if p, ok := findRelayProbe(pinned); ok {
			t = p.run(r, ctx, c, root, &memo)
		}
		if t.balance != nil {
			t.balance.Adapter = pinned
			return t.balance, pinned, nil
		}
		if t.res.Err != nil {
			return nil, "", t.res.Err
		}
		return nil, "", &domain.ProbeError{Kind: domain.ProbeHTTP, Status: http.StatusOK}
	}

	var (
		anyTransient      bool
		anyNonAuth        bool
		firstTransientErr *domain.ProbeError
		firstAuthErr      *domain.ProbeError
	)
	for _, probe := range relayOrder(modelsHeader) {
		t := probe.run(r, ctx, c, root, &memo)
		if t.balance != nil {
			t.balance.Adapter = probe.id
			return t.balance, probe.id, nil
		}
		if t.transient {
			anyTransient = true
			if firstTransientErr == nil {
				firstTransientErr = t.res.Err
			}
		}
		if t.nonAuth {
			anyNonAuth = true
		}
		if t.res.Err != nil && t.res.Err.Kind == domain.ProbeAuth && firstAuthErr == nil {
			firstAuthErr = t.res.Err
		}
	}

	if fromProbe {
		if !anyTransient && firstAuthErr == nil && allowNone {
			return nil, domain.BalanceAdapterNone, domain.ErrNoBalance
		}
		return nil, "", domain.ErrNoBalance
	}
	if anyTransient {
		return nil, "", firstTransientErr
	}
	if firstAuthErr != nil {
		return nil, "", firstAuthErr
	}
	if anyNonAuth {
		return nil, domain.BalanceAdapterNone, domain.ErrNoBalance
	}
	return nil, "", domain.ErrNoBalance
}

func hasGatewayRequestHeader(h http.Header) bool {
	return h != nil && (h.Get("X-Oneapi-Request-Id") != "" || h.Get("X-Veloera-Request-Id") != "")
}

func failTry(res result) relayTry {
	return relayTry{res: res, transient: isTransient(res), nonAuth: isNonAuthHTTP(res)}
}

func isTransient(res result) bool {
	if res.Err == nil {
		return false
	}
	return res.Err.Kind == domain.ProbeNetwork || res.Err.Status == http.StatusTooManyRequests || res.Err.Status >= 500
}

func isNonAuthHTTP(res result) bool {
	if res.OK {
		return true
	}
	if res.Err == nil || res.Err.Status == 0 {
		return false
	}
	return res.Err.Kind != domain.ProbeAuth && res.Err.Kind != domain.ProbeNetwork
}

func (r *Reader) relayStatus(ctx context.Context, c app.ProbeChannel, root string) (statusEntry, result, bool) {
	key := statusKey{target: c.Target, root: root}
	now := r.clock.Now()
	r.mu.Lock()
	prev, hasPrev := r.statuses[key]
	r.mu.Unlock()
	if hasPrev && now.Sub(prev.at) < statusTTL {
		return prev, result{}, true
	}

	entry := statusEntry{quotaPerUnit: defaultQuotaUnit}
	res := r.get(ctx, c, request{url: join(root, "/api/status"), bound: root})
	if !res.OK {
		if isTransient(res) {
			if hasPrev {
				return prev, result{}, true
			}
			return statusEntry{}, res, false
		}
		return entry, res, true
	}
	var v struct {
		Data *struct {
			QuotaPerUnit     num    `json:"quota_per_unit"`
			QuotaDisplayType string `json:"quota_display_type"`
			USDExchangeRate  num    `json:"usd_exchange_rate"`
		} `json:"data"`
	}
	if json.Unmarshal(res.body, &v) != nil || v.Data == nil {
		return entry, res, true
	}
	if v.Data.QuotaPerUnit.ok && v.Data.QuotaPerUnit.v > 0 {
		entry.quotaPerUnit = v.Data.QuotaPerUnit.v
	}
	entry.displayType = strings.ToUpper(strings.TrimSpace(v.Data.QuotaDisplayType))
	if v.Data.USDExchangeRate.ok && v.Data.USDExchangeRate.v > 0 {
		entry.exchangeRate = v.Data.USDExchangeRate.v
	}
	entry.at = r.clock.Now()
	r.mu.Lock()
	if r.statuses == nil {
		r.statuses = make(map[statusKey]statusEntry)
	}
	if _, exists := r.statuses[key]; !exists && len(r.statuses) >= maxStatusCacheSize {
		for k, e := range r.statuses {
			if entry.at.Sub(e.at) >= statusTTL {
				delete(r.statuses, k)
			}
		}
		if len(r.statuses) >= maxStatusCacheSize {
			var oldestKey statusKey
			var oldestAt time.Time
			first := true
			for k, e := range r.statuses {
				if first || e.at.Before(oldestAt) {
					oldestKey, oldestAt, first = k, e.at, false
				}
			}
			delete(r.statuses, oldestKey)
		}
	}
	r.statuses[key] = entry
	r.mu.Unlock()
	return entry, res, true
}

func parseUserQuota(raw json.RawMessage) (avail, used num, ok bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return num{}, num{}, false
	}
	if trimmed[0] == '{' {
		var obj struct {
			TotalAvailable num `json:"total_available"`
			TotalUsed      num `json:"total_used"`
		}
		if json.Unmarshal(trimmed, &obj) == nil && obj.TotalAvailable.ok {
			return obj.TotalAvailable, obj.TotalUsed, true
		}
		return num{}, num{}, false
	}
	var scalar num
	if json.Unmarshal(trimmed, &scalar) == nil && scalar.ok {
		return scalar, num{}, true
	}
	return num{}, num{}, false
}

func remainingCost(res result, limit, used float64, hasUsed bool) relayTry {
	rem := limit - used
	if !finite(rem) {
		return relayTry{res: res, nonAuth: true}
	}
	b := &domain.ChannelBalance{Kind: domain.BalanceKeyRemaining, Amount: money(rem), Currency: "USD", Limit: &limit, Low: rem <= 0}
	if hasUsed {
		b.UsedTotal = &used
	}
	return relayTry{res: res, balance: b}
}

func hasJSONError(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return false
	}
	s := string(trimmed)
	return s != "null" && s != "false" && s != `""`
}
