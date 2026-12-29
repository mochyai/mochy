package domain

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

// ProbeKind is why one read of a channel failed (main #161).
type ProbeKind string

const (
	ProbeAuth    ProbeKind = "auth"
	ProbeNetwork ProbeKind = "network"
	ProbeRegion  ProbeKind = "region"
	ProbeQuota   ProbeKind = "quota"
	ProbeHTTP    ProbeKind = "http"
)

// ProbeError is why one read of a channel failed: its kind and, for an
// answer, the HTTP status. Never the upstream's own text.
type ProbeError struct {
	Kind   ProbeKind
	Status int
}

func (e *ProbeError) Error() string { return "channel read failed: " + string(e.Kind) }

// ErrNoBalance: the channel reports no balance a key can read.
var ErrNoBalance = errors.New("channel reports no balance")

// ClassifyProbe says why an upstream refused a read, by its status and the
// codes its error body carries (lowercased, without spaces).
func ClassifyProbe(status int, body []byte) *ProbeError {
	text := strings.Join(strings.Fields(strings.ToLower(string(body))), "")
	has := func(subs ...string) bool {
		return slices.ContainsFunc(subs, func(s string) bool { return strings.Contains(text, s) })
	}
	kind := ProbeHTTP
	switch {
	case status == http.StatusPaymentRequired:
		kind = ProbeQuota
	case status == http.StatusTooManyRequests && has("credit_balance_exhausted", "exceeded_current_quota_error", "insufficient_quota"):
		kind = ProbeQuota
	// Anthropic refuses the server's region with 403 {"type":"forbidden",
	// "message":"Request not allowed"}; OpenAI names the region outright.
	case status == http.StatusForbidden && has("requestnotallowed", `"type":"forbidden"`, "unsupported_country_region_territory"):
		kind = ProbeRegion
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		kind = ProbeAuth
	// Gemini answers a bad key with 400 API_KEY_INVALID.
	case status == http.StatusBadRequest && has("api_key_invalid", "apikeynotvalid"):
		kind = ProbeAuth
	}
	return &ProbeError{Kind: kind, Status: status}
}

// ProbeAuthResult is whether a channel's key works.
type ProbeAuthResult string

const (
	AuthOK      ProbeAuthResult = "ok"
	AuthInvalid ProbeAuthResult = "invalid"
	AuthUnknown ProbeAuthResult = "unknown"
)

// ProbeOutcome is one request of a read: Keyed when it carried the key, so
// its answer says whether the key works; OK for a 2xx, else Err.
type ProbeOutcome struct {
	Keyed bool
	OK    bool
	Err   *ProbeError
}

// JudgeProbe decides the key from every request that carried it: one 2xx
// and it works, else a refusal of the key and it does not. The error is
// what the user is told: on a working key a spent balance, on a refused one
// the refusal, on an unknown one the first thing that went wrong other than
// a refusal of a request that carried no key.
func JudgeProbe(all []ProbeOutcome) (ProbeAuthResult, *ProbeError) {
	auth := AuthUnknown
	for _, r := range all {
		if r.Keyed && r.OK {
			auth = AuthOK
			break
		}
		if r.Keyed && r.Err != nil && r.Err.Kind == ProbeAuth {
			auth = AuthInvalid
		}
	}
	first := func(kinds ...ProbeKind) *ProbeError {
		for _, r := range all {
			if r.Err != nil && slices.Contains(kinds, r.Err.Kind) {
				return r.Err
			}
		}
		return nil
	}
	switch auth {
	case AuthOK:
		return auth, first(ProbeQuota)
	case AuthInvalid:
		return auth, first(ProbeAuth)
	}
	return auth, first(ProbeNetwork, ProbeRegion, ProbeQuota, ProbeHTTP)
}

// ChannelModel is one model a channel lists, with what it says of it.
// Prices are per million tokens.
type ChannelModel struct {
	ID, Name                 string
	ContextWindow, MaxOutput int
	PriceIn, PriceOut        *float64
	PriceCurrency            string
	Free                     bool
}

// BalanceKind is what a balance counts: the account's balance, what is
// left of the key's limit, this month's spend, or total spend.
type BalanceKind string

const (
	BalanceAccount      BalanceKind = "account"
	BalanceKeyRemaining BalanceKind = "key_remaining"
	BalanceMonthUsed    BalanceKind = "month_used"
	BalanceTotalUsed    BalanceKind = "total_used"
)

// BalanceAdapterNone records that a custom channel was probed and exposes no
// recognized balance endpoint.
const BalanceAdapterNone = "none"

// ParseBalanceAdapter validates a cached balance adapter wire token; "" clears
// the cached adapter so the next probe detects again.
func ParseBalanceAdapter(s string) (string, error) {
	switch s {
	case "", BalanceAdapterNone, "newapi_token", "sub2api_usage",
		"litellm_key", "crs_stats", "user_balance", "billing_compat":
		return s, nil
	}
	return "", fmt.Errorf("%w: %q", ErrInvalidBalanceAdapter, s)
}

// ChannelBalance is what a channel's balance endpoint says. Amount is text
// to show as it is: the channel's own when it gives text, else its number
// to two decimals.
type ChannelBalance struct {
	Kind             BalanceKind
	Amount           string
	Currency         string
	Limit            *float64
	UsedMonth        *float64
	UsedTotal        *float64
	FreeRequestsLeft *int
	Low              bool
	Adapter          string
}

// ProbeResult is one read of a channel: whether its key works, its models
// (never nil), its balance, any detected custom-relay balance adapter, and
// for custom drafts any auto-detected request protocols and sub-base endpoints.
type ProbeResult struct {
	Auth              ProbeAuthResult
	Error             *ProbeError
	Models            []ChannelModel
	ModelsError       *ProbeError
	Balance           *ChannelBalance
	BalanceAdapter    string
	DetectedFormats   []Format
	DetectedEndpoints Endpoints
}
