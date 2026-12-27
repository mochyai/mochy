package wire

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	agentapp "github.com/mochyai/mochy/internal/agent/app"
	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	convapp "github.com/mochyai/mochy/internal/conversation/app"
	convdomain "github.com/mochyai/mochy/internal/conversation/domain"
	envapp "github.com/mochyai/mochy/internal/environment/app"
	envdomain "github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/execenv"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	hostdomain "github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/kernel"
	memorydomain "github.com/mochyai/mochy/internal/memory/domain"
	msgwire "github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

type recordingSandbox struct {
	mu        sync.Mutex
	nextID    int
	destroyed []execenv.Ref
}

func (r *recordingSandbox) Ensure(_ context.Context, _ execenv.WorldKey, _ execenv.Spec) (execenv.Ref, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nextID++
	return execenv.Ref{Provider: string(hostdomain.SandboxDocker), Handle: "h-" + kernel.NewUUID()}, nil
}

func (r *recordingSandbox) Inspect(_ context.Context, _ execenv.Ref) (execenv.Status, error) {
	return execenv.Status{Alive: true}, nil
}

func (r *recordingSandbox) List(context.Context, execenv.Label) ([]execenv.Ref, error) {
	return nil, nil
}

func (r *recordingSandbox) Destroy(_ context.Context, ref execenv.Ref) error {
	r.mu.Lock()
	r.destroyed = append(r.destroyed, ref)
	r.mu.Unlock()
	return nil
}

func (r *recordingSandbox) Open(context.Context, execenv.Ref) (execenv.World, error) { return nil, nil }

func (r *recordingSandbox) AttachTerminal(context.Context, execenv.Ref, execenv.TermSpec) (execenv.Terminal, error) {
	return nil, execenv.ErrNotFound
}

func (r *recordingSandbox) destroyedCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.destroyed)
}

// TestPhase2WiredReadBindersAndPurgeCascades exercises the real wired stack on
// SQLite and PostgreSQL to verify:
//   - GetDraft and LineTitles run on read-only snapshots via ReadBinder.
//   - DeleteBranch purges agent_drafts for deleted trees and reclaims unheld
//     ephemeral sandbox worlds via EnvLifecycle.
//   - PurgeDeleted cleans up files_session_folders, memory_cursors,
//     memory_threads, unused conv_tool_snapshots, and exec:<id> store_leases.
func TestPhase2WiredReadBindersAndPurgeCascades(t *testing.T) {
	t.Parallel()
	matrix.Run(t, Migrations(), func(t *testing.T, db store.DB) {
		ctx := t.Context()
		sb := &recordingSandbox{}
		cat := catalogWith(map[hostdomain.SandboxProviderID]func(hostdomain.DeploymentPlan) (execenv.Driver, error){
			hostdomain.SandboxDocker: func(hostdomain.DeploymentPlan) (execenv.Driver, error) {
				return execenv.Driver{Provisioner: sb}, nil
			},
		})
		plan := testPlan(t, hostdomain.BinaryServer, hostdomain.FormSingle, "")
		plan.Sandbox = hostdomain.SandboxDocker
		s, err := buildStack(ctx, db, testKeys(t), plan, cat, Options{}, "", nil, nil)
		if err != nil {
			t.Fatalf("buildStack: %v", err)
		}
		defer s.releaseBlob()

		owner := kernel.OwnerID("o-cascade")
		treeA, branchA := kernel.TreeID("t-del-"+kernel.NewUUID()), kernel.BranchID("b-del-"+kernel.NewUUID())
		treeB, branchB := kernel.TreeID("t-keep-"+kernel.NewUUID()), kernel.BranchID("b-keep-"+kernel.NewUUID())
		past := s.Clock.Now().Add(-convdomain.Retention - time.Hour)

		sharedSnap := msgwire.ToolSnapshot{
			Hash:          "wire-shared-" + kernel.NewUUID(),
			Name:          "Read",
			Desc:          "shared",
			ParamsJSON:    json.RawMessage(`{"type":"object"}`),
			CompatVersion: 1,
		}
		orphanSnap := msgwire.ToolSnapshot{
			Hash:          "wire-orphan-" + kernel.NewUUID(),
			Name:          "CustomTool",
			Desc:          "orphan",
			ParamsJSON:    json.RawMessage(`{"type":"object"}`),
			CompatVersion: 1,
		}

		// 1. Seed two trees with context epochs referencing tool snapshots,
		// drafts, session folders, memory cursors/threads, and an ended execution on branchA.
		if err := db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			l := actapp.Binder(s.Activity.Bind).Begin(tx)
			cr := s.Conversation.Bind(tx, convapp.Listed{List: l, Clock: s.Clock})
			if err := convapp.PutSnapshots(ctx, cr, []msgwire.ToolSnapshot{sharedSnap, orphanSnap}, past); err != nil {
				return err
			}
			for _, pair := range []struct {
				tree   kernel.TreeID
				branch kernel.BranchID
				tools  []msgwire.ToolRef
			}{
				{treeA, branchA, []msgwire.ToolRef{{Name: sharedSnap.Name, Hash: sharedSnap.Hash}, {Name: orphanSnap.Name, Hash: orphanSnap.Hash}}},
				{treeB, branchB, []msgwire.ToolRef{{Name: sharedSnap.Name, Hash: sharedSnap.Hash}}},
			} {
				if err := convapp.NewOpenRoot().Do(ctx, cr, owner, pair.tree, pair.branch, past); err != nil {
					return err
				}
				held, done := db.Process().Hold(ctx, kernel.WriterKey(pair.branch))
				lease, err := db.Leases().Acquire(tx, kernel.WriterKey(pair.branch))
				if err != nil {
					done()
					return err
				}
				if _, _, err := convapp.NewAppendEntries().Do(held, cr, pair.branch, 1, &lease, []msgwire.Entry{
					msgwire.ContextEpochEntry{
						ContextEpoch: msgwire.ContextEpoch{Tools: pair.tools, Reason: msgwire.EpochReasonInitial},
						Text:         "epoch",
					},
				}); err != nil {
					done()
					return err
				}
				if err := db.Leases().Release(tx, lease); err != nil {
					done()
					return err
				}
				done()
			}

			// Seed agent_drafts for both trees.
			ar := s.Agents.Bind(tx)
			for _, tree := range []kernel.TreeID{treeA, treeB} {
				dr, _, err := agentdomain.StartDraft(owner, tree, agentdomain.PresetRef{Kind: agentdomain.RefBuiltin, ID: "default", Version: 1}, agentdomain.Spec{Name: "Draft", Mode: agentdomain.ModeAgent})
				if err != nil {
					return err
				}
				if err := ar.Drafts.Save(dr, 0); err != nil {
					return err
				}
			}

			// Seed files_session_folders for both trees.
			fr := s.Files.Bind.Bind(ctx, tx)
			pA, err := filesdomain.ParsePath("Uploads/" + string(treeA))
			if err != nil {
				return err
			}
			pB, err := filesdomain.ParsePath("Uploads/" + string(treeB))
			if err != nil {
				return err
			}
			if err := fr.UpsertSessionFolder(filesdomain.SessionFolder{Owner: owner, TreeID: treeA, FolderPath: pA, CreatedAt: past}); err != nil {
				return err
			}
			if err := fr.UpsertSessionFolder(filesdomain.SessionFolder{Owner: owner, TreeID: treeB, FolderPath: pB, CreatedAt: past}); err != nil {
				return err
			}

			// Seed memory_cursors and legacy memory_threads for both branches.
			q := query.Of(tx)
			for _, b := range []kernel.BranchID{branchA, branchB} {
				if _, err := q.Exec(
					`INSERT INTO memory_cursors (owner, scope_id, branch_id, inherited_parent_branch, inherited_up_to_seq, branch_up_to_seq, due_at, closed, reset_epoch)
					 VALUES (?, ?, ?, '', 0, 1, NULL, ?, 1)`,
					string(owner), memorydomain.DefaultScopeID, string(b), false,
				); err != nil {
					return err
				}
				if _, err := q.Exec(
					`INSERT INTO memory_threads (owner, branch, source, mode, delegate, context)
					 VALUES (?, ?, ?, 'enabled', ?, '[]')`,
					string(owner), string(b), string(b), false,
				); err != nil {
					return err
				}
			}
			return l.Flush(ctx)
		}); err != nil {
			t.Fatalf("seed: %v", err)
		}

		// Start and end a tool execution on branchA so it holds a released exec:<id> lease.
		execA := kernel.ExecID("ex-del-" + kernel.NewUUID())
		_, leaseA, err := s.Exec.Start(ctx, execapp.StartCmd{
			ID: execA, Kind: execdomain.KindTool, Delivery: execdomain.Foreground,
			Owner: owner, Branch: branchA, RootRun: kernel.RunID(execA),
		})
		if err != nil {
			t.Fatalf("exec start: %v", err)
		}
		attA, err := s.Exec.OpenAttempt(ctx, execA, *leaseA, 0, false, nil)
		if err != nil {
			t.Fatalf("exec open: %v", err)
		}
		if err := s.Exec.End(ctx, attA, execdomain.Outcome{Status: execdomain.Completed}, execdomain.ResultRef{}); err != nil {
			t.Fatalf("exec end: %v", err)
		}

		// Acquire and release an ephemeral sandbox world tied to treeA/branchA.
		eph, err := s.Lifecycle.AcquireAndOpen(ctx, envapp.AcquireReq{
			Owner:          owner,
			Boundary:       envdomain.PersonalBoundary(),
			Persistent:     false,
			SourceTreeID:   treeA,
			SourceBranchID: branchA,
		})
		if err != nil {
			t.Fatalf("acquire ephemeral world: %v", err)
		}
		eph.Release()

		// 2. Verify ReadBinder-wired GetDraft and LineTitles read cleanly on read snapshots.
		getDraft := agentapp.NewGetDraft(s.DB, s.Agents.Bind, s.Agents.BindRead)
		gotDraft, err := getDraft.Do(ctx, kernel.Principal{Owner: owner}, treeA)
		if err != nil || gotDraft == nil {
			t.Fatalf("GetDraft(treeA) = (%v, %v), want non-nil draft", gotDraft, err)
		}
		lineTitles := actapp.NewLineTitles(s.DB, s.Activity.Bind, s.Activity.BindRead)
		if _, _, err := lineTitles.Inspect(ctx, owner, branchA); err != nil {
			t.Fatalf("LineTitles.Inspect(branchA) = %v, want nil", err)
		}

		// 3. DeleteBranch on treeA/branchA: purges agent_drafts immediately and reclaims ephemeral world.
		del, err := s.deleteBranch.Do(ctx, owner, branchA)
		if err != nil {
			t.Fatalf("DeleteBranch(branchA): %v", err)
		}
		if !del.TreeDeleted {
			t.Fatalf("expected TreeDeleted=true for sole branch %s", branchA)
		}
		if d, err := getDraft.Do(ctx, kernel.Principal{Owner: owner}, treeA); err != nil || d != nil {
			t.Fatalf("draft for deleted treeA = (%v, %v), want nil", d, err)
		}
		if d, err := getDraft.Do(ctx, kernel.Principal{Owner: owner}, treeB); err != nil || d == nil {
			t.Fatalf("draft for live treeB = (%v, %v), want preserved", d, err)
		}
		if got := sb.destroyedCount(); got != 1 {
			t.Fatalf("ephemeral sandbox destroy count after tree delete = %d, want 1", got)
		}

		// 4. Backdate branchA's purge_at past retention and run s.Jobs.Purge.Pass.
		if err := db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			_, err := query.Of(tx).Exec(
				`UPDATE conv_branches SET deleted_at = ?, purge_at = ? WHERE id = ?`,
				past, past, string(branchA),
			)
			return err
		}); err != nil {
			t.Fatalf("backdate purge_at: %v", err)
		}
		if err := s.Jobs.Purge.Pass(ctx); err != nil {
			t.Fatalf("PurgeDeleted.Pass: %v", err)
		}

		// 5. Verify every orphan table was cleaned for treeA/branchA and preserved for treeB/branchB.
		count := func(sql string, args ...any) int {
			t.Helper()
			var n int
			if err := db.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
				return query.Of(sn).QueryRow(sql, args...).Scan(&n)
			}); err != nil {
				t.Fatalf("query %s: %v", sql, err)
			}
			return n
		}
		if n := count(`SELECT COUNT(*) FROM files_session_folders WHERE owner = ? AND tree_id = ?`, string(owner), string(treeA)); n != 0 {
			t.Errorf("files_session_folders for purged treeA = %d, want 0", n)
		}
		if n := count(`SELECT COUNT(*) FROM files_session_folders WHERE owner = ? AND tree_id = ?`, string(owner), string(treeB)); n != 1 {
			t.Errorf("files_session_folders for live treeB = %d, want 1", n)
		}
		if n := count(`SELECT COUNT(*) FROM memory_cursors WHERE owner = ? AND branch_id = ?`, string(owner), string(branchA)); n != 0 {
			t.Errorf("memory_cursors for purged branchA = %d, want 0", n)
		}
		if n := count(`SELECT COUNT(*) FROM memory_cursors WHERE owner = ? AND branch_id = ?`, string(owner), string(branchB)); n != 1 {
			t.Errorf("memory_cursors for live branchB = %d, want 1", n)
		}
		if n := count(`SELECT COUNT(*) FROM memory_threads WHERE owner = ? AND branch = ?`, string(owner), string(branchA)); n != 0 {
			t.Errorf("memory_threads for purged branchA = %d, want 0", n)
		}
		if n := count(`SELECT COUNT(*) FROM memory_threads WHERE owner = ? AND branch = ?`, string(owner), string(branchB)); n != 1 {
			t.Errorf("memory_threads for live branchB = %d, want 1", n)
		}
		if n := count(`SELECT COUNT(*) FROM conv_tool_snapshots WHERE hash = ?`, orphanSnap.Hash); n != 0 {
			t.Errorf("orphan conv_tool_snapshots count = %d, want 0", n)
		}
		if n := count(`SELECT COUNT(*) FROM conv_tool_snapshots WHERE hash = ?`, sharedSnap.Hash); n != 1 {
			t.Errorf("shared conv_tool_snapshots count = %d, want 1", n)
		}
		if n := count(`SELECT COUNT(*) FROM store_leases WHERE key = ?`, kernel.ExecFenceKey(execA)); n != 0 {
			t.Errorf("exec lease for purged branchA = %d, want 0", n)
		}
	})
}
