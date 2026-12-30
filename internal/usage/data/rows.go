package data

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/usage/domain"
)

// scanner is a query.Row or query.Rows.
type scanner interface{ Scan(...any) error }

type storedPriceTier struct {
	Above int64 `json:"above"`
	In    int64 `json:"in"`
	CR    int64 `json:"cr"`
	CW    int64 `json:"cw"`
	Out   int64 `json:"out"`
}

func encodePriceTiers(tiers []domain.PriceTier) (string, error) {
	if len(tiers) == 0 {
		return "", nil
	}
	raw := make([]storedPriceTier, len(tiers))
	for i, t := range tiers {
		raw[i] = storedPriceTier{Above: t.AboveTokens, In: t.Input, CR: t.Cached, CW: t.CacheWrite, Out: t.Output}
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return "", fmt.Errorf("usage: encode price tiers: %w", err)
	}
	return string(b), nil
}

func decodePriceTiers(raw string) ([]domain.PriceTier, error) {
	if raw == "" {
		return nil, nil
	}
	var items []storedPriceTier
	if err := json.Unmarshal([]byte(raw), &items); err != nil {
		return nil, fmt.Errorf("usage: decode price tiers: %w", err)
	}
	if len(items) == 0 {
		return nil, nil
	}
	tiers := make([]domain.PriceTier, len(items))
	for i, t := range items {
		tiers[i] = domain.PriceTier{AboveTokens: t.Above, Input: t.In, Cached: t.CR, CacheWrite: t.CW, Output: t.Out}
	}
	return tiers, nil
}

// recordArgs flattens a snapshot in recordCols order. Optional ids are
// stored as empty text, so equality filters need no NULL handling.
func recordArgs(s domain.Snapshot) ([]any, error) {
	a := s.Attribution
	ref, ok := a.AttemptID.Lease()
	if !ok {
		return nil, fmt.Errorf("%w: attempt id %q", domain.ErrInvalidAttribution, a.AttemptID)
	}
	l, u, p := a.Lineage, s.Usage, a.Price
	tiersJSON, err := encodePriceTiers(p.Tiers)
	if err != nil {
		return nil, err
	}
	return []any{string(s.ID), string(a.Owner), string(a.TreeID), string(a.BranchID),
		string(l.RunID), string(l.RootRunID), string(l.ParentRunID),
		ref.Key, ref.Gen, a.Purpose, a.CatalogModelID, a.ChannelID, a.UpstreamModel, string(a.ThinkingLevel),
		p.Input, p.Cached, p.CacheWrite, p.Output, p.Search, tiersJSON,
		s.StartedAt, string(s.Status), u.Known, u.Input, u.CachedInput, u.CacheWrite, u.Output, u.Reasoning, u.Searches,
		s.Late, nullTime(s.EndedAt), a.LogicalID, a.SourceID, a.SourceModel, a.SourceAttempt, a.BalanceID}, nil
}

// scanRecord reads recordCols plus any trailing destinations and restores
// the aggregate through its snapshot.
func scanRecord(sc scanner, extra ...any) (*domain.UsageRecord, error) {
	var (
		id, owner, tree, branch, run, root, parent  string
		leaseKey, purpose, model, channel, upstream string
		thinking, status, tiersJSON                 string
		leaseGen                                    int64
		s                                           domain.Snapshot
		ended                                       *time.Time
	)
	u, p := &s.Usage, &s.Attribution.Price
	dest := append([]any{&id, &owner, &tree, &branch, &run, &root, &parent,
		&leaseKey, &leaseGen, &purpose, &model, &channel, &upstream, &thinking,
		&p.Input, &p.Cached, &p.CacheWrite, &p.Output, &p.Search, &tiersJSON,
		&s.StartedAt, &status, &u.Known, &u.Input, &u.CachedInput, &u.CacheWrite, &u.Output, &u.Reasoning, &u.Searches,
		&s.Late, &ended, &s.Attribution.LogicalID, &s.Attribution.SourceID, &s.Attribution.SourceModel, &s.Attribution.SourceAttempt, &s.Attribution.BalanceID}, extra...)
	if err := sc.Scan(dest...); err != nil {
		return nil, err
	}
	tiers, err := decodePriceTiers(tiersJSON)
	if err != nil {
		return nil, fmt.Errorf("restore %s: %w", id, err)
	}
	p.Tiers = tiers
	s.ID, s.Status = domain.RequestID(id), domain.Status(status)
	s.Attribution = domain.Attribution{
		Price: *p, LogicalID: s.Attribution.LogicalID, SourceID: s.Attribution.SourceID, SourceModel: s.Attribution.SourceModel, SourceAttempt: s.Attribution.SourceAttempt,
		Owner: kernel.OwnerID(owner), TreeID: kernel.TreeID(tree), BranchID: kernel.BranchID(branch),
		Lineage: domain.Lineage{RunID: kernel.RunID(run), RootRunID: kernel.RunID(root),
			ParentRunID: kernel.RunID(parent)},
		AttemptID:      domain.AttemptIDOf(kernel.LeaseRef{Key: leaseKey, Gen: leaseGen}),
		Purpose:        purpose,
		CatalogModelID: model, ChannelID: channel, BalanceID: s.Attribution.BalanceID, UpstreamModel: upstream,
		ThinkingLevel: kernel.ThinkingLevel(thinking),
	}
	if ended != nil {
		s.EndedAt = *ended
	}
	rec, err := domain.Restore(s)
	if err != nil {
		return nil, fmt.Errorf("restore %s: %w", id, err)
	}
	return rec, nil
}

// nullTime stores the zero time as NULL.
func nullTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t
}
