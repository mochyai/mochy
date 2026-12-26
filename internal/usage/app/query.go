package app

import (
	"context"
	"fmt"
	"time"

	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/usage/domain"
)

const (
	// MaxStatsSpan bounds an OwnerStats range.
	MaxStatsSpan = 400 * 24 * time.Hour
	// MaxRequestsLimit bounds one ListRequests page.
	MaxRequestsLimit = 200
)

func checkOwner(o kernel.OwnerID) error {
	if o == "" {
		return fmt.Errorf("%w: empty owner", ErrInvalidQuery)
	}
	return nil
}

// OwnerStats reads an owner's hourly rows in [from, to).
type OwnerStats struct{ views Views }

func NewOwnerStats(v Views) *OwnerStats { return &OwnerStats{views: v} }

// Do requires from and to on UTC hour boundaries, from < to, and a span of
// at most MaxStatsSpan.
func (q *OwnerStats) Do(ctx context.Context, o kernel.OwnerID, from, to time.Time) ([]HourRow, error) {
	if err := checkOwner(o); err != nil {
		return nil, err
	}
	from, to, err := hourRange(from, to)
	if err != nil {
		return nil, err
	}
	return q.views.OwnerHourly(ctx, o, from, to)
}

func hourRange(from, to time.Time) (time.Time, time.Time, error) {
	from, to = from.UTC(), to.UTC()
	switch {
	case !domain.HourBucket(from).Equal(from) || !domain.HourBucket(to).Equal(to):
		return from, to, fmt.Errorf("%w: range not on UTC hours", ErrInvalidQuery)
	case !from.Before(to):
		return from, to, fmt.Errorf("%w: empty range", ErrInvalidQuery)
	case to.Sub(from) > MaxStatsSpan:
		return from, to, fmt.Errorf("%w: range over %v", ErrInvalidQuery, MaxStatsSpan)
	}
	return from, to, nil
}

// SiteStats is the admin's site-wide summary: every owner's usage per
// catalog model. Being admin grants this and nothing about another
// owner's runs or conversations.
type SiteStats struct{ views Views }

func NewSiteStats(v Views) *SiteStats { return &SiteStats{views: v} }

// Do requires an admin caller (identity.ErrNotAdmin otherwise) and the
// range OwnerStats requires.
func (q *SiteStats) Do(ctx context.Context, from, to time.Time) ([]SiteRow, error) {
	if err := identity.RequireAdmin(ctx); err != nil {
		return nil, err
	}
	from, to, err := hourRange(from, to)
	if err != nil {
		return nil, err
	}
	return q.views.SiteHourly(ctx, from, to)
}

// ConversationUsage reads the per-model totals of one tree.
type ConversationUsage struct{ views Views }

func NewConversationUsage(v Views) *ConversationUsage { return &ConversationUsage{views: v} }

// Do is ErrNotFound when o has no usage in t.
func (q *ConversationUsage) Do(ctx context.Context, o kernel.OwnerID, t kernel.TreeID) ([]TreeRow, error) {
	if err := checkOwner(o); err != nil {
		return nil, err
	}
	rows, err := q.views.Tree(ctx, o, t)
	if err == nil && len(rows) == 0 {
		return nil, fmt.Errorf("%w: tree %s", ErrNotFound, t)
	}
	return rows, err
}

// RunUsage reads the totals of a run in one Scope.
type RunUsage struct{ views Views }

func NewRunUsage(v Views) *RunUsage { return &RunUsage{views: v} }

// Do is ErrNotFound when r is not a run of o's that made a request; a
// known run answers every scope, zero where it has none (Lineage of a run
// that is no root).
func (q *RunUsage) Do(ctx context.Context, o kernel.OwnerID, r kernel.RunID, s domain.Scope) (RunTotals, error) {
	if err := checkOwner(o); err != nil {
		return RunTotals{}, err
	}
	if s != domain.ScopeSelf && s != domain.ScopeLineage && s != domain.ScopeSubtree {
		return RunTotals{}, fmt.Errorf("%w: scope %q", ErrInvalidQuery, s)
	}
	switch known, err := q.views.HasRun(ctx, o, r); {
	case err != nil:
		return RunTotals{}, err
	case !known:
		return RunTotals{}, fmt.Errorf("%w: run %s", ErrNotFound, r)
	}
	switch s {
	case domain.ScopeSelf, domain.ScopeLineage:
		return q.views.Run(ctx, o, r, s)
	case domain.ScopeSubtree:
		return q.views.Subtree(ctx, o, r)
	}
	return RunTotals{}, fmt.Errorf("%w: scope %q", ErrInvalidQuery, s)
}

// Requests counts by status the requests run r of o's sent for purpose,
// every attempt of a logical request on its own.
func (q *RunUsage) Requests(ctx context.Context, o kernel.OwnerID, r kernel.RunID, purpose string) (domain.Counts, error) {
	if err := checkOwner(o); err != nil {
		return domain.Counts{}, err
	}
	return q.views.RunRequests(ctx, o, r, purpose)
}

// ListRequests pages through an owner's records.
type ListRequests struct{ views Views }

func NewListRequests(v Views) *ListRequests { return &ListRequests{views: v} }

// Do requires From < To and 1 <= limit <= MaxRequestsLimit.
func (q *ListRequests) Do(ctx context.Context, o kernel.OwnerID, f Filter, c Cursor, limit int) ([]RequestRow, Cursor, error) {
	if err := checkOwner(o); err != nil {
		return nil, Cursor{}, err
	}
	if !f.From.Before(f.To) {
		return nil, Cursor{}, fmt.Errorf("%w: empty range", ErrInvalidQuery)
	}
	if limit < 1 || limit > MaxRequestsLimit {
		return nil, Cursor{}, fmt.Errorf("%w: limit %d", ErrInvalidQuery, limit)
	}
	return q.views.Requests(ctx, o, f, c, limit)
}

// PositiveCreditedChannels lists channel IDs where an owner has at least one
// recorded credit receipt and a current positive balance.
type PositiveCreditedChannels struct{ views Views }

func NewPositiveCreditedChannels(v Views) *PositiveCreditedChannels {
	return &PositiveCreditedChannels{views: v}
}

func (q *PositiveCreditedChannels) Do(ctx context.Context, sn store.Snapshot, o kernel.OwnerID) ([]string, error) {
	if err := checkOwner(o); err != nil {
		return nil, err
	}
	return q.views.PositiveCreditedChannels(ctx, sn, o)
}
