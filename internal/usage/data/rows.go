package data

import (
	"fmt"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/usage/domain"
)

// scanner is a query.Row or query.Rows.
type scanner interface{ Scan(...any) error }

// recordArgs flattens a snapshot in recordCols order. Optional ids are
// stored as empty text, so equality filters need no NULL handling.
func recordArgs(s domain.Snapshot) ([]any, error) {
	a := s.Attribution
	ref, ok := a.AttemptID.Lease()
	if !ok {
		return nil, fmt.Errorf("%w: attempt id %q", domain.ErrInvalidAttribution, a.AttemptID)
	}
	l, u, p := a.Lineage, s.Usage, a.Price
	return []any{string(s.ID), string(a.Owner), string(a.TreeID), string(a.BranchID),
		string(l.RunID), string(l.RootRunID), string(l.ParentRunID),
		ref.Key, ref.Gen, a.Purpose, a.CatalogModelID, a.ChannelID, a.UpstreamModel, string(a.ThinkingLevel),
		p.Input, p.Cached, p.CacheWrite, p.Output,
		s.StartedAt, string(s.Status), u.Known, u.Input, u.CachedInput, u.CacheWrite, u.Output, u.Reasoning,
		s.Late, nullTime(s.EndedAt), a.LogicalID, a.SourceID, a.SourceModel, a.SourceAttempt, a.BalanceID}, nil
}

// scanRecord reads recordCols plus any trailing destinations and restores
// the aggregate through its snapshot.
func scanRecord(sc scanner, extra ...any) (*domain.UsageRecord, error) {
	var (
		id, owner, tree, branch, run, root, parent  string
		leaseKey, purpose, model, channel, upstream string
		thinking, status                            string
		leaseGen                                    int64
		s                                           domain.Snapshot
		ended                                       *time.Time
	)
	u, p := &s.Usage, &s.Attribution.Price
	dest := append([]any{&id, &owner, &tree, &branch, &run, &root, &parent,
		&leaseKey, &leaseGen, &purpose, &model, &channel, &upstream, &thinking,
		&p.Input, &p.Cached, &p.CacheWrite, &p.Output,
		&s.StartedAt, &status, &u.Known, &u.Input, &u.CachedInput, &u.CacheWrite, &u.Output, &u.Reasoning,
		&s.Late, &ended, &s.Attribution.LogicalID, &s.Attribution.SourceID, &s.Attribution.SourceModel, &s.Attribution.SourceAttempt, &s.Attribution.BalanceID}, extra...)
	if err := sc.Scan(dest...); err != nil {
		return nil, err
	}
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
