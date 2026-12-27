package domain

import (
	"context"

	"github.com/mochyai/mochy/internal/kernel"
)

// VectorRecord is one rebuildable card embedding keyed by relative path under
// the memory root.
type VectorRecord struct {
	Owner        kernel.OwnerID
	ScopeID      string
	RelPath      string
	ContentToken string
	Section      string
	Embedding    []float32
}

// VectorQuery searches vectors within one (owner, scope_id), optionally filtered
// to a set of sections.
type VectorQuery struct {
	Owner     kernel.OwnerID
	ScopeID   string
	Sections  []string
	QueryText string
	Embedding []float32
	TopK      int
	MinScore  float32
}

// VectorHit is one ranked result returned by VectorIndex.Search.
type VectorHit struct {
	RelPath      string
	Section      string
	ContentToken string
	Score        float32
}

// VectorIndex abstracts optional semantic pre-recall behind a rebuildable index.
// TODO: implement and wire a real semantic vector index when vector pre-recall
// is built; intentionally kept at zero implementations (unwired from runtime)
// while preserving the memory_vectors table for rolling-upgrade compatibility.
type VectorIndex interface {
	ReplaceScope(ctx context.Context, owner kernel.OwnerID, scopeID string, expectedEpoch *int64, records []VectorRecord) error
	Search(ctx context.Context, q VectorQuery) ([]VectorHit, error)
}
