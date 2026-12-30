package httpapi

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"time"

	identityapp "github.com/mochyai/mochy/internal/identity/app"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
	usageapp "github.com/mochyai/mochy/internal/usage/app"
)

type usageRoutes struct {
	stats     *usageapp.SiteStats
	directory *identityapp.Directory
	catalog   *app.Catalog
	clock     kernel.Clock
	log       *slog.Logger
}

func (h usageRoutes) register(mux *http.ServeMux) {
	mux.Handle("GET /admin/usage/summary", handle(adminScope, h.log, h.summary))
}

type usageCellJSON struct {
	UserID           string `json:"user_id"`
	UserName         string `json:"user_name"`
	Model            string `json:"model"`
	Calls            int64  `json:"calls"`
	PromptTokens     int64  `json:"prompt_tokens"`
	CompletionTokens int64  `json:"completion_tokens"`
	CachedTokens     int64  `json:"cached_tokens"`
	CacheWriteTokens int64  `json:"cache_write_tokens"`
	TotalTokens      int64  `json:"total_tokens"`
	AvgLatencyMs     int64  `json:"avg_latency_ms"`
	Failures         int64  `json:"failures"`
	// Kept at 0 for one release so cached PWA bundles predating column removal do not throw on toFixed.
	CostUSD float64 `json:"cost_usd"`
}

type usageRow struct {
	UserID, UserName                          string
	Model                                     string
	Completed, Failed, Cancelled, Interrupted int64
	Input, CachedInput, CacheWrite, Output    int64
}

func (h usageRoutes) summary(r *http.Request, _ caller) (int, any, error) {
	if h.clock == nil {
		return 0, nil, errors.New("model: clock is not configured")
	}
	from, to := h.window(r.URL.Query().Get("from"), r.URL.Query().Get("to"))
	if !from.IsZero() && !from.Before(to) {
		return http.StatusOK, []usageCellJSON{}, nil
	}
	rows, err := h.rows(r.Context(), from, to)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, summarizeUsage(rows), nil
}

func (h usageRoutes) rows(ctx context.Context, from, to time.Time) ([]usageRow, error) {
	if earliest := to.Add(-usageapp.MaxStatsSpan); from.Before(earliest) {
		from = earliest
	}
	rows, err := h.stats.Do(ctx, from, to)
	if err != nil {
		return nil, err
	}
	owners := make([]kernel.OwnerID, 0, len(rows))
	var ids []domain.ModelID
	for _, r := range rows {
		owners = append(owners, r.Owner)
		if !slices.Contains(ids, domain.ModelID(r.CatalogModelID)) {
			ids = append(ids, domain.ModelID(r.CatalogModelID))
		}
	}
	var names map[kernel.OwnerID]identityapp.Entry
	if h.directory != nil {
		names, err = h.directory.Names(ctx, owners)
		if err != nil {
			return nil, err
		}
	}
	var keys map[domain.ModelID]string
	if h.catalog != nil {
		keys, err = h.catalog.Keys(ctx, ids)
		if err != nil {
			return nil, err
		}
	}
	out := make([]usageRow, len(rows))
	for i, r := range rows {
		c, t := r.Counts, r.Tokens
		id, name := string(r.Owner), ""
		if e, ok := names[r.Owner]; ok {
			id, name = e.Subject, e.DisplayName
		}
		model := r.CatalogModelID
		if k, ok := keys[domain.ModelID(model)]; ok {
			model = k
		}
		out[i] = usageRow{
			UserID: id, UserName: name, Model: model,
			Completed: c.Completed, Failed: c.Failed, Cancelled: c.Cancelled, Interrupted: c.Interrupted,
			Input: t.Input, CachedInput: t.CachedInput, CacheWrite: t.CacheWrite, Output: t.Output,
		}
	}
	return out, nil
}

func (h usageRoutes) window(fromS, toS string) (from, to time.Time) {
	to = h.clock.Now()
	if t, ok := parseRFC3339(toS); ok {
		to = t
	}
	to = to.UTC().Truncate(time.Hour).Add(time.Hour)
	if t, ok := parseRFC3339(fromS); ok {
		from = t.UTC().Truncate(time.Hour)
	}
	return from, to
}

func parseRFC3339(s string) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339, s)
	return t, s != "" && err == nil
}

func summarizeUsage(rows []usageRow) []usageCellJSON {
	byModel := map[[2]string]*usageCellJSON{}
	for _, row := range rows {
		key := [2]string{row.UserID, row.Model}
		c := byModel[key]
		if c == nil {
			c = &usageCellJSON{UserID: row.UserID, UserName: row.UserName, Model: row.Model}
			byModel[key] = c
		}
		c.Calls += row.Completed + row.Failed + row.Cancelled + row.Interrupted
		c.Failures += row.Failed + row.Cancelled + row.Interrupted
		c.PromptTokens += row.Input
		c.CompletionTokens += row.Output
		c.CachedTokens += row.CachedInput
		c.CacheWriteTokens += row.CacheWrite
		c.TotalTokens += row.Input + row.Output
	}
	out := make([]usageCellJSON, 0, len(byModel))
	for _, c := range byModel {
		out = append(out, *c)
	}
	slices.SortFunc(out, func(a, b usageCellJSON) int {
		return cmp.Or(cmp.Compare(b.TotalTokens, a.TotalTokens), cmp.Compare(a.UserID, b.UserID), cmp.Compare(a.Model, b.Model))
	})
	return out
}
