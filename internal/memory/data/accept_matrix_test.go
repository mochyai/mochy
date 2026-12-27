package data_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/blob/blobtest"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdata "github.com/mochyai/mochy/internal/files/data"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	filesworker "github.com/mochyai/mochy/internal/files/worker"
	"github.com/mochyai/mochy/internal/memory/app"
	memorydata "github.com/mochyai/mochy/internal/memory/data"
	"github.com/mochyai/mochy/internal/memory/domain"
	memoryworker "github.com/mochyai/mochy/internal/memory/worker"
	"github.com/mochyai/mochy/internal/msg/wire"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdata "github.com/mochyai/mochy/internal/work/data"
)

// TestSpaceTreeSummaryRejectsCopiedSiblingSameObjectID verifies §4.2 item 2:
// when summary.md is deleted and a copy sharing the same ObjectID is copied
// back to the original path (new FileID_B != FileID_A), stale PublishSummary
// and RemoveSectionSummary both fail with ErrConflict instead of clobbering
// or deleting the new file.
func TestSpaceTreeSummaryRejectsCopiedSiblingSameObjectID(t *testing.T) {
	t.Parallel()
	runCloudMatrix(t, func(t *testing.T, f *cloudFx) {
		ctx := f.ctx()
		sumPath := domain.CloudRoot + "/" + domain.GlobalSummaryRelPath
		sibPath := domain.CloudRoot + "/tmp/sibling_summary.md"
		sp, err := filesdomain.ParsePath(sumPath)
		must(t, "parse sum", err)
		sib, err := filesdomain.ParsePath(sibPath)
		must(t, "parse sib", err)

		evA, err := f.space.Put(ctx, f.owner, sp, []byte("v1\n"), "text/markdown", nil)
		must(t, "put summary", err)
		_, err = f.space.CopyEntry(ctx, f.owner, sp, sib, nil)
		must(t, "copy sibling", err)

		must(t, "delete original", f.space.Delete(ctx, f.owner, sp, nil))
		evB, err := f.space.CopyEntry(ctx, f.owner, sib, sp, nil)
		must(t, "copy back", err)
		if evB.FileID == evA.FileID {
			t.Fatalf("expected distinct FileID after delete+copy-back, got %s", evB.FileID)
		}

		_, err = f.tree.PublishSummary(ctx, app.SummaryPublishReq{
			Owner: f.owner, ScopeID: domain.DefaultScopeID, RelPath: domain.GlobalSummaryRelPath,
			ExpectedEpoch: 0, ObservedBase: "", FileExpected: string(evA.Token),
			ExpectedNodeID: string(evA.FileID), NewText: "stale overwrite\n",
		})
		if !errors.Is(err, app.ErrConflict) {
			t.Fatalf("stale PublishSummary err = %v, want ErrConflict", err)
		}
		err = f.tree.RemoveSectionSummary(ctx, app.SummaryRemoveReq{
			Owner: f.owner, ScopeID: domain.DefaultScopeID, RelPath: domain.GlobalSummaryRelPath,
			ExpectedEpoch: 0, ObservedBase: "", FileExists: true,
			ExpectedFile: string(evA.Token), ExpectedNodeID: string(evA.FileID),
		})
		if !errors.Is(err, app.ErrConflict) {
			t.Fatalf("stale RemoveSectionSummary err = %v, want ErrConflict", err)
		}
		if data, _, rerr := f.tree.Read(ctx, f.owner, domain.GlobalSummaryRelPath); rerr != nil || string(data) != "v1\n" {
			t.Fatalf("copied-back summary corrupted: data=%q err=%v", data, rerr)
		}
	})
}

// TestEpochAnchorFastResetAndLegacyZeroEpoch verifies §4.2 item 3:
//   - reset_epoch == 0 legacy epochs without anchor rows never trigger StaleFoldedEpoch.
//   - After Reset (reset_epoch > 0), an un-anchored or old-epoch folded Epoch
//     triggers StaleFoldedEpoch = true, and AnchorEpochTx returns false when a
//     Reset committed before CutTx.
func TestEpochAnchorFastResetAndLegacyZeroEpoch(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		f.enable(true)

		ref := wire.NodeRef{Branch: "b-parent", Seq: 1}
		st, err := f.svc.EpochEnabled(f.ctx(), nil, loopapp.EpochScopeReq{
			Owner: f.owner, FoldedEpoch: ref, FoldedHasMemory: true,
		})
		must(t, "EpochEnabled legacy epoch 0", err)
		if st.StaleFoldedEpoch {
			t.Fatalf("reset_epoch==0 unexpectedly flagged StaleFoldedEpoch: %+v", st)
		}

		var anchored bool
		f.inTx(func(ctx context.Context, tx store.Tx, _ app.Repos) error {
			var aerr error
			anchored, aerr = f.svc.AnchorEpochTx(ctx, tx, loopapp.EpochAnchorReq{
				Owner: f.owner, EpochRef: ref, ExpectedResetEpoch: 0,
			})
			return aerr
		})
		if !anchored {
			t.Fatal("expected AnchorEpochTx at epoch 0 to succeed")
		}
		must(t, "Reset", f.svc.Reset(f.ctx(), f.owner))

		stAfter, err := f.svc.EpochEnabled(f.ctx(), nil, loopapp.EpochScopeReq{
			Owner: f.owner, FoldedEpoch: ref, FoldedHasMemory: true,
		})
		must(t, "EpochEnabled after reset", err)
		if !stAfter.StaleFoldedEpoch {
			t.Fatalf("post-reset EpochEnabled StaleFoldedEpoch = false, want true (%+v)", stAfter)
		}
		var staleAnchored bool
		f.inTx(func(ctx context.Context, tx store.Tx, _ app.Repos) error {
			var aerr error
			staleAnchored, aerr = f.svc.AnchorEpochTx(ctx, tx, loopapp.EpochAnchorReq{
				Owner: f.owner, EpochRef: wire.NodeRef{Branch: "b-child", Seq: 2}, ExpectedResetEpoch: 0,
			})
			return aerr
		})
		if staleAnchored {
			t.Fatal("stale AnchorEpochTx returned true after Reset")
		}
	})
}

// TestLocalTreeReadForEpochConcurrentWithBeginResetNoDeadlock verifies §4.2
// item 3: ReadForEpoch holds one RLock while BeginReset queues on Lock, with
// zero recursive-RLock self-deadlock.
func TestLocalTreeReadForEpochConcurrentWithBeginResetNoDeadlock(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		root := filepath.Join(t.TempDir(), "memories")
		local := newTestLocalTree(t, db, root)
		f := newFxWith(t, db, func(d app.Deps) app.Deps {
			d.Tree = local
			return d
		})
		f.enable(true)
		raw, err := domain.FormatCard(editCard("c-lock"))
		must(t, "format card", err)
		must(t, "write card", treeWrite(f.ctx(), local, f.owner, domain.GlobalCardsPrefix+"lock.md", raw, "", 0))

		inRead := make(chan struct{})
		releaseRead := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		var readErr, resetErr error
		go func() {
			defer wg.Done()
			readErr = local.ReadForEpoch(f.ctx(), f.owner, domain.DefaultScopeID, 0, func(ctx context.Context, rd app.EpochReader) error {
				close(inRead)
				<-releaseRead
				listed, lerr := rd.List(ctx, f.owner)
				if lerr != nil || len(listed) != 1 {
					return errors.New("expected 1 card in ReadForEpoch view")
				}
				_, rerr := rd.ReadMeta(ctx, f.owner, domain.GlobalCardsPrefix+"lock.md")
				return rerr
			})
		}()
		go func() {
			defer wg.Done()
			<-inRead
			resetErr = f.svc.Reset(f.ctx(), f.owner)
		}()
		close(releaseRead)
		wg.Wait()
		must(t, "ReadForEpoch", readErr)
		must(t, "Reset", resetErr)
	})
}

// TestResetClearsLegacyStage1Outputs verifies §4.2 item 4.
func TestResetClearsLegacyStage1Outputs(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		f.enable(true)
		must(t, "seed stage1 output", db.InTx(f.ctx(), func(_ context.Context, tx store.Tx) error {
			_, err := query.Of(tx).Exec(
				`INSERT INTO memory_stage1_outputs (owner, thread_id, source_updated_at, raw_memory, rollout_summary, rollout_slug, generated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
				string(f.owner), "t-legacy", 1, "raw", "sum", "slug", 1,
			)
			return err
		}))
		must(t, "Reset", f.svc.Reset(f.ctx(), f.owner))
		var cnt int64
		must(t, "count stage1", db.Read(f.ctx(), func(_ context.Context, sn store.Snapshot) error {
			return query.Of(sn).QueryRow(`SELECT COUNT(*) FROM memory_stage1_outputs WHERE owner = ?`, string(f.owner)).Scan(&cnt)
		}))
		if cnt != 0 {
			t.Fatalf("memory_stage1_outputs count after Reset = %d, want 0", cnt)
		}
	})
}

// TestCrossDirSweepIsolationAndScopeRootSwitch verifies §4.2 items 4 & 5:
//   - Active slot, baselines, HandedEdits, PendingPublish, and paused sweep on /dirA.
//   - Switching same stateDir to /dirB clears /dirA's slot/baselines/handed/pending
//     via memory_scope_roots while preserving /dirA's sweep/victims.
//   - Reset on /dirB succeeds (epoch 2, NOT ErrBusy) and leaves /dirA victims untouched.
//   - Switching back to /dirA runs ResumeActiveSweep using sweep('/dirA').reset_epoch == 1.
func TestCrossDirSweepIsolationAndScopeRootSwitch(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		base := t.TempDir()
		dirA := filepath.Join(base, "dirA")
		dirB := filepath.Join(base, "dirB")
		localA := newTestLocalTree(t, db, dirA)
		localB := newTestLocalTree(t, db, dirB)

		fA := newFxWith(t, db, func(d app.Deps) app.Deps {
			d.Tree = localA
			return d
		})
		fA.enable(true)
		must(t, "bind dirA", fA.svc.EnsureScopeRoot(fA.ctx(), fA.owner))

		rawA, err := domain.FormatCard(editCard("c-a"))
		must(t, "format A", err)
		must(t, "write card A", treeWrite(fA.ctx(), localA, fA.owner, domain.GlobalCardsPrefix+"a.md", rawA, "", 0))
		var victimsA []domain.ResetVictim
		listedA, err := localA.List(fA.ctx(), fA.owner)
		must(t, "list A", err)
		for rel, m := range listedA {
			victimsA = append(victimsA, domain.ResetVictim{
				RootDir: localA.Root().SweepRootDir, RelPath: rel, FileID: m.FileID, Token: m.Token,
			})
		}
		fA.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			ep, err := r.V2.ResetScope(fA.owner, domain.DefaultScopeID)
			if err != nil {
				return err
			}
			if err := r.V2.UpsertResetSweep(fA.owner, domain.DefaultScopeID, localA.Root().SweepRootDir, ep, true); err != nil {
				return err
			}
			if err := r.V2.PutResetVictims(fA.owner, domain.DefaultScopeID, localA.Root().SweepRootDir, ep, victimsA); err != nil {
				return err
			}
			if _, err := r.V2.TryAcquireActiveRun(fA.owner, domain.DefaultScopeID, "run-dirA", domain.ActiveTarget{}, nil, ep); err != nil {
				return err
			}
			return r.V2.SaveSummaryState(fA.owner, domain.DefaultScopeID, ep, domain.SummaryStatePatch{
				Tokens:  map[string]string{domain.GlobalSummaryRelPath: "tokA"},
				Pending: map[string]domain.PendingSummaryPublish{domain.GlobalSummaryRelPath: {ResetEpoch: ep, TargetToken: "tgtA"}},
			})
		})

		// Switch same stateDir to dirB (same owner).
		svcB := app.New(fA.cfg, app.Deps{
			DB: db, Bind: memorydata.Binder(db), BindRead: memorydata.ReadBinder(db),
			Work: fA.queue, Tree: localB, Clock: fA.clock,
		})
		must(t, "bind dirB", svcB.EnsureScopeRoot(fA.ctx(), fA.owner))
		stB := fA.state()
		if stB.ActiveRunID != "" || len(stB.LastTokens) != 0 || len(stB.PendingPublish) != 0 {
			t.Fatalf("dirB did not clear dirA slot/baselines/pending: %+v", stB)
		}
		must(t, "reset dirB", svcB.Reset(fA.ctx(), fA.owner))
		if _, _, err := localA.Read(fA.ctx(), fA.owner, domain.GlobalCardsPrefix+"a.md"); err != nil {
			t.Fatalf("dirB reset touched dirA card: %v", err)
		}

		// Switch back to dirA: ResumeActiveSweep uses sweep(dirA).reset_epoch == 1 even though global epoch == 2.
		svcA2 := app.New(fA.cfg, app.Deps{
			DB: db, Bind: memorydata.Binder(db), BindRead: memorydata.ReadBinder(db),
			Work: fA.queue, Tree: localA, Clock: fA.clock,
		})
		must(t, "rebind dirA", svcA2.EnsureScopeRoot(fA.ctx(), fA.owner))
		resumed, err := svcA2.ResumeActiveSweep(fA.ctx(), fA.owner)
		must(t, "ResumeActiveSweep dirA", err)
		if !resumed {
			t.Fatal("expected ResumeActiveSweep on dirA to resume paused sweep")
		}
		if _, _, err := localA.Read(fA.ctx(), fA.owner, domain.GlobalCardsPrefix+"a.md"); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("dirA card survived ResumeActiveSweep: err=%v", err)
		}
	})
}

// TestSummaryRemoveNodeIDMismatchAndCorruptRecovery verifies §4.2 item 5.
func TestSummaryRemoveNodeIDMismatchAndCorruptRecovery(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		root := filepath.Join(t.TempDir(), "memories")
		local := newTestLocalTree(t, db, root)
		f := newFxWith(t, db, func(d app.Deps) app.Deps {
			d.Tree = local
			return d
		})
		f.enable(true)

		secSum := domain.SectionsPrefix + "work/" + domain.V2SummaryFilename
		must(t, "write sec summary", treeWrite(f.ctx(), local, f.owner, secSum, []byte("same\n"), "", 0))
		resA, err := local.ReadMeta(f.ctx(), f.owner, secSum)
		must(t, "ReadMeta A", err)
		must(t, "delete sec summary", treeDelete(f.ctx(), local, f.owner, secSum, resA.Token, 0))
		holder := domain.GlobalCardsPrefix + "inode-holder.md"
		must(t, "write inode holder", treeWrite(f.ctx(), local, f.owner, holder, []byte("hold\n"), "", 0))
		must(t, "recreate same content", treeWrite(f.ctx(), local, f.owner, secSum, []byte("same\n"), "", 0))
		resB, err := local.ReadMeta(f.ctx(), f.owner, secSum)
		must(t, "ReadMeta B", err)
		if resB.NodeID == resA.NodeID {
			t.Fatalf("recreated file unexpectedly reused NodeID %q", resA.NodeID)
		}

		err = local.RemoveSectionSummary(f.ctx(), app.SummaryRemoveReq{
			Owner: f.owner, ScopeID: domain.DefaultScopeID, RelPath: secSum,
			ExpectedEpoch: 0, ObservedBase: "", FileExists: true,
			ExpectedFile: resA.Token, ExpectedNodeID: resA.NodeID,
		})
		if !errors.Is(err, app.ErrConflict) {
			t.Fatalf("RemoveSectionSummary with mismatched NodeID err = %v, want ErrConflict", err)
		}
		if _, _, rerr := local.Read(f.ctx(), f.owner, secSum); rerr != nil {
			t.Fatalf("recreated file with different NodeID was deleted: %v", rerr)
		}
		_, holdTok, err := local.Read(f.ctx(), f.owner, holder)
		must(t, "read inode holder", err)
		must(t, "delete inode holder", treeDelete(f.ctx(), local, f.owner, holder, holdTok, 0))

		cardRaw, err := domain.FormatCard(editCard("c-work"))
		must(t, "format work card", err)
		must(t, "write work card", treeWrite(f.ctx(), local, f.owner, domain.GlobalCardsPrefix+"w.md", cardRaw, "", 0))
		must(t, "write blank global summary", treeWrite(f.ctx(), local, f.owner, domain.GlobalSummaryRelPath, []byte("   \n"), "", 0))
		pending := domain.PendingSummaryPublish{ResetEpoch: 0, FileExpected: "old", TargetToken: "new", TargetText: "new"}
		meta := domain.SummaryPublishMeta{Owner: f.owner, ScopeID: domain.DefaultScopeID, RelPath: domain.GlobalSummaryRelPath, RootDir: local.Root().SweepRootDir, ResetEpoch: 0, TargetToken: "new"}
		f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			if err := r.V2.SaveSummaryState(f.owner, domain.DefaultScopeID, 0, domain.SummaryStatePatch{
				Pending: map[string]domain.PendingSummaryPublish{domain.GlobalSummaryRelPath: pending},
			}); err != nil {
				return err
			}
			return r.V2.UpsertSummaryPublishMeta(meta)
		})
		outcome, err := local.RecoverPendingSummary(f.ctx(), f.owner, domain.DefaultScopeID, domain.GlobalSummaryRelPath, 0, pending, meta, true)
		must(t, "RecoverPendingSummary blank", err)
		if outcome != app.SummaryRecoveryCleared {
			t.Fatalf("blank summary recovery outcome = %v, want SummaryRecoveryCleared", outcome)
		}

		// Deleted summary with FileExpected != "" also clears pending via Branch 2 (zero replay).
		_, blankTok, err := local.Read(f.ctx(), f.owner, domain.GlobalSummaryRelPath)
		must(t, "read blank summary", err)
		must(t, "delete blank summary", treeDelete(f.ctx(), local, f.owner, domain.GlobalSummaryRelPath, blankTok, 0))
		f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			if err := r.V2.SaveSummaryState(f.owner, domain.DefaultScopeID, 0, domain.SummaryStatePatch{
				Pending: map[string]domain.PendingSummaryPublish{domain.GlobalSummaryRelPath: pending},
			}); err != nil {
				return err
			}
			return r.V2.UpsertSummaryPublishMeta(meta)
		})
		outcome, err = local.RecoverPendingSummary(f.ctx(), f.owner, domain.DefaultScopeID, domain.GlobalSummaryRelPath, 0, pending, meta, true)
		must(t, "RecoverPendingSummary deleted", err)
		if outcome != app.SummaryRecoveryCleared {
			t.Fatalf("deleted summary recovery outcome = %v, want SummaryRecoveryCleared", outcome)
		}
	})
}

// TestGardenStateRollbackResetAndZeroDelete verifies §4.2 item 6.
func TestGardenStateRollbackResetAndZeroDelete(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		now := f.clock.Now().UTC()
		f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			return r.V2.SaveGardenState(f.owner, domain.DefaultScopeID, 0, domain.GardenState{
				LastRunAt: &now, LastDigest: "d1", ActiveRunID: "g1",
			}, now)
		})
		must(t, "delete legacy garden rows", db.InTx(f.ctx(), func(_ context.Context, tx store.Tx) error {
			_, err := query.Of(tx).Exec(`DELETE FROM memory_migrated WHERE owner = ? AND substr(source_key, 1, 11) = 'sys:garden:'`, string(f.owner))
			return err
		}))
		var got domain.GardenState
		f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			var err error
			got, err = r.V2.GetGardenState(f.owner, domain.DefaultScopeID, 0)
			return err
		})
		if got.LastDigest != "" || got.ActiveRunID != "" {
			t.Fatalf("after N-1 zero-state delete, GetGardenState = %+v, want zero", got)
		}

		f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			return r.V2.SaveGardenState(f.owner, domain.DefaultScopeID, 0, domain.GardenState{LastDigest: "d-old"}, now)
		})
		must(t, "simulate N-1 reset epoch bump", db.InTx(f.ctx(), func(_ context.Context, tx store.Tx) error {
			_, err := query.Of(tx).Exec(`UPDATE memory_state SET reset_epoch = 1 WHERE owner = ? AND scope_id = ?`, string(f.owner), domain.DefaultScopeID)
			if err != nil {
				return err
			}
			_, err = query.Of(tx).Exec(`DELETE FROM memory_migrated WHERE owner = ? AND substr(source_key, 1, 11) = 'sys:garden:'`, string(f.owner))
			return err
		}))
		f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			var err error
			got, err = r.V2.GetGardenState(f.owner, domain.DefaultScopeID, 1)
			return err
		})
		if got.LastDigest != "" {
			t.Fatalf("after N-1 reset bump, GetGardenState resurrected %+v", got)
		}
	})
}

type cloudFx struct {
	*fx
	space *filesapp.Space
	tree  *memorydata.SpaceTree
}

func runCloudMatrix(t *testing.T, fn func(t *testing.T, f *cloudFx)) {
	t.Helper()
	matrix.Run(t, []store.Migrations{
		memorydata.Migrations(),
		workdata.Migrations(),
		filesdata.Migrations(),
	}, func(t *testing.T, db store.DB) {
		cfg, err := filesapp.DeploymentConfig(10<<20, 10*time.Minute)
		must(t, "DeploymentConfig", err)
		blobs := blobtest.NewMem(t)
		reg := workapp.NewRegistry()
		reclaim := filesapp.NewReclaimObject(db, filesapp.Binder{Rows: filesdata.Bind}, blobs, logicalclock.New(start), cfg)
		for _, k := range filesworker.Kinds(reclaim) {
			must(t, "register files kind", reg.Register(k))
		}
		work := workdata.New(db, workdata.Options{Kinds: reg.Spec})
		clk := logicalclock.New(start)
		queue := workapp.NewQueue(work, clk)
		fbind := filesapp.Binder{Rows: filesdata.Bind, Work: queue}
		gate := app.NewNamespaceGate(memorydata.Binder(db), memorydata.ReadBinder(db), queue, clk)
		cfg = cfg.WithNamespaceGates(gate)
		sp := filesapp.NewSpace(db, fbind, blobs, clk, cfg, []byte("test-secret-key-0123456789abcdef"), 10*time.Minute)
		tree := &memorydata.SpaceTree{
			DB:      db,
			Bind:    memorydata.Binder(db),
			ReadB:   memorydata.ReadBinder(db),
			Space:   sp,
			Lister:  filesapp.NewListSpace(db, fbind, cfg),
			Reader:  filesapp.NewReadEntry(db, fbind, blobs, cfg),
			Writer:  filesapp.NewWriteEntry(db, fbind, blobs, clk, cfg),
			Deleter: filesapp.NewDeleteEntry(db, fbind, clk, cfg),
		}
		f := newFxWith(t, db, func(d app.Deps) app.Deps {
			d.Tree = tree
			return d
		})
		for _, k := range memoryworker.Kinds(f.svc) {
			must(t, "register memory kind", reg.Register(k))
		}
		f.enable(true)
		fn(t, &cloudFx{fx: f, space: sp, tree: tree})
	})
}
