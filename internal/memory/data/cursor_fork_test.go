package data_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"testing"
	"testing/fstest"
	"time"

	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	convapp "github.com/mochyai/mochy/internal/conversation/app"
	convdata "github.com/mochyai/mochy/internal/conversation/data"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/app"
	memorydata "github.com/mochyai/mochy/internal/memory/data"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/msg/wire"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/toolrt"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdata "github.com/mochyai/mochy/internal/work/data"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

const forkTestScope = domain.DefaultScopeID

const forkMemCloud = ".agents/memories/global/cards/a.md"

func forkV2(t *testing.T, db store.DB, fn func(v2 *memorydata.V2Store) error) {
	t.Helper()
	must(t, "v2 tx", db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
		return fn(memorydata.NewV2Store(tx, db.Engine()))
	}))
}

func forkCursorOf(t *testing.T, db store.DB, o kernel.OwnerID, b kernel.BranchID) (c domain.Cursor, found bool) {
	t.Helper()
	forkV2(t, db, func(v2 *memorydata.V2Store) (err error) {
		c, found, err = v2.GetCursor(o, forkTestScope, b)
		return err
	})
	return c, found
}

func forkInit(t *testing.T, db store.DB, o kernel.OwnerID, child, parent kernel.BranchID, at kernel.Seq) (c domain.Cursor) {
	t.Helper()
	forkV2(t, db, func(v2 *memorydata.V2Store) (err error) {
		c, err = v2.InitForkCursor(o, forkTestScope, child, parent, at)
		return err
	})
	return c
}

func forkDue(t *testing.T, db store.DB, o kernel.OwnerID, asOf time.Time) (out []kernel.BranchID) {
	t.Helper()
	forkV2(t, db, func(v2 *memorydata.V2Store) error {
		cs, err := v2.ListDueCursors(o, forkTestScope, asOf, true, 100)
		for _, c := range cs {
			out = append(out, c.BranchID)
		}
		return err
	})
	return out
}

func TestForkCursorDualSegment(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		o := newOwner()
		due, far := start.Add(time.Hour), start.Add(48*time.Hour)
		forkV2(t, db, func(v2 *memorydata.V2Store) error {
			if _, err := v2.ScheduleBranchDue(o, forkTestScope, "p", due); err != nil {
				return err
			}
			_, err := v2.AdvanceCursor(o, forkTestScope, "p", 8, nil, 0)
			return err
		})

		// Inherited coverage is min(parent progress, fork point); own progress starts at 0.
		for _, tc := range []struct {
			child kernel.BranchID
			at    kernel.Seq
			want  kernel.Seq
		}{{"c-before", 5, 5}, {"c-after", 12, 8}, {"c-at", 8, 8}} {
			c := forkInit(t, db, o, tc.child, "p", tc.at)
			if c.InheritedParentBranch != "p" || c.InheritedUpToSeq != tc.want || c.BranchUpToSeq != 0 || c.Closed {
				t.Fatalf("fork %s at %d = %+v, want inherited %d and own 0", tc.child, tc.at, c, tc.want)
			}
		}

		// The child's own seqs restart at 1: it is due from 0, and its progress never moves the parent.
		forkV2(t, db, func(v2 *memorydata.V2Store) error {
			_, err := v2.ScheduleBranchDue(o, forkTestScope, "c-before", due)
			return err
		})
		if got := forkDue(t, db, o, far); !slices.Contains(got, "c-before") {
			t.Fatalf("fresh fork is not due: %v", got)
		}
		forkV2(t, db, func(v2 *memorydata.V2Store) error {
			_, err := v2.AdvanceCursor(o, forkTestScope, "c-before", 3, nil, 0)
			return err
		})
		if c, _ := forkCursorOf(t, db, o, "c-before"); c.BranchUpToSeq != 3 || c.InheritedUpToSeq != 5 {
			t.Fatalf("child after its own seq 1..3 = %+v", c)
		}
		if p, _ := forkCursorOf(t, db, o, "p"); p.BranchUpToSeq != 8 {
			t.Fatalf("child progress moved the parent: %+v", p)
		}

		// A fork of an untracked branch inherits nothing.
		if c := forkInit(t, db, o, "c-orphan", "ghost", 4); c.InheritedUpToSeq != 0 || c.Closed || c.InheritedParentBranch != "ghost" {
			t.Fatalf("fork of untracked branch = %+v", c)
		}

		// Coverage never crosses a reset.
		var epoch int64
		forkV2(t, db, func(v2 *memorydata.V2Store) (err error) {
			epoch, err = v2.ResetScope(o, forkTestScope)
			return err
		})
		if _, found := forkCursorOf(t, db, o, "c-after"); found {
			t.Fatal("ordinary cursor survived reset")
		}
		forkV2(t, db, func(v2 *memorydata.V2Store) error {
			if _, err := v2.ScheduleBranchDue(o, forkTestScope, "q", due); err != nil {
				return err
			}
			_, err := v2.AdvanceCursor(o, forkTestScope, "q", 4, nil, epoch)
			return err
		})
		if c := forkInit(t, db, o, "c-q", "q", 6); c.InheritedUpToSeq != 4 || c.Closed {
			t.Fatalf("fork within the new epoch = %+v", c)
		}
		stale := domain.Cursor{BranchUpToSeq: 9, ResetEpoch: epoch - 1}
		if c := domain.ForkCursor(&stale, o, "", "x", "p", 5, epoch); c.InheritedUpToSeq != 0 || c.BranchUpToSeq != 0 {
			t.Fatalf("fork of a stale-epoch parent = %+v", c)
		}
	})
}

// forkLocalRoot is the fixture's memory root reported as a host directory.
type forkLocalRoot struct {
	*clouds
	root string
}

func (l forkLocalRoot) Root() app.RootSpec {
	return app.RootSpec{
		DisplayRoot: l.root,
		Space:       toolrt.PathSpaceWorld,
		Prefix:      l.root,
		FoldCase:    true,
	}
}

func forkPolicy(f *fx, kind rundomain.RunKind, b kernel.BranchID) *toolrt.PathPolicy {
	f.t.Helper()
	req := loopapp.RunScopeReq{Owner: f.owner, Branch: b, Run: "r-" + kernel.RunID(b)}
	if kind == rundomain.KindMemoryMaintenance {
		req.SourceKind = string(agentdomain.RefBuiltin)
		req.SourceID = rundomain.MaintenancePresetID
		req.Hidden = true
	}
	p, err := resolvePolicy(f.ctx(), f.svc, req)
	must(f.t, "resolve path policy", err)
	return p
}

func forkCheck(t *testing.T, p *toolrt.PathPolicy, space toolrt.PathSpace, op toolrt.PathOp, target string, allowed bool) {
	t.Helper()
	err := p.Check(space, op, target)
	if allowed && err != nil {
		t.Fatalf("op %d on %q (space %d) denied: %v", op, target, space, err)
	}
	if !allowed && !errors.Is(err, toolrt.ErrPathDenied) {
		t.Fatalf("op %d on %q (space %d) = %v, want ErrPathDenied", op, target, space, err)
	}
}

func forkLegacyThread(f *fx, b kernel.BranchID, mode string) {
	f.t.Helper()
	th := app.Thread{Owner: f.owner, Branch: b, Source: "src-" + uniq(), Mode: mode}
	seedLegacyMemory(f, legacyMemorySeed{Owner: f.owner, Threads: []app.Thread{th}})
}

func TestPathPolicyCloudRoot(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		cloud, world := toolrt.PathSpaceCloud, toolrt.PathSpaceWorld

		jail := forkPolicy(f, rundomain.KindMemoryMaintenance, "b-maint")
		if jail == nil {
			t.Fatal("maintenance run has no path policy")
		}
		forkCheck(t, jail, cloud, toolrt.PathWrite, forkMemCloud, true)
		forkCheck(t, jail, cloud, toolrt.PathRead, forkMemCloud, true)
		for _, outside := range []string{"notes/x.md", ".agents/memories-other/x.md", ".agents/x.md"} {
			forkCheck(t, jail, cloud, toolrt.PathWrite, outside, false)
			forkCheck(t, jail, cloud, toolrt.PathRead, outside, false)
		}
		forkCheck(t, jail, world, toolrt.PathWrite, "/tmp/x.md", false)
		forkCheck(t, jail, world, toolrt.PathRead, "/tmp/x.md", false)

		forkLegacyThread(f, "b-polluted", legacyModePolluted)
		forkLegacyThread(f, "b-disabled", app.ModeDisabled)
		for _, tc := range []struct {
			name string
			kind rundomain.RunKind
			b    kernel.BranchID
		}{
			{"clean foreground", rundomain.KindUser, "b-clean"},
			{"legacy polluted", rundomain.KindUser, "b-polluted"},
			{"legacy disabled", rundomain.KindUser, "b-disabled"},
			{"continue foreground", rundomain.KindContinue, "b-cont"},
		} {
			if p := forkPolicy(f, tc.kind, tc.b); p == nil || len(p.AllowOnly) != 0 || p.BeginWrite == nil || p.OnRead == nil || len(p.DenyWrite) == 0 {
				t.Fatalf("%s policy = %+v, want DenyWrite + Commit + OnRead with no path restriction", tc.name, p)
			} else {
				forkCheck(t, p, cloud, toolrt.PathWrite, "notes/free.md", true)
				forkCheck(t, p, cloud, toolrt.PathWrite, ".agents/memories/global/summary.md", false)
				forkCheck(t, p, cloud, toolrt.PathWrite, ".agents/memories/global/cards/a.md", true)
			}
		}
	})
}

func TestPathPolicyLocalRoot(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		root := filepath.Join(t.TempDir(), ".agents", "memories")
		f := newFxWith(t, db, func(d app.Deps) app.Deps {
			d.Tree = forkLocalRoot{clouds: d.Tree.(*clouds), root: root}
			return d
		})
		world := toolrt.PathSpaceWorld
		mem := filepath.Join(root, "global", "cards", "a.md")
		other := filepath.Join(filepath.Dir(root), "notes.md")

		jail := forkPolicy(f, rundomain.KindMemoryMaintenance, "b-maint")
		if jail == nil {
			t.Fatal("maintenance run has no path policy")
		}
		forkCheck(t, jail, world, toolrt.PathWrite, mem, true)
		forkCheck(t, jail, world, toolrt.PathRead, mem, true)
		for _, outside := range []string{other, root + "-other/a.md", "/tmp/x.md"} {
			forkCheck(t, jail, world, toolrt.PathWrite, outside, false)
			forkCheck(t, jail, world, toolrt.PathRead, outside, false)
		}

		if p := forkPolicy(f, rundomain.KindUser, "b-clean"); p == nil || len(p.AllowOnly) != 0 || p.BeginWrite == nil || p.OnRead == nil || len(p.DenyWrite) == 0 {
			t.Fatalf("foreground policy = %+v, want DenyWrite + Commit + OnRead with no path restriction", p)
		} else {
			forkCheck(t, p, world, toolrt.PathWrite, other, true)
		}
	})
}

func forkRunEnded(f *fx, b kernel.BranchID) {
	f.t.Helper()
	must(f.t, "run ended", f.db.InTx(f.ctx(), func(ctx context.Context, tx store.Tx) error {
		return f.svc.OnRunEnded(ctx, tx, rundomain.RunEnded{Run: kernel.RunID("r-" + uniq()), Owner: f.owner, Branch: b,
			Kind: rundomain.KindUser, Succeeded: true})
	}))
}

// Legacy ModePolluted branches are no longer frozen and schedule normally;
// legacy ModeDisabled branches and their forks stay Closed=true and never
// become due.
func TestLegacyModeDisabledAndForkStayClosed(t *testing.T) {
	t.Parallel()
	allMigs := []store.Migrations{convdata.Migrations(), memorydata.Migrations(), workdata.Migrations()}
	matrix.Run(t, allMigs, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		st := convdata.New(db, wire.NewRegistry())
		convSvc := convapp.NewService(st.Bind, st)

		f := newFxWith(t, db, func(d app.Deps) app.Deps {
			d.Conv = convSvc
			return d
		})
		f.enable(true)
		far := start.Add(30 * 24 * time.Hour)

		tree := kernel.TreeID("t-dis-" + uniq())
		bDis := kernel.BranchID("b-dis-" + uniq())
		bDisFork := kernel.BranchID("b-dis-fork-" + uniq())
		bPol := kernel.BranchID("b-pol-" + uniq())
		bOK := kernel.BranchID("b-ok-" + uniq())

		// Create bDis and fork bDisFork from it in the conversation store so
		// ensureCursorIn exercises real fork-path walking.
		held, release := db.Process().Hold(ctx, kernel.WriterKey(bDis))
		defer release()
		must(t, "open dis + fork", db.InTx(held, func(ctx context.Context, tx store.Tx) error {
			r := st.Bind(tx, noopFacts{})
			if err := convapp.NewOpenRoot().Do(ctx, r, f.owner, tree, bDis, f.clock.Now()); err != nil {
				return err
			}
			lease, err := r.Leases().Acquire(ctx, kernel.WriterKey(bDis))
			if err != nil {
				return err
			}
			nodeID := kernel.NodeID("u-" + uniq())
			_, _, err = convapp.NewAppendEntries().Do(ctx, r, bDis, 1, &lease, []wire.Entry{
				wire.Node{ID: nodeID, Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "hi"}}},
			})
			if err != nil {
				return err
			}
			_, _, err = convapp.NewForkBranch().Do(ctx, r, convapp.ForkInput{
				Owner:  f.owner,
				Parent: bDis,
				At:     nodeID,
				Kind:   wire.BranchUser,
				Child:  bDisFork,
				Time:   f.clock.Now(),
			})
			return err
		}))
		for _, b := range []kernel.BranchID{bPol, bOK} {
			brTree := kernel.TreeID("t-" + string(b))
			must(t, "open "+string(b), db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
				return convapp.NewOpenRoot().Do(ctx, st.Bind(tx, noopFacts{}), f.owner, brTree, b, f.clock.Now())
			}))
		}

		forkLegacyThread(f, bPol, legacyModePolluted)
		forkLegacyThread(f, bDis, app.ModeDisabled)
		forkLegacyThread(f, bOK, app.ModeEnabled)

		for range 2 {
			for _, b := range []kernel.BranchID{bPol, bDis, bDisFork, bOK} {
				forkRunEnded(f, b)
			}
		}

		for _, b := range []kernel.BranchID{bDis, bDisFork} {
			if c, found := forkCursorOf(t, db, f.owner, b); !found || !c.Closed || c.DueAt != nil {
				t.Fatalf("legacy-disabled %s cursor = %+v (found %v), want Closed=true DueAt=nil", b, c, found)
			}
		}
		for _, b := range []kernel.BranchID{bPol, bOK} {
			if c, found := forkCursorOf(t, db, f.owner, b); !found || c.Closed || c.DueAt == nil {
				t.Fatalf("active %s cursor = %+v (found %v), want Closed=false DueAt!=nil", b, c, found)
			}
		}
		due := forkDue(t, db, f.owner, far)
		if slices.Contains(due, bDis) || slices.Contains(due, bDisFork) {
			t.Fatalf("disabled branch or fork became due: %v", due)
		}
		if !slices.Contains(due, bPol) || !slices.Contains(due, bOK) {
			t.Fatalf("due branches = %v, want both bPol and bOK", due)
		}

		// Migration closes legacy disabled threads that never ran under the new
		// release, while leaving historically polluted threads unclosed.
		bIdleDis := kernel.BranchID("b-idle-dis-" + uniq())
		bIdlePol := kernel.BranchID("b-idle-pol-" + uniq())
		forkLegacyThread(f, bIdleDis, app.ModeDisabled)
		forkLegacyThread(f, bIdlePol, legacyModePolluted)
		must(t, "migrate legacy", f.svc.MigrateLegacy(f.ctx(), f.owner, forkTestScope, f.state().ResetEpoch))
		if c, found := forkCursorOf(t, db, f.owner, bIdleDis); !found || !c.Closed || c.DueAt != nil {
			t.Fatalf("migrated disabled cursor = %+v (found %v), want Closed=true", c, found)
		}
		if c, found := forkCursorOf(t, db, f.owner, bIdlePol); found {
			t.Fatalf("migrated polluted cursor = %+v, want not closed", c)
		}
	})
}

func migrationsUpTo0004(t *testing.T, migs store.Migrations) store.Migrations {
	t.Helper()
	filter := func(src fs.FS) fs.FS {
		out := fstest.MapFS{}
		entries, err := fs.ReadDir(src, ".")
		must(t, "readdir migrations", err)
		for _, e := range entries {
			if e.Name() >= "0005_" {
				continue
			}
			raw, err := fs.ReadFile(src, e.Name())
			must(t, "read "+e.Name(), err)
			out[e.Name()] = &fstest.MapFile{Data: raw}
		}
		return out
	}
	return store.Migrations{
		Component: migs.Component,
		PG:        filter(migs.PG),
		SQLite:    filter(migs.SQLite),
	}
}

// Seeds a real 0004 schema database on both SQLite and PostgreSQL, upgrades to
// 0005_retire_cursor_taint.sql, verifies N-version scheduling & disabled-fork
// closure, and proves lossless N-1 rollback compatibility by running exact N-1
// SQL statements against the upgraded database.
func TestMigration0005RetireCursorTaintAndRollbackCompat(t *testing.T) {
	t.Parallel()
	migsFull := []store.Migrations{memorydata.Migrations()}
	migs0004 := []store.Migrations{migrationsUpTo0004(t, memorydata.Migrations())}

	for _, eng := range []store.Engine{store.EngineSQLite, store.EnginePG} {
		t.Run(string(eng), func(t *testing.T) {
			ctx := t.Context()
			var dsn string
			if eng == store.EnginePG {
				dsn = matrix.PGDatabase(t)
			} else {
				dsn = "sqlite:" + t.TempDir()
			}
			open := matrix.OpenWith(eng, nil)

			// 1. Open at schema 0004 and seed historical rows.
			db04, err := open(ctx, dsn, migs0004)
			must(t, "open 0004", err)

			o := newOwner()
			scope := domain.DefaultScopeID
			dueAt := start.Add(time.Hour)
			far := start.Add(24 * time.Hour)

			must(t, "seed 0004 rows", db04.InTx(ctx, func(_ context.Context, tx store.Tx) error {
				q := query.Of(tx)
				// Seed legacy memory_threads: disabled, polluted, enabled.
				for _, th := range []struct {
					branch, src, mode string
				}{
					{"b-dis", "src-dis", app.ModeDisabled},
					{"b-pol", "src-pol", legacyModePolluted},
					{"b-ok", "src-ok", app.ModeEnabled},
				} {
					if _, err := q.Exec(`INSERT INTO memory_threads (owner, branch, source, mode, delegate)
VALUES (?, ?, ?, ?, ?)`, string(o), th.branch, th.src, th.mode, false); err != nil {
						return err
					}
				}
				// Seed memory_cursors:
				// - b-cursor-only: tainted=true with NO memory_threads row
				// - b-dis, b-dis-child, b-dis-grand: disabled thread + 2-level fork chain, tainted=true
				// - b-pol: historically polluted thread, tainted=true
				// - b-ok: ordinary active branch
				for _, c := range []struct {
					branch, parent string
					tainted        bool
					due            *time.Time
				}{
					{"b-cursor-only", "", true, nil},
					{"b-dis", "", true, nil},
					{"b-dis-child", "b-dis", true, nil},
					{"b-dis-grand", "b-dis-child", true, nil},
					{"b-pol", "", true, nil},
					{"b-ok", "", false, &dueAt},
				} {
					if _, err := q.Exec(`INSERT INTO memory_cursors
(owner, scope_id, branch_id, inherited_parent_branch, branch_up_to_seq, due_at, tainted, closed, reset_epoch)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
						string(o), scope, c.branch, c.parent, 5, c.due, c.tainted, false, 0); err != nil {
						return err
					}
				}
				return nil
			}))
			must(t, "close 0004", db04.Close())

			// 2. Reopen with full migrations (applies 0005_retire_cursor_taint.sql).
			db05, err := open(ctx, dsn, migsFull)
			must(t, "open 0005", err)

			// Verify N behavior: disabled + multi-level forks are now Closed=true, DueAt=nil,
			// and stay unschedulable even after ScheduleBranchDue.
			forkV2(t, db05, func(v2 *memorydata.V2Store) error {
				for _, b := range []kernel.BranchID{"b-dis", "b-dis-child", "b-dis-grand"} {
					c, found, err := v2.GetCursor(o, scope, b)
					if err != nil || !found || !c.Closed || c.DueAt != nil {
						t.Fatalf("after 0005, %s = (%+v, found=%v, err=%v), want Closed=true DueAt=nil", b, c, found, err)
					}
					if _, err := v2.ScheduleBranchDue(o, scope, b, dueAt); err != nil {
						return err
					}
				}
				// b-cursor-only and b-pol are NOT closed and become schedulable again.
				for _, b := range []kernel.BranchID{"b-cursor-only", "b-pol"} {
					c, found, err := v2.GetCursor(o, scope, b)
					if err != nil || !found || c.Closed {
						t.Fatalf("after 0005, %s = (%+v, found=%v, err=%v), want Closed=false", b, c, found, err)
					}
					if _, err := v2.ScheduleBranchDue(o, scope, b, dueAt); err != nil {
						return err
					}
				}
				minDue, err := v2.MinDueAt(o, scope)
				if err != nil || minDue == nil || !minDue.Equal(dueAt) {
					t.Fatalf("MinDueAt = (%v, %v), want %v", minDue, err, dueAt)
				}
				due, err := v2.ListDueCursors(o, scope, far, true, 100)
				if err != nil {
					return err
				}
				var got []kernel.BranchID
				for _, c := range due {
					got = append(got, c.BranchID)
				}
				for _, b := range []kernel.BranchID{"b-dis", "b-dis-child", "b-dis-grand"} {
					if slices.Contains(got, b) {
						t.Fatalf("disabled branch %s unexpectedly due: %v", b, got)
					}
				}
				for _, b := range []kernel.BranchID{"b-cursor-only", "b-pol", "b-ok"} {
					if !slices.Contains(got, b) {
						t.Fatalf("active branch %s missing from ListDueCursors: %v", b, got)
					}
				}
				// ResetScope deletes non-tainted cursors (b-ok) and preserves historically
				// tainted cursors (b-cursor-only, b-pol, b-dis*) with their flags untouched.
				if _, err := v2.ResetScope(o, scope); err != nil {
					return err
				}
				if _, found, err := v2.GetCursor(o, scope, "b-ok"); err != nil || found {
					t.Fatalf("b-ok should be deleted on ResetScope, found=%v err=%v", found, err)
				}
				return nil
			})
			must(t, "close 0005", db05.Close())

			// 3. Rollback to N-1 binary (knows only 0001..0004): opens cleanly with
			// SchemaAhead reported, and every N-1 SQL statement runs cleanly while
			// preserving b-cursor-only's tainted=true bit.
			dbRollback, err := open(ctx, dsn, migs0004)
			must(t, "reopen N-1", err)
			defer func() {
				if err := dbRollback.Close(); err != nil {
					t.Errorf("close N-1: %v", err)
				}
			}()
			if len(dbRollback.SchemaAhead()) == 0 {
				t.Fatal("expected SchemaAhead on N-1 reopen after 0005")
			}

			must(t, "N-1 exact SQL rollback checks", dbRollback.InTx(ctx, func(_ context.Context, tx store.Tx) error {
				q := query.Of(tx)

				// Historical tainted bit on b-cursor-only survived 0005 + ScheduleBranchDue + ResetScope.
				var tainted, closed bool
				if err := q.QueryRow(`SELECT tainted, closed FROM memory_cursors WHERE owner = ? AND scope_id = ? AND branch_id = ?`,
					string(o), scope, "b-cursor-only").Scan(&tainted, &closed); err != nil {
					return err
				}
				if !tainted || closed {
					t.Fatalf("b-cursor-only after rollback = (tainted=%v, closed=%v), want (true, false)", tainted, closed)
				}

				// N-1 MinDueAt (with AND tainted = false): b-cursor-only has tainted=true,
				// so with no untainted due cursors N-1 sees nil.
				var minDue *time.Time
				if err := q.QueryRow(
					`SELECT MIN(due_at) FROM memory_cursors WHERE owner = ? AND scope_id = ? AND due_at IS NOT NULL AND closed = ? AND tainted = ?`,
					string(o), scope, false, false,
				).Scan(&minDue); err != nil {
					return err
				}
				if minDue != nil {
					t.Fatalf("N-1 MinDueAt with only tainted cursors = %v, want nil", minDue)
				}

				// N-1 ListDueCursors (selecting tainted column + WHERE tainted = false):
				// b-cursor-only (tainted=true) must NOT be returned even if due_at is set.
				if _, err := q.Exec(
					`UPDATE memory_cursors SET due_at = ? WHERE owner = ? AND scope_id = ? AND branch_id = ?`,
					dueAt, string(o), scope, "b-cursor-only",
				); err != nil {
					return err
				}
				n1ListDue := func() ([]kernel.BranchID, error) {
					rows, err := q.Query(`SELECT owner, scope_id, branch_id, inherited_parent_branch, inherited_up_to_seq,
	branch_up_to_seq, last_run_model, due_at, tainted, closed, reset_epoch
FROM memory_cursors
WHERE owner = ? AND scope_id = ? AND due_at IS NOT NULL AND due_at <= ? AND closed = ? AND tainted = ?
ORDER BY due_at ASC, branch_id ASC LIMIT ?`, string(o), scope, far, false, false, int64(10))
					if err != nil {
						return nil, err
					}
					defer func() {
						if cerr := rows.Close(); cerr != nil {
							t.Errorf("close N-1 rows: %v", cerr)
						}
					}()
					var got []kernel.BranchID
					for rows.Next() {
						var (
							own, sc, br, parent, model string
							inh, ownSeq, epoch         int64
							due                        *time.Time
							tnt, cls                   bool
						)
						if err := rows.Scan(&own, &sc, &br, &parent, &inh, &ownSeq, &model, &due, &tnt, &cls, &epoch); err != nil {
							return nil, err
						}
						got = append(got, kernel.BranchID(br))
					}
					return got, rows.Err()
				}
				if got, err := n1ListDue(); err != nil {
					return err
				} else if len(got) != 0 {
					t.Fatalf("N-1 ListDueCursors returned tainted rows %v, want empty", got)
				}

				// Insert a fresh untainted due cursor under N-1 and verify both MinDueAt
				// and ListDueCursors return ONLY it (not b-cursor-only).
				if _, err := q.Exec(`INSERT INTO memory_cursors
(owner, scope_id, branch_id, due_at, tainted, closed, reset_epoch)
VALUES (?, ?, ?, ?, ?, ?, ?)`, string(o), scope, "b-n1-active", dueAt, false, false, 1); err != nil {
					return err
				}
				if err := q.QueryRow(
					`SELECT MIN(due_at) FROM memory_cursors WHERE owner = ? AND scope_id = ? AND due_at IS NOT NULL AND closed = ? AND tainted = ?`,
					string(o), scope, false, false,
				).Scan(&minDue); err != nil {
					return err
				}
				if minDue == nil || !minDue.Equal(dueAt) {
					t.Fatalf("N-1 MinDueAt with active cursor = %v, want %v", minDue, dueAt)
				}
				if got, err := n1ListDue(); err != nil {
					return err
				} else if !slices.Equal(got, []kernel.BranchID{"b-n1-active"}) {
					t.Fatalf("N-1 ListDueCursors = %v, want [b-n1-active]", got)
				}

				// N-1 MarkCursorTainted UPSERT.
				if _, err := q.Exec(`INSERT INTO memory_cursors
(owner, scope_id, branch_id, due_at, tainted, closed, reset_epoch)
VALUES (?, ?, ?, NULL, ?, ?, ?)
ON CONFLICT (owner, scope_id, branch_id) DO UPDATE SET
	tainted = ?,
	due_at = NULL`, string(o), scope, "b-n1-new", true, false, 1, true); err != nil {
					return err
				}

				// N-1 ResetScope cursor SQL.
				if _, err := q.Exec(`DELETE FROM memory_cursors WHERE owner = ? AND scope_id = ? AND tainted = ?`,
					string(o), scope, false); err != nil {
					return err
				}
				if _, err := q.Exec(`UPDATE memory_cursors SET inherited_up_to_seq = 0, branch_up_to_seq = 0, due_at = NULL, reset_epoch = ?
WHERE owner = ? AND scope_id = ? AND tainted = ?`, 2, string(o), scope, true); err != nil {
					return err
				}
				return nil
			}))
		})
	}
}

// Sparse 3-level fork chain: A (ModeDisabled in memory_threads) -> B (no cursor
// row at all) -> C (pre-existing tainted cursor row, closed=false after 0005).
// Maintain must walk C's real conversation ancestry, close C, and never extract
// or dispatch a librarian run for it.
func TestMaintainClosesSparseLegacyDisabledFork(t *testing.T) {
	t.Parallel()
	allMigs := []store.Migrations{convdata.Migrations(), memorydata.Migrations(), workdata.Migrations()}
	matrix.Run(t, allMigs, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		st := convdata.New(db, wire.NewRegistry())
		convSvc := convapp.NewService(st.Bind, st)

		f := newFxWith(t, db, func(d app.Deps) app.Deps {
			d.Conv = convSvc
			return d
		})
		f.enable(true)

		tree := kernel.TreeID("t-sparse-" + uniq())
		bA := kernel.BranchID("b-a-" + uniq())
		bB := kernel.BranchID("b-b-" + uniq())
		bC := kernel.BranchID("b-c-" + uniq())

		// Build real 3-level fork chain A -> B -> C with user messages on each.
		heldA, relA := db.Process().Hold(ctx, kernel.WriterKey(bA))
		defer relA()
		heldB, relB := db.Process().Hold(ctx, kernel.WriterKey(bB))
		defer relB()
		heldC, relC := db.Process().Hold(ctx, kernel.WriterKey(bC))
		defer relC()

		must(t, "seed A -> B -> C", db.InTx(heldA, func(ctx context.Context, tx store.Tx) error {
			r := st.Bind(tx, noopFacts{})
			if err := convapp.NewOpenRoot().Do(ctx, r, f.owner, tree, bA, f.clock.Now()); err != nil {
				return err
			}
			lease, err := r.Leases().Acquire(ctx, kernel.WriterKey(bA))
			if err != nil {
				return err
			}
			nA := kernel.NodeID("n-a-" + uniq())
			if _, _, err := convapp.NewAppendEntries().Do(ctx, r, bA, 1, &lease, []wire.Entry{
				wire.Node{ID: nA, Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "from A"}}},
			}); err != nil {
				return err
			}
			_, _, err = convapp.NewForkBranch().Do(ctx, r, convapp.ForkInput{
				Owner: f.owner, Parent: bA, At: nA, Kind: wire.BranchUser, Child: bB, Time: f.clock.Now(),
			})
			return err
		}))
		must(t, "append B and fork C", db.InTx(heldB, func(ctx context.Context, tx store.Tx) error {
			r := st.Bind(tx, noopFacts{})
			lease, err := r.Leases().Acquire(ctx, kernel.WriterKey(bB))
			if err != nil {
				return err
			}
			nB := kernel.NodeID("n-b-" + uniq())
			if _, _, err := convapp.NewAppendEntries().Do(ctx, r, bB, 1, &lease, []wire.Entry{
				wire.Node{ID: nB, Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "from B"}}},
			}); err != nil {
				return err
			}
			_, _, err = convapp.NewForkBranch().Do(ctx, r, convapp.ForkInput{
				Owner: f.owner, Parent: bB, At: nB, Kind: wire.BranchUser, Child: bC, Time: f.clock.Now(),
			})
			return err
		}))
		must(t, "append C", db.InTx(heldC, func(ctx context.Context, tx store.Tx) error {
			r := st.Bind(tx, noopFacts{})
			lease, err := r.Leases().Acquire(ctx, kernel.WriterKey(bC))
			if err != nil {
				return err
			}
			nC := kernel.NodeID("n-c-" + uniq())
			_, _, err = convapp.NewAppendEntries().Do(ctx, r, bC, 1, &lease, []wire.Entry{
				wire.Node{ID: nC, Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "secret from C"}}},
			})
			return err
		}))

		// A has legacy ModeDisabled; B has NO cursor and NO thread row; C has a
		// pre-existing historically tainted cursor pointing to parent B that became
		// due after 0005 retired cursor taint.
		forkLegacyThread(f, bA, app.ModeDisabled)
		pastDue := f.clock.Now().Add(-time.Minute)
		must(t, "seed sparse C cursor", db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			_, err := query.Of(tx).Exec(`INSERT INTO memory_cursors
(owner, scope_id, branch_id, inherited_parent_branch, branch_up_to_seq, last_run_model, due_at, tainted, closed, reset_epoch)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				string(f.owner), forkTestScope, string(bC), string(bB), 0, "m", pastDue, true, false, 0)
			return err
		}))

		// Maintain picks C as due, walks C -> B -> A, sees A is ModeDisabled,
		// closes C, and skips extraction without touching Admission (nil here).
		payload, err := json.Marshal(app.Task{Owner: f.owner, ScopeID: forkTestScope})
		must(t, "marshal task", err)
		out := f.svc.Maintain(ctx, workapp.AttemptInput{Payload: payload})
		if out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("Maintain outcome = %+v, want succeeded", out)
		}
		c, found := forkCursorOf(t, db, f.owner, bC)
		if !found || !c.Closed || c.DueAt != nil {
			t.Fatalf("sparse child C cursor after Maintain = (%+v, found=%v), want Closed=true DueAt=nil", c, found)
		}
		if st := f.state(); st.ActiveRunID != "" {
			t.Fatalf("Maintain unexpectedly dispatched a run for closed fork C: active=%q", st.ActiveRunID)
		}
	})
}
