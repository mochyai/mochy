package httpapi

import (
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/usage/app"
	"github.com/mochyai/mochy/internal/usage/domain"
)

type countsJSON struct {
	Open        int64 `json:"open"`
	Interrupted int64 `json:"interrupted"`
	Completed   int64 `json:"completed"`
	Failed      int64 `json:"failed"`
	Cancelled   int64 `json:"cancelled"`
}

type tokensJSON struct {
	Input       int64 `json:"input"`
	CachedInput int64 `json:"cached_input"`
	CacheWrite  int64 `json:"cache_write"`
	Output      int64 `json:"output"`
	Reasoning   int64 `json:"reasoning"`
	Searches    int64 `json:"searches,omitempty"`
}

func countsOut(c domain.Counts) countsJSON {
	return countsJSON{c.Open, c.Interrupted, c.Completed, c.Failed, c.Cancelled}
}

func tokensOut(t domain.Tokens) tokensJSON {
	return tokensJSON{Input: t.Input, CachedInput: t.CachedInput, CacheWrite: t.CacheWrite, Output: t.Output, Reasoning: t.Reasoning}
}

type hourJSON struct {
	Hour           time.Time  `json:"hour"`
	CatalogModelID string     `json:"catalog_model_id"`
	ChannelID      string     `json:"channel_id"`
	Counts         countsJSON `json:"counts"`
	Tokens         tokensJSON `json:"tokens"`
}

type treeJSON struct {
	CatalogModelID string     `json:"catalog_model_id"`
	Counts         countsJSON `json:"counts"`
	Tokens         tokensJSON `json:"tokens"`
}

type siteJSON struct {
	Owner          kernel.OwnerID `json:"owner"`
	CatalogModelID string         `json:"catalog_model_id"`
	Counts         countsJSON     `json:"counts"`
	Tokens         tokensJSON     `json:"tokens"`
}

type totalsJSON struct {
	Scope  domain.Scope `json:"scope"`
	Counts countsJSON   `json:"counts"`
	Tokens tokensJSON   `json:"tokens"`
}

// requestJSON is one record. Usage is null while the upstream reported
// none, which is not the same as zero tokens.
type requestJSON struct {
	RequestID      string      `json:"request_id"`
	TreeID         string      `json:"tree_id,omitempty"`
	BranchID       string      `json:"branch_id,omitempty"`
	RunID          string      `json:"run_id,omitempty"`
	RootRunID      string      `json:"root_run_id,omitempty"`
	ParentRunID    string      `json:"parent_run_id,omitempty"`
	Purpose        string      `json:"purpose"`
	CatalogModelID string      `json:"catalog_model_id"`
	ChannelID      string      `json:"channel_id"`
	UpstreamModel  string      `json:"upstream_model"`
	ThinkingLevel  string      `json:"thinking_level,omitempty"`
	Status         string      `json:"status"`
	Late           bool        `json:"late,omitempty"`
	StartedAt      time.Time   `json:"started_at"`
	EndedAt        *time.Time  `json:"ended_at,omitempty"`
	Usage          *tokensJSON `json:"usage"`
	CostMicro      int64       `json:"cost_micro,omitempty"`
}

func requestOut(s app.RequestRow) requestJSON {
	a, l := s.Attribution, s.Attribution.Lineage
	out := requestJSON{
		RequestID: string(s.ID), TreeID: string(a.TreeID), BranchID: string(a.BranchID),
		RunID: string(l.RunID), RootRunID: string(l.RootRunID), ParentRunID: string(l.ParentRunID),
		Purpose: a.Purpose, CatalogModelID: a.CatalogModelID, ChannelID: a.ChannelID,
		UpstreamModel: a.UpstreamModel, ThinkingLevel: string(a.ThinkingLevel),
		Status: string(s.Status), Late: s.Late, StartedAt: s.StartedAt,
		CostMicro: s.CostMicro,
	}
	if !s.EndedAt.IsZero() {
		out.EndedAt = &s.EndedAt
	}
	if s.Usage.Known {
		t := tokensOut(s.Usage.Counted())
		t.Searches = s.Usage.Searches
		out.Usage = &t
	}
	return out
}

type requestsJSON struct {
	Requests   []requestJSON `json:"requests"`
	NextCursor string        `json:"next_cursor,omitempty"`
}

// cursorJSON is the key of the opaque ?cursor= page token; its field names
// are the token's bytes, which servers of adjacent versions read from each
// other.
type cursorJSON struct {
	StartedAt time.Time `json:"t"`
	RequestID string    `json:"id"`
}

func encodeCursor(c app.Cursor) (string, error) {
	if c == (app.Cursor{}) {
		return "", nil
	}
	return kernel.EncodePageCursor(cursorJSON{c.StartedAt, string(c.RequestID)})
}

func decodeCursor(s string) (app.Cursor, error) {
	if s == "" {
		return app.Cursor{}, nil
	}
	var c cursorJSON
	if err := kernel.DecodePageCursor(s, &c); err != nil || c.RequestID == "" || c.StartedAt.IsZero() {
		return app.Cursor{}, badRequest("malformed cursor", nil)
	}
	return app.Cursor{StartedAt: c.StartedAt.UTC(), RequestID: domain.RequestID(c.RequestID)}, nil
}
