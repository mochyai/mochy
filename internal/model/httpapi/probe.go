package httpapi

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	egressdomain "github.com/mochyai/mochy/internal/egress/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
)

type probeRoutes struct {
	catalog        *app.Catalog
	official       map[string]bool
	remote         *app.Probe
	channels       *app.Channels
	settings       *app.Settings
	browserEnabled bool
	log            *slog.Logger
}

func (h probeRoutes) register(mux *http.ServeMux) {
	mux.Handle("POST /channels/probe", handle(userScope, h.log, h.probe))
}

type probeReqJSON struct {
	Channel   domain.ChannelID                   `json:"channel"`
	Key       string                             `json:"key"`
	BaseURL   string                             `json:"base_url"`
	Formats   []domain.Format                    `json:"formats"`
	Endpoints map[domain.Format]endpointSpecJSON `json:"endpoints"`
	APIKey    string                             `json:"api_key"`
	Location  *locationJSON                      `json:"location"`
}

type probeErrJSON struct {
	Kind   domain.ProbeKind `json:"kind"`
	Status int              `json:"status,omitempty"`
}

type balanceJSON struct {
	Kind             domain.BalanceKind `json:"kind"`
	Amount           string             `json:"amount"`
	Currency         string             `json:"currency"`
	Limit            *float64           `json:"limit,omitempty"`
	UsedMonth        *float64           `json:"used_month,omitempty"`
	UsedTotal        *float64           `json:"used_total,omitempty"`
	FreeRequestsLeft *int               `json:"free_requests_left,omitempty"`
	Low              bool               `json:"low,omitempty"`
	BalanceAdapter   string             `json:"balance_adapter,omitempty"`
}

type probeResultJSON struct {
	Auth              domain.ProbeAuthResult             `json:"auth"`
	Error             *probeErrJSON                      `json:"error,omitempty"`
	Models            []remoteModelJSON                  `json:"models"`
	ModelsError       *probeErrJSON                      `json:"models_error,omitempty"`
	Balance           *balanceJSON                       `json:"balance,omitempty"`
	BalanceAdapter    string                             `json:"balance_adapter,omitempty"`
	DetectedFormats   []domain.Format                    `json:"detected_formats,omitempty"`
	DetectedEndpoints map[domain.Format]endpointSpecJSON `json:"detected_endpoints,omitempty"`
}

func probeErrOut(e *domain.ProbeError) *probeErrJSON {
	if e == nil {
		return nil
	}
	return &probeErrJSON{Kind: e.Kind, Status: e.Status}
}

func balanceOut(b domain.ChannelBalance) balanceJSON {
	return balanceJSON{
		Kind: b.Kind, Amount: b.Amount, Currency: b.Currency, Limit: b.Limit,
		UsedMonth: b.UsedMonth, UsedTotal: b.UsedTotal, FreeRequestsLeft: b.FreeRequestsLeft, Low: b.Low,
		BalanceAdapter: b.Adapter,
	}
}

func probeResultOut(r domain.ProbeResult) probeResultJSON {
	out := probeResultJSON{
		Auth: r.Auth, Error: probeErrOut(r.Error), ModelsError: probeErrOut(r.ModelsError),
		Models: make([]remoteModelJSON, len(r.Models)), BalanceAdapter: r.BalanceAdapter,
	}
	for i, m := range r.Models {
		out.Models[i] = remoteModelJSON{
			ID: m.ID, Name: m.Name, ContextWindow: m.ContextWindow, MaxOutput: m.MaxOutput,
			PriceIn: m.PriceIn, PriceOut: m.PriceOut, PriceCurrency: m.PriceCurrency, Free: m.Free,
		}
	}
	if r.Balance != nil {
		b := balanceOut(*r.Balance)
		out.Balance = &b
	}
	if len(r.DetectedFormats) > 0 {
		out.DetectedFormats = append([]domain.Format(nil), r.DetectedFormats...)
	}
	if len(r.DetectedEndpoints) > 0 {
		out.DetectedEndpoints = endpointsOut(r.DetectedEndpoints)
	}
	return out
}

func (h probeRoutes) probe(r *http.Request, c caller) (int, any, error) {
	var in probeReqJSON
	if err := decodeLimit(r, &in, maxProbeBody); err != nil {
		return 0, nil, err
	}
	t := app.ProbeTarget{Scope: c.scope, Key: kernel.NewSecret(strings.TrimSpace(in.APIKey))}
	switch {
	case in.Channel != "":
		t.Channel = in.Channel
	case in.Key != "":
		id, err := h.channelIDByKey(r, c, in.Key)
		if err != nil {
			return 0, nil, err
		}
		t.Channel = id
	default:
		draft, err := probeDraft(in, t.Key, h.browserEnabled)
		if err != nil {
			return 0, nil, err
		}
		t.Draft = draft
	}
	res, err := h.remote.Probe(r.Context(), c.owner, t)
	if err != nil {
		return 0, nil, err
	}
	out := probeResultOut(res)
	if h.catalog != nil {
		ids := make([]string, len(out.Models))
		for i, m := range out.Models {
			ids[i] = m.ID
		}
		matches, err := h.catalog.MatchUpstreams(r.Context(), c.owner, h.official, ids)
		if err != nil {
			return 0, nil, err
		}
		for i := range matches {
			out.Models[i].Match = &matches[i]
		}
	}
	return http.StatusOK, out, nil
}

func (h probeRoutes) channelIDByKey(r *http.Request, c caller, key string) (domain.ChannelID, error) {
	if h.settings != nil {
		ch, err := h.settings.ChannelByKey(r.Context(), c.owner, key)
		if err != nil {
			return "", err
		}
		return ch.ID, nil
	}
	if h.channels != nil {
		cs, err := h.channels.List(r.Context(), c.scope)
		if err != nil {
			return "", err
		}
		for _, ch := range cs {
			if ch.Key == key {
				return ch.ID, nil
			}
		}
	}
	return "", app.ErrNotFound
}

func probeDraft(in probeReqJSON, key kernel.Secret, browserEnabled bool) (*app.ProbeDraft, error) {
	if strings.TrimSpace(in.BaseURL) == "" {
		return nil, fmt.Errorf("%w: channel or base_url is required", errBadRequest)
	}
	if _, err := domain.ParseBaseURL(in.BaseURL); err != nil {
		return nil, err
	}
	loc := domain.Location{Kind: egressdomain.LocationServer}
	if in.Location != nil && in.Location.Kind != "" {
		loc = in.Location.domain()
	}
	if loc.Kind == egressdomain.LocationBrowser && !browserEnabled {
		return nil, errClientExecutorDisabled
	}
	if loc.Kind != egressdomain.LocationServer && loc.Kind != egressdomain.LocationBrowser && loc.Kind != egressdomain.LocationMachine {
		return nil, domain.ErrInvalidLocation
	}
	if loc.Unbound() {
		return nil, domain.ErrMachineRequired
	}
	fs := normalizeFormats(in.Formats)
	if len(fs) == 0 {
		fs = []domain.Format{domain.FormatOpenAI}
	}
	return &app.ProbeDraft{
		BaseURL: in.BaseURL, Formats: fs, Endpoints: endpointsIn(in.Endpoints),
		Location: loc, Key: key,
	}, nil
}

func (h channelRoutes) channelBalance(r *http.Request, c caller) (int, any, error) {
	id := channelID(r)
	b, err := h.remote.Balance(r.Context(), c.owner, app.ProbeTarget{Scope: c.scope, Channel: id})
	if errors.Is(err, app.ErrNotFound) && h.user && h.settings != nil {
		if ch, kerr := h.settings.ChannelByKey(r.Context(), c.owner, string(id)); kerr == nil {
			b, err = h.remote.Balance(r.Context(), c.owner, app.ProbeTarget{Scope: c.scope, Channel: ch.ID})
		}
	}
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, balanceOut(*b), nil
}
