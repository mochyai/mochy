package app

import (
	"context"
	"fmt"
	"time"

	"github.com/mochyai/mochy/internal/agent/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// BranchSelection is the declarative agent selection stored on a branch.
type BranchSelection struct {
	Owner     kernel.OwnerID
	Branch    kernel.BranchID
	Selection RunSelection
	Version   int64
	UpdatedAt time.Time
}

// BranchSelectionService reads and writes per-branch agent selections.
type BranchSelectionService struct {
	resolve *ResolveRunConfig
	tx      txRepos
	clock   kernel.Clock
}

func NewBranchSelectionService(resolve *ResolveRunConfig, t store.Transactor, b Binder, clock kernel.Clock) *BranchSelectionService {
	var rb ReadBinder
	if resolve != nil {
		rb = resolve.tx.rb
	}
	return &BranchSelectionService{resolve: resolve, tx: txRepos{t: t, b: b, rb: rb}, clock: clock}
}

// Get returns the stored selection for (owner, branch), or nil when none has
// been saved.
func (s *BranchSelectionService) Get(ctx context.Context, owner kernel.OwnerID, branch kernel.BranchID) (*BranchSelection, error) {
	var got *BranchSelection
	err := s.tx.read(ctx, func(r Repos) error {
		var err error
		got, err = r.BranchSelections.Get(owner, branch)
		return err
	})
	return got, err
}

// Put validates sel through ResolveRunConfig.ForRun and replaces the branch's
// stored selection under optimistic version CAS (expectedVersion 0 creates).
func (s *BranchSelectionService) Put(ctx context.Context, owner kernel.OwnerID, branch kernel.BranchID, sel RunSelection, expectedVersion int64) (BranchSelection, error) {
	if expectedVersion < 0 {
		return BranchSelection{}, fmt.Errorf("%w: expected_version must be >= 0", domain.ErrInvalidSpec)
	}
	if branch == "" {
		return BranchSelection{}, fmt.Errorf("%w: branch is required", domain.ErrInvalidSpec)
	}
	if _, err := s.resolve.ForRun(ctx, owner, sel); err != nil {
		return BranchSelection{}, err
	}
	next := BranchSelection{
		Owner:     owner,
		Branch:    branch,
		Selection: sel.Clone(),
		Version:   expectedVersion + 1,
		UpdatedAt: s.clock.Now(),
	}
	if err := s.tx.do(ctx, func(r Repos) error {
		return r.BranchSelections.Save(next, expectedVersion)
	}); err != nil {
		return BranchSelection{}, err
	}
	return next, nil
}

// PurgeBranchSelections deletes stored selections for owner's branches inside
// the caller's transaction; it opens none. Redelivery is harmless.
func PurgeBranchSelections(r Repos, owner kernel.OwnerID, branches []kernel.BranchID) error {
	if owner == "" || len(branches) == 0 || r.BranchSelections == nil {
		return nil
	}
	return r.BranchSelections.DeleteBranches(owner, branches)
}
