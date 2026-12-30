package httpapi

import (
	"cmp"
	"fmt"
	"net/http"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
	usagedomain "github.com/mochyai/mochy/internal/usage/domain"
)

type officialPriceTierJSON struct {
	AboveTokens int64   `json:"above_tokens"`
	Input       float64 `json:"input"`
	Cached      float64 `json:"cached"`
	CacheWrite  float64 `json:"cache_write,omitempty"`
	Output      float64 `json:"output"`
}

type officialModelPriceJSON struct {
	Input      float64                 `json:"input"`
	Cached     float64                 `json:"cached"`
	CacheWrite float64                 `json:"cache_write,omitempty"`
	Output     float64                 `json:"output"`
	Search     float64                 `json:"search,omitempty"`
	Tiers      []officialPriceTierJSON `json:"tiers,omitempty"`
}

func officialTiersOut(tiers []app.PriceTier) []officialPriceTierJSON {
	if len(tiers) == 0 {
		return nil
	}
	out := make([]officialPriceTierJSON, len(tiers))
	for i, t := range tiers {
		out[i] = officialPriceTierJSON{
			AboveTokens: t.AboveTokens,
			Input:       t.Input,
			Cached:      t.Cached,
			CacheWrite:  t.CacheWrite,
			Output:      t.Output,
		}
	}
	return out
}

func officialPriceOut(p app.OfficialModelPrice) officialModelPriceJSON {
	return officialModelPriceJSON{
		Input:      p.Input,
		Cached:     p.Cached,
		CacheWrite: p.CacheWrite,
		Output:     p.Output,
		Search:     p.Search,
		Tiers:      officialTiersOut(p.Tiers),
	}
}

type officialModelHealthBucketJSON struct {
	Status    string `json:"status"`
	Total     int64  `json:"total,omitempty"`
	Succeeded int64  `json:"succeeded,omitempty"`
	Failed    int64  `json:"failed,omitempty"`
}

type officialModelHealthJSON struct {
	Status       string                          `json:"status"`
	Total        int64                           `json:"total"`
	Succeeded    int64                           `json:"succeeded"`
	Failed       int64                           `json:"failed"`
	MedianTTFTMs *int64                          `json:"median_ttft_ms,omitempty"`
	Buckets      []officialModelHealthBucketJSON `json:"buckets,omitempty"`
}

type officialModelJSON struct {
	ID     string                  `json:"id"`
	Price  officialModelPriceJSON  `json:"price"`
	Health officialModelHealthJSON `json:"health"`
}

type officialChannelJSON struct {
	ID           string              `json:"id"`
	Name         string              `json:"name"`
	Label        string              `json:"label"`
	Currency     string              `json:"currency,omitempty"`
	Models       []string            `json:"models"`
	ModelDetails []officialModelJSON `json:"model_details"`
	Balance      *float64            `json:"balance"`
	Position     *int                `json:"position"`
}

func (h channelRoutes) official(r *http.Request, c caller) (int, any, error) {
	cs, err := h.settings.OfficialChannels(r.Context(), c.owner)
	if err != nil {
		return 0, nil, err
	}
	out := make([]officialChannelJSON, len(cs))
	for i, ch := range cs {
		models := ch.Models
		if models == nil {
			models = []string{}
		}
		details := make([]officialModelJSON, len(ch.ModelDetails))
		for j, m := range ch.ModelDetails {
			var buckets []officialModelHealthBucketJSON
			if len(m.Health.Buckets) > 0 {
				buckets = make([]officialModelHealthBucketJSON, len(m.Health.Buckets))
				for k, b := range m.Health.Buckets {
					buckets[k] = officialModelHealthBucketJSON{
						Status:    b.Status,
						Total:     b.Total,
						Succeeded: b.Succeeded,
						Failed:    b.Failed,
					}
				}
			}
			details[j] = officialModelJSON{
				ID:    m.ID,
				Price: officialPriceOut(m.Price),
				Health: officialModelHealthJSON{
					Status:       m.Health.Status,
					Total:        m.Health.Total,
					Succeeded:    m.Health.Succeeded,
					Failed:       m.Health.Failed,
					MedianTTFTMs: m.Health.MedianTTFTMs,
					Buckets:      buckets,
				},
			}
		}
		out[i] = officialChannelJSON{
			ID:           ch.Key,
			Name:         ch.Name,
			Label:        ch.Label,
			Currency:     ch.Currency,
			Models:       models,
			ModelDetails: details,
			Position:     ch.Position,
		}
		if ch.Grant != nil {
			if h.balance == nil {
				return 0, nil, fmt.Errorf("model: balance service not configured for %s", ch.Key)
			}
			balKey := cmp.Or(ch.BalanceKey, ch.Key)
			micro, err := h.balance.Do(r.Context(), c.owner, balKey, *ch.Grant)
			if err != nil {
				return 0, nil, fmt.Errorf("balance on %s: %w", ch.Key, err)
			}
			b := usagedomain.Credits(micro)
			out[i].Balance = &b
		}
	}
	return http.StatusOK, map[string][]officialChannelJSON{"channels": out}, nil
}

type channelPresetJSON struct {
	ID          string                             `json:"id"`
	Name        string                             `json:"name"`
	Group       string                             `json:"group"`
	Match       []string                           `json:"match"`
	BaseURL     string                             `json:"base_url"`
	Formats     []domain.Format                    `json:"formats"`
	Endpoints   map[domain.Format]endpointSpecJSON `json:"endpoints"`
	ModelList   string                             `json:"model_list"`
	Check       string                             `json:"check,omitempty"`
	Balance     string                             `json:"balance,omitempty"`
	Currency    string                             `json:"currency,omitempty"`
	KeyPrefixes []string                           `json:"key_prefixes,omitempty"`
	KeyHints    []domain.PresetKeyHint             `json:"key_hints,omitempty"`
	Links       domain.PresetLinks                 `json:"links"`
}

func (h channelRoutes) presets(w http.ResponseWriter, r *http.Request) {
	if _, err := h.scope(r.Context()); err != nil {
		writeError(w, r, h.log, err)
		return
	}
	ps := domain.Presets()
	out := make([]channelPresetJSON, 0, len(ps))
	for _, p := range ps {
		fs, err := p.ChannelFormats()
		if err != nil {
			writeError(w, r, h.log, err)
			return
		}
		out = append(out, channelPresetJSON{
			ID: p.ID, Name: p.Name, Group: p.Group, Match: p.Match, BaseURL: p.BaseURL,
			Formats: fs, Endpoints: endpointsOut(p.ChannelEndpoints()),
			ModelList: p.ModelList, Check: p.Check, Balance: p.Balance, Currency: p.Currency,
			KeyPrefixes: p.KeyPrefixes, KeyHints: p.KeyHints, Links: p.Links,
		})
	}
	w.Header().Set("Cache-Control", "private, max-age=3600")
	writeJSON(w, http.StatusOK, out)
}

func (h channelRoutes) reorder(r *http.Request, c caller) (int, any, error) {
	var in idsReorderJSON
	if err := decode(r, &in); err != nil {
		return 0, nil, err
	}
	if err := h.settings.ReorderChannels(r.Context(), c.owner, in.IDs); err != nil {
		return 0, nil, err
	}
	return http.StatusNoContent, nil, nil
}

func (h channelRoutes) reset(r *http.Request, c caller) (int, any, error) {
	if err := h.settings.ResetChannels(r.Context(), c.owner); err != nil {
		return 0, nil, err
	}
	out, err := h.listChannels(r.Context(), c)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, out, nil
}
