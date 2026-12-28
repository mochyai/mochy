package app

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/memory/domain"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
)

const onReadTouchTimeout = 2 * time.Second

var (
	gardenerAllowedTools = []tool.ToolName{
		toolsdomain.ToolRead,
		toolsdomain.ToolWrite,
		toolsdomain.ToolEdit,
		toolsdomain.ToolDelete,
		toolsdomain.ToolGlob,
	}
	librarianAllowedTools = []tool.ToolName{
		toolsdomain.ToolRead,
		toolsdomain.ToolWrite,
		toolsdomain.ToolEdit,
		toolsdomain.ToolDelete,
		toolsdomain.ToolGlob,
		tool.ToolName("ListSessions"),
		tool.ToolName("ReadSession"),
	}
)

var _ loopapp.RunScopeContributor = (*Service)(nil)

// matchesLocalWorld reports whether worldKey belongs to the local host install
// that owns this FileTree when running on PathSpaceWorld.
func (s *Service) matchesLocalWorld(owner kernel.OwnerID, worldKey string) bool {
	if s.d.LocalInstall != "" {
		local := machinedomain.LocalMachineID(owner, s.d.LocalInstall)
		return strings.HasPrefix(worldKey, machinedomain.WorldKeyPrefix(owner, local))
	}
	return worldKey != ""
}

func (s *Service) localWorldPrefix(owner kernel.OwnerID) string {
	if s.d.Tree.Root().Space != toolrt.PathSpaceWorld || s.d.LocalInstall == "" {
		return ""
	}
	local := machinedomain.LocalMachineID(owner, s.d.LocalInstall)
	return machinedomain.WorldKeyPrefix(owner, local)
}

func (s *Service) memRootRule(worldPrefix string) toolrt.PathRule {
	rs := s.d.Tree.Root()
	return toolrt.PathRule{
		Space:       rs.Space,
		Prefix:      rs.Prefix,
		FoldCase:    rs.FoldCase,
		WorldPrefix: worldPrefix,
	}
}

func memoryDenyWriteRules(root toolrt.PathRule) []toolrt.PathRule {
	prefix := strings.TrimRight(filepath.ToSlash(root.Prefix), "/")
	join := func(rel string) string {
		if prefix == "" {
			return rel
		}
		return prefix + "/" + rel
	}
	return []toolrt.PathRule{
		{Space: root.Space, Prefix: join(domain.GlobalSummaryRelPath), FoldCase: true, WorldPrefix: root.WorldPrefix},
		{Space: root.Space, Prefix: join(domain.LegacyGlobalPrefix + domain.V2SummaryFilename), FoldCase: true, WorldPrefix: root.WorldPrefix},
		{Space: root.Space, Prefix: join(domain.SectionsPrefix + "*/" + domain.V2SummaryFilename), FoldCase: true, WorldPrefix: root.WorldPrefix},
		{Space: root.Space, Prefix: join("_internal/manual-edits"), FoldCase: true, WorldPrefix: root.WorldPrefix},
	}
}

func memoryDenySubtreeWriteRules(root toolrt.PathRule) []toolrt.PathRule {
	return []toolrt.PathRule{root}
}

// ContributeRunScope implements run/app/loop.RunScopeContributor.
//   - Maintenance runs receive TrustedHidden=true, exact tool allowlists,
//     optional desktop dirworld WorldOverride (nil on cloud), and direct
//     <mem_root> AllowOnly + DenyWrite + DenySubtreeWrite + ValidateWrite +
//     BeginWrite carrying (epoch, runID, gardener).
//   - Foreground / non-maintenance runs receive DenyWrite + DenySubtreeWrite
//     (scoped by WorldPrefix on desktop), ValidateWrite, BeginWrite (binding
//     epoch & desktop LocalPermit), AfterWrite (desktop refresh scheduling),
//     and OnRead (visible runs only, using caller ctx timeout).
func (s *Service) ContributeRunScope(ctx context.Context, req loopapp.RunScopeReq) (loopapp.RunScope, bool, error) {
	if isMaintenanceSource(req.SourceKind, req.SourceID) {
		if err := s.EnsureScopeRoot(ctx, req.Owner); err != nil {
			return loopapp.RunScope{}, false, err
		}
		root := s.memRootRule("")
		allowed := gardenerAllowedTools
		isGardener := true
		if toolsdomain.HasGroup(req.Selection, tool.GroupSessions) {
			allowed = librarianAllowedTools
			isGardener = false
		}
		var (
			boundEpoch int64
			world      execenv.World
		)
		if err := s.d.DB.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
			ep, err := s.d.BindRead(sn).GetResetEpoch(req.Owner, domain.DefaultScopeID)
			boundEpoch = ep
			return err
		}); err != nil {
			return loopapp.RunScope{}, false, err
		}
		if s.d.BindDirWorld != nil {
			world = s.d.BindDirWorld(req.Owner, domain.DefaultScopeID, req.Run, boundEpoch, isGardener)
		}
		pol := &toolrt.PathPolicy{
			AllowOnly:        []toolrt.PathRule{root},
			DenyWrite:        memoryDenyWriteRules(root),
			DenySubtreeWrite: memoryDenySubtreeWriteRules(root),
			ValidateWrite:    s.cardValidateWrite(req.Owner, root, true),
			BeginWrite:       s.maintenanceBeginWrite(req.Owner, req.Run, isGardener),
		}
		return loopapp.RunScope{
			TrustedHidden: true,
			WorldOverride: world,
			PathPolicy:    pol,
			AllowedTools:  allowed,
		}, true, nil
	}

	root := s.memRootRule(s.localWorldPrefix(req.Owner))
	pol := &toolrt.PathPolicy{
		DenyWrite:        memoryDenyWriteRules(root),
		DenySubtreeWrite: memoryDenySubtreeWriteRules(root),
		ValidateWrite:    s.cardValidateWrite(req.Owner, root, false),
		BeginWrite:       s.foregroundBeginWrite(req.Owner, root),
		AfterWrite:       s.foregroundAfterWrite(req.Owner, root),
	}
	if !req.Hidden {
		pol.OnRead = s.foregroundCardOnRead(req.Owner, root)
	}
	return loopapp.RunScope{PathPolicy: pol}, true, nil
}

func (s *Service) maintenanceBeginWrite(o kernel.OwnerID, runID kernel.RunID, isGardener bool) func(context.Context, toolrt.WriteValidation) (context.Context, toolrt.WriteFenceToken, error) {
	return func(ctx context.Context, _ toolrt.WriteValidation) (context.Context, toolrt.WriteFenceToken, error) {
		var (
			ep   int64
			busy bool
		)
		if err := s.d.DB.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
			v2 := s.d.BindRead(sn)
			sw, err := v2.GetResetSweep(o, domain.DefaultScopeID, s.sweepRootDir())
			if err != nil {
				return err
			}
			busy = sw.Active
			ep, err = v2.GetResetEpoch(o, domain.DefaultScopeID)
			return err
		}); err != nil {
			return ctx, toolrt.WriteFenceToken{}, err
		}
		if busy {
			return ctx, toolrt.WriteFenceToken{}, fmt.Errorf("%w: %s", toolrt.ErrPathDenied, ErrBusy)
		}
		return ctx, toolrt.WriteFenceToken{
			Valid:      true,
			ScopeID:    domain.DefaultScopeID,
			Epoch:      ep,
			SlotHolder: string(runID),
			Gardener:   isGardener,
		}, nil
	}
}

func (s *Service) foregroundBeginWrite(o kernel.OwnerID, root toolrt.PathRule) func(context.Context, toolrt.WriteValidation) (context.Context, toolrt.WriteFenceToken, error) {
	return func(ctx context.Context, ev toolrt.WriteValidation) (context.Context, toolrt.WriteFenceToken, error) {
		if ev.Space != root.Space {
			return ctx, toolrt.WriteFenceToken{}, nil
		}
		isWorld := root.Space == toolrt.PathSpaceWorld
		if isWorld && !s.matchesLocalWorld(o, ev.WorldKey) {
			return ctx, toolrt.WriteFenceToken{}, nil
		}
		_, ok := relUnderRootFold(root.Space, ev.Target, root.Prefix, root.FoldCase)
		if !ok {
			return ctx, toolrt.WriteFenceToken{}, nil
		}
		var (
			ep   int64
			busy bool
		)
		if err := s.d.DB.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
			v2 := s.d.BindRead(sn)
			sw, err := v2.GetResetSweep(o, domain.DefaultScopeID, s.sweepRootDir())
			if err != nil {
				return err
			}
			busy = sw.Active
			ep, err = v2.GetResetEpoch(o, domain.DefaultScopeID)
			return err
		}); err != nil {
			return ctx, toolrt.WriteFenceToken{}, err
		}
		if busy {
			return ctx, toolrt.WriteFenceToken{}, fmt.Errorf("%w: %s", toolrt.ErrPathDenied, ErrBusy)
		}
		return ctx, toolrt.WriteFenceToken{
			Valid:       true,
			LocalPermit: isWorld,
			ScopeID:     domain.DefaultScopeID,
			Epoch:       ep,
		}, nil
	}
}

func (s *Service) foregroundAfterWrite(o kernel.OwnerID, root toolrt.PathRule) func(context.Context, toolrt.WriteCommit) {
	if root.Space != toolrt.PathSpaceWorld {
		return nil
	}
	return func(ctx context.Context, ev toolrt.WriteCommit) {
		if _, ok := s.matchCardTarget(o, root, ev.Space, ev.WorldKey, ev.Target, false); !ok || s.d.Work == nil {
			return
		}
		var ep int64
		if err := s.d.DB.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
			var err error
			ep, err = s.d.BindRead(sn).GetResetEpoch(o, domain.DefaultScopeID)
			return err
		}); err != nil {
			s.d.Log.WarnContext(ctx, "memory: read epoch after local card write", "owner", o, "err", err)
			return
		}
		s.scheduleRefreshBestEffort(ctx, o, ep)
	}
}

func (s *Service) scheduleRefreshBestEffort(ctx context.Context, o kernel.OwnerID, epoch int64) {
	now := s.d.Clock.Now().UTC()
	if err := s.d.DB.InTx(ctx, func(txCtx context.Context, tx store.Tx) error {
		r := s.d.Bind(tx)
		on, err := r.V2.SettingsEnabled(txCtx, o)
		if err != nil || !on {
			return err
		}
		if err := r.V2.LockScope(o, domain.DefaultScopeID); err != nil {
			return err
		}
		curEp, err := r.V2.GetResetEpoch(o, domain.DefaultScopeID)
		if err != nil || curEp != epoch {
			return err
		}
		return s.scheduleRefreshTx(txCtx, tx, o, domain.DefaultScopeID, curEp, now)
	}); err != nil {
		s.d.Log.WarnContext(ctx, "memory: schedule refresh for local card write", "owner", o, "err", err)
	}
}

// foregroundCardOnRead records a monotonic last_used_at LRU touch after a
// visible Read delivers a non-empty memory card body. It reuses caller ctx
// bounded by ClockTimeout (zero context.WithoutCancel).
func (s *Service) foregroundCardOnRead(o kernel.OwnerID, root toolrt.PathRule) func(context.Context, toolrt.ReadEvent) {
	return func(ctx context.Context, ev toolrt.ReadEvent) {
		rel, ok := s.matchCardTarget(o, root, ev.Space, ev.WorldKey, ev.Target, false)
		if !ok || s.d.Clock == nil {
			return
		}
		usedAt := s.d.Clock.Now()
		tctx, cancel := kernel.ClockTimeout(ctx, s.d.Clock, onReadTouchTimeout)
		defer cancel()
		if err := s.d.DB.InTx(tctx, func(txCtx context.Context, tx store.Tx) error {
			r := s.d.Bind(tx)
			on, err := r.V2.SettingsEnabled(txCtx, o)
			if err != nil || !on {
				return err
			}
			if busy, err := s.resetBusy(txCtx, tx, o); err != nil || busy {
				return err
			}
			return r.V2.TouchCardUsed(o, domain.DefaultScopeID, rel, usedAt, usedAt)
		}); err != nil {
			s.d.Log.WarnContext(ctx, "memory: touch card last_used_at", "owner", o, "path", rel, "err", err)
		}
	}
}

func (s *Service) cardValidateWrite(o kernel.OwnerID, root toolrt.PathRule, allowEmptyWorld bool) func(context.Context, toolrt.WriteValidation) (string, error) {
	return func(_ context.Context, ev toolrt.WriteValidation) (string, error) {
		rel, isCard := s.matchCardTarget(o, root, ev.Space, ev.WorldKey, ev.Target, allowEmptyWorld)
		if !isCard {
			return "", nil
		}
		_, newErr := domain.ParseCard(ev.NewData)
		if newErr == nil {
			return "", nil
		}
		oldInvalid := false
		if ev.OldExists {
			if ev.OldSize > domain.MaxCardBytes {
				oldInvalid = true
			} else {
				_, oldErr := domain.ParseCard(ev.OldData)
				oldInvalid = oldErr != nil
			}
		}
		if oldInvalid && int64(len(ev.NewData)) < ev.OldSize {
			return fmt.Sprintf("Warning: %s was saved (%d -> %d bytes) but is still invalid (%v) and excluded from summary.md; continue shrinking to <= %d bytes with valid frontmatter or split it into multiple cards.", rel, ev.OldSize, len(ev.NewData), newErr, domain.MaxCardBytes), nil
		}
		return "", fmt.Errorf("memory card %s rejected (%d bytes, max %d): %w; trim or split into focused cards before saving", rel, len(ev.NewData), domain.MaxCardBytes, newErr)
	}
}

func (s *Service) matchCardTarget(o kernel.OwnerID, root toolrt.PathRule, space toolrt.PathSpace, worldKey, target string, allowEmptyWorld bool) (string, bool) {
	if space != root.Space {
		return "", false
	}
	if root.Space == toolrt.PathSpaceWorld {
		if allowEmptyWorld {
			if worldKey != "" && !s.matchesLocalWorld(o, worldKey) {
				return "", false
			}
		} else if !s.matchesLocalWorld(o, worldKey) {
			return "", false
		}
	}
	rel, ok := relUnderRootFold(root.Space, target, root.Prefix, root.FoldCase)
	if !ok {
		return "", false
	}
	canon, ok := canonicalCardRelPath(rel, root.FoldCase)
	if !ok || domain.ValidateRelPath(canon) != nil {
		return "", false
	}
	return canon, true
}

func relUnderRootFold(space toolrt.PathSpace, target, root string, foldCase bool) (string, bool) {
	return toolrt.RelUnderRoot(space, target, root, foldCase)
}

func canonicalCardRelPath(rel string, foldCase bool) (string, bool) {
	if !foldCase {
		if domain.IsCardRelPath(rel) {
			return rel, true
		}
		return "", false
	}
	parts := strings.Split(rel, "/")
	var canon string
	switch len(parts) {
	case 3:
		if strings.EqualFold(parts[0], domain.GlobalDir) && strings.EqualFold(parts[1], "cards") {
			canon = domain.GlobalDir + "/cards/" + parts[2]
		}
	case 4:
		if strings.EqualFold(parts[0], "sections") && strings.EqualFold(parts[2], "cards") {
			canon = "sections/" + parts[1] + "/cards/" + parts[3]
		}
	}
	if canon != "" && domain.IsCardRelPath(canon) {
		return canon, true
	}
	return "", false
}
