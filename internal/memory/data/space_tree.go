package data

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"

	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/app"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/toolrt"
)

// SpaceTree implements app.FileTree over the owner's cloud space
// (space:/.agents/memories). Summary publication is single-transaction ACID;
// reset sweeps snapshot and conditionally delete victims by FileID + token.
type SpaceTree struct {
	DB      store.DB
	Bind    app.Binder
	ReadB   app.ReadBinder
	Space   *filesapp.Space
	Lister  *filesapp.ListSpace
	Reader  *filesapp.ReadEntry
	Writer  *filesapp.WriteEntry
	Deleter *filesapp.DeleteEntry
}

var _ app.FileTree = (*SpaceTree)(nil)

func (t *SpaceTree) Root() app.RootSpec {
	return app.RootSpec{
		DisplayRoot: resourceuri.FormatSpace(domain.CloudRoot),
		Space:       toolrt.PathSpaceCloud,
		Prefix:      domain.CloudRoot,
		FoldCase:    false,
	}
}

func (t *SpaceTree) EnsureRoot(ctx context.Context, _ kernel.OwnerID) error {
	return ctx.Err()
}

func actor(o kernel.OwnerID) filesdomain.Actor { return filesdomain.Actor{Owner: o} }

func entryPath(p string) (filesdomain.Path, error) {
	return filesdomain.ParsePath(domain.CloudRoot + "/" + p)
}

func cloudErr(p string, err error) error {
	switch {
	case errors.Is(err, filesdomain.ErrNotFound):
		return fmt.Errorf("%s: %w", p, fs.ErrNotExist)
	case errors.Is(err, filesdomain.ErrVersionConflict):
		return fmt.Errorf("%s: %w", p, app.ErrConflict)
	}
	return err
}

func (t *SpaceTree) List(ctx context.Context, o kernel.OwnerID) (map[string]domain.ListedFile, error) {
	root, err := filesdomain.ParseDir(domain.CloudRoot)
	if err != nil {
		return nil, err
	}
	out := map[string]domain.ListedFile{}
	pending := []filesdomain.Path{root}
	for len(pending) > 0 {
		dir := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		for cursor := ""; ; {
			l, err := t.Lister.Do(ctx, actor(o), dir, cursor, filesapp.MaxListLimit)
			if errors.Is(err, filesdomain.ErrNotFound) {
				break
			}
			if err != nil {
				return nil, err
			}
			for _, e := range l.Entries {
				rel := strings.TrimPrefix(e.Path.String(), domain.CloudRoot+"/")
				out[rel] = domain.ListedFile{
					Token:   string(e.Token),
					FileID:  string(e.FileID),
					ModTime: e.Modified,
				}
			}
			pending = append(pending, l.Dirs...)
			if cursor = l.Next; cursor == "" {
				break
			}
		}
	}
	return out, nil
}

func (t *SpaceTree) Read(ctx context.Context, o kernel.OwnerID, relPath string) ([]byte, string, error) {
	ep, err := entryPath(relPath)
	if err != nil {
		return nil, "", err
	}
	v, rc, err := t.Reader.Do(ctx, actor(o), ep, 0, filesapp.WholeFile)
	if err != nil {
		return nil, "", cloudErr(relPath, err)
	}
	defer rc.Close()
	b, err := io.ReadAll(rc)
	return b, string(v.Token), err
}

func (t *SpaceTree) ReadMeta(ctx context.Context, o kernel.OwnerID, relPath string) (app.ReadResult, error) {
	ep, err := entryPath(relPath)
	if err != nil {
		return app.ReadResult{}, err
	}
	v, rc, err := t.Reader.Do(ctx, actor(o), ep, 0, filesapp.WholeFile)
	if err != nil {
		return app.ReadResult{}, cloudErr(relPath, err)
	}
	defer rc.Close()
	b, err := io.ReadAll(rc)
	if err != nil {
		return app.ReadResult{}, err
	}
	return app.ReadResult{Data: b, Token: string(v.Token), NodeID: string(v.FileID)}, nil
}

func (t *SpaceTree) checkEpochSnapshot(ctx context.Context, o kernel.OwnerID, scopeID string, expectedEpoch int64) error {
	return t.DB.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
		v2 := t.ReadB(sn)
		sw, err := v2.GetResetSweep(o, scopeID, "")
		if err != nil {
			return err
		}
		if sw.Active {
			return fmt.Errorf("%w: reset sweep active", app.ErrConflict)
		}
		ep, err := v2.GetResetEpoch(o, scopeID)
		if err != nil {
			return err
		}
		if ep != expectedEpoch {
			return domain.ErrEpochMismatch
		}
		return nil
	})
}

func (t *SpaceTree) ReadForEpoch(ctx context.Context, o kernel.OwnerID, scopeID string, expectedEpoch int64, readFn func(ctx context.Context, rd app.EpochReader) error) error {
	if err := t.checkEpochSnapshot(ctx, o, scopeID, expectedEpoch); err != nil {
		return err
	}
	if err := readFn(ctx, t); err != nil {
		return err
	}
	return t.checkEpochSnapshot(ctx, o, scopeID, expectedEpoch)
}

func writeRequest(o kernel.OwnerID, p string, data []byte, expected string, fence app.WriteFence) (filesapp.WriteRequest, error) {
	ep, err := entryPath(p)
	if err != nil {
		return filesapp.WriteRequest{}, err
	}
	media := "application/octet-stream"
	if strings.HasSuffix(p, ".md") {
		media = "text/markdown; charset=utf-8"
	}
	return filesapp.WriteRequest{
		Actor:         actor(o),
		Path:          ep,
		Data:          data,
		MediaType:     media,
		Expected:      filesdomain.EntryToken(expected),
		HasBoundEpoch: true,
		BoundEpoch:    fence.ExpectedEpoch,
	}, nil
}

func fenceCtx(ctx context.Context, fence app.WriteFence) context.Context {
	ep := fence.ExpectedEpoch
	return filesapp.WithGateFence(ctx, filesapp.GateFence{
		BoundEpoch: &ep,
		SlotHolder: string(fence.RunID),
	})
}

func (t *SpaceTree) Write(ctx context.Context, o kernel.OwnerID, relPath string, data []byte, expectedToken string, fence app.WriteFence) (string, error) {
	req, err := writeRequest(o, relPath, data, expectedToken, fence)
	if err != nil {
		return "", err
	}
	ev, err := t.Writer.Do(fenceCtx(ctx, fence), req)
	if err != nil {
		return "", cloudErr(relPath, err)
	}
	return string(ev.Token), nil
}

func (t *SpaceTree) Delete(ctx context.Context, o kernel.OwnerID, relPath string, expectedToken string, fence app.WriteFence) error {
	ep, err := entryPath(relPath)
	if err != nil {
		return err
	}
	return cloudErr(relPath, t.Deleter.Do(fenceCtx(ctx, fence), actor(o), ep, filesdomain.EntryToken(expectedToken), nil))
}

// RemoveSectionSummary deletes an empty non-global section summary and clears
// its stored baselines atomically in one LockScope -> LockOwnerNamespace tx.
func (t *SpaceTree) RemoveSectionSummary(ctx context.Context, req app.SummaryRemoveReq) error {
	ep := req.ExpectedEpoch
	delCtx := filesapp.WithGateFence(ctx, filesapp.GateFence{BoundEpoch: &ep, SuppressNotify: true})
	entryP, err := entryPath(req.RelPath)
	if err != nil {
		return err
	}
	return t.DB.InTx(delCtx, func(txCtx context.Context, tx store.Tx) error {
		v2 := t.Bind(tx).V2
		if err := v2.LockScope(req.Owner, req.ScopeID); err != nil {
			return err
		}
		sw, err := v2.GetResetSweep(req.Owner, req.ScopeID, "")
		if err != nil {
			return err
		}
		if sw.Active {
			return fmt.Errorf("%w: reset sweep active", app.ErrConflict)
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
		if req.FileExists {
			if derr := t.Deleter.DeleteInWithFileID(txCtx, tx, actor(req.Owner), entryP, filesdomain.EntryToken(req.ExpectedFile), filesdomain.FileID(req.ExpectedNodeID)); derr != nil && !errors.Is(derr, filesdomain.ErrNotFound) {
				return cloudErr(req.RelPath, derr)
			}
		}
		if err := v2.DeleteSummaryPublishMeta(req.Owner, req.ScopeID, req.RelPath); err != nil {
			return err
		}
		return v2.SaveSummaryState(req.Owner, req.ScopeID, req.ExpectedEpoch, domain.UpdateSingleSummaryBaseline(st, req.RelPath, "", "", true))
	})
}

func (t *SpaceTree) PublishSummary(ctx context.Context, req app.SummaryPublishReq) (string, error) {
	ep := req.ExpectedEpoch
	pubCtx := filesapp.WithGateFence(ctx, filesapp.GateFence{BoundEpoch: &ep, SuppressNotify: true})
	wReq, err := writeRequest(req.Owner, req.RelPath, []byte(req.NewText), req.FileExpected, app.WriteFence{
		ScopeID:       req.ScopeID,
		ExpectedEpoch: req.ExpectedEpoch,
	})
	if err != nil {
		return "", err
	}
	if req.FileExpected != "" && req.ExpectedNodeID != "" {
		wReq.ExpectedFileID = filesdomain.FileID(req.ExpectedNodeID)
	}
	prepared, err := t.Writer.Prepare(pubCtx, wReq)
	if err != nil {
		return "", cloudErr(req.RelPath, err)
	}
	newTok := string(prepared.View().Token)
	err = t.DB.InTx(pubCtx, func(txCtx context.Context, tx store.Tx) error {
		v2 := t.Bind(tx).V2
		if err := v2.LockScope(req.Owner, req.ScopeID); err != nil {
			return err
		}
		sw, err := v2.GetResetSweep(req.Owner, req.ScopeID, "")
		if err != nil {
			return err
		}
		if sw.Active {
			return fmt.Errorf("%w: reset sweep active", app.ErrConflict)
		}
		st, _, err := v2.GetState(req.Owner, req.ScopeID)
		if err != nil {
			return err
		}
		if st.ResetEpoch != req.ExpectedEpoch {
			return domain.ErrEpochMismatch
		}
		if st.LastTokens[req.RelPath] != req.ObservedBase {
			return fmt.Errorf("%w: summary baseline moved for %s", app.ErrConflict, req.RelPath)
		}
		if req.PreCheck != nil {
			if err := req.PreCheck(txCtx, tx); err != nil {
				return err
			}
		}
		if err := prepared.ApplyIn(txCtx, tx); err != nil {
			return cloudErr(req.RelPath, err)
		}
		if req.CommitBaseline != nil {
			return req.CommitBaseline(txCtx, tx, newTok)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return newTok, nil
}

// RecoverPendingSummary handles legacy N-1 pending summary records on cloud
// (N writes cloud summaries atomically in one transaction).
func (t *SpaceTree) RecoverPendingSummary(ctx context.Context, o kernel.OwnerID, scopeID, relPath string, expectedEpoch int64, p domain.PendingSummaryPublish, _ domain.SummaryPublishMeta, _ bool) (app.SummaryRecoveryOutcome, error) {
	if p.ResetEpoch != expectedEpoch {
		return app.SummaryRecoveryNone, nil
	}
	_, curTok, err := t.Read(ctx, o, relPath)
	curExists := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return app.SummaryRecoveryNone, err
	}
	if curExists && curTok == p.TargetToken {
		if err := t.commitPendingBaseline(ctx, o, scopeID, relPath, expectedEpoch, p); err != nil {
			return app.SummaryRecoveryNone, err
		}
		return app.SummaryRecoveryCommitted, nil
	}
	if (!curExists && p.FileExpected == "") || (curExists && curTok == p.FileExpected) {
		var obsBase string
		if err := t.DB.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
			st, _, gerr := t.ReadB(sn).GetState(o, scopeID)
			if gerr != nil {
				return gerr
			}
			if st.ResetEpoch != expectedEpoch {
				return domain.ErrEpochMismatch
			}
			if cur, ok := st.PendingPublish[relPath]; !ok || cur != p {
				return app.ErrConflict
			}
			obsBase = st.LastTokens[relPath]
			return nil
		}); err != nil {
			return app.SummaryRecoveryNone, err
		}
		_, err := t.PublishSummary(ctx, app.SummaryPublishReq{
			Owner:         o,
			ScopeID:       scopeID,
			RelPath:       relPath,
			ExpectedEpoch: expectedEpoch,
			ObservedBase:  obsBase,
			FileExpected:  p.FileExpected,
			NewText:       p.TargetText,
			PreCheck: func(_ context.Context, tx store.Tx) error {
				st, _, gerr := t.Bind(tx).V2.GetState(o, scopeID)
				if gerr != nil {
					return gerr
				}
				if cur, ok := st.PendingPublish[relPath]; !ok || cur != p {
					return app.ErrConflict
				}
				return nil
			},
			CommitBaseline: func(_ context.Context, tx store.Tx, newTok string) error {
				v2 := t.Bind(tx).V2
				st, _, gerr := v2.GetState(o, scopeID)
				if gerr != nil {
					return gerr
				}
				if st.ResetEpoch != expectedEpoch {
					return domain.ErrEpochMismatch
				}
				if cur, ok := st.PendingPublish[relPath]; !ok || cur != p {
					return app.ErrConflict
				}
				patch := domain.UpdateSingleSummaryBaseline(st, relPath, newTok, p.TargetText, false)
				return v2.SaveSummaryState(o, scopeID, expectedEpoch, patch)
			},
		})
		if err != nil {
			return app.SummaryRecoveryNone, err
		}
		return app.SummaryRecoveryCommitted, nil
	}
	return app.SummaryRecoveryHandedToAdmin, nil
}

func (t *SpaceTree) commitPendingBaseline(ctx context.Context, o kernel.OwnerID, scopeID, relPath string, expectedEpoch int64, p domain.PendingSummaryPublish) error {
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
		patch := domain.UpdateSingleSummaryBaseline(st, relPath, p.TargetToken, p.TargetText, false)
		return v2.SaveSummaryState(o, scopeID, expectedEpoch, patch)
	})
}

func (t *SpaceTree) BeginReset(ctx context.Context, o kernel.OwnerID, scopeID string,
	commitInTx func(ctx context.Context, tx store.Tx, rootDir string, victims []domain.ResetVictim) (int64, bool, error),
) error {
	root, err := filesdomain.ParseDir(domain.CloudRoot)
	if err != nil {
		return err
	}
	return t.DB.InTx(ctx, func(txCtx context.Context, tx store.Tx) error {
		v2 := t.Bind(tx).V2
		if err := v2.LockScope(o, scopeID); err != nil {
			return err
		}
		entries, err := t.Space.EntriesBelowLockedInTx(txCtx, tx, o, root)
		if err != nil {
			return err
		}
		victims := make([]domain.ResetVictim, 0, len(entries))
		for _, e := range entries {
			rel := strings.TrimPrefix(e.Path.String(), domain.CloudRoot+"/")
			if rel == "" {
				continue
			}
			victims = append(victims, domain.ResetVictim{
				RelPath: rel,
				FileID:  string(e.FileID),
				Token:   string(e.Token),
			})
		}
		if _, err := t.Space.AbortPendingEntryUploadsOverlappingInTx(txCtx, tx, o, root); err != nil {
			return err
		}
		_, _, err = commitInTx(txCtx, tx, "", victims)
		return err
	})
}

func (t *SpaceTree) ReconcileResetVictim(ctx context.Context, lease *kernel.LeaseRef, o kernel.OwnerID, scopeID string,
	expectedEpoch int64, v domain.ResetVictim,
	settleInTx func(tx store.Tx) (bool, error),
) error {
	root, err := filesdomain.ParseDir(domain.CloudRoot)
	if err != nil {
		return err
	}
	var txOpts []store.TxOption
	if lease != nil && lease.Key != "" {
		txOpts = append(txOpts, store.Fenced(*lease))
	}
	ctx = filesapp.WithResetSweepAuth(ctx, filesapp.ResetSweepAuth{Epoch: expectedEpoch})
	return t.DB.InTx(ctx, func(txCtx context.Context, tx store.Tx) error {
		v2 := t.Bind(tx).V2
		if err := v2.LockScope(o, scopeID); err != nil {
			return err
		}
		sw, err := v2.GetResetSweep(o, scopeID, "")
		if err != nil {
			return err
		}
		if !sw.Active || sw.ResetEpoch != expectedEpoch {
			return nil
		}
		if _, err := t.Space.DeleteEntryByFileIDInTx(txCtx, tx, o, filesdomain.FileID(v.FileID), filesdomain.EntryToken(v.Token), root); err != nil {
			return err
		}
		done, err := settleInTx(tx)
		if err != nil {
			return err
		}
		if done {
			if err := t.Space.DropEmptyFoldersBelowInTx(txCtx, tx, o, root); err != nil {
				return err
			}
			if _, err := t.Space.AbortPendingEntryUploadsOverlappingInTx(txCtx, tx, o, root); err != nil {
				return err
			}
		}
		return nil
	}, txOpts...)
}

func (t *SpaceTree) WithDispatchBarrier(ctx context.Context, fn func(context.Context, app.EpochReader) error) error {
	return fn(ctx, t)
}

func cloneMap[K comparable, V any](src map[K]V) map[K]V {
	out := make(map[K]V, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}
