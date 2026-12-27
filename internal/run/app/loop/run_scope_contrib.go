package loop

import (
	"context"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
)

// RunScopeReq describes an attempt whose runtime execution scope is being
// resolved by registered RunScopeContributors.
type RunScopeReq struct {
	Owner      kernel.OwnerID
	Tree       kernel.TreeID
	Branch     kernel.BranchID
	Run        kernel.RunID
	Hidden     bool
	SourceKind string
	SourceID   string
	Selection  tool.Selection
}

// RunScope carries optional runtime execution constraints contributed by a
// higher-layer context.
type RunScope struct {
	TrustedHidden bool
	WorldOverride execenv.World
	PathPolicy    *toolrt.PathPolicy
	AllowedTools  []tool.ToolName
}

// RunScopeContributor supplies per-attempt world overrides, path policies, and
// tool allowlists without leaking higher-layer concepts into run.
type RunScopeContributor interface {
	ContributeRunScope(ctx context.Context, req RunScopeReq) (RunScope, bool, error)
}
