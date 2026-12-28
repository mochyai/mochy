package app

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"time"

	agentapp "github.com/mochyai/mochy/internal/agent/app"
	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/run/domain"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
)

// DefaultFgWindow is how long a delegation stays in the foreground when the
// deployment sets no window.
const DefaultFgWindow = 2 * time.Minute

// SelectionSource identifies where a branch's effective RunSelection came from.
const (
	SelectionFromRun    = "run"
	SelectionFromLegacy = "legacy"
)

// Agents freezes the agent a selection chooses; agent's ResolveRunConfig
// satisfies it.
type Agents interface {
	ForRun(ctx context.Context, owner kernel.OwnerID, sel agentapp.RunSelection) (agentapp.RunConfig, error)
}

// BranchSelectionView is the branch's committed run selection as read by
// GET /branches/{id}/agent-selection. When the latest run is in chat mode,
// InactiveAgent carries the branch's (or root branch's) most recent agent-mode
// run selection so switching back to Agent restores the prior preset/overrides.
type BranchSelectionView struct {
	Selection     *agentapp.RunSelection
	InactiveAgent *agentapp.RunSelection
	RunID         kernel.RunID
	Version       int64
	From          string
}

// Configs is the ConfigResolver of admission: an explicit selection freezes
// the agent it chooses; none (continue, wake, compact, peer message) reuses
// the branch's last committed run, re-resolving its recorded selection against
// live presets and falling back to last.Config on legacy snapshots or when the
// referenced preset/model is no longer available. Uncommitted composer edits
// never alter server run identity. FgWindow, when zero, is DefaultFgWindow.
type Configs struct {
	Agents Agents
	Runs   interface {
		Last(ctx context.Context, b kernel.BranchID) (*domain.Record, error)
		LastAgent(ctx context.Context, tree kernel.TreeID, b kernel.BranchID) (*domain.Record, error)
	}
	FgWindow time.Duration
	Log      *slog.Logger
}

func (c Configs) Resolve(ctx context.Context, o kernel.OwnerID, b kernel.BranchID, sel *AgentSelection) (domain.ConfigSnapshot, error) {
	if sel == nil {
		last, err := c.Runs.Last(ctx, b)
		if err != nil {
			return domain.ConfigSnapshot{}, err
		}
		// While a run is active on the branch, a selection-less request reuses
		// its frozen config directly so admission checks match the running
		// attempt without re-reading the catalog.
		if last != nil && !last.Ended() {
			return last.Config, nil
		}
		return c.ResolveWithLast(ctx, o, b, last)
	}
	return c.freeze(ctx, o, *sel)
}

// ResolveWithLast resolves a selection-less run (wake, continue, compact, peer
// message) strictly from last's committed run snapshot, never from uncommitted
// branch draft rows.
func (c Configs) ResolveWithLast(ctx context.Context, o kernel.OwnerID, b kernel.BranchID, last *domain.Record) (domain.ConfigSnapshot, error) {
	if last == nil {
		return domain.ConfigSnapshot{}, fmt.Errorf("%w: branch %s has no run to reuse", agentdomain.ErrInvalidSpec, b)
	}
	if len(last.Config.Body) == 0 {
		return last.Config, nil
	}
	lastSel, err := agentapp.DecodeRunSelection(last.Config.Body)
	if err != nil {
		c.logger().WarnContext(ctx, "run: decode last run selection failed; reusing frozen config",
			"branch", b, "run", last.ID, "err", err)
		return last.Config, nil
	}
	if lastSel == nil {
		return last.Config, nil
	}
	cfg, err := c.freeze(ctx, o, *lastSel)
	if err != nil {
		if isSelectionFallbackErr(ctx, err) {
			c.logger().WarnContext(ctx, "run: re-resolve last run selection failed; falling back to frozen config",
				"branch", b, "run", last.ID, "err", err)
			return last.Config, nil
		}
		return domain.ConfigSnapshot{}, err
	}
	return cfg, nil
}

// GetSelection reads the branch's committed run selection for
// GET /branches/{id}/agent-selection. Uncommitted composer drafts live client-
// side; when the latest committed run is in chat mode, InactiveAgent returns
// the most recent committed agent-mode run selection on the branch (or its
// tree's root branch).
func (c Configs) GetSelection(ctx context.Context, _ kernel.OwnerID, b kernel.BranchID) (BranchSelectionView, error) {
	last, err := c.Runs.Last(ctx, b)
	if err != nil {
		return BranchSelectionView{}, err
	}
	if last == nil || len(last.Config.Body) == 0 {
		return BranchSelectionView{From: SelectionFromLegacy}, nil
	}
	sel, err := agentapp.SelectionFromSnapshot(last.Config.Body)
	if err != nil {
		c.logger().WarnContext(ctx, "run: decode last run selection failed; treating as legacy",
			"branch", b, "run", last.ID, "err", err)
		return BranchSelectionView{From: SelectionFromLegacy}, nil
	}
	if sel == nil {
		return BranchSelectionView{From: SelectionFromLegacy}, nil
	}
	view := BranchSelectionView{
		Selection: sel,
		RunID:     last.ID,
		From:      SelectionFromRun,
	}
	if last.Config.Mode == agentdomain.ModeChat || isChatRunSelection(*sel) {
		lastAgent, err := c.Runs.LastAgent(ctx, last.Tree, b)
		if err != nil {
			return BranchSelectionView{}, err
		}
		if lastAgent != nil && len(lastAgent.Config.Body) > 0 {
			inactive, err := agentapp.SelectionFromSnapshot(lastAgent.Config.Body)
			if err != nil {
				c.logger().WarnContext(ctx, "run: decode last agent selection failed; omitting inactive_agent",
					"branch", b, "run", lastAgent.ID, "err", err)
			} else {
				view.InactiveAgent = inactive
			}
		}
	}
	return view, nil
}

func isChatRunSelection(sel agentapp.RunSelection) bool {
	return sel.Chat || sel.PresetID == agentdomain.BuiltinPrefix+string(agentdomain.ModeChat) ||
		(sel.Inline == nil && sel.PresetID == "" && sel.UseDraft == "")
}

func (c Configs) freeze(ctx context.Context, o kernel.OwnerID, sel AgentSelection) (domain.ConfigSnapshot, error) {
	rc, err := c.Agents.ForRun(ctx, o, sel)
	if err != nil {
		return domain.ConfigSnapshot{}, err
	}
	hash := sha256.Sum256(rc.Body)
	fg := c.FgWindow
	if fg == 0 {
		fg = DefaultFgWindow
	}
	return domain.ConfigSnapshot{Body: rc.Body, Hash: hash[:], Mode: rc.Mode, FgWindow: fg}, nil
}

func (c Configs) logger() *slog.Logger {
	if c.Log != nil {
		return c.Log
	}
	return slog.Default()
}

// isSelectionFallbackErr reports errors caused by a deleted preset, removed
// model, revoked skill or unknown tool group during re-resolution, where
// wake/continue/compact should fall back to last.Config instead of failing.
func isSelectionFallbackErr(ctx context.Context, err error) bool {
	if ctx.Err() != nil {
		return false
	}
	return errors.Is(err, agentdomain.ErrPresetNotFound) ||
		errors.Is(err, agentdomain.ErrDraftNotFound) ||
		errors.Is(err, agentdomain.ErrInvalidSpec) ||
		errors.Is(err, agentdomain.ErrModeConflict) ||
		errors.Is(err, agentdomain.ErrModelRequired) ||
		errors.Is(err, agentdomain.ErrUnknownSkill) ||
		errors.Is(err, modelapp.ErrNotFound) ||
		errors.Is(err, toolsdomain.ErrUnknownToolGroup)
}
