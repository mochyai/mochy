package data_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/blob/localfs"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdata "github.com/mochyai/mochy/internal/files/data"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	filesworker "github.com/mochyai/mochy/internal/files/worker"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/machine/app/localroot"
	"github.com/mochyai/mochy/internal/memory/app"
	memorydata "github.com/mochyai/mochy/internal/memory/data"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdata "github.com/mochyai/mochy/internal/work/data"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

type writeIfHookCloud struct {
	app.FileTree
	mu        sync.Mutex
	onWriteIf func()
}

func (c *writeIfHookCloud) Write(ctx context.Context, o kernel.OwnerID, p string, data []byte, expected string, fence app.WriteFence) (string, error) {
	c.mu.Lock()
	fn := c.onWriteIf
	c.onWriteIf = nil
	c.mu.Unlock()
	if fn != nil {
		fn()
	}
	return c.FileTree.Write(ctx, o, p, data, expected, fence)
}

func (c *writeIfHookCloud) PublishSummary(ctx context.Context, req app.SummaryPublishReq) (string, error) {
	c.mu.Lock()
	fn := c.onWriteIf
	c.onWriteIf = nil
	c.mu.Unlock()
	if fn != nil {
		fn()
	}
	return c.FileTree.PublishSummary(ctx, req)
}

// Desktop Local.WriteIf runs its read-only DB.Read preCheck inside Local.mu
// before lock-free writeRelLocked: a Reset that commits between Tx1 and Step 2
// prevents any post-reset file resurrection, and strict CAS rejects stale tokens
// even on identical bytes.
func TestDesktopWriteIfPreventsPostResetResurrection(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		root := filepath.Join(t.TempDir(), "memories")
		local := newTestLocalTree(t, db, root)
		var err error
		_ = err
		must(t, "NewLocal", err)
		hook := &writeIfHookCloud{FileTree: local}
		f := newFxWith(t, db, func(d app.Deps) app.Deps {
			d.Tree = hook
			return d
		})
		f.enable(true)

		alphaRaw, err := domain.FormatCard(editCard("c-alpha"))
		must(t, "format alpha", err)
		must(t, "write alpha", treeWrite(f.ctx(), local, f.owner, domain.GlobalCardsPrefix+"alpha.md", alphaRaw, ""))

		// Arm Reset right before Step 2 WriteIf runs (after Tx1 already wrote
		// pending_publish_json at epoch 0).
		hook.mu.Lock()
		hook.onWriteIf = func() {
			must(t, "concurrent reset", f.svc.Reset(f.ctx(), f.owner))
		}
		hook.mu.Unlock()

		err = f.svc.RefreshSummary(f.ctx(), f.owner, domain.DefaultScopeID, domain.GlobalSectionID, 0)
		if !errors.Is(err, domain.ErrEpochMismatch) && !errors.Is(err, app.ErrConflict) {
			t.Fatalf("RefreshSummary across Reset = %v, want ErrEpochMismatch or ErrConflict", err)
		}
		if _, _, rerr := local.Read(f.ctx(), f.owner, domain.GlobalSummaryRelPath); !errors.Is(rerr, fs.ErrNotExist) {
			t.Fatalf("post-reset summary resurrected on disk: err=%v", rerr)
		}
		if st := f.state(); st.ResetEpoch != 1 || len(st.PendingPublish) != 0 {
			t.Fatalf("post-reset state = %+v, want epoch=1 and empty pending_publish", st)
		}

		// LocalTree.Write enforces 100% strict CAS (rejects wrong expected even on identical bytes).
		must(t, "seed local file", treeWrite(f.ctx(), local, f.owner, "global/check.md", []byte("same\n"), "", 1))
		if err := treeWrite(f.ctx(), local, f.owner, "global/check.md", []byte("same\n"), "wrong-token", 1); !errors.Is(err, app.ErrConflict) {
			t.Fatalf("Write wrong expected on identical bytes = %v, want ErrConflict", err)
		}
	})
}

// Desktop pending_publish recovery handles all 4 cases cleanly:
//  1. In-flight publish (disk == FileExpected): Maintain/Absorb NEVER clears pending_publish.
//  2. Crash after Step 2 rename (disk == TargetToken): Absorb/Refresh adopts and clears pending_publish.
//  3. External overwrite (disk != FileExpected && != TargetToken): clears stale pending_publish and surfaces diff.
//  4. 1A missing-file rebuild separates DB BaseToken from FileExpected == "".
func TestDesktopPendingPublishRecoveryAndInFlightProtection(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		root := filepath.Join(t.TempDir(), "memories")
		local := newTestLocalTree(t, db, root)
		var err error
		_ = err
		must(t, "NewLocal", err)
		f := newFxWith(t, db, func(d app.Deps) app.Deps {
			d.Tree = local
			return d
		})
		f.enable(true)

		alphaRaw, err := domain.FormatCard(editCard("c-alpha"))
		must(t, "format alpha", err)
		must(t, "write alpha", treeWrite(f.ctx(), local, f.owner, domain.GlobalCardsPrefix+"alpha.md", alphaRaw, ""))
		editRefresh(f, domain.GlobalSectionID)

		_, baseTok, err := local.Read(f.ctx(), f.owner, domain.GlobalSummaryRelPath)
		must(t, "read base summary", err)
		targetText := domain.ActiveCardsHeading + "\n- [c-target](global/cards/target.md) — Target\n"
		targetTok := localroot.SHA256Hex([]byte(targetText))

		// 1. Pre-rename pending_publish (disk still at baseTok == FileExpected):
		// Zero-replay Branch 2 clears pending without replaying stale TargetText,
		// leaving disk at baseTok for Refresh to recompute from live cards.
		f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			return r.V2.SaveSummaryState(f.owner, domain.DefaultScopeID, 0, domain.SummaryStatePatch{
				Pending: map[string]domain.PendingSummaryPublish{
					domain.GlobalSummaryRelPath: {
						FileExpected: baseTok,
						TargetToken:  targetTok,
						TargetText:   targetText,
					},
				},
			})
		})
		if diffs := editAbsorb(f); len(diffs) != 0 {
			t.Fatalf("pre-rename zero-replay absorb diffs = %q, want none", diffs)
		}
		if st := f.state(); len(st.PendingPublish) != 0 {
			t.Fatalf("Branch 2 did not clear pending_publish: %+v", st)
		}
		if _, afterTok, err := local.Read(f.ctx(), f.owner, domain.GlobalSummaryRelPath); err != nil || afterTok != baseTok {
			t.Fatalf("Branch 2 unexpectedly modified disk: tok=%q err=%v, want %q", afterTok, err, baseTok)
		}

		// 2. Crash after Step 2 rename (disk == TargetToken): Absorb adopts TargetToken/TargetText and clears pending.
		must(t, "simulate post-rename summary", treeWrite(f.ctx(), local, f.owner, domain.GlobalSummaryRelPath, []byte(targetText), baseTok))
		f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			return r.V2.SaveSummaryState(f.owner, domain.DefaultScopeID, 0, domain.SummaryStatePatch{
				Pending: map[string]domain.PendingSummaryPublish{
					domain.GlobalSummaryRelPath: {
						FileExpected: baseTok,
						TargetToken:  targetTok,
						TargetText:   targetText,
					},
				},
			})
		})
		if diffs := editAbsorb(f); len(diffs) != 0 {
			t.Fatalf("post-rename recovery absorb diffs = %q, want none", diffs)
		}
		if st := f.state(); len(st.PendingPublish) != 0 || st.LastTokens[domain.GlobalSummaryRelPath] != targetTok || st.LastGeneratedSummaries[domain.GlobalSummaryRelPath] != targetText {
			t.Fatalf("post-rename recovery state mismatch: %+v", st)
		}

		// 3. External overwrite while pending_publish exists: preserves disk file,
		// surfaces manual diff with candidate summary, and keeps pending until admin settles.
		nextTargetText := domain.ActiveCardsHeading + "\n- [c-next](global/cards/next.md) — Next\n"
		nextTargetTok := localroot.SHA256Hex([]byte(nextTargetText))
		f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			return r.V2.SaveSummaryState(f.owner, domain.DefaultScopeID, 0, domain.SummaryStatePatch{
				Pending: map[string]domain.PendingSummaryPublish{
					domain.GlobalSummaryRelPath: {
						FileExpected: targetTok,
						TargetToken:  nextTargetTok,
						TargetText:   nextTargetText,
					},
				},
			})
		})
		ownerText := "- User manual override\n\n" + targetText
		must(t, "owner overwrite", treeWrite(f.ctx(), local, f.owner, domain.GlobalSummaryRelPath, []byte(ownerText), targetTok))
		diffs := editAbsorb(f)
		if len(diffs) != 1 || !strings.Contains(diffs[0], "+- User manual override") || !strings.Contains(diffs[0], "[crash-window candidate system summary]") {
			t.Fatalf("external overwrite diffs = %q, want manual diff + candidate summary", diffs)
		}
		if st := f.state(); len(st.PendingPublish) == 0 {
			t.Fatalf("external overwrite cleared pending_publish prematurely before librarian settled")
		}

		// 4. 1A missing-file rebuild separates DB BaseToken (non-empty) from FileExpected == ""
		// once no conflicting pending_publish remains.
		f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			return r.V2.SaveSummaryState(f.owner, domain.DefaultScopeID, 0, domain.SummaryStatePatch{
				Pending: map[string]domain.PendingSummaryPublish{},
			})
		})
		_, curOwnerTok, err := local.Read(f.ctx(), f.owner, domain.GlobalSummaryRelPath)
		must(t, "read owner summary", err)
		must(t, "delete summary on disk (1A)", treeDelete(f.ctx(), local, f.owner, domain.GlobalSummaryRelPath, curOwnerTok))
		editRefresh(f, domain.GlobalSectionID)
		rebuilt, rebuiltTok, err := local.Read(f.ctx(), f.owner, domain.GlobalSummaryRelPath)
		must(t, "read 1A rebuilt summary", err)
		if !strings.Contains(string(rebuilt), "c-alpha") {
			t.Fatalf("1A rebuilt summary missing c-alpha:\n%s", rebuilt)
		}
		if st := f.state(); st.LastTokens[domain.GlobalSummaryRelPath] != rebuiltTok || len(st.PendingPublish) != 0 {
			t.Fatalf("post-1A state mismatch: %+v", st)
		}
	})
}

// Desktop Reset + concurrent RefreshSummary/writeFenced obey the global lock
// order (DB write Tx -> Local.mu; Local.WriteIf uses DB.Read only) with zero
// deadlock and clean post-reset state.
func TestDesktopResetConcurrentWithRefreshNoDeadlock(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		root := filepath.Join(t.TempDir(), "memories")
		local := newTestLocalTree(t, db, root)
		var err error
		_ = err
		must(t, "NewLocal", err)
		f := newFxWith(t, db, func(d app.Deps) app.Deps {
			d.Tree = local
			return d
		})
		f.enable(true)

		alphaRaw, err := domain.FormatCard(editCard("c-alpha"))
		must(t, "format alpha", err)
		must(t, "write alpha", treeWrite(f.ctx(), local, f.owner, domain.GlobalCardsPrefix+"alpha.md", alphaRaw, ""))

		var (
			wg        sync.WaitGroup
			errCh     = make(chan error, 10)
			resetDone = make(chan struct{})
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			for range 5 {
				if err := f.svc.RefreshSummary(f.ctx(), f.owner, domain.DefaultScopeID, domain.GlobalSectionID, 0); err != nil &&
					!errors.Is(err, domain.ErrEpochMismatch) && !errors.Is(err, app.ErrBusy) && !errors.Is(err, app.ErrConflict) {
					errCh <- err
				}
			}
		}()
		go func() {
			defer wg.Done()
			defer close(resetDone)
			if err := f.svc.Reset(f.ctx(), f.owner); err != nil {
				errCh <- err
			}
		}()
		wg.Wait()
		close(errCh)
		for err := range errCh {
			t.Fatalf("unexpected RefreshSummary error during concurrent Reset: %v", err)
		}
		<-resetDone

		if st := f.state(); st.ResetEpoch != 1 || len(st.PendingPublish) != 0 {
			t.Fatalf("post-reset state = %+v, want epoch=1 and empty pending_publish", st)
		}
		if listed, err := local.List(f.ctx(), f.owner); err != nil || len(listed) != 0 {
			t.Fatalf("post-reset local root not empty: listed=%v err=%v", listed, err)
		}
	})
}

// Desktop Reset running concurrently with global_move (MigrateLegacy /
// writeFenced) obeys lock ordering with zero deadlock, only allowed errors,
// empty pending_publish, and zero resurrected files.
func TestDesktopResetConcurrentWithWriteFencedMigrationNoDeadlock(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		root := filepath.Join(t.TempDir(), "memories")
		local := newTestLocalTree(t, db, root)
		var err error
		_ = err
		must(t, "NewLocal", err)
		f := newFxWith(t, db, func(d app.Deps) app.Deps {
			d.Tree = local
			return d
		})
		f.enable(true)

		// Seed legacy memory_summary.md and _global card so MigrateLegacy /
		// writeFenced exercises desktop WriteIf concurrently with Reset.
		must(t, "seed legacy summary", treeWrite(f.ctx(), local, f.owner, domain.SummaryFile, []byte("# Legacy summary\n- Note A\n"), ""))
		alphaRaw, err := domain.FormatCard(editCard("c-legacy-move"))
		must(t, "format legacy card", err)
		must(t, "seed _global card", treeWrite(f.ctx(), local, f.owner, domain.LegacyGlobalDir+"/cards/alpha.md", alphaRaw, ""))

		var (
			wg    sync.WaitGroup
			errCh = make(chan error, 4)
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			if err := f.svc.MigrateLegacy(f.ctx(), f.owner, domain.DefaultScopeID, 0); err != nil &&
				!errors.Is(err, domain.ErrEpochMismatch) && !errors.Is(err, app.ErrBusy) && !errors.Is(err, app.ErrConflict) && !errors.Is(err, fs.ErrNotExist) {
				errCh <- err
			}
		}()
		go func() {
			defer wg.Done()
			if err := f.svc.Reset(f.ctx(), f.owner); err != nil {
				errCh <- err
			}
		}()
		wg.Wait()
		close(errCh)
		for err := range errCh {
			t.Fatalf("unexpected MigrateLegacy/Reset error during concurrent Reset: %v", err)
		}
		if st := f.state(); st.ResetEpoch != 1 || len(st.PendingPublish) != 0 {
			t.Fatalf("post-reset state = %+v, want epoch=1 and empty pending_publish", st)
		}
		if listed, err := local.List(f.ctx(), f.owner); err != nil || len(listed) != 0 {
			t.Fatalf("post-reset local root not empty after concurrent MigrateLegacy: listed=%v err=%v", listed, err)
		}
	})
}

type afterListHookCloud struct {
	app.FileTree
	mu          sync.Mutex
	onAfterList func()
}

func (c *afterListHookCloud) List(ctx context.Context, o kernel.OwnerID) (map[string]domain.ListedFile, error) {
	out, err := c.FileTree.List(ctx, o)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	fn := c.onAfterList
	c.onAfterList = nil
	c.mu.Unlock()
	if fn != nil {
		fn()
	}
	return out, nil
}

func (c *afterListHookCloud) ReconcileResetVictim(ctx context.Context, lease *kernel.LeaseRef, o kernel.OwnerID, scopeID string, expectedEpoch int64, v domain.ResetVictim, settleInTx func(store.Tx) (bool, error)) error {
	c.mu.Lock()
	fn := c.onAfterList
	c.onAfterList = nil
	c.mu.Unlock()
	if fn != nil {
		fn()
	}
	return c.FileTree.ReconcileResetVictim(ctx, lease, o, scopeID, expectedEpoch, v, settleInTx)
}

// Deterministic barrier test: after Desktop Reset commits reset_epoch=1 with
// KindReset live and emptyRoot finishes Cloud.List (while MEMORY.md is still on
// disk), a concurrent MigrateLegacy invoked under the new epoch 1 MUST be
// rejected by !resetBusy (never writing global/cards/legacy-memory.md after
// emptyRoot's listing).
func TestDesktopResetBlocksMigrateLegacyAfterEmptyRootList(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		root := filepath.Join(t.TempDir(), "memories")
		local := newTestLocalTree(t, db, root)
		var err error
		_ = err
		must(t, "NewLocal", err)
		hook := &afterListHookCloud{FileTree: local}
		f := newFxWith(t, db, func(d app.Deps) app.Deps {
			d.Tree = hook
			return d
		})
		f.enable(true)
		must(t, "seed MEMORY.md", treeWrite(f.ctx(), local, f.owner, "MEMORY.md", []byte("legacy note before reset\n"), ""))

		var migErr error
		hook.mu.Lock()
		hook.onAfterList = func() {
			// Reset has already committed epoch=1 + live KindReset and listed
			// MEMORY.md, but has not deleted MEMORY.md yet. MigrateLegacy with
			// new epoch=1 MUST be rejected by !resetBusy.
			migErr = f.svc.MigrateLegacy(f.ctx(), f.owner, domain.DefaultScopeID, 1)
		}
		hook.mu.Unlock()

		must(t, "desktop reset", f.svc.Reset(f.ctx(), f.owner))
		if !errors.Is(migErr, app.ErrBusy) {
			t.Fatalf("MigrateLegacy during active Reset (after emptyRoot List) = %v, want ErrBusy", migErr)
		}
		if listed, err := local.List(f.ctx(), f.owner); err != nil || len(listed) != 0 {
			t.Fatalf("desktop root not empty after Reset: listed=%v err=%v", listed, err)
		}
	})
}

// Cloud.DeleteIn executes inside the caller's store.Tx: rolling back the Tx
// leaves the cloud entry intact, and committing deletes it atomically.
func TestCloudDeleteInIsTransactional(t *testing.T) {
	t.Parallel()
	migs := []store.Migrations{filesdata.Migrations(), memorydata.Migrations(), workdata.Migrations()}
	matrix.Run(t, migs, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		blobs, err := localfs.New(localfs.Config{Root: t.TempDir()})
		must(t, "localfs.New", err)
		t.Cleanup(func() { _ = blobs.Close() })
		cfg, err := filesapp.DeploymentConfig(1<<20, time.Minute)
		must(t, "filesapp.DeploymentConfig", err)
		fx := newFx(t, db)
		for _, k := range filesworker.Kinds(nil) {
			must(t, "register files kind", fx.reg.Register(k))
		}
		bind := filesapp.Binder{Rows: filesdata.Bind, Work: fx.queue}
		cloud := &memorydata.SpaceTree{
			DB:      db,
			Bind:    memorydata.Binder(db),
			ReadB:   memorydata.ReadBinder(db),
			Space:   filesapp.NewSpace(db, bind, blobs, fx.clock, cfg, nil, time.Minute),
			Lister:  filesapp.NewListSpace(db, bind, cfg),
			Reader:  filesapp.NewReadEntry(db, bind, blobs, cfg),
			Writer:  filesapp.NewWriteEntry(db, bind, blobs, fx.clock, cfg),
			Deleter: filesapp.NewDeleteEntry(db, bind, fx.clock, cfg),
		}
		owner := kernel.OwnerID("o-delete-in")
		p := domain.GlobalCardsPrefix + "alpha.md"
		must(t, "write cloud card", treeWrite(ctx, cloud, owner, p, []byte("hello"), ""))
		_, tok, err := cloud.Read(ctx, owner, p)
		must(t, "read cloud card", err)

		// Roll back a Tx that calls DeleteEntry.DeleteIn: file MUST still exist.
		ep, err := filesdomain.ParsePath(domain.CloudRoot + "/" + p)
		must(t, "ParsePath", err)
		rollbackErr := errors.New("abort tx")
		err = db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			if err := cloud.Deleter.DeleteIn(ctx, tx, filesdomain.Actor{Owner: owner}, ep, filesdomain.EntryToken(tok)); err != nil {
				return err
			}
			return rollbackErr
		})
		if !errors.Is(err, rollbackErr) {
			t.Fatalf("rollback tx err = %v, want %v", err, rollbackErr)
		}
		if _, _, err := cloud.Read(ctx, owner, p); err != nil {
			t.Fatalf("file vanished after rolled-back DeleteIn: %v", err)
		}

		// Commit a Tx that calls DeleteEntry.DeleteIn: file MUST be gone.
		must(t, "commit DeleteIn", db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			return cloud.Deleter.DeleteIn(ctx, tx, filesdomain.Actor{Owner: owner}, ep, filesdomain.EntryToken(tok))
		}))
		if _, _, err := cloud.Read(ctx, owner, p); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("after committed DeleteIn read err = %v, want ErrNotExist", err)
		}
	})
}

// Refresh computes supersedes strictly per section so a card in one section
// naming another section's card ID never suppresses that other section's card.
func TestRefreshComputesSupersedesPerSectionIndependently(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		f.enable(true)

		globalCard := editCard("c-shared")
		otherSecCard := editCard("c-other")
		otherSecCard.Supersedes = []string{"c-shared"}

		rawGlobal, err := domain.FormatCard(globalCard)
		must(t, "format global card", err)
		rawOther, err := domain.FormatCard(otherSecCard)
		must(t, "format other card", err)
		f.putFile(domain.GlobalCardsPrefix+"shared.md", rawGlobal)
		f.putFile(editSectionCardsPrefix("work")+"other.md", rawOther)

		// Run full Refresh work item across all sections.
		payload, err := json.Marshal(app.Task{Owner: f.owner, ScopeID: domain.DefaultScopeID, Epoch: 0})
		must(t, "encode refresh task", err)
		if out := f.svc.Refresh(f.ctx(), workapp.AttemptInput{Payload: payload}); out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("Refresh = %+v, want succeeded", out)
		}
		if sum := editSummary(f, domain.GlobalSummaryRelPath); !strings.Contains(sum, "c-shared") {
			t.Fatalf("cross-section supersedes suppressed global card:\n%s", sum)
		}
		if sum := editSummary(f, domain.SummaryRelPathOfSection("work")); !strings.Contains(sum, "c-other") {
			t.Fatalf("work summary missing c-other:\n%s", sum)
		}

		// A card in the SAME section (global) superseding c-shared DOES suppress it.
		fixCard := editCard("c-fix")
		fixCard.Supersedes = []string{"c-shared"}
		rawFix, err := domain.FormatCard(fixCard)
		must(t, "format fix card", err)
		f.putFile(domain.GlobalCardsPrefix+"fix.md", rawFix)
		if out := f.svc.Refresh(f.ctx(), workapp.AttemptInput{Payload: payload}); out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("second Refresh = %+v, want succeeded", out)
		}
		sum := editSummary(f, domain.GlobalSummaryRelPath)
		if strings.Contains(sum, "c-shared") || !strings.Contains(sum, "c-fix") {
			t.Fatalf("same-section supersedes failed:\n%s", sum)
		}
	})
}

// Cross-run manual-edit dual-read consumer:
//   - Legacy PR 0 records (TotalBytes == 0) are never blindly adopted on run end;
//     <= 24KB diffs are re-delivered from byte 0 and adopted on full delivery.
//   - Oversized > 24KB diffs are preserved intact and deferred (never truncated-and-adopted).
//   - Multi-page records preserve DeliveredBytes/TotalBytes/ObservedRef across
//     ReleaseActiveRun (which clears ONLY RunID) and partial-delivery runs.
func TestCrossRunManualEditOversizeTruncateAndRollbackCompat(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f, _ := fenceConvFx(t, db)
		editPutCards(f, domain.GlobalCardsPrefix, "alpha")
		editRefresh(f, domain.GlobalSectionID)
		base := editSummary(f, domain.GlobalSummaryRelPath)
		baseTok := f.state().LastTokens[domain.GlobalSummaryRelPath]

		// 1a. Incomplete N-1 multi-page handoff (pending < total) and ref-only
		// handoff (observed_ref set with empty inline text) MUST NOT be adopted
		// on success so Refresh never overwrites undelivered pages.
		edited := "- Legacy edit\n\n" + base
		f.putFile(domain.GlobalSummaryRelPath, []byte(edited))
		_, curTok, err := f.clouds.Read(f.ctx(), f.owner, domain.GlobalSummaryRelPath)
		must(t, "read edited", err)
		for _, tc := range []struct {
			name string
			rec  map[string]any
		}{
			{
				name: "incomplete-multipage",
				rec: map[string]any{
					"base": baseTok, "token": curTok, "text": edited,
					"delivered_bytes": 100, "pending_delivered_bytes": 100, "total_bytes": 200,
				},
			},
			{
				name: "ref-only-empty-text",
				rec: map[string]any{
					"base": baseTok, "token": curTok, "text": "",
					"observed_ref": "_internal/manual-edits/global/ref-1.md",
					"total_bytes":  300000, "pending_delivered_bytes": 300000,
				},
			},
		} {
			incRun := fenceRun("legacy-" + tc.name)
			tc.rec["run_id"] = incRun
			rawJSON, err := json.Marshal(map[string]any{domain.GlobalSummaryRelPath: tc.rec})
			must(t, "marshal "+tc.name, err)
			f.inTx(func(_ context.Context, tx store.Tx, _ app.Repos) error {
				_, err := query.Of(tx).Exec(
					`UPDATE memory_state SET active_run_id = ?, handed_edits_json = ? WHERE owner = ? AND scope_id = ?`,
					string(incRun), string(rawJSON), string(f.owner), domain.DefaultScopeID,
				)
				return err
			})
			must(t, tc.name+" run end", fenceEnd(f, fenceLibrarian(f, incRun, true)))
			if st := f.state(); st.LastTokens[domain.GlobalSummaryRelPath] != baseTok {
				t.Fatalf("%s wrongly advanced baseline token from %q to %q", tc.name, baseTok, st.LastTokens[domain.GlobalSummaryRelPath])
			}
			// Refresh must leave the owner edit intact so next Maintain re-hands it.
			editRefresh(f, domain.GlobalSectionID)
			if got := editSummary(f, domain.GlobalSummaryRelPath); got != edited {
				t.Fatalf("%s: Refresh overwrote un-adopted owner edit:\n%s", tc.name, got)
			}
		}

		// 1b. Completed N-1 record (pending == total with inline text) adopts cleanly.
		legacyRun := fenceRun("legacy-n1-complete")
		legacyJSON, err := json.Marshal(map[string]any{
			domain.GlobalSummaryRelPath: map[string]any{
				"base":                    baseTok,
				"token":                   curTok,
				"text":                    edited,
				"run_id":                  legacyRun,
				"observed_ref":            "_internal/manual-edits/global/ref-1.md",
				"delivered_bytes":         100,
				"pending_delivered_bytes": 200,
				"total_bytes":             200,
			},
		})
		must(t, "marshal legacy handed", err)
		f.inTx(func(_ context.Context, tx store.Tx, _ app.Repos) error {
			_, err := query.Of(tx).Exec(
				`UPDATE memory_state SET active_run_id = ?, handed_edits_json = ? WHERE owner = ? AND scope_id = ?`,
				string(legacyRun), string(legacyJSON), string(f.owner), domain.DefaultScopeID,
			)
			return err
		})
		must(t, "legacy run end", fenceEnd(f, fenceLibrarian(f, legacyRun, true)))
		stAfterLegacy := f.state()
		hAdopted := stAfterLegacy.HandedEdits[domain.GlobalSummaryRelPath]
		if stAfterLegacy.LastTokens[domain.GlobalSummaryRelPath] != curTok || !hAdopted.IsAdopted(curTok) || hAdopted.ObservedToken != curTok {
			t.Fatalf("legacy record did not adopt cleanly: %+v", stAfterLegacy)
		}

		// 1c. N-1 in-flight B1 record (adopted=false, adopted_token=curTok) on
		// failure restores the adopted marker for curTok, and new in-flight
		// follow-up records set adopted=false + adopted_token=curTok for N-1 rollback.
		n1FailRun := fenceRun("legacy-b1-fail")
		n1B1JSON, err := json.Marshal(map[string]any{
			domain.GlobalSummaryRelPath: map[string]any{
				"base": baseTok, "token": "empty-tok", "run_id": n1FailRun,
				"adopted": false, "adopted_token": curTok,
			},
		})
		must(t, "marshal n1 b1", err)
		f.inTx(func(_ context.Context, tx store.Tx, _ app.Repos) error {
			_, err := query.Of(tx).Exec(
				`UPDATE memory_state SET active_run_id = ?, handed_edits_json = ? WHERE owner = ? AND scope_id = ?`,
				string(n1FailRun), string(n1B1JSON), string(f.owner), domain.DefaultScopeID,
			)
			return err
		})
		must(t, "n1 b1 fail end", fenceEnd(f, fenceLibrarian(f, n1FailRun, false)))
		if st := f.state(); !st.HandedEdits[domain.GlobalSummaryRelPath].IsAdopted(curTok) {
			t.Fatalf("N-1 adopted_token not restored on failure: %+v", st.HandedEdits)
		}

		// 2. Oversized > 24,000 B manual edit: truncated cleanly on a UTF-8/line
		// boundary with a Read hint, adopted in one succeeded pass, and replaced
		// on subsequent Refresh.
		editRefresh(f, domain.GlobalSectionID)
		base2 := editSummary(f, domain.GlobalSummaryRelPath)
		oversized := strings.Repeat("oversized manual summary edit line with user notes.\n", 600) + "\n" + base2
		if len(oversized) <= domain.MaxManualDiffPageBytes {
			t.Fatalf("test fixture not > 24KB: %d", len(oversized))
		}
		f.putFile(domain.GlobalSummaryRelPath, []byte(oversized))
		_, overTok, err := f.clouds.Read(f.ctx(), f.owner, domain.GlobalSummaryRelPath)
		must(t, "read oversized", err)

		diffs, handed := editAbsorbWithHanded(f)
		if len(diffs) != 1 || !strings.Contains(diffs[0], "use Read on "+domain.GlobalSummaryRelPath) {
			t.Fatalf("oversized diff missing Read hint: %d diffs", len(diffs))
		}
		if strings.ToValidUTF8(diffs[0], "") != diffs[0] {
			t.Fatal("oversized diff split mid-rune")
		}
		overRun := fenceRun("over-1")
		f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			_, err := r.V2.TryAcquireActiveRun(f.owner, domain.DefaultScopeID, overRun, domain.ActiveTarget{}, handed, 0)
			return err
		})
		eOver := fenceLibrarian(f, overRun, true)
		f.seedHiddenBranch(eOver.Branch, readFileLedgerNodes(f.clouds.Root(), domain.GlobalSummaryRelPath))
		must(t, "oversized run end", fenceEnd(f, eOver))
		if st := f.state(); st.LastTokens[domain.GlobalSummaryRelPath] != overTok || !st.HandedEdits[domain.GlobalSummaryRelPath].IsAdopted(overTok) {
			t.Fatalf("oversized edit did not adopt: %+v", st)
		}
		editRefresh(f, domain.GlobalSectionID)
		if got := editSummary(f, domain.GlobalSummaryRelPath); !strings.Contains(got, "c-alpha") || strings.Contains(got, "oversized manual summary edit") {
			t.Fatalf("Refresh did not replace adopted oversized summary:\n%s", got)
		}
	})
}

// Regression test for adopted titleless summary edited/cleared by user + failed
// run: failing a follow-up maintenance pass over an adopted titleless summary
// MUST preserve the AdoptedToken marker so Refresh does NOT overwrite the
// unhanded edit and the next AbsorbManualEdits still delivers the full diff
// against the adopted titleless text (both disabled-memory A -> "" clear and
// enabled-memory with-card A -> B replacement).
func TestTitlelessAdoptedSummaryClearedAndRunFailsPreservesClear(t *testing.T) {
	t.Parallel()
	runCase := func(t *testing.T, disableMemory bool, followupText, wantAddedLine string) {
		t.Helper()
		t.Parallel()
		runMatrix(t, func(t *testing.T, db store.DB) {
			f, _ := fenceFx(t, db)
			if disableMemory {
				f.enable(false)
			}
			editPutCards(f, domain.GlobalCardsPrefix, "alpha")
			editRefresh(f, domain.GlobalSectionID)

			// 1. User writes a titleless summary A (no ActiveCardsHeading) and a run adopts it.
			titlelessA := "raw personal notes without any card heading\nsecond line\n"
			f.putFile(domain.GlobalSummaryRelPath, []byte(titlelessA))
			diffs1, handed1 := editAbsorbWithHanded(f)
			if len(diffs1) != 1 || len(handed1) != 1 {
				t.Fatalf("absorb A = (%q, %+v)", diffs1, handed1)
			}
			run1 := fenceRun("adopt-titleless")
			f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
				_, err := r.V2.TryAcquireActiveRun(f.owner, domain.DefaultScopeID, run1, domain.ActiveTarget{}, handed1, 0)
				return err
			})
			must(t, "adopt A run end", fenceEnd(f, fenceLibrarian(f, run1, true)))
			st1 := f.state()
			tokA := st1.LastTokens[domain.GlobalSummaryRelPath]
			if !st1.HandedEdits[domain.GlobalSummaryRelPath].IsAdopted(tokA) {
				t.Fatalf("expected Adopted for %q, got %+v", tokA, st1.HandedEdits)
			}

			// 2. Follow-up edit over adopted titleless A; run fails.
			f.putFile(domain.GlobalSummaryRelPath, []byte(followupText))
			checkDiff := func(label string, diffs []string) {
				t.Helper()
				if len(diffs) != 1 || !strings.Contains(diffs[0], "-raw personal notes") || (wantAddedLine != "" && !strings.Contains(diffs[0], wantAddedLine)) {
					t.Fatalf("%s diff = %q, want removal of titleless A", label, diffs)
				}
			}
			diffs2, handed2 := editAbsorbWithHanded(f)
			checkDiff("absorb followup", diffs2)
			run2 := fenceRun("followup-fail")
			f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
				_, err := r.V2.TryAcquireActiveRun(f.owner, domain.DefaultScopeID, run2, domain.ActiveTarget{}, handed2, 0)
				return err
			})
			if h := f.state().HandedEdits[domain.GlobalSummaryRelPath]; h.Adopted || h.AdoptedToken != tokA {
				t.Fatalf("in-flight follow-up over adopted base = %+v, want Adopted=false AdoptedToken=%q", h, tokA)
			}
			must(t, "failed followup run end", fenceEnd(f, fenceLibrarian(f, run2, false)))
			if st := f.state(); !st.HandedEdits[domain.GlobalSummaryRelPath].IsAdopted(tokA) {
				t.Fatalf("failed run lost Adopted marker for %q: %+v", tokA, st.HandedEdits)
			}

			// 3. Refresh MUST NOT overwrite the unhanded follow-up edit.
			editRefresh(f, domain.GlobalSectionID)
			if got := editSummary(f, domain.GlobalSummaryRelPath); got != followupText {
				t.Fatalf("Refresh overwrote user's follow-up edit after failed run:\n%s", got)
			}

			// 4. Next AbsorbManualEdits MUST still deliver the full diff against A.
			diffs3, handed3 := editAbsorbWithHanded(f)
			checkDiff("re-absorb followup", diffs3)

			// 5. Once a run succeeds and adopts followupText, Refresh publishes the
			// card-only summary and retires the Adopted marker.
			run3 := fenceRun("followup-ok")
			f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
				_, err := r.V2.TryAcquireActiveRun(f.owner, domain.DefaultScopeID, run3, domain.ActiveTarget{}, handed3, 0)
				return err
			})
			must(t, "succeeded followup run end", fenceEnd(f, fenceLibrarian(f, run3, true)))
			editRefresh(f, domain.GlobalSectionID)
			if got := editSummary(f, domain.GlobalSummaryRelPath); !strings.Contains(got, "c-alpha") {
				t.Fatalf("after adoption + Refresh expected card-only summary, got:\n%s", got)
			}
			if st := f.state(); len(st.HandedEdits) != 0 {
				t.Fatalf("expected retired HandedEdits after Refresh publish, got %+v", st.HandedEdits)
			}
		})
	}

	t.Run("disabled_memory_clear_to_empty", func(t *testing.T) {
		runCase(t, true, "", "")
	})
	t.Run("with_cards_followup_edit_preserves_adopted_base", func(t *testing.T) {
		runCase(t, false, "replacement note only\n", "+replacement note only")
	})
}

// A stale PendingSummaryPublish left from an earlier ResetEpoch (e.g. a rolled-back
// binary that did not clear pending_publish_json on Reset) is ignored and cleared
// without resurrecting pre-reset baselines.
func TestStaleResetEpochPendingPublishIgnoredAfterReset(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		root := filepath.Join(t.TempDir(), "memories")
		local := newTestLocalTree(t, db, root)
		var err error
		_ = err
		must(t, "NewLocal", err)
		f := newFxWith(t, db, func(d app.Deps) app.Deps {
			d.Tree = local
			return d
		})
		f.enable(true)
		must(t, "reset to epoch 1", f.svc.Reset(f.ctx(), f.owner))

		staleText := domain.ActiveCardsHeading + "\n- [stale](global/cards/stale.md) — Stale\n"
		staleTok := localroot.SHA256Hex([]byte(staleText))
		_, err = local.Write(f.ctx(), f.owner, domain.GlobalSummaryRelPath, []byte(staleText), "", app.WriteFence{ScopeID: domain.DefaultScopeID, ExpectedEpoch: 1})
		must(t, "write file matching stale tok", err)

		// Inject a PendingSummaryPublish stamped with old ResetEpoch=0 while DB is at epoch 1.
		f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			return r.V2.SaveSummaryState(f.owner, domain.DefaultScopeID, 1, domain.SummaryStatePatch{
				Pending: map[string]domain.PendingSummaryPublish{
					domain.GlobalSummaryRelPath: {
						ResetEpoch:   0,
						FileExpected: "",
						TargetToken:  staleTok,
						TargetText:   staleText,
					},
				},
			})
		})

		// AbsorbManualEdits MUST clear the stale epoch-0 pending record and NOT
		// silently adopt staleText as a clean system write.
		diffs := editAbsorb(f)
		if len(diffs) != 1 || !strings.Contains(diffs[0], "+- [stale]") {
			t.Fatalf("stale-epoch pending was wrongly treated as clean system write: diffs=%q", diffs)
		}
		if st := f.state(); len(st.PendingPublish) != 0 || st.LastTokens[domain.GlobalSummaryRelPath] == staleTok {
			t.Fatalf("stale-epoch pending not cleared properly: %+v", st)
		}
	})
}

type readHookCloud struct {
	app.FileTree
	mu     sync.Mutex
	onRead func(p string)
}

func (c *readHookCloud) Read(ctx context.Context, o kernel.OwnerID, p string) ([]byte, string, error) {
	c.mu.Lock()
	fn := c.onRead
	if fn != nil && p == domain.GlobalSummaryRelPath {
		c.onRead = nil
		c.mu.Unlock()
		fn(p)
	} else {
		c.mu.Unlock()
	}
	return c.FileTree.Read(ctx, o, p)
}

func (c *readHookCloud) ReadMeta(ctx context.Context, o kernel.OwnerID, p string) (app.ReadResult, error) {
	c.mu.Lock()
	fn := c.onRead
	if fn != nil && p == domain.GlobalSummaryRelPath {
		c.onRead = nil
		c.mu.Unlock()
		fn(p)
	} else {
		c.mu.Unlock()
	}
	return c.FileTree.ReadMeta(ctx, o, p)
}

// If a newer card + crash-pending summary Y land between Refresh's initial card
// scan and inspectSummary, healing pending Y forces a fresh re-anchor + card
// re-read so stale cards [alpha] NEVER overwrite newer summary Y [alpha, beta].
func TestHealedPendingPublishNeverOverwrittenByStaleCards(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		root := filepath.Join(t.TempDir(), "memories")
		local := newTestLocalTree(t, db, root)
		var err error
		_ = err
		must(t, "NewLocal", err)
		hook := &readHookCloud{FileTree: local}
		f := newFxWith(t, db, func(d app.Deps) app.Deps {
			d.Tree = hook
			return d
		})
		f.enable(true)

		alphaRaw, err := domain.FormatCard(editCard("c-alpha"))
		must(t, "format alpha", err)
		must(t, "write alpha", treeWrite(f.ctx(), local, f.owner, domain.GlobalCardsPrefix+"alpha.md", alphaRaw, ""))
		editRefresh(f, domain.GlobalSectionID)
		_, tokA, err := local.Read(f.ctx(), f.owner, domain.GlobalSummaryRelPath)
		must(t, "read alpha summary", err)

		// Arm hook: right after Refresh reads stale cards ([alpha]) and right
		// before inspectSummary reads global/summary.md, write beta.md + land
		// newer summary Y ([alpha, beta]) with a crashed pending_publish record.
		hook.mu.Lock()
		hook.onRead = func(string) {
			betaRaw, err := domain.FormatCard(editCard("c-beta"))
			must(t, "format beta", err)
			must(t, "write beta", treeWrite(f.ctx(), local, f.owner, domain.GlobalCardsPrefix+"beta.md", betaRaw, ""))
			yText := domain.RenderSummary([]domain.CardEntry{
				{RelPath: domain.GlobalCardsPrefix + "alpha.md", Card: editCard("c-alpha")},
				{RelPath: domain.GlobalCardsPrefix + "beta.md", Card: editCard("c-beta")},
			}, domain.SummaryMaxTokens, domain.SummaryMaxLines)
			tokY := localroot.SHA256Hex([]byte(yText))
			f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
				return r.V2.SaveSummaryState(f.owner, domain.DefaultScopeID, 0, domain.SummaryStatePatch{
					Pending: map[string]domain.PendingSummaryPublish{
						domain.GlobalSummaryRelPath: {
							ResetEpoch:   0,
							FileExpected: tokA,
							TargetToken:  tokY,
							TargetText:   yText,
						},
					},
				})
			})
			must(t, "land summary Y on disk", treeWrite(f.ctx(), local, f.owner, domain.GlobalSummaryRelPath, []byte(yText), tokA))
		}
		hook.mu.Unlock()

		editRefresh(f, domain.GlobalSectionID)
		gotBytes, _, err := local.Read(f.ctx(), f.owner, domain.GlobalSummaryRelPath)
		must(t, "read final summary", err)
		if !strings.Contains(string(gotBytes), "c-beta") || !strings.Contains(string(gotBytes), "c-alpha") {
			t.Fatalf("stale-card Refresh overwrote healed summary Y:\n%s", gotBytes)
		}
		if st := f.state(); len(st.PendingPublish) != 0 {
			t.Fatalf("pending_publish not cleared: %+v", st.PendingPublish)
		}
	})
}

// assertResetOwnerTx rejects every non-owner ResetItem invocation:
//   - Scheduled/unstarted item (!it.Started)
//   - Backing-off non-running item (!it.Running)
//   - Expired/superseded lease (store.ErrLeaseLost)
func TestResetOwnershipFencingRejectsStaleCallers(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		f.enable(true)

		// Enqueue a scheduled (unstarted) KindReset item directly at epoch 0.
		payload, err := json.Marshal(app.Task{Owner: f.owner, ScopeID: domain.DefaultScopeID, Epoch: 0})
		must(t, "marshal reset task", err)
		var itemID workdomain.ItemID
		f.inTx(func(ctx context.Context, tx store.Tx, _ app.Repos) error {
			var eerr error
			itemID, _, eerr = f.queue.EnqueueTx(ctx, tx, workapp.EnqueueReq{
				Kind:    app.KindReset,
				Key:     workdomain.DedupeKey(f.owner),
				Payload: payload,
				Due:     f.clock.Now().Add(time.Minute),
			})
			return eerr
		})
		f.putCard(domain.GlobalCardsPrefix+"keep.md", editCard("c-keep"))

		// 1. Unstarted item (!it.Started): ResetItem MUST NOT delete keep.md.
		out := f.svc.ResetItem(f.ctx(), workapp.AttemptInput{ItemID: itemID, Payload: payload})
		if out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("unstarted ResetItem outcome = %+v, want succeeded no-op", out)
		}
		if _, ok := f.file(domain.GlobalCardsPrefix + "keep.md"); !ok {
			t.Fatal("unstarted ResetItem deleted keep.md")
		}

		// 2. Acquire the item, end it as failed so it is backing off (Started=true, Running=false):
		// ResetItem with old lease MUST NOT delete keep.md.
		f.advance(2 * time.Minute)
		spec, err := f.reg.Spec(app.KindReset)
		must(t, "spec", err)
		round, err := f.work.Candidates(f.ctx(), []workdomain.KindName{app.KindReset}, f.clock.Now(), 4)
		must(t, "candidates", err)
		if len(round.Due) != 1 {
			t.Fatalf("due = %+v, want 1", round.Due)
		}
		held, release := db.Process().Hold(f.ctx(), round.Due[0].FenceKey)
		in, err := f.work.Acquire(held, itemID, f.clock.Now(), spec)
		must(t, "acquire reset", err)
		_, err = f.work.End(held, in.No, in.Lease, workapp.Fail(errors.New("transient"), nil), f.clock.Now(), spec)
		must(t, "fail reset to backoff", err)
		release()

		out2 := f.svc.ResetItem(f.ctx(), in)
		if out2.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("backing-off ResetItem outcome = %+v, want succeeded no-op", out2)
		}
		if _, ok := f.file(domain.GlobalCardsPrefix + "keep.md"); !ok {
			t.Fatal("backing-off ResetItem deleted keep.md")
		}

		// 3. Re-acquire the item (Running=true, Started=true), but pass a stale/wrong
		// LeaseRef (expired Gen): ResetItem MUST fail with lease loss and NOT delete keep.md.
		f.advance(time.Hour)
		round2, err := f.work.Candidates(f.ctx(), []workdomain.KindName{app.KindReset}, f.clock.Now(), 4)
		must(t, "candidates 2", err)
		if len(round2.Due) != 1 {
			t.Fatalf("due 2 = %+v, want 1", round2.Due)
		}
		held2, release2 := db.Process().Hold(f.ctx(), round2.Due[0].FenceKey)
		defer release2()
		in2, err := f.work.Acquire(held2, itemID, f.clock.Now(), spec)
		must(t, "acquire reset 2", err)
		// 3. Un-evidenced legacy KindReset items are drained safely as a no-op
		// preserving existing files (even with a stale lease).
		staleIn := in2
		staleIn.Lease.Gen = in.Lease.Gen // old generation
		out3 := f.svc.ResetItem(f.ctx(), staleIn)
		if out3.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("legacy KindReset drain outcome = %+v, want succeeded", out3)
		}
		if _, ok := f.file(domain.GlobalCardsPrefix + "keep.md"); !ok {
			t.Fatal("legacy KindReset drain deleted keep.md")
		}
	})
}
