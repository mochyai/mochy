package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

var (
	// ErrRunKeyTaken: another run holds the (owner, admit key) of an
	// admission.
	ErrRunKeyTaken = errors.New("execution: admit key taken by another run")
	// ErrSlotTaken: the branch already has a live or stopping run.
	ErrSlotTaken = errors.New("execution: branch already has an active run")
)

// RunRow is a run as execution stores it: its root execution's side row
// (execution_runs) joined with that execution. ID is the root
// ExecID and the RunID at once. Kind and Mode are run's values,
// opaque here. State and Outcome are the root execution's: a run's phase
// is stored nowhere else.
type RunRow struct {
	ID          kernel.ExecID
	Owner       kernel.OwnerID
	Tree        kernel.TreeID
	Branch      kernel.BranchID
	Parent      kernel.ExecID
	Root        kernel.ExecID
	AdmitKey    string
	RequestHash []byte
	SentHash    []byte
	Kind        string
	Mode        string
	ConfigBody  []byte
	ConfigHash  []byte
	FgWindow    time.Duration
	RootBranch  kernel.BranchID
	WokenFor    int64
	AdmittedAt  time.Time
	State       domain.State
	Outcome     domain.Outcome
	// ForegroundSince is the earliest StartedAt of the run's child runs
	// still delivered in the foreground, zero when there is none; read
	// only, Insert ignores it.
	ForegroundSince time.Time
}

// RunRepo is the run side rows of one Tx. Lookups return nil when there
// is none, Get ErrNotFound. Insert returns ErrRunKeyTaken on a taken
// (owner, admit key), ErrExists on a taken id. Active is the branch's run
// whose root is live or stopping. Tasks are the background executions
// whose parent is one of owner's runs in tree, oldest first; Task is one
// execution with the tree of its parent run, ErrNotFound when it has no
// parent run.
type RunRepo interface {
	Latest(ctx context.Context, bs []kernel.BranchID) ([]*RunRow, error)
	SubagentWork(ctx context.Context, b kernel.BranchID, ending kernel.ExecID) ([]kernel.BranchID, bool, error)
	Tasks(ctx context.Context, o kernel.OwnerID, tree kernel.TreeID) ([]Task, error)
	Task(ctx context.Context, id kernel.ExecID) (Task, error)
	Origin(ctx context.Context, b kernel.BranchID) (*SubagentOrigin, error)
	Get(ctx context.Context, id kernel.ExecID) (*RunRow, error)
	Active(ctx context.Context, b kernel.BranchID) (*RunRow, error)
	ByKey(ctx context.Context, o kernel.OwnerID, key string) (*RunRow, error)
	Insert(ctx context.Context, r RunRow) error
}

// AdmitRunIn writes an admitted run in u: its side row, then its root
// execution started by c, whose ID must be the row's, returning the created
// root execution (with its DB-stamped StartedAt). The writer slot is
// the root execution's: a branch with another active run returns
// ErrSlotTaken; a taken key ErrRunKeyTaken. The Tx is then to be rolled
// back.
func (s *Service) AdmitRunIn(ctx context.Context, u Unit, r RunRow, c StartCmd) (*domain.Execution, error) {
	if c.ID != r.ID || c.Kind != domain.KindRun || c.Branch == "" || c.Owner != r.Owner {
		return nil, fmt.Errorf("%w: run %s started as %s %s", domain.ErrInvalidExecution, r.ID, c.Kind, c.ID)
	}
	if err := u.Runs().Insert(ctx, r); err != nil {
		return nil, err
	}
	e, _, err := s.StartIn(ctx, u, c)
	if !errors.Is(err, ErrExists) {
		return e, err
	}
	active, aerr := u.Runs().Active(ctx, c.Branch)
	switch {
	case aerr != nil:
		return nil, aerr
	case active != nil && active.ID != r.ID:
		return nil, fmt.Errorf("%w: branch %s runs %s", ErrSlotTaken, c.Branch, active.ID)
	}
	return nil, err
}

// ForegroundRunsIn are the delegations parent still waits for in u: its
// child run executions delivered in the foreground that have not ended.
func (s *Service) ForegroundRunsIn(ctx context.Context, u Unit, parent kernel.ExecID) ([]*domain.Execution, error) {
	cs, err := u.Executions().Children(ctx, parent)
	if err != nil {
		return nil, err
	}
	var out []*domain.Execution
	for _, c := range cs {
		if c.Kind() == domain.KindRun && c.Delivery() == domain.Foreground && !c.IsEnded() {
			out = append(out, c)
		}
	}
	return out, nil
}
