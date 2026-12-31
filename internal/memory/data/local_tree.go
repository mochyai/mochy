//go:build darwin || linux || windows

package data

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/machine/app/localroot"
	"github.com/mochyai/mochy/internal/memory/app"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/toolrt"
)

// LocalTree implements app.FileTree over an L2 localroot.Root for standalone
// desktop deployments. Lock order is strictly Root.mu -> SQLite.
type LocalTree struct {
	DB    store.DB
	Bind  app.Binder
	ReadB app.ReadBinder
	RootH *localroot.Root
}

var _ app.FileTree = (*LocalTree)(nil)

func (t *LocalTree) Root() app.RootSpec {
	dir := t.RootH.Dir()
	return app.RootSpec{
		DisplayRoot:  dir,
		Space:        toolrt.PathSpaceWorld,
		Prefix:       dir,
		SweepRootDir: t.RootH.CanonicalDir(),
		FoldCase:     true,
	}
}

func (t *LocalTree) rootDir() string {
	return t.RootH.CanonicalDir()
}

func (t *LocalTree) EnsureRoot(ctx context.Context, _ kernel.OwnerID) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return localErr("", t.RootH.EnsureDir())
}

func localErr(p string, err error) error {
	switch {
	case errors.Is(err, localroot.ErrConflict), errors.Is(err, localroot.ErrResetBusy):
		return fmt.Errorf("%s: %w", p, app.ErrConflict)
	case errors.Is(err, localroot.ErrInvalidPath):
		return fmt.Errorf("%s: %w", p, domain.InputError{Err: err})
	}
	return err
}

func (t *LocalTree) List(_ context.Context, _ kernel.OwnerID) (map[string]domain.ListedFile, error) {
	items, err := t.RootH.List()
	if err != nil {
		return nil, err
	}
	out := make(map[string]domain.ListedFile, len(items))
	for rel, m := range items {
		out[rel] = domain.ListedFile{
			Token:  m.Token,
			FileID: m.FileID,
			NodeID: m.NodeID,
		}
	}
	return out, nil
}

func (t *LocalTree) Read(_ context.Context, _ kernel.OwnerID, relPath string) ([]byte, string, error) {
	data, meta, err := t.RootH.Read(relPath)
	if err != nil {
		return nil, "", localErr(relPath, err)
	}
	return data, meta.Token, nil
}

func (t *LocalTree) ReadMeta(_ context.Context, _ kernel.OwnerID, relPath string) (app.ReadResult, error) {
	data, meta, err := t.RootH.Read(relPath)
	if err != nil {
		return app.ReadResult{}, localErr(relPath, err)
	}
	return app.ReadResult{Data: data, Token: meta.Token, NodeID: meta.NodeID}, nil
}

type lockedLocalReader struct {
	rv localroot.ReadView
}

func (r lockedLocalReader) List(_ context.Context, _ kernel.OwnerID) (map[string]domain.ListedFile, error) {
	items, err := r.rv.List()
	if err != nil {
		return nil, err
	}
	out := make(map[string]domain.ListedFile, len(items))
	for rel, m := range items {
		out[rel] = domain.ListedFile{
			Token:  m.Token,
			FileID: m.FileID,
			NodeID: m.NodeID,
		}
	}
	return out, nil
}

func (r lockedLocalReader) ReadMeta(_ context.Context, _ kernel.OwnerID, relPath string) (app.ReadResult, error) {
	data, meta, err := r.rv.Read(relPath)
	if err != nil {
		return app.ReadResult{}, localErr(relPath, err)
	}
	return app.ReadResult{Data: data, Token: meta.Token, NodeID: meta.NodeID}, nil
}

func (t *LocalTree) ReadForEpoch(ctx context.Context, o kernel.OwnerID, scopeID string, expectedEpoch int64, readFn func(ctx context.Context, rd app.EpochReader) error) error {
	err := t.RootH.ReadWithFence(ctx, localroot.FenceCheck{
		Owner:         o,
		ScopeID:       scopeID,
		RootDir:       t.rootDir(),
		ExpectedEpoch: expectedEpoch,
	}, func(rCtx context.Context, rv localroot.ReadView) error {
		return readFn(rCtx, lockedLocalReader{rv: rv})
	})
	return localErr("", err)
}

func (t *LocalTree) Write(ctx context.Context, o kernel.OwnerID, relPath string, data []byte, expectedToken string, fence app.WriteFence) (string, error) {
	tok, err := t.RootH.Write(ctx, relPath, data, expectedToken, localroot.FenceCheck{
		Owner:         o,
		ScopeID:       fence.ScopeID,
		RootDir:       t.rootDir(),
		ExpectedEpoch: fence.ExpectedEpoch,
		RunID:         fence.RunID,
		Gardener:      fence.Gardener,
	})
	return tok, localErr(relPath, err)
}

func (t *LocalTree) Delete(ctx context.Context, o kernel.OwnerID, relPath string, expectedToken string, fence app.WriteFence) error {
	return localErr(relPath, t.RootH.Delete(ctx, relPath, expectedToken, localroot.FenceCheck{
		Owner:         o,
		ScopeID:       fence.ScopeID,
		RootDir:       t.rootDir(),
		ExpectedEpoch: fence.ExpectedEpoch,
		RunID:         fence.RunID,
		Gardener:      fence.Gardener,
	}))
}

// PublishSummary runs the 3-step crash-safe desktop summary publish while
// keeping memory_state.pending_publish_json byte-identical to N-1 and storing
// root_dir and expected_node_id in memory_summary_publish_state. It propagates
// the exact (FileExpected, ExpectedNodeID) captured by inspectSummary without
// re-reading disk in Step 1.
func (t *LocalTree) PublishSummary(ctx context.Context, req app.SummaryPublishReq) (string, error) {
	rootDir := t.rootDir()
	fence := localroot.FenceCheck{
		Owner:         req.Owner,
		ScopeID:       req.ScopeID,
		RootDir:       rootDir,
		ExpectedEpoch: req.ExpectedEpoch,
	}
	expectedFile := req.FileExpected
	expectedNodeID := req.ExpectedNodeID

	// Step 1: stage & fsync sibling temp file (creating dir chain if absent).
	staged, err := t.RootH.StageTemp(ctx, req.RelPath, []byte(req.NewText), fence)
	if err != nil {
		return "", localErr(req.RelPath, err)
	}
	defer staged.Abort()

	pending := domain.PendingSummaryPublish{
		ResetEpoch:   req.ExpectedEpoch,
		FileExpected: expectedFile,
		TargetToken:  staged.TargetToken,
		TargetText:   req.NewText,
	}
	meta := domain.SummaryPublishMeta{
		Owner:          req.Owner,
		ScopeID:        req.ScopeID,
		RelPath:        req.RelPath,
		ResetEpoch:     req.ExpectedEpoch,
		TargetToken:    staged.TargetToken,
		RootDir:        rootDir,
		ExpectedNodeID: expectedNodeID,
	}

	// Tx1: atomically register PendingPublish + side-table metadata.
	if err := t.DB.InTx(ctx, func(txCtx context.Context, tx store.Tx) error {
		v2 := t.Bind(tx).V2
		if err := v2.LockScope(req.Owner, req.ScopeID); err != nil {
			return err
		}
		sw, err := v2.GetResetSweep(req.Owner, req.ScopeID, rootDir)
		if err != nil {
			return err
		}
		if sw.Active {
			return app.ErrConflict
		}
		st, _, err := v2.GetState(req.Owner, req.ScopeID)
		if err != nil {
			return err
		}
		if st.ResetEpoch != req.ExpectedEpoch {
			return domain.ErrEpochMismatch
		}
		if st.LastTokens[req.RelPath] != req.ObservedBase {
			return app.ErrConflict
		}
		if _, exists := st.PendingPublish[req.RelPath]; exists {
			return app.ErrConflict
		}
		if req.PreCheck != nil {
			if err := req.PreCheck(txCtx, tx); err != nil {
				return err
			}
		}
		nextPend := cloneMap(st.PendingPublish)
		nextPend[req.RelPath] = pending
		if err := v2.SaveSummaryState(req.Owner, req.ScopeID, req.ExpectedEpoch, domain.SummaryStatePatch{Pending: nextPend}); err != nil {
			return err
		}
		return v2.UpsertSummaryPublishMeta(meta)
	}); err != nil {
		return "", err
	}

	// Step 2: under exclusive Root.mu, verify exact DB pending/meta CAS, verify
	// live on-disk target CAS, atomically Link (create-only) or Rename, and
	// sync the newly created directory chain (incl. filepath.Dir(root) if new).
	if err := t.RootH.CommitTemp(ctx, staged, req.RelPath, expectedFile, expectedNodeID, fence, func(cCtx context.Context) error {
		return t.verifyPendingSnapshot(cCtx, req.Owner, req.ScopeID, rootDir, req.RelPath, pending, meta)
	}); err != nil {
		return "", localErr(req.RelPath, err)
	}

	// Step 3 (Tx2): CAS-check pending/meta again, commit baseline, clear pending + side-table row.
	if err := t.finishPendingCommit(ctx, req.Owner, req.ScopeID, req.RelPath, req.ExpectedEpoch, pending, &meta, req.CommitBaseline); err != nil {
		return "", err
	}
	return staged.TargetToken, nil
}

// RemoveSectionSummary removes an empty non-global section summary under
// exclusive Root.mu -> LockScope, checking both token and physical NodeID to
// preserve concurrent edits and replaced files with identical bytes.
func (t *LocalTree) RemoveSectionSummary(ctx context.Context, req app.SummaryRemoveReq) error {
	rootDir := t.rootDir()
	fence := localroot.FenceCheck{
		Owner:         req.Owner,
		ScopeID:       req.ScopeID,
		RootDir:       rootDir,
		ExpectedEpoch: req.ExpectedEpoch,
	}
	return t.RootH.WithExclusive(func(h localroot.ExclusiveHandle) error {
		var hasPending bool
		if err := t.DB.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
			v2 := t.ReadB(sn)
			sw, err := v2.GetResetSweep(req.Owner, req.ScopeID, rootDir)
			if err != nil {
				return err
			}
			if sw.Active {
				return app.ErrConflict
			}
			st, _, err := v2.GetState(req.Owner, req.ScopeID)
			if err != nil {
				return err
			}
			if st.ResetEpoch != req.ExpectedEpoch {
				return domain.ErrEpochMismatch
			}
			if st.LastTokens[req.RelPath] != req.ObservedBase {
				return app.ErrConflict
			}
			_, hasPending = st.PendingPublish[req.RelPath]
			return nil
		}); err != nil {
			return err
		}
		if hasPending {
			return app.ErrConflict
		}
		if req.FileExists {
			if err := h.RemoveFile(ctx, req.RelPath, req.ExpectedFile, req.ExpectedNodeID, fence); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return localErr(req.RelPath, err)
			}
		}
		return t.DB.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			v2 := t.Bind(tx).V2
			if err := v2.LockScope(req.Owner, req.ScopeID); err != nil {
				return err
			}
			sw, err := v2.GetResetSweep(req.Owner, req.ScopeID, rootDir)
			if err != nil {
				return err
			}
			if sw.Active {
				return app.ErrConflict
			}
			st, _, err := v2.GetState(req.Owner, req.ScopeID)
			if err != nil {
				return err
			}
			if st.ResetEpoch != req.ExpectedEpoch {
				return domain.ErrEpochMismatch
			}
			if st.LastTokens[req.RelPath] != req.ObservedBase {
				return app.ErrConflict
			}
			if _, hasPending := st.PendingPublish[req.RelPath]; hasPending {
				return app.ErrConflict
			}
			if err := v2.DeleteSummaryPublishMeta(req.Owner, req.ScopeID, req.RelPath); err != nil {
				return err
			}
			return v2.SaveSummaryState(req.Owner, req.ScopeID, req.ExpectedEpoch, domain.UpdateSingleSummaryBaseline(st, req.RelPath, "", "", true))
		})
	})
}

// RecoverPendingSummary implements the unified 3-branch zero-replay
// crash-recovery state machine with cross-directory isolation and zero
// inode-reuse ambiguity:
//   - Cross-root check: clears stale metadata if meta.RootDir != curRootDir.
//   - Branch 1: curExists && curToken == p.TargetToken -> sync dir & commit.
//   - Branch 2: !curExists || (p.FileExpected != "" && curToken == p.FileExpected)
//     || hard-corrupt with valid cards -> clear pending without replaying
//     TargetText so Refresh recomputes from current directory cards.
//   - Branch 3: everything else -> preserve disk, hand to librarian via
//     non-recursive lock handoff (SummaryRecoveryHandedToAdmin).
func (t *LocalTree) RecoverPendingSummary(ctx context.Context, o kernel.OwnerID, scopeID, relPath string, expectedEpoch int64,
	p domain.PendingSummaryPublish, meta domain.SummaryPublishMeta, hasMeta bool,
) (app.SummaryRecoveryOutcome, error) {
	if p.ResetEpoch != expectedEpoch {
		return app.SummaryRecoveryNone, nil
	}
	rootDir := t.rootDir()
	var outcome app.SummaryRecoveryOutcome
	err := t.RootH.WithExclusive(func(h localroot.ExclusiveHandle) error {
		if hasMeta && meta.RootDir != "" && meta.RootDir != rootDir {
			if err := t.clearPendingOnly(ctx, o, scopeID, relPath, expectedEpoch, p, &meta); err != nil {
				return err
			}
			outcome = app.SummaryRecoveryCleared
			return nil
		}

		curBytes, curMeta, err := h.ReadView().Read(relPath)
		curExists := err == nil
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return localErr(relPath, err)
		}
		var metaPtr *domain.SummaryPublishMeta
		if hasMeta {
			metaPtr = &meta
		}
		corruptWithCards := false
		if curExists && curMeta.Token != p.TargetToken && curMeta.Token != p.FileExpected {
			if domain.IsHardCorruptSummary(curBytes) && sectionHasValidCard(h, relPath) {
				corruptWithCards = true
			}
		}

		switch {
		case curExists && curMeta.Token == p.TargetToken:
			if err := h.SyncParentDir(relPath); err != nil {
				return err
			}
			if err := t.finishPendingCommit(ctx, o, scopeID, relPath, expectedEpoch, p, metaPtr, nil); err != nil {
				return err
			}
			outcome = app.SummaryRecoveryCommitted
			return nil
		case !curExists || (p.FileExpected != "" && curMeta.Token == p.FileExpected) || corruptWithCards:
			if err := t.clearPendingOnly(ctx, o, scopeID, relPath, expectedEpoch, p, metaPtr); err != nil {
				return err
			}
			outcome = app.SummaryRecoveryCleared
			return nil
		default:
			outcome = app.SummaryRecoveryHandedToAdmin
			return nil
		}
	})
	return outcome, err
}

func sectionHasValidCard(h localroot.ExclusiveHandle, summaryRelPath string) bool {
	prefix := domain.GlobalCardsPrefix
	if strings.HasPrefix(summaryRelPath, domain.SectionsPrefix) {
		rest := strings.TrimPrefix(summaryRelPath, domain.SectionsPrefix)
		if sec, _, ok := strings.Cut(rest, "/"); ok && sec != "" {
			prefix = domain.SectionsPrefix + sec + "/" + domain.CardsSubdir + "/"
		}
	}
	paths, err := h.ListPaths()
	if err != nil {
		return false
	}
	for _, rel := range paths {
		if !strings.HasPrefix(rel, prefix) || !domain.IsCardRelPath(rel) {
			continue
		}
		data, _, rerr := h.ReadView().Read(rel)
		if rerr != nil {
			continue
		}
		if _, perr := domain.ParseCard(data); perr == nil {
			return true
		}
	}
	return false
}

func (t *LocalTree) clearPendingOnly(ctx context.Context, o kernel.OwnerID, scopeID, relPath string, expectedEpoch int64,
	p domain.PendingSummaryPublish, expectMeta *domain.SummaryPublishMeta,
) error {
	return t.DB.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		v2 := t.Bind(tx).V2
		if err := v2.LockScope(o, scopeID); err != nil {
			return err
		}
		st, _, err := v2.GetState(o, scopeID)
		if err != nil {
			return err
		}
		if st.ResetEpoch != expectedEpoch {
			return domain.ErrEpochMismatch
		}
		if cur, ok := st.PendingPublish[relPath]; !ok || cur != p {
			return app.ErrConflict
		}
		if expectMeta != nil {
			curMeta, found, merr := v2.GetSummaryPublishMeta(o, scopeID, relPath)
			if merr != nil {
				return merr
			}
			if !found || curMeta != *expectMeta {
				return app.ErrConflict
			}
		}
		nextPending := cloneMap(st.PendingPublish)
		delete(nextPending, relPath)
		if err := v2.DeleteSummaryPublishMeta(o, scopeID, relPath); err != nil {
			return err
		}
		return v2.SaveSummaryState(o, scopeID, expectedEpoch, domain.SummaryStatePatch{Pending: nextPending})
	})
}

func (t *LocalTree) verifyPendingSnapshot(ctx context.Context, o kernel.OwnerID, scopeID, rootDir, relPath string, p domain.PendingSummaryPublish, meta domain.SummaryPublishMeta) error {
	return t.DB.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
		v2 := t.ReadB(sn)
		sw, err := v2.GetResetSweep(o, scopeID, rootDir)
		if err != nil {
			return err
		}
		if sw.Active {
			return app.ErrConflict
		}
		st, _, err := v2.GetState(o, scopeID)
		if err != nil {
			return err
		}
		if st.ResetEpoch != p.ResetEpoch {
			return domain.ErrEpochMismatch
		}
		if cur, ok := st.PendingPublish[relPath]; !ok || cur != p {
			return app.ErrConflict
		}
		curMeta, found, err := v2.GetSummaryPublishMeta(o, scopeID, relPath)
		if err != nil {
			return err
		}
		if !found || curMeta != meta {
			return app.ErrConflict
		}
		return nil
	})
}

func (t *LocalTree) finishPendingCommit(ctx context.Context, o kernel.OwnerID, scopeID, relPath string, expectedEpoch int64,
	p domain.PendingSummaryPublish, expectMeta *domain.SummaryPublishMeta,
	extra func(context.Context, store.Tx, string) error,
) error {
	return t.DB.InTx(ctx, func(txCtx context.Context, tx store.Tx) error {
		v2 := t.Bind(tx).V2
		if err := v2.LockScope(o, scopeID); err != nil {
			return err
		}
		st, _, err := v2.GetState(o, scopeID)
		if err != nil {
			return err
		}
		if st.ResetEpoch != expectedEpoch {
			return domain.ErrEpochMismatch
		}
		if cur, ok := st.PendingPublish[relPath]; !ok || cur != p {
			return app.ErrConflict
		}
		if expectMeta != nil {
			curMeta, found, merr := v2.GetSummaryPublishMeta(o, scopeID, relPath)
			if merr != nil {
				return merr
			}
			if !found || curMeta != *expectMeta {
				return app.ErrConflict
			}
		}
		patch := domain.UpdateSingleSummaryBaseline(st, relPath, p.TargetToken, p.TargetText, false)
		if err := v2.SaveSummaryState(o, scopeID, expectedEpoch, patch); err != nil {
			return err
		}
		if err := v2.DeleteSummaryPublishMeta(o, scopeID, relPath); err != nil {
			return err
		}
		if extra != nil {
			return extra(txCtx, tx, p.TargetToken)
		}
		return nil
	})
}

func (t *LocalTree) BeginReset(ctx context.Context, o kernel.OwnerID, scopeID string,
	commitInTx func(ctx context.Context, tx store.Tx, rootDir string, victims []domain.ResetVictim) (int64, bool, error),
) error {
	rootDir := t.rootDir()
	return t.RootH.WithExclusive(func(h localroot.ExclusiveHandle) error {
		items, err := h.List()
		if err != nil {
			return err
		}
		victims := make([]domain.ResetVictim, 0, len(items))
		for rel, m := range items {
			victims = append(victims, domain.ResetVictim{
				RootDir: rootDir,
				RelPath: rel,
				FileID:  m.FileID,
				Token:   m.Token,
			})
		}
		return t.DB.InTx(ctx, func(txCtx context.Context, tx store.Tx) error {
			v2 := t.Bind(tx).V2
			if err := v2.LockScope(o, scopeID); err != nil {
				return err
			}
			_, _, err := commitInTx(txCtx, tx, rootDir, victims)
			return err
		})
	})
}

func (t *LocalTree) ReconcileResetVictim(ctx context.Context, lease *kernel.LeaseRef, o kernel.OwnerID, scopeID string,
	expectedEpoch int64, v domain.ResetVictim,
	settleInTx func(tx store.Tx) (bool, error),
) error {
	rootDir := t.rootDir()
	if v.RootDir != "" && v.RootDir != rootDir {
		return nil
	}
	var txOpts []store.TxOption
	if lease != nil && lease.Key != "" {
		txOpts = append(txOpts, store.Fenced(*lease))
	}
	return t.RootH.WithExclusive(func(h localroot.ExclusiveHandle) error {
		fence := localroot.FenceCheck{
			Owner:            o,
			ScopeID:          scopeID,
			RootDir:          rootDir,
			ExpectedEpoch:    expectedEpoch,
			AllowActiveSweep: true,
		}
		if _, err := h.DeleteResetVictim(ctx, fence, v.RelPath, v.FileID, v.Token); err != nil {
			if errors.Is(err, localroot.ErrConflict) {
				// Already superseded or sweep completed.
				return nil
			}
			return err
		}
		return t.DB.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			v2 := t.Bind(tx).V2
			if err := v2.LockScope(o, scopeID); err != nil {
				return err
			}
			sw, err := v2.GetResetSweep(o, scopeID, rootDir)
			if err != nil {
				return err
			}
			if !sw.Active || sw.ResetEpoch != expectedEpoch {
				return nil
			}
			_, err = settleInTx(tx)
			return err
		}, txOpts...)
	})
}

func (t *LocalTree) WithDispatchBarrier(ctx context.Context, fn func(context.Context, app.EpochReader) error) error {
	return t.RootH.WithExclusive(func(h localroot.ExclusiveHandle) error {
		return fn(ctx, lockedLocalReader{rv: h.ReadView()})
	})
}
