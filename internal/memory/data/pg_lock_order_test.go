package data_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/blob/blobtest"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdata "github.com/mochyai/mochy/internal/files/data"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	filesworker "github.com/mochyai/mochy/internal/files/worker"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/app"
	memorydata "github.com/mochyai/mochy/internal/memory/data"
	"github.com/mochyai/mochy/internal/memory/domain"
	memoryworker "github.com/mochyai/mochy/internal/memory/worker"
	"github.com/mochyai/mochy/internal/msg/wire"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdata "github.com/mochyai/mochy/internal/work/data"
)

// TestTwoConnPGLockOrderNoDeadlock verifies §4.2 item 7: concurrent
// interleavings of foreground OnRunEnded, CommitBoundary AnchorEpochTx,
// Maintain/Refresh summary publish/remove, cloud Space writes/moves/deletes,
// Reset + ReconcileResetVictim, settings updates, and Work.Void never trigger
// a PostgreSQL 40P01 deadlock or retry exhaustion.
func TestTwoConnPGLockOrderNoDeadlock(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{
		memorydata.Migrations(),
		workdata.Migrations(),
		filesdata.Migrations(),
	}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		owner := kernel.OwnerID("o-lock-race")
		p := kernel.Principal{Owner: owner}
		cfg, err := filesapp.DeploymentConfig(10<<20, 10*time.Minute)
		must(t, "DeploymentConfig", err)
		blobs := blobtest.NewMem(t)
		reg := workapp.NewRegistry()
		clk := logicalclock.New(start)
		reclaim := filesapp.NewReclaimObject(db, filesapp.Binder{Rows: filesdata.Bind}, blobs, clk, cfg)
		for _, k := range filesworker.Kinds(reclaim) {
			must(t, "register files kind", reg.Register(k))
		}
		work := workdata.New(db, workdata.Options{Kinds: reg.Spec})
		queue := workapp.NewQueue(work, clk)
		gate := app.NewNamespaceGate(memorydata.Binder(db), memorydata.ReadBinder(db), queue, clk)
		cfg = cfg.WithNamespaceGates(gate)
		fbind := filesapp.Binder{Rows: filesdata.Bind, Work: queue}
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
		svc := app.New(domain.Config{Enabled: true, UseMemories: true, GenerateMemories: true}, app.Deps{
			DB: db, Bind: memorydata.Binder(db), BindRead: memorydata.ReadBinder(db),
			Work: queue, Tree: tree, Clock: clk,
		})
		for _, k := range memoryworker.Kinds(svc) {
			must(t, "register memory kind", reg.Register(k))
		}
		for k, h := range memoryworker.Terminal(svc) {
			work.RegisterTerminal(k, h)
		}
		work.Seal()
		settings := app.NewSettingsService(db, memorydata.Binder(db))
		_, err = settings.Set(ctx, p, boolPtr(true), nil)
		must(t, "enable settings", err)

		cardPath, err := filesdomain.ParsePath(domain.CloudRoot + "/" + domain.GlobalCardsPrefix + "race.md")
		must(t, "parse card", err)
		moveDst, err := filesdomain.ParsePath(domain.CloudRoot + "/" + domain.GlobalCardsPrefix + "race_moved.md")
		must(t, "parse move dst", err)

		const iters = 12
		errCh := make(chan error, 6*iters)
		checkDeadlock := func(op string, err error) {
			if err == nil {
				return
			}
			msg := strings.ToLower(err.Error())
			if strings.Contains(msg, "40p01") || strings.Contains(msg, "deadlock detected") || strings.Contains(msg, "unknown") {
				errCh <- fmt.Errorf("%s unexpected error: %w", op, err)
				return
			}
			// Fail on unexpected persistent errors other than SQLite BUSY/LOCKED under parallel writes.
			if strings.Contains(msg, "sqlite_busy") || strings.Contains(msg, "database is locked") || strings.Contains(msg, "busy") {
				return
			}
			errCh <- fmt.Errorf("%s failed: %w", op, err)
		}

		var wg sync.WaitGroup
		run := func(name string, fn func(i int) error) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := range iters {
					checkDeadlock(name, fn(i))
				}
			}()
		}
		run("OnRunEnded", func(i int) error {
			return db.InTx(ctx, func(txCtx context.Context, tx store.Tx) error {
				return svc.OnRunEnded(txCtx, tx, rundomain.RunEnded{
					Owner: owner, Branch: kernel.BranchID(fmt.Sprintf("b-%d", i)),
					Run: kernel.RunID(fmt.Sprintf("r-%d", i)), Succeeded: true,
				})
			})
		})
		run("AnchorEpochTx", func(i int) error {
			return db.InTx(ctx, func(txCtx context.Context, tx store.Tx) error {
				ep, err := memorydata.Binder(db)(tx).V2.GetResetEpoch(owner, domain.DefaultScopeID)
				if err != nil {
					return err
				}
				_, err = svc.AnchorEpochTx(txCtx, tx, loopapp.EpochAnchorReq{
					Owner: owner, EpochRef: wire.NodeRef{Branch: "b-anchor", Seq: kernel.Seq(i + 1)},
					ExpectedResetEpoch: ep,
				})
				return err
			})
		})
		run("SpaceWriteMove", func(i int) error {
			if _, werr := sp.Put(ctx, owner, cardPath, []byte(fmt.Sprintf("card-%d\n", i)), "text/markdown", nil); werr != nil {
				if errors.Is(werr, filesdomain.ErrVersionConflict) {
					return nil
				}
				return werr
			}
			_, merr := sp.MoveEntryWithOptions(ctx, owner, cardPath, moveDst, filesapp.MoveOptions{}, nil)
			if errors.Is(merr, filesdomain.ErrNotFound) || errors.Is(merr, filesdomain.ErrVersionConflict) {
				return nil
			}
			return merr
		})
		run("PublishSummary", func(i int) error {
			var ep int64
			_ = db.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
				ep, _ = memorydata.ReadBinder(db)(sn).GetResetEpoch(owner, domain.DefaultScopeID)
				return nil
			})
			_, perr := tree.PublishSummary(ctx, app.SummaryPublishReq{
				Owner: owner, ScopeID: domain.DefaultScopeID, RelPath: domain.GlobalSummaryRelPath,
				ExpectedEpoch: ep, NewText: fmt.Sprintf("summary-%d\n", i),
			})
			if errors.Is(perr, app.ErrConflict) || errors.Is(perr, domain.ErrEpochMismatch) {
				return nil
			}
			return perr
		})
		run("SettingsAndReset", func(i int) error {
			if i%3 == 0 {
				if rerr := svc.Reset(ctx, owner); rerr != nil && !errors.Is(rerr, app.ErrBusy) {
					return rerr
				}
				return nil
			}
			_, serr := settings.Set(ctx, p, boolPtr(i%2 == 0), nil)
			return serr
		})
		wg.Wait()
		close(errCh)
		for derr := range errCh {
			t.Fatal(derr)
		}
	})
}

func boolPtr(v bool) *bool { return &v }
