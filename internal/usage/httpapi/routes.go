package httpapi

import (
	"fmt"
	"net/http"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/usage/app"
	"github.com/mochyai/mochy/internal/usage/domain"
)

// stats serves GET /usage/stats?from=&to=, UTC hours.
func (h handler) stats(w http.ResponseWriter, r *http.Request) {
	o, ok := owner(w, r)
	if !ok {
		return
	}
	from, to, err := timeRange(r)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	rows, err := h.u.OwnerStats.Do(r.Context(), o, from, to)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	out := make([]hourJSON, 0, len(rows))
	for _, x := range rows {
		out = append(out, hourJSON{x.Hour, x.CatalogModelID, x.ChannelID, countsOut(x.Counts), tokensOut(x.Tokens)})
	}
	writeJSON(w, http.StatusOK, map[string][]hourJSON{"hours": out})
}

// tree serves GET /usage/trees/{tree}, per catalog model.
func (h handler) tree(w http.ResponseWriter, r *http.Request) {
	o, ok := owner(w, r)
	if !ok {
		return
	}
	t, err := pathID[kernel.TreeID](r, "tree")
	if err != nil {
		writeErr(w, r, err)
		return
	}
	rows, err := h.u.ConversationUsage.Do(r.Context(), o, t)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	out := make([]treeJSON, 0, len(rows))
	for _, x := range rows {
		out = append(out, treeJSON{x.CatalogModelID, countsOut(x.Counts), tokensOut(x.Tokens)})
	}
	writeJSON(w, http.StatusOK, map[string][]treeJSON{"models": out})
}

// run serves GET /usage/runs/{run}?scope=self|lineage|subtree; the
// scope defaults to self.
func (h handler) run(w http.ResponseWriter, r *http.Request) {
	o, ok := owner(w, r)
	if !ok {
		return
	}
	id, err := pathID[kernel.RunID](r, "run")
	if err != nil {
		writeErr(w, r, err)
		return
	}
	s := domain.Scope(r.URL.Query().Get("scope"))
	if s == "" {
		s = domain.ScopeSelf
	}
	t, err := h.u.RunUsage.Do(r.Context(), o, id, s)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, totalsJSON{s, countsOut(t.Counts), tokensOut(t.Tokens)})
}

// requests serves GET /usage/requests?from=&to=[&purpose=][&tree=]
// [&run=][&channel=][&order=asc|desc][&cursor=][&limit=].
func (h handler) requests(w http.ResponseWriter, r *http.Request) {
	o, ok := owner(w, r)
	if !ok {
		return
	}
	f, c, limit, err := requestsQuery(r)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	rows, next, err := h.u.ListRequests.Do(r.Context(), o, f, c, limit)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	cursor, err := encodeCursor(next)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	out := requestsJSON{Requests: make([]requestJSON, 0, len(rows)), NextCursor: cursor}
	for _, x := range rows {
		out.Requests = append(out.Requests, requestOut(x))
	}
	writeJSON(w, http.StatusOK, out)
}

func requestsQuery(r *http.Request) (app.Filter, app.Cursor, int, error) {
	from, to, err := timeRange(r)
	if err != nil {
		return app.Filter{}, app.Cursor{}, 0, err
	}
	q := r.URL.Query()
	channel := q.Get("channel")
	if !validChannelParam(channel) {
		return app.Filter{}, app.Cursor{}, 0, badRequest("channel", nil)
	}
	var desc bool
	switch order := q.Get("order"); order {
	case "", "asc":
	case "desc":
		desc = true
	default:
		return app.Filter{}, app.Cursor{}, 0, fmt.Errorf("%w: order %q", app.ErrInvalidQuery, order)
	}
	f := app.Filter{From: from, To: to, Purpose: q.Get("purpose"), ChannelID: channel, Desc: desc}
	if f.TreeID, err = optionalID[kernel.TreeID](r, "tree"); err != nil {
		return app.Filter{}, app.Cursor{}, 0, err
	}
	if f.RunID, err = optionalID[kernel.RunID](r, "run"); err != nil {
		return app.Filter{}, app.Cursor{}, 0, err
	}
	c, err := decodeCursor(q.Get("cursor"))
	if err != nil {
		return app.Filter{}, app.Cursor{}, 0, err
	}
	limit, err := limitQuery(r)
	return f, c, limit, err
}

func validChannelParam(s string) bool {
	if len(s) > 128 {
		return false
	}
	for i := range len(s) {
		if s[i] < 0x20 || s[i] == 0x7f {
			return false
		}
	}
	return true
}

// site serves GET /usage/site?from=&to=, every owner's usage per
// catalog model; admin only.
func (h handler) site(w http.ResponseWriter, r *http.Request) {
	from, to, err := timeRange(r)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	rows, err := h.u.SiteStats.Do(r.Context(), from, to)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	out := make([]siteJSON, 0, len(rows))
	for _, x := range rows {
		out = append(out, siteJSON{x.Owner, x.CatalogModelID, countsOut(x.Counts), tokensOut(x.Tokens)})
	}
	writeJSON(w, http.StatusOK, map[string][]siteJSON{"rows": out})
}
