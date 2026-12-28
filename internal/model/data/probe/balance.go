package probe

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
)

type balanceParser func(body []byte, currency string) (*domain.ChannelBalance, error)

var balanceSchemas = map[string]balanceParser{
	domain.BalanceSchemaWalletInfos:      func(body []byte, _ string) (*domain.ChannelBalance, error) { return parseWalletInfosBalance(body) },
	domain.BalanceSchemaAvailableBalance: parseAvailableBalance,
	domain.BalanceSchemaKeyQuota:         func(body []byte, _ string) (*domain.ChannelBalance, error) { return parseKeyQuotaBalance(body) },
	domain.BalanceSchemaUserInfoTotal:    parseUserInfoTotalBalance,
}

// Balance reads c's balance alone and reports any newly detected custom-relay
// balance adapter.
func (r *Reader) Balance(ctx context.Context, c app.ProbeChannel) (*domain.ChannelBalance, string, error) {
	if c.HasPreset {
		if c.Preset.BalancePath == "" || balanceSchemas[c.Preset.BalanceSchema] == nil {
			return nil, "", domain.ErrNoBalance
		}
		b, res := r.balance(ctx, c)
		if res.Err != nil {
			return nil, "", res.Err
		}
		return b, "", nil
	}
	if c.Key.Reveal() == "" {
		return nil, "", domain.ErrNoBalance
	}
	return r.readRelayBalance(ctx, c)
}

// balance reads c's balance; the result says whether the key worked.
func (r *Reader) balance(ctx context.Context, c app.ProbeChannel) (*domain.ChannelBalance, result) {
	parse := balanceSchemas[c.Preset.BalanceSchema]
	if parse == nil {
		return nil, result{}
	}
	base := c.Channel.BaseURL()
	res := r.get(ctx, c, request{url: join(base, c.Preset.BalancePath), auth: bearer(c.Key), bound: base, keyed: true})
	if !res.OK {
		return nil, res
	}
	b, err := parse(res.body, c.Preset.Currency)
	if err != nil {
		// The key worked; only the answer is not understood.
		res.Err = &domain.ProbeError{Kind: domain.ProbeHTTP, Status: 200}
		return nil, res
	}
	return b, res
}

// Prefer CNY, otherwise the first entry. An empty wallet can give way
// to a funded one, but never hide a debt. Keep the original amount text.
func parseWalletInfosBalance(body []byte) (*domain.ChannelBalance, error) {
	var v struct {
		IsAvailable  *bool `json:"is_available"`
		BalanceInfos []struct {
			Currency     string `json:"currency"`
			TotalBalance string `json:"total_balance"`
		} `json:"balance_infos"`
	}
	if err := json.Unmarshal(body, &v); err != nil || len(v.BalanceInfos) == 0 {
		return nil, errShape
	}
	info := v.BalanceInfos[0]
	for _, i := range v.BalanceInfos {
		if i.Currency == "CNY" {
			info = i
			break
		}
	}
	amount, err := strconv.ParseFloat(strings.TrimSpace(info.TotalBalance), 64)
	if err != nil {
		return nil, errShape
	}
	if amount == 0 {
		for _, other := range v.BalanceInfos {
			value, err := strconv.ParseFloat(strings.TrimSpace(other.TotalBalance), 64)
			if err == nil && finite(value) && value > 0 {
				info, amount = other, value
				break
			}
		}
	}
	low := amount <= 0 || (v.IsAvailable != nil && !*v.IsAvailable)
	return &domain.ChannelBalance{Kind: domain.BalanceAccount, Amount: info.TotalBalance, Currency: info.Currency, Low: low}, nil
}

// parseAvailableBalance reads an available_balance envelope whose response
// omits the currency, using the preset's configured currency.
func parseAvailableBalance(body []byte, currency string) (*domain.ChannelBalance, error) {
	var v struct {
		Data *struct {
			AvailableBalance num `json:"available_balance"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &v); err != nil || v.Data == nil || !v.Data.AvailableBalance.ok {
		return nil, errShape
	}
	a := v.Data.AvailableBalance.v
	return &domain.ChannelBalance{Kind: domain.BalanceAccount, Amount: money(a), Currency: currency, Low: a <= 0}, nil
}

// parseKeyQuotaBalance reads a key-scoped quota/spend envelope: remaining
// key limit when bounded, else monthly spend.
func parseKeyQuotaBalance(body []byte) (*domain.ChannelBalance, error) {
	var v struct {
		Data *struct {
			Limit                  *float64 `json:"limit"`
			LimitRemaining         *float64 `json:"limit_remaining"`
			UsageMonthly           *float64 `json:"usage_monthly"`
			IsFreeTier             bool     `json:"is_free_tier"`
			FreeModelDailyRequests *struct {
				Remaining *int `json:"remaining"`
			} `json:"free_model_daily_requests"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &v); err != nil || v.Data == nil {
		return nil, errShape
	}
	d := v.Data
	b := &domain.ChannelBalance{Currency: "USD", UsedMonth: d.UsageMonthly}
	if d.Limit != nil && d.LimitRemaining != nil {
		b.Kind, b.Amount, b.Limit, b.Low = domain.BalanceKeyRemaining, money(*d.LimitRemaining), d.Limit, *d.LimitRemaining <= 0
	} else {
		used := 0.0
		if d.UsageMonthly != nil {
			used = *d.UsageMonthly
		}
		b.Kind, b.Amount, b.UsedMonth = domain.BalanceMonthUsed, money(used), nil
	}
	if d.IsFreeTier && d.FreeModelDailyRequests != nil {
		b.FreeRequestsLeft = d.FreeModelDailyRequests.Remaining
	}
	return b, nil
}

// parseUserInfoTotalBalance reads a user-info envelope, rejecting status == false
// and keeping the trimmed totalBalance text as reported.
func parseUserInfoTotalBalance(body []byte, currency string) (*domain.ChannelBalance, error) {
	var v struct {
		Status *bool `json:"status"`
		Data   *struct {
			TotalBalance json.RawMessage `json:"totalBalance"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &v); err != nil || v.Data == nil || len(v.Data.TotalBalance) == 0 {
		return nil, errShape
	}
	if v.Status != nil && !*v.Status {
		return nil, errShape
	}
	var text string
	if err := json.Unmarshal(v.Data.TotalBalance, &text); err != nil {
		var n float64
		if err := json.Unmarshal(v.Data.TotalBalance, &n); err != nil || !finite(n) {
			return nil, errShape
		}
		text = money(n)
	}
	text = strings.TrimSpace(text)
	amount, err := strconv.ParseFloat(text, 64)
	if err != nil || !finite(amount) {
		return nil, errShape
	}
	return &domain.ChannelBalance{Kind: domain.BalanceAccount, Amount: text, Currency: currency, Low: amount <= 0}, nil
}

// money is an amount as text to two decimals.
func money(v float64) string { return strconv.FormatFloat(v, 'f', 2, 64) }
