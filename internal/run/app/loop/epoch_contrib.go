package loop

import (
	"context"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// EpochScopeReq is the read-only context passed to EpochContributor.EpochEnabled
// when evaluating whether an epoch contributor is active and read-only for a run.
type EpochScopeReq struct {
	Owner      kernel.OwnerID
	SourceKind string
	SourceID   string
	Tools      []string
}

// EpochScopeState reports whether an EpochContributor is active for a run and
// whether the run's access guide should be read-only.
type EpochScopeState struct {
	Enabled  bool
	ReadOnly bool
}

// EpochReq is the read-only context passed to EpochContributor.ContributeEpoch
// when opening a new ContextEpoch.
type EpochReq struct {
	Owner          kernel.OwnerID
	Tree           kernel.TreeID
	Branch         kernel.BranchID
	Run            kernel.RunID
	SourceKind     string
	SourceID       string
	Tools          []string
	MemorySections []string
	MemoryReadOnly bool
	GateVerified   bool
}

// EpochContributor provides static system fragments frozen into each newly
// opened ContextEpoch (such as long-term memory summaries and tool guides).
// Contributors are consulted at epoch-open boundaries rather than every turn so
// the prompt prefix stays byte-identical across turns of an epoch.
type EpochContributor interface {
	EpochEnabled(ctx context.Context, sn store.Snapshot, req EpochScopeReq) (EpochScopeState, error)
	ContributeEpoch(ctx context.Context, req EpochReq) ([]string, error)
}
