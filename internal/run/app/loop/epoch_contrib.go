package loop

import (
	"context"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
)

// EpochScopeReq is the read-only context passed to EpochContributor.EpochEnabled
// when evaluating whether an epoch contributor is active, read-only, or stale
// with respect to the folded ContextEpoch.
type EpochScopeReq struct {
	Owner           kernel.OwnerID
	SourceKind      string
	SourceID        string
	Tools           []string
	FoldedEpoch     wire.NodeRef
	FoldedHasMemory bool
}

// EpochScopeState reports whether an EpochContributor is active for a run,
// whether the run's access guide should be read-only, whether the folded epoch
// anchor is stale after a reset, the contributor's current reset epoch, and
// whether a reset sweep is currently busy.
type EpochScopeState struct {
	Enabled            bool
	ReadOnly           bool
	StaleFoldedEpoch   bool
	ExpectedResetEpoch int64
	ResetBusy          bool
}

// EpochReq is the read-only context passed to EpochContributor.ContributeEpoch
// when opening a new ContextEpoch.
type EpochReq struct {
	Owner              kernel.OwnerID
	Tree               kernel.TreeID
	Branch             kernel.BranchID
	Run                kernel.RunID
	SourceKind         string
	SourceID           string
	Tools              []string
	MemorySections     []string
	MemoryReadOnly     bool
	ExpectedResetEpoch int64
	GateVerified       bool
}

// EpochAnchorReq identifies the newly created ContextEpochEntry being committed
// inside CutTx and the reset epoch its fragments were read against.
type EpochAnchorReq struct {
	Owner              kernel.OwnerID
	EpochRef           wire.NodeRef
	ExpectedResetEpoch int64
}

// EpochContributor provides static system fragments frozen into each newly
// opened ContextEpoch (such as long-term memory summaries and tool guides).
// Contributors are consulted at epoch-open boundaries rather than every turn so
// the prompt prefix stays byte-identical across turns of an epoch.
type EpochContributor interface {
	EpochEnabled(ctx context.Context, sn store.Snapshot, req EpochScopeReq) (EpochScopeState, error)
	ContributeEpoch(ctx context.Context, req EpochReq) ([]string, error)
	// AnchorEpochTx runs inside CommitBoundary's CutTx immediately before
	// appending entries. It verifies the contributor is still enabled, idle, and
	// at ExpectedResetEpoch, recording the epoch anchor in the same Tx.
	// Returning valid=false strips MemoryFragments from the pending epoch entry.
	AnchorEpochTx(ctx context.Context, tx store.Tx, req EpochAnchorReq) (valid bool, err error)
}
